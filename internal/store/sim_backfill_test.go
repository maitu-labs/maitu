package store

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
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

// W1b 迁移：旧库里开着跟随的账户（follow_strategy_id / follow_mode）启动后变成一条绑定（资金上限 100%、方式不变），
// 旧列方式置 off；旧提案回填 strategy_key，仍能批准。启动两次结果一致；解绑后重启不会从旧列复活。
func TestMigrateFollowToBindings(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "follow.db")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	strategy, err := st.SaveCustomStrategy(ctx, CustomStrategyItem{Name: "旧跟随", Spec: backtest.CustomSpec{
		Target: backtest.CustomTarget{Kind: "stock", Code: "600000"}, PositionPct: 1,
	}}, now)
	if err != nil {
		t.Fatal(err)
	}
	account, err := st.CreateSimAccount(ctx, SimAccount{Name: "旧跟随账户", Cash: 1e5, Start: "2026-11-01", Params: sim.DefaultParams()}, now)
	if err != nil {
		t.Fatal(err)
	}
	// 按升级前的写法：跟随写在账户列上，提案没有 strategy_key。
	if _, err := st.db.Exec(`UPDATE sim_account SET follow_strategy_id=?, follow_mode='auto_sim' WHERE id=?`, strategy, account); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`INSERT INTO sim_proposal(account_id,strategy_id,signal_date,plan_json,mode,status,created_at) VALUES(?,?,?,?,?,?,?)`,
		account, strategy, "2026-11-30", `{"orders":[]}`, "auto_sim", "pending", ts(now)); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`UPDATE sim_proposal SET strategy_key='' WHERE account_id=?`, account); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`DELETE FROM sim_binding`); err != nil {
		t.Fatal(err)
	}
	st.Close()

	key := "cs:" + strconv.FormatInt(strategy, 10)
	for round := range 2 {
		st, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		list, err := st.SimBindings(ctx, account)
		acc, _ := st.SimAccount(ctx, account)
		proposals, _ := st.SimProposals(ctx, account)
		st.Close()
		if err != nil || len(list) != 1 || list[0].StrategyKey != key || list[0].AllocPct != 1 || list[0].Mode != SimFollowAuto || !list[0].Migrated || acc.FollowMode != SimFollowOff {
			t.Fatalf("round %d 迁移结果：%+v %+v %v", round, list, acc, err)
		}
		if len(proposals) != 1 || proposals[0].StrategyKey != key {
			t.Fatalf("round %d 旧提案回填 key：%+v", round, proposals)
		}
	}
	st, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	// 迁来的提示（资金上限沿用 100%）：只改方式时保留，改了资金上限后清掉。
	if list, err := st.ReplaceSimBindings(ctx, account, []SimBinding{{StrategyKey: key, AllocPct: 1, Mode: SimFollowProposal}}, now); err != nil || !list[0].Migrated {
		t.Fatalf("只改方式保留迁来标记：%+v %v", list, err)
	}
	if list, err := st.ReplaceSimBindings(ctx, account, []SimBinding{{StrategyKey: key, AllocPct: 0.4, Mode: SimFollowProposal}}, now); err != nil || list[0].Migrated {
		t.Fatalf("改了资金上限清掉迁来标记：%+v %v", list, err)
	}
	if _, err := st.ReplaceSimBindings(ctx, account, nil, now); err != nil {
		t.Fatal(err)
	}
	st.Close()
	st, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if list, _ := st.SimBindings(ctx, account); len(list) != 0 {
		t.Fatalf("解绑后重启不应从旧列复活：%+v", list)
	}
}

