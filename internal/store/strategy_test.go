package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"market-thermometer/internal/backtest"
	"market-thermometer/internal/engine"
	"market-thermometer/internal/sim"
)

func registrySpec(period int) backtest.CustomSpec {
	spec := backtest.CustomSpec{
		Target:    backtest.CustomTarget{Kind: "index", Code: "000300", Name: "沪深300"},
		BuyRules:  []backtest.CustomRule{{Type: "price_ma", Op: "gt", Param1: period}},
		SellRules: []backtest.CustomRule{{Type: "price_ma", Op: "lt", Param1: period}},
		CostBps:   5, ExecLag: 1, From: "2014-01-01",
	}
	if err := backtest.ValidateCustomSpec(&spec); err != nil {
		panic(err)
	}
	return spec
}

func countVersions(t *testing.T, s *Store, key string) int {
	t.Helper()
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM strategy_version WHERE key=?`, key).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestStrategyVersionIsAppendOnly(t *testing.T) {
	s, ctx, now := openTemp(t), t.Context(), time.Now()
	added, err := s.AppendStrategyVersion(ctx, "cs:1", "aaaaaaaaaaaa", json.RawMessage(`{"a":1}`), "第一版", nil, now)
	if err != nil || !added {
		t.Fatalf("append: %v %v", added, err)
	}
	if again, err := s.AppendStrategyVersion(ctx, "cs:1", "aaaaaaaaaaaa", json.RawMessage(`{"a":2}`), "改写", nil, now); err != nil || again {
		t.Fatalf("同版本不得覆盖旧行：%v %v", again, err)
	}
	if _, err := s.db.Exec(`UPDATE strategy_version SET note='x'`); err == nil {
		t.Fatal("strategy_version 不允许 UPDATE")
	}
	if _, err := s.db.Exec(`DELETE FROM strategy_version`); err == nil {
		t.Fatal("strategy_version 不允许 DELETE")
	}
	versions, err := s.StrategyVersions(ctx, "cs:1", "")
	if err != nil || len(versions) != 1 || string(versions[0].Spec) != `{"a":1}` || versions[0].Note != "第一版" || string(versions[0].Origin) != "{}" {
		t.Fatalf("versions: %+v %v", versions, err)
	}
}

func TestCustomStrategySaveRecordsVersionsWithoutRewritingSpecJSON(t *testing.T) {
	s, ctx, now := openTemp(t), t.Context(), time.Now()
	id, err := s.SaveCustomStrategy(ctx, CustomStrategyItem{Name: "均线", Spec: registrySpec(200)}, now)
	if err != nil {
		t.Fatal(err)
	}
	key := StrategyKeyCustom + strconv.FormatInt(id, 10)
	if n := countVersions(t, s, key); n != 1 {
		t.Fatalf("新建留一版：%d", n)
	}
	if _, err := s.SaveCustomStrategy(ctx, CustomStrategyItem{ID: id, Name: "改名不改规则", Spec: registrySpec(200)}, now); err != nil {
		t.Fatal(err)
	}
	if n := countVersions(t, s, key); n != 1 {
		t.Fatalf("spec 没变不留新版本：%d", n)
	}
	if _, err := s.SaveCustomStrategy(ctx, CustomStrategyItem{ID: id, Name: "改成 120", Spec: registrySpec(120)}, now); err != nil {
		t.Fatal(err)
	}
	if n := countVersions(t, s, key); n != 2 {
		t.Fatalf("spec 变了留新版本：%d", n)
	}
	metas, err := s.CustomStrategyMetas(ctx)
	if err != nil || metas[id].SpecVersion != CustomSpecVersion(registrySpec(120)) || metas[id].Source != StrategySourceUser || string(metas[id].Origin) != "{}" {
		t.Fatalf("meta: %+v %v", metas[id], err)
	}
	if _, err := s.SaveCustomStrategy(ctx, CustomStrategyItem{ID: id + 100, Name: "不存在", Spec: registrySpec(60)}, now); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("修改不存在的策略：%v", err)
	}
	aiID, err := s.CreateCustomStrategy(ctx, CustomStrategyItem{Name: "AI 生成", Spec: registrySpec(60)}, StrategySourceAI, json.RawMessage(`{"type":"ai","text":"均线 60"}`), now)
	if err != nil {
		t.Fatal(err)
	}
	metas, _ = s.CustomStrategyMetas(ctx)
	if metas[aiID].Source != StrategySourceAI || !strings.Contains(string(metas[aiID].Origin), "均线 60") {
		t.Fatalf("AI 来源：%+v", metas[aiID])
	}
	if err := s.SetStrategyHidden(ctx, key, true, now); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteCustomStrategy(ctx, id); err != nil {
		t.Fatal(err)
	}
	if hidden, _ := s.HiddenStrategies(ctx); hidden[key] {
		t.Fatal("删除策略时清掉隐藏状态")
	}
	if n := countVersions(t, s, key); n != 2 {
		t.Fatalf("删除策略后版本记录保留：%d", n)
	}
}

func TestStrategyHiddenPersistsAcrossRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, now := t.Context(), time.Now()
	if err := s.SetStrategyHidden(ctx, "builtin:ma200", true, now); err != nil {
		t.Fatal(err)
	}
	if err := s.SetStrategyHidden(ctx, "builtin:dual-ma", true, now); err != nil {
		t.Fatal(err)
	}
	if err := s.SetStrategyHidden(ctx, "builtin:dual-ma", false, now); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	hidden, err := s.HiddenStrategies(ctx)
	if err != nil || !hidden["builtin:ma200"] || hidden["builtin:dual-ma"] || len(hidden) != 1 {
		t.Fatalf("hidden after restart: %v %v", hidden, err)
	}
}

func TestThermoStrategyKeepsStableSIDAcrossVersions(t *testing.T) {
	s, ctx, now := openTemp(t), t.Context(), time.Now()
	if err := s.SaveParams(ctx, "内置默认", engine.CalibratedParams(), true, now); err != nil {
		t.Fatal(err)
	}
	p := engine.CalibratedParams()
	p.CheapBelow = 25
	sid, err := s.CreateThermoStrategy(ctx, "我的估值档", p, json.RawMessage(`{"type":"copy","from":"builtin:thermo-valuation"}`), now)
	if err != nil || sid == "" {
		t.Fatalf("create: %q %v", sid, err)
	}
	next := p
	next.CheapBelow = 20
	if changed, err := s.UpdateThermoStrategy(ctx, sid, nil, &next, "便宜线改 20", now); err != nil || !changed {
		t.Fatalf("update: %v %v", changed, err)
	}
	if err := s.SyncStrategyRegistry(ctx); err != nil {
		t.Fatal(err)
	}
	thermos, err := s.ThermoStrategies(ctx)
	if err != nil || len(thermos) != 1 || thermos[0].SID != sid || thermos[0].Version != next.Version() || thermos[0].Params.CheapBelow != 20 {
		t.Fatalf("旧版本不能变成另一条策略，sid 指向新版本：%+v %v", thermos, err)
	}
	if n := countVersions(t, s, StrategyKeyThermo+sid); n != 2 {
		t.Fatalf("两版：%d", n)
	}
	// 设为首页在用后不能删除。
	if err := s.SaveParams(ctx, "我的估值档", next, true, now); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteThermoStrategy(ctx, sid); !errors.Is(err, ErrStrategyHome) {
		t.Fatalf("删除首页在用：%v", err)
	}
	if err := s.SaveParams(ctx, "内置默认", engine.CalibratedParams(), true, now); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteThermoStrategy(ctx, sid); err != nil {
		t.Fatal(err)
	}
	if err := s.SyncStrategyRegistry(ctx); err != nil {
		t.Fatal(err)
	}
	if thermos, _ := s.ThermoStrategies(ctx); len(thermos) != 0 {
		t.Fatalf("删除后不会被对账复活：%+v", thermos)
	}
}

func TestThermoSyncAdoptsUserParamSetsButNotBuiltinDefaults(t *testing.T) {
	s, ctx, now := openTemp(t), t.Context(), time.Now()
	for name, p := range map[string]engine.Params{"新默认": engine.CalibratedParams(), "旧默认": engine.LegacyCalibratedParams()} {
		if err := s.SaveParams(ctx, name, p, false, now); err != nil {
			t.Fatal(err)
		}
	}
	custom := engine.CalibratedParams()
	custom.ExpensiveAbove = 80
	if err := s.SaveParams(ctx, "旧页面保存的模板", custom, false, now); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := s.SyncStrategyRegistry(ctx); err != nil {
			t.Fatal(err)
		}
	}
	thermos, err := s.ThermoStrategies(ctx)
	if err != nil || len(thermos) != 1 || thermos[0].SID != custom.Version() || thermos[0].Name != "旧页面保存的模板" {
		t.Fatalf("只有非内置参数集成为“我的”温度计策略，sid 取当时的 version：%+v %v", thermos, err)
	}
	// 旧页面删掉参数集后，对账清掉悬空的身份。
	if err := s.DeleteParams(ctx, custom.Version()); err != nil {
		t.Fatal(err)
	}
	if err := s.SyncStrategyRegistry(ctx); err != nil {
		t.Fatal(err)
	}
	if thermos, _ := s.ThermoStrategies(ctx); len(thermos) != 0 {
		t.Fatalf("悬空的温度计策略：%+v", thermos)
	}
}

func TestStrategyStatCacheKeepsCheckOnlyForSameDataDate(t *testing.T) {
	s, ctx, now := openTemp(t), t.Context(), time.Now()
	if err := s.SaveStrategyCheckStat(ctx, "builtin:ma200", "v1", "2026-12-18", json.RawMessage(`{"status":"pass"}`), now); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveStrategyBacktestStat(ctx, "builtin:ma200", "v1", "2026-12-18", json.RawMessage(`{"available":true}`), now); err != nil {
		t.Fatal(err)
	}
	stats, err := s.StrategyStats(ctx, []string{"builtin:ma200"})
	if err != nil || len(stats["builtin:ma200"]) != 1 || string(stats["builtin:ma200"][0].Check) != `{"status":"pass"}` {
		t.Fatalf("同一数据日期保留体检：%+v %v", stats, err)
	}
	if err := s.SaveStrategyBacktestStat(ctx, "builtin:ma200", "v1", "2026-12-21", json.RawMessage(`{"available":true}`), now); err != nil {
		t.Fatal(err)
	}
	stats, _ = s.StrategyStats(ctx, []string{"builtin:ma200"})
	if st := stats["builtin:ma200"][0]; st.DataTo != "2026-12-21" || string(st.Check) != "null" {
		t.Fatalf("数据日期变了，旧体检作废：%+v", st)
	}
}

// TestStrategyRegistryMigrationIsRepeatable 是 7.2 节“迁移”：在一份带旧数据（1 条自定义策略、1 个开着跟随的账户、1 条待批提案）
// 的库上启动两次，结果一致，旧提案仍能批准（spec_json 一个字节都不改）。
func TestStrategyRegistryMigrationIsRepeatable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, now := t.Context(), time.Now()
	// 旧版本写入的行：spec_json 带多余空格（旧前端或手工导入），没有 spec_version，也没有版本记录。
	legacySpec := `{"target":{"kind":"index","code":"000300","name":"沪深300"},  "buyLogic":"and","buyRules":[{"type":"price_ma","op":"gt","param1":200,"param2":0,"value":0}],"sellLogic":"or","sellRules":[{"type":"price_ma","op":"lt","param1":200,"param2":0,"value":0}],"positionPct":1,"buyStepPct":0,"sellStepPct":0,"cooldownDays":0,"addDropPct":0,"stopLossPct":0,"takeProfitPct":0,"trailingPct":0,"from":"2014-01-01","to":"","split":"","costBps":5,"execLag":1}`
	res, err := s.db.Exec(`INSERT INTO custom_strategy(name,description,spec_json,created_at,updated_at) VALUES('旧策略','',?,?,?)`, legacySpec, ts(now), ts(now))
	if err != nil {
		t.Fatal(err)
	}
	strategyID, _ := res.LastInsertId()
	accountID, err := s.CreateSimAccount(ctx, SimAccount{Name: "跟随账户", Cash: 1e6, Start: "2026-01-05", Params: sim.DefaultParams()}, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetSimFollow(ctx, accountID, strategyID, SimFollowProposal, now); err != nil {
		t.Fatal(err)
	}
	proposal, err := s.SaveSimProposal(ctx, SimProposal{AccountID: accountID, StrategyID: strategyID, SignalDate: "2026-12-18", Plan: json.RawMessage(`{"orders":[]}`), Mode: SimFollowProposal, Status: "pending"}, now)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()

	type snapshot struct {
		specJSON, specVersion, source, origin string
		versions                              int
	}
	key := StrategyKeyCustom + strconv.FormatInt(strategyID, 10)
	var snaps []snapshot
	for range 2 {
		s, err = Open(path)
		if err != nil {
			t.Fatal(err)
		}
		var snap snapshot
		if err := s.db.QueryRow(`SELECT spec_json, spec_version, source, origin_json FROM custom_strategy WHERE id=?`, strategyID).
			Scan(&snap.specJSON, &snap.specVersion, &snap.source, &snap.origin); err != nil {
			t.Fatal(err)
		}
		snap.versions = countVersions(t, s, key)
		snaps = append(snaps, snap)
		s.Close()
	}
	if snaps[0] != snaps[1] {
		t.Fatalf("两次启动结果不一致：%+v", snaps)
	}
	if got := snaps[0]; got.specJSON != legacySpec || got.specVersion == "" || got.source != StrategySourceUser || got.origin != "{}" || got.versions != 1 {
		t.Fatalf("迁移结果：%+v", got)
	}
	var spec backtest.CustomSpec
	_ = json.Unmarshal([]byte(legacySpec), &spec)
	if snaps[0].specVersion != CustomSpecVersion(spec) {
		t.Fatal("spec_version 按规范化后的 spec 计算")
	}
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.SubmitSimProposal(ctx, accountID, proposal.ID, legacySpec, nil, now); err != nil {
		t.Fatalf("旧提案仍能批准：%v", err)
	}
}

func TestWorkspaceRoundTripCarriesStrategyRegistry(t *testing.T) {
	ctx, now := t.Context(), time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	src, dest := openTemp(t), openTemp(t)
	id, err := src.CreateCustomStrategy(ctx, CustomStrategyItem{Name: "AI 均线", Spec: registrySpec(60)}, StrategySourceAI, json.RawMessage(`{"type":"ai","text":"站上 60 日线买入"}`), now)
	if err != nil {
		t.Fatal(err)
	}
	if err := src.SetStrategyHidden(ctx, StrategyKeyCustom+strconv.FormatInt(id, 10), true, now); err != nil {
		t.Fatal(err)
	}
	if err := src.SetStrategyHidden(ctx, "builtin:ma200", true, now); err != nil {
		t.Fatal(err)
	}
	p := engine.CalibratedParams()
	p.CheapBelow = 22
	sid, err := src.CreateThermoStrategy(ctx, "低估再买", p, nil, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := src.SetStrategyHidden(ctx, StrategyKeyThermo+sid, true, now); err != nil {
		t.Fatal(err)
	}
	backup, err := src.ExportWorkspace(ctx, now)
	if err != nil {
		t.Fatal(err)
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
	if _, err := dest.RestoreWorkspace(ctx, decoded, nil, false, preview.Confirm, now); err != nil {
		t.Fatal(err)
	}
	items, err := dest.ListCustomStrategies(ctx)
	if err != nil || len(items) != 1 {
		t.Fatalf("restored strategies: %+v %v", items, err)
	}
	newKey := StrategyKeyCustom + strconv.FormatInt(items[0].ID, 10)
	metas, _ := dest.CustomStrategyMetas(ctx)
	if m := metas[items[0].ID]; m.Source != StrategySourceAI || !strings.Contains(string(m.Origin), "站上 60 日线买入") || m.SpecVersion != CustomSpecVersion(registrySpec(60)) {
		t.Fatalf("来源与来历随备份恢复：%+v", m)
	}
	if n := countVersions(t, dest, newKey); n != 1 {
		t.Fatalf("恢复的策略留第一版：%d", n)
	}
	thermos, err := dest.ThermoStrategies(ctx)
	if err != nil || len(thermos) != 1 || thermos[0].Name != "低估再买" || thermos[0].Params.CheapBelow != 22 {
		t.Fatalf("温度计策略随参数集恢复：%+v %v", thermos, err)
	}
	hidden, _ := dest.HiddenStrategies(ctx)
	if !hidden["builtin:ma200"] || !hidden[newKey] || !hidden[StrategyKeyThermo+thermos[0].SID] {
		t.Fatalf("隐藏状态随备份恢复（用户策略换成新 key）：%v", hidden)
	}

	// 旧备份（没有 v6 新字段）恢复时取默认值。
	old := openTemp(t)
	legacy := `{"schemaVersion":1,"strategies":[{"name":"旧备份策略","description":"","spec":` + mustJSON(registrySpec(30)) + `,"watchEnabled":false}],"rotations":[],"params":[],"portfolios":[],"watchlist":[],"presets":[],"alerts":[],"notes":[]}`
	var legacyBackup WorkspaceBackup
	if err := json.Unmarshal([]byte(legacy), &legacyBackup); err != nil {
		t.Fatal(err)
	}
	pv, err := old.RestoreWorkspace(ctx, legacyBackup, []string{"strategies"}, true, "", now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.RestoreWorkspace(ctx, legacyBackup, []string{"strategies"}, false, pv.Confirm, now); err != nil {
		t.Fatal(err)
	}
	oldItems, _ := old.ListCustomStrategies(ctx)
	oldMetas, _ := old.CustomStrategyMetas(ctx)
	if len(oldItems) != 1 || oldMetas[oldItems[0].ID].Source != StrategySourceUser || string(oldMetas[oldItems[0].ID].Origin) != "{}" || oldMetas[oldItems[0].ID].TrackOnly {
		t.Fatalf("旧备份取默认值：%+v %+v", oldItems, oldMetas)
	}
	if hidden, _ := old.HiddenStrategies(ctx); len(hidden) != 0 {
		t.Fatalf("旧备份不隐藏任何策略：%v", hidden)
	}
}

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

func TestStrategyHoldingsFromTaggedFilledOrders(t *testing.T) {
	s, ctx, now := openTemp(t), t.Context(), time.Now()
	if holdings, err := s.StrategyHoldings(ctx, "cs:1"); err != nil || holdings == nil {
		t.Fatalf("没有名下持仓时返回空数组：%v %v", holdings, err)
	}
	// strategy_key 由 W1a 加列；还没合入时在测试里补上同样的列。
	if err := s.addColumnIfMissing("sim_order", "strategy_key", "TEXT NOT NULL DEFAULT ''"); err != nil {
		t.Fatal(err)
	}
	accountID, err := s.CreateSimAccount(ctx, SimAccount{Name: "策略账户", Cash: 1e6, Start: "2026-01-05", Params: sim.DefaultParams()}, now)
	if err != nil {
		t.Fatal(err)
	}
	insert := func(code, side, status, key string, qty float64) {
		t.Helper()
		if _, err := s.db.Exec(`INSERT INTO sim_order(account_id,code,kind,side,qty,placed_date,source,status,strategy_key,created_at,updated_at)
			VALUES(?,?,?,?,?,?,?,?,?,?,?)`, accountID, code, SecFund, side, qty, "2026-12-01", "strategy", status, key, ts(now), ts(now)); err != nil {
			t.Fatal(err)
		}
	}
	insert("510300", sim.Buy, sim.StatusFilled, "cs:1", 1000)
	insert("510300", sim.Sell, sim.StatusFilled, "cs:1", 400)
	insert("159915", sim.Buy, sim.StatusFilled, "cs:1", 500)
	insert("159915", sim.Sell, sim.StatusFilled, "cs:1", 500)
	insert("588000", sim.Buy, sim.StatusPending, "cs:1", 800)
	insert("511010", sim.Buy, sim.StatusFilled, "", 300)
	insert("518880", sim.Buy, sim.StatusFilled, "cs:2", 100)
	holdings, err := s.StrategyHoldings(ctx, "cs:1")
	if err != nil || len(holdings) != 1 || holdings[0].Code != "510300" || holdings[0].Qty != 600 || holdings[0].AccountName != "策略账户" {
		t.Fatalf("只算带这个标记、已成交、净持有大于 0 的证券：%+v %v", holdings, err)
	}
}
