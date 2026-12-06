package sqlitedrv

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDSNEscapingAndOptions(t *testing.T) {
	got := dsn("/tmp/dir#1/what?a%b/polka.db", Options{WAL: true, SyncNormal: true, BusyTimeout: 5000})
	if strings.Contains(got, "/dir#1/") || strings.Contains(got, "what?a%b") {
		t.Fatalf("dsn did not escape special characters: %q", got)
	}
	if !strings.Contains(got, "%23") || !strings.Contains(got, "%3F") || !strings.Contains(got, "%25") {
		t.Fatalf("dsn missing expected percent escapes: %q", got)
	}

	// QueryOnly must set query_only(ON) and omit journal_mode/synchronous.
	qOnly := dsn("/tmp/polka.db", Options{WAL: true, SyncNormal: true, QueryOnly: true, BusyTimeout: 1000})
	if !strings.Contains(qOnly, "_pragma=query_only(ON)") {
		t.Fatalf("QueryOnly missing pragma: %q", qOnly)
	}
	if strings.Contains(qOnly, "journal_mode") || strings.Contains(qOnly, "synchronous") {
		t.Fatalf("QueryOnly must not emit WAL or synchronous pragmas: %q", qOnly)
	}

	if got := dsn(":memory:", Options{QueryOnly: true}); got != "file::memory:?_pragma=query_only(ON)" {
		t.Fatalf("memory dsn = %q", got)
	}
	if got := dsn("", Options{}); got != "" {
		t.Fatalf("empty dsn = %q", got)
	}
}

func TestOpenSpecialPathAndQueryOnly(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "sub#dir?part%1")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(dir, "test#1.db")

	rw, err := Open(dbPath, Options{WAL: true, SyncNormal: true, BusyTimeout: 5000, ForeignKeys: true})
	if err != nil {
		t.Fatalf("open rw: %v", err)
	}
	if _, err := rw.Exec(`CREATE TABLE items (id INTEGER PRIMARY KEY, name TEXT); INSERT INTO items (name) VALUES ('ok')`); err != nil {
		rw.Close()
		t.Fatalf("init table: %v", err)
	}
	rw.Close()

	ro, err := Open(dbPath, Options{WAL: true, SyncNormal: true, QueryOnly: true, BusyTimeout: 5000})
	if err != nil {
		t.Fatalf("open query_only: %v", err)
	}
	defer ro.Close()

	var name string
	if err := ro.QueryRow(`SELECT name FROM items WHERE id = 1`).Scan(&name); err != nil || name != "ok" {
		t.Fatalf("read from query_only: %q, %v", name, err)
	}
	if _, err := ro.Exec(`INSERT INTO items (name) VALUES ('fail')`); err == nil {
		t.Fatal("expected write on query_only connection to fail")
	}
}
