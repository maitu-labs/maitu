package store

import (
	"context"
	"database/sql"
	"time"
)

// v4 P4：云图面积口径（总市值 / 流通市值）的盘中换算基数。
// 取扫描日之前最近一个有估值的交易日（stock_daily_ext 的 total_mv、float_mv，单位元）与当天不复权收盘价，
// 盘中市值 = 基数市值 ÷ 基数日收盘价 × 现价（等价于“股本 × 现价”）；收盘后当天估值入库也不会把当天涨跌算两遍。
// SQL 只用两种分析库引擎都支持的语法（子查询分组取最大日期再回连）。

// MarketCapBase 是一只股票的市值换算基数。
type MarketCapBase struct {
	Day     int     // 基数日（YYYYMMDD）
	TotalMV float64 // 基数日总市值（元）
	FloatMV float64 // 基数日流通市值（元），没有时为 0
	Close   float64 // 基数日不复权收盘价，没有时为 0（换算时退回用昨收）
}

// marketCapLookback 是往前找估值的天数上限：估值停更太久的股票不给市值，宁缺勿错。
const marketCapLookback = 30

// MarketCapBases 返回全部股票在 beforeDay（YYYY-MM-DD，不含当天）之前最近一个交易日的市值换算基数。
func (s *Store) MarketCapBases(ctx context.Context, beforeDay string) (map[string]MarketCapBase, error) {
	end, err := time.Parse(time.DateOnly, beforeDay)
	if err != nil {
		return nil, err
	}
	hi := dateInt(beforeDay)
	lo := dateInt(end.AddDate(0, 0, -marketCapLookback).Format(time.DateOnly))
	rows, err := s.duckRead.QueryContext(ctx, `SELECT e.code, e.d, e.total_mv, e.float_mv, b.close
		FROM stock_daily_ext e
		JOIN (SELECT x.code, MAX(x.d) AS md FROM `+sqlByCode("stock_daily_ext", "x")+` WHERE x.d < ? AND x.d >= ? AND x.total_mv > 0 GROUP BY x.code) m
		  ON m.code = e.code AND m.md = e.d
		LEFT JOIN stock_bar b ON b.code = e.code AND b.d = e.d`, hi, lo)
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
	return out, rows.Err()
}

// IntradayCaps 按现价换算盘中总市值与流通市值（元）。现价无效（停牌、未成交）时用昨收；
// 基数日收盘价缺失时按“基数市值 × 现价 ÷ 昨收”近似（基数日就是上一交易日时两者相同）。
func IntradayCaps(b MarketCapBase, price, preClose float64) (total, float float64) {
	if price <= 0 {
		price = preClose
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
