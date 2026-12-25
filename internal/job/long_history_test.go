package job

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/store"
)

// 长历史没就绪时不做选股预设的上线留档，也不把这一天记成“已完成”：就绪后的下一轮补记。
func TestTrackScreenerWaitsForLongHistory(t *testing.T) {
	clock := time.Date(2026, 12, 10, 18, 0, 0, 0, ds.Shanghai)
	_, r, st, _ := newTestInitializer(t, &clock)
	ctx := t.Context()
	var list []ds.Stock
	bars := map[string][]ds.StockBar{}
	ext := map[string][]ds.StockExt{}
	for i := range trackScreenerMinUniverse + 50 {
		code := fmt.Sprintf("60%04d", i)
		list = append(list, ds.Stock{Code: code, Kind: ds.KindStock})
		for j, d := range []string{"2026-12-08", "2026-12-09", "2026-12-10"} {
			c := 10 + float64(i%50) + float64(j)
			bars[code] = append(bars[code], ds.StockBar{Date: d, Close: c, Mult: 1})
			ext[code] = append(ext[code], ds.StockExt{Date: d, Open: c, High: c, Low: c, Volume: 1000, Amount: 1e8})
		}
	}
	if err := st.UpsertStockList(ctx, list, clock); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveStockBatch(ctx, map[string]map[string][]ds.StockBar{"tdx": bars}, ext); err != nil {
		t.Fatal(err)
	}
	tr := &TrackRecorder{runner: r, now: func() time.Time { return clock }, logf: t.Logf}
	if err := st.MarkLongHistoryPending(ctx, clock); err != nil {
		t.Fatal(err)
	}
	n, err := tr.recordScreener(ctx)
	done, _ := st.Setting(ctx, settingTrackScreenerDone)
	if err != nil || n != 0 || done != "" {
		t.Fatalf("没就绪时不该留档、也不该记完成：n=%d done=%q err=%v", n, done, err)
	}
	// 就绪之后：同一天补记，并记成完成
	if ready, err := st.SettleLongHistory(ctx, true); err != nil || !ready {
		t.Fatalf("就绪：%v %v", ready, err)
	}
	n, err = tr.recordScreener(ctx)
	done, _ = st.Setting(ctx, settingTrackScreenerDone)
	if err != nil || done != "2026-12-10" { // 这份夹具没有估值，预设选不出股票（n 为 0），但这一天照常记成完成
		t.Fatalf("就绪后应照常走完并记下当天：n=%d done=%q err=%v", n, done, err)
	}
}

// 清单里还没有日线的场内基金（首次安装第一遍不取基金）第一次回测：从全市场同步的起点取，取完就算历史取全了，
// 不会取完又被判成“只有近期一段”、重试时再取一遍。
func TestStrategyBarsFirstFetchIsDeep(t *testing.T) {
	clock := time.Date(2026, 12, 10, 16, 0, 0, 0, ds.Shanghai)
	_, r, st, _ := newTestInitializer(t, &clock)
	src := &histStockSource{froms: map[string][]string{}}
	r.SetStocks([]ds.StockSource{src}, 1)
	ctx := r.withRuntime(t.Context())
	if err := st.UpsertStockList(ctx, []ds.Stock{{Code: "510300", Kind: ds.KindFund}, {Code: "600001", Kind: ds.KindStock}}, clock); err != nil {
		t.Fatal(err)
	}
	bars, err := r.refreshStrategyBars(ctx, "510300", store.SecFund, "", nil)
	if err != nil || len(bars) != 6 || bars[0].Date != "2010-01-04" {
		t.Fatalf("第一次取：%d 根 %v", len(bars), err)
	}
	if got := src.froms["510300"]; len(got) != 1 || got[0] != stockFetchFrom {
		t.Fatalf("应从 %s 取：%v", stockFetchFrom, got)
	}
	if err := r.ensureCodeHistory(ctx, "510300", true); err != nil {
		t.Fatalf("取完不该再判成只有近期一段：%v", err)
	}
	// 再回测一次：已到最新，不再请求
	if _, err := r.refreshStrategyBars(ctx, "510300", store.SecFund, "", bars); err != nil || len(src.froms["510300"]) != 1 {
		t.Fatalf("第二次不该再取：%v %v", src.froms["510300"], err)
	}
	// 只有近期一段的股票（个股页按需取的）：回测前当场从头取；取不下来时报“历史还没取到”，这个错误是暂时的
	if _, err := r.FetchStockRange(ctx, "600001", ds.KindStock, "2021-12-10", ""); err != nil {
		t.Fatal(err)
	}
	if err := r.ensureCodeHistory(ctx, "600001", true); !IsHistoryPending(err) || !strings.Contains(err.Error(), "600001") {
		t.Fatalf("只有近期一段：%v", err)
	}
	local, _ := st.StockBars(ctx, "600001", "")
	if bars, err := r.refreshStrategyBars(ctx, "600001", store.SecStock, "", local); err != nil || len(bars) != 6 || r.ensureCodeHistory(ctx, "600001", true) != nil {
		t.Fatalf("回测前补全：%d 根 %v", len(bars), err)
	}
	if IsHistoryPending(context.Canceled) || !IsHistoryPending(fmt.Errorf("回测：%w", ErrHistoryPending{Shallow: 3, WithBars: 4})) {
		t.Fatal("IsHistoryPending 判断不对")
	}
}

