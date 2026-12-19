package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/sim"
	"market-thermometer/internal/store"
)

// 方案 v6 §4.5：目标组合两种方式默认不卖目标之外的持仓，只列在 outOfTarget 里；带 confirmSellOthers 才并入卖单。
func TestRebalanceKeepsOutOfTargetUnlessConfirmed(t *testing.T) {
	h, st := newTestServerStore(t)
	cookies := testAdminCookies(t, h)
	ctx := t.Context()
	now := time.Now()
	if _, err := st.UpsertPoints(ctx, ds.CNHS300Close, "fixture", []ds.Point{{Date: "2026-11-26", Value: 4000}, {Date: "2026-11-27", Value: 4100}}, now); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveStockBars(ctx, "fixture", map[string][]ds.StockBar{
		"600000": {{Date: "2026-11-26", Close: 10, Mult: 1}, {Date: "2026-11-27", Close: 10, Mult: 1}},
		"600519": {{Date: "2026-11-26", Close: 50, Mult: 1}, {Date: "2026-11-27", Close: 50, Mult: 1}},
	}); err != nil {
		t.Fatal(err)
	}
	account, err := st.CreateSimAccount(ctx, store.SimAccount{Name: "目标组合", Cash: 100000, Start: "2026-11-26", Params: sim.DefaultParams()}, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.InsertSimOrders(ctx, account, []sim.Order{{Code: "600519", Kind: ds.KindStock, Side: sim.Buy, Qty: 1000, PlacedDate: "2026-11-25", Source: "manual"}}, now); err != nil {
		t.Fatal(err)
	}
	pid, err := st.SavePortfolio(ctx, store.Portfolio{Name: "单票", Items: []store.PortfolioItem{{Kind: store.SecStock, Code: "600000", Weight: 1}}}, now)
	if err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/api/sim/accounts/%d/rebalance", account)
	type preview struct {
		Plan        job.RebalancePlan `json:"plan"`
		OutOfTarget []job.PlanHolding `json:"outOfTarget"`
	}
	plan := func(body string) preview {
		t.Helper()
		w := do(h, http.MethodPost, path, body, cookies, "http://mt.local")
		if w.Code != http.StatusOK {
			t.Fatalf("plan %s: %d %s", body, w.Code, w.Body)
		}
		var p preview
		if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	// 代理 ETF（只传 strategyCode）与目标组合走同一个范围分支（job.PlanPortfolio），这里只测目标组合（测试库没有温度计得分）。
	p := plan(fmt.Sprintf(`{"portfolioId":%d}`, pid))
	for _, o := range p.Plan.Orders {
		if o.Code != "600000" {
			t.Fatalf("不带确认时出现目标之外的委托：%+v", o)
		}
	}
	if len(p.Plan.Orders) != 1 || len(p.OutOfTarget) != 1 || p.OutOfTarget[0].Code != "600519" || p.OutOfTarget[0].Qty != 1000 {
		t.Fatalf("orders %+v outOfTarget %+v", p.Plan.Orders, p.OutOfTarget)
	}
	p = plan(fmt.Sprintf(`{"portfolioId":%d,"confirmSellOthers":true}`, pid))
	if len(p.Plan.Orders) != 2 || p.Plan.Orders[0].Code != "600519" || p.Plan.Orders[0].Side != sim.Sell || p.Plan.Orders[0].Qty != 1000 || len(p.OutOfTarget) != 1 {
		t.Fatalf("带 confirmSellOthers 应并入目标之外的卖单：%+v / %+v", p.Plan.Orders, p.OutOfTarget)
	}
}

func TestFromStrategyRejectsInvalidAllocPct(t *testing.T) {
	h, st := newTestServerStore(t)
	cookies := testAdminCookies(t, h)
	id, err := st.CreateSimAccount(t.Context(), store.SimAccount{Name: "上限", Cash: 100000, Start: "2026-01-01", Params: sim.DefaultParams()}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"from-strategy", "from-multifactor"} {
		body := `{"spec":` + testStrategySpec + `,"allocPct":1.5}`
		if path == "from-multifactor" {
			body = `{"strategyId":1,"allocPct":0}`
		}
		w := do(h, http.MethodPost, fmt.Sprintf("/api/sim/accounts/%d/%s", id, path), body, cookies, "http://mt.local")
		if w.Code != http.StatusBadRequest {
			t.Fatalf("%s 接受了无效的资金上限：%d %s", path, w.Code, w.Body)
		}
	}
}
