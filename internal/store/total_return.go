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
	var c TotalReturnCoverage
	err := s.duckRead.QueryRowContext(ctx, `
 WITH cal AS (SELECT DISTINCT trade_date AS d FROM raw_metric WHERE metric=?),
 tr AS (SELECT trade_date AS d FROM raw_metric WHERE metric=? AND source='csindex' AND value>0)
 SELECT COALESCE(MIN(cal.d),''), COALESCE(MAX(cal.d),''), COUNT(*), COUNT(tr.d),
 COALESCE(MAX(tr.d),''), COALESCE(MIN(CASE WHEN tr.d IS NULL THEN cal.d END),''),
 COALESCE(MAX(CASE WHEN tr.d IS NULL THEN cal.d END),''),
 (SELECT COALESCE(MAX(trade_date),'') FROM raw_metric WHERE metric=? AND source=?)
 FROM cal LEFT JOIN tr ON tr.d=cal.d`, string(ds.CNHS300Close), string(ds.CNHS300TRClose), string(ds.CNHS300TRClose), ds.HS300TREstimatedSource).
		Scan(&c.First, &c.Last, &c.Required, &c.Real, &c.Latest, &c.GapFrom, &c.GapTo, &c.Estimated)
	return c, err
}