// 第二遍的日线取完后，估值要按完整历史重算成功，长历史才算就绪；重算被打断（分片到时）时记录保留，下次接着算。
// 估值任务自己做完（哪怕这时场内基金还没取）也不能提前清掉记录。
func TestLongHistoryReadyOnlyAfterEverythingFinishes(t *testing.T) {
	ctx := context.Background()
	r, st, src := newValuationRunner(t)
	if err := st.UpsertStockList(ctx, []ds.Stock{{Code: "600519", Kind: ds.KindStock}, {Code: "000001", Kind: ds.KindStock}, {Code: "510300", Kind: ds.KindFund}}, r.now()); err != nil {
		t.Fatal(err)
	}
	save := func(code, from string, bars []ds.StockBar) {
		t.Helper()
		var ext []ds.StockExt
		for _, b := range bars {
			ext = append(ext, ds.StockExt{Date: b.Date, Open: b.Close, High: b.Close, Low: b.Close, Volume: 1})
		}
		if err := st.SaveStockBatchCovering(ctx, map[string]map[string][]ds.StockBar{"tdx": {code: bars}}, map[string][]ds.StockExt{code: ext},
			map[string]store.BarCover{code: {From: from}}); err != nil {
			t.Fatal(err)
		}
	}
	pending := func() bool { p, _, _, _ := st.HistoryPending(ctx); return p }
	// 第一遍：两只股票都只有最近一段，记录写下；估值先按这一段算（估值任务是“完成”）
	if err := st.MarkLongHistoryPending(ctx, r.now()); err != nil {
		t.Fatal(err)
	}
	for _, code := range []string{"600519", "000001"} {
		save(code, "2024-10-30", src.bars[code])
	}
	if status, err := r.RunValuation(ctx, false); err != nil || status.State != "done" {
		t.Fatalf("第一遍之后的估值：%+v %v", status, err)
	}
	if !pending() {
		t.Fatal("估值算完了、但历史还没补：不能就绪")
	}
	// 第二遍补完了两只股票的日线（各多两根更早的），基金还没开始取
	older := func(code string) []ds.StockBar {
		return append([]ds.StockBar{{Date: "2024-10-28", Close: 9, Mult: 1}, {Date: "2024-10-29", Close: 9.5, Mult: 1}}, src.bars[code]...)
	}
	for _, code := range []string{"600519", "000001"} {
		save(code, stockFetchFrom, older(code))
	}
	if lh, _ := st.LongHistoryState(ctx); lh.Shallow != 0 || lh.Redo != 2 || lh.UnfetchedFunds != 1 {
		t.Fatalf("股票日线补完、估值待重算、基金没取：%+v", lh)
	}
	// 这时估值任务又跑了一次并且“完成”（把两只重算了）：基金还没取，不能清掉记录
	if status, err := r.RunValuation(ctx, false); err != nil || status.State != "done" {
		t.Fatalf("估值重算：%+v %v", status, err)
	}
	if lh, _ := st.LongHistoryState(ctx); !lh.Pending || lh.Redo != 0 {
		t.Fatalf("估值重算完、基金没取：应仍未就绪：%+v", lh)
	}
	// 再补一轮更早的日线，让估值又有待重算的；这次收尾时重算被打断（分片已到时）
	for _, code := range []string{"600519", "000001"} {
		if _, err := st.MarkHistoryShallow(ctx, []string{code}); err != nil {
			t.Fatal(err)
		}
		save(code, stockFetchFrom, older(code))
	}
	save("510300", stockFetchFrom, []ds.StockBar{{Date: "2024-11-01", Close: 4, Mult: 1}}) // 基金也取到了
	expired, cancel := context.WithCancel(ctx)
	cancel()
	if ready, err := r.finishLongHistory(expired, ctx); ready || err != nil {
		t.Fatalf("重算被打断：不能就绪，也不算出错（%v %v）", ready, err)
	}
	if lh, _ := st.LongHistoryState(ctx); !lh.Pending || lh.Redo != 2 {
		t.Fatalf("重算被打断后待算的还在：%+v", lh)
	}
	// 下次接着算完：就绪，补上的更早日线都有市值
	if ready, err := r.finishLongHistory(ctx, ctx); !ready || err != nil {
		t.Fatalf("接着算完应就绪：%v %v", ready, err)
	}
	if pending() {
		t.Fatal("应已就绪")
	}
	for _, code := range []string{"600519", "000001"} {
		ext, _ := st.StockExt(ctx, code)
		if len(ext) != len(older(code)) {
			t.Fatalf("%s 应有 %d 天的估值：%+v", code, len(older(code)), ext)
		}
		for _, e := range ext {
			if e.TotalMV == nil {
				t.Fatalf("%s %s 没有市值", code, e.Date)
			}
		}
	}
}

