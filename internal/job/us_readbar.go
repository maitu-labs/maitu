package job

// 美股 K 线读盘的输入（方案 U3）：看盘页读盘接口与 mt readbar-backtest -market us 共用，口径与美股日 K 一致——
// 存的是不复权日线，按拆股前复权（最后一根等于真实价格），分红不调价；日期是美东当地日期；美股没有涨跌停。

import (
	"context"
	"math"

	"market-thermometer/internal/indicator/readbar"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
)

// USReadbarDays 把不复权日线与公司行动换成读盘输入：拆股比例（新股数 / 旧股数）记在除权日的 Mult 上
// （前收按比例折算到当日口径），分红不调整。缺失的开高低（0）保持 0，读盘按“缺开高低”处理。
func USReadbarDays(bars []store.IntlBar, actions []store.IntlAction) []readbar.RawDay {
	split := map[string]float64{}
	for _, a := range actions {
		if a.SplitRatio > 0 && a.SplitRatio != 1 && !math.IsInf(a.SplitRatio, 0) {
			split[a.ExDate] = a.SplitRatio
		}
	}
	days := make([]readbar.RawDay, 0, len(bars))
	for _, b := range bars {
		if !(b.Close > 0) {
			continue
		}
		d := readbar.RawDay{Date: b.Date, Close: b.Close, Mult: 1}
		if m, ok := split[b.Date]; ok {
			d.Mult = m
		}
		if b.High > 0 && b.Low > 0 && b.Open > 0 {
			d.Open, d.High, d.Low, d.Volume = b.Open, b.High, b.Low, b.Volume
		}
		days = append(days, d)
	}
	return days
}

// USReadbarAdjust 把读盘输入前复权（美股没有涨跌停：涨跌幅为 0，不标涨跌停与一字板）。
func USReadbarAdjust(days []readbar.RawDay) []readbar.Bar {
	digits := 2
	if n := len(days); n > 0 {
		digits = market.USMeta.PriceDigits(market.USMeta.Kind, days[n-1].Close)
	}
	return readbar.Adjust(days, 0, digits)
}

// USReadbarBars 读一只美股截至 last（含，美东当地日期；空为不限）的日线并前复权。
func USReadbarBars(ctx context.Context, st *store.Store, symbol, last string) ([]readbar.Bar, error) {
	bars, err := st.IntlBars(ctx, USMarketID, symbol, "", last)
	if err != nil {
		return nil, err
	}
	actions, err := st.IntlActions(ctx, USMarketID, symbol)
	if err != nil {
		return nil, err
	}
	return USReadbarAdjust(USReadbarDays(bars, actions)), nil
}
