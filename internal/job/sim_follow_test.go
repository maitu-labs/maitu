package job

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"market-thermometer/internal/backtest"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/market"
	"market-thermometer/internal/sim"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

func TestSimFollowProposalsDeduplicateAndApprovalIsAtomic(t *testing.T) {
	r, now, strategy := simFollowFixture(t)
	ctx := t.Context()
	account := createFollowAccount(t, r, now, strategy, store.SimFollowProposal, 0)
	for range 2 {
		r.followSimAccounts(ctx, now)
	}
	proposals, err := r.store.SimProposals(ctx, account)
	if err != nil || len(proposals) != 1 || proposals[0].Status != "pending" {
		t.Fatalf("daily proposal not deduplicated: %v, %v", proposals, err)
	}
	if orders, err := r.store.SimOrders(ctx, account); err != nil || len(orders) != 0 {
		t.Fatalf("proposal placed orders before approval: %v, %v", orders, err)
	}
	const concurrency = 8
	results := make(chan error, concurrency)
	var wg sync.WaitGroup
	for range concurrency {
		wg.Go(func() {
			ids, err := r.ApproveSimProposal(ctx, account, proposals[0].ID, now)
			if err == nil && len(ids) != 1 {
				err = errors.New("expected one order ID")
			}
			results <- err
		})
	}
	wg.Wait()
	close(results)
	approved := 0
	for err := range results {
		if err == nil {
			approved++
		} else if !errors.Is(err, store.ErrSimProposalChanged) {
			t.Fatalf("concurrent proposal approval returned %v", err)
		}
	}
	orders, err := r.store.SimOrders(ctx, account)
	if err != nil || approved != 1 || len(orders) != 1 || orders[0].Status != sim.StatusPending || orders[0].Source != "strategy" {
		t.Fatalf("approval results: %d approvals, %v orders, %v", approved, orders, err)
	}
}

func TestAutoSimFollowsSharedRiskChecksAndAuditsRejection(t *testing.T) {
	r, now, strategy := simFollowFixture(t)
	ctx := t.Context()
	allowed := createFollowAccount(t, r, now, strategy, store.SimFollowAuto, 0)
	limited := createFollowAccount(t, r, now, strategy, store.SimFollowAuto, 1000)
	for range 2 {
		r.followSimAccounts(ctx, now)
	}
	if orders, err := r.store.SimOrders(ctx, allowed); err != nil || len(orders) != 1 {
		t.Fatalf("auto orders were not submitted idempotently: %v, %v", orders, err)
	}
	if orders, err := r.store.SimOrders(ctx, limited); err != nil || len(orders) != 0 {
		t.Fatalf("auto order bypassed the risk limit: %v, %v", orders, err)
	}
	proposals, err := r.store.SimProposals(ctx, limited)
	if err != nil || len(proposals) != 1 || proposals[0].Status != "rejected" || !strings.Contains(proposals[0].Reason, "超过上限") {
		t.Fatalf("recorded rejection: %+v, %v", proposals, err)
	}
	audit, err := r.store.RecentAudits(ctx, "sim.follow.reject", 10)
	if err != nil || len(audit) != 1 || audit[0].Detail["proposalId"] != float64(proposals[0].ID) {
		t.Fatalf("automatic rejection was not audited: %v, %v", audit, err)
	}
}

func TestDisablingFollowInvalidatesPendingProposal(t *testing.T) {
	r, now, strategy := simFollowFixture(t)
	ctx := t.Context()
	id := createFollowAccount(t, r, now, strategy, store.SimFollowProposal, 0)
	r.followSimAccounts(ctx, now)
	if err := r.SetSimFollow(ctx, id, 0, store.SimFollowOff, now); err != nil {
		t.Fatal(err)
	}
	proposals, err := r.store.SimProposals(ctx, id)
	if err != nil || len(proposals) != 1 || proposals[0].Status != "superseded" {
		t.Fatalf("old proposal still active: %v, %v", proposals, err)
	}
	if _, err := r.ApproveSimProposal(ctx, id, proposals[0].ID, now); !errors.Is(err, store.ErrSimProposalChanged) {
		t.Fatalf("disabled approval: %v", err)
	}
}

