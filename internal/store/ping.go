package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// pingTimeout 是探测一个库的上限：三个库依次探测，合计要小于容器健康检查的 5 秒。
const pingTimeout = time.Second

// Ping 检查三个库还能不能用。库忙（长查询、长写入占着连接）不算坏：普通版的 SQLite 文件另开一个连接去读文件头，
// 不和业务查询排队；DuckDB 与内存库共用连接池，池子占满时按“忙”处理。文件打不开、损坏时返回错误。
func (s *Store) Ping(ctx context.Context) error {
	for _, d := range []struct {
		name, path string
		db         *sql.DB
		sqlite     bool
	}{
		{"mt.db", s.path, s.db, true},
		{"market", s.duckPath, s.duck, !duckDialect()},
		{"tick", s.tickPath, s.tick, !duckDialect()},
	} {
		wait := pingTimeout
		onFile := d.sqlite && !isMemoryPath(d.path)
		if onFile {
			wait = 100 * time.Millisecond // 只看连接池有没有关掉；能不能读由下面的独立连接判断，不在这里排队
		}
		err := pingPool(ctx, d.db, wait)
		if err == nil && onFile {
			err = pingSQLiteFile(ctx, d.path)
		}
		if err != nil {
			return fmt.Errorf("%s: %w", d.name, err)
		}
	}
	return nil
}

// pingSQLiteFile 用一个临时连接打开文件并读一次表清单。mode=rw：文件不在时报错，不会新建空库。
func pingSQLiteFile(ctx context.Context, path string) error {
	ctx, cancel := context.WithTimeout(ctx, pingTimeout)
	defer cancel()
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path)+"?mode=rw&_pragma=query_only(1)")
	if err != nil {
		return err
	}
	defer db.Close()
	var n int
	err = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master`).Scan(&n)
	var se *sqlite.Error
	if errors.As(err, &se) && (se.Code()&0xff == sqlite3.SQLITE_BUSY || se.Code()&0xff == sqlite3.SQLITE_LOCKED) {
		return nil
	}
	return err
}

func pingPool(ctx context.Context, db *sql.DB, wait time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	err := db.PingContext(ctx)
	if errors.Is(err, context.DeadlineExceeded) {
		if st := db.Stats(); st.MaxOpenConnections > 0 && st.InUse >= st.MaxOpenConnections {
			return nil
		}
	}
	return err
}
