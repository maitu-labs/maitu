package job

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"market-thermometer/internal/backtest"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/market"
	"market-thermometer/internal/sim"
	"market-thermometer/internal/store"
)

// S3a 重放（审计场景 3）：账户里有 4 只手工买入的个股，把一条沪深300（510300）策略放进模拟盘，
// 三条路径（带入、跟随、多因子）都不能卖范围外的持仓。
var s3aStocks = map[string]struct {
	price float64
	qty   float64
}{"000333": {60, 1000}, "000651": {40, 1500}, "000858": {150, 600}, "002594": {300, 300}}

func s3aFixture(t *testing.T) (*Runner, time.Time, store.CustomStrategyItem) {
	t.Helper()
	ctx := t.Context()
	now := time.Date(2026, 12, 1, 18, 0, 0, 0, ds.Shanghai)
	st, err := store.Open(filepath.Join(t.TempDir(), "s3a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	days := []string{"2026-11-27", "2026-11-30", "2026-12-01"}
	var bench []ds.Point
	bars := map[string][]ds.StockBar{}
	for i, d := range days {
		bench = append(bench, ds.Point{Date: d, Value: 4000 + float64(i)*10})
		bars["510300"] = append(bars["510300"], ds.StockBar{Date: d, Close: 3.9 + float64(i)/10, Mult: 1})
		for code, s := range s3aStocks {
			bars[code] = append(bars[code], ds.StockBar{Date: d, Close: s.price, Mult: 1})
		}
	}
	if _, err := st.UpsertPoints(ctx, ds.CNHS300Close, "fixture", bench, now); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveStockBars(ctx, "fixture", bars); err != nil {
		t.Fatal(err)
	}
	item := store.CustomStrategyItem{Name: "沪深300 择时", Spec: backtest.CustomSpec{
		Target: backtest.CustomTarget{Kind: "fund", Code: "510300"}, From: days[0], PositionPct: 1,
		BuyRules: []backtest.CustomRule{{Type: "roc", Op: "gt", Param1: 1, Value: 0}}, StopLossPct: 10,
	}}
	if item.ID, err = st.SaveCustomStrategy(ctx, item, now); err != nil {
		t.Fatal(err)
	}
	r := NewRunner(st, &ds.Hub{}, market.CN, now)
	r.now = func() time.Time { return now }
	return r, now, item
}

// s3aAccount 新建 100 万账户并手工买入 4 只个股（11-26 提交，11-27 成交）。
func s3aAccount(t *testing.T, r *Runner, now time.Time, name string) int64 {
	t.Helper()
	id, err := r.store.CreateSimAccount(t.Context(), store.SimAccount{Name: name, Cash: 1e6, Start: "2026-11-27", Params: sim.DefaultParams()}, now)
	if err != nil {
		t.Fatal(err)
	}
	var orders []sim.Order
	for code, s := range s3aStocks {
		orders = append(orders, sim.Order{Code: code, Kind: ds.KindStock, Side: sim.Buy, Qty: s.qty, PlacedDate: "2026-11-26", Source: "manual"})
	}
	if _, err := r.store.InsertSimOrders(t.Context(), id, orders, now); err != nil {
		t.Fatal(err)
	}
	return id
}

func assertNoOutOfScopeSells(t *testing.T, orders []sim.Order, scope ...string) {
	t.Helper()
	for _, o := range orders {
		if !slices.Contains(scope, o.Code) {
			t.Fatalf("范围外证券出现委托：%+v", o)
		}
		if o.Side == sim.Sell {
			if _, manual := s3aStocks[o.Code]; manual {
				t.Fatalf("卖出了手工持仓：%+v", o)
			}
		}
	}
}

func TestS3aStrategyRebalanceKeepsUnrelatedHoldings(t *testing.T) {
	r, now, item := s3aFixture(t)
	ctx := t.Context()
	account := s3aAccount(t, r, now, "带入")
	ref := StrategyRef{Key: CustomStrategyKey(item.ID), Name: item.Name, AllocPct: DefaultStrategyAllocPct}
	plan, date, err := r.PlanFromStrategy(ctx, account, item.Spec, ref, now)
	if err != nil {
		t.Fatal(err)
	}
	assertNoOutOfScopeSells(t, plan.Orders, "510300")
	if len(plan.Orders) != 1 || plan.Orders[0].Side != sim.Buy || plan.Orders[0].Qty*4.1 > 1e6*0.3 {
		t.Fatalf("预览应只有不超过资金上限的 510300 买入：%+v", plan.Orders)
	}
	if plan.Scope == nil || !slices.Equal(plan.Scope.Codes, []string{"510300"}) || plan.AllocPct != 0.3 || plan.StrategyName != item.Name || len(plan.Protected) != 4 {
		t.Fatalf("范围、资金上限、不会动的持仓：%+v", plan)
	}
	ids, _, err := r.ConfirmStrategyRebalance(ctx, account, item.Spec, ref, plan.Confirmation(account, date), now)
	if err != nil || len(ids) != 1 {
		t.Fatalf("confirm: %v %v", ids, err)
	}
	v, _, err := LoadSim(ctx, r.store, r.runtime(ctx).hub, r.mkt, account, nil, now)
	if err != nil {
		t.Fatal(err)
	}
	last := v.Orders[len(v.Orders)-1]
	if last.StrategyKey != ref.Key || last.StrategyName != item.Name || last.Source != "strategy" {
		t.Fatalf("委托应记下策略：%+v", last)
	}
	for _, o := range v.Orders[:len(v.Orders)-1] {
		if o.StrategyKey != "" {
			t.Fatalf("手工委托不应带策略标记：%+v", o)
		}
	}

	// 未保存的回测策略（没有 key）：只买不卖，买入按范围内现有持仓算差额。
	other := s3aAccount(t, r, now, "未保存")
	plan, _, err = r.PlanFromStrategy(ctx, other, item.Spec, StrategyRef{AllocPct: 0.3}, now)
	if err != nil || !plan.BuyOnly || plan.StrategyKey != "" {
		t.Fatalf("unsaved strategy plan: %+v %v", plan, err)
	}
	assertNoOutOfScopeSells(t, plan.Orders, "510300")
}

func TestS3aFollowProposalKeepsUnrelatedHoldings(t *testing.T) {
	r, now, item := s3aFixture(t)
	ctx := t.Context()
	account := s3aAccount(t, r, now, "跟随")
	if err := r.SetSimFollow(ctx, account, item.ID, store.SimFollowProposal, now); err != nil {
		t.Fatal(err)
	}
	r.followSimAccounts(ctx, now)
	proposals, err := r.store.SimProposals(ctx, account)
	if err != nil || len(proposals) != 1 || proposals[0].Status != "pending" {
		t.Fatalf("proposal: %+v %v", proposals, err)
	}
	var plan RebalancePlan
	if err := json.Unmarshal(proposals[0].Plan, &plan); err != nil {
		t.Fatal(err)
	}
	assertNoOutOfScopeSells(t, plan.Orders, "510300")
	if len(plan.Orders) != 1 || plan.AllocPct != 1 || len(plan.Protected) != 4 {
		t.Fatalf("跟随沿用 100%% 资金上限但受范围保护：%+v", plan)
	}
	v, err := PreviewSim(ctx, r.store, r.runtime(ctx).hub, r.mkt, account, now)
	if err != nil {
		t.Fatal(err)
	}
	if cost := plan.Orders[0].Qty * 4.1; cost > v.State.Cash {
		t.Fatalf("买入 %.0f 超过可用现金 %.0f（不应卖别的持仓来凑）", cost, v.State.Cash)
	}
	ids, err := r.ApproveSimProposal(ctx, account, proposals[0].ID, now)
	if err != nil || len(ids) != 1 {
		t.Fatalf("approve: %v %v", ids, err)
	}
	orders, _ := r.store.SimOrders(ctx, account)
	if last := orders[len(orders)-1]; last.StrategyKey != CustomStrategyKey(item.ID) {
		t.Fatalf("跟随委托应记下策略：%+v", last)
	}
}

func TestS3aMultiFactorOnlyTradesOwnedAndPicks(t *testing.T) {
	r, days, now := multiFactorFixture(t)
	ctx := t.Context()
	key := MultiFactorKey(1)
	account, err := r.store.CreateSimAccount(ctx, store.SimAccount{Name: "mf", Cash: 1e6, Start: days[0], Params: sim.DefaultParams()}, now)
	if err != nil {
		t.Fatal(err)
	}
	placed := days[50]
	if _, err := r.store.InsertSimOrders(ctx, account, []sim.Order{
		{Code: "600004", Kind: ds.KindStock, Side: sim.Buy, Qty: 1000, PlacedDate: placed, Source: "manual"},
		{Code: "600005", Kind: ds.KindStock, Side: sim.Buy, Qty: 1000, PlacedDate: placed, Source: "manual"},
		{Code: "600001", Kind: ds.KindStock, Side: sim.Buy, Qty: 1000, PlacedDate: placed, Source: "manual"},
		{Code: "600005", Kind: ds.KindStock, Side: sim.Buy, Qty: 2000, PlacedDate: placed, Source: "strategy", StrategyKey: key},
	}, now); err != nil {
		t.Fatal(err)
	}
	spec := backtest.MultiFactorSpec{From: days[0], Weights: map[string]float64{"momentum": 100}, TopN: 3, CostBps: 10, StampDutyBps: 5}
	p, err := r.PlanMultiFactor(ctx, account, spec, StrategyRef{Key: key, Name: "动量", AllocPct: 0.3}, now)
	if err != nil {
		t.Fatal(err)
	}
	var sells []sim.Order
	for _, o := range p.Plan.Orders {
		if o.Code == "600004" {
			t.Fatalf("手工持仓 600004 不在范围内，不应有委托：%+v", o)
		}
		if o.Side == sim.Sell {
			sells = append(sells, o)
		}
	}
	// 只卖归它名下、本期不再入选的 600005 2000 股；手工的 1000 股 600005、600001 不动
	if len(sells) != 1 || sells[0].Code != "600005" || sells[0].Qty != 2000 {
		t.Fatalf("sells: %+v", sells)
	}
	protected := map[string]PlanHolding{}
	for _, h := range p.Plan.Protected {
		protected[h.Code] = h
	}
	if protected["600004"].Qty != 1000 || protected["600004"].InScope || protected["600005"].Qty != 1000 || !protected["600005"].InScope || protected["600001"].Qty != 1000 {
		t.Fatalf("protected: %+v", p.Plan.Protected)
	}
	buys := 0
	for _, o := range p.Plan.Orders {
		if o.Side == sim.Buy {
			buys++
			if !slices.ContainsFunc(p.Picks, func(pick backtest.MFPick) bool { return pick.Code == o.Code }) {
				t.Fatalf("买入了本期目标之外的证券：%+v", o)
			}
		}
	}
	if buys == 0 || p.Plan.AllocPct != 0.3 || p.Plan.Budget <= 0 {
		t.Fatalf("应按资金上限买入本期目标：%+v", p.Plan)
	}
}
