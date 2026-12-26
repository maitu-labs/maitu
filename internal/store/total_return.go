package store

import (
	"context"

	ds "market-thermometer/internal/datasource"
)

// TotalReturnCoverage 按多因子使用的沪深300 各源并集日历核对。只看头尾会漏掉中间断档。
type TotalReturnCoverage struct {
	First, Last, Latest, Estimated, GapFrom, GapTo string
	Required, Real                                 int
}

func (s *Store) HS300TotalReturnCoverage(ctx context.Context) (TotalReturnCoverage, error) {
	return s.HS300TotalReturnRange(ctx, "0001-01-01", "9999-12-31")
}

// HS300TotalReturnRange 用相同日历核对某段，断点续补时不再请求已齐的区间。
func (s *Store) HS300TotalReturnRange(ctx context.Context, from, to string) (TotalReturnCoverage, error) {
	var c TotalReturnCoverage
	err := s.duckRead.QueryRowContext(ctx, `
 WITH cal AS (SELECT DISTINCT trade_date AS d FROM raw_metric WHERE metric=? AND trade_date BETWEEN ? AND ?),
 tr AS (SELECT trade_date AS d FROM raw_metric WHERE metric=? AND source='csindex' AND value>0)
 SELECT COALESCE(MIN(cal.d),''), COALESCE(MAX(cal.d),''), COUNT(*), COUNT(tr.d),
 COALESCE(MAX(tr.d),''), COALESCE(MIN(CASE WHEN tr.d IS NULL THEN cal.d END),''),
 COALESCE(MAX(CASE WHEN tr.d IS NULL THEN cal.d END),''),
 (SELECT COALESCE(MAX(trade_date),'') FROM raw_metric WHERE metric=? AND source=? AND trade_date BETWEEN ? AND ?)
 FROM cal LEFT JOIN tr ON tr.d=cal.d`, string(ds.CNHS300Close), from, to, string(ds.CNHS300TRClose), string(ds.CNHS300TRClose), ds.HS300TREstimatedSource, from, to).
		Scan(&c.First, &c.Last, &c.Required, &c.Real, &c.Latest, &c.GapFrom, &c.GapTo, &c.Estimated)
	return c, err
}

// HS300TotalReturnGaps 按自然日合并连续缺口，避免把两段缺口之间已有实值的日期算进去。
func (s *Store) HS300TotalReturnGaps(ctx context.Context) ([][2]string, error) {
	rows, err := s.duckRead.QueryContext(ctx, `SELECT cal.d
		FROM (SELECT DISTINCT trade_date AS d FROM raw_metric WHERE metric=?) cal
		LEFT JOIN raw_metric tr ON tr.trade_date=cal.d AND tr.metric=? AND tr.source='csindex' AND tr.value>0 WHERE tr.trade_date IS NULL ORDER BY cal.d`,
		string(ds.CNHS300Close), string(ds.CNHS300TRClose))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var gaps [][2]string
	var prev int
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			return nil, err
		}
		// 只合并同月相邻日，以免把周末或假期当成区间内第一个缺失日期。
		day := dateInt(d)
		if len(gaps) == 0 || day != prev+1 {
			gaps = append(gaps, [2]string{d, d})
		} else {
			gaps[len(gaps)-1][1] = d
		}
		prev = day
	}
	return gaps, rows.Err()
}
