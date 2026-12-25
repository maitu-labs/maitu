package store

import (
	"context"
	"database/sql"
	"time"

	"market-thermometer/internal/valuation"
)

// MarketCapBase 是一只股票的市值换算基数。
type MarketCapBase struct {
	PrevClose                float64 // 行情日前最近一根未复权收盘价，核对行情昨收是否已除权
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
	sameDay := false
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
		sameDay = sameDay || d == hi
		out[code] = MarketCapBase{PrevClose: closePx.Float64, Day: d, TotalMV: total.Float64, FloatMV: float.Float64, Close: closePx.Float64}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// 同日估值也可能尚未包含送转，必须核对前一根日线，不能把今天的涨跌幅当成除权。
	if sameDay {
		prev, err := s.LatestStockBarsBefore(ctx, day, marketCapLookback)
		if err != nil {
			return nil, err
		}
		for code, b := range out {
			if b.Day == hi {
				b.PrevClose = prev[code].Close
				out[code] = b
			}
		}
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
		if dateInt(last.Date) == hi && b.Day == hi && last.Bonus > 0 {
			// 估值可能先于送转记录落库，从历史登记股本重建，不能再放大一次当天估值。
			b.TotalShares, b.FloatShares = valuation.SharesFromBase(list, 0, hi, 0, 0)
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
	// 未取得新股本时，若行情昨收与旧基准价背离超过 10%，可能漏了送转。
	// 不按价格反推股本，避免把现金分红也算成扩股。
	if b.SharesPending(preClose) {
		return 0, 0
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

// SharesPending 表示有估值基数，但疑似送转后还无法确认股本。
func (b MarketCapBase) SharesPending(preClose float64) bool {
	return b.TotalShares <= 0 && b.PrevClose > 0 && preClose > 0 && (preClose < b.PrevClose*0.9 || preClose > b.PrevClose*1.1)
}
