package library

import (
	"archive/zip"
	"os"
	"path/filepath"
	"testing"
)

func BenchmarkPooled7zOpen(b *testing.B) {
	lib := New(filepath.Join("testdata"))
	defer lib.Close()
	b.ResetTimer()
	for b.Loop() {
		rc, _, err := lib.Open("books.7z", "1", "fb2")
		if err != nil {
			b.Fatal(err)
		}
		_ = rc.Close()
	}
}

func BenchmarkCachedCover(b *testing.B) {
	dir := b.TempDir()
	zf, err := os.Create(filepath.Join(dir, "books.zip"))
	if err != nil {
		b.Fatal(err)
	}
	zw := zip.NewWriter(zf)
	w, _ := zw.Create("1.fb2")
	_, _ = w.Write([]byte(testFB2))
	_ = zw.Close()
	_ = zf.Close()

	lib := New(dir)
	defer lib.Close()
	b.ResetTimer()
	for b.Loop() {
		if _, _, err := lib.Cover(1, "books.zip", "1", "fb2"); err != nil {
			b.Fatal(err)
		}
	}
}
