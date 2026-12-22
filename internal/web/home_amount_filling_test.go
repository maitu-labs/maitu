package web

import (
	"fmt"
	"testing"
	"time"

	"market-thermometer/internal/ai/facts"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/store"
)

// v9 L13-C（L11 新装实测）：全市场日线补齐前本地只有自选、核心 ETF 和刚补到的几十只，合计不能当上一交易日全市场成交额，
// 首页写过“放量 +6719.29%”。用真实门槛：指数带、云图、今日速览、数据健康都不比；补够之后自动恢复。
func TestHomeAmountNotComparedWhileStocksFilling(t *testing.T) {
	srv, _, st := newTestServerWithStore(t)
	now := at("2026-12-22", 15, 6)
	srv.now = func() time.Time { return now }
	seed := func(n int) {
		t.Helper()
		rows := make(map[string][]ds.StockExt, n)
		for i := range n {
			rows[fmt.Sprintf("60%04d", i)] = []ds.StockExt{{Date: "2026-12-21", Open: 10, High: 11, Low: 9, Volume: 1e6, Amount: 3e8}}
		}
		if err := st.SaveStockExt(t.Context(), rows); err != nil {
			t.Fatal(err)
		}
	}
	snap := &job.HomeMarketSnapshot{AsOf: now, Day: "2026-12-22", Breadth: job.HomeBreadth{AmountSH: 6e11, AmountSZ: 7.6e11}}
	if a := srv.homeAmountFor(snap); a.Filling || a.PrevDay != "" {
		t.Fatalf("一只都没有、也没有任务在补：%+v", a)
	}
	seed(60)
	srv.home.prevAmt.invalidate()

	a := srv.homeAmountFor(snap)
	if _, ok := a.Change(); ok || !a.Filling || a.PrevTotal != 0 || a.PrevDay != "" || a.DailyStocks != 60 || a.DailyNeed != job.HealthStockUniverseMin {
		t.Fatalf("60 只股票的合计不能当全市场：%+v", a)
	}
	amount, _ := srv.homeBreadthView(snap)["amount"].(map[string]any)
	if _, has := amount["prevTotal"]; has || amount["prevFilling"] != true {
		t.Fatalf("指数带：%v", amount)
	}
	if cmp := srv.cloudAmountCompare(snap); cmp["prevTotal"] != nil || cmp["prevFilling"] != true {
		t.Fatalf("云图左栏：%v", cmp)
	}
	in := todayBriefInput{Phase: briefPhasePost, HasMarket: true, AsOf: "2026-12-22 15:06"}
	srv.briefAmountInput(&in, snap, false)
	for _, f := range todayBriefFacts(in).Facts {
		if f.Label == tbFullChg || f.Label == tbSameChg || f.Label == tbPrevTotal || f.Unit == facts.UnitPct && f.Value > 100 {
			t.Fatalf("今日速览不能用这个数：%+v", f)
		}
	}
	// 分钟曲线与本地日线的核对同样不用不完整的合计。
	if v := srv.stockAmountOn(t.Context(), "2026-12-21"); v != 0 {
		t.Fatalf("不完整的合计不参与核对：%v", v)
	}

	// 日线补够：同步写进新行后（OnStocksUpdated）立即重查，恢复对比。
	seed(job.HealthStockUniverseMin)
	srv.home.prevAmt.invalidate()
	a = srv.homeAmountFor(snap)
	want := 3e8 * float64(job.HealthStockUniverseMin)
	if r, ok := a.Change(); !ok || a.Filling || !a.Daily || a.PrevTotal != want || r < 0.13 || r > 0.14 {
		t.Fatalf("补齐后和上一交易日全天比：%+v", a)
	}
}

// 云图一句话的“近 20 个交易日平均成交占比”也用本地日线合计当全市场：不到扫描只数的 95% 时不给、不缓存；分母不含场内基金。
func TestCloudShareBaseNeedsFullMarket(t *testing.T) {
	srv, _, st := newTestServerWithStore(t)
	ext := func(amount float64) []ds.StockExt {
		return []ds.StockExt{{Date: "2026-12-21", Open: 10, High: 11, Low: 9, Volume: 1e6, Amount: amount}}
	}
	if err := st.SaveStockExt(t.Context(), map[string][]ds.StockExt{"600000": ext(1e8), "510300": ext(8e8)}); err != nil {
		t.Fatal(err)
	}
	snap := &job.HomeMarketSnapshot{Day: "2026-12-22", Stocks: map[string]job.HomeStock{"600000": {}, "000001": {}}}
	primary := map[string]store.Board{"600000": {Code: "L2A"}, "000001": {Code: "L2B"}}
	parent := map[string]string{"L2A": "L1A", "L2B": "L1B"}
	if avg, _ := srv.cloudShareBase(t.Context(), snap, primary, parent); len(avg) != 0 {
		t.Fatalf("只有一半股票有日线时不给平均占比：%v", avg)
	}
	if err := st.SaveStockExt(t.Context(), map[string][]ds.StockExt{"000001": ext(3e8)}); err != nil {
		t.Fatal(err)
	}
	if avg, _ := srv.cloudShareBase(t.Context(), snap, primary, parent); avg["L1A"] != 0.25 || avg["L1B"] != 0.75 {
		t.Fatalf("补齐后按股票合计算占比（不含场内基金）：%v", avg)
	}
}
