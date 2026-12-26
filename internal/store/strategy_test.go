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

// v6-W4a：卡片摘要任务把回测摘要和体检一起写入，数据日期前进后两份结果一起换成新日期的，体检不会被置空。
func TestSaveStrategyStatWritesBacktestAndCheckTogether(t *testing.T) {
	s, ctx, now := openTemp(t), t.Context(), time.Now()
	if err := s.SaveStrategyStat(ctx, "cs:1", "v1", "2026-12-18", json.RawMessage(`{"available":true}`), json.RawMessage(`{"status":"caution"}`), now); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveStrategyStat(ctx, "cs:1", "v1", "2026-12-21", json.RawMessage(`{"available":true,"cagr":0.05}`), json.RawMessage(`{"status":"pass"}`), now); err != nil {
		t.Fatal(err)
	}
	stats, err := s.StrategyStats(ctx, []string{"cs:1"})
	if err != nil || len(stats["cs:1"]) != 1 {
		t.Fatalf("stats = %+v %v", stats, err)
	}
	if st := stats["cs:1"][0]; st.DataTo != "2026-12-21" || string(st.Check) != `{"status":"pass"}` || string(st.Backtest) != `{"available":true,"cagr":0.05}` {
		t.Fatalf("数据日期前进后回测与体检一起更新：%+v", st)
	}
	// 体检算不出来时（nil）写 null，不影响回测摘要。
	if err := s.SaveStrategyStat(ctx, "cs:1", "v1", "2026-12-22", json.RawMessage(`{"available":true}`), nil, now); err != nil {
		t.Fatal(err)
	}
	stats, _ = s.StrategyStats(ctx, []string{"cs:1"})
	if st := stats["cs:1"][0]; string(st.Check) != "null" || string(st.Backtest) != `{"available":true}` {
		t.Fatalf("体检留空：%+v", st)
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

// TestDeleteStrategyBlockedWhileItStillManagesSimPositions 覆盖新旧删除入口共用的存储层保护：开着跟随、
// 名下还有持仓（与调仓同口径，含手工卖出后的压缩）、只有待成交的带标记委托，都不能删；清掉后才能删。
func TestDeleteStrategyBlockedWhileItStillManagesSimPositions(t *testing.T) {
	s, ctx, now := openTemp(t), t.Context(), time.Now()
	id, err := s.SaveCustomStrategy(ctx, CustomStrategyItem{Name: "均线", Spec: registrySpec(200)}, now)
	if err != nil {
		t.Fatal(err)
	}
	key := StrategyKeyCustom + strconv.FormatInt(id, 10)
	accountID, err := s.CreateSimAccount(ctx, SimAccount{Name: "策略账户", Cash: 1e6, Start: "2026-01-05", Params: sim.DefaultParams()}, now)
	if err != nil {
		t.Fatal(err)
	}
	insert := func(code, side, status, date, tag string, qty float64) {
		t.Helper()
		if _, err := s.db.Exec(`INSERT INTO sim_order(account_id,code,kind,side,qty,placed_date,source,status,fill_date,fill_price,strategy_key,created_at,updated_at)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`, accountID, code, SecFund, side, qty, date, "strategy", status, date, 4.0, tag, ts(now), ts(now)); err != nil {
			t.Fatal(err)
		}
	}
	inUse := func(want string) {
		t.Helper()
		var e *StrategyInUseError
		if err := s.DeleteCustomStrategy(ctx, id); !errors.As(err, &e) || !strings.Contains(e.Message, want) {
			t.Fatalf("删除应被拦下并说明“%s”：%v", want, err)
		}
	}

	if err := s.SetSimFollow(ctx, accountID, id, SimFollowProposal, now); err != nil {
		t.Fatal(err)
	}
	inUse("「策略账户」正在跟踪这条策略")
	if err := s.SetSimFollow(ctx, accountID, 0, SimFollowOff, now); err != nil {
		t.Fatal(err)
	}

	insert("510300", sim.Buy, sim.StatusFilled, "2026-12-01", key, 1000)
	insert("510300", sim.Sell, sim.StatusFilled, "2026-12-02", key, 400)
	insert("510300", sim.Sell, sim.StatusFilled, "2026-12-03", "", 300) // 手工卖出：名下按比例压缩到当前持仓
	insert("159915", sim.Buy, sim.StatusFilled, "2026-12-01", key, 500)
	insert("159915", sim.Sell, sim.StatusFilled, "2026-12-02", key, 500)
	owned, err := s.StrategyOwnedHoldings(ctx, key)
	if err != nil || len(owned) != 1 || owned[0].Code != "510300" || owned[0].Qty != 300 || owned[0].AccountName != "策略账户" {
		t.Fatalf("名下持仓与 sim.StrategyHoldings 同口径：%+v %v", owned, err)
	}
	inUse("还管着 1 只持仓（510300）")

	insert("510300", sim.Sell, sim.StatusFilled, "2026-12-04", key, 300)
	insert("588000", sim.Buy, sim.StatusPending, "2026-12-05", key, 800)
	if owned, _ := s.StrategyOwnedHoldings(ctx, key); len(owned) != 0 {
		t.Fatalf("卖光后名下没有持仓：%+v", owned)
	}
	inUse("还有 1 笔待成交的委托（588000）")

	if _, err := s.db.Exec(`UPDATE sim_order SET status='canceled' WHERE status='pending'`); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteCustomStrategy(ctx, id); err != nil {
		t.Fatalf("什么都不管了才能删：%v", err)
	}
	if err := s.DeleteCustomStrategy(ctx, id); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("删除不存在的策略：%v", err)
	}
}

// TestDeleteMultiFactorBlockedSoIDIsNotReused：多因子方案的 id 会复用。名下还有持仓的方案删除被拦下，
// 新方案拿不到它的 id，也就不会把旧方案的持仓认成自己的。
func TestDeleteMultiFactorBlockedSoIDIsNotReused(t *testing.T) {
	s, ctx, now := openTemp(t), t.Context(), time.Now()
	spec := backtest.MultiFactorSpec{From: "2020-01-01", Weights: map[string]float64{"value": 1}, Rebalance: "monthly", TopN: 10, Weighting: "equal"}
	saved, err := s.SaveMultiFactorStrategy(ctx, MultiFactorStrategy{Name: "价值", Spec: spec}, now)
	if err != nil {
		t.Fatal(err)
	}
	key := StrategyKeyMF + strconv.FormatInt(saved.ID, 10)
	accountID, err := s.CreateSimAccount(ctx, SimAccount{Name: "多因子账户", Cash: 1e6, Start: "2026-01-05", Params: sim.DefaultParams()}, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO sim_order(account_id,code,kind,side,qty,placed_date,source,status,fill_date,fill_price,strategy_key,created_at,updated_at)
		VALUES(?,'600000','stock','buy',1000,'2026-12-01','multifactor','filled','2026-12-01',10,?,?,?)`, accountID, key, ts(now), ts(now)); err != nil {
		t.Fatal(err)
	}
	var e *StrategyInUseError
	if err := s.DeleteMultiFactorStrategy(ctx, saved.ID); !errors.As(err, &e) || !strings.Contains(e.Message, "「多因子账户」还管着 1 只持仓") {
		t.Fatalf("名下有持仓的方案不能删：%v", err)
	}
	next, err := s.SaveMultiFactorStrategy(ctx, MultiFactorStrategy{Name: "新方案", Spec: spec}, now)
	if err != nil || next.ID == saved.ID {
		t.Fatalf("新方案不能拿到旧方案的 id：%d vs %d (%v)", next.ID, saved.ID, err)
	}
	if owned, _ := s.StrategyOwnedHoldings(ctx, StrategyKeyMF+strconv.FormatInt(next.ID, 10)); len(owned) != 0 {
		t.Fatalf("新方案名下没有持仓：%+v", owned)
	}
	if err := s.DeleteMultiFactorStrategy(ctx, next.ID); err != nil {
		t.Fatalf("什么都不管的方案可以删：%v", err)
	}
}

// TestSyncStrategyRegistryIfChangedSkipsWhenSourcesUnchanged：读接口的对账在源表没变时不写库，源表一变就补齐。
func TestSyncStrategyRegistryIfChangedSkipsWhenSourcesUnchanged(t *testing.T) {
	s, ctx, now := openTemp(t), t.Context(), time.Now()
	if err := s.SyncStrategyRegistryIfChanged(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.SetStrategyHidden(ctx, "cs:999", true, now); err != nil { // 孤儿隐藏状态：只有真正对账时才会被清掉
		t.Fatal(err)
	}
	if err := s.SyncStrategyRegistryIfChanged(ctx); err != nil {
		t.Fatal(err)
	}
	if hidden, _ := s.HiddenStrategies(ctx); !hidden["cs:999"] {
		t.Fatal("源表没变时应跳过对账")
	}
	custom := engine.CalibratedParams()
	custom.ExpensiveAbove = 85
	if err := s.SaveParams(ctx, "旧页面新存的参数", custom, false, now); err != nil {
		t.Fatal(err)
	}
	if err := s.SyncStrategyRegistryIfChanged(ctx); err != nil {
		t.Fatal(err)
	}
	if hidden, _ := s.HiddenStrategies(ctx); hidden["cs:999"] {
		t.Fatal("源表变了应执行对账并清掉孤儿状态")
	}
	if thermos, _ := s.ThermoStrategies(ctx); len(thermos) != 1 || thermos[0].SID != custom.Version() {
		t.Fatalf("旧页面新存的参数集被认成温度计策略：%+v", thermos)
	}
}

func TestStrategyStatsExcludeOldCalculation(t *testing.T) {
	for _, prefix := range []string{"", "execution-v2:", "v2:"} {
		t.Run(prefix+"v1", func(t *testing.T) {
			s, ctx := openTemp(t), t.Context()
			const key = "cs:1"
			if _, err := s.db.ExecContext(ctx, `INSERT INTO strategy_stat(key,spec_version,data_to,backtest_json,check_json,computed_at)
				VALUES('cs:1',?,'2026-12-18','{"available":true}','{"status":"pass"}','2026-12-18')`, prefix+"v1"); err != nil {
				t.Fatal(err)
			}
			if stats, err := s.StrategyStats(ctx, []string{key}); err != nil || len(stats[key]) != 0 {
				t.Fatalf("旧口径不应参与展示或自动模拟判断: %+v %v", stats, err)
			}
			current, err := s.CurrentStrategyStats(ctx, map[string]string{key: "v1"})
			if st := current[key]; err != nil || !st.Outdated || len(st.Backtest) != 0 || len(st.Check) != 0 {
				t.Fatalf("旧缓存只能提示重算: %+v %v", current, err)
			}
			if err := s.SaveStrategyBacktestStat(ctx, key, "v1", "2026-12-18", json.RawMessage(`{"available":true}`), time.Now()); err != nil {
				t.Fatal(err)
			}
			stats, err := s.StrategyStats(ctx, []string{key})
			if err != nil || len(stats[key]) != 1 || stats[key][0].SpecVersion != "v1" || string(stats[key][0].Check) != "null" {
				t.Fatalf("只刷新摘要不能复用旧体检: %+v %v", stats, err)
			}
			current, err = s.CurrentStrategyStats(ctx, map[string]string{key: "v1"})
			if st := current[key]; err != nil || st.Outdated || string(st.Backtest) != `{"available":true}` || string(st.Check) != "null" {
				t.Fatalf("新摘要应覆盖重算提示: %+v %v", current, err)
			}
		})
	}
}

func TestBuiltinStatVersionUpgrade(t *testing.T) {
	s, ctx := openTemp(t), t.Context()
	const key = "builtin:rsi-dip"
	versions := map[string]string{key: "next"}
	// 即使计算前缀已更新，旧模板参数的成绩也只能提示重算。
	for _, version := range []string{"same", "v2:same", "execution-v2:same", strategyStatPrefix + "same"} {
		if _, err := s.db.ExecContext(ctx, `INSERT INTO strategy_stat(key,spec_version,data_to,backtest_json,check_json,computed_at) VALUES(?,?,'2026-12-18','{"available":true}','{"status":"pass"}','2026-12-18')`, key, version); err != nil {
			t.Fatal(err)
		}
		stats, err := s.CurrentStrategyStats(ctx, versions)
		if st := stats[key]; err != nil || !st.Outdated || len(st.Check) > 0 || len(st.Backtest) > 0 {
			t.Errorf("旧参数 %s 仅用于提示重算，得到 %+v %v", version, st, err)
		}
	}
	if err := s.SaveStrategyStat(ctx, key, "next", "2026-12-18", json.RawMessage(`{"available":true}`), json.RawMessage(`{"status":"fail"}`), time.Now()); err != nil {
		t.Fatal(err)
	}
	stats, err := s.CurrentStrategyStats(ctx, versions)
	if st := stats[key]; err != nil || st.Outdated || st.SpecVersion != "next" || string(st.Check) != `{"status":"fail"}` {
		t.Fatalf("应优先使用当前口径下的新参数成绩：%+v %v", st, err)
	}
}

func TestMultiFactorTotalReturnStatVersion(t *testing.T) {
	s, ctx := openTemp(t), t.Context()
	for _, key := range []string{"mf:1", "cs:1"} {
		if _, err := s.db.ExecContext(ctx, `INSERT INTO strategy_stat(key,spec_version,data_to,backtest_json,check_json,computed_at) VALUES(?,?,'2026-12-18','{"available":true}','{"status":"pass"}','2026-12-18')`, key, strategyStatPrefix+"same"); err != nil {
			t.Fatal(err)
		}
	}
	stats, err := s.CurrentStrategyStats(ctx, map[string]string{"mf:1": "same", "cs:1": "same"})
	if err != nil || !stats["mf:1"].Outdated || len(stats["mf:1"].Check) > 0 || stats["cs:1"].Outdated || len(stats["cs:1"].Check) == 0 {
		t.Fatal(stats, err)
	}
}

func TestMultiFactorLegacySample(t *testing.T) {
	s, ctx := openTemp(t), t.Context()
	version, err := s.MultiFactorDataVersion(ctx)
	if err != nil {
		t.Fatal(err)
	}
	const key = "mf:1"
	for _, tc := range []struct {
		fields string
		hide   bool
	}{
		{`"available":true`, true},
		{`"available":true,"eligiblePeriods":12`, false},
		{`"available":false`, false},
	} {
		bt := json.RawMessage(`{"dataVersion":"` + version + `",` + tc.fields + `}`)
		check := json.RawMessage(`{"status":"pass","sampleDays":250,"eligiblePeriods":12,"dataVersion":"` + version + `"}`)
		if err := s.SaveStrategyStat(ctx, key, "same", "2026-12-18", bt, check, time.Now()); err != nil {
			t.Fatal(err)
		}
		stats, err := s.CurrentStrategyStats(ctx, map[string]string{key: "same"})
		if st := stats[key]; err != nil || (string(st.Backtest) == "null") != tc.hide || st.Stale != tc.hide || st.CheckStale || string(st.Check) != string(check) {
			t.Fatalf("仅缺少有效期数的成绩需要重算 %s: %+v %v", tc.fields, st, err)
		}
	}
}

func TestStrategyStatOldIndexBenchmark(t *testing.T) {
	s, ctx := openTemp(t), t.Context()
	check := json.RawMessage(`{"status":"pass"}`)
	for _, tc := range []struct {
		summary string
		hidden  bool
	}{
		{`{"benchmark":"000300","benchCagr":0}`, true},
		{`{"benchmark":"global:NDX","indexRows":{"global:NDX":0},"benchCagr":0}`, false},
		{`{"benchmark":"标的买入持有","benchCagr":0}`, false},
	} {
		if err := s.SaveStrategyStat(ctx, "cs:1", "v1", "2026-12-25", json.RawMessage(tc.summary), check, time.Now()); err != nil {
			t.Fatal(err)
		}
		stats, err := s.StrategyStats(ctx, []string{"cs:1"})
		if err != nil || len(stats["cs:1"]) != 1 {
			t.Fatal(err)
		}
		got := stats["cs:1"][0]
		if (string(got.Backtest) == "null") != tc.hidden || string(got.Check) != string(check) {
			t.Errorf("backtest=%s check=%s", got.Backtest, got.Check)
		}
	}
}
