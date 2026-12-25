package job

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
)

// 选股预备：每只股票只取最近一段日线、写进临时表；正式的日线表和证券清单的日期一行不动，
// 之后的全市场回填照旧一只一次取全。中途分片结束后接着做，不重取已经取过的。
func TestScreenerPrepLeavesFormalBackfillUntouched(t *testing.T) {
	clock := time.Date(2026, 12, 10, 16, 0, 0, 0, ds.Shanghai)
	in, r, st, _ := newTestInitializer(t, &clock)
	src := &histStockSource{froms: map[string][]string{}}
	r.SetStocks([]ds.StockSource{src}, 1)
	if err := st.UpsertStockList(t.Context(), []ds.Stock{{Code: "600001", Kind: ds.KindStock}, {Code: "600002", Kind: ds.KindStock}, {Code: "510300", Kind: ds.KindFund}}, clock); err != nil {
		t.Fatal(err)
	}
	recentFrom := clock.AddDate(0, 0, -screenerPrepDays).Format(time.DateOnly)
	res := r.initScreenerPrep(t.Context(), time.Minute, nil)
	if res.state != "done" || res.more || !strings.Contains(res.detail, "已取最近日线 2 / 2 只") {
		t.Fatalf("预备：%+v", res)
	}
	for _, code := range []string{"600001", "600002"} {
		if got := src.froms[code]; len(got) != 1 || got[0] != recentFrom {
			t.Fatalf("%s 预备应只请求一次、从 %s 起：%v", code, recentFrom, got)
		}
	}
	if len(src.froms["510300"]) != 0 {
		t.Fatalf("预备不取场内基金：%v", src.froms)
	}
	last, err := st.ScreenerPrepLast(t.Context())
	if err != nil || len(last) != 2 || last["600001"] != 20261210 {
		t.Fatalf("临时表：%v %v", last, err)
	}
	// 正式数据没动：清单里还是“没有日线”，正式日线表是空的
	stats, _ := st.StockStats(t.Context())
	if bars, _ := st.StockBars(t.Context(), "600001", ""); stats.WithBars != 0 || len(bars) != 0 {
		t.Fatalf("预备不该动正式数据：%+v，正式日线 %d 根", stats, len(bars))
	}
	if rows, _, ok, err := st.BuildScreenerPrepSnapshot(t.Context()); err != nil || !ok || len(rows) != 2 {
		t.Fatalf("预备截面：%d 行 %v %v", len(rows), ok, err)
	}
	// 再跑一片：都取过了，不再请求
	if res := r.initScreenerPrep(t.Context(), time.Minute, nil); res.state != "done" || len(src.froms["600001"]) != 1 {
		t.Fatalf("重复跑：%+v %v", res, src.froms)
	}
	// 之后的全市场回填和没有预备时一样：每只从头取全（含基金）
	if res := r.initStocks(t.Context(), time.Minute, nil); res.state != "done" || res.more {
		t.Fatalf("全市场回填：%+v", res)
	}
	for _, code := range []string{"600001", "600002", "510300"} {
		bars, _ := st.StockBars(t.Context(), code, "")
		got := src.froms[code]
		if len(bars) != 6 || bars[0].Date != "2010-01-04" || got[len(got)-1] != stockFetchFrom {
			t.Fatalf("%s 正式回填应从 %s 取全：%d 根，请求 %v", code, stockFetchFrom, len(bars), got)
		}
	}
	// 正式的日线和估值阶段都有结果之前临时表留着；都有了才删
	in.Start(t.Context(), "测试")
	in.dropScreenerPrepIfDone(t.Context())
	if !st.ScreenerPrepActive(t.Context()) {
		t.Fatal("正式的日线、估值阶段还没做完，临时表不该删")
	}
	in.mu.Lock()
	for i := range in.status.Phases {
		if k := in.status.Phases[i].Key; k == "stocks" || k == "valuation" {
			in.status.Phases[i].State = PhaseDone
		}
	}
	in.mu.Unlock()
	in.dropScreenerPrepIfDone(t.Context())
	if st.ScreenerPrepActive(t.Context()) {
		t.Fatal("正式的日线和估值都做完后应删掉临时表")
	}
	if bars, _ := st.StockBars(t.Context(), "600001", ""); len(bars) != 6 {
		t.Fatalf("删临时表不影响正式日线：%d 根", len(bars))
	}
}

