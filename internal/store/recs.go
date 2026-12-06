package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/vestigiumincaligne/polka/internal/db"
)

// SimilarBooks picks books similar to bookID using rarest-genre-first bounded
// candidate selection (avoiding huge genre CTE scans) plus shared keywords/authors.
func (s *Store) SimilarBooks(ctx context.Context, bookID int64, limit int) ([]Book, error) {
	if limit <= 0 {
		return nil, nil
	}
	return s.scanBooks(ctx, `
		WITH target AS (
			SELECT id, series_id FROM books WHERE id = ? AND deleted = 0
		),
		rarest_genres AS (
			SELECT bg.genre_id FROM book_genres bg
			LEFT JOIN genre_counts gc ON gc.genre_id = bg.genre_id
			WHERE bg.book_id = ?
			ORDER BY coalesce(gc.count, 9999999) ASC LIMIT 2
		),
		cand AS (
			SELECT bk2.book_id AS id, count(*) * 5 AS score
			FROM book_keywords bk1
			JOIN book_keywords bk2 ON bk2.keyword_id = bk1.keyword_id AND bk2.book_id != ?
			WHERE bk1.book_id = ?
			GROUP BY bk2.book_id
			UNION ALL
			SELECT ba2.book_id AS id, 3 AS score
			FROM book_authors ba1
			JOIN book_authors ba2 ON ba2.author_id = ba1.author_id AND ba2.book_id != ?
			WHERE ba1.book_id = ?
			UNION ALL
			SELECT bg2.book_id AS id, 2 AS score
			FROM rarest_genres rg
			JOIN book_genres bg2 ON bg2.genre_id = rg.genre_id AND bg2.book_id != ?
			LIMIT 400
		),
		ranked AS (
			SELECT id, sum(score) AS score FROM cand GROUP BY id
		)
		SELECT`+bookColumns+`
		FROM ranked r
		JOIN books b ON b.id = r.id AND b.deleted = 0
		LEFT JOIN series s ON s.id = b.series_id
		JOIN target t
		WHERE (t.series_id IS NULL OR b.series_id IS NULL OR b.series_id != t.series_id)
		ORDER BY r.score + b.lib_rate * 0.5 DESC, b.id DESC
		LIMIT ?`,
		bookID, bookID, bookID, bookID, bookID, bookID, bookID, limit)
}

