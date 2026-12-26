package job

import (
	"math"
	"slices"
	"strings"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/sim"
	"market-thermometer/internal/store"
)

// 日期按市场日历走，不按个股的下一根 K 线走。cutoff 为北京时间今天，不含当天。
func saleWindow(from string, bars []ds.StockBar, bench map[string]float64, cal store.TradingCalendar, cutoff string) sim.JournalMove {
	day, err := time.Parse(time.DateOnly, from)
	if err != nil || from >= cutoff {
		return sim.JournalMove{Note: "成交日期无法核实"}
	}
	dates := []string{from}
	for len(dates) < 6 {
		day = day.AddDate(0, 0, 1)
		if day.Format(time.DateOnly) >= cutoff {
			break
		}
		if cal.Open(day) {
			dates = append(dates, day.Format(time.DateOnly))
		}
	}
	m := sim.JournalMove{Days: len(dates) - 1}
	if m.Days == 5 {
		m.To = dates[5]
	}
	positive := func(p float64) bool { return p > 0 && !math.IsInf(p, 0) }
	var start, end float64
	mult := 1.0
	for i, d := range dates {
		if !positive(bench[d]) {
			m.Note = d + " 缺沪深300收盘，无法核对交易日"
			return m
		}
		j, ok := slices.BinarySearchFunc(bars, d, func(b ds.StockBar, d string) int { return strings.Compare(b.Date, d) })
		if !ok || !positive(bars[j].Close) {
			m.Note = d + " 停牌或缺少日线"
			return m
		}
		if i == 0 {
			start = bars[j].Close
			continue
		}
		mult *= bars[j].Mult
		if !positive(mult) {
			m.Note = d + " 缺少有效除权乘数"
			return m
		}
		end = bars[j].Close
	}
	if m.Days == 5 {
		stock, index := end*mult/start, bench[m.To]/bench[from]
		if !positive(stock) || !positive(index) {
			m.Note = "区间收盘数据异常"
			return m
		}
		m.Stock, m.Bench = new(stock-1), new(index-1)
	}
	return m
}
