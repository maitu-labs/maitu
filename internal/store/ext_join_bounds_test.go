package store

import (
	"context"
	"testing"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/valuation"
)

// 写扩展字段时联表的大表只取本批的代码与日期范围（避免 DuckDB 把整张 stock_bar 建成哈希表）。
// 这里确认过滤以后结果不变：多只、多日、不连续的日期，高低价照样按收盘价修正；批外的代码与日期不受影响。
func TestUpsertStockExtBoundedJoinClampsAcrossCodesAndDays(t *testing.T) {
	ctx := context.Background()
	st := openOHLCStore(t)
	bars := map[string][]ds.StockBar{
		"510300": {{Date: "2026-12-01", Close: 4.0, Mult: 1}, {Date: "2026-12-10", Close: 4.2, Mult: 1}, {Date: "2026-12-18", Close: 4.5, Mult: 1}},
		"159915": {{Date: "2026-12-10", Close: 2.0, Mult: 1}, {Date: "2026-12-11", Close: 2.1, Mult: 1}},
		"600519": {{Date: "2026-12-10", Close: 1500, Mult: 1}}, // 不在本批
	}
	if err := st.SaveStockBars(ctx, "tdx", bars); err != nil {
		t.Fatal(err)
	}
	// 批外的一行先写好，后面确认它没被改动
	if err := st.SaveStockExt(ctx, map[string][]ds.StockExt{"600519": {{Date: "2026-12-10", Open: 1490, High: 1510, Low: 1480, Volume: 1}}}); err != nil {
		t.Fatal(err)
	}
	ext := map[string][]ds.StockExt{
		// 12-10：高价低于收盘价 → 修正到 4.2；12-18：低价高于收盘价 → 修正到 4.5
		"510300": {{Date: "2026-12-10", Open: 4.1, High: 4.15, Low: 4.0, Volume: 10}, {Date: "2026-12-18", Open: 4.6, High: 4.7, Low: 4.55, Volume: 20}},
		// 12-11：开盘价最高 → 高价取开盘价；收盘价 2.1 低于低价 → 低价修正到 2.1
		"159915": {{Date: "2026-12-11", Open: 2.3, High: 2.2, Low: 2.15, Volume: 30}},
	}
	if err := st.SaveStockExt(ctx, ext); err != nil {
		t.Fatal(err)
	}
	got, err := st.StockExt(ctx, "510300")
	if err != nil || len(got) != 2 {
		t.Fatalf("510300 ext: %+v %v", got, err)
	}
	if got[0].Date != "2026-12-10" || got[0].High != 4.2 || got[0].Low != 4.0 {
		t.Fatalf("510300 12-10 high must be clamped to close: %+v", got[0])
	}
	if got[1].Date != "2026-12-18" || got[1].High != 4.7 || got[1].Low != 4.5 {
		t.Fatalf("510300 12-18 low must be clamped to close: %+v", got[1])
	}
	for _, c := range []struct {
		code      string
		d         int
		high, low float64
	}{{"510300", 20261210, 4.2, 4.0}, {"510300", 20261218, 4.7, 4.5}, {"159915", 20261211, 2.3, 2.1}} {
		if high, low := rawExtHighLow(t, st, c.code, c.d); high != c.high || low != c.low {
			t.Fatalf("%s %d stored high/low = %v/%v, want %v/%v (write must join stock_bar.close)", c.code, c.d, high, low, c.high, c.low)
		}
	}
	got, err = st.StockExt(ctx, "159915")
	if err != nil || len(got) != 1 || got[0].High != 2.3 || got[0].Low != 2.1 {
		t.Fatalf("159915 ext: %+v %v", got, err)
	}
	got, err = st.StockExt(ctx, "600519")
	if err != nil || len(got) != 1 || got[0].Open != 1490 || got[0].High != 1510 || got[0].Low != 1480 {
		t.Fatalf("600519 outside the batch must stay untouched: %+v %v", got, err)
	}

	// 补齐（fillOnly）：多只一起补，只写本地有日线、还没有开高低的日子；已有开高低的不覆盖。
	if err := st.FillStockExtOHLC(ctx, map[string][]ds.StockExt{
		"510300": {
			{Date: "2026-12-01", Open: 3.9, High: 3.95, Low: 3.8, Volume: 5}, // 有日线、没有开高低 → 写，高价修正到 4.0
			{Date: "2026-12-10", Open: 9, High: 9, Low: 9, Volume: 9},        // 已有开高低 → 不覆盖
			{Date: "2026-12-05", Open: 4, High: 4, Low: 4, Volume: 1},        // 本地没有日线 → 不写
		},
		"159915": {{Date: "2026-12-10", Open: 1.9, High: 2.05, Low: 1.85, Volume: 7}}, // 有日线、没有开高低 → 写
	}); err != nil {
		t.Fatal(err)
	}
	got, err = st.StockExt(ctx, "510300")
	if err != nil || len(got) != 3 {
		t.Fatalf("510300 after fill: %+v %v", got, err)
	}
	if got[0].Date != "2026-12-01" || got[0].Open != 3.9 || got[0].High != 4.0 || got[0].Volume != 5 {
		t.Fatalf("510300 12-01 filled: %+v", got[0])
	}
	if high, _ := rawExtHighLow(t, st, "510300", 20261201); high != 4.0 {
		t.Fatalf("510300 12-01 stored high = %v, want 4.0 (fill must join stock_bar.close)", high)
	}
	if got[1].Open != 4.1 || got[1].Volume != 10 {
		t.Fatalf("510300 12-10 existing OHLC must not be overwritten: %+v", got[1])
	}
	got, err = st.StockExt(ctx, "159915")
	if err != nil || len(got) != 2 || got[0].Date != "2026-12-10" || got[0].Open != 1.9 || got[0].Volume != 7 {
		t.Fatalf("159915 after fill: %+v %v", got, err)
	}
}

