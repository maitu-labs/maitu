package store

import (
	"context"
	"time"
)

// StockBarRef 是某代码的一根已存日线（用于盘后包增量对接，P10-A1）。
type StockBarRef struct {
	Date  string
	Close float64
	Mult  float64
}

// StockBarsOnDate 返回 date 当天已存在的全部个股 / 基金日线。
func (s *Store) StockBarsOnDate(ctx context.Context, date string) (map[string]StockBarRef, error) {
	rows, err := s.duckRead.QueryContext(ctx, `SELECT b.code, b.close, b.mult FROM `+sqlByCode("stock_bar", "b")+` WHERE b.d=?`, dateInt(date))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]StockBarRef{}
	for rows.Next() {
		var code string
		ref := StockBarRef{Date: date}
		if err := rows.Scan(&code, &ref.Close, &ref.Mult); err != nil {
			return nil, err
		}
		out[code] = ref
	}
	return out, rows.Err()
}

// LatestStockBarsBefore 返回每个代码在 date 之前（lookbackDays 天内）最近一根日线。
func (s *Store) LatestStockBarsBefore(ctx context.Context, date string, lookbackDays int) (map[string]StockBarRef, error) {
	day, err := time.Parse(time.DateOnly, date)
	if err != nil {
		return nil, err
	}
	since := day.AddDate(0, 0, -lookbackDays).Format(time.DateOnly)
	// (code, d) 为主键，row_number()=1 即每个代码窗口内日期最大的一根，等价于 max(d) + arg_max(close, d)，两种分析引擎通用。
	rows, err := s.duckRead.QueryContext(ctx, `SELECT code, d, close FROM (
		SELECT b.code, b.d, b.close, row_number() OVER (PARTITION BY b.code ORDER BY b.d DESC) AS rn
		FROM `+sqlByCode("stock_bar", "b")+` WHERE b.d<? AND b.d>=?
	) AS latest WHERE rn=1`, dateInt(date), dateInt(since))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]StockBarRef{}
	for rows.Next() {
		var code string
		var d int
		var ref StockBarRef
		if err := rows.Scan(&code, &d, &ref.Close); err != nil {
			return nil, err
		}
		ref.Date = intDate(d)
		out[code] = ref
	}
	return out, rows.Err()
}
