package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// OpenBarAudit 只打开已有的元库和行情库。不执行建库、迁移、格式转换或启动配置。
func OpenBarAudit(ctx context.Context, path string, apply bool) (*Store, error) {
	market := DefaultDuckPath(path)
	open := func(name string, format analyticalFileFormat) (*sql.DB, error) {
		got, err := sniffAnalyticalFile(name)
		if err != nil {
			return nil, err
		}
		if got != format || strings.ContainsAny(name, "?#") {
			return nil, fmt.Errorf("需要已有的 %s 数据库，请检查路径和程序版本：%s", format, name)
		}
		driver, dsn := "sqlite", "file:"+filepath.ToSlash(name)+"?mode=rw"
		if format == analyticalFileDuckDB {
			driver, dsn = "duckdb", filepath.ToSlash(name)
			if !apply {
				dsn += "?access_mode=read_only"
			}
		} else if !apply {
			// immutable 不创建 WAL 辅助文件，但也不读取未合并的 WAL，不能静默使用旧快照。
			info, err := os.Stat(name + "-wal")
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return nil, err
			}
			if info != nil && info.Size() > 0 {
				return nil, fmt.Errorf("请先正常停服，等待 %s 的 WAL 合并后再预览", name)
			}
			dsn = "file:" + filepath.ToSlash(name) + "?mode=ro&immutable=1"
		}
		db, err := sql.Open(driver, dsn)
		if err != nil {
			return nil, err
		}
		db.SetMaxOpenConns(1)
		if err := db.PingContext(ctx); err != nil {
			db.Close()
			return nil, err
		}
		return db, nil
	}
	db, err := open(path, analyticalFileSQLite)
	if err != nil {
		return nil, err
	}
	state, err := readSchemaState(ctx, db)
	if err == nil {
		err = state.check(SchemaVersion)
	}
	if err != nil {
		db.Close()
		return nil, err
	}
	if state.upgradingTo != 0 {
		db.Close()
		return nil, errors.New("数据库升级未完成，不能核对日线")
	}
	format := analyticalFileSQLite
	if duckDialect() {
		format = analyticalFileDuckDB
	}
	duck, err := open(market, format)
	if err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db, readDB: db, duck: duck, duckRead: duck, path: path, duckPath: market}, nil
}
