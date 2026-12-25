package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	ds "market-thermometer/internal/datasource"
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

// SuspectMultipliers 从分红、送转日出发，按 (code,d) 查腾讯日线。同一天的多条记录只查一次。
func (s *Store) SuspectMultipliers(ctx context.Context) (map[string][]ds.StockBar, error) {
	convert, join := "CAST", "CROSS JOIN" // SQLite 固定小表在前，避免遍历整个 stock_bar。
	if duckDialect() {
		convert, join = "TRY_CAST", "JOIN"
	}
	rows, err := s.duckRead.QueryContext(ctx, `SELECT b.code,b.d,b.close FROM (
		SELECT code,`+convert+`(REPLACE(ex_date,'-','') AS INTEGER) AS d FROM stock_cash_dividend WHERE cash_per_share>0
		UNION SELECT code,d FROM stock_share WHERE kind=? AND bonus>0
	) e `+join+` stock_bar b ON b.code=e.code AND b.d=e.d
	WHERE b.source='tencent' AND b.mult=1 ORDER BY b.code,b.d`, shareKindBonus)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]ds.StockBar{}
	for rows.Next() {
		var code string
		var d int
		var closePrice float64
		if err := rows.Scan(&code, &d, &closePrice); err != nil {
			return nil, err
		}
		if ds.IsAShare(code) {
			out[code] = append(out[code], ds.StockBar{Date: intDate(d), Close: closePrice, Mult: 1})
		}
	}
	return out, rows.Err()
}

// RepairMultipliers 在联网核对结束后一次提交，期间收盘、来源或乘数已经变化的行跳过。
func (s *Store) RepairMultipliers(ctx context.Context, fixes map[string][]ds.StockBar) (int64, error) {
	if len(fixes) == 0 {
		return 0, nil
	}
	var n int64
	err := s.writeDuckBatch(ctx, func(tx *sql.Tx) error {
		for code, list := range fixes {
			for _, b := range list {
				res, err := tx.ExecContext(ctx, `UPDATE stock_bar SET mult=? WHERE code=? AND d=? AND close=? AND source='tencent' AND mult=1`,
					b.Mult, code, dateInt(b.Date), b.Close)
				if err != nil {
					return err
				}
				count, err := res.RowsAffected()
				if err != nil {
					return err
				}
				n += count
			}
		}
		return nil
	})
	if err != nil || n == 0 {
		return 0, err
	}
	return n, s.bumpScreenerDataVersion(ctx, 0)
}
