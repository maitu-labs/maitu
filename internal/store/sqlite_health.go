package store

import (
	"context"
	"database/sql"
	"sync"
)

// 数据健康要数的几项全市场统计（普通版）。按证券逐只取，走 sqliteScan 的名额：页面在等的这几项几个连接一起取，
// 后台的扫描（选股预热、开高低统计）这时停下来让路。重启后磁盘是冷的，抢磁盘时一项能从几秒拖到二十多秒。

// countEach 对 table 里的每只证券执行 query（参数为 args 加代码）：scan 读出一行并返回登记结果的函数，登记不会同时进行；没有行的跳过。
func (c *sqliteScan) countEach(ctx context.Context, table, query string, args []any, scan func(row *sql.Row) (func(code string), error)) error {
	codes, err := c.codes(ctx, table)
	if err != nil {
		return err
	}
	var mu sync.Mutex
	return c.each(ctx, codes, func(ctx context.Context, tx *sql.Tx) (func(int, string) error, error) {
		st, err := prepareAll(ctx, tx, query)
		if err != nil {
			return nil, err
		}
		return func(_ int, code string) error {
			add, err := scan(st[0].QueryRowContext(ctx, append(args[:len(args):len(args)], code)...))
			if err == sql.ErrNoRows {
				return nil
			}
			if err != nil {
				return err
			}
			mu.Lock()
			defer mu.Unlock()
			add(code)
			return nil
		}, nil
	})
}

// dayCounts 数每个日期各有多少只证券有日线；空日期跳过。
func (c *sqliteScan) dayCounts(ctx context.Context, dates []string) (map[string]int, error) {
	out := make(map[string]int, len(dates))
	for _, date := range dates {
		if date == "" {
			continue
		}
		out[date] = 0
		if err := c.countEach(ctx, "stock_bar", `SELECT 1 FROM stock_bar WHERE d=? AND code=?`, []any{dateInt(date)}, func(row *sql.Row) (func(string), error) {
			var one int
			return func(string) { out[date]++ }, row.Scan(&one)
		}); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// valuationOn 对 d 当天有日线的每只证券，报告有没有总市值、PB、PE。
func (c *sqliteScan) valuationOn(ctx context.Context, d int, add func(code string, mv, pb, pe bool)) error {
	return c.countEach(ctx, "stock_bar", `SELECT e.total_mv IS NOT NULL, e.pb IS NOT NULL, e.pe_ttm IS NOT NULL
		FROM stock_bar b LEFT JOIN stock_daily_ext e ON e.code=b.code AND e.d=b.d WHERE b.d=? AND b.code=?`, []any{d}, func(row *sql.Row) (func(string), error) {
		var mv, pb, pe bool
		err := row.Scan(&mv, &pb, &pe)
		return func(code string) { add(code, mv, pb, pe) }, err
	})
}

// ohlcCounts 报告每只证券的日线根数与有开高低的根数。
func (c *sqliteScan) ohlcCounts(ctx context.Context, add func(code string, bars, ohlc int)) error {
	return c.countEach(ctx, "stock_bar", `SELECT (SELECT COUNT(*) FROM stock_bar WHERE code=q.code), (SELECT COUNT(*) FROM stock_daily_ext WHERE code=q.code AND high>0)
		FROM (SELECT ? AS code) q`, nil, func(row *sql.Row) (func(string), error) {
		var bars, ohlc int
		err := row.Scan(&bars, &ohlc)
		return func(code string) { add(code, bars, ohlc) }, err
	})
}
