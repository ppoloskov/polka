package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"unicode"

	"github.com/vestigiumincaligne/polka/internal/db"
)

const idChunkSize = 500

// AuthorRef identifies a book's author in list responses.
type AuthorRef struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// Book is a book-list row in the format expected by the frontend.
type Book struct {
	ID          int64
	Title       string
	AuthorNames string
	AuthorIDs   []int64
	Authors     []AuthorRef
	SeriesTitle string
	SeqNumber   int
	Year        int
	LibRate     float64
	Ext         string
	Size        int64
	Lang        string
}

// BookFile holds the data needed to serve a book file.
type BookFile struct {
	ID          int64
	Title       string
	AuthorNames string
	SeriesTitle string
	SeqNumber   int
	Folder      string
	File        string
	Ext         string
	Size        int64
}

// BookDetails is the full book card.
type BookDetails struct {
	Book
	File    string
	Folder  string
	Authors []AuthorName
	Series  []SeriesRef
	Genres  []string
}

type SeriesRef struct {
	ID        int64
	Title     string
	SeqNumber int
}

type AuthorEntry struct {
	ID    int64
	Name  string
	Books int
}

type SeriesEntry struct {
	ID    int64
	Title string
	Books int
}

type Shelf struct {
	ID      string
	Title   string
	Books   []Book
	HasMore bool
}

type GenreCount struct {
	Code  string
	Books int
}

type SearchStats struct {
	BookTitles, Authors, BookSeries int
}

var ErrNotFound = errors.New("not found")

const bookColumns = `
	b.id,
	b.title,
	b.authors_json,
	coalesce(s.title, ''),
	coalesce(b.series_num, 0),
	coalesce(b.year, 0),
	b.lib_rate,
	b.ext,
	b.size,
	coalesce(b.lang, '')`

const bookFrom = ` FROM books b LEFT JOIN series s ON s.id = b.series_id`

func applyAuthorsJSON(b *Book, raw string) {
	if raw == "" || raw == "[]" {
		return
	}
	var refs []AuthorRef
	if err := json.Unmarshal([]byte(raw), &refs); err != nil || len(refs) == 0 {
		return
	}
	b.Authors = refs
	b.AuthorIDs = make([]int64, len(refs))
	names := make([]string, len(refs))
	for i, r := range refs {
		b.AuthorIDs[i] = r.ID
		names[i] = r.Name
	}
	b.AuthorNames = strings.Join(names, ", ")
}

func authorNamesFromJSON(raw string) string {
	var b Book
	applyAuthorsJSON(&b, raw)
	return b.AuthorNames
}

func scanBookRow(rows *sql.Rows) (Book, error) {
	var b Book
	var authorsJSON string
	if err := rows.Scan(&b.ID, &b.Title, &authorsJSON, &b.SeriesTitle,
		&b.SeqNumber, &b.Year, &b.LibRate, &b.Ext, &b.Size, &b.Lang); err != nil {
		return b, err
	}
	applyAuthorsJSON(&b, authorsJSON)
	return b, nil
}

func (s *Store) queryBooks(ctx context.Context, where, order string, limit, offset int, args ...any) ([]Book, error) {
	q := `SELECT` + bookColumns + bookFrom + ` WHERE b.deleted = 0`
	if where != "" {
		q += ` AND ` + where
	}
	if order != "" {
		q += ` ORDER BY ` + order
	}
	if limit > 0 {
		q += fmt.Sprintf(` LIMIT %d OFFSET %d`, limit, offset)
	}
	return s.scanBooks(ctx, q, args...)
}

func (s *Store) scanBooks(ctx context.Context, q string, args ...any) ([]Book, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return db.QueryAll(ctx, s.readDB, q, scanBookRow, args...)
}

