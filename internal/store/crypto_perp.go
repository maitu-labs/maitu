package store

import (
	"context"
	"database/sql"
	"strings"

	ds "market-thermometer/internal/datasource"
)

// X2 永续合约资金费率与持仓量历史存储（market.duckdb）。
// 两张小表随 duckSchema 幂等创建，旧库 Open 时自动升级；永续 K 线复用 crypto_bar（market='perp'），不改表结构。

// FundingRatePoint 是带交易所的资金费率记录，REST 输出小驼峰。
type FundingRatePoint struct {
	Venue string  `json:"venue"`
	T     int64   `json:"t"`
	Rate  float64 `json:"rate"`
}

// OpenInterestPoint 是带交易所与粒度的持仓量记录。
// OI 为币本位数量（来源不提供时为 null，如 OKX rubik），OIUSD 为 USD 价值。
type OpenInterestPoint struct {
	Venue  string   `json:"venue"`
	Period string   `json:"period"`
	T      int64    `json:"t"`
	OI     *float64 `json:"oi"`
	OIUSD  float64  `json:"oiUsd"`
}

// SaveFundingRates 批量覆盖写入资金费率（同 venue/symbol/t 更新 rate）。
func (s *Store) SaveFundingRates(ctx context.Context, venue, symbol string, rates []ds.FundingRate) error {
	if len(rates) == 0 {
		return nil
	}
	dedup := make([]ds.FundingRate, 0, len(rates))
	pos := make(map[int64]int, len(rates))
	for _, r := range rates {
		if idx, ok := pos[r.T]; ok {
			dedup[idx] = r
		} else {
			pos[r.T] = len(dedup)
			dedup = append(dedup, r)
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
		sb.WriteString(`INSERT INTO crypto_funding(venue,symbol,t,rate) VALUES `)
		args := make([]any, 0, len(part)*4)
		for j, r := range part {
			if j > 0 {
				sb.WriteByte(',')
			}
			sb.WriteString(`(?,?,?,?)`)
			args = append(args, venue, symbol, r.T, r.Rate)
		}
		sb.WriteString(` ON CONFLICT(venue,symbol,t) DO UPDATE SET rate=excluded.rate`)
		if _, err := tx.ExecContext(ctx, sb.String(), args...); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SaveOpenInterest 批量覆盖写入持仓量（同 venue/symbol/period/t 更新 oi 与 oi_usd）。
func (s *Store) SaveOpenInterest(ctx context.Context, venue, symbol, period string, obs []ds.OpenInterest) error {
	if len(obs) == 0 {
		return nil
	}
	dedup := make([]ds.OpenInterest, 0, len(obs))
	pos := make(map[int64]int, len(obs))
	for _, o := range obs {
		if idx, ok := pos[o.T]; ok {
			dedup[idx] = o
		} else {
			pos[o.T] = len(dedup)
			dedup = append(dedup, o)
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
		sb.WriteString(`INSERT INTO crypto_oi(venue,symbol,period,t,oi,oi_usd) VALUES `)
		args := make([]any, 0, len(part)*6)
		for j, o := range part {
			if j > 0 {
				sb.WriteByte(',')
			}
			sb.WriteString(`(?,?,?,?,?,?)`)
			args = append(args, venue, symbol, period, o.T, o.OI, o.OIUSD)
		}
		sb.WriteString(` ON CONFLICT(venue,symbol,period,t) DO UPDATE SET oi=excluded.oi, oi_usd=excluded.oi_usd`)
		if _, err := tx.ExecContext(ctx, sb.String(), args...); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// FundingRates 按时间升序读取资金费率；venue 为空取全部交易所；to=0 表示不设上限。
func (s *Store) FundingRates(ctx context.Context, venue, symbol string, from, to int64) ([]FundingRatePoint, error) {
	where := `WHERE symbol=? AND t>=? AND t<?`
	args := []any{symbol, from, normalizeKlineTo(to)}
	if venue != "" {
		where += ` AND venue=?`
		args = append(args, venue)
	}
	rows, err := s.duckRead.QueryContext(ctx, `SELECT venue,t,rate FROM crypto_funding `+where+` ORDER BY t,venue`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []FundingRatePoint{}
	for rows.Next() {
		var p FundingRatePoint
		if err := rows.Scan(&p.Venue, &p.T, &p.Rate); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// OpenInterests 按时间升序读取持仓量；venue/period 为空取全部；to=0 表示不设上限。
func (s *Store) OpenInterests(ctx context.Context, venue, symbol, period string, from, to int64) ([]OpenInterestPoint, error) {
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
	rows, err := s.duckRead.QueryContext(ctx, `SELECT venue,period,t,oi,oi_usd FROM crypto_oi `+where+` ORDER BY t,venue,period`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []OpenInterestPoint{}
	for rows.Next() {
		var p OpenInterestPoint
		if err := rows.Scan(&p.Venue, &p.Period, &p.T, &p.OI, &p.OIUSD); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// LastFundingRateT 返回该交易所该品种最新资金费率结算时间，无数据为 0。
func (s *Store) LastFundingRateT(ctx context.Context, venue, symbol string) (int64, error) {
	var t sql.NullInt64
	err := s.duckRead.QueryRowContext(ctx, `SELECT MAX(t) FROM crypto_funding WHERE venue=? AND symbol=?`, venue, symbol).Scan(&t)
	return t.Int64, err
}

// LastOpenInterestT 返回该交易所该品种该粒度最新持仓量时间，无数据为 0。
func (s *Store) LastOpenInterestT(ctx context.Context, venue, symbol, period string) (int64, error) {
	var t sql.NullInt64
	err := s.duckRead.QueryRowContext(ctx, `SELECT MAX(t) FROM crypto_oi WHERE venue=? AND symbol=? AND period=?`, venue, symbol, period).Scan(&t)
	return t.Int64, err
}

// KlineFirstForVenue 返回指定交易所与市场最早一根 K 线的时间，无数据为 0（永续历史回填进度判断用）。
func (s *Store) KlineFirstForVenue(ctx context.Context, venue, market, symbol, interval string) (int64, error) {
	var t sql.NullInt64
	err := s.duckRead.QueryRowContext(ctx, `SELECT MIN(t) FROM crypto_bar WHERE venue=? AND market=? AND symbol=? AND interval=?`, venue, market, symbol, interval).Scan(&t)
	return t.Int64, err
}

// PerpResetCounts 是永续数据行数（perp-reset 预览与删除结果，RN4；X4 增加多空比）。
type PerpResetCounts struct {
	Bars    int64 `json:"bars"`
	Funding int64 `json:"funding"`
	OI      int64 `json:"oi"`
	LSR     int64 `json:"lsr"`
	Flow    int64 `json:"flow"` // v8-G5 crypto_flow（主动买卖比与大户持仓多空比）
}

// PerpCounts 返回永续 K 线、资金费率、持仓量与多空比行数，只读不删除，不含现货。
func (s *Store) PerpCounts(ctx context.Context) (PerpResetCounts, error) {
	var c PerpResetCounts
	for _, q := range []struct {
		dst *int64
		sql string
	}{
		{&c.Bars, `SELECT COUNT(*) FROM crypto_bar WHERE market='perp'`},
		{&c.Funding, `SELECT COUNT(*) FROM crypto_funding`},
		{&c.OI, `SELECT COUNT(*) FROM crypto_oi`},
		{&c.LSR, `SELECT COUNT(*) FROM crypto_lsr`},
		{&c.Flow, `SELECT COUNT(*) FROM crypto_flow`},
	} {
		if err := s.duckRead.QueryRowContext(ctx, q.sql).Scan(q.dst); err != nil {
			return c, err
		}
	}
	return c, nil
}

// ResetPerp 单事务清空永续数据（crypto_bar market='perp'、crypto_funding、crypto_oi、crypto_lsr、crypto_flow），返回删除行数。
// 仅供显式一次性命令 mt crypto perp-reset -yes 使用，绝不触碰 market='spot' 的行。
func (s *Store) ResetPerp(ctx context.Context) (PerpResetCounts, error) {
	s.duckWriteMu.Lock()
	defer s.duckWriteMu.Unlock()
	tx, err := s.duck.BeginTx(ctx, nil)
	if err != nil {
		return PerpResetCounts{}, err
	}
	defer tx.Rollback()
	var c PerpResetCounts
	for _, q := range []struct {
		dst *int64
		sql string
	}{
		{&c.Bars, `DELETE FROM crypto_bar WHERE market='perp'`},
		{&c.Funding, `DELETE FROM crypto_funding`},
		{&c.OI, `DELETE FROM crypto_oi`},
		{&c.LSR, `DELETE FROM crypto_lsr`},
		{&c.Flow, `DELETE FROM crypto_flow`},
	} {
		res, err := tx.ExecContext(ctx, q.sql)
		if err != nil {
			return PerpResetCounts{}, err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return PerpResetCounts{}, err
		}
		*q.dst = n
	}
	if err := tx.Commit(); err != nil {
		return PerpResetCounts{}, err
	}
	return c, nil
}
