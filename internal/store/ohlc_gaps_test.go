package store

import (
	"context"
	"math"
	"path/filepath"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/store/storetest"
	"market-thermometer/internal/valuation"
)

func openOHLCStore(t *testing.T) *Store {
	t.Helper()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "t.db"), Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

// 日线与开高低同一批提交：两边都写进去，stock_list.last_date 按来源推进，没有“只有收盘价”的日线。
func TestSaveStockBatchWritesBarsAndExtTogether(t *testing.T) {
	ctx := context.Background()
	st := openOHLCStore(t)
	now := time.Date(2026, 12, 14, 20, 0, 0, 0, ds.Shanghai)
	if err := st.UpsertStockList(ctx, []ds.Stock{{Code: "002594", Kind: ds.KindStock}, {Code: "600519", Kind: ds.KindStock}}, now); err != nil {
		t.Fatal(err)
	}
	bySource := map[string]map[string][]ds.StockBar{
		"tdx":     {"002594": {{Date: "2026-09-17", Close: 85, Mult: 1}, {Date: "2026-09-18", Close: 84.3, Mult: 1}}},
		"tencent": {"600519": {{Date: "2026-09-18", Close: 1500, Mult: 1}}},
	}
	ext := map[string][]ds.StockExt{
		"002594": {{Date: "2026-09-17", Open: 84, High: 86, Low: 83.5, Volume: 1e7, Amount: 8.5e8}, {Date: "2026-09-18", Open: 85, High: 85.5, Low: 84, Volume: 9e6, Amount: 7.6e8}},
		"600519": {{Date: "2026-09-18", Open: 1490, High: 1510, Low: 1480, Volume: 3e6}}, // 腾讯不带成交额
	}
	if err := st.SaveStockBatch(ctx, bySource, ext); err != nil {
		t.Fatal(err)
	}
	e, err := st.StockExt(ctx, "002594")
	if err != nil || len(e) != 2 || e[1].Open != 85 || e[1].High != 85.5 || e[1].Low != 84 || e[1].Volume != 9e6 {
		t.Fatalf("002594 ext: %+v %v", e, err)
	}
	list, err := st.StockList(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range list {
		if s.LastDate != "2026-09-18" {
			t.Fatalf("last_date not advanced: %+v", s)
		}
	}
	sum, err := st.StockOHLCGapSummary(ctx)
	if err != nil || sum.Bars != 3 || len(sum.Codes) != 0 {
		t.Fatalf("summary after atomic save: %+v %v", sum, err)
	}

	// 来源不提供成交额（记为 NULL）时，不覆盖已有的成交额。
	if err := st.SaveStockExt(ctx, map[string][]ds.StockExt{"002594": {{Date: "2026-09-18", Open: 85, High: 85.5, Low: 84, Volume: 9e6}}}); err != nil {
		t.Fatal(err)
	}
	if e, _ := st.StockExt(ctx, "002594"); e[1].Amount != 7.6e8 {
		t.Fatalf("amount should be kept when the source has none: %+v", e[1])
	}

	// 取消的请求：日线与开高低都不写（不会只写进一半）。
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	more := map[string]map[string][]ds.StockBar{"tdx": {"002594": {{Date: "2026-09-21", Close: 83, Mult: 1}}}}
	if err := st.SaveStockBatch(canceled, more, map[string][]ds.StockExt{"002594": {{Date: "2026-09-21", Open: 84, High: 84, Low: 82, Volume: 1}}}); err == nil {
		t.Fatal("canceled save should fail")
	}
	if bars, _ := st.StockBars(ctx, "002594", ""); len(bars) != 2 {
		t.Fatalf("canceled save must not leave bars: %+v", bars)
	}
}

// 识别“只有收盘价”的日线：没有扩展行、或只有估值推算补的行（开高低为空）都算；一字板不算。
func TestStockOHLCGaps(t *testing.T) {
	ctx := context.Background()
	st := openOHLCStore(t)
	bars := map[string][]ds.StockBar{
		"002594": {{Date: "2026-09-16", Close: 86, Mult: 1}, {Date: "2026-09-17", Close: 85, Mult: 1}, {Date: "2026-09-18", Close: 84.3, Mult: 1}},
		"600519": {{Date: "2026-09-17", Close: 1500, Mult: 1}, {Date: "2026-09-18", Close: 1500, Mult: 1}},
	}
	if err := st.SaveStockBars(ctx, "tdx", bars); err != nil {
		t.Fatal(err)
	}
	// 002594：只有最后一天有开高低；09-16 有估值推算补的行（没有开高低）
	if err := st.SaveStockExt(ctx, map[string][]ds.StockExt{
		"002594": {{Date: "2026-09-18", Open: 85, High: 85.5, Low: 84, Volume: 1}},
		"600519": {{Date: "2026-09-17", Open: 1500, High: 1500, Low: 1500, Volume: 1}, {Date: "2026-09-18", Open: 1490, High: 1510, Low: 1480, Volume: 1}},
	}); err != nil {
		t.Fatal(err)
	}
	mv := 6.7e11
	if _, err := st.SaveValuation(ctx, map[string][]valuation.Row{"002594": {{D: 20260916, TotalMV: &mv, FloatMV: &mv}}}); err != nil {
		t.Fatal(err)
	}
	if e, _ := st.StockExt(ctx, "002594"); len(e) != 2 || e[0].High != 0 || e[0].TotalMV == nil {
		t.Fatalf("valuation-only row should have no OHLC: %+v", e)
	}

	sum, err := st.StockOHLCGapSummary(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if sum.Bars != 5 || len(sum.Codes) != 1 || sum.Codes[0] != (OHLCGapCount{Code: "002594", Missing: 2}) || sum.Missing() != 2 {
		t.Fatalf("summary: %+v", sum)
	}
	gaps, err := st.StockOHLCGaps(ctx, nil)
	if err != nil || len(gaps) != 1 || gaps[0] != (OHLCGap{Code: "002594", Missing: 2, From: "2026-09-16", To: "2026-09-17"}) {
		t.Fatalf("gaps: %+v %v", gaps, err)
	}
	if gaps, err := st.StockOHLCGaps(ctx, []string{"600519"}); err != nil || len(gaps) != 0 {
		t.Fatalf("filtered gaps: %+v %v", gaps, err)
	}
}

// 字面量批量写入：数字原样往返，NaN 记 NULL，带引号等字符的字符串直接拒绝（不拼进 SQL）。
func TestBulkInsertLiteral(t *testing.T) {
	ctx := context.Background()
	st := openOHLCStore(t)
	flat := []extRow{
		{code: "002594", d: 20260918, e: ds.StockExt{Open: 84.3, High: 1.0 / 3, Low: 1e-7, Volume: 7.676e7, Amount: 5.93e9}},
		{code: "002594", d: 20260917, e: ds.StockExt{Open: math.NaN(), High: 85, Low: 84, Volume: 1}},
	}
	tx, err := st.duck.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := upsertStockExtTx(ctx, tx, flat, false, new(int)); err != nil {
		tx.Rollback()
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	e, err := st.StockExt(ctx, "002594")
	if err != nil || len(e) != 2 || e[1].Open != 84.3 || e[1].Volume != 7.676e7 || e[1].Amount != 5.93e9 || e[0].Open != 0 {
		t.Fatalf("round trip: %+v %v", e, err)
	}
	if e[1].Low != 1e-7 {
		t.Fatalf("low lost precision: %v", e[1].Low)
	}
	tx, err = st.duck.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	for _, bad := range []any{"x'); DROP TABLE stock_bar; --", "a b", true, float32(1)} {
		if err := bulkInsertLiteral(ctx, tx, `INSERT INTO ext_stage(code) VALUES `, [][]any{{bad}}, 0); err == nil {
			t.Fatalf("%#v should be rejected", bad)
		}
	}
}

// 补齐只写缺开高低、且本地有日线的日子：已有的开高低（盘后包的精确成交量）不覆盖，估值保留。
func TestFillStockExtOHLC(t *testing.T) {
	ctx := context.Background()
	st := openOHLCStore(t)
	if err := st.SaveStockBars(ctx, "tdx", map[string][]ds.StockBar{"002594": {{Date: "2026-09-17", Close: 85, Mult: 1}, {Date: "2026-09-18", Close: 84.3, Mult: 1}}}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveStockExt(ctx, map[string][]ds.StockExt{"002594": {{Date: "2026-09-18", Open: 85, High: 85.5, Low: 84, Volume: 29992468}}}); err != nil {
		t.Fatal(err)
	}
	mv := 6.7e11
	if _, err := st.SaveValuation(ctx, map[string][]valuation.Row{"002594": {{D: 20260917, TotalMV: &mv, FloatMV: &mv}}}); err != nil {
		t.Fatal(err)
	}
	if err := st.FillStockExtOHLC(ctx, map[string][]ds.StockExt{"002594": {
		{Date: "2026-09-16", Open: 86, High: 86, Low: 86, Volume: 1}, // 本地没有这天的日线
		{Date: "2026-09-17", Open: 84, High: 86, Low: 83.5, Volume: 26147900},
		{Date: "2026-09-18", Open: 1, High: 1, Low: 1, Volume: 29992500},
	}}); err != nil {
		t.Fatal(err)
	}
	e, err := st.StockExt(ctx, "002594")
	if err != nil || len(e) != 2 {
		t.Fatalf("ext: %+v %v", e, err)
	}
	if e[0].Open != 84 || e[0].High != 86 || e[0].Volume != 26147900 || e[0].TotalMV == nil || *e[0].TotalMV != mv {
		t.Fatalf("filled row (valuation kept): %+v", e[0])
	}
	if e[1].Open != 85 || e[1].Volume != 29992468 {
		t.Fatalf("existing OHLC must not be overwritten: %+v", e[1])
	}
}

func TestOHLCOrphanDoesNotHideGap(t *testing.T) {
	st := openOHLCStore(t)
	ctx := t.Context()
	if err := st.SaveStockBatch(ctx, map[string]map[string][]ds.StockBar{"tdx": {"600000": {{Date: "2026-01-05", Close: 5, Mult: 1}}}},
		map[string][]ds.StockExt{"600000": {{Date: "2026-01-06", High: 6}}}); err != nil {
		t.Fatal(err)
	}
	if sum, err := st.StockOHLCGapSummary(ctx); err != nil || sum.Missing() != 1 {
		t.Fatalf("缺口被孤行抵消 %+v %v", sum, err)
	}
}

func TestMissingBarsConflictAndRollback(t *testing.T) {
	ctx := t.Context()
	st := openOHLCStore(t)
	b := ds.StockBar{Date: "2026-01-05", Close: 5, Mult: 1}
	e := ds.StockExt{Date: b.Date, Open: 5, High: 5, Low: 5, Volume: 1}
	if err := st.SaveStockBars(ctx, "seed", map[string][]ds.StockBar{"600000": {b}}); err != nil {
		t.Fatal(err)
	}
	if n, err := st.InsertMissingBars(ctx, "600000", "ref", []ds.StockBar{b}, []ds.StockExt{e}); n != 0 || err != nil {
		t.Fatalf("%d %v", n, err)
	}
	if rows, err := st.StockExt(ctx, "600000"); err != nil || len(rows) != 0 {
		t.Fatalf("冲突后写入扩展行 %v %v", rows, err)
	}
	if _, err := st.InsertMissingBars(ctx, "600'00", "ref", []ds.StockBar{b}, []ds.StockExt{e}); err == nil {
		t.Fatal("应当写入失败")
	}
	if bars, err := st.StockBars(ctx, "600'00", ""); err != nil || len(bars) != 0 {
		t.Fatalf("回滚失败 %v %v", bars, err)
	}
}