// ftsQuery turns user input into a safe prefix FTS5 expression.
func ftsQuery(input, column string) string {
	var terms []string
	for _, tok := range strings.FieldsFunc(input, func(r rune) bool { return !isWordRune(r) }) {
		tok = strings.ReplaceAll(tok, `"`, "")
		if tok == "" {
			continue
		}
		term := `"` + tok + `"*`
		if column != "" {
			term = column + `:` + term
		}
		if alt := strings.NewReplacer("ё", "е", "Ё", "Е").Replace(tok); alt != tok {
			altTerm := `"` + alt + `"*`
			if column != "" {
				altTerm = column + `:` + altTerm
			}
			term = `(` + term + ` OR ` + altTerm + `)`
		}
		terms = append(terms, term)
	}
	return strings.Join(terms, " AND ")
}

func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r)
}

// --- Search ---

func (s *Store) SearchStats(ctx context.Context, query string) (SearchStats, error) {
	var st SearchStats
	titleQ, plainQ := ftsQuery(query, "title"), ftsQuery(query, "")
	if plainQ == "" {
		return st, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.readDB.QueryRowContext(ctx,
		`SELECT count(*) FROM book_search WHERE book_search MATCH ?`, titleQ).Scan(&st.BookTitles); err != nil {
		return st, err
	}
	if err := s.readDB.QueryRowContext(ctx,
		`SELECT count(*) FROM authors_search WHERE authors_search MATCH ?`, plainQ).Scan(&st.Authors); err != nil {
		return st, err
	}
	if err := s.readDB.QueryRowContext(ctx,
		`SELECT count(*) FROM series_search WHERE series_search MATCH ?`, plainQ).Scan(&st.BookSeries); err != nil {
		return st, err
	}
	return st, nil
}

func (s *Store) SearchTitles(ctx context.Context, query string, limit int) ([]Book, error) {
	q := ftsQuery(query, "title")
	if q == "" {
		return nil, nil
	}
	return s.rankedSearch(ctx, q, limit, 0)
}

func (s *Store) SearchBooks(ctx context.Context, query string, limit, offset int) ([]Book, error) {
	q := ftsQuery(query, "")
	if q == "" {
		return nil, nil
	}
	return s.rankedSearch(ctx, q, limit, offset)
}

// rankedSearch runs a single FTS5 query ordered by BM25 rank with rating tie-breaking.
func (s *Store) rankedSearch(ctx context.Context, ftsQ string, limit, offset int) ([]Book, error) {
	return s.scanBooks(ctx, `SELECT`+bookColumns+`
		FROM (SELECT rowid, rank FROM book_search WHERE book_search MATCH ? ORDER BY rank LIMIT ? OFFSET ?) m
		JOIN books b ON b.id = m.rowid
		LEFT JOIN series s ON s.id = b.series_id
		WHERE b.deleted = 0
		ORDER BY m.rank, b.lib_rate DESC, b.id`, ftsQ, limit, offset)
}

func (s *Store) SearchAuthors(ctx context.Context, query string, limit int) ([]AuthorEntry, error) {
	q := ftsQuery(query, "")
	if q == "" {
		return nil, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return db.QueryAll(ctx, s.readDB, `
		SELECT a.id, trim(a.last_name || ' ' || a.first_name || ' ' || a.middle_name),
		       (SELECT count(*) FROM book_authors ba JOIN books b ON b.id = ba.book_id
		        WHERE ba.author_id = a.id AND b.deleted = 0)
		FROM authors a
		WHERE a.id IN (SELECT rowid FROM authors_search WHERE authors_search MATCH ?)
		ORDER BY a.last_name, a.first_name LIMIT ?`,
		func(r *sql.Rows) (AuthorEntry, error) {
			var e AuthorEntry
			return e, r.Scan(&e.ID, &e.Name, &e.Books)
		}, q, limit)
}

func (s *Store) SearchSeries(ctx context.Context, query string, limit int) ([]SeriesEntry, error) {
	q := ftsQuery(query, "")
	if q == "" {
		return nil, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return db.QueryAll(ctx, s.readDB, `
		SELECT s.id, s.title,
		       (SELECT count(*) FROM book_series bs JOIN books b ON b.id = bs.book_id
		         WHERE bs.series_id = s.id AND b.deleted = 0)
		FROM series s
		WHERE s.id IN (SELECT rowid FROM series_search WHERE series_search MATCH ?)
		ORDER BY s.title LIMIT ?`,
		func(r *sql.Rows) (SeriesEntry, error) {
			var e SeriesEntry
			return e, r.Scan(&e.ID, &e.Title, &e.Books)
		}, q, limit)
}

func (s *Store) AuthorBooks(ctx context.Context, authorID int64) ([]Book, string, error) {
	s.mu.RLock()
	var name string
	err := s.readDB.QueryRowContext(ctx,
		`SELECT trim(last_name || ' ' || first_name || ' ' || middle_name) FROM authors WHERE id = ?`,
		authorID).Scan(&name)
	s.mu.RUnlock()
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", ErrNotFound
	}
	if err != nil {
		return nil, "", err
	}
	books, err := s.scanBooks(ctx, `SELECT`+bookColumns+`
		FROM book_authors ba
		JOIN books b ON b.id = ba.book_id AND b.deleted = 0
		LEFT JOIN series s ON s.id = b.series_id
		WHERE ba.author_id = ?
		ORDER BY coalesce(s.title, ''), coalesce(b.series_num, 0), b.title`, authorID)
	return books, name, err
}

func (s *Store) SeriesBooks(ctx context.Context, seriesID int64) ([]Book, string, error) {
	s.mu.RLock()
	var title string
	err := s.readDB.QueryRowContext(ctx, `SELECT title FROM series WHERE id = ?`, seriesID).Scan(&title)
	s.mu.RUnlock()
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", ErrNotFound
	}
	if err != nil {
		return nil, "", err
	}
	books, err := s.scanBooks(ctx, `SELECT
		b.id, b.title, b.authors_json, s.title, bs.series_num,
		coalesce(b.year, 0), b.lib_rate, b.ext, b.size, coalesce(b.lang, '')
		FROM book_series bs
		JOIN books b ON b.id = bs.book_id AND b.deleted = 0
		JOIN series s ON s.id = bs.series_id
		WHERE bs.series_id = ?
		ORDER BY CASE WHEN bs.series_num = 0 THEN 1 ELSE 0 END, bs.series_num, b.title`, seriesID)
	return books, title, err
}

// --- Shelves ---

func (s *Store) HomeShelves(ctx context.Context, limit int) ([]Shelf, error) {
	var shelves []Shelf
	for _, id := range []string{"newest", "top_rated", "well_curated"} {
		books, _, err := s.ShelfBooks(ctx, id, limit, 0)
		if err != nil {
			return nil, err
		}
		shelves = append(shelves, Shelf{ID: id, Books: books, HasMore: len(books) == limit})
	}
	return shelves, nil
}

func (s *Store) ShelfBooks(ctx context.Context, shelfID string, limit, offset int) ([]Book, string, error) {
	if code, isGenre := strings.CutPrefix(shelfID, "genre_"); isGenre {
		s.mu.RLock()
		var genreID int64
		var title string
		err := s.readDB.QueryRowContext(ctx,
			`SELECT id, coalesce(nullif(name, ''), code) FROM genres WHERE code = ?`, code).Scan(&genreID, &title)
		s.mu.RUnlock()
		if errors.Is(err, sql.ErrNoRows) {
			return nil, "", ErrNotFound
		}
		if err != nil {
			return nil, "", err
		}
		books, err := s.queryBooks(ctx,
			`b.id IN (SELECT book_id FROM book_genres WHERE genre_id = ?)`, `b.id`, limit, offset, genreID)
		return books, title, err
	}
	switch shelfID {
	case "newest":
		books, err := s.queryBooks(ctx, "", `b.added DESC, b.id DESC`, limit, offset)
		return books, "", err
	case "top_rated":
		books, err := s.queryBooks(ctx, `b.lib_rate >= 4`, `b.lib_rate DESC, b.id DESC`, limit, offset)
		return books, "", err
	case "well_curated":
		books, err := s.queryBooks(ctx, `b.lib_rate BETWEEN 1 AND 3`, `b.lib_rate DESC, b.id DESC`, limit, offset)
		return books, "", err
	default:
		return nil, "", ErrNotFound
	}
}

// CatalogShelves picks random genre shelves using O(1) indexed seeks over
// idx_book_genres_genre (genre_id, book_id) and materialized genre_counts.
func (s *Store) CatalogShelves(ctx context.Context, count, limit int) ([]Shelf, error) {
	if count <= 0 || limit <= 0 {
		return nil, nil
	}
	type genre struct {
		id    int64
		code  string
		title string
	}
	s.mu.RLock()
	picked, err := db.QueryAll(ctx, s.readDB, `
		SELECT g.id, g.code, coalesce(nullif(g.name, ''), g.code)
		FROM genre_counts gc JOIN genres g ON g.id = gc.genre_id
		WHERE gc.count > 0 ORDER BY random() LIMIT ?`,
		func(r *sql.Rows) (genre, error) {
			var g genre
			return g, r.Scan(&g.id, &g.code, &g.title)
		}, count)
	s.mu.RUnlock()
	if err != nil {
		return nil, err
	}

	poolSize := max(limit*4, 32)
	var shelves []Shelf
	for _, g := range picked {
		ids, err := s.sampleGenreBookIDs(ctx, g.id, limit, poolSize)
		if err != nil || len(ids) == 0 {
			if err != nil {
				return nil, err
			}
			continue
		}
		books, err := s.BooksByIDs(ctx, ids)
		if err != nil || len(books) == 0 {
			if err != nil {
				return nil, err
			}
			continue
		}
		shelves = append(shelves, Shelf{
			ID: "genre_" + g.code, Title: g.title, Books: books, HasMore: len(books) == limit,
		})
	}
	return shelves, nil
}

func (s *Store) sampleGenreBookIDs(ctx context.Context, genreID int64, limit, poolSize int) ([]int64, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var minID, maxID sql.NullInt64
	if err := s.readDB.QueryRowContext(ctx,
		`SELECT min(book_id), max(book_id) FROM book_genres WHERE genre_id = ?`, genreID).Scan(&minID, &maxID); err != nil {
		return nil, err
	}
	if !minID.Valid || !maxID.Valid {
		return nil, nil
	}
	pivot := minID.Int64
	if maxID.Int64 > minID.Int64 {
		pivot += rand.Int64N(maxID.Int64 - minID.Int64 + 1)
	}
	fetch := func(op string, n int) ([]int64, error) {
		return db.QueryAll(ctx, s.readDB, `
			SELECT bg.book_id FROM book_genres bg
			JOIN books b ON b.id = bg.book_id AND b.deleted = 0
			WHERE bg.genre_id = ? AND bg.book_id `+op+` ?
			ORDER BY bg.book_id LIMIT ?`,
			func(r *sql.Rows) (int64, error) { var id int64; return id, r.Scan(&id) }, genreID, pivot, n)
	}
	ids, err := fetch(">=", poolSize)
	if err != nil {
		return nil, err
	}
	if len(ids) < limit && pivot > minID.Int64 {
		more, err := fetch("<", poolSize-len(ids))
		if err != nil {
			return nil, err
		}
		ids = append(ids, more...)
	}
	rand.Shuffle(len(ids), func(i, j int) { ids[i], ids[j] = ids[j], ids[i] })
	if len(ids) > limit {
		ids = ids[:limit]
	}
	return ids, nil
}

// --- OPDS & Details ---

func (s *Store) GenresWithCounts(ctx context.Context) ([]GenreCount, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return db.QueryAll(ctx, s.readDB, `
		SELECT g.code, gc.count
		FROM genre_counts gc JOIN genres g ON g.id = gc.genre_id
		WHERE gc.count > 0
		ORDER BY gc.count DESC, g.code`,
		func(r *sql.Rows) (GenreCount, error) {
			var g GenreCount
			return g, r.Scan(&g.Code, &g.Books)
		})
}

func (s *Store) BookDetails(ctx context.Context, bookID int64) (*BookDetails, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var d BookDetails
	var authorsJSON string
	err := s.readDB.QueryRowContext(ctx, `SELECT`+bookColumns+`, b.file, fo.name`+bookFrom+`
		JOIN folders fo ON fo.id = b.folder_id
		WHERE b.id = ? AND b.deleted = 0`, bookID).Scan(
		&d.ID, &d.Title, &authorsJSON, &d.SeriesTitle, &d.SeqNumber, &d.Year,
		&d.LibRate, &d.Ext, &d.Size, &d.Lang, &d.File, &d.Folder)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	applyAuthorsJSON(&d.Book, authorsJSON)

	d.Authors, err = db.QueryAll(ctx, s.readDB, `
		SELECT a.id, a.last_name, a.first_name, a.middle_name
		FROM book_authors ba JOIN authors a ON a.id = ba.author_id
		WHERE ba.book_id = ? ORDER BY a.last_name`,
		func(r *sql.Rows) (AuthorName, error) {
			var a AuthorName
			return a, r.Scan(&a.ID, &a.Last, &a.First, &a.Middle)
		}, bookID)
	if err != nil {
		return nil, err
	}
	d.Series, err = db.QueryAll(ctx, s.readDB, `
		SELECT s.id, s.title, bs.series_num
		FROM book_series bs JOIN series s ON s.id = bs.series_id
		WHERE bs.book_id = ? ORDER BY bs.position, s.title`,
		func(r *sql.Rows) (SeriesRef, error) {
			var ref SeriesRef
			return ref, r.Scan(&ref.ID, &ref.Title, &ref.SeqNumber)
		}, bookID)
	if err != nil {
		return nil, err
	}
	d.Genres, err = db.QueryAll(ctx, s.readDB, `
		SELECT g.code FROM book_genres bg JOIN genres g ON g.id = bg.genre_id WHERE bg.book_id = ?`,
		func(r *sql.Rows) (string, error) { var c string; return c, r.Scan(&c) }, bookID)
	return &d, err
}

func (s *Store) SampleFolders(ctx context.Context, limit int) ([]string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return db.QueryAll(ctx, s.readDB, `
		SELECT f.name FROM folders f
		WHERE EXISTS (SELECT 1 FROM books b WHERE b.folder_id = f.id AND b.deleted = 0)
		LIMIT ?`,
		func(r *sql.Rows) (string, error) { var n string; return n, r.Scan(&n) }, limit)
}

func (s *Store) BookFile(ctx context.Context, bookID int64) (*BookFile, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var f BookFile
	var authorsJSON string
	err := s.readDB.QueryRowContext(ctx, `
		SELECT b.id, b.title, b.authors_json, coalesce(s.title, ''), coalesce(b.series_num, 0),
		       fo.name, b.file, b.ext, b.size
		FROM books b
		JOIN folders fo ON fo.id = b.folder_id
		LEFT JOIN series s ON s.id = b.series_id
		WHERE b.id = ? AND b.deleted = 0`, bookID).Scan(
		&f.ID, &f.Title, &authorsJSON, &f.SeriesTitle, &f.SeqNumber,
		&f.Folder, &f.File, &f.Ext, &f.Size)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	f.AuthorNames = authorNamesFromJSON(authorsJSON)
	return &f, nil
}

func (s *Store) AuthorsByPrefix(ctx context.Context, lo, hi string, limit, offset int) ([]AuthorEntry, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return db.QueryAll(ctx, s.readDB, `
		SELECT a.id, trim(a.last_name || ' ' || a.first_name || ' ' || a.middle_name),
		       (SELECT count(*) FROM book_authors ba JOIN books b ON b.id = ba.book_id
		        WHERE ba.author_id = a.id AND b.deleted = 0)
		FROM authors a WHERE a.last_name >= ? AND a.last_name < ?
		ORDER BY a.last_name, a.first_name LIMIT ? OFFSET ?`,
		func(r *sql.Rows) (AuthorEntry, error) {
			var e AuthorEntry
			return e, r.Scan(&e.ID, &e.Name, &e.Books)
		}, lo, hi, limit, offset)
}

func (s *Store) SeriesByPrefix(ctx context.Context, lo, hi string, limit, offset int) ([]SeriesEntry, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return db.QueryAll(ctx, s.readDB, `
		SELECT s.id, s.title,
		       (SELECT count(*) FROM book_series bs JOIN books b ON b.id = bs.book_id
		         WHERE bs.series_id = s.id AND b.deleted = 0)
		FROM series s WHERE s.title >= ? AND s.title < ?
		ORDER BY s.title LIMIT ? OFFSET ?`,
		func(r *sql.Rows) (SeriesEntry, error) {
			var e SeriesEntry
			return e, r.Scan(&e.ID, &e.Title, &e.Books)
		}, lo, hi, limit, offset)
}

func uniqueIDs(ids []int64) []int64 {
	seen := make(map[int64]struct{}, len(ids))
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if _, ok := seen[id]; !ok {
			seen[id] = struct{}{}
			out = append(out, id)
		}
	}
	return out
}

