package job

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"market-thermometer/internal/backtest"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/sim"
	"market-thermometer/internal/store"
)

// 第二条策略：600001，目标满仓。
func secondStrategy(t *testing.T, r *Runner, now time.Time) int64 {
	t.Helper()
	ctx := t.Context()
	if err := r.store.SaveStockBars(ctx, "fixture", map[string][]ds.StockBar{"600001": {{Date: "2026-11-30", Close: 20, Mult: 1}, {Date: "2026-12-01", Close: 21, Mult: 1}}}); err != nil {
		t.Fatal(err)
	}
	id, err := r.store.SaveCustomStrategy(ctx, store.CustomStrategyItem{Name: "第二条", Spec: backtest.CustomSpec{
		Target: backtest.CustomTarget{Kind: "stock", Code: "600001"}, From: "2026-11-30", PositionPct: 1,
		BuyRules: []backtest.CustomRule{{Type: "roc", Op: "gt", Param1: 1, Value: 0}}, StopLossPct: 10,
	}}, now)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func newAccount(t *testing.T, r *Runner, now time.Time, name string, cash float64) int64 {
	t.Helper()
	id, err := r.store.CreateSimAccount(t.Context(), store.SimAccount{Name: name, Cash: cash, Start: "2026-11-30", Params: sim.DefaultParams()}, now)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// 一个账户绑两条策略：同一天各出一份提案（按 key 区分，不会因为旧的唯一约束被吞掉）；先批准一份后，另一份仍能批准
// （别的策略的待成交委托不挡调仓，只占用现金）。
func TestMultipleBindingsEachGetTheirOwnProposal(t *testing.T) {
	r, now, s1 := simFollowFixture(t)
	ctx := t.Context()
	s2 := secondStrategy(t, r, now)
	account := newAccount(t, r, now, "多策略", 100000)
	if _, err := r.SetSimBindings(ctx, account, []SimBindingInput{
		{StrategyKey: CustomStrategyKey(s1), AllocPct: 0.5, Mode: store.SimFollowProposal},
		{StrategyKey: CustomStrategyKey(s2), AllocPct: 0.5, Mode: store.SimFollowProposal},
	}, now); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		r.followSimAccounts(ctx, now)
	}
	proposals, err := r.store.SimProposals(ctx, account)
	if err != nil || len(proposals) != 2 || proposals[0].StrategyKey == proposals[1].StrategyKey {
		t.Fatalf("两条绑定应各有一份提案：%+v %v", proposals, err)
	}
	for _, p := range proposals {
		var plan RebalancePlan
		if p.Status != "pending" || p.SignalDate != "2026-12-01" || p.SpecVersion == "" || json.Unmarshal(p.Plan, &plan) != nil || plan.AllocPct != 0.5 {
			t.Fatalf("提案：%+v", p)
		}
		for _, o := range plan.Orders {
			if !strings.Contains(plan.Scope.Codes[0], o.Code) {
				t.Fatalf("提案里出现范围外的委托：%+v", o)
			}
		}
	}
	for _, p := range proposals {
		if _, err := r.ApproveSimProposal(ctx, account, p.ID, now); err != nil {
			t.Fatalf("批准 %s：%v", p.StrategyKey, err)
		}
	}
	orders, _ := r.store.SimOrders(ctx, account)
	keys := map[string]bool{}
	for _, o := range orders {
		keys[o.StrategyKey] = true
	}
	if len(orders) != 2 || !keys[CustomStrategyKey(s1)] || !keys[CustomStrategyKey(s2)] {
		t.Fatalf("两条策略的委托各带自己的标记：%+v", orders)
	}
}

// 绑定校验：数量、资金上限合计、参照用策略、已删除的策略；“自动模拟”拒绝 AI 来源、AI 副本、未体检、体检未通过（D7、C3），
// 体检通过的条件择时和不体检的多因子可以。
func TestSimBindingsValidation(t *testing.T) {
	r, now, s1 := simFollowFixture(t)
	ctx := t.Context()
	account := newAccount(t, r, now, "校验", 100000)
	ai, err := r.store.CreateCustomStrategy(ctx, store.CustomStrategyItem{Name: "AI 均线", Spec: backtest.CustomSpec{
		Target: backtest.CustomTarget{Kind: "stock", Code: "600000"}, BuyRules: []backtest.CustomRule{{Type: "roc", Op: "gt", Param1: 1}},
	}}, store.StrategySourceAI, json.RawMessage(`{"type":"ai","text":"涨了就买"}`), now)
	if err != nil {
		t.Fatal(err)
	}
	aiCopy, err := r.store.CreateCustomStrategy(ctx, store.CustomStrategyItem{Name: "AI 均线（副本）", Spec: backtest.CustomSpec{
		Target: backtest.CustomTarget{Kind: "stock", Code: "600000"}, BuyRules: []backtest.CustomRule{{Type: "roc", Op: "gt", Param1: 2}},
	}}, store.StrategySourceAI, json.RawMessage(`{"type":"copy","from":"`+CustomStrategyKey(ai)+`"}`), now)
	if err != nil {
		t.Fatal(err)
	}
	mf, err := r.store.SaveMultiFactorStrategy(ctx, store.MultiFactorStrategy{Name: "动量", Spec: backtest.MultiFactorSpec{
		From: "2026-01-01", Weights: map[string]float64{"momentum": 100}, TopN: 5}}, now)
	if err != nil {
		t.Fatal(err)
	}
	one := func(key, mode string) []SimBindingInput {
		return []SimBindingInput{{StrategyKey: key, AllocPct: 0.3, Mode: mode}}
	}
	cs := CustomStrategyKey(s1)
	reject := func(name string, in []SimBindingInput, want string) {
		t.Helper()
		if _, err := r.SetSimBindings(ctx, account, in, now); !errors.Is(err, store.ErrSimBindingInvalid) || !strings.Contains(err.Error(), want) {
			t.Fatalf("%s 应被拒并写明“%s”：%v", name, want, err)
		}
	}
	reject("未体检", one(cs, store.SimFollowAuto), "还没有体检")
	seedCheck(t, r, cs, now, CheckFail)
	reject("体检未通过", one(cs, store.SimFollowAuto), "体检未通过")
	reject("AI 来源", one(CustomStrategyKey(ai), store.SimFollowAuto), "AI 生成")
	seedCheck(t, r, CustomStrategyKey(aiCopy), now, CheckPass)
	reject("AI 副本（即使体检通过）", one(CustomStrategyKey(aiCopy), store.SimFollowAuto), "AI 生成")
	reject("参照用的内置策略", one("builtin:thermo-signal", store.SimFollowTrack), "只作参照")
	reject("已删除的策略", one("cs:9999", store.SimFollowTrack), "不存在")
	reject("资金上限合计超过 100%", []SimBindingInput{
		{StrategyKey: cs, AllocPct: 0.6, Mode: store.SimFollowTrack}, {StrategyKey: "builtin:ma200", AllocPct: 0.6, Mode: store.SimFollowTrack},
	}, "合计")
	var five []SimBindingInput
	for _, key := range []string{cs, "builtin:ma200", "builtin:dual-ma", "builtin:rsi-dip", "builtin:macd-boll"} {
		five = append(five, SimBindingInput{StrategyKey: key, AllocPct: 0.1, Mode: store.SimFollowTrack})
	}
	reject("超过 4 条", five, "最多")
	reject("未知方式", one(cs, "live"), "方式")

	// AI 来源可以“只记录”和“提案审批”。
	if _, err := r.SetSimBindings(ctx, account, one(CustomStrategyKey(ai), store.SimFollowProposal), now); err != nil {
		t.Fatalf("AI 策略应能提案审批：%v", err)
	}
	seedCheck(t, r, cs, now, CheckPass)
	list, err := r.SetSimBindings(ctx, account, []SimBindingInput{
		{StrategyKey: cs, AllocPct: 0.3, Mode: store.SimFollowAuto},
		{StrategyKey: MultiFactorKey(mf.ID), AllocPct: 0.3, Mode: store.SimFollowAuto},
		{StrategyKey: "builtin:thermo-valuation", AllocPct: 0.4, Mode: store.SimFollowAuto},
	}, now)
	if err != nil || len(list) != 3 {
		t.Fatalf("体检通过的条件择时、多因子、温度计可以自动模拟：%+v %v", list, err)
	}
}

// 已经是自动模拟的绑定，策略后来体检未通过：收盘时当天改出“提案审批”并写明原因，不自动下单。
func TestAutoBindingDegradesToProposalWhenCheckFails(t *testing.T) {
	r, now, s1 := simFollowFixture(t)
	ctx := t.Context()
	account := createFollowAccount(t, r, now, s1, store.SimFollowAuto, 0)
	seedCheck(t, r, CustomStrategyKey(s1), now, CheckFail)
	r.followSimAccounts(ctx, now)
	proposals, err := r.store.SimProposals(ctx, account)
	if err != nil || len(proposals) != 1 || proposals[0].Mode != store.SimFollowProposal || proposals[0].Status != "pending" ||
		!strings.Contains(proposals[0].Reason, "体检未通过") || proposals[0].CheckStatus != CheckFail {
		t.Fatalf("应改出提案并写明原因：%+v %v", proposals, err)
	}
	if orders, _ := r.store.SimOrders(ctx, account); len(orders) != 0 {
		t.Fatalf("体检未通过的策略不能自动下单：%+v", orders)
	}
	if _, err := r.ApproveSimProposal(ctx, account, proposals[0].ID, now); err != nil {
		t.Fatalf("改出的提案由用户确认后可以提交：%v", err)
	}
}

// 只记录：不出提案，只记信号（第一次收盘只记基线）。
func TestTrackOnlyBindingRecordsWithoutProposals(t *testing.T) {
	r, now, s1 := simFollowFixture(t)
	ctx := t.Context()
	account := newAccount(t, r, now, "只记录", 100000)
	if _, err := r.SetSimBindings(ctx, account, []SimBindingInput{{StrategyKey: CustomStrategyKey(s1), AllocPct: 0.3, Mode: store.SimFollowTrack}}, now); err != nil {
		t.Fatal(err)
	}
	r.followSimAccounts(ctx, now)
	if proposals, _ := r.store.SimProposals(ctx, account); len(proposals) != 0 {
		t.Fatalf("只记录不出提案：%+v", proposals)
	}
	state, ok, err := loadTrackState(ctx, r.store, CustomStrategyKey(s1))
	if err != nil || !ok || state.Date != "2026-12-01" || state.Weight != 0.5 {
		t.Fatalf("收盘评估应记下目标：%+v %v %v", state, ok, err)
	}
	view, err := r.SimBindingsView(ctx, account, now)
	if err != nil || len(view) != 1 || view[0].Target == nil || view[0].NextEvalAt == "" || view[0].Live.Verdict != TrackLiveCollecting || !view[0].Live.Tracking {
		t.Fatalf("绑定列表：%+v %v", view, err)
	}
}

// 方案 7.1：两天目标仓位不同，记一条且带 spec_version；重算不重复记；改了策略从新版本重新起算。
func TestStrategySignalRecordedWhenTargetChanges(t *testing.T) {
	r, now, s1 := simFollowFixture(t)
	ctx := t.Context()
	key := CustomStrategyKey(s1)
	def, err := r.ResolveStrategy(ctx, key, now)
	if err != nil {
		t.Fatal(err)
	}
	target := func(date string, w float64) strategyTarget {
		return strategyTarget{Date: date, Targets: []sim.Target{{Code: "600000", Weight: w}}, Scope: []string{"600000"}}
	}
	if RecordStrategySignal(ctx, r.store, def, target("2026-12-01", 0.5), now) {
		t.Fatal("第一次评估只记基线")
	}
	next := now.AddDate(0, 0, 1)
	if !RecordStrategySignal(ctx, r.store, def, target("2026-12-02", 0), next) {
		t.Fatal("目标从 50% 变成 0 应记一条")
	}
	for range 2 {
		if RecordStrategySignal(ctx, r.store, def, target("2026-12-02", 0), next) {
			t.Fatal("重算不重复记")
		}
	}
	if RecordStrategySignal(ctx, r.store, def, target("2026-11-30", 1), next) {
		t.Fatal("不是最近一个已收盘交易日的目标不记")
	}
	live, _, err := LiveTrackRecord(ctx, r.store, store.SignalStrategy, key, def.SpecVersion, 20)
	if err != nil || live.Count != 1 {
		t.Fatalf("当前版本记了 1 条：%+v %v", live, err)
	}
	changed := def
	changed.SpecVersion = "otherversion"
	if RecordStrategySignal(ctx, r.store, changed, target("2026-12-02", 1), next) {
		t.Fatal("改了策略：新版本先记基线")
	}
	if live, _, _ = LiveTrackRecord(ctx, r.store, store.SignalStrategy, key, def.SpecVersion, 20); live.Count != 1 {
		t.Fatalf("旧版本的记录保留：%+v", live)
	}
}

// 策略信号的评估：按新的目标仓位持有标的，超额相对满仓持有标的自身。
func TestStrategySignalEvaluationAgainstHoldingTheTarget(t *testing.T) {
	rec := store.SignalRecord{Kind: store.SignalStrategy, Subject: "cs:1", Payload: json.RawMessage(`{"weight":0,"codes":["600000"]}`)}
	spec, ok := specOf(rec)
	if !ok || !spec.vsSubject || spec.exposure != 0 || len(spec.codes) != 1 {
		t.Fatalf("spec：%+v %v", spec, ok)
	}
	cal := []string{"2026-01-05", "2026-01-06"}
	in := trackInput{cal: cal, bench: trackSeries{dates: cal, px: []float64{100, 100}},
		stocks: map[string]trackSeries{"600000": {dates: cal, px: []float64{10, 9}}}}
	o, ok := evaluateHorizon(spec, in, 0, 1)
	// 转空仓之后标的跌了 10%：收益 0，超额 = 0 −（−10%）= +10%，方向对了
	if !ok || o.Ret != 0 || o.Excess == nil || *o.Excess < 0.0999 || o.Hit == nil || !*o.Hit {
		t.Fatalf("outcome：%+v", o)
	}
}
