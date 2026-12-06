package store

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
)

func seedBenchStore(b *testing.B, n int) *Store {
	b.Helper()
	dir := b.TempDir()
	st, err := Open(filepath.Join(dir, "bench.db"))
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { st.Close() })

	ctx := context.Background()
	im, err := st.NewImport(ctx)
	if err != nil {
		b.Fatal(err)
	}
	genres := []string{"sf", "sf_fantasy", "det_classic", "prose_classic", "nonf_biography", "sci_history", "children", "poetry"}
	for i := 1; i <= n; i++ {
		if err := im.Add(&BookInput{
			Title:   fmt.Sprintf("Book Title %d Adventures", i),
			Authors: []AuthorName{{Last: fmt.Sprintf("Author%d", i%200), First: "Ivan"}},
			Genres:  []string{genres[i%len(genres)], genres[(i+3)%len(genres)]},
			Folder:  fmt.Sprintf("archive-%02d.zip", i%10),
			File:    fmt.Sprintf("book-%d", i),
			Ext:     "fb2",
			Size:    100_000,
			Lang:    "ru",
			Added:   fmt.Sprintf("2025-01-%02d", (i%28)+1),
			Rate:    float64((i % 5) + 1),
		}); err != nil {
			b.Fatal(err)
		}
	}
	if _, err := im.Finish(); err != nil {
		b.Fatal(err)
	}
	return st
}

func BenchmarkGenresWithCounts(b *testing.B) {
	st := seedBenchStore(b, 2000)
	ctx := context.Background()
	b.ResetTimer()
	for b.Loop() {
		if _, err := st.GenresWithCounts(ctx); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkCatalogShelves(b *testing.B) {
	st := seedBenchStore(b, 2000)
	ctx := context.Background()
	b.ResetTimer()
	for b.Loop() {
		if _, err := st.CatalogShelves(ctx, 6, 12); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSimilarBooks(b *testing.B) {
	st := seedBenchStore(b, 2000)
	ctx := context.Background()
	b.ResetTimer()
	for b.Loop() {
		if _, err := st.SimilarBooks(ctx, 1, 10); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSearchBooks(b *testing.B) {
	st := seedBenchStore(b, 2000)
	ctx := context.Background()
	b.ResetTimer()
	for b.Loop() {
		if _, err := st.SearchBooks(ctx, "Adventures", 20, 0); err != nil {
			b.Fatal(err)
		}
	}
}
