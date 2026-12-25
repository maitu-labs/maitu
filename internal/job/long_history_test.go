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
	if ready, err := st.SettleLongHistory(ctx); err != nil || !ready {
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
	if err := r.codeHistoryPending(ctx, "510300"); err != nil {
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
	if err := r.codeHistoryPending(ctx, "600001"); !IsHistoryPending(err) || !strings.Contains(err.Error(), "600001") {
		t.Fatalf("只有近期一段：%v", err)
	}
	local, _ := st.StockBars(ctx, "600001", "")
	if bars, err := r.refreshStrategyBars(ctx, "600001", store.SecStock, "", local); err != nil || len(bars) != 6 || r.codeHistoryPending(ctx, "600001") != nil {
		t.Fatalf("回测前补全：%d 根 %v", len(bars), err)
	}
	if IsHistoryPending(context.Canceled) || !IsHistoryPending(fmt.Errorf("回测：%w", ErrHistoryPending{Shallow: 3, WithBars: 4})) {
		t.Fatal("IsHistoryPending 判断不对")
	}
}

// 第二遍的日线取完后，估值要按完整历史重算成功，长历史才算就绪；没算成时阶段不算完成、标记保留、可以重试。
// 日线和重算共用一片的时间：剩下不到 10 秒就留到下一片，不各拿一整片。
func TestInitHistoryReadyOnlyAfterValuationRecompute(t *testing.T) {
	ctx := context.Background()
	r, st, src := newValuationRunner(t)
	if err := st.UpsertStockList(ctx, []ds.Stock{{Code: "600519", Kind: ds.KindStock}, {Code: "000001", Kind: ds.KindStock}}, r.now()); err != nil {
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
	// 第一遍：两只都只有最近一段，标记置上；估值先按这一段算
	if err := st.MarkLongHistoryPending(ctx, r.now()); err != nil {
		t.Fatal(err)
	}
	for code, bars := range src.bars {
		save(code, "2024-10-30", bars)
	}
	if status, err := r.RunValuation(ctx, false); err != nil || status.State != "done" {
		t.Fatalf("第一遍之后的估值：%+v %v", status, err)
	}
	if pending, _, _, _ := st.HistoryPending(ctx); !pending {
		t.Fatal("估值算完了、但历史还没补：不能就绪")
	}
	// 第二遍：数据源按 from 返回日线，把两只从头取一遍（各多两根更早的）
	for code, bars := range src.bars {
		src.bars[code] = append([]ds.StockBar{{Date: "2024-10-28", Close: 9, Mult: 1}, {Date: "2024-10-29", Close: 9.5, Mult: 1}}, bars...)
	}
	now := time.Date(2024, 11, 1, 20, 0, 0, 0, ds.Shanghai) // 日线已到最新，第二遍只剩补历史
	r.now = func() time.Time { return now }
	// 这一片只有 5 秒：日线取完后剩下不到 10 秒，重算留到下一片
	res := r.initHistory(ctx, 5*time.Second, nil)
	if !res.more || res.state != "done" {
		t.Fatalf("时间不够重算时应是“稍后继续”：%+v", res)
	}
	if lh, _ := st.LongHistoryState(ctx); !lh.Pending || lh.Shallow != 0 || lh.Redo != 2 {
		t.Fatalf("日线补完、估值待重算：%+v", lh)
	}
	if bars, _ := st.StockBars(ctx, "600519", ""); len(bars) != 5 {
		t.Fatalf("日线应已补到 5 根：%+v", bars)
	}
	if ext, _ := st.StockExt(ctx, "600519"); len(ext) != 3 {
		t.Fatalf("重算之前更早的两根还没有估值行：%+v", ext)
	}
	// 下一片：重算、就绪
	res = r.initHistory(ctx, time.Minute, nil)
	if res.more || res.state != "done" || !strings.Contains(res.detail, "估值已按完整历史重算") {
		t.Fatalf("重算完成：%+v", res)
	}
	if lh, _ := st.LongHistoryState(ctx); lh.Pending || lh.Redo != 0 {
		t.Fatalf("应已就绪：%+v", lh)
	}
	if ext, _ := st.StockExt(ctx, "600519"); len(ext) != 5 {
		t.Fatalf("重算之后更早的两根也要有估值：%+v", ext)
	}
	for _, code := range []string{"600519", "000001"} {
		ext, _ := st.StockExt(ctx, code)
		for _, e := range ext {
			if e.TotalMV == nil {
				t.Fatalf("%s %s 没有市值", code, e.Date)
			}
		}
	}
}

// 估值重算没成（这里是财报从来没下齐过，还没有估值的股票不能做首次计算）：阶段不算完成，标记保留，补上之后重试成功。
func TestInitHistoryStaysPendingWhenRecomputeCannotFinish(t *testing.T) {
	ctx := context.Background()
	r, st, src := newValuationRunner(t)
	if err := st.UpsertStockList(ctx, []ds.Stock{{Code: "600519", Kind: ds.KindStock}, {Code: "000001", Kind: ds.KindStock}}, r.now()); err != nil {
		t.Fatal(err)
	}
	if err := st.MarkLongHistoryPending(ctx, r.now()); err != nil {
		t.Fatal(err)
	}
	for code, bars := range src.bars {
		var ext []ds.StockExt
		for _, b := range bars {
			ext = append(ext, ds.StockExt{Date: b.Date, Open: b.Close, High: b.Close, Low: b.Close, Volume: 1})
		}
		for _, from := range []string{"2024-10-30", stockFetchFrom} { // 先近期一段，再从头取：标成估值待重算
			if err := st.SaveStockBatchCovering(ctx, map[string]map[string][]ds.StockBar{"tdx": {code: bars}}, map[string][]ds.StockExt{code: ext},
				map[string]store.BarCover{code: {From: from}}); err != nil {
				t.Fatal(err)
			}
		}
	}
	now := time.Date(2024, 11, 1, 20, 0, 0, 0, ds.Shanghai)
	r.now = func() time.Time { return now }
	res := r.initHistory(ctx, time.Minute, nil)
	if res.state != "partial" || res.more || !strings.Contains(res.detail, "2 只的估值没按完整历史重算") {
		t.Fatalf("重算没成时阶段不能算完成：%+v", res)
	}
	if pending, _, _, _ := st.HistoryPending(ctx); !pending {
		t.Fatal("重算没成：标记要保留")
	}
	// 财报下齐、估值算出来之后重试
	if status, err := r.RunValuation(ctx, false); err != nil || status.State != "done" {
		t.Fatalf("估值：%+v %v", status, err)
	}
	if res := r.initHistory(ctx, time.Minute, nil); res.state != "done" || res.more {
		t.Fatalf("重试：%+v", res)
	}
	if pending, _, _, _ := st.HistoryPending(ctx); pending {
		t.Fatal("重试成功后应就绪")
	}
}
