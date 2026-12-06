package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/vestigiumincaligne/polka/internal/db"
)

func lookupOrInsert(ctx context.Context, tx *sql.Tx, selectQ, insertQ string, afterInsert func(id int64) error, args ...any) (int64, error) {
	var id int64
	err := tx.QueryRowContext(ctx, selectQ, args...).Scan(&id)
	if err == nil {
		return id, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	res, err := tx.ExecContext(ctx, insertQ, args...)
	if err != nil {
		return 0, err
	}
	if id, err = res.LastInsertId(); err != nil {
		return 0, err
	}
	if afterInsert != nil {
		if err := afterInsert(id); err != nil {
			return 0, err
		}
	}
	return id, nil
}

func encodeAuthorsJSON(refs []AuthorRef) string {
	if len(refs) == 0 {
		return "[]"
	}
	sort.Slice(refs, func(i, j int) bool { return refs[i].ID < refs[j].ID })
	b, err := json.Marshal(refs)
	if err != nil {
		return "[]"
	}
	return string(b)
}

// AddBook adds a single book (web upload) with all relations, authors_json,
// genre_counts, and FTS5 indexes in one transaction.
func (s *Store) AddBook(ctx context.Context, b *BookInput) (int64, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var bookID int64
	err := db.WithTx(ctx, s.db, func(tx *sql.Tx) error {
		folderID, err := lookupOrInsert(ctx, tx,
			`SELECT id FROM folders WHERE name = ?`, `INSERT INTO folders (name) VALUES (?)`, nil, b.Folder)
		if err != nil {
			return err
		}

		series := b.seriesRefs()
		var primary SeriesRef
		if len(series) > 0 {
			primary = series[0]
		}
		var seriesID, seriesNum, year any
		if primary.Title != "" {
			id, err := lookupOrInsert(ctx, tx,
				`SELECT id FROM series WHERE title = ?`, `INSERT INTO series (title) VALUES (?)`,
				func(id int64) error {
					_, err := tx.ExecContext(ctx, `INSERT INTO series_search (rowid, title) VALUES (?, ?)`, id, primary.Title)
					return err
				}, primary.Title)
			if err != nil {
				return err
			}
			seriesID = id
		}
		if primary.SeqNumber > 0 {
			seriesNum = primary.SeqNumber
		}
		if b.Year > 0 {
			year = b.Year
		}
		bookID, err = allocateBookID(ctx, tx)
		if err != nil {
			return err
		}

		_, err = tx.ExecContext(ctx, `
			INSERT INTO books (id, lib_id, title, series_id, series_num, folder_id, file, ext, size, lang, year, added, lib_rate, deleted, file_hash, content_hash, isbn)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?)`,
			bookID, b.LibID, b.Title, seriesID, seriesNum, folderID, b.File, b.Ext, b.Size, b.Lang, year, b.Added, b.Rate, b.FileHash, b.ContentHash, NormalizeISBN(b.ISBN))
		if err != nil {
			return err
		}

		if _, err := addBookSeries(ctx, tx, bookID, series); err != nil {
			return err
		}

		var authorNames []string
		var authorRefs []AuthorRef
		seenAuthors := map[int64]bool{}
		for _, a := range b.Authors {
			name := strings.TrimSpace(a.Last + " " + a.First + " " + a.Middle)
			authorNames = append(authorNames, name)
			id, err := lookupOrInsert(ctx, tx,
				`SELECT id FROM authors WHERE last_name = ? AND first_name = ? AND middle_name = ?`,
				`INSERT INTO authors (last_name, first_name, middle_name) VALUES (?, ?, ?)`,
				func(id int64) error {
					_, err := tx.ExecContext(ctx, `INSERT INTO authors_search (rowid, name) VALUES (?, ?)`, id, name)
					return err
				}, a.Last, a.First, a.Middle)
			if err != nil {
				return err
			}
			if !seenAuthors[id] {
				seenAuthors[id] = true
				authorRefs = append(authorRefs, AuthorRef{ID: id, Name: strings.TrimSpace(a.Last + " " + a.First)})
				if _, err := tx.ExecContext(ctx,
					`INSERT OR IGNORE INTO book_authors (book_id, author_id) VALUES (?, ?)`, bookID, id); err != nil {
					return err
				}
			}
		}
		if len(authorRefs) > 0 {
			if _, err := tx.ExecContext(ctx, `UPDATE books SET authors_json = ? WHERE id = ?`, encodeAuthorsJSON(authorRefs), bookID); err != nil {
				return err
			}
		}

		for _, g := range b.Genres {
			id, err := lookupOrInsert(ctx, tx,
				`SELECT id FROM genres WHERE code = ?`, `INSERT INTO genres (code) VALUES (?)`, nil, g)
			if err != nil {
				return err
			}
			res, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO book_genres (book_id, genre_id) VALUES (?, ?)`, bookID, id)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n > 0 {
				if _, err := tx.ExecContext(ctx, `INSERT INTO genre_counts (genre_id, count) VALUES (?, 1)
					ON CONFLICT (genre_id) DO UPDATE SET count = count + 1`, id); err != nil {
					return err
				}
			}
		}
		for _, k := range b.Keywords {
			id, err := lookupOrInsert(ctx, tx,
				`SELECT id FROM keywords WHERE name = ?`, `INSERT INTO keywords (name) VALUES (?)`, nil, k)
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO book_keywords (book_id, keyword_id) VALUES (?, ?)`, bookID, id); err != nil {
				return err
			}
		}

		_, err = tx.ExecContext(ctx,
			`INSERT INTO book_search (rowid, title, authors, series) VALUES (?, ?, ?, ?)`,
			bookID, b.Title, strings.Join(authorNames, " "), seriesTitles(series))
		return err
	})
	return bookID, err
}

