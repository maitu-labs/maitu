package store

import (
	"context"
	"database/sql"
	"strings"

	ds "market-thermometer/internal/datasource"
)

// X4 永续合约多空账户比存储（market.duckdb）。
// 小表 crypto_lsr 随 duckSchema 幂等创建；long_pct/short_pct 可空（OKX rubik 仅比值，缺失写 NULL，不用 0 冒充）。

// LongShortPoint 是带交易所与粒度的多空账户比记录，REST 输出小驼峰。
// LongPct/ShortPct 为多/空账户占比（0–1，来源不提供时为 null）。
type LongShortPoint struct {
	Venue    string   `json:"venue"`
	Period   string   `json:"period"`
	T        int64    `json:"t"`
	Ratio    float64  `json:"ratio"`
	LongPct  *float64 `json:"longPct"`
	ShortPct *float64 `json:"shortPct"`
}

// SaveLongShort 批量覆盖写入多空账户比（同 venue/symbol/period/t 更新 ratio 与占比）。
func (s *Store) SaveLongShort(ctx context.Context, venue, symbol, period string, pts []ds.LongShort) error {
	if len(pts) == 0 {
		return nil
	}
	dedup := make([]ds.LongShort, 0, len(pts))
	pos := make(map[int64]int, len(pts))
	for _, p := range pts {
		if idx, ok := pos[p.T]; ok {
			dedup[idx] = p
		} else {
			pos[p.T] = len(dedup)
			dedup = append(dedup, p)
		}
	}
	s.duckWriteMu.Lock()
	defer s.duckWriteMu.Unlock()
	tx, err := s.duck.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	const chunk = 400
	for i := 0; i < len(dedup); i += chunk {
		part := dedup[i:min(i+chunk, len(dedup))]
		var sb strings.Builder
		sb.WriteString(`INSERT INTO crypto_lsr(venue,symbol,period,t,ratio,long_pct,short_pct) VALUES `)
		args := make([]any, 0, len(part)*7)
		for j, p := range part {
			if j > 0 {
				sb.WriteByte(',')
			}
			sb.WriteString(`(?,?,?,?,?,?,?)`)
			args = append(args, venue, symbol, period, p.T, p.Ratio, p.LongPct, p.ShortPct)
		}
		sb.WriteString(` ON CONFLICT(venue,symbol,period,t) DO UPDATE SET ratio=excluded.ratio, long_pct=excluded.long_pct, short_pct=excluded.short_pct`)
		if _, err := tx.ExecContext(ctx, sb.String(), args...); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// LongShorts 按时间升序读取多空账户比；venue/period 为空取全部；to=0 表示不设上限。
func (s *Store) LongShorts(ctx context.Context, venue, symbol, period string, from, to int64) ([]LongShortPoint, error) {
	where := `WHERE symbol=? AND t>=? AND t<?`
	args := []any{symbol, from, normalizeKlineTo(to)}
	if venue != "" {
		where += ` AND venue=?`
		args = append(args, venue)
	}
	if period != "" {
		where += ` AND period=?`
		args = append(args, period)
	}
	rows, err := s.duckRead.QueryContext(ctx, `SELECT venue,period,t,ratio,long_pct,short_pct FROM crypto_lsr `+where+` ORDER BY t,venue,period`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []LongShortPoint{}
	for rows.Next() {
		var p LongShortPoint
		if err := rows.Scan(&p.Venue, &p.Period, &p.T, &p.Ratio, &p.LongPct, &p.ShortPct); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// LastLongShortT 返回该交易所该品种该粒度最新多空账户比时间，无数据为 0。
func (s *Store) LastLongShortT(ctx context.Context, venue, symbol, period string) (int64, error) {
	var t sql.NullInt64
	err := s.duckRead.QueryRowContext(ctx, `SELECT MAX(t) FROM crypto_lsr WHERE venue=? AND symbol=? AND period=?`, venue, symbol, period).Scan(&t)
	return t.Int64, err
}
