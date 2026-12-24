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

// marketSchema 是新建行情库用的建表语句。
func marketSchema() string { return duckSchema }

// openAnalyticalReadPool：DuckDB 的连接池本来就能并发读，不另开只读池。
func openAnalyticalReadPool(string) (*sql.DB, error) { return nil, nil }

// which 决定按哪个库的份额设 memory_limit（见 duck_memory.go）。
func openAnalyticalDB(path string, which analyticalDB) (*sql.DB, error) {
	dsn := ""
	if path != "" && path != ":memory:" && !strings.HasPrefix(path, "file::memory:") {
		if dir := filepath.Dir(path); dir != "" && dir != "." {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return nil, err
			}
		}
		dsn = filepath.ToSlash(path)
		if opts := duckDSNOptions(which); len(opts) > 0 {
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

// analyticalSettings 读回 DuckDB 实际生效的 memory_limit 与 threads，供启动日志打印（排查时不用猜）。
func analyticalSettings(db *sql.DB) string {
	var limit, threads string
	if err := db.QueryRow(`SELECT current_setting('memory_limit'), CAST(current_setting('threads') AS VARCHAR)`).Scan(&limit, &threads); err != nil {
		return "读取设置失败：" + err.Error()
	}
	return "memory_limit=" + limit + " threads=" + threads
}