// SetBookDeleted hides or restores a book, keeping genre_counts and FTS5 in sync.
func (s *Store) SetBookDeleted(ctx context.Context, bookID int64, deleted bool) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return db.WithTx(ctx, s.db, func(tx *sql.Tx) error {
		var wasDeleted int
		err := tx.QueryRowContext(ctx, `SELECT deleted FROM books WHERE id = ?`, bookID).Scan(&wasDeleted)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		want := boolToInt(deleted)
		if wasDeleted != want {
			if _, err := tx.ExecContext(ctx, `UPDATE books SET deleted = ? WHERE id = ?`, want, bookID); err != nil {
				return err
			}
			delta := 1
			if deleted {
				delta = -1
			}
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO genre_counts (genre_id, count)
				SELECT genre_id, max(0, ?) FROM book_genres WHERE book_id = ?
				ON CONFLICT (genre_id) DO UPDATE SET count = max(0, genre_counts.count + ?)`,
				delta, bookID, delta); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM book_search WHERE rowid = ?`, bookID); err != nil {
			return err
		}
		if !deleted {
			_, err = tx.ExecContext(ctx, `
				INSERT INTO book_search (rowid, title, authors, series)
				SELECT b.id, b.title,
				       coalesce((SELECT group_concat(trim(a.last_name || ' ' || a.first_name || ' ' || a.middle_name), ' ')
				                 FROM book_authors ba JOIN authors a ON a.id = ba.author_id
				                 WHERE ba.book_id = b.id), ''),
				       coalesce((SELECT group_concat(s.title, ' ') FROM book_series bs JOIN series s ON s.id = bs.series_id
				                  WHERE bs.book_id = b.id), '')
				FROM books b WHERE b.id = ?`, bookID)
			return err
		}
		return nil
	})
}

func (s *Store) Clear(ctx context.Context) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	tables := []string{
		"book_search", "authors_search", "series_search",
		"book_authors", "book_genres", "book_keywords", "book_series", "genre_counts",
		"books", "authors", "series", "genres", "keywords", "folders", "book_digests",
	}
	return db.WithTx(ctx, s.db, func(tx *sql.Tx) error {
		for _, table := range tables {
			if _, err := tx.ExecContext(ctx, `DELETE FROM `+table); err != nil {
				return fmt.Errorf("clear %s: %w", table, err)
			}
		}
		return nil
	})
}