// W1b：绑定进工作区备份。恢复时挂到同名的现有账户上，自定义策略按名称 + spec 找回新 id，自动模拟恢复成提案审批；
// 没有同名账户的跳过。
func TestWorkspaceRoundTripCarriesSimBindings(t *testing.T) {
	ctx, now := t.Context(), time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	src, dest := openTemp(t), openTemp(t)
	spec := backtest.CustomSpec{Target: backtest.CustomTarget{Kind: "fund", Code: "510300"}, PositionPct: 1,
		BuyRules: []backtest.CustomRule{{Type: "roc", Op: "gt", Param1: 1}}, StopLossPct: 8}
	if err := backtest.ValidateCustomSpec(&spec); err != nil {
		t.Fatal(err)
	}
	cs, err := src.SaveCustomStrategy(ctx, CustomStrategyItem{Name: "跟踪策略", Spec: spec}, now)
	if err != nil {
		t.Fatal(err)
	}
	for _, st := range []*Store{src, dest} {
		if _, err := st.CreateSimAccount(ctx, SimAccount{Name: "主账户", Cash: 1e5, Start: "2026-11-01", Params: sim.DefaultParams()}, now); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := src.CreateSimAccount(ctx, SimAccount{Name: "只在源库", Cash: 1e5, Start: "2026-11-01", Params: sim.DefaultParams()}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := dest.SaveCustomStrategy(ctx, CustomStrategyItem{Name: "占位", Spec: spec}, now); err != nil { // 让恢复后的 id 和源库不同
		t.Fatal(err)
	}
	if _, err := src.ReplaceSimBindings(ctx, 1, []SimBinding{
		{StrategyKey: "cs:" + strconv.FormatInt(cs, 10), AllocPct: 0.4, Mode: SimFollowAuto},
		{StrategyKey: "builtin:ma200", AllocPct: 0.3, Mode: SimFollowTrack},
	}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := src.ReplaceSimBindings(ctx, 2, []SimBinding{{StrategyKey: "builtin:ma200", AllocPct: 0.3, Mode: SimFollowTrack}}, now); err != nil {
		t.Fatal(err)
	}
	backup, err := src.ExportWorkspace(ctx, now)
	if err != nil || len(backup.SimBindings) != 3 {
		t.Fatalf("导出绑定：%+v %v", backup.SimBindings, err)
	}
	raw, _ := json.Marshal(backup)
	var decoded WorkspaceBackup
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	preview, err := dest.RestoreWorkspace(ctx, decoded, nil, true, "", now)
	if err != nil {
		t.Fatal(err)
	}
	if list, _ := dest.SimBindings(ctx, 1); len(list) != 0 {
		t.Fatalf("预览不写库：%+v", list)
	}
	if _, err := dest.RestoreWorkspace(ctx, decoded, nil, false, preview.Confirm, now); err != nil {
		t.Fatal(err)
	}
	list, err := dest.SimBindings(ctx, 1)
	if err != nil || len(list) != 2 {
		t.Fatalf("恢复的绑定：%+v %v", list, err)
	}
	var restored int64
	if err := dest.db.QueryRow(`SELECT id FROM custom_strategy WHERE name='跟踪策略'`).Scan(&restored); err != nil {
		t.Fatal(err)
	}
	got := map[string]SimBinding{}
	for _, b := range list {
		got[b.StrategyKey] = b
	}
	if b := got["cs:"+strconv.FormatInt(restored, 10)]; b.Mode != SimFollowProposal || b.AllocPct != 0.4 {
		t.Fatalf("自定义策略按名称 + spec 找回、自动模拟恢复成提案审批：%+v", list)
	}
	if b := got["builtin:ma200"]; b.Mode != SimFollowTrack {
		t.Fatalf("内置策略原样恢复：%+v", list)
	}
	all, _ := dest.AllSimBindings(ctx)
	if len(all) != 2 {
		t.Fatalf("没有同名账户的跳过：%+v", all)
	}
}

// 建议 6：旧的删除接口（/api/custom-strategies、/api/multifactor/strategies 用的 DeleteCustomStrategy / DeleteMultiFactorStrategy）
// 和新接口一样，策略还绑在模拟盘上时拒绝（StrategyInUseError → 409），不会留下指向已删除策略的绑定。
func TestLegacyDeleteRefusesBoundStrategies(t *testing.T) {
	ctx, now := t.Context(), time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	st := openTemp(t)
	cs, err := st.SaveCustomStrategy(ctx, CustomStrategyItem{Name: "被跟踪", Spec: backtest.CustomSpec{Target: backtest.CustomTarget{Kind: "fund", Code: "510300"}, PositionPct: 1}}, now)
	if err != nil {
		t.Fatal(err)
	}
	mf, err := st.SaveMultiFactorStrategy(ctx, MultiFactorStrategy{Name: "被跟踪的多因子", Spec: backtest.MultiFactorSpec{From: "2026-01-01", Weights: map[string]float64{"momentum": 100}, TopN: 5}}, now)
	if err != nil {
		t.Fatal(err)
	}
	account, err := st.CreateSimAccount(ctx, SimAccount{Name: "跟踪账户", Cash: 1e5, Start: "2026-11-01", Params: sim.DefaultParams()}, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ReplaceSimBindings(ctx, account, []SimBinding{
		{StrategyKey: "cs:" + strconv.FormatInt(cs, 10), AllocPct: 0.3, Mode: SimFollowTrack},
		{StrategyKey: "mf:" + strconv.FormatInt(mf.ID, 10), AllocPct: 0.3, Mode: SimFollowProposal},
	}, now); err != nil {
		t.Fatal(err)
	}
	var inUse *StrategyInUseError
	if err := st.DeleteCustomStrategy(ctx, cs); !errors.As(err, &inUse) || !strings.Contains(inUse.Message, "跟踪账户") {
		t.Fatalf("旧接口删除被跟踪的自定义策略：%v", err)
	}
	if err := st.DeleteMultiFactorStrategy(ctx, mf.ID); !errors.As(err, &inUse) {
		t.Fatalf("旧接口删除被跟踪的多因子方案：%v", err)
	}
	if list, _ := st.SimBindings(ctx, account); len(list) != 2 {
		t.Fatalf("绑定不应被动：%+v", list)
	}
}
