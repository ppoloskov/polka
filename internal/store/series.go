package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/vestigiumincaligne/polka/internal/db"
)

func (b *BookInput) seriesRefs() []SeriesRef {
	var refs []SeriesRef
	if b.Series != "" {
		refs = append(refs, SeriesRef{Title: b.Series, SeqNumber: b.SeriesNum})
	}
	refs = append(refs, b.SeriesList...)
	var out []SeriesRef
	seen := make(map[string]int)
	for _, ref := range refs {
		ref.Title = strings.TrimSpace(ref.Title)
		if ref.Title == "" {
			continue
		}
		ref.SeqNumber = max(0, ref.SeqNumber)
		if index, ok := seen[ref.Title]; ok {
			if out[index].SeqNumber == 0 {
				out[index].SeqNumber = ref.SeqNumber
			}
			continue
		}
		seen[ref.Title] = len(out)
		out = append(out, ref)
	}
	return out
}

func seriesTitles(refs []SeriesRef) string {
	titles := make([]string, 0, len(refs))
	for _, ref := range refs {
		titles = append(titles, ref.Title)
	}
	return strings.Join(titles, " ")
}

func (s *Store) BookSeries(ctx context.Context, bookID int64) ([]SeriesRef, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return db.QueryAll(ctx, s.readDB, `
		SELECT s.id, s.title, bs.series_num
		FROM book_series bs JOIN series s ON s.id = bs.series_id
		WHERE bs.book_id = ? ORDER BY bs.position, s.title`,
		func(r *sql.Rows) (SeriesRef, error) {
			var ref SeriesRef
			return ref, r.Scan(&ref.ID, &ref.Title, &ref.SeqNumber)
		}, bookID)
}

func addBookSeries(ctx context.Context, tx *sql.Tx, bookID int64, refs []SeriesRef) (bool, error) {
	changed := false
	for _, ref := range refs {
		id, err := lookupOrInsert(ctx, tx,
			`SELECT id FROM series WHERE title = ?`, `INSERT INTO series (title) VALUES (?)`,
			func(id int64) error {
				_, err := tx.ExecContext(ctx, `INSERT INTO series_search (rowid, title) VALUES (?, ?)`, id, ref.Title)
				return err
			}, ref.Title)
		if err != nil {
			return false, err
		}
		res, err := tx.ExecContext(ctx, `
			INSERT INTO book_series (book_id, series_id, series_num, position)
			VALUES (?, ?, ?, (SELECT coalesce(max(position) + 1, 0) FROM book_series WHERE book_id = ?))
			ON CONFLICT (book_id, series_id) DO UPDATE SET series_num = excluded.series_num
			WHERE excluded.series_num > 0 AND book_series.series_num != excluded.series_num`,
			bookID, id, ref.SeqNumber, bookID)
		if err != nil {
			return false, err
		}
		if n, err := res.RowsAffected(); err != nil {
			return false, err
		} else if n > 0 {
			changed = true
		}
	}
	return changed, nil
}

func (s *Store) AddBookSeries(ctx context.Context, bookID int64, refs []SeriesRef) error {
	refs = (&BookInput{SeriesList: refs}).seriesRefs()
	if len(refs) == 0 {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return db.WithTx(ctx, s.db, func(tx *sql.Tx) error {
		var exists int
		if err := tx.QueryRowContext(ctx, `SELECT 1 FROM books WHERE id = ?`, bookID).Scan(&exists); errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		changed, err := addBookSeries(ctx, tx, bookID, refs)
		if err != nil || !changed {
			return err
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE books SET
				series_id = coalesce(series_id, (SELECT series_id FROM book_series WHERE book_id = books.id ORDER BY position LIMIT 1)),
				series_num = nullif((SELECT series_num FROM book_series WHERE book_id = books.id
					AND (books.series_id IS NULL OR series_id = books.series_id) ORDER BY position LIMIT 1), 0)
			WHERE id = ?`, bookID); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `
			UPDATE book_search SET series = (
				SELECT group_concat(s.title, ' ') FROM book_series bs JOIN series s ON s.id = bs.series_id
				WHERE bs.book_id = ?
			) WHERE rowid = ?`, bookID, bookID)
		return err
	})
}
