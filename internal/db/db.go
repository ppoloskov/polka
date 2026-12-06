// Package db provides shared SQLite connection profiles, safe URI-escaped DSNs,
// transaction helpers, and generic row scanning for all Polka databases.
package db

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"path/filepath"
	"runtime"
	"strings"

	_ "modernc.org/sqlite"
)

const DriverName = "sqlite"

// Options controls SQLite PRAGMAs applied on every connection.
type Options struct {
	WAL         bool
	SyncNormal  bool
	BusyTimeout int // milliseconds
	ForeignKeys bool
	QueryOnly   bool
	Bulk        bool // unjournaled exclusive mode for staging builds
	CacheKB     int  // negative SQLite cache_size in KiB (e.g. 65536 = 64 MiB)
	MmapBytes   int64
	TempMemory  bool
}

// DSN builds a properly URI-escaped SQLite connection string.
func DSN(path string, o Options) string {
	var p []string
	switch {
	case o.Bulk:
		p = append(p, "_pragma=journal_mode(OFF)", "_pragma=synchronous(OFF)", "_pragma=locking_mode(EXCLUSIVE)")
	case o.QueryOnly:
		p = append(p, "_pragma=query_only(ON)")
	default:
		if o.WAL {
			p = append(p, "_pragma=journal_mode(WAL)")
		}
		if o.SyncNormal {
			p = append(p, "_pragma=synchronous(NORMAL)")
		}
	}
	if o.BusyTimeout > 0 {
		p = append(p, fmt.Sprintf("_pragma=busy_timeout(%d)", o.BusyTimeout))
	}
	if o.ForeignKeys {
		p = append(p, "_pragma=foreign_keys(ON)")
	}
	if o.TempMemory {
		p = append(p, "_pragma=temp_store(MEMORY)")
	}
	if o.CacheKB > 0 {
		p = append(p, fmt.Sprintf("_pragma=cache_size(-%d)", o.CacheKB))
	}
	if o.MmapBytes > 0 {
		p = append(p, fmt.Sprintf("_pragma=mmap_size(%d)", o.MmapBytes))
	}
	q := strings.Join(p, "&")

	if path == "" || path == ":memory:" {
		if q == "" {
			return path
		}
		return "file:" + path + "?" + q
	}
	if strings.HasPrefix(path, "file:") {
		if q == "" {
			return path
		}
		if strings.Contains(path, "?") {
			return path + "&" + q
		}
		return path + "?" + q
	}
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(path), RawQuery: q}
	return u.String()
}

// Open opens a SQLite database with the given pragma options.
func Open(path string, o Options) (*sql.DB, error) {
	return sql.Open(DriverName, DSN(path, o))
}

// OpenRW opens a serialized WAL read-write pool (1 connection).
func OpenRW(path string) (*sql.DB, error) {
	d, err := Open(path, Options{
		WAL: true, SyncNormal: true, BusyTimeout: 10000, ForeignKeys: true,
		TempMemory: true, CacheKB: 32768,
	})
	if err != nil {
		return nil, err
	}
	d.SetMaxOpenConns(1)
	return d, nil
}

// OpenRO opens a concurrent query-only WAL reader pool sized to CPU count.
func OpenRO(path string) (*sql.DB, error) {
	d, err := Open(path, Options{
		QueryOnly: true, BusyTimeout: 10000, ForeignKeys: true,
		TempMemory: true, CacheKB: 65536, MmapBytes: 256 << 20,
	})
	if err != nil {
		return nil, err
	}
	d.SetMaxOpenConns(max(2, runtime.NumCPU()))
	return d, nil
}

// OpenBulk opens a fast unjournaled exclusive connection for building staging DBs.
func OpenBulk(path string) (*sql.DB, error) {
	d, err := Open(path, Options{
		Bulk: true, BusyTimeout: 10000, TempMemory: true, CacheKB: 131072,
	})
	if err != nil {
		return nil, err
	}
	d.SetMaxOpenConns(1)
	return d, nil
}

// WithTx executes fn inside a transaction, rolling back on error.
func WithTx(ctx context.Context, d *sql.DB, fn func(*sql.Tx) error) error {
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// Queryer is satisfied by *sql.DB and *sql.Tx.
type Queryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// QueryAll runs query and scans every row with scan into a typed slice.
func QueryAll[T any](ctx context.Context, q Queryer, query string, scan func(*sql.Rows) (T, error), args ...any) ([]T, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []T
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
