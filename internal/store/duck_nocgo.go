//go:build !cgo

package store

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
)

const AnalyticalEngine = "sqlite-fallback"

func openAnalyticalDB(path string, _ analyticalDB) (*sql.DB, error) {
	dsn := path
	if dsn == "" {
		dsn = ":memory:"
	}
	if dsn != ":memory:" && !strings.HasPrefix(dsn, "file::memory:") {
		if dir := filepath.Dir(dsn); dir != "" && dir != "." {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return nil, err
			}
		}
		dsn = "file:" + filepath.ToSlash(dsn) + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)"
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

// analyticalSettings：SQLite 回退没有 DuckDB 的内存与线程设置，不打印。
func analyticalSettings(*sql.DB) string { return "" }
