package job

import (
	"context"
	"fmt"
	"slices"
	"time"

	"market-thermometer/internal/backtest"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/portfolio"
	"market-thermometer/internal/store"
)

// RunRotationBacktest 读取本地复权日线，缺少历史时按需通过已配置的数据源加载。
func (r *Runner) RunRotationBacktest(ctx context.Context, spec backtest.RotationSpec, refresh bool) (backtest.RotationResult, error) {
	if err := backtest.ValidateRotationSpec(&spec); err != nil {
		return backtest.RotationResult{}, err
	}
	universe, err := r.rotationUniverse(ctx, spec, refresh)
	if err != nil {
		return backtest.RotationResult{}, err
	}
	result := backtest.RunRotation(spec, universe)
	if len(result.Dates) < 2 {
		return result, fmt.Errorf("回测区间内有效行情不足两日")
	}
	return result, nil
}

func (r *Runner) rotationUniverse(ctx context.Context, spec backtest.RotationSpec, refresh bool) (map[string][]backtest.CustomSeriesPoint, error) {
	codes := slices.Clone(spec.Universe)
	if spec.SafeAsset != "" {
		codes = append(codes, spec.SafeAsset)
	}
	end := ds.LatestFinalDate(r.now())
	if spec.To != "" {
		end = min(end, spec.To)
	}
	universe := make(map[string][]backtest.CustomSeriesPoint, len(codes))
	for _, code := range codes {
		var err error
		if slices.ContainsFunc(ds.MajorIndices, func(m ds.MajorIndexDef) bool { return m.Code == code }) {
			var bars []ds.IndexDailyBar
			bars, _, err = r.store.IndexBars(ctx, code, "2005-01-01", end)
			if err == nil && refresh && (len(bars) == 0 || bars[len(bars)-1].Date < end) {
				from := time.Date(2005, 1, 1, 0, 0, 0, 0, ds.Shanghai)
				if len(bars) > 0 {
					last, _ := time.Parse(time.DateOnly, bars[len(bars)-1].Date)
					from = last.AddDate(0, 0, 1)
				}
				fctx, cancel := context.WithTimeout(ctx, 8*time.Second)
				until, _ := time.Parse(time.DateOnly, end)
				source, fetched, fetchErr := r.indexFallback(fctx, code, false, from, until, r.now())
				cancel()
				if fetchErr == nil {
					err = r.store.UpsertIndexBars(ctx, code, source, fetched, r.now())
					bars = append(bars, fetched...)
				}
			}
			for _, b := range bars {
				universe[code] = append(universe[code], backtest.CustomSeriesPoint{Date: b.Date, Close: b.Close})
			}
		} else if ds.TradingKind(code) == ds.KindFund {
			var bars []ds.StockBar
			bars, err = r.store.StockBars(ctx, code, "")
			if err == nil && refresh && r.HasStockSource() {
				bars, err = r.refreshStrategyBars(ctx, code, store.SecFund, spec.To, bars)
			}
			if err == nil {
				err = r.ensureCodeHistory(ctx, code, len(bars) > 0)
			}
			dates, close, mult := make([]string, len(bars)), make([]float64, len(bars)), make([]float64, len(bars))
			for i, b := range bars {
				dates[i], close[i], mult[i] = b.Date, b.Close, b.Mult
			}
			adjusted := portfolio.HFQ(dates, close, mult)
			byDate, extErr := r.stockExtByDate(ctx, code)
			if extErr != nil {
				return nil, extErr
			}
			names, _ := r.store.SecurityNames(ctx, []store.Security{{Kind: store.SecFund, Code: code}}) // 读不到名称时按没有名称判断
			name := names[store.SecFund+":"+code]
			for i, date := range dates {
				if date <= end {
					e := byDate[date]
					// 不复权收盘、除权乘数与名称供轮动回测判断涨跌停
					universe[code] = append(universe[code], backtest.CustomSeriesPoint{Date: date, Close: adjusted[date], RawClose: close[i], Mult: mult[i], Name: name, Volume: e.Volume, VolumeKnown: e.VolumeKnown()})
				}
			}
		} else {
			return nil, fmt.Errorf("轮动标的 %s 须为场内 ETF 或支持的宽基指数", code)
		}
		if err != nil {
			return nil, err
		}
		if len(universe[code]) == 0 {
			return nil, fmt.Errorf("%s 缺少日线，请先同步该标的", code)
		}
	}
	return universe, nil
}
