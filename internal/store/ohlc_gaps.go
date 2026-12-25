package store

import (
	"context"
	"sort"
)

// 只有收盘价的日线：stock_bar 有这一天（收盘价、除权乘数），stock_daily_ext 却没有开高低
// （没有扩展行，或者只有估值推算补的行）。K 线上这些日子画不出蜡烛和量柱。
// 一字板（开高低收相同）是真实行情，不算缺失。

// OHLCGapCount 是一只证券缺开高低的根数。
type OHLCGapCount struct {
	Code    string
	Missing int // 缺少同日开高低的日线根数
}

// OHLCGapSummary 是全库“只有收盘价”日线的统计。
type OHLCGapSummary struct {
	Bars  int            // 全部日线根数
	Codes []OHLCGapCount // 缺开高低的证券，缺得多的在前
}

// Missing 返回缺开高低的日线总根数。
func (s OHLCGapSummary) Missing() int {
	n := 0
	for _, c := range s.Codes {
		n += c.Missing
	}
	return n
}

// StockOHLCGapSummary 按代码与日期匹配，避免孤立的扩展行抵消缺口。
// 普通版逐只数：ctx 标成后台扫描（WithBackgroundScan）时，用户在等别的全市场结果就先让路。
func (s *Store) StockOHLCGapSummary(ctx context.Context) (OHLCGapSummary, error) {
	var out OHLCGapSummary
	add := func(code string, bars, ohlc int) {
		out.Bars += bars
		if bars > ohlc {
			out.Codes = append(out.Codes, OHLCGapCount{Code: code, Missing: bars - ohlc})
		}
	}
	if !duckDialect() {
		err := s.sqliteScan().ohlcCounts(ctx, add)
		sortOHLCGaps(out.Codes)
		return out, err
	}
	rows, err := s.duckRead.QueryContext(ctx, `SELECT b.code, COUNT(*), COUNT(e.d) FROM stock_bar b
		LEFT JOIN stock_daily_ext e ON b.code=e.code AND b.d=e.d AND e.high>0 GROUP BY b.code`)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var code string
		var bars, ohlc int
		if err := rows.Scan(&code, &bars, &ohlc); err != nil {
			return out, err
		}
		add(code, bars, ohlc)
	}
	sortOHLCGaps(out.Codes)
	return out, rows.Err()
}

// sortOHLCGaps 把缺得多的排在前面，一样多的按代码。
func sortOHLCGaps(gaps []OHLCGapCount) {
	sort.Slice(gaps, func(i, j int) bool {
		if gaps[i].Missing != gaps[j].Missing {
			return gaps[i].Missing > gaps[j].Missing
		}
		return gaps[i].Code < gaps[j].Code
	})
}

// OHLCGap 是一只证券缺开高低的日线区间（逐日联表得出，供补齐任务确定请求范围）。
type OHLCGap struct {
	Code     string
	Missing  int
	From, To string // 第一根与最后一根缺开高低的日期
}

// StockOHLCGaps 逐日联表找出缺开高低的日线，按代码汇总。codes 为空时查全库。
func (s *Store) StockOHLCGaps(ctx context.Context, codes []string) ([]OHLCGap, error) {
	q := `SELECT b.code, COUNT(*), MIN(b.d), MAX(b.d) FROM stock_bar b
		LEFT JOIN stock_daily_ext e ON e.code = b.code AND e.d = b.d
		WHERE (e.code IS NULL OR e.high IS NULL OR e.high <= 0)`
	var args []any
	if len(codes) > 0 {
		q += ` AND b.code IN (` + placeholders(len(codes)) + `)`
		for _, c := range codes {
			args = append(args, c)
		}
	}
	rows, err := s.duckRead.QueryContext(ctx, q+` GROUP BY b.code ORDER BY b.code`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []OHLCGap
	for rows.Next() {
		var g OHLCGap
		var from, to int
		if err := rows.Scan(&g.Code, &g.Missing, &from, &to); err != nil {
			return nil, err
		}
		g.From, g.To = intDate(from), intDate(to)
		out = append(out, g)
	}
	return out, rows.Err()
}
