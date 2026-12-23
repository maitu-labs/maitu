package store

// v8-G2（方案 4.5、C2）：美股估值每日快照 intl_valuation（market.duckdb，建表在 duckSchema）。
// 插件返回的数当不可信输入：日期必须是 YYYY-MM-DD，数值必须有限；市值、PB、股息率不是正数时存 NULL；
// PE(TTM) 为 0 时存 NULL（腾讯对缺失也写 0），负数照存（亏损，以后算分位时要区分）。
// SQL 只用两种引擎都支持的写法（ON CONFLICT … excluded，与 intl_bar 同一套）。

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"time"
)

// IntlValuation 是 intl_valuation 的一行；缺失的字段为 nil。
type IntlValuation struct {
	Symbol        string   `json:"symbol"`
	Date          string   `json:"date"` // 交易所当地日期
	MarketCap     *float64 `json:"marketCap"`
	PeTTM         *float64 `json:"peTtm"`
	PB            *float64 `json:"pb"`
	DividendYield *float64 `json:"dividendYield"` // 百分数
	Source        string   `json:"source"`
}

func optPos(v *float64) any {
	if v == nil || !finitePos(*v) {
		return nil
	}
	return *v
}

func optNonZero(v *float64) any {
	if v == nil || *v == 0 || math.IsNaN(*v) || math.IsInf(*v, 0) {
		return nil
	}
	return *v
}

// UpsertIntlValuations 写入估值快照；代码或日期不合法、四项全缺的行跳过，返回写入行数。
func (s *Store) UpsertIntlValuations(ctx context.Context, market string, rows []IntlValuation) (int, error) {
	vals := make([][]any, 0, len(rows))
	seen := map[string]bool{}
	for _, r := range rows {
		if err := checkIntlKey(market, r.Symbol); err != nil {
			continue
		}
		if _, err := time.Parse(time.DateOnly, r.Date); err != nil || r.Source == "" {
			continue
		}
		mc, pe, pb, dy := optPos(r.MarketCap), optNonZero(r.PeTTM), optPos(r.PB), optPos(r.DividendYield)
		if mc == nil && pe == nil && pb == nil && dy == nil {
			continue
		}
		key := r.Symbol + "|" + r.Date
		if seen[key] {
			continue
		}
		seen[key] = true
		vals = append(vals, []any{market, r.Symbol, r.Date, mc, pe, pb, dy, r.Source})
	}
	if len(vals) == 0 {
		return 0, nil
	}
	s.duckWriteMu.Lock()
	defer s.duckWriteMu.Unlock()
	tx, err := s.duck.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if err := execChunked(ctx, tx, `INSERT INTO intl_valuation(market,symbol,d,market_cap,pe_ttm,pb,dividend_yield,source) VALUES `,
		` ON CONFLICT(market,symbol,d) DO UPDATE SET market_cap=excluded.market_cap, pe_ttm=excluded.pe_ttm, pb=excluded.pb,
		dividend_yield=excluded.dividend_yield, source=excluded.source`, 8, vals); err != nil {
		return 0, fmt.Errorf("intl_valuation: %w", err)
	}
	return len(vals), tx.Commit()
}

// IntlValuations 读一只证券 [from, to] 的估值快照（按日期升序）；from / to 为空表示不限。
func (s *Store) IntlValuations(ctx context.Context, market, symbol, from, to string) ([]IntlValuation, error) {
	if to == "" {
		to = "9999-12-31"
	}
	rows, err := s.duckRead.QueryContext(ctx, `SELECT symbol,d,market_cap,pe_ttm,pb,dividend_yield,source
		FROM intl_valuation WHERE market=? AND symbol=? AND d>=? AND d<=? ORDER BY d`, market, symbol, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []IntlValuation{}
	for rows.Next() {
		var v IntlValuation
		var mc, pe, pb, dy sql.NullFloat64
		if err := rows.Scan(&v.Symbol, &v.Date, &mc, &pe, &pb, &dy, &v.Source); err != nil {
			return nil, err
		}
		for _, p := range []struct {
			src sql.NullFloat64
			dst **float64
		}{{mc, &v.MarketCap}, {pe, &v.PeTTM}, {pb, &v.PB}, {dy, &v.DividendYield}} {
			if p.src.Valid {
				x := p.src.Float64
				*p.dst = &x
			}
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
