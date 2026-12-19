package store

import (
	"context"
	"strings"
)

// ZeroVolumeGroup 是一组成交量为 0 的已收盘加密 K 线（数据健康“数值一致性”）。
type ZeroVolumeGroup struct {
	Venue, Market, Symbol, Interval string
	Count                           int
}

// ZeroVolumeCryptoBars 统计 [since, before)（Unix 毫秒，按开盘时间）内、周期属于 intervals、成交量 ≤0 的加密 K 线，
// 按交易所 / 市场 / 交易对 / 周期分组。before 由调用方给到“已收盘”的边界，未收盘的那根不算。两种分析库引擎都能跑。
func (s *Store) ZeroVolumeCryptoBars(ctx context.Context, since, before int64, intervals []string) ([]ZeroVolumeGroup, error) {
	if len(intervals) == 0 {
		return nil, nil
	}
	args := []any{since, before}
	for _, iv := range intervals {
		args = append(args, iv)
	}
	rows, err := s.duck.QueryContext(ctx, `SELECT venue, market, symbol, interval, COUNT(*) FROM crypto_bar
		WHERE t>=? AND t<? AND volume<=0 AND interval IN (`+strings.TrimSuffix(strings.Repeat("?,", len(intervals)), ",")+`)
		GROUP BY venue, market, symbol, interval ORDER BY COUNT(*) DESC, symbol, interval`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ZeroVolumeGroup
	for rows.Next() {
		var g ZeroVolumeGroup
		if err := rows.Scan(&g.Venue, &g.Market, &g.Symbol, &g.Interval, &g.Count); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// ZeroVolumeStockDays 返回本地最新一个交易日里“有开盘价或成交额、成交量却 ≤0”的个股日线（前后矛盾），
// 最多给 limit 个代码作样例。停牌股没有扩展行，不会被算进来。
func (s *Store) ZeroVolumeStockDays(ctx context.Context, limit int) (string, int, []string, error) {
	var d int
	if err := s.duck.QueryRowContext(ctx, `SELECT COALESCE(MAX(d),0) FROM stock_daily_ext`).Scan(&d); err != nil || d == 0 {
		return "", 0, nil, err
	}
	rows, err := s.duck.QueryContext(ctx, `SELECT code FROM stock_daily_ext
		WHERE d=? AND COALESCE(volume,0)<=0 AND (COALESCE(amount,0)>0 OR COALESCE(open,0)>0) ORDER BY code`, d)
	if err != nil {
		return "", 0, nil, err
	}
	defer rows.Close()
	n := 0
	var codes []string
	for rows.Next() {
		var code string
		if err := rows.Scan(&code); err != nil {
			return "", 0, nil, err
		}
		n++
		if len(codes) < limit {
			codes = append(codes, code)
		}
	}
	return intDate(d), n, codes, rows.Err()
}
