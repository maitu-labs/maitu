package job

import (
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"market-thermometer/internal/backtest"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/sim"
	"market-thermometer/internal/store"
)

// 跟踪前后的两种试算都必须只读，包括旧挂单的内存撮合、预检、参数和交易日历缺失的情况。
func TestBindingPreviewDoesNotCommit(t *testing.T) {
	r, now, id := simFollowFixture(t)
	ctx := t.Context()
	account := newAccount(t, r, now, "试算", 100000)
	key := CustomStrategyKey(id)
	other := CustomStrategyKey(secondStrategy(t, r, now))
	if _, err := r.store.InsertSimOrders(ctx, account, []sim.Order{
		{Code: "600000", Kind: ds.KindStock, Side: sim.Buy, Qty: 100, PlacedDate: "2026-11-29", Source: "manual"},
		{Code: "600001", Kind: ds.KindStock, Side: sim.Buy, Qty: 100, PlacedDate: "2026-12-01", Source: "strategy", StrategyKey: other},
	}, now); err != nil {
		t.Fatal(err)
	}
	path, _ := r.store.Paths()
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path)+"?_pragma=query_only(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	version := func() int {
		var v int
		if err := conn.QueryRowContext(ctx, "PRAGMA data_version").Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	before := version()
	in := SimBindingInput{StrategyKey: key, AllocPct: .3, Mode: store.SimFollowProposal}
	p, err := r.PreviewSimBindingDraft(ctx, account, in, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Plan.Orders) != 1 || len(p.Plan.Protected) != 1 || !p.Plan.Protected[0].InScope || p.Plan.ReservedCash <= 0 {
		t.Fatalf("没有保护手工仓或扣除其他策略占款：%+v", p.Plan)
	}
	check := func(plan *RebalancePlan) []string {
		c, err := PreviewSimOrderChecks(ctx, r.store, r.runtime(ctx).hub, r.mkt, account, plan.Orders, "strategy", now)
		if err != nil || len(c) != 1 {
			t.Fatalf("风控预检：%v %v", c, err)
		}
		return c
	}
	checks := check(p.Plan)
	if !reflect.DeepEqual(p.Plan.PreviewChecks, checks) {
		t.Fatalf("试算计划没有按同一账户预检：%v / %v", p.Plan.PreviewChecks, checks)
	}
	smaller := in
	smaller.AllocPct = .1
	q, err := r.PreviewSimBindingDraft(ctx, account, smaller, now)
	if err != nil || len(q.Plan.Orders) != 1 || q.Plan.Orders[0].Qty >= p.Plan.Orders[0].Qty {
		t.Fatalf("降低资金上限后没有重算：%+v %v", q, err)
	}
	for _, invalid := range []SimBindingInput{
		{StrategyKey: key, AllocPct: 1.01, Mode: store.SimFollowProposal},
		{StrategyKey: key, AllocPct: .3, Mode: store.SimFollowAuto},
		{StrategyKey: key, AllocPct: .3, Mode: store.SimFollowTrack, SpecVersion: "old"},
	} {
		if _, err := r.PreviewSimBindingDraft(ctx, account, invalid, now); !errors.Is(err, store.ErrSimBindingInvalid) {
			t.Fatalf("试算不应放行 %+v：%v", invalid, err)
		}
		if _, err := r.SetSimBindings(ctx, account, []SimBindingInput{invalid}, now); !errors.Is(err, store.ErrSimBindingInvalid) {
			t.Fatalf("确认不应放行 %+v：%v", invalid, err)
		}
	}
	if version() != before {
		t.Fatal("试算或校验失败写入了数据库")
	}
	if _, err := r.SetSimBindings(ctx, account, []SimBindingInput{in}, now); err != nil {
		t.Fatal(err)
	}
	before = version()
	bound, err := r.PreviewSimBinding(ctx, account, key, now)
	if err != nil || !reflect.DeepEqual(p.Plan, bound.Plan) || !reflect.DeepEqual(checks, check(bound.Plan)) || version() != before {
		t.Fatalf("绑定后试算结果不同或发生写入：%+v %v", bound, err)
	}
	orders, err := r.store.SimOrders(ctx, account)
	if err != nil || len(orders) != 2 || orders[0].Status != sim.StatusPending || orders[1].Status != sim.StatusPending {
		t.Fatalf("试算把旧挂单成交写回了：%v %v", orders, err)
	}
}

