package store

import (
	"context"
	"database/sql"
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
	rows, err := s.duckRead.QueryContext(ctx, `SELECT venue, market, symbol, interval, COUNT(*) FROM crypto_bar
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
	upTo, err := s.marketCutoff(ctx, 99991231)
	if err != nil {
		return "", 0, nil, err
	}
	var last sql.NullInt64
	if err := s.duckRead.QueryRowContext(ctx, sqlEdgeDay("MAX", "stock_daily_ext", "d<=?"), upTo).Scan(&last); err != nil || last.Int64 == 0 {
		return "", 0, nil, err
	}
	d := int(last.Int64)
	rows, err := s.duckRead.QueryContext(ctx, `SELECT e.code FROM `+sqlByCode("stock_daily_ext", "e")+`
		WHERE e.d=? AND COALESCE(e.volume,0)<=0 AND (COALESCE(e.amount,0)>0 OR COALESCE(e.open,0)>0) ORDER BY e.code`, d)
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