func TestPlanFromStrategyUsesLatestSignalWithExecutionLag(t *testing.T) {
	r, now, _ := simFollowFixture(t)
	params := sim.DefaultParams()
	account, err := r.store.CreateSimAccount(t.Context(), store.SimAccount{Name: "lagged", Cash: 100000, Start: "2026-11-30", Params: params}, now)
	if err != nil {
		t.Fatal(err)
	}
	plan, date, err := r.planFromStrategy(t.Context(), account, backtest.CustomSpec{
		Target: backtest.CustomTarget{Kind: "stock", Code: "600000"}, From: "2026-11-30", PositionPct: .5,
		ExecLag: 1, BuyRules: []backtest.CustomRule{{Type: "roc", Op: "gt", Param1: 1, Value: 0}}, StopLossPct: 10,
	}, StrategyRef{AllocPct: 1}, now)
	if err != nil {
		t.Fatal(err)
	}
	if date != "2026-12-01" || len(plan.Targets) != 1 || plan.Targets[0].Weight != .5 {
		t.Fatalf("lagged strategy should use the latest signal target: date=%s targets=%+v", date, plan.Targets)
	}
}

func simFollowFixture(t *testing.T) (*Runner, time.Time, int64) {
	t.Helper()
	ctx := t.Context()
	now := time.Date(2026, 12, 1, 18, 0, 0, 0, ds.Shanghai)
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "sim-follow.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if _, err := st.UpsertPoints(ctx, ds.CNHS300Close, "fixture", []ds.Point{{Date: "2026-11-30", Value: 4000}, {Date: "2026-12-01", Value: 4100}}, now); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveStockBars(ctx, "fixture", map[string][]ds.StockBar{"600000": {{Date: "2026-11-30", Close: 10, Mult: 1}, {Date: "2026-12-01", Close: 10.5, Mult: 1}}}); err != nil {
		t.Fatal(err)
	}
	strategy, err := st.SaveCustomStrategy(ctx, store.CustomStrategyItem{Name: "跟随测试", Spec: backtest.CustomSpec{
		Target: backtest.CustomTarget{Kind: "stock", Code: "600000"}, From: "2026-11-30", PositionPct: .5,
		BuyRules: []backtest.CustomRule{{Type: "roc", Op: "gt", Param1: 1, Value: 0}}, StopLossPct: 10,
	}}, now)
	if err != nil {
		t.Fatal(err)
	}
	r := NewRunner(st, &ds.Hub{}, market.CN, now)
	r.now = func() time.Time { return now }
	return r, now, strategy
}

func createFollowAccount(t *testing.T, r *Runner, now time.Time, strategy int64, mode string, cap float64) int64 {
	t.Helper()
	params := sim.DefaultParams()
	params.MaxOrderAmount = cap
	account, err := r.store.CreateSimAccount(t.Context(), store.SimAccount{Name: mode, Cash: 100000, Start: "2026-11-30", Params: params}, now)
	if err != nil {
		t.Fatal(err)
	}
	if mode == store.SimFollowAuto {
		seedCheck(t, r, CustomStrategyKey(strategy), now, CheckPass) // 自动模拟要求当前版本体检通过（W4a 合入前测试直接写 strategy_stat）
	}
	if err := r.SetSimFollow(t.Context(), account, strategy, mode, now); err != nil {
		t.Fatal(err)
	}
	return account
}

// seedCheck 给策略的当前版本写一条体检结论（W4a 的 /api/strategies/check 合入后由它落库）。
func seedCheck(t *testing.T, r *Runner, key string, now time.Time, status string) {
	t.Helper()
	def, err := r.ResolveStrategy(t.Context(), key, now)
	if err != nil {
		t.Fatal(err)
	}
	versions, err := r.store.MultiFactorCheckVersions(t.Context(), key)
	version := versions[key]
	if err != nil {
		t.Fatal(err)
	}
	if err := r.store.SaveStrategyCheckStat(t.Context(), key, def.SpecVersion, "", json.RawMessage(`{"status":"`+status+`","dataVersion":"`+version+`","sampleDays":250,"eligiblePeriods":12,"computedAt":"`+now.Format(time.RFC3339)+`"}`), now); err != nil {
		t.Fatal(err)
	}
}

