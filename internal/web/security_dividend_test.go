package web

import (
	"math"
	"testing"

	ds "market-thermometer/internal/datasource"
)

func TestFillDividendYieldsMatchesScreenerRule(t *testing.T) {
	bars := []ds.StockBar{
		{Date: "2025-06-30", Close: 1400, Mult: 1},
		{Date: "2025-12-31", Close: 1500, Mult: 1},
		{Date: "2026-06-26", Close: 1450, Mult: 1},
		{Date: "2026-09-30", Close: 1600, Mult: 1},
	}
	divs := []ds.CashDividend{
		{ExDate: "2024-06-19", CashPerShare: 30.876}, {ExDate: "2025-06-26", CashPerShare: 27.673},
		{ExDate: "2025-12-19", CashPerShare: 23.957}, {ExDate: "2026-06-26", CashPerShare: 28.02423},
	}
	reports := []fundamentalRow{{ReportDate: "2026-09-30"}, {ReportDate: "2026-06-30"}, {ReportDate: "2025-12-31"}, {ReportDate: "2023-12-31"}}
	fillDividendYields("600519", reports, bars, divs)
	want := []float64{(23.957 + 28.02423) / 1600 * 100, (23.957 + 28.02423) / 1450 * 100, (27.673 + 23.957) / 1500 * 100}
	for i, w := range want {
		if reports[i].DivYieldTTM == nil || math.Abs(*reports[i].DivYieldTTM-w) > 1e-3 {
			t.Fatalf("%s 股息率：%v，想要 %.4f", reports[i].ReportDate, reports[i].DivYieldTTM, w)
		}
	}
	if reports[3].DivYieldTTM != nil {
		t.Fatalf("早于本地第一根日线的报告期算不出，保持未披露：%v", *reports[3].DivYieldTTM)
	}
	// 2026-06-30 落在非交易日也行：取之前最近一个交易日（2026-06-26）的收盘价。
	none := []fundamentalRow{{ReportDate: "2026-09-30"}}
	fillDividendYields("600519", none, bars, []ds.CashDividend{{ExDate: "2024-06-19", CashPerShare: 30}})
	if none[0].DivYieldTTM == nil || *none[0].DivYieldTTM != 0 {
		t.Fatalf("分红记录覆盖到那一年却没有分红：记为 0，而不是未披露：%v", none[0].DivYieldTTM)
	}
}
