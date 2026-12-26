package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	ds "market-thermometer/internal/datasource"
)

// 队列跟行情库存放，换库不会串进度。每只只保留一个时间戳，核对期间若又写进腾讯日线，旧任务不能清掉新任务。
const (
	multPending = "tencent.mult.v1."
	multSeed    = "tencent.mult.seed"
	multDirty   = "tencent.mult.rebuild"
)

type MultiplierCheck struct {
	Code  string
	stamp int64
}

func queueTencent(ctx context.Context, tx *sql.Tx, codes map[string]int) error {
	var rows [][]any
	now := time.Now().UnixNano()
	for c := range codes {
		if ds.IsAShare(c) {
			rows = append(rows, []any{multPending + c, now})
		}
	}
	return bulkUpsert(ctx, tx, `INSERT INTO market_meta(key,value) VALUES `, ` ON CONFLICT(key) DO UPDATE SET value=excluded.value`, 2, rows, 500)
}

// NeedsMultiplierCheck 无事可做时不登记空任务，也不重复扫描日线。
func (s *Store) NeedsMultiplierCheck(ctx context.Context) (bool, error) {
	var needed bool
	err := s.duckRead.QueryRowContext(ctx, `SELECT NOT EXISTS (SELECT 1 FROM market_meta WHERE key=?)
 OR EXISTS (SELECT 1 FROM market_meta WHERE key=? OR key LIKE ?)`, multSeed, multDirty, multPending+"%").Scan(&needed)
	return needed, err
}

// PendingMultipliers 仅首次按来源查旧库。以后随日线事务登记，不需要重复读千万行。
func (s *Store) PendingMultipliers(ctx context.Context) ([]MultiplierCheck, bool, error) {
	var seed int
	err := s.duckRead.QueryRowContext(ctx, `SELECT value FROM market_meta WHERE key=?`, multSeed).Scan(&seed)
	if errors.Is(err, sql.ErrNoRows) {
		err = s.writeDuckBatch(ctx, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, `INSERT INTO market_meta(key,value)
 SELECT ? || code,0 FROM stock_bar WHERE source='tencent' AND mult=1 AND substr(code,1,1) IN ('0','3','6')
 GROUP BY code ON CONFLICT(key) DO NOTHING`, multPending); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, `INSERT INTO market_meta(key,value) VALUES(?,1) ON CONFLICT(key) DO NOTHING`, multSeed)
			return err
		})
	}
	if err != nil {
		return nil, false, err
	}
	rows, err := s.duckRead.QueryContext(ctx, `SELECT key,value FROM market_meta WHERE key LIKE ? OR key=? ORDER BY value,key`, multPending+"%", multDirty)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	var todo []MultiplierCheck
	dirty := false
	for rows.Next() {
		var key string
		var stamp int64
		if err := rows.Scan(&key, &stamp); err != nil {
			return nil, false, err
		}
		if key == multDirty {
			dirty = true
			continue
		}
		if c := strings.TrimPrefix(key, multPending); ds.IsAShare(c) {
			todo = append(todo, MultiplierCheck{c, stamp})
		}
	}
	return todo, dirty, rows.Err()
}

// MultiplierRange 多带本地前一根，复牌时前收可能在几个月前。
func (s *Store) MultiplierRange(ctx context.Context, code string) (string, string, error) {
	var first, last int
	err := s.duckRead.QueryRowContext(ctx, `SELECT COALESCE(MIN(d),0),COALESCE(MAX(d),0) FROM stock_bar WHERE code=? AND source='tencent' AND mult=1`, code).Scan(&first, &last)
	if err != nil || first == 0 {
		return "", "", err
	}
	err = s.duckRead.QueryRowContext(ctx, `SELECT COALESCE(MAX(d),?) FROM stock_bar WHERE code=? AND d<?`, first, code, first).Scan(&first)
	return intDate(first), intDate(last), err
}

// DeferMultiplier 取数失败的排到队尾，避免某只停牌或退市导致后面的一直得不到核对。
func (s *Store) DeferMultiplier(ctx context.Context, item MultiplierCheck) error {
	return s.writeDuckBatch(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE market_meta SET value=? WHERE key=? AND value=?`, time.Now().UnixNano(), multPending+item.Code, item.stamp)
		return err
	})
}

// ApplyMultipliers 只改腾讯漏记的乘数。写入时重新核对相邻两个成交日及原价，不把停牌期间的除权套到错误的交易日上。
func (s *Store) ApplyMultipliers(ctx context.Context, item MultiplierCheck, bars []ds.StockBar) (int, int, error) {
	if err := ValidateStockBars(item.Code, bars); err != nil {
		return 0, 0, err
	}
	// 大多数核对只消掉待办，仍可使用已提交行情的选股截面。确有更正时在提交前登记。
	fixed, skipped, day := 0, 0, -1
	changes := outcomeChanges{}
	err := s.writeMarketChanges(ctx, &day, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM market_meta WHERE key=? AND value=?`, multPending+item.Code, item.stamp)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n == 0 {
			return err
		}
		// 绝大部分除权日已有正确的非 1 乘数，先排除它们，避免逐个做无效更新或误报冲突。
		rows, err := tx.QueryContext(ctx, `SELECT d FROM stock_bar WHERE code=? AND source='tencent' AND mult=1`, item.Code)
		if err != nil {
			return err
		}
		defer rows.Close()
		missing := make(map[int]bool)
		for rows.Next() {
			var d int
			if err := rows.Scan(&d); err != nil {
				return err
			}
			missing[d] = true
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for i, b := range bars {
			if b.Mult == 1 || !missing[dateInt(b.Date)] {
				continue
			}
			if i == 0 || b.Date <= bars[i-1].Date {
				skipped++
				continue
			}
			prev := bars[i-1]
			res, err := tx.ExecContext(ctx, `UPDATE stock_bar SET mult=? WHERE code=? AND d=? AND source='tencent' AND mult=1 AND close=?
 AND (SELECT MAX(d) FROM stock_bar WHERE code=? AND d<?)=?
 AND EXISTS (SELECT 1 FROM stock_bar WHERE code=? AND d=? AND close=?)`,
				b.Mult, item.Code, dateInt(b.Date), b.Close, item.Code, dateInt(b.Date), dateInt(prev.Date), item.Code, dateInt(prev.Date), prev.Close)
			if err != nil {
				return err
			}
			n, err := res.RowsAffected()
			if err != nil {
				return err
			}
			if n == 0 {
				skipped++
			} else {
				fixed++
				changes[item.Code] = append(changes[item.Code], b.Date)
				if d := dateInt(b.Date); day < 0 || d < day {
					day = d
				}
			}
		}
		if fixed > 0 {
			_, err = tx.ExecContext(ctx, `INSERT INTO market_meta(key,value) VALUES(?,1) ON CONFLICT(key) DO NOTHING`, multDirty)
		}
		return err
	}, nil, changes)
	if err != nil {
		return 0, 0, err
	}
	return fixed, skipped, nil
}

func (s *Store) MultipliersRebuilt(ctx context.Context) error {
	return s.writeDuckBatch(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM market_meta WHERE key=?`, multDirty)
		return err
	})
}
