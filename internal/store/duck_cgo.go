//go:build cgo

package store

/*
#cgo windows LDFLAGS: -pthread
*/
import "C"

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"

	_ "github.com/duckdb/duckdb-go/v2"
)

const AnalyticalEngine = "duckdb"

// memPct 是容器内存限制里分给这个库的比例（见 duck_memory.go）。
func openAnalyticalDB(path string, memPct int) (*sql.DB, error) {
	dsn := ""
	if path != "" && path != ":memory:" && !strings.HasPrefix(path, "file::memory:") {
		if dir := filepath.Dir(path); dir != "" && dir != "." {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return nil, err
			}
		}
		dsn = filepath.ToSlash(path)
		if opts := duckDSNOptions(memPct); len(opts) > 0 {
			dsn += "?" + opts.Encode() // 见 duck_memory.go：跟随容器的内存与 CPU 限制
		}
	}
	db, err := sql.Open("duckdb", dsn)
	if err != nil {
		return nil, err
	}
	if dsn == "" {
		// 内存模式必须保持单连接，否则不同连接看到不同的内存库实例
		db.SetMaxOpenConns(1)
		db.SetMaxIdleConns(1)
	} else {
		db.SetMaxOpenConns(4)
		db.SetMaxIdleConns(2)
	}
	return db, nil
}
