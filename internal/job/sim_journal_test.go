package job

import (
	"math"
	"strings"
	"testing"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/sim"
	"market-thermometer/internal/store"
)

func TestSaleWindowFixedTradingDates(t *testing.T) {
	days := []string{"2026-12-14", "2026-12-15", "2026-12-16", "2026-12-17", "2026-12-18", "2026-12-21", "2026-12-22"}
	benchmark := map[string]float64{}
	var bars []ds.StockBar
	for i, d := range days {
		benchmark[d] = float64(100 + i)
		bars = append(bars, ds.StockBar{Date: d, Close: 50, Mult: 1})
	}
	bars[0].Close, bars[0].Mult = 100, 3 // 成交日自身的除权不计入区间
	bars[2].Mult, bars[5].Close, bars[6].Close = 2, 51, 90
	check := func(cutoff string) sim.JournalMove {
		return saleWindow(days[0], bars, benchmark, store.TradingCalendar{}, cutoff)
	}
	if m := check(days[5]); m.Days != 4 || m.Stock != nil || m.Bench != nil || m.To != "" {
		t.Fatalf("今天的收盘不能提前用：%+v", m)
	}
	if m := check(days[6]); m.To != days[5] || m.Stock == nil || m.Bench == nil ||
		math.Abs(*m.Stock-0.02) > 1e-10 || math.Abs(*m.Bench-0.05) > 1e-10 {
		t.Fatalf("卖出后除权与指数对照：%+v", m)
	}
	delete(benchmark, days[5])
	if m := check("2026-12-23"); m.Bench != nil || !strings.Contains(m.Note, "沪深300") {
		t.Fatalf("基准缺口不能拿第六天补：%+v", m)
	}
	benchmark[days[5]] = 101
	if m := check("2026-12-23"); m.Stock == nil || m.Bench == nil || *m.Stock <= *m.Bench {
		t.Fatalf("标的应跑赢基准：%+v", m)
	}
	bars[2].Mult = 0
	if m := check("2026-12-23"); m.Stock != nil || !strings.Contains(m.Note, "除权") {
		t.Fatalf("缺乘数不能当 1：%+v", m)
	}
	bars = append(bars[:2], bars[3:]...)
	if m := check("2026-12-23"); m.Stock != nil || !strings.Contains(m.Note, "12-16") || m.To != days[5] {
		t.Fatalf("停牌或缺日线不能跳过：%+v", m)
	}
	if m := saleWindow(days[0], bars, benchmark, store.TradingCalendar{days[2]: false}, "2026-12-23"); m.To != days[6] {
		t.Fatalf("已知休市日不算交易日：%+v", m)
	}
}