func TestBindingPreviewWithoutOrderLock(t *testing.T) {
	r, now, id := simFollowFixture(t)
	ctx := t.Context()
	account := newAccount(t, r, now, "锁外试算", 100000)
	unlock := r.store.LockSimOrders()
	defer unlock()
	done := make(chan error, 1)
	go func() {
		p, err := r.PreviewSimBindingDraft(ctx, account, SimBindingInput{StrategyKey: CustomStrategyKey(id), AllocPct: .3, Mode: store.SimFollowProposal}, now)
		if err == nil {
			_, err = PreviewSimOrderChecks(ctx, r.store, r.runtime(ctx).hub, r.mkt, account, p.Plan.Orders, "strategy", now)
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("试算不应等待全局委托锁")
	}
}

func TestBindingPreviewMissingETFQuote(t *testing.T) {
	r, now, _ := simFollowFixture(t)
	ctx := t.Context()
	account := newAccount(t, r, now, "指数已更新", 100000)
	if err := r.store.SaveStockBars(ctx, "fixture", map[string][]ds.StockBar{
		"510300": {{Date: "2026-11-30", Close: 4, Mult: 1}, {Date: "2026-12-02", Close: 5, Mult: 1}},
	}); err != nil {
		t.Fatal(err)
	}
	target := strategyTarget{Date: "2026-12-01", Scope: []string{"510300", "600000"},
		Targets: []sim.Target{{Code: "510300", Weight: .5}, {Code: "600000", Weight: .5}}}
	p, err := r.planTarget(ctx, account, target, StrategyRef{Key: "builtin:ma200", AllocPct: .3, previewOnly: true}, now)
	if err != nil {
		t.Fatal(err)
	}
	gap := p.missingQuotes(target.Date)
	if len(p.Orders) != 2 || p.Prices["510300"] != 4 || !strings.Contains(gap, "510300 缺 12-01 的行情") || strings.Contains(gap, "600000") {
		t.Fatalf("应仅提示取旧价的 ETF：%s %+v", gap, p)
	}
}

func TestBindingPreviewRotationDataDate(t *testing.T) {
	r, now, _ := simFollowFixture(t)
	ctx := t.Context()
	var bars []ds.StockBar
	for i := -32; i <= 2; i++ {
		d := now.AddDate(0, 0, i)
		if d.Weekday() != time.Saturday && d.Weekday() != time.Sunday {
			bars = append(bars, ds.StockBar{Date: d.Format(time.DateOnly), Close: 5 + float64(i)/100, Mult: 1})
		}
	}
	err := r.store.SaveStockBars(ctx, "fixture", map[string][]ds.StockBar{"510300": bars, "510500": bars})
	if err != nil {
		t.Fatal(err)
	}
	account := newAccount(t, r, now, "月调", 100000)
	def := StrategyDef{Key: "cs:888", Kind: "rotation", Custom: &backtest.CustomSpec{Rotation: &backtest.RotationSpec{
		Universe: []string{"510300", "510500"}, Lookback: 2, Top: 1, Factor: "roc", Filter: "none", Frequency: "monthly", Weighting: "equal",
	}}}
	for _, days := range []int{2, 3} {
		clock := now.AddDate(0, 0, days)
		r.now = func() time.Time { return clock }
		p, err := r.previewBinding(ctx, account, store.SimBinding{AllocPct: .3, Mode: store.SimFollowTrack}, def, clock)
		if err != nil || p.Date != "2026-12-01" || (p.Gap != "") != (days == 3) {
			t.Fatalf("月度目标日期和行情截至日应分开判断：%v %+v %v", clock, p, err)
		}
	}
}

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
	snapshot, err := r.store.SimBindings(ctx, account)
	if err != nil || len(snapshot) != 2 {
		t.Fatal(err)
	}
	if _, err := r.store.ReplaceSimBindingsIfCurrent(ctx, account, snapshot[:1], now, snapshot[:1]); !errors.Is(err, store.ErrSimBindingInvalid) {
		t.Fatalf("过期快照删除了新绑定：%v", err)
	}
	if after, err := r.store.SimProposals(ctx, account); err != nil || !reflect.DeepEqual(after, proposals) {
		t.Fatalf("冲突不应作废待批提案：%+v %v", after, err)
	}
	for _, p := range proposals {
		var plan RebalancePlan
		if p.Status != "pending" || p.SignalDate != "2026-12-01" || p.SpecVersion == "" || json.Unmarshal(p.Plan, &plan) != nil || plan.AllocPct != 0.5 {
			t.Fatalf("提案：%+v", p)
		}
		for _, o := range plan.Orders {
			if plan.PriceDates[o.Code] != p.SignalDate {
				t.Fatalf("提案未保留委托收盘价的实际日期：%v", plan.PriceDates)
			}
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
	// v7-W5b：多因子按体检结果拦——还没体检时不能选自动模拟，体检通过后可以。
	reject("多因子未体检", one(MultiFactorKey(mf.ID), store.SimFollowAuto), "还没有体检结果")
	seedCheck(t, r, MultiFactorKey(mf.ID), now, CheckPass)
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

// 多因子调仓决策日（与回测同口径：每月 / 每周最后一个交易日，双周取 ISO 偶数周）；下一个交易日按交易日历（含内置休市日）判断。
func TestMultiFactorDecisionDays(t *testing.T) {
	r, _, _ := multiFactorFixture(t)
	cases := []struct {
		rebalance, day string
		want           bool
	}{
		{"monthly", "2026-09-30", true},   // 月末，下一个交易日在国庆假期之后
		{"monthly", "2026-09-29", false},  // 月中
		{"weekly", "2026-09-18", true},    // 周五
		{"weekly", "2026-09-17", false},   // 周四
		{"weekly", "2026-09-24", true},    // 周四，但周五（09-25）休市：本周最后一个交易日
		{"biweekly", "2026-09-18", true},  // ISO 第 38 周：偶数周调
		{"biweekly", "2026-09-11", false}, // 第 37 周
		{"biweekly", "2026-09-30", true},  // 第 40 周的最后一个交易日
		{"", "2026-10-30", true},          // 缺省按月
	}
	for _, c := range cases {
		got, err := r.mfDecisionDay(t.Context(), backtest.MultiFactorSpec{Rebalance: c.rebalance}, c.day)
		if err != nil || got != c.want {
			t.Fatalf("%s %s：%v（%v），want %v", c.rebalance, c.day, got, err, c.want)
		}
	}
}

// 非 cs 的策略（多因子 mf:<id>）走完整的提案流程：出提案（strategy_id 记负的绑定 id）、批准、委托带 mf: 标记；
// 非决策日按 mfDue：上一期还没提交时要接着出，提交以后等下一个决策日。
func TestMultiFactorBindingProposalLifecycle(t *testing.T) {
	r, days, now := multiFactorFixture(t)
	ctx := t.Context()
	completeMFDay(t, r, days[len(days)-1])
	mf, err := r.store.SaveMultiFactorStrategy(ctx, store.MultiFactorStrategy{Name: "动量周调", Spec: backtest.MultiFactorSpec{
		From: days[0], Weights: map[string]float64{"momentum": 100}, TopN: 3, Rebalance: "weekly", CostBps: 10, StampDutyBps: 5}}, now)
	if err != nil {
		t.Fatal(err)
	}
	key := MultiFactorKey(mf.ID)
	account, err := r.store.CreateSimAccount(ctx, store.SimAccount{Name: "多因子", Cash: 1e6, Start: days[0], Params: sim.DefaultParams()}, now)
	if err != nil {
		t.Fatal(err)
	}
	list, err := r.SetSimBindings(ctx, account, []SimBindingInput{{StrategyKey: key, AllocPct: 0.5, Mode: store.SimFollowProposal}}, now)
	if err != nil || len(list) != 1 {
		t.Fatalf("bind: %+v %v", list, err)
	}
	b := list[0]
	later := "2099-01-06"
	if due, err := r.mfDue(ctx, b, later); err != nil || !due {
		t.Fatalf("刚绑上还没出过提案：要出（%v %v）", due, err)
	}
	def, err := r.ResolveStrategy(ctx, key, now)
	if err != nil {
		t.Fatal(err)
	}
	target, err := r.strategyTargetOf(ctx, def, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.followBinding(ctx, b, def, target, target.Date, false, false, now); err != nil {
		t.Fatal(err)
	}
	proposals, err := r.store.SimProposals(ctx, account)
	if err != nil || len(proposals) != 1 || proposals[0].StrategyKey != key || proposals[0].StrategyID >= 0 || proposals[0].Status != "pending" ||
		proposals[0].CheckStatus != CheckNone { // v7-W5b：多因子有体检了，这里还没算过，记“未体检”
		t.Fatalf("多因子提案：%+v %v", proposals, err)
	}
	if due, err := r.mfDue(ctx, b, later); err != nil || !due {
		t.Fatalf("上一期提案还在待确认：非决策日也要按最新截面重出（%v %v）", due, err)
	}
	ids, err := r.ApproveSimProposal(ctx, account, proposals[0].ID, now)
	if err != nil || len(ids) != 3 {
		t.Fatalf("批准多因子提案：%v %v", ids, err)
	}
	orders, _ := r.store.SimOrders(ctx, account)
	for _, o := range orders {
		if o.StrategyKey != key {
			t.Fatalf("委托应带 mf: 标记：%+v", o)
		}
	}
	if due, err := r.mfDue(ctx, b, later); err != nil || due {
		t.Fatalf("上一期已提交：等下一个决策日（%v %v）", due, err)
	}
}

// 出提案以后改了策略：批准时策略版本对不上，提案作废（“策略设置变了就作废提案”）。
func TestApproveRejectsProposalAfterStrategyChanged(t *testing.T) {
	r, now, s1 := simFollowFixture(t)
	ctx := t.Context()
	account := createFollowAccount(t, r, now, s1, store.SimFollowProposal, 0)
	r.followSimAccounts(ctx, now)
	proposals, err := r.store.SimProposals(ctx, account)
	if err != nil || len(proposals) != 1 || proposals[0].Status != "pending" {
		t.Fatalf("proposal: %+v %v", proposals, err)
	}
	item, err := r.simFollowStrategy(ctx, s1)
	if err != nil {
		t.Fatal(err)
	}
	item.Spec.PositionPct = 0.6
	if _, err := r.store.SaveCustomStrategy(ctx, item, now); err != nil {
		t.Fatal(err)
	}
	if _, err := r.ApproveSimProposal(ctx, account, proposals[0].ID, now); !errors.Is(err, store.ErrSimProposalChanged) {
		t.Fatalf("改了策略后批准应提示已变化：%v", err)
	}
}

// 轮动、多因子总是满仓，上线超额不能相对“满仓持有自身”（恒为 0）：轮动相对标的池等权，多因子相对沪深300 全收益。
func TestStrategySignalBaselinesForRotationAndMultiFactor(t *testing.T) {
	cal := []string{"2026-01-05", "2026-01-06"}
	in := trackInput{cal: cal, bench: trackSeries{dates: cal, px: []float64{100, 101}},
		totalReturn: map[string]float64{cal[0]: 100, cal[1]: 102},
		stocks:      map[string]trackSeries{"510300": {dates: cal, px: []float64{4, 4.4}}, "510500": {dates: cal, px: []float64{6, 5.4}}}}
	rot := store.SignalRecord{Kind: store.SignalStrategy, Payload: json.RawMessage(`{"weight":1,"kind":"rotation","codes":["510300"],"pool":["510300","510500"]}`)}
	spec, ok := specOf(rot)
	if !ok || spec.vsSubject || len(spec.benchCodes) != 2 {
		t.Fatalf("rotation spec：%+v", spec)
	}
	o, ok := evaluateHorizon(spec, in, 0, 1)
	// 持有 510300 涨 10%；标的池等权 (+10% −10%)/2 = 0：超额 +10%
	if !ok || o.Excess == nil || *o.Excess < 0.0999 || *o.Excess > 0.1001 || o.Hit == nil || !*o.Hit {
		t.Fatalf("rotation outcome：%+v", o)
	}
	mf := store.SignalRecord{Kind: store.SignalStrategy, Payload: json.RawMessage(`{"weight":1,"kind":"multifactor","codes":["510500"]}`)}
	if spec, ok = specOf(mf); !ok {
		t.Fatal("multifactor spec")
	}
	// 持有 510500 跌 10%；沪深300 价格涨 1%、全收益涨 2%：超额 −12%
	if o, ok = evaluateHorizon(spec, in, 0, 1); !ok || o.Excess == nil || *o.Excess > -0.1199 || *o.Excess < -0.1201 {
		t.Fatalf("multifactor outcome：%+v", o)
	}
}

// 评审必须改第 1 项：同一账户两条提案审批的绑定、现金只够一条。先批 A，B 重算后清单变了：
// B 标成“已失效”并写明原因（接口 409 带同一句原因），不留在待确认里，也没有 B 的委托。
func TestApprovingSecondProposalWhenCashRunsOutSupersedesIt(t *testing.T) {
	r, now, s1 := simFollowFixture(t)
	ctx := t.Context()
	s2 := secondStrategy(t, r, now)
	if err := r.store.SaveStockBars(ctx, "fixture", map[string][]ds.StockBar{"600002": {{Date: "2026-11-30", Close: 60, Mult: 1}, {Date: "2026-12-01", Close: 60, Mult: 1}}}); err != nil {
		t.Fatal(err)
	}
	account := newAccount(t, r, now, "现金只够一条", 100000)
	// 手工持仓占掉 6 万：现金 4 万，A（约 2.5 万）和 B（约 4 万）各自都买得起，两条一起买不起。
	if _, err := r.store.InsertSimOrders(ctx, account, []sim.Order{{Code: "600002", Kind: ds.KindStock, Side: sim.Buy, Qty: 1000, PlacedDate: "2026-11-29", Source: "manual"}}, now); err != nil {
		t.Fatal(err)
	}
	a, b := CustomStrategyKey(s1), CustomStrategyKey(s2)
	if _, err := r.SetSimBindings(ctx, account, []SimBindingInput{
		{StrategyKey: a, AllocPct: 0.5, Mode: store.SimFollowProposal},
		{StrategyKey: b, AllocPct: 0.5, Mode: store.SimFollowProposal},
	}, now); err != nil {
		t.Fatal(err)
	}
	r.followSimAccounts(ctx, now)
	proposals, err := r.store.SimProposals(ctx, account)
	if err != nil || len(proposals) != 2 {
		t.Fatalf("两份提案：%+v %v", proposals, err)
	}
	byKey := map[string]store.SimProposal{}
	for _, p := range proposals {
		byKey[p.StrategyKey] = p
	}
	if _, err := r.ApproveSimProposal(ctx, account, byKey[a].ID, now); err != nil {
		t.Fatalf("先批 A：%v", err)
	}
	_, err = r.ApproveSimProposal(ctx, account, byKey[b].ID, now)
	var stale *ProposalStaleError
	if !errors.Is(err, store.ErrSimProposalChanged) || !errors.As(err, &stale) || !strings.Contains(stale.Reason, "现金或持仓已经变了") {
		t.Fatalf("再批 B 应作废并写明原因：%v", err)
	}
	after, err := r.store.SimProposal(ctx, account, byKey[b].ID)
	if err != nil || after.Status != "superseded" || after.Reason != stale.Reason {
		t.Fatalf("B 应标成已失效、原因与接口一致：%+v %v", after, err)
	}
	orders, _ := r.store.SimOrders(ctx, account)
	for _, o := range orders {
		if o.StrategyKey == b {
			t.Fatalf("不应产生 B 的委托：%+v", o)
		}
	}
	// 已失效的提案再点批准：只报已变化，不再改它。
	if _, err := r.ApproveSimProposal(ctx, account, byKey[b].ID, now); !errors.Is(err, store.ErrSimProposalChanged) {
		t.Fatalf("已失效的提案：%v", err)
	}
}

// 版本变了、信号日已过：批准时同样标成已失效，原因各写各的（解绑会当场作废待确认的提案，见 ReplaceSimBindings；
// 策略被删要先解绑，删除接口在有绑定时返回 409）。
func TestApproveSupersedesWhenStrategyChangedOrSignalDatePassed(t *testing.T) {
	r, now, s1 := simFollowFixture(t)
	ctx := t.Context()
	key := CustomStrategyKey(s1)

	// 信号日已过：一份按 11-30 收盘出的提案，现在已经有 12-01 的收盘。
	old := createFollowAccount(t, r, now, s1, store.SimFollowProposal, 0)
	def, err := r.ResolveStrategy(ctx, key, now)
	if err != nil {
		t.Fatal(err)
	}
	p, err := r.store.SaveSimProposal(ctx, store.SimProposal{AccountID: old, StrategyKey: key, SignalDate: "2026-11-30",
		Plan: json.RawMessage(`{"orders":[{"code":"600000","side":"buy","qty":100}]}`), Mode: store.SimFollowProposal, Status: "pending", SpecVersion: def.SpecVersion}, now)
	if err != nil {
		t.Fatal(err)
	}
	_, err = r.ApproveSimProposal(ctx, old, p.ID, now)
	var stale *ProposalStaleError
	after, _ := r.store.SimProposal(ctx, old, p.ID)
	if !errors.As(err, &stale) || !strings.Contains(stale.Reason, "2026-11-30") || after.Status != "superseded" || after.Reason != stale.Reason {
		t.Fatalf("信号日已过：%v %+v", err, after)
	}

	// 改了策略。
	account := createFollowAccount(t, r, now, s1, store.SimFollowProposal, 0)
	r.followSimAccounts(ctx, now)
	proposals, err := r.store.SimProposals(ctx, account)
	if err != nil || len(proposals) != 1 || proposals[0].Status != "pending" {
		t.Fatalf("proposal：%+v %v", proposals, err)
	}
	item, err := r.simFollowStrategy(ctx, s1)
	if err != nil {
		t.Fatal(err)
	}
	item.Spec.StopLossPct = 12
	if _, err := r.store.SaveCustomStrategy(ctx, item, now); err != nil {
		t.Fatal(err)
	}
	_, err = r.ApproveSimProposal(ctx, account, proposals[0].ID, now)
	after, _ = r.store.SimProposal(ctx, account, proposals[0].ID)
	if !errors.As(err, &stale) || !strings.Contains(stale.Reason, "改过") || after.Status != "superseded" {
		t.Fatalf("改了策略：%v %+v", err, after)
	}
}

// 建议 2：当天已有、上一轮没提交成的自动模拟提案，重试时再判一次门槛；不满足就改成提案审批，不下单。
func TestRetriedAutoProposalRechecksGate(t *testing.T) {
	r, now, s1 := simFollowFixture(t)
	ctx := t.Context()
	account := createFollowAccount(t, r, now, s1, store.SimFollowAuto, 0)
	def, err := r.ResolveStrategy(ctx, CustomStrategyKey(s1), now)
	if err != nil {
		t.Fatal(err)
	}
	// 上一轮：出了自动模拟提案但没提交成（仍待提交）。
	if _, err := r.store.SaveSimProposal(ctx, store.SimProposal{AccountID: account, StrategyKey: CustomStrategyKey(s1), SignalDate: "2026-12-01",
		Plan: json.RawMessage(`{"orders":[]}`), Mode: store.SimFollowAuto, Status: "pending", SpecVersion: def.SpecVersion, CheckStatus: CheckPass}, now); err != nil {
		t.Fatal(err)
	}
	seedCheck(t, r, CustomStrategyKey(s1), now, CheckFail)
	r.followSimAccounts(ctx, now)
	proposals, err := r.store.SimProposals(ctx, account)
	if err != nil || len(proposals) != 1 || proposals[0].Mode != store.SimFollowProposal || proposals[0].Status != "pending" || !strings.Contains(proposals[0].Reason, "体检未通过") {
		t.Fatalf("重试时应改成提案审批：%+v %v", proposals, err)
	}
	if orders, _ := r.store.SimOrders(ctx, account); len(orders) != 0 {
		t.Fatalf("不应自动下单：%+v", orders)
	}
}

// 建议 3：旧接口 PUT /follow 只动 cs: 绑定。账户还跟踪着别的策略时开启被拒；关闭只去掉 cs: 绑定，别的保留。
func TestLegacyFollowOnlyTouchesCustomBindings(t *testing.T) {
	r, now, s1 := simFollowFixture(t)
	ctx := t.Context()
	account := newAccount(t, r, now, "旧接口", 100000)
	if _, err := r.SetSimBindings(ctx, account, []SimBindingInput{
		{StrategyKey: "builtin:ma200", AllocPct: 0.3, Mode: store.SimFollowTrack},
		{StrategyKey: CustomStrategyKey(s1), AllocPct: 0.3, Mode: store.SimFollowProposal},
	}, now); err != nil {
		t.Fatal(err)
	}
	if err := r.SetSimFollow(ctx, account, s1, store.SimFollowProposal, now); !errors.Is(err, store.ErrSimBindingInvalid) || !strings.Contains(err.Error(), "策略跟踪") {
		t.Fatalf("还跟踪着别的策略时旧接口应拒绝：%v", err)
	}
	if err := r.SetSimFollow(ctx, account, 0, store.SimFollowOff, now); err != nil {
		t.Fatal(err)
	}
	list, err := r.store.SimBindings(ctx, account)
	if err != nil || len(list) != 1 || list[0].StrategyKey != "builtin:ma200" {
		t.Fatalf("关闭只去掉 cs: 绑定：%+v %v", list, err)
	}
}

// 建议 4：转满仓的条件择时信号超额恒为 0，不计入平均超额（只计命中率）；平均超额恰好为 0 不算跑赢。
func TestFullPositionStrategySignalHasNoExcess(t *testing.T) {
	cal := []string{"2026-01-05", "2026-01-06"}
	in := trackInput{cal: cal, bench: trackSeries{dates: cal, px: []float64{100, 100}},
		stocks: map[string]trackSeries{"600000": {dates: cal, px: []float64{10, 11}}}}
	spec, ok := specOf(store.SignalRecord{Kind: store.SignalStrategy, Payload: json.RawMessage(`{"weight":1,"kind":"rule","codes":["600000"]}`)})
	if !ok {
		t.Fatal("spec")
	}
	o, ok := evaluateHorizon(spec, in, 0, 1)
	if !ok || o.Excess != nil || o.Hit == nil || !*o.Hit {
		t.Fatalf("满仓信号：不计超额、计命中：%+v", o)
	}
	zero := 0.0
	if v := TrackLiveVerdict(TrackLive{N: TrackMinSamples, AvgExcess: &zero}); v == TrackLiveWin {
		t.Fatalf("平均超额为 0 不应判跑赢：%s", v)
	}
}