// SeriesContinuations returns the next unread book in series for seedIDs.
func (s *Store) SeriesContinuations(ctx context.Context, seedIDs, excludeIDs []int64, limit int) ([]Book, error) {
	if len(seedIDs) == 0 || limit <= 0 {
		return nil, nil
	}
	q := fmt.Sprintf(`
		WITH seeds AS (
			SELECT bs.series_id, max(bs.series_num) AS last_num
			FROM book_series bs
			WHERE bs.book_id IN (%s) AND bs.series_num > 0
			GROUP BY bs.series_id
		)
		SELECT DISTINCT b.id
		FROM seeds
		JOIN book_series bs ON bs.series_id = seeds.series_id AND bs.series_num > 0
		JOIN books b ON b.id = bs.book_id AND b.deleted = 0
		WHERE bs.series_num = (
			SELECT min(bs2.series_num)
			FROM book_series bs2
			JOIN books b2 ON b2.id = bs2.book_id AND b2.deleted = 0
			WHERE bs2.series_id = seeds.series_id
				AND bs2.series_num > seeds.last_num
				%s
		)
		%s
		LIMIT %d`,
		placeholders(len(seedIDs)),
		notInClause("b2.id", len(excludeIDs)),
		notInClause("b.id", len(excludeIDs)),
		limit)

	args := append(idsToArgs(seedIDs), idsToArgs(excludeIDs)...)
	args = append(args, idsToArgs(excludeIDs)...)
	ids, err := s.queryIDs(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	return s.BooksByIDs(ctx, ids)
}

// RecommendForUser interleaves unread books by favorite authors and favorite genres.
func (s *Store) RecommendForUser(ctx context.Context, seedIDs, excludeIDs []int64, limit int) ([]Book, error) {
	if len(seedIDs) == 0 || limit <= 0 {
		return nil, nil
	}
	half := limit/2 + 1
	excl := uniqueIDs(append(append([]int64{}, seedIDs...), excludeIDs...))

	qAuthors := fmt.Sprintf(`
		WITH seed_authors AS (SELECT DISTINCT author_id FROM book_authors WHERE book_id IN (%s))
		SELECT DISTINCT b.id FROM book_authors ba
		JOIN seed_authors USING (author_id)
		JOIN books b ON b.id = ba.book_id AND b.deleted = 0
		WHERE 1=1 %s
		ORDER BY b.lib_rate DESC, b.id DESC LIMIT %d`,
		placeholders(len(seedIDs)), notInClause("b.id", len(excl)), half)
	args := append(idsToArgs(seedIDs), idsToArgs(excl)...)
	byAuthor, err := s.queryIDs(ctx, qAuthors, args...)
	if err != nil {
		return nil, err
	}

	qGenres := fmt.Sprintf(`
		WITH fav_genres AS (
			SELECT genre_id FROM book_genres WHERE book_id IN (%s)
			GROUP BY genre_id ORDER BY count(*) DESC LIMIT 4
		)
		SELECT b.id FROM books b
		WHERE b.lib_rate >= 4 AND b.deleted = 0
			AND b.id IN (SELECT book_id FROM book_genres JOIN fav_genres USING (genre_id))
			%s
		ORDER BY b.lib_rate DESC, b.id DESC LIMIT %d`,
		placeholders(len(seedIDs)), notInClause("b.id", len(excl)), half)
	byGenre, err := s.queryIDs(ctx, qGenres, args...)
	if err != nil {
		return nil, err
	}

	seen := map[int64]bool{}
	var ids []int64
	for i := 0; i < len(byAuthor) || i < len(byGenre); i++ {
		for _, src := range [][]int64{byAuthor, byGenre} {
			if i < len(src) && !seen[src[i]] {
				seen[src[i]] = true
				ids = append(ids, src[i])
			}
		}
	}
	if len(ids) > limit {
		ids = ids[:limit]
	}
	return s.BooksByIDs(ctx, ids)
}

// NormalizeISBN keeps only digits and X (the ISBN-10 check character).
func NormalizeISBN(s string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(s) {
		if (r >= '0' && r <= '9') || r == 'X' {
			b.WriteRune(r)
		}
	}
	n := b.String()
	if len(n) != 10 && len(n) != 13 {
		return ""
	}
	return n
}

func LooksLikeISBN(query string) bool {
	for _, r := range query {
		if !(r >= '0' && r <= '9') && r != 'x' && r != 'X' && r != '-' && r != ' ' {
			return false
		}
	}
	return NormalizeISBN(query) != ""
}

func (s *Store) SearchByISBN(ctx context.Context, isbn string) ([]Book, error) {
	n := NormalizeISBN(isbn)
	if n == "" {
		return nil, nil
	}
	return s.queryBooks(ctx, `b.isbn = ?`, `b.title`, 50, 0, n)
}

func (s *Store) SetBookISBN(ctx context.Context, bookID int64, isbn string) {
	if n := NormalizeISBN(isbn); n != "" {
		s.mu.RLock()
		defer s.mu.RUnlock()
		_, _ = s.db.ExecContext(ctx, `UPDATE books SET isbn = ? WHERE id = ? AND isbn = ''`, n, bookID)
	}
}

func (s *Store) MatchBook(ctx context.Context, title, author string) (*Book, error) {
	var lastNames []string
	if fields := strings.Fields(author); len(fields) > 0 {
		lastNames = append(lastNames, fields[0])
		if len(fields) > 1 {
			lastNames = append(lastNames, fields[len(fields)-1])
		}
	}
	matches, err := s.FindSimilar(ctx, title, nil)
	if err != nil || len(matches) == 0 {
		return nil, ErrNotFound
	}
	if len(lastNames) == 0 {
		return &matches[0], nil
	}
	for _, m := range matches {
		low := strings.ToLower(m.AuthorNames)
		for _, ln := range lastNames {
			if matchLastName(low, strings.ToLower(ln)) {
				return &m, nil
			}
		}
	}
	return nil, ErrNotFound
}

func matchLastName(authorNames, lastName string) bool {
	if strings.Contains(authorNames, lastName) {
		return true
	}
	runes := []rune(lastName)
	if len(runes) < 6 {
		return false
	}
	return strings.Contains(authorNames, string(runes[:len(runes)-2]))
}

func placeholders(n int) string {
	if n == 0 {
		return "NULL"
	}
	return strings.Repeat("?,", n-1) + "?"
}

func notInClause(col string, n int) string {
	if n == 0 {
		return ""
	}
	return fmt.Sprintf("AND %s NOT IN (%s)", col, placeholders(n))
}

func idsToArgs(ids []int64) []any {
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	return args
}

func (s *Store) queryIDs(ctx context.Context, q string, args ...any) ([]int64, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return db.QueryAll(ctx, s.readDB, q, func(r *sql.Rows) (int64, error) {
		var id int64
		return id, r.Scan(&id)
	}, args...)
}
