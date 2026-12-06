// Package store is the storage layer: SQLite (WAL, FTS5) and operations on it.
package store

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"sync"

	"github.com/vestigiumincaligne/polka/internal/db"
)

type Store struct {
	mu     sync.RWMutex // RLock for normal ops, Lock for atomic staging DB swap
	path   string
	db     *sql.DB
	readDB *sql.DB
}

func isMemoryPath(path string) bool {
	return path == "" || strings.Contains(path, ":memory:")
}

func Open(path string) (*Store, error) {
	wdb, err := db.OpenRW(path)
	if err != nil {
		return nil, err
	}
	s := &Store{path: path, db: wdb}
	if err := s.migrate(); err != nil {
		wdb.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}
	if isMemoryPath(path) {
		s.readDB = wdb
	} else {
		rdb, err := db.OpenRO(path)
		if err != nil {
			wdb.Close()
			return nil, err
		}
		s.readDB = rdb
	}
	return s, nil
}

func openStaging(path string) (*Store, error) {
	wdb, err := db.OpenBulk(path)
	if err != nil {
		return nil, err
	}
	s := &Store{path: path, db: wdb, readDB: wdb}
	if err := s.migrate(); err != nil {
		wdb.Close()
		return nil, fmt.Errorf("migrate staging: %w", err)
	}
	return s, nil
}

func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closeLocked()
}

func (s *Store) closeLocked() error {
	var firstErr error
	if s.readDB != nil && s.readDB != s.db {
		if err := s.readDB.Close(); err != nil {
			firstErr = err
		}
	}
	if s.db != nil {
		if err := s.db.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (s *Store) DB() *sql.DB {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.db
}

// ReplaceFromStaging builds a brand-new catalog in an unjournaled exclusive
// staging SQLite file while the live database continues serving reads, then
// atomically swaps the file on success. On any error the live DB is untouched.
func (s *Store) ReplaceFromStaging(ctx context.Context, build func(staging *Store) error) error {
	if isMemoryPath(s.path) {
		if err := s.Clear(ctx); err != nil {
			return err
		}
		if err := s.ClearCatalogSource(ctx); err != nil {
			return err
		}
		return build(s)
	}

	stagingPath := s.path + ".staging"
	cleanup := func() {
		_ = os.Remove(stagingPath)
		_ = os.Remove(stagingPath + "-wal")
		_ = os.Remove(stagingPath + "-shm")
		_ = os.Remove(stagingPath + "-journal")
	}
	cleanup()

	staging, err := openStaging(stagingPath)
	if err != nil {
		cleanup()
		return err
	}
	// Preserve durable monotonic book-ID floor and library registry across staging swaps.
	if floor := s.GetMeta(ctx, bookIDHighWaterKey, "0"); floor != "" && floor != "0" {
		if _, err := staging.db.ExecContext(ctx, `
			INSERT INTO meta (key, value) VALUES (?, ?)
			ON CONFLICT (key) DO UPDATE SET value = CAST(max(
				CAST(meta.value AS INTEGER), CAST(excluded.value AS INTEGER)
			) AS TEXT)`, bookIDHighWaterKey, floor); err != nil {
			_ = staging.Close()
			cleanup()
			return err
		}
	}
	if libs, err := s.ListLibraries(ctx); err == nil {
		for _, l := range libs {
			if _, err := staging.db.ExecContext(ctx, `
				INSERT INTO libraries (id, name, kind, root, source_path, enabled)
				VALUES (?, ?, ?, ?, ?, ?)
				ON CONFLICT (id) DO UPDATE SET name=excluded.name, kind=excluded.kind,
					root=excluded.root, source_path=excluded.source_path, enabled=excluded.enabled`,
				l.ID, l.Name, l.Kind, l.Root, l.SourcePath, boolToInt(l.Enabled)); err != nil {
				_ = staging.Close()
				cleanup()
				return err
			}
		}
	}
	if err := build(staging); err != nil {
		_ = staging.Close()
		cleanup()
		return err
	}
	// Transition staging DB from unjournaled EXCLUSIVE to WAL + NORMAL before swap.
	for _, pragma := range []string{
		`PRAGMA locking_mode = NORMAL`,
		`PRAGMA journal_mode = WAL`,
		`PRAGMA synchronous = NORMAL`,
		`PRAGMA wal_checkpoint(TRUNCATE)`,
	} {
		if _, err := staging.db.ExecContext(ctx, pragma); err != nil {
			_ = staging.Close()
			cleanup()
			return fmt.Errorf("finalize staging (%s): %w", pragma, err)
		}
	}
	if err := staging.Close(); err != nil {
		cleanup()
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.closeLocked(); err != nil {
		cleanup()
		return err
	}
	_ = os.Remove(s.path + "-wal")
	_ = os.Remove(s.path + "-shm")
	if err := os.Rename(stagingPath, s.path); err != nil {
		// Reopen original DB on rename error.
		_, _ = s.reopenLocked()
		cleanup()
		return err
	}
	_ = os.Remove(stagingPath + "-wal")
	_ = os.Remove(stagingPath + "-shm")
	_, err = s.reopenLocked()
	return err
}

func (s *Store) reopenLocked() (*Store, error) {
	wdb, err := db.OpenRW(s.path)
	if err != nil {
		return nil, err
	}
	rdb, err := db.OpenRO(s.path)
	if err != nil {
		wdb.Close()
		return nil, err
	}
	s.db, s.readDB = wdb, rdb
	return s, nil
}

func (s *Store) migrate() error {
	var version int
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		return err
	}
	if version > schemaVersion {
		return fmt.Errorf("database schema version %d is newer than supported version %d", version, schemaVersion)
	}
	if version == schemaVersion {
		return nil
	}
	return db.WithTx(context.Background(), s.db, func(tx *sql.Tx) error {
		if version < 1 {
			if _, err := tx.Exec(schemaV1); err != nil {
				return err
			}
			for _, idx := range schemaIndexes {
				if _, err := tx.Exec(idx); err != nil {
					return err
				}
			}
			version = 5
		}
		if version == 1 {
			if _, err := tx.Exec(schemaV2); err != nil {
				return err
			}
			version = 2
		}
		if version == 2 {
			if _, err := tx.Exec(schemaV3); err != nil {
				return err
			}
			version = 3
		}
		if version == 3 {
			if _, err := tx.Exec(schemaV4); err != nil {
				return err
			}
			version = 4
		}
		if version == 4 {
			if _, err := tx.Exec(schemaV5); err != nil {
				return err
			}
			version = 5
		}
		if version == 5 {
			if _, err := tx.Exec(schemaV6); err != nil {
				return err
			}
			version = 6
		}
		if version == 6 {
			var hasAuthorsJSON bool
			rows, err := tx.Query(`PRAGMA table_info(books)`)
			if err != nil {
				return err
			}
			for rows.Next() {
				var cid int
				var name, ctype string
				var notnull, pk int
				var dflt any
				if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
					rows.Close()
					return err
				}
				if name == "authors_json" {
					hasAuthorsJSON = true
				}
			}
			rows.Close()
			if !hasAuthorsJSON {
				if _, err := tx.Exec(`ALTER TABLE books ADD COLUMN authors_json TEXT NOT NULL DEFAULT '[]'`); err != nil {
					return err
				}
			}
			if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS genre_counts (genre_id INTEGER PRIMARY KEY, count INTEGER NOT NULL DEFAULT 0) WITHOUT ROWID`); err != nil {
				return err
			}
			var hasAuthors int
			if err := tx.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type='table' AND name IN ('authors', 'book_authors', 'book_genres')`).Scan(&hasAuthors); err == nil && hasAuthors == 3 {
				if _, err := tx.Exec(schemaV7Backfill); err != nil {
					return err
				}
			}
		}
		_, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, schemaVersion))
		return err
	})
}

