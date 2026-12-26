package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"time"

	ds "market-thermometer/internal/datasource"
)

func (s *Store) Calendar(ctx context.Context, mkt, version, from string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT trade_date FROM score_daily WHERE market=? AND params_version=? AND trade_date>=? ORDER BY trade_date`,
		mkt, version, from)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

const stockDatesByCode = `SELECT d FROM stock_bar WHERE code=? AND d>=? ORDER BY d`

func (s *Store) StockDates(ctx context.Context, kind, from string) (map[string][]string, error) {
	allowed, err := s.stockCodesOfKind(ctx, kind)
	if err != nil {
		return nil, err
	}
	out := map[string][]string{}
	if len(allowed) == 0 {
		return out, nil
	}
	if !duckDialect() {
		codes := slices.Sorted(maps.Keys(allowed))
		dates := make([][]string, len(codes))
		start := dateInt(from)
		err = s.sqliteScan().each(ctx, codes, func(ctx context.Context, tx *sql.Tx) (func(int, string) error, error) {
			st, err := tx.PrepareContext(ctx, stockDatesByCode)
			if err != nil {
				return nil, err
			}
			return func(i int, code string) error {
				return queryEach(ctx, st, func(rows *sql.Rows) error {
					var d int
					if err := rows.Scan(&d); err != nil {
						return err
					}
					dates[i] = append(dates[i], intDate(d))
					return nil
				}, code, start)
			}, nil
		})
		if err != nil {
			return nil, err
		}
		for i, code := range codes {
			if len(dates[i]) > 0 {
				out[code] = dates[i]
			}
		}
		return out, nil
	}

	rows, err := s.duckRead.QueryContext(ctx, `SELECT code, d FROM stock_bar WHERE d>=? ORDER BY code, d`, dateInt(from))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var code string
		var d int
		if err := rows.Scan(&code, &d); err != nil {
			return nil, err
		}
		if allowed[code] {
			out[code] = append(out[code], intDate(d))
		}
	}
	return out, rows.Err()
}

// KindLastDate 返回这一类证券的日线到哪天；股票按全市场够数的那一天算（见 fullMarketDay）。
func (s *Store) KindLastDate(ctx context.Context, kind string) (string, error) {
	var last sql.NullInt64
	err := s.db.QueryRowContext(ctx, `SELECT MAX(last_date) FROM stock_list WHERE kind=?`, kind).Scan(&last)
	if err != nil || !last.Valid {
		return "", err
	}
	day := int(last.Int64)
	if kind == ds.KindStock {
		if day, err = s.marketCutoff(ctx, day); err != nil {
			return "", err
		}
	}
	return intDate(day), nil
}

func (s *Store) SaveJSON(ctx context.Context, key string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return s.SetSetting(ctx, key, string(b))
}

func (s *Store) LoadJSON(ctx context.Context, key string, v any) (bool, error) {
	js, err := s.Setting(ctx, key)
	if err != nil || js == "" {
		return false, err
	}
	if err := json.Unmarshal([]byte(js), v); err != nil {
		return false, errors.Join(errors.New(key+" 损坏"), err)
	}
	return true, nil
}

func (s *Store) InsertMissingBars(ctx context.Context, code, source string, bars []ds.StockBar, ext []ds.StockExt) (int, error) {
	if len(bars) == 0 {
		return 0, nil
	}
	var n, day int
	err := s.writeMarketChanges(ctx, &day, func(tx *sql.Tx) error {
		st, err := tx.PrepareContext(ctx, `INSERT INTO stock_bar(code,d,close,mult,source) VALUES(?,?,?,?,?) ON CONFLICT(code,d) DO NOTHING RETURNING d`)
		if err != nil {
			return err
		}
		defer st.Close()
		inserted := map[int]bool{}
		for _, b := range bars {
			var d int
			err := st.QueryRowContext(ctx, code, dateInt(b.Date), b.Close, b.Mult, source).Scan(&d)
			if err == sql.ErrNoRows {
				continue
			}
			if err != nil {
				return err
			}
			if day == 0 || d < day {
				day = d
			}
			inserted[d] = true
			if err := noteBarDaysTx(ctx, tx, d, d); err != nil {
				return err
			}
		}
		var matched []ds.StockExt
		for _, e := range ext {
			if inserted[dateInt(e.Date)] {
				matched = append(matched, e)
			}
		}
		if err := upsertStockExtTx(ctx, tx, flattenStockExt(map[string][]ds.StockExt{code: matched}), true, &day); err != nil {
			return err
		}
		n = len(inserted)
		if n > 0 && source == "tencent" {
			return queueTencent(ctx, tx, map[string]int{code: n})
		}
		if n == 0 {
			return sql.ErrNoRows // 没有改动，保留现有版本。
		}
		return nil
	}, nil)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	return n, err
}

func (s *Store) EnsureStocks(ctx context.Context, codes []string, now time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	st, err := tx.PrepareContext(ctx, `INSERT INTO stock_list(code,kind,delisted,updated_at) VALUES(?,?,0,?)
		ON CONFLICT(code) DO UPDATE SET kind=excluded.kind WHERE stock_list.kind=''`) // 旧版登记北交所股票时类别写成了空
	if err != nil {
		return err
	}
	defer st.Close()
	for _, c := range codes {
		if _, err := st.ExecContext(ctx, c, ds.TradingKind(c), ts(now)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// AuditBars 读取指定区间内的日线和写入来源，用于停服核对。乘数为 1 的腾讯日线可能丢失窗口首日的除权。
func (s *Store) AuditBars(ctx context.Context, code, from, to string) (map[string]ds.StockBar, map[string]string, error) {
	rows, err := s.duckRead.QueryContext(ctx, `SELECT d,close,mult,source FROM stock_bar WHERE code=? AND d BETWEEN ? AND ?`, code, dateInt(from), dateInt(to))
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	bars, sources := map[string]ds.StockBar{}, map[string]string{}
	for rows.Next() {
		var d int
		var b ds.StockBar
		var source string
		if err := rows.Scan(&d, &b.Close, &b.Mult, &source); err != nil {
			return nil, nil, err
		}
		b.Date = intDate(d)
		bars[b.Date], sources[b.Date] = b, source
	}
	return bars, sources, rows.Err()
}

// RepairBars 只改腾讯漏记的乘数与已核对的开高低、成交，不改日线来源和同步进度。
func (s *Store) RepairBars(ctx context.Context, code string, mult map[string]float64, ext []ds.StockExt) error {
	if len(mult)+len(ext) == 0 {
		return nil
	}
	minDay := 0
	changes := outcomeChanges{}
	return s.writeMarketChanges(ctx, &minDay, func(tx *sql.Tx) error {
		minDay = -1
		for day, m := range mult {
			if n, err := changedDays(ctx, tx, &minDay, `UPDATE stock_bar SET mult=? WHERE code=? AND d=? AND source='tencent' AND mult=1 AND ?<>1 RETURNING d`, m, code, dateInt(day), m); err != nil {
				return err
			} else if n != 0 {
				changes[code] = append(changes[code], day)
			}
		}
		return upsertStockExtTx(ctx, tx, flattenStockExt(map[string][]ds.StockExt{code: ext}), false, &minDay)
	}, nil, changes)
}
