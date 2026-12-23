package store

import (
	"context"
	"slices"
	"time"
)

// RecentAmountTotals 返回 before（YYYYMMDD 整数日期，不含）之前最近 days 个交易日里每只股票的成交额合计（元），
// 以及这段窗口的起止日期（YYYYMMDD）。给 v4 P6 云图一句话算“一级行业近 20 个交易日的平均成交占比”用：
// 占比 = 行业成交额合计 ÷ 全市场成交额合计。只读；两条 SQL 都只用两种分析库引擎都支持的语法（DISTINCT、ORDER BY、LIMIT、GROUP BY）。
func (s *Store) RecentAmountTotals(ctx context.Context, before, days int) (totals map[string]float64, from, to int, err error) {
	totals = map[string]float64{}
	if days <= 0 {
		return totals, 0, 0, nil
	}
	// 先只在最近几个月里找，不够 days 天再放开下界：SQLite 上不加下界要读完整条索引。
	since := before
	if t, err := time.Parse(time.DateOnly, intDate(before)); err == nil {
		since = dateInt(t.AddDate(0, 0, -3*days-30).Format(time.DateOnly))
	}
	var recent []int
	for _, lower := range []int{since, 0} {
		if recent, err = s.extDaysBefore(ctx, before, lower, days); err != nil {
			return nil, 0, 0, err
		}
		if len(recent) >= days {
			break
		}
	}
	if len(recent) == 0 {
		return totals, 0, 0, nil
	}
	from, to = slices.Min(recent), slices.Max(recent)
	rows, err := s.duckRead.QueryContext(ctx, `SELECT e.code, SUM(COALESCE(e.amount,0)) FROM `+sqlByCode("stock_daily_ext", "e")+` WHERE e.d>=? AND e.d<=? GROUP BY e.code`, from, to)
	if err != nil {
		return nil, 0, 0, err
	}
	defer rows.Close()
	for rows.Next() {
		var code string
		var sum float64
		if err := rows.Scan(&code, &sum); err != nil {
			return nil, 0, 0, err
		}
		if sum > 0 {
			totals[code] = sum
		}
	}
	return totals, from, to, rows.Err()
}

// extDaysBefore 返回 [lower, before) 内扩展表最近的 limit 个交易日。
func (s *Store) extDaysBefore(ctx context.Context, before, lower, limit int) ([]int, error) {
	rows, err := s.duckRead.QueryContext(ctx, `SELECT DISTINCT e.d FROM `+sqlByCode("stock_daily_ext", "e")+` WHERE e.d<? AND e.d>=? ORDER BY e.d DESC LIMIT ?`, before, lower, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int
	for rows.Next() {
		var d int
		if err := rows.Scan(&d); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}