func (s *Store) BookCount(ctx context.Context) (int, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var n int
	err := s.readDB.QueryRowContext(ctx, `SELECT count(*) FROM books WHERE deleted = 0`).Scan(&n)
	return n, err
}

func (s *Store) TotalBooksCount(ctx context.Context) (int, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var n int
	err := s.readDB.QueryRowContext(ctx, `SELECT count(*) FROM books`).Scan(&n)
	return n, err
}

func (s *Store) GetMeta(ctx context.Context, key, def string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var v string
	if err := s.readDB.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, key).Scan(&v); err != nil {
		return def
	}
	return v
}

func (s *Store) SetMeta(ctx context.Context, key, value string) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, err := s.db.ExecContext(ctx, `INSERT INTO meta (key, value) VALUES (?, ?)
		ON CONFLICT (key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

// SetCatalogSource records the imported INPX basename and content fingerprint.
func (s *Store) SetCatalogSource(ctx context.Context, filename, fingerprint, collectionName string) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return db.WithTx(ctx, s.db, func(tx *sql.Tx) error {
		set := func(k, v string) error {
			_, err := tx.ExecContext(ctx, `INSERT INTO meta (key, value) VALUES (?, ?)
				ON CONFLICT (key) DO UPDATE SET value = excluded.value`, k, v)
			return err
		}
		if err := set("inpx_filename", filename); err != nil {
			return err
		}
		if err := set("inpx_sha256", fingerprint); err != nil {
			return err
		}
		if collectionName != "" {
			return set("collection_name", collectionName)
		}
		return nil
	})
}

func (s *Store) ClearCatalogSource(ctx context.Context) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return db.WithTx(ctx, s.db, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM meta WHERE key IN ('inpx_filename', 'inpx_sha256')`)
		return err
	})
}