// 第二遍剩 1 只股票一直取不到（数据源报错，不是“没有”）：阶段不算完成、长历史保持未就绪；取到之后重试成功。
// 源被换成只供日线的（不再提供估值原料）也照样在本地把估值重算掉，不会把待重算的任务删了了事。
func TestInitHistoryNotReadyWhileOneStockIsMissing(t *testing.T) {
	clock := time.Date(2026, 12, 10, 16, 0, 0, 0, ds.Shanghai)
	_, r, _, _ := newTestInitializer(t, &clock)
	src := &passSource{now: func() time.Time { return clock }, froms: map[string][]string{}, full: map[string][]ds.StockBar{
		"600001": passBars(800, "2026-12-10"), "600002": passBars(800, "2026-12-10"), "600003": passBars(800, "2026-12-10"),
	}}
	r.SetStocks([]ds.StockSource{src}, 1)
	if res := r.initStocks(t.Context(), time.Minute, nil); res.state != "done" {
		t.Fatalf("第一遍：%+v", res)
	}
	src.mu.Lock()
	src.fail = map[string]bool{"600003": true}
	src.mu.Unlock()
	res := r.initHistory(t.Context(), time.Minute, nil)
	if res.state != "partial" || res.more {
		t.Fatalf("剩 1 只没补：阶段不能算完成：%+v", res)
	}
	if err := r.historyPending(t.Context()); !IsHistoryPending(err) {
		t.Fatalf("剩 1 只没补：长历史不能就绪：%v", err)
	}
	src.mu.Lock()
	src.fail = nil
	src.mu.Unlock()
	if res := r.initHistory(t.Context(), time.Minute, nil); res.state != "done" || res.more {
		t.Fatalf("取到之后重试：%+v", res)
	}
	if err := r.historyPending(t.Context()); err != nil {
		t.Fatalf("都补完了应就绪：%v", err)
	}
}
