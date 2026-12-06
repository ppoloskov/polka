// Package importer connects catalog sources (inpx, folder scanning)
// to the storage layer.
package importer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/vestigiumincaligne/polka/internal/inpx"
	"github.com/vestigiumincaligne/polka/internal/store"
)

// Progress reports import progress: phase is "matching", "loading", or "indexing".
type Progress func(phase string, processed int)

// ImportInpx loads an inpx catalog into an empty database.
func ImportInpx(ctx context.Context, log *slog.Logger, st *store.Store, path string, onProgress Progress) (store.ImportStats, error) {
	return importInpx(ctx, log, st, path, filepath.Base(path), onProgress, nil, 0)
}

// ImportInpxFrom records the user-selected source name when the file is a
// temporary upload whose local path does not preserve its original filename.
func ImportInpxFrom(ctx context.Context, log *slog.Logger, st *store.Store, path, sourceName string, onProgress Progress) (store.ImportStats, error) {
	return importInpx(ctx, log, st, path, sourceName, onProgress, nil, 0)
}

// ImportInpxPreservingIDs keeps IDs for uniquely matching books from a prior
// catalog, preserving user references held outside the catalog database.
func ImportInpxPreservingIDs(ctx context.Context, log *slog.Logger, st *store.Store, path string, onProgress Progress, ids map[string]int64, maxID int64) (store.ImportStats, error) {
	return importInpx(ctx, log, st, path, filepath.Base(path), onProgress, ids, maxID)
}

func ImportInpxPreservingIDsFrom(ctx context.Context, log *slog.Logger, st *store.Store, path, sourceName string, onProgress Progress, ids map[string]int64, maxID int64) (store.ImportStats, error) {
	return importInpx(ctx, log, st, path, sourceName, onProgress, ids, maxID)
}

// ReplaceInpx atomically replaces the catalog via an unjournaled staging DB.
// The live catalog continues serving reads until the swap succeeds and stays
// untouched if the INPX file is missing, unreadable, or corrupt.
// Legacy databases without meta.inpx_filename are identity-unknown per AGENTS.md
// and do not auto-match old IDs.
func ReplaceInpx(ctx context.Context, log *slog.Logger, st *store.Store, path, sourceName string, onProgress Progress) (store.ImportStats, error) {
	var stats store.ImportStats
	sourceName = filepath.Base(strings.ReplaceAll(sourceName, "\\", "/"))
	if sourceName == "." || sourceName == "" {
		sourceName = filepath.Base(path)
	}
	// Pre-validate INPX archive before touching the database.
	probe, err := inpx.Open(path)
	if err != nil {
		return stats, err
	}
	_ = probe.Close()

	ids, maxID, err := st.StableBookIDs(ctx)
	if err != nil {
		return stats, err
	}
	oldSourceName := st.GetMeta(ctx, "inpx_filename", "")
	if oldSourceName == "" || oldSourceName != sourceName {
		// Legacy DBs (empty inpx_filename) and different-source catalogs start a
		// fresh ID range above maxID instead of fuzzy-matching old IDs.
		ids = map[string]int64{}
	}

	err = st.ReplaceFromStaging(ctx, func(staging *store.Store) error {
		var impErr error
		stats, impErr = importInpx(ctx, log, staging, path, sourceName, onProgress, ids, maxID)
		return impErr
	})
	return stats, err
}

func importInpx(ctx context.Context, log *slog.Logger, st *store.Store, path, sourceName string, onProgress Progress, ids map[string]int64, maxID int64) (store.ImportStats, error) {
	var stats store.ImportStats
	sourceName = filepath.Base(strings.ReplaceAll(sourceName, "\\", "/"))
	if sourceName == "." || sourceName == "" {
		sourceName = filepath.Base(path)
	}

	f, err := inpx.Open(path)
	if err != nil {
		return stats, err
	}
	defer f.Close()

	fingerprint, err := fileFingerprint(path)
	if err != nil {
		return stats, err
	}

	if name := f.CollectionName(); name != "" {
		log.Info("collection", "name", name)
	}
	if len(ids) > 0 {
		if onProgress != nil {
			onProgress("matching", 0)
		}
		counts := make(map[string]uint8)
		if err := f.Records(func(rec *inpx.Record) error {
			key := store.BookIdentity(rec.Title, toBookInput(rec).Authors)
			if key != "" && counts[key] < 2 {
				counts[key]++
			}
			return ctx.Err()
		}); err != nil {
			return stats, err
		}
		for key := range ids {
			if counts[key] != 1 {
				delete(ids, key)
			}
		}
	}

	var session *store.ImportSession
	if ids == nil {
		session, err = st.NewImport(ctx)
	} else {
		session, err = st.NewImportPreservingIDs(ctx, ids, maxID)
	}
	if err != nil {
		return stats, err
	}
	defer session.Abort()

	processed := 0
	err = f.Records(func(rec *inpx.Record) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := session.Add(toBookInput(rec)); err != nil {
			return err
		}
		if processed++; processed%50_000 == 0 {
			log.Info("importing", "books", processed)
		}
		if onProgress != nil && processed%5_000 == 0 {
			onProgress("loading", processed)
		}
		return nil
	})
	if err != nil {
		return stats, err
	}

	log.Info("building indexes and search index", "books", processed)
	if onProgress != nil {
		onProgress("indexing", processed)
	}
	stats, err = session.Finish()
	if err != nil {
		return stats, err
	}
	collectionName := f.CollectionName()
	if err := st.SetCatalogSource(ctx, filepath.Base(sourceName), fingerprint, collectionName); err != nil {
		return stats, err
	}
	return stats, nil
}

func fileFingerprint(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func toBookInput(rec *inpx.Record) *store.BookInput {
	b := &store.BookInput{
		LibID:     rec.LibID,
		Title:     rec.Title,
		Series:    rec.Series,
		SeriesNum: rec.SeriesNum,
		Genres:    rec.Genres,
		Keywords:  rec.Keywords,
		Folder:    rec.Folder,
		File:      rec.File,
		Ext:       rec.Ext,
		Size:      rec.Size,
		Lang:      rec.Lang,
		Year:      rec.Year,
		Added:     rec.Date,
		Rate:      rec.Rate,
		Deleted:   rec.Deleted,
	}
	for _, a := range rec.Authors {
		b.Authors = append(b.Authors, store.AuthorName{Last: a.Last, First: a.First, Middle: a.Middle})
	}
	return b
}
