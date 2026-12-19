package store

import (
	"encoding/json"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"market-thermometer/internal/backtest"
	"market-thermometer/internal/sim"
)

// 升级前跟随提案提交的委托没有 strategy_key：迁移按“同一账户、提案已提交、resolved_at = created_at、
// 来源 strategy、代码在提案清单里”对回提案并补上 cs:<策略 id>；重复启动结果一致，别的委托不动。
func TestBackfillSimStrategyKeysFromSubmittedProposals(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "backfill.db")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	strategy, err := st.SaveCustomStrategy(ctx, CustomStrategyItem{Name: "跟随", Spec: backtest.CustomSpec{
		Target: backtest.CustomTarget{Kind: "stock", Code: "600000"}, PositionPct: 1,
	}}, now)
	if err != nil {
		t.Fatal(err)
	}
	items, err := st.ListCustomStrategies(ctx)
	if err != nil || len(items) != 1 {
		t.Fatalf("strategies: %v %v", items, err)
	}
	account, err := st.CreateSimAccount(ctx, SimAccount{Name: "旧跟随", Cash: 1e5, Start: "2026-11-01", Params: sim.DefaultParams()}, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetSimFollow(ctx, account, strategy, SimFollowProposal, now); err != nil {
		t.Fatal(err)
	}
	plan, _ := json.Marshal(map[string]any{"orders": []sim.Order{{Code: "600000", Side: sim.Buy, Qty: 4800}}})
	proposal, err := st.SaveSimProposal(ctx, SimProposal{AccountID: account, StrategyID: strategy, SignalDate: "2026-11-30", Plan: plan,
		Mode: SimFollowProposal, Status: "pending"}, now)
	if err != nil {
		t.Fatal(err)
	}
	submitAt := now.Add(time.Hour)
	// 升级前的写法：委托不带 strategy_key
	old := []sim.Order{{Code: "600000", Kind: "stock", Side: sim.Buy, Qty: 4800, PlacedDate: "2026-11-30", Source: "strategy"}}
	if _, err := st.SubmitSimProposal(ctx, account, proposal.ID, items[0].SpecJSON, old, submitAt); err != nil {
		t.Fatal(err)
	}
	// 别的委托：手工；一次性“带入模拟盘”（来源 strategy，没有提案）；同一秒里来源 strategy 但不在提案清单里
	others := [][]sim.Order{
		{{Code: "600519", Kind: "stock", Side: sim.Buy, Qty: 100, PlacedDate: "2026-11-30", Source: "manual"}},
		{{Code: "600000", Kind: "stock", Side: sim.Buy, Qty: 100, PlacedDate: "2026-11-30", Source: "strategy"}},
	}
	if _, err := st.InsertSimOrders(ctx, account, others[0], submitAt); err != nil {
		t.Fatal(err)
	}
	if _, err := st.InsertSimOrders(ctx, account, others[1], submitAt.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := st.InsertSimOrders(ctx, account, []sim.Order{{Code: "510300", Kind: "fund", Side: sim.Buy, Qty: 100, PlacedDate: "2026-11-30", Source: "strategy"}}, submitAt); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	want := map[string]string{"600000/4800": "cs:" + strconv.FormatInt(strategy, 10), "600519/100": "", "600000/100": "", "510300/100": ""}
	for round := range 2 { // 启动两次：迁移可重复执行，结果一致
		st, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		orders, err := st.SimOrders(ctx, account)
		st.Close()
		if err != nil || len(orders) != len(want) {
			t.Fatalf("round %d orders: %+v %v", round, orders, err)
		}
		for _, o := range orders {
			k := o.Code + "/" + strconv.FormatFloat(o.Qty, 'f', -1, 64)
			if got, ok := want[k]; !ok || o.StrategyKey != got {
				t.Fatalf("round %d: %s strategy_key=%q, want %q", round, k, o.StrategyKey, got)
			}
		}
	}
}
