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
		// journal_size_limit：大批写入会把 WAL 撑大，SQLite 默认只复用不缩小；合并回主文件后截到 64 MB。
		dsn = "file:" + filepath.ToSlash(dsn) + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)&_pragma=journal_size_limit(67108864)"
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

// marketSchema 是新建行情库用的建表语句：两张大表按主键聚簇存放（见 clustered.go）。
func marketSchema() string { return clusteredSchema(duckSchema) }

// openAnalyticalReadPool 打开行情库 / 盘口库的只读连接池：WAL 模式下读不挡写、写不挡读，一条慢查询也不再占住唯一的连接。
// 迁移全部做完后才打开；内存库没法跨连接共享，返回 nil，由调用方继续用写连接。
func openAnalyticalReadPool(path string) (*sql.DB, error) { return openSQLiteReadPool(path) }

// analyticalSettings：SQLite 回退没有 DuckDB 的内存与线程设置，不打印。
func analyticalSettings(*sql.DB) string { return "" }
