package job

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
	val "market-thermometer/internal/valuation"
)

func newOHLCRunner(t *testing.T) (*Runner, *store.Store, time.Time) {
	t.Helper()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "t.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	now := time.Date(2026, 12, 14, 20, 0, 0, 0, ds.Shanghai)
	r := NewRunner(st, nil, market.CN, time.Date(2005, 1, 1, 0, 0, 0, 0, time.UTC))
	r.now = func() time.Time { return now }
	return r, st, now
}

// 主实例的现场：首次回填按批先提交日线、再提交开高低，中途取消留下只有收盘价的历史日线（估值任务又给它们
// 补了只有估值的扩展行）。补齐任务从数据源重拉，只写开高低与成交量：收盘价、除权乘数与估值都不动；
// 数据源也没有的（已退市）记下来，健康页不再提示。
func TestOHLCBackfillFillsCloseOnlyBars(t *testing.T) {
	ctx := context.Background()
	r, st, now := newOHLCRunner(t)
	local := map[string][]ds.StockBar{
		"002594": {{Date: "2026-09-16", Close: 86, Mult: 1}, {Date: "2026-09-17", Close: 85, Mult: 1}, {Date: "2026-09-18", Close: 84.3, Mult: 1}},
		"300750": {{Date: "2026-09-17", Close: 250, Mult: 1}, {Date: "2026-09-18", Close: 252, Mult: 1}},
		"600002": {{Date: "2026-09-17", Close: 5, Mult: 1}, {Date: "2026-09-18", Close: 5.1, Mult: 1}}, // 已退市：数据源没有
	}
	if err := st.UpsertStockList(ctx, []ds.Stock{{Code: "002594"}, {Code: "300750"}, {Code: "600002", Delisted: true}}, now); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveStockBars(ctx, "tdx", local); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveStockExt(ctx, map[string][]ds.StockExt{"002594": {{Date: "2026-09-18", Open: 85, High: 85.5, Low: 84, Volume: 1}}}); err != nil {
		t.Fatal(err)
	}
	mv, pe := 6.7e11, 21.0
	if _, err := st.SaveValuation(ctx, map[string][]val.Row{"002594": {{D: 20260916, TotalMV: &mv, FloatMV: &mv, PETTM: &pe}}}); err != nil {
		t.Fatal(err)
	}
	sum, err := st.StockOHLCGapSummary(ctx)
	if err != nil || len(sum.Codes) != 3 || sum.Missing() != 6 {
		t.Fatalf("before: %+v %v", sum, err)
	}
	before := OHLCHealthDomain(OHLCHealthInput{Summary: sum, HasSource: true, Names: map[string]string{"002594": "比亚迪"}})
	if before.Status != HealthPartial || before.Fix == nil || before.Fix.Action != "sync.ohlc" {
		t.Fatalf("health before: %+v", before)
	}

	// 数据源的收盘价与本地略有出入：补齐不得覆盖本地收盘价。
	remote := map[string][]ds.StockBar{
		"002594": {{Date: "2026-09-16", Close: 86.01, Mult: 1}, {Date: "2026-09-17", Close: 85, Mult: 1}, {Date: "2026-09-18", Close: 84.3, Mult: 1}},
		// 数据源多出本地没有的一天：不写（不制造没有日线的扩展行）
		"300750": append(append([]ds.StockBar{}, local["300750"]...), ds.StockBar{Date: "2026-09-21", Close: 255, Mult: 1}),
	}
	src := &extStocks{srcStocks: srcStocks{name: "tdx", bars: remote}, noValuation: true}
	r.SetStocks([]ds.StockSource{src}, 4)
	status, err := r.RunOHLCBackfill(ctx)
	if err != nil || status.State != "done" {
		t.Fatalf("backfill: %+v %v", status, err)
	}
	gaps, err := st.StockOHLCGaps(ctx, nil)
	if err != nil || len(gaps) != 1 || gaps[0].Code != "600002" {
		t.Fatalf("after: %+v %v", gaps, err)
	}
	e, err := st.StockExt(ctx, "002594")
	if err != nil || len(e) != 3 || e[0].High <= 0 || e[0].Volume != 1 || e[0].PETTM == nil || *e[0].PETTM != pe || e[0].TotalMV == nil {
		t.Fatalf("002594 ext after backfill (valuation must be kept): %+v %v", e, err)
	}
	if e[2].Open != 85 || e[2].High != 85.5 || e[2].Low != 84 { // 已有开高低的日子不覆盖
		t.Fatalf("existing OHLC overwritten: %+v", e[2])
	}
	if e, _ := st.StockExt(ctx, "300750"); len(e) != 2 || e[0].Date != "2026-09-17" {
		t.Fatalf("ext written for a day without a local bar: %+v", e)
	}
	if bars, _ := st.StockBars(ctx, "002594", ""); bars[0].Close != 86 {
		t.Fatalf("stock_bar close must not change: %+v", bars)
	}
	var res OHLCBackfillResult
	if ok, err := st.LoadJSON(ctx, SettingOHLCBackfill, &res); err != nil || !ok || res.Unfillable["600002"] != 2 || res.Filled != 4 || res.Codes != 3 {
		t.Fatalf("result: %+v %v %v", res, ok, err)
	}

	sum, _ = st.StockOHLCGapSummary(ctx)
	after := OHLCHealthDomain(OHLCHealthInput{Summary: sum, Last: &res, HasSource: true})
	if after.Status != HealthOK || after.Fix != nil {
		t.Fatalf("health after (unfillable delisted stock is not a problem): %+v", after)
	}
	// 之后又多出残缺行：重新提示。
	sum.Codes[0].Missing++
	if again := OHLCHealthDomain(OHLCHealthInput{Summary: sum, Last: &res, HasSource: true}); again.Status != HealthPartial {
		t.Fatalf("new gaps should be reported again: %+v", again)
	}

	// 续跑：只剩数据源也没有的那只，照样处理完，不报失败。
	src.calls = nil
	if status, err := r.RunOHLCBackfill(ctx); err != nil || status.State != "done" || len(src.calls) != 1 {
		t.Fatalf("rerun: %+v %v calls=%v", status, err, src.calls)
	}
}