// 预备被分片打断：已经取到的留在临时表，下一片只取剩下的；正式数据始终不动。
func TestScreenerPrepResumesAfterSliceEnds(t *testing.T) {
	clock := time.Date(2026, 12, 10, 16, 0, 0, 0, ds.Shanghai)
	_, r, st, _ := newTestInitializer(t, &clock)
	src := &roundStockSource{last: "2026-12-10", perSlice: 2, calls: map[string]int{}}
	r.SetStocks([]ds.StockSource{src}, 1)
	list, _ := src.ListStocks(t.Context())
	if err := st.UpsertStockList(t.Context(), list, clock); err != nil {
		t.Fatal(err)
	}
	res := r.initScreenerPrep(t.Context(), 300*time.Millisecond, nil)
	if !res.more || res.state != "done" {
		t.Fatalf("第一片应是“稍后继续”：%+v", res)
	}
	if last, _ := st.ScreenerPrepLast(t.Context()); len(last) != 2 {
		t.Fatalf("第一片取到的 2 只要留在临时表：%v", last)
	}
	src.nextSlice()
	if res := r.initScreenerPrep(t.Context(), time.Minute, nil); res.state != "done" || res.more {
		t.Fatalf("第二片：%+v", res)
	}
	if last, _ := st.ScreenerPrepLast(t.Context()); len(last) != 4 {
		t.Fatalf("两片之后 4 只都在：%v", last)
	}
	codes := []string{"600001", "600002", "600003", "600004"}
	if slices.ContainsFunc(codes, func(c string) bool { return src.calls[c] != 1 }) {
		t.Fatalf("每只只该取一次：%v", src.calls)
	}
	if stats, _ := st.StockStats(t.Context()); stats.WithBars != 0 {
		t.Fatalf("正式数据不该动：%+v", stats)
	}
}

// 全市场日线已经取了一多半（旧版本回填到一半时升级）：不做预备。升级前的初始化状态里没有这一阶段时直接记成跳过。
func TestScreenerPrepSkippedWhenBackfillAlreadyUnderway(t *testing.T) {
	clock := time.Date(2026, 12, 10, 16, 0, 0, 0, ds.Shanghai)
	in, r, st, _ := newTestInitializer(t, &clock)
	src := &histStockSource{froms: map[string][]string{}}
	r.SetStocks([]ds.StockSource{src}, 1)
	if err := st.UpsertStockList(t.Context(), []ds.Stock{{Code: "600001", Kind: ds.KindStock}, {Code: "600002", Kind: ds.KindStock}}, clock); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveStockBars(t.Context(), "tdx", map[string][]ds.StockBar{"600001": {{Date: "2026-12-10", Close: 10, Mult: 1}}, "600002": {{Date: "2026-12-10", Close: 10, Mult: 1}}}); err != nil {
		t.Fatal(err)
	}
	if res := r.initScreenerPrep(t.Context(), time.Minute, nil); res.state != PhaseSkipped || len(src.froms) != 0 || st.ScreenerPrepActive(t.Context()) {
		t.Fatalf("已有正式日线时不做预备：%+v %v", res, src.froms)
	}
	old := InitStatus{State: InitRunning, StartedAt: "2026-12-10T03:00:00Z"}
	for _, key := range []string{"core", "names", "watchlist", "indices"} {
		old.Phases = append(old.Phases, InitPhase{Key: key, State: PhaseDone})
	}
	old.Phases = append(old.Phases, InitPhase{Key: "stocks", State: PhaseRunning, StartedAt: "2026-12-10T03:05:00Z"})
	if err := st.SaveJSON(context.Background(), SettingInitState, old); err != nil {
		t.Fatal(err)
	}
	if p := phaseState(in.Status(t.Context()), "prep"); p.State != PhaseSkipped {
		t.Fatalf("升级时全市场日线已经在取：预备应记成跳过：%+v", p)
	}
}