// StableBookIDs returns old catalog IDs for unique normalized author/title pairs.
func (s *Store) StableBookIDs(ctx context.Context) (map[string]int64, int64, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.readDB.QueryContext(ctx, `
		SELECT b.id, b.title, a.last_name, a.first_name, a.middle_name
		FROM books b LEFT JOIN book_authors ba ON ba.book_id = b.id
		LEFT JOIN authors a ON a.id = ba.author_id
		ORDER BY b.id, a.last_name, a.first_name, a.middle_name`)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	ids, duplicates := make(map[string]int64), make(map[string]bool)
	var currentID, maxID int64
	var currentTitle string
	var authors []AuthorName
	flush := func() {
		if currentID == 0 {
			return
		}
		key := BookIdentity(currentTitle, authors)
		if key == "" || duplicates[key] {
			return
		}
		if _, ok := ids[key]; ok {
			delete(ids, key)
			duplicates[key] = true
			return
		}
		ids[key] = currentID
	}
	for rows.Next() {
		var id int64
		var title string
		var last, first, middle sql.NullString
		if err := rows.Scan(&id, &title, &last, &first, &middle); err != nil {
			return nil, 0, err
		}
		if currentID != id {
			flush()
			currentID, currentTitle, authors = id, title, authors[:0]
		}
		if last.Valid {
			authors = append(authors, AuthorName{Last: last.String, First: first.String, Middle: middle.String})
		}
		if id > maxID {
			maxID = id
		}
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	flush()
	return ids, maxID, nil
}

func (s *Store) FindByHash(ctx context.Context, column, hash string) (*Book, error) {
	if hash == "" {
		return nil, ErrNotFound
	}
	if column != "file_hash" && column != "content_hash" {
		return nil, fmt.Errorf("bad hash column %q", column)
	}
	books, err := s.queryBooks(ctx, `b.`+column+` = ?`, "", 1, 0, hash)
	if err != nil {
		return nil, err
	}
	if len(books) == 0 {
		return nil, ErrNotFound
	}
	return &books[0], nil
}

func (s *Store) SetBookDigest(ctx context.Context, digest string, bookID int64) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO book_digests (digest, book_id) VALUES (?, ?)
		ON CONFLICT (digest) DO UPDATE SET book_id = excluded.book_id`, digest, bookID)
	return err
}

func (s *Store) BookIDByDigest(ctx context.Context, digest string) (int64, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var id int64
	err := s.readDB.QueryRowContext(ctx, `SELECT book_id FROM book_digests WHERE digest = ?`, digest).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	return id, err
}

func normalizeForMatch(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if r == 'ё' {
			r = 'е'
		}
		if isWordRune(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func (s *Store) FindSimilar(ctx context.Context, title string, authorLastNames []string) ([]Book, error) {
	q := ftsQuery(title, "title")
	if q == "" {
		return nil, nil
	}
	candidates, err := s.queryBooks(ctx,
		`b.id IN (SELECT rowid FROM book_search WHERE book_search MATCH ? LIMIT 50)`, "", 0, 0, q)
	if err != nil {
		return nil, err
	}
	wantTitle := normalizeForMatch(title)
	wantAuthors := make(map[string]bool, len(authorLastNames))
	for _, a := range authorLastNames {
		if n := normalizeForMatch(a); n != "" {
			wantAuthors[n] = true
		}
	}
	var similar []Book
	for _, c := range candidates {
		if normalizeForMatch(c.Title) != wantTitle {
			continue
		}
		if len(wantAuthors) == 0 {
			similar = append(similar, c)
			continue
		}
		for _, ref := range c.Authors {
			if fields := strings.Fields(ref.Name); len(fields) > 0 && wantAuthors[normalizeForMatch(fields[0])] {
				similar = append(similar, c)
				break
			}
		}
	}
	return similar, nil
}