// 全市场同步：同批的日线与开高低一起落盘，不留下只有收盘价的日线；保存失败时开高低放回，下次一起提交。
func TestStockSyncSavesOHLCWithBars(t *testing.T) {
	ctx := context.Background()
	r, st, now := newOHLCRunner(t)
	bars := []ds.StockBar{{Date: "2026-12-10", Close: 10, Mult: 1}, {Date: "2026-12-11", Close: 11, Mult: 1}}
	src := &extStocks{srcStocks: srcStocks{name: "tdx", bars: map[string][]ds.StockBar{"600000": bars, "600001": bars}}, noValuation: true}
	r.SetStocks([]ds.StockSource{src}, 2)
	if err := st.UpsertStockList(ctx, []ds.Stock{{Code: "600000"}, {Code: "600001"}}, now); err != nil {
		t.Fatal(err)
	}
	changed := false
	tasks := []stockBarTask{{"600000", ds.KindStock, "2026-12-01"}, {"600001", ds.KindStock, "2026-12-01"}}
	if err := r.syncStockTasks(r.withRuntime(ctx), ctx, tasks, &changed, false); err != nil || !changed {
		t.Fatalf("sync: %v changed=%v", err, changed)
	}
	if gaps, err := st.StockOHLCGaps(ctx, nil); err != nil || len(gaps) != 0 {
		t.Fatalf("sync left close-only bars: %+v %v", gaps, err)
	}

	// 落盘失败（这里用已取消的 ctx 模拟）：日线没写，开高低留在待保存里，下次一起提交。
	src.bars["600002"] = bars
	if _, err := src.Bars(ctx, "600002", "", ""); err != nil {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(r.withRuntime(ctx))
	cancel()
	batch := map[string]map[string][]ds.StockBar{"tdx": {"600002": bars}}
	if err := r.saveStockBatch(canceled, batch, nil); err == nil {
		t.Fatal("save with canceled ctx should fail")
	}
	if b, _ := st.StockBars(ctx, "600002", ""); len(b) != 0 {
		t.Fatalf("bars written despite failure: %+v", b)
	}
	if err := r.saveStockBatch(r.withRuntime(ctx), batch, nil); err != nil {
		t.Fatal(err)
	}
	if e, _ := st.StockExt(ctx, "600002"); len(e) != 2 || e[1].High != 11 {
		t.Fatalf("ext kept after failed save should be saved with the bars: %+v", e)
	}
}
