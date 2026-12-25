package store

import (
	"context"
	"database/sql"
	"time"

	"market-thermometer/internal/valuation"
)

// MarketCapBase 是一只股票的市值换算基数。
type MarketCapBase struct {
	Day                      int     // 基数日（YYYYMMDD）
	TotalMV                  float64 // 基数日总市值（元）
	FloatMV                  float64 // 基数日流通市值（元），没有时为 0
	TotalShares, FloatShares float64 // 基数日后有股本变迁时，优先用生效股本
	Close                    float64 // 基数日不复权收盘价，没有时为 0（换算时退回用昨收）
}

// marketCapLookback 是往前找估值的天数上限：估值停更太久的股票不给市值，宁缺勿错。
const marketCapLookback = 30

// MarketCapBases 取截至行情日最近的估值。当天有估值还须有当天收盘价，避免按昨收重复计算涨跌。
func (s *Store) MarketCapBases(ctx context.Context, day string) (map[string]MarketCapBase, error) {
	end, err := time.Parse(time.DateOnly, day)
	if err != nil {
		return nil, err
	}
	hi := dateInt(day)
	lo := dateInt(end.AddDate(0, 0, -marketCapLookback).Format(time.DateOnly))
	rows, err := s.duckRead.QueryContext(ctx, `SELECT e.code, e.d, e.total_mv, e.float_mv, b.close
		FROM stock_daily_ext e
		JOIN (SELECT x.code, MAX(x.d) AS md FROM `+sqlByCode("stock_daily_ext", "x")+` WHERE x.d <= ? AND x.d >= ? AND x.total_mv > 0
			AND (x.d < ? OR EXISTS (SELECT 1 FROM stock_bar t WHERE t.code=x.code AND t.d=x.d AND t.d=? AND t.close>0)) GROUP BY x.code) m
		  ON m.code = e.code AND m.md = e.d
		LEFT JOIN stock_bar b ON b.code = e.code AND b.d = e.d`, hi, lo, hi, hi)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]MarketCapBase{}
	for rows.Next() {
		var code string
		var d int
		var total, float, closePx sql.NullFloat64
		if err := rows.Scan(&code, &d, &total, &float, &closePx); err != nil {
			return nil, err
		}
		if !total.Valid || total.Float64 <= 0 {
			continue
		}
		out[code] = MarketCapBase{Day: d, TotalMV: total.Float64, FloatMV: float.Float64, Close: closePx.Float64}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// 只读近月发生过股本变动的股票，但要带上登记历史，避免重复计算提前登记的送转。
	shares, err := s.loadShares(ctx, `d<=? AND code IN (SELECT code FROM stock_share WHERE d>? AND d<=?)`, hi, lo, hi)
	if err != nil {
		return nil, err
	}
	for code, list := range shares {
		b, ok := out[code]
		last := list[len(list)-1]
		// 当天登记的绝对股本优先，也可用于还没有历史估值的新股。
		if dateInt(last.Date) == hi && last.Total > 0 {
			b.Day, b.TotalShares, b.FloatShares = hi, last.Total, last.Float
			out[code] = b
			continue
		}
		if !ok || dateInt(last.Date) <= b.Day {
			continue
		}
		var total, float float64
		if b.Close > 0 {
			total, float = b.TotalMV/b.Close, b.FloatMV/b.Close
		}
		b.TotalShares, b.FloatShares = valuation.SharesFromBase(list, b.Day, hi, total, float)
		if b.TotalShares <= 0 {
			delete(out, code)
			continue
		}
		out[code] = b
	}
	return out, nil
}

// IntradayCaps 按现价换算盘中总市值与流通市值（元）。现价无效（停牌、未成交）时用昨收；
// 基数日收盘价缺失时按“基数市值 × 现价 ÷ 昨收”近似（基数日就是上一交易日时两者相同）。
func IntradayCaps(b MarketCapBase, price, preClose float64) (total, float float64) {
	if price <= 0 {
		price = preClose
	}
	if price > 0 && b.TotalShares > 0 {
		return price * b.TotalShares, price * b.FloatShares
	}
	ref := b.Close
	if ref <= 0 {
		ref = preClose
	}
	if price <= 0 || ref <= 0 {
		return 0, 0
	}
	ratio := price / ref
	return b.TotalMV * ratio, b.FloatMV * ratio
}
