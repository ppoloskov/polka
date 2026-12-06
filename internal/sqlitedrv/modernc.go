//go:build !android

package sqlitedrv

import "github.com/vestigiumincaligne/polka/internal/db"

const driverName = db.DriverName

func dsn(path string, o Options) string {
	return db.DSN(path, db.Options{
		WAL:         o.WAL,
		SyncNormal:  o.SyncNormal,
		BusyTimeout: o.BusyTimeout,
		ForeignKeys: o.ForeignKeys,
		QueryOnly:   o.QueryOnly,
	})
}
