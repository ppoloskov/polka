// Package sqlitedrv opens SQLite databases using the pure-Go modernc.org/sqlite
// driver with consistent pragma options.
package sqlitedrv

import "database/sql"

// Options are common connection settings independent of the driver.
type Options struct {
	WAL         bool
	SyncNormal  bool
	BusyTimeout int // milliseconds
	ForeignKeys bool
	QueryOnly   bool
}

// Open opens the database with the settings, translating them into the driver's syntax.
func Open(path string, o Options) (*sql.DB, error) {
	return sql.Open(driverName, dsn(path, o))
}