// BooksByIDs returns books in the order of ids (chunked to avoid SQLite bind limits).
func (s *Store) BooksByIDs(ctx context.Context, ids []int64) ([]Book, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	unique := uniqueIDs(ids)
	byID := make(map[int64]Book, len(unique))
	for chunk := range slices.Chunk(unique, idChunkSize) {
		books, err := s.queryBooks(ctx, `b.id IN (`+placeholders(len(chunk))+`)`, "", 0, 0, idsToArgs(chunk)...)
		if err != nil {
			return nil, err
		}
		for _, b := range books {
			byID[b.ID] = b
		}
	}
	ordered := make([]Book, 0, len(ids))
	for _, id := range ids {
		if b, ok := byID[id]; ok {
			ordered = append(ordered, b)
		}
	}
	return ordered, nil
}

// BookFilesByIDs returns files of existing books for bulk serving (chunked).
func (s *Store) BookFilesByIDs(ctx context.Context, ids []int64) ([]BookFile, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	var files []BookFile
	for chunk := range slices.Chunk(uniqueIDs(ids), idChunkSize) {
		part, err := db.QueryAll(ctx, s.readDB, `
			SELECT b.id, b.title, b.authors_json, coalesce(s.title, ''), coalesce(b.series_num, 0),
			       fo.name, b.file, b.ext, b.size
			FROM books b
			JOIN folders fo ON fo.id = b.folder_id
			LEFT JOIN series s ON s.id = b.series_id
			WHERE b.deleted = 0 AND b.id IN (`+placeholders(len(chunk))+`)`,
			func(r *sql.Rows) (BookFile, error) {
				var f BookFile
				var authorsJSON string
				if err := r.Scan(&f.ID, &f.Title, &authorsJSON, &f.SeriesTitle, &f.SeqNumber,
					&f.Folder, &f.File, &f.Ext, &f.Size); err != nil {
					return f, err
				}
				f.AuthorNames = authorNamesFromJSON(authorsJSON)
				return f, nil
			}, idsToArgs(chunk)...)
		if err != nil {
			return nil, err
		}
		files = append(files, part...)
	}
	return files, nil
}

// BookGenresByIDs returns genre codes for a set of books in a single chunked query.
func (s *Store) BookGenresByIDs(ctx context.Context, ids []int64) (map[int64][]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[int64][]string, len(ids))
	for chunk := range slices.Chunk(uniqueIDs(ids), idChunkSize) {
		rows, err := s.readDB.QueryContext(ctx, `
			SELECT bg.book_id, g.code
			FROM book_genres bg JOIN genres g ON g.id = bg.genre_id
			WHERE bg.book_id IN (`+placeholders(len(chunk))+`)
			ORDER BY bg.book_id, g.code`, idsToArgs(chunk)...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var bid int64
			var code string
			if err := rows.Scan(&bid, &code); err != nil {
				rows.Close()
				return nil, err
			}
			out[bid] = append(out[bid], code)
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return out, nil
}