func TestBeijingStrategyBindingAndRestoredFollow(t *testing.T) {
	r, now, _ := simFollowFixture(t)
	ctx := t.Context()
	spec := backtest.CustomSpec{Target: backtest.CustomTarget{Kind: "stock", Code: "920001"}, From: "2026-11-30",
		BuyRules: []backtest.CustomRule{{Type: "roc", Op: "gt", Param1: 1}}, StopLossPct: 10}
	if err := backtest.ValidateCustomSpec(&spec); err != nil {
		t.Fatal(err)
	}
	id, err := r.store.SaveCustomStrategy(ctx, store.CustomStrategyItem{Name: "北交所跟踪", Spec: spec}, now)
	if err != nil {
		t.Fatal(err)
	}
	a := store.SimAccount{Name: "北交所", Cash: 1e5, Start: spec.From, Params: sim.DefaultParams()}
	account, err := r.store.CreateSimAccount(ctx, a, now)
	if err != nil {
		t.Fatal(err)
	}
	key := CustomStrategyKey(id)
	if _, err := r.SetSimBindings(ctx, account, []SimBindingInput{{StrategyKey: key, Mode: store.SimFollowProposal, AllocPct: .3}}, now); err != nil {
		t.Errorf("北交所绑定失败: %v", err)
	}
	if err := validateFollowTarget(backtest.CustomSpec{Rotation: &backtest.RotationSpec{Universe: []string{"510300", "920001"}}}); err == nil {
		t.Fatal("轮动跟随仍应限制为 ETF")
	}
	// 模拟旧账户已有绑定，独立验证恢复路径，即使当前版本拒绝新绑定。
	if _, err := r.store.ReplaceSimBindings(ctx, account, []store.SimBinding{{StrategyKey: key, Mode: store.SimFollowAuto, AllocPct: .3}}, now); err != nil {
		t.Fatal(err)
	}
	backup, err := r.store.ExportWorkspace(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	dest, _, _ := simFollowFixture(t)
	target, err := dest.store.CreateSimAccount(ctx, a, now)
	if err != nil {
		t.Fatal(err)
	}
	preview, err := dest.store.RestoreWorkspace(ctx, backup, nil, true, "", now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dest.store.RestoreWorkspace(ctx, backup, nil, false, preview.Confirm, now); err != nil {
		t.Fatal(err)
	}
	bs, err := dest.store.SimBindings(ctx, target)
	if err != nil || len(bs) != 1 || bs[0].Mode != store.SimFollowProposal {
		t.Fatalf("恢复后绑定 %+v err=%v", bs, err)
	}
	if err := dest.store.SaveStockBars(ctx, "fixture", map[string][]ds.StockBar{"920001": {{Date: "2026-11-30", Close: 10, Mult: 1}, {Date: "2026-12-01", Close: 10.5, Mult: 1}}}); err != nil {
		t.Fatal(err)
	}
	dest.followSimAccounts(ctx, now)
	ps, err := dest.store.SimProposals(ctx, target)
	if err != nil || len(ps) != 1 || ps[0].StrategyKey != bs[0].StrategyKey || ps[0].Status != "pending" || !strings.Contains(string(ps[0].Plan), "920001") {
		t.Fatalf("恢复后北交所策略未生成提案: %+v err=%v", ps, err)
	}
}

func TestMultiFactorAutoCheckAgeAndCorrection(t *testing.T) {
	r, now, _ := simFollowFixture(t)
	ctx := t.Context()
	mf, err := r.store.SaveMultiFactorStrategy(ctx, store.MultiFactorStrategy{Name: "动量", Spec: backtest.MultiFactorSpec{
		From: "2026-01-01", Weights: map[string]float64{"momentum": 100}, TopN: 5}}, now)
	if err != nil {
		t.Fatal(err)
	}
	key := MultiFactorKey(mf.ID)
	version, err := r.store.MultiFactorDataVersion(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, sample := range []string{"", `"sampleDays":249,"eligiblePeriods":12,`, `"sampleDays":250,"eligiblePeriods":11,`} {
		raw := json.RawMessage(`{"status":"pass",` + sample + `"dataVersion":"` + version + `","computedAt":"` + now.Format(time.RFC3339) + `"}`)
		if err := r.store.SaveStrategyCheckStat(ctx, key, store.MultiFactorSpecVersion(mf.Spec), "", raw, now); err != nil {
			t.Fatal(err)
		}
		if def, err := r.ResolveStrategy(ctx, key, now); err != nil || AutoSimBlock(def) == "" {
			t.Fatalf("旧体检缺少足够样本不能放行 %s: %v", sample, err)
		}
	}
	seedCheck(t, r, key, now, CheckPass)
	update := func(day string) {
		if err := r.store.SaveStockExt(ctx, map[string][]ds.StockExt{"600000": {{Date: day, Amount: 77}}}); err != nil {
			t.Fatal(err)
		}
	}
	update(time.Now().Format(time.DateOnly))
	def, err := r.ResolveStrategy(ctx, key, now.AddDate(0, 0, 14))
	if err != nil || AutoSimBlock(def) != "" {
		t.Errorf("日常补数后第十个交易日仍可用 %v %s", err, def.Check)
	}
	if later, err := r.ResolveStrategy(ctx, key, now.AddDate(0, 0, 15)); err != nil || AutoSimBlock(later) == "" {
		t.Errorf("第十一个交易日不能继续放行 %v %s", err, later.Check)
	}
	account := newAccount(t, r, now, "复核", 100000)
	update("2020-01-03") // 读取策略后、提交前更正历史。
	draft := SimBindingInput{StrategyKey: key, Mode: store.SimFollowAuto, AllocPct: .3}
	if _, err := r.PreviewSimBindingDraft(ctx, account, draft, now); err == nil || !strings.Contains(err.Error(), "更正") {
		t.Fatalf("只读试算也要识别历史更正: %v", err)
	}
	b := store.SimBinding{AccountID: account, StrategyKey: key, Mode: store.SimFollowAuto, AllocPct: .3}
	list, err := r.store.ReplaceSimBindings(ctx, account, []store.SimBinding{b}, now)
	if err != nil {
		t.Fatal(err)
	}
	b = list[0]
	target := strategyTarget{Date: "2026-12-01", Targets: []sim.Target{{Code: "600000", Weight: .5}}, Scope: []string{"600000"}}
	if err := r.followBinding(ctx, b, def, target, target.Date, false, false, now); err != nil {
		t.Fatal(err)
	}
	p, err := r.store.DailySimProposal(ctx, account, key, target.Date)
	if err != nil || p.Mode != store.SimFollowProposal || p.Status != "pending" || !strings.Contains(p.Reason, "更正") {
		t.Fatalf("历史更正必须保留待审批提案 %+v %v", p, err)
	}
}

func TestMultiFactorAutoPendingWrite(t *testing.T) {
	for _, tc := range []struct {
		name, pending      string
		selection, history bool
	}{
		{"当日", time.Now().Format("20060102"), false, false},
		{"当日带名单", time.Now().Format("20060102"), true, false},
		{"历史", "20200101", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, now, _ := simFollowFixture(t)
			s, ctx := r.store, t.Context()
			spec := backtest.MultiFactorSpec{From: "2026-01-01", Weights: map[string]float64{"momentum": 100}, TopN: 5}
			if tc.selection {
				spec.ExcludeST, spec.MaxPerIndustry = true, 1
			}
			item, err := s.SaveMultiFactorStrategy(ctx, store.MultiFactorStrategy{Name: "动量", Spec: spec}, now)
			if err != nil {
				t.Fatal(err)
			}
			key := MultiFactorKey(item.ID)
			seedCheck(t, r, key, now, CheckPass)
			account := newAccount(t, r, now, "自动", 100000)
			bindings, err := r.SetSimBindings(ctx, account, []SimBindingInput{{StrategyKey: key, Mode: store.SimFollowAuto, AllocPct: .3}}, now)
			if err != nil {
				t.Fatal(err)
			}
			def, err := r.ResolveStrategy(ctx, key, now)
			if err != nil || def.Check != CheckPass {
				t.Fatalf("登记前体检 %s: %v", def.Check, err)
			}
			// 取完目标、提交前，另一笔行情写入刚登记。
			target := strategyTarget{Date: "2026-12-01", Targets: []sim.Target{{Code: "600000", Weight: .5}}, Scope: []string{"600000"}}
			if err := s.SetSetting(ctx, "screener.pending.test", tc.pending); err != nil {
				t.Fatal(err)
			}
			base, err := s.MultiFactorDataVersion(ctx)
			if !errors.Is(err, store.ErrMarketChanging) || (base == "") != tc.history {
				t.Fatalf("基础版本 %q: %v", base, err)
			}
			wantVersion, wantCheck := base, CheckPass
			if tc.history {
				wantCheck = CheckUpdating
			} else if tc.selection {
				wantVersion = strings.TrimSuffix(base, "/") + "~" + def.selectionVersion + "/"
			}
			versions, err := s.MultiFactorCheckVersions(ctx, key)
			if !errors.Is(err, store.ErrMarketChanging) || versions[key] != wantVersion {
				t.Errorf("体检版本 %q，期望 %q 和行情更新错误: %v", versions[key], wantVersion, err)
			}
			if current, err := r.ResolveStrategy(ctx, key, now); err != nil || current.Check != wantCheck {
				t.Errorf("登记中体检 %s，期望 %s: %v", current.Check, wantCheck, err)
			}
			if err := r.followBinding(ctx, bindings[0], def, target, target.Date, false, false, now); err != nil {
				t.Fatal(err)
			}
			p, err := s.DailySimProposal(ctx, account, key, target.Date)
			if err != nil {
				t.Fatal(err)
			}
			if tc.history {
				if p.Mode != store.SimFollowProposal || p.Status != "pending" {
					t.Fatalf("历史写入未完成不能自动提交: %+v", p)
				}
			} else if p.Mode != store.SimFollowAuto || p.Status != "submitted" {
				t.Fatalf("当日写入不应打断自动提交: %s/%s %s", p.Mode, p.Status, p.Reason)
			}
		})
	}
}

// 固定“取完目标、尚未写提案”的交错，不靠 sleep 碰运气。
func TestFollowBindingChangedWhileComputing(t *testing.T) {
	for _, change := range []string{"budget", "strategy", "check", "approval", "unbind"} {
		t.Run(change, func(t *testing.T) {
			r, now, id := simFollowFixture(t)
			ctx := t.Context()
			account := createFollowAccount(t, r, now, id, store.SimFollowAuto, 0)
			list, err := r.store.SimBindings(ctx, account)
			if err != nil || len(list) != 1 {
				t.Fatalf("绑定 %v %v", list, err)
			}
			b := list[0]
			def, err := r.ResolveStrategy(ctx, b.StrategyKey, now)
			if err != nil {
				t.Fatal(err)
			}
			target, err := r.strategyTargetOf(ctx, def, now)
			if err != nil {
				t.Fatal(err)
			}
			later := now.Add(time.Second)
			switch change {
			case "budget", "approval":
				in := SimBindingInput{StrategyKey: b.StrategyKey, AllocPct: .01, Mode: b.Mode}
				if change == "approval" {
					in.Mode, in.AllocPct = store.SimFollowProposal, 1
				}
				_, err = r.SetSimBindingsIfCurrent(ctx, account, []SimBindingInput{in}, later, list)
			case "strategy":
				item := store.CustomStrategyItem{ID: id, Name: def.Name, Spec: *def.Custom}
				item.Spec.PositionPct = .01
				_, err = r.store.SaveCustomStrategy(ctx, item, later)
			case "check":
				seedCheck(t, r, def.Key, later, CheckFail)
			case "unbind":
				_, err = r.SetSimBindingsIfCurrent(ctx, account, nil, later, list)
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := r.followBinding(ctx, b, def, target, target.Date, false, false, now); err != nil {
				t.Fatal(err)
			}
			if orders, err := r.store.SimOrders(ctx, account); err != nil || len(orders) != 0 {
				t.Fatalf("旧计划不应下单 %+v %v", orders, err)
			}
			proposals, err := r.store.SimProposals(ctx, account)
			if change == "unbind" {
				if err != nil || len(proposals) != 0 {
					t.Fatalf("解绑仍有提案 %+v %v", proposals, err)
				}
				return
			}
			if err != nil || len(proposals) != 1 {
				t.Fatalf("未按最新设置重算 %+v %v", proposals, err)
			}
			p := proposals[0]
			current, err := r.ResolveStrategy(ctx, b.StrategyKey, later)
			if err != nil || p.SpecVersion != current.SpecVersion || p.CheckStatus != current.Check {
				t.Fatalf("版本或体检不符 %+v %v", p, err)
			}
			if change != "budget" && p.Mode != store.SimFollowProposal {
				t.Errorf("应降为审批，得到 %s", p.Mode)
			}
			if (change == "budget" || change == "strategy") && p.Status != "no_orders" {
				t.Errorf("新额度不足一手，得到 %s", p.Status)
			}
		})
	}
}

// 体检按方案实际用到的主行业和风险警示状态失效。仅改简称，以及另一类策略的输入变化，不拦自动模拟。
func TestMultiFactorCheckSelectionChanges(t *testing.T) {
	r, now, _ := simFollowFixture(t)
	s, ctx := r.store, t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(s.UpsertStockList(ctx, []ds.Stock{{Code: "600000", Kind: ds.KindStock}, {Code: "600001", Kind: ds.KindStock}}, now))
	var keys []string
	for i, spec := range []backtest.MultiFactorSpec{{}, {ExcludeST: true}, {MaxPerIndustry: 1}, {ExcludeST: true, MaxPerIndustry: 1}} {
		spec.From, spec.TopN, spec.Weights = "2026-01-01", 2, map[string]float64{"momentum": 100}
		item, err := s.SaveMultiFactorStrategy(ctx, store.MultiFactorStrategy{Name: []string{"默认", "去 ST", "行业", "两项"}[i], Spec: spec}, now)
		must(err)
		keys = append(keys, MultiFactorKey(item.ID))
	}
	seed := func() {
		for _, key := range keys {
			seedCheck(t, r, key, now, CheckPass)
		}
	}
	check := func(stage string, st, industry bool) {
		t.Helper()
		all, err := s.StrategyStats(ctx, keys)
		must(err)
		for i, key := range keys {
			def, err := r.ResolveStrategy(ctx, key, now)
			must(err)
			want := (i&1 != 0 && st) || (i&2 != 0 && industry)
			if len(all[key]) != 1 || all[key][0].CheckStale != want || (AutoSimBlock(def) != "") != want {
				t.Errorf("%s，方案 %s，过期应为 %v，当前体检 %s", stage, key, want, def.Check)
			}
		}
	}
	seed()
	must(s.SaveNames(ctx, map[string]string{"600000": "示例银行"}, now))
	check("普通改名", false, false)
	board := store.BoardSyncResult{Boards: []store.Board{{Code: "b", Name: "银行", Kind: store.BoardIndustry}},
		SyncedBoards: []string{"b"}, Members: map[string][]string{"b": {"600000", "600001"}}, UpdatedAt: now.UnixMilli()}
	must(s.ReplaceBoardSync(ctx, board))
	check("同属一个行业", false, true)
	seed()
	must(s.ReplaceBoardSync(ctx, board))
	check("重复同步同一行业", false, false)
	must(s.SaveNames(ctx, map[string]string{"600000": "ST示例"}, now))
	check("变为 ST", true, false)
	seed()
	must(s.SaveNames(ctx, map[string]string{"600000": "*ST示例"}, now))
	check("仍为 ST", false, false)
	must(s.SaveNames(ctx, map[string]string{"600000": "示例银行"}, now))
	check("摘帽", true, false)
}

// 选股完成后才变 ST，体检也恰好重算通过。只比“通过”两个字会按旧名单买入。
func TestMultiFactorSelectionChangesBeforeSubmit(t *testing.T) {
	r, days, now := multiFactorFixture(t)
	ctx := t.Context()
	completeMFDay(t, r, days[len(days)-1])
	item, err := r.store.SaveMultiFactorStrategy(ctx, store.MultiFactorStrategy{Name: "跳过 ST", Spec: backtest.MultiFactorSpec{
		From: days[0], Weights: map[string]float64{"momentum": 100}, TopN: 3, ExcludeST: true}}, now)
	if err != nil {
		t.Fatal(err)
	}
	key := MultiFactorKey(item.ID)
	seedCheck(t, r, key, now, CheckPass)
	account, err := r.store.CreateSimAccount(ctx, store.SimAccount{Name: "重核名单", Cash: 1e6, Start: days[0], Params: sim.DefaultParams()}, now)
	if err != nil {
		t.Fatal(err)
	}
	bindings, err := r.SetSimBindings(ctx, account, []SimBindingInput{{StrategyKey: key, AllocPct: .5, Mode: store.SimFollowAuto}}, now)
	if err != nil {
		t.Fatal(err)
	}
	def, err := r.ResolveStrategy(ctx, key, now)
	if err != nil {
		t.Fatal(err)
	}
	target, err := r.strategyTargetOf(ctx, def, now)
	if err != nil {
		t.Fatal(err)
	}
	code := target.Targets[0].Code
	if err := r.store.SaveNames(ctx, map[string]string{code: "ST示例"}, now); err != nil {
		t.Fatal(err)
	}
	seedCheck(t, r, key, now, CheckPass)
	if err := r.followBinding(ctx, bindings[0], def, target, target.Date, false, false, now); err != nil {
		t.Fatal(err)
	}
	orders, err := r.store.SimOrders(ctx, account)
	if err != nil || len(orders) != 3 {
		t.Fatalf("重算后应买入 3 只股票，实际 %d %v", len(orders), err)
	}
	for _, o := range orders {
		if o.Code == code {
			t.Fatal("仍按旧体检时的名单买入了 ST")
		}
	}
}