// 估值写入同样只联本批日期范围内的扩展行：范围内已有行更新估值列，没有扩展行的日子插入，范围外的行不动。
func TestSaveValuationBoundedJoinAcrossCodes(t *testing.T) {
	ctx := context.Background()
	st := openOHLCStore(t)
	if err := st.SaveStockExt(ctx, map[string][]ds.StockExt{
		"600519": {{Date: "2026-12-01", Open: 1, High: 1, Low: 1, Volume: 1}, {Date: "2026-12-10", Open: 2, High: 2, Low: 2, Volume: 2}},
		"000001": {{Date: "2026-12-11", Open: 3, High: 3, Low: 3, Volume: 3}},
	}); err != nil {
		t.Fatal(err)
	}
	mv1, mv2, mv3 := 100.0, 200.0, 300.0
	n, err := st.SaveValuation(ctx, map[string][]valuation.Row{
		"600519": {{D: 20261210, TotalMV: &mv1}, {D: 20261211, TotalMV: &mv2}}, // 12-10 更新，12-11 插入
		"000001": {{D: 20261211, TotalMV: &mv3}},                               // 更新
	})
	if err != nil || n != 3 {
		t.Fatalf("saved %d %v", n, err)
	}
	got, err := st.StockExt(ctx, "600519")
	if err != nil || len(got) != 3 {
		t.Fatalf("600519: %+v %v", got, err)
	}
	if got[0].TotalMV != nil || got[0].Open != 1 {
		t.Fatalf("600519 12-01 outside the batch must stay untouched: %+v", got[0])
	}
	if got[1].TotalMV == nil || *got[1].TotalMV != mv1 || got[1].Open != 2 {
		t.Fatalf("600519 12-10 updated: %+v", got[1])
	}
	if got[2].Date != "2026-12-11" || got[2].TotalMV == nil || *got[2].TotalMV != mv2 || got[2].High != 0 {
		t.Fatalf("600519 12-11 inserted valuation-only row: %+v", got[2])
	}
	got, err = st.StockExt(ctx, "000001")
	if err != nil || len(got) != 1 || got[0].TotalMV == nil || *got[0].TotalMV != mv3 || got[0].Open != 3 {
		t.Fatalf("000001: %+v %v", got, err)
	}
}

// rawExtHighLow 直接读表里存的高低价（StockExt 读取时还会再按收盘价夹一次，看不出写入时有没有联到日线）。
func rawExtHighLow(t *testing.T, st *Store, code string, d int) (float64, float64) {
	t.Helper()
	var high, low float64
	if err := st.duck.QueryRow(`SELECT high, low FROM stock_daily_ext WHERE code=? AND d=?`, code, d).Scan(&high, &low); err != nil {
		t.Fatalf("raw ext %s %d: %v", code, d, err)
	}
	return high, low
}
