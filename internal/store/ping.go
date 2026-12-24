package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// pingTimeout 是探测一个库的上限。三个库同时探测，合计也在这个时间上下，小于 /healthz 处理函数的 3 秒和容器健康检查的 5 秒。
const pingTimeout = time.Second

// Ping 检查三个库还能不能用。库忙不算坏：普通版的 SQLite 文件另开一个连接去读表清单，不和业务查询排队，磁盘太忙没读完也算忙；
// DuckDB 与内存库共用连接池，池子占满时按“忙”处理。连接已关闭、文件不在、打不开或损坏时返回错误。
func (s *Store) Ping(ctx context.Context) error {
	dbs := []struct {
		name, path string
		db         *sql.DB
		sqlite     bool
	}{
		{"mt.db", s.path, s.db, true},
		{"market", s.duckPath, s.duck, !duckDialect()},
		{"tick", s.tickPath, s.tick, !duckDialect()},
	}
	errs := make([]error, len(dbs))
	var wg sync.WaitGroup
	for i, d := range dbs {
		wg.Go(func() {
			var err error
			if d.sqlite && !isMemoryPath(d.path) {
				// 先看连接池有没有关掉，再用独立的连接读文件。
				if err = poolClosed(ctx, d.db); err == nil {
					err = pingSQLiteFile(ctx, d.path, pingTimeout)
				}
			} else {
				err = pingPool(ctx, d.db, pingTimeout)
			}
			if err != nil {
				errs[i] = fmt.Errorf("%s: %w", d.name, err)
			}
		})
	}
	wg.Wait()
	return errors.Join(errs...)
}

// pingSQLiteFile 用一个临时连接打开文件并读一次表清单，最多等 wait；没等到结果算忙，返回 nil。
func pingSQLiteFile(ctx context.Context, path string, wait time.Duration) error {
	if _, err := os.Stat(path); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, wait)
	done := make(chan error, 1)
	// 放在单独的 goroutine 里：卡在读盘上的调用不响应取消，不能让健康检查跟着一起等。
	go func() {
		defer cancel()
		done <- readSQLiteSchema(ctx, path)
	}()
	select {
	case err := <-done:
		if ctx.Err() != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil // 到点才返回的错误是被打断的，不是文件坏了
		}
		return err
	case <-time.After(wait):
		return nil
	}
}

// readSQLiteSchema：mode=rw，文件不在时报错，不会新建空库；被别的连接锁住不算错。
func readSQLiteSchema(ctx context.Context, path string) error {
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

// poolClosed 在连接池已经关闭时返回错误，不等连接、也不执行语句：机器再忙也不会超时，不会把忙误报成坏。
// 做法是用一个已取消的 ctx 去 Ping：database/sql 先看池子关没关，再看 ctx，没关就只返回“已取消”。
func poolClosed(ctx context.Context, db *sql.DB) error {
	if err := ctx.Err(); err != nil {
		return err // 上层请求自己取消或到点了
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := db.PingContext(canceled); !errors.Is(err, context.Canceled) {
		return err
	}
	return nil
}

// pingPool 探测 DuckDB 与内存库：连接池占满算忙；没占满却超时算错误。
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
