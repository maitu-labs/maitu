package web

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"market-thermometer/internal/sim"
	"market-thermometer/internal/store"
	"market-thermometer/internal/strategy/registry"
)

type strategyListResponse struct {
	Items       []registry.Strategy `json:"items"`
	HiddenCount int                 `json:"hiddenCount"`
}

func strategyRequester(t *testing.T, h http.Handler) func(method, path, body string, want int) []byte {
	cookies := testAdminCookies(t, h)
	return func(method, path, body string, want int) []byte {
		t.Helper()
		w := do(h, method, path, body, cookies, "http://mt.local")
		if w.Code != want {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
		}
		return w.Body.Bytes()
	}
}

func listStrategiesFor(t *testing.T, req func(string, string, string, int) []byte, query string) strategyListResponse {
	t.Helper()
	var out strategyListResponse
	if err := json.Unmarshal(req("GET", "/api/strategies"+query, "", 200), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func findStrategyItem(items []registry.Strategy, key string) *registry.Strategy {
	for i := range items {
		if items[i].Key == key {
			return &items[i]
		}
	}
	return nil
}

func TestStrategiesListBuiltinsWithNullSummaries(t *testing.T) {
	h := newTestServer(t)
	req := strategyRequester(t, h)
	raw := req("GET", "/api/strategies", "", 200)
	list := listStrategiesFor(t, req, "")
	if len(list.Items) < 13 {
		t.Fatalf("内置目录 13 条：%d", len(list.Items))
	}
	want := []string{"builtin:thermo-valuation", "builtin:thermo-layered", "builtin:thermo-signal", "builtin:ma200"}
	for i, key := range want {
		if list.Items[i].Key != key || list.Items[i].Source != registry.SourceBuiltin || list.Items[i].Editable {
			t.Fatalf("内置策略按固定顺序、只读：%d %+v", i, list.Items[i])
		}
	}
	ma := findStrategyItem(list.Items, "builtin:ma200")
	if ma.Kind != registry.KindRule || ma.Formula != "close > SMA(close, 200) → 1，否则 0" || ma.Target == nil || ma.Target.Name != "沪深300" ||
		ma.Summary == "" || ma.Execution != "下一交易日收盘成交 · 单边万 5" || ma.SpecVersion == "" {
		t.Fatalf("builtin:ma200：%+v", ma)
	}
	if ma.Backtest != nil || ma.Bindings == nil || len(ma.Bindings) != 0 || ma.Uses == nil {
		t.Fatalf("摘要没算出来为 null；bindings、uses 为空数组：%+v", ma)
	}
	// 列表不同步跑回测：backtest、check、live 是 null，不是 0。
	if !strings.Contains(string(raw), `"backtest":null`) || !strings.Contains(string(raw), `"live":null`) || !strings.Contains(string(raw), `"check":null`) {
		t.Fatalf("null 摘要：%.400s", raw)
	}
	dip := findStrategyItem(list.Items, "builtin:phased-dip")
	if dip == nil || dip.Name != "越跌越买 · 分批建仓" || len(dip.Uses) != 1 || !strings.Contains(dip.SpecVersion, "-") {
		t.Fatalf("用到大盘温度的规则：%+v", dip)
	}
	valuation := findStrategyItem(list.Items, "builtin:thermo-valuation")
	if !valuation.Homeable || valuation.Kind != registry.KindThermo || valuation.KindLabel != "大盘择时" {
		t.Fatalf("估值档持仓：%+v", valuation)
	}
	var one registry.Strategy
	if err := json.Unmarshal(req("GET", "/api/strategies/builtin:ma200", "", 200), &one); err != nil || len(one.Spec) == 0 || !strings.Contains(string(one.Spec), `"price_ma"`) {
		t.Fatalf("单条含完整 spec：%+v %v", one, err)
	}
	req("GET", "/api/strategies/builtin:nope", "", 404)
	req("GET", "/api/strategies/cs:999", "", 404)
	req("GET", "/api/strategies/bad-key", "", 404)

	// v6-W7：旧接口的模板字段删掉了（内置策略只在 /api/strategies），其余字段照旧。
	var legacy map[string]json.RawMessage
	if err := json.Unmarshal(req("GET", "/api/custom-strategies", "", 200), &legacy); err != nil {
		t.Fatal(err)
	}
	if _, ok := legacy["templates"]; ok {
		t.Fatal("templates 字段应已删除")
	}
	for _, key := range []string{"items", "plugins", "indices"} {
		if _, ok := legacy[key]; !ok {
			t.Fatalf("旧接口缺 %s", key)
		}
	}
}

func TestStrategyBuiltinsAreReadOnly(t *testing.T) {
	h := newTestServer(t)
	req := strategyRequester(t, h)
	req("PUT", "/api/strategies/builtin:ma200", `{"name":"改名"}`, 403)
	req("DELETE", "/api/strategies/builtin:ma200", "", 403)
	req("POST", "/api/strategies/builtin:thermo-signal/copy", "", 403)
	req("POST", "/api/strategies/builtin:thermo-signal/activate", "", 403)
	req("POST", "/api/strategies/builtin:ma200/activate", "", 400)
}

// TestStrategyCopyEditCompareHideFlow 走一遍验收串：列表 → 复制 builtin:ma200 → 改成 120 → 保存 → compare 两条 → 隐藏内置 → 列表里没有它。
func TestStrategyCopyEditCompareHideFlow(t *testing.T) {
	h := newTestServer(t)
	req := strategyRequester(t, h)
	var copied struct {
		Key      string            `json:"key"`
		Strategy registry.Strategy `json:"strategy"`
	}
	if err := json.Unmarshal(req("POST", "/api/strategies/builtin:ma200/copy", "", 201), &copied); err != nil {
		t.Fatal(err)
	}
	s := copied.Strategy
	if !strings.HasPrefix(copied.Key, "cs:") || s.Source != registry.SourceUser || !s.Editable || s.Name != "200 日均线择时（副本）" ||
		s.Origin == nil || s.Origin.Type != "copy" || s.Origin.From != "builtin:ma200" || s.Formula != "" {
		t.Fatalf("副本：%+v", copied)
	}
	var spec map[string]any
	if err := json.Unmarshal(s.Spec, &spec); err != nil {
		t.Fatal(err)
	}
	edited := strings.ReplaceAll(string(s.Spec), `"param1":200`, `"param1":120`)
	var updated struct {
		Strategy registry.Strategy `json:"strategy"`
	}
	body := `{"name":"120 日均线择时","spec":` + edited + `,"note":"改成 120"}`
	if err := json.Unmarshal(req("PUT", "/api/strategies/"+copied.Key, body, 200), &updated); err != nil {
		t.Fatal(err)
	}
	if updated.Strategy.Name != "120 日均线择时" || !strings.Contains(updated.Strategy.Summary, "120 日均线") || updated.Strategy.SpecVersion == s.SpecVersion {
		t.Fatalf("改成 120：%+v", updated.Strategy)
	}
	var versions struct {
		Versions []struct {
			SpecVersion string `json:"specVersion"`
			Current     bool   `json:"current"`
			Note        string `json:"note"`
		} `json:"versions"`
	}
	if err := json.Unmarshal(req("GET", "/api/strategies/"+copied.Key+"/versions", "", 200), &versions); err != nil {
		t.Fatal(err)
	}
	if len(versions.Versions) != 2 || versions.Versions[0].Current || !versions.Versions[1].Current || versions.Versions[1].Note != "改成 120" {
		t.Fatalf("版本：%+v", versions)
	}
	// compare：没有行情时每条单独报原因，接口本身不失败。
	var cmp struct {
		Series []registry.CompareSeries `json:"series"`
	}
	if err := json.Unmarshal(req("POST", "/api/strategies/compare", `{"keys":["builtin:ma200","`+copied.Key+`"]}`, 200), &cmp); err != nil {
		t.Fatal(err)
	}
	if len(cmp.Series) != 2 || cmp.Series[0].Key != "builtin:ma200" || cmp.Series[1].Error == "" {
		t.Fatalf("compare：%+v", cmp)
	}
	req("POST", "/api/strategies/compare", `{"keys":[]}`, 400)
	req("POST", "/api/strategies/compare", `{"keys":["builtin:ma200","builtin:ma200"]}`, 400)
	req("POST", "/api/strategies/compare", `{"keys":["cs:99999"]}`, 400)
	req("POST", "/api/strategies/compare", `{"keys":["builtin:ma200"],"benchmark":"nope"}`, 400)

	req("PATCH", "/api/strategies/builtin:ma200/pref", `{"hidden":true}`, 200)
	list := listStrategiesFor(t, req, "")
	if findStrategyItem(list.Items, "builtin:ma200") != nil || list.HiddenCount != 1 || findStrategyItem(list.Items, copied.Key) == nil {
		t.Fatalf("隐藏后列表里没有它：%d hidden", list.HiddenCount)
	}
	all := listStrategiesFor(t, req, "?hidden=1")
	if it := findStrategyItem(all.Items, "builtin:ma200"); it == nil || !it.Hidden {
		t.Fatal("hidden=1 时返回已隐藏的策略并标记")
	}
	req("PATCH", "/api/strategies/builtin:ma200/pref", `{"hidden":false}`, 200)
	if findStrategyItem(listStrategiesFor(t, req, "").Items, "builtin:ma200") == nil {
		t.Fatal("取消隐藏后恢复")
	}
	req("PATCH", "/api/strategies/builtin:ma200/pref", `{}`, 400)
	req("DELETE", "/api/strategies/"+copied.Key, "", 200)
	req("GET", "/api/strategies/"+copied.Key, "", 404)
}

func TestStrategyCreateValidatesByKindAndSource(t *testing.T) {
	h := newTestServer(t)
	req := strategyRequester(t, h)
	rule := `{"target":{"kind":"index","code":"000300"},"buyRules":[{"type":"price_ma","op":"gt","param1":60}],"sellRules":[{"type":"price_ma","op":"lt","param1":60}]}`
	req("POST", "/api/strategies", `{"kind":"rule","name":"站上 60 日线","spec":`+rule+`,"origin":{"type":"ai","text":"站上 60 日线买"}}`, 201)
	req("POST", "/api/strategies", `{"kind":"rule","name":"插件","spec":{"plugin":"demo"},"origin":{"type":"ai"}}`, 400)
	req("POST", "/api/strategies", `{"kind":"rule","name":"加密","spec":{"target":{"kind":"crypto","code":"BTC-USDT"},"buyRules":[{"type":"rsi","op":"lt","param1":14,"value":30}],"sellRules":[{"type":"rsi","op":"gt","param1":14,"value":70}]},"origin":{"type":"ai"}}`, 400)
	req("POST", "/api/strategies", `{"kind":"multifactor","name":"AI 多因子","spec":{"weights":{"value":1}},"origin":{"type":"ai"}}`, 400)
	req("POST", "/api/strategies", `{"kind":"rule","name":"轮动装进规则","spec":{"rotation":{"universe":["510300","159915"],"lookback":20,"factor":"roc","frequency":"weekly","top":1,"weighting":"equal","filter":"none"}}}`, 400)
	req("POST", "/api/strategies", `{"kind":"rule","name":"","spec":`+rule+`}`, 400)
	req("POST", "/api/strategies", `{"kind":"script","name":"x","spec":{}}`, 400)
	req("POST", "/api/strategies", `{"kind":"rule","name":"x","spec":`+rule+`,"origin":{"type":"hack"}}`, 400)
	req("POST", "/api/strategies", `{"kind":"rotation","name":"两只轮动","spec":{"universe":["510300","159915"],"lookback":20,"factor":"roc","frequency":"weekly","top":1,"weighting":"equal","filter":"none"}}`, 201)
	var thermo struct {
		Key      string            `json:"key"`
		Strategy registry.Strategy `json:"strategy"`
	}
	if err := json.Unmarshal(req("POST", "/api/strategies", `{"kind":"thermo","name":"便宜线 25","spec":{"cheapBelow":25}}`, 201), &thermo); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(thermo.Key, "thermo:") || thermo.Strategy.Home || !thermo.Strategy.Homeable || !strings.Contains(thermo.Strategy.Summary, "≤ 25") {
		t.Fatalf("温度计策略：%+v", thermo)
	}
	list := listStrategiesFor(t, req, "")
	var ai, rotation int
	for _, it := range list.Items {
		if it.Source == registry.SourceAI {
			ai++
		}
		if it.Kind == registry.KindRotation && it.Source == registry.SourceUser {
			rotation++
		}
	}
	if ai != 1 || rotation != 1 {
		t.Fatalf("AI 来源 %d 条、用户轮动 %d 条", ai, rotation)
	}
	// AI 策略的副本仍标为 AI（不能靠复制绕过 AI 策略的限制）。
	for _, it := range list.Items {
		if it.Source == registry.SourceAI {
			var copied struct {
				Strategy registry.Strategy `json:"strategy"`
			}
			if err := json.Unmarshal(req("POST", "/api/strategies/"+it.Key+"/copy", `{"name":"AI 副本"}`, 201), &copied); err != nil || copied.Strategy.Source != registry.SourceAI || copied.Strategy.Origin.From != it.Key {
				t.Fatalf("AI 副本：%+v %v", copied.Strategy, err)
			}
		}
	}
}

func TestStrategyDeleteAndActivateGuards(t *testing.T) {
	h, st := newTestServerStore(t)
	req := strategyRequester(t, h)
	ctx, now := t.Context(), time.Now()
	var copied struct {
		Key string `json:"key"`
	}
	if err := json.Unmarshal(req("POST", "/api/strategies/builtin:dual-ma/copy", "", 201), &copied); err != nil {
		t.Fatal(err)
	}
	id := strings.TrimPrefix(copied.Key, "cs:")
	accountID, err := st.CreateSimAccount(ctx, store.SimAccount{Name: "跟随账户", Cash: 1e6, Start: "2026-01-05", Params: sim.DefaultParams()}, now)
	if err != nil {
		t.Fatal(err)
	}
	var strategyID int64
	if err := json.Unmarshal([]byte(id), &strategyID); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSimFollow(ctx, accountID, strategyID, store.SimFollowProposal, now); err != nil {
		t.Fatal(err)
	}
	var one registry.Strategy
	if err := json.Unmarshal(req("GET", "/api/strategies/"+copied.Key, "", 200), &one); err != nil || len(one.Bindings) != 1 || one.Bindings[0].AccountName != "跟随账户" {
		t.Fatalf("绑定摘要：%+v %v", one.Bindings, err)
	}
	if body := req("DELETE", "/api/strategies/"+copied.Key, "", 409); !strings.Contains(string(body), "跟随账户") {
		t.Fatalf("有模拟盘绑定时 409 并说明：%s", body)
	}
	// 旧接口也受同样的保护（W6 上线前它是界面上唯一的删除入口）。
	if body := req("DELETE", "/api/custom-strategies/"+id, "", 409); !strings.Contains(string(body), "「跟随账户」正在跟踪这条策略") {
		t.Fatalf("旧接口删除跟随中的策略：%s", body)
	}

	// 多因子方案：只有一笔待成交的带标记买单，新旧两个删除入口都返回 409。
	var mf struct {
		Key string `json:"key"`
	}
	if err := json.Unmarshal(req("POST", "/api/strategies", `{"kind":"multifactor","name":"价值十只","spec":{"from":"2020-01-01","weights":{"value":50},"rebalance":"monthly","topN":10,"weighting":"equal"}}`, 201), &mf); err != nil {
		t.Fatal(err)
	}
	if _, err := st.InsertSimOrders(ctx, accountID, []sim.Order{{Code: "600000", Kind: "stock", Side: sim.Buy, Qty: 100, PlacedDate: "2026-12-18", Source: "multifactor", StrategyKey: mf.Key}}, now); err != nil {
		t.Fatal(err)
	}
	mfID := strings.TrimPrefix(mf.Key, "mf:")
	if body := req("DELETE", "/api/multifactor/strategies/"+mfID, "", 409); !strings.Contains(string(body), "待成交") {
		t.Fatalf("旧接口删除有待成交委托的多因子方案：%s", body)
	}
	if body := req("DELETE", "/api/strategies/"+mf.Key, "", 409); !strings.Contains(string(body), "待成交") {
		t.Fatalf("新接口删除有待成交委托的多因子方案：%s", body)
	}

	var impacts struct {
		Activated bool `json:"activated"`
		Impacts   []struct {
			ID    string   `json:"id"`
			Text  string   `json:"text"`
			Items []string `json:"items"`
		} `json:"impacts"`
	}
	if err := json.Unmarshal(req("POST", "/api/strategies/builtin:thermo-layered/activate", `{}`, 200), &impacts); err != nil {
		t.Fatal(err)
	}
	if impacts.Activated || len(impacts.Impacts) != 5 || impacts.Impacts[3].ID != "strategies" || !strings.Contains(impacts.Impacts[3].Text, "有 2 条策略用到大盘温度") ||
		strings.Join(impacts.Impacts[3].Items, "、") != "越跌越买 · 分批建仓、大盘温度 + 估值双击择时" {
		t.Fatalf("不带 confirm 只返回影响清单：%+v", impacts)
	}

	// 首页在用的温度计策略不能删除。
	var thermo struct {
		Key string `json:"key"`
	}
	if err := json.Unmarshal(req("POST", "/api/strategies", `{"kind":"thermo","name":"首页在用","spec":{"cheapBelow":27}}`, 201), &thermo); err != nil {
		t.Fatal(err)
	}
	thermos, err := st.ThermoStrategies(ctx)
	if err != nil || len(thermos) != 1 {
		t.Fatalf("thermos: %+v %v", thermos, err)
	}
	if err := st.SaveParams(ctx, "首页在用", thermos[0].Params, true, now); err != nil {
		t.Fatal(err)
	}
	req("DELETE", "/api/strategies/"+thermo.Key, "", 409)
}

func TestBuiltinNextCloseRecomputesStats(t *testing.T) {
	srv, st := newToolServer(t)
	ctx := t.Context()
	seedIndexBars(t, st, "000300")
	const key = "builtin:dual-ma"
	b, _ := registry.LookupBuiltin(key)
	old := *b.Custom
	old.ExecLag = 0
	if _, err := st.SaveCustomStrategy(ctx, store.CustomStrategyItem{Name: "此前复制的双均线", Spec: old}, time.Now()); err != nil {
		t.Fatal(err)
	}
	date, err := st.StrategyDataDate(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveStrategyStat(ctx, key, store.CustomSpecVersion(old), date, json.RawMessage(`{"available":true}`), json.RawMessage(`{"old":true}`), time.Now()); err != nil {
		t.Fatal(err)
	}
	it, _, _, err := srv.findStrategy(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srv.attachStrategyStats(ctx, []*resolvedStrategy{it}, true); err != nil {
		t.Fatal(err)
	}
	if !it.env.Pending || it.env.Backtest != nil || len(it.env.Check) != 0 {
		t.Fatalf("旧版摘要和体检必须隐藏，新版自动排队：%+v", it.env)
	}
	q := srv.strategyStatQueue()
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		q.mu.Lock()
		busy := q.running
		q.mu.Unlock()
		if !busy {
			break
		}
	}
	it, _, _, err = srv.findStrategy(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srv.attachStrategyStats(ctx, []*resolvedStrategy{it}, false); err != nil {
		t.Fatal(err)
	}
	if it.env.Backtest == nil || !it.env.Backtest.Available || len(it.env.Check) == 0 || strings.Contains(string(it.env.Check), `"old":true`) {
		t.Fatalf("新版回测及体检未自动算出：%+v %s", it.env.Backtest, it.env.Check)
	}
	copies, err := st.ListCustomStrategies(ctx)
	if err != nil || len(copies) != 1 || store.CustomSpecVersion(copies[0].Spec) != store.CustomSpecVersion(old) {
		t.Fatalf("已有副本应原样保留：%+v %v", copies, err)
	}
}

func TestBuiltinNextClosePendingNote(t *testing.T) {
	srv, st := newToolServer(t)
	ctx := t.Context()
	all, env, err := srv.loadStrategies(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var changed []*resolvedStrategy
	for _, it := range all {
		if it.builtin == nil || it.env.Kind != registry.KindRule || it.env.Key == "builtin:ma200" {
			continue
		}
		old := *it.builtin.Custom
		old.ExecLag = 0
		oldVersion := registry.SpecVersion(it.env.Kind, store.CustomSpecVersion(old), it.env.Uses, env.homeVersion)
		if it.env.SpecVersion == oldVersion || it.env.Homeable || it.env.Home {
			t.Fatalf("模板版本或首页归属错误：%s", it.env.Key)
		}
		if err := st.SaveStrategyStat(ctx, it.env.Key, oldVersion, "2026-12-18", json.RawMessage(`{"available":true,"cagr":0.42}`), json.RawMessage(`{"status":"pass"}`), time.Now()); err != nil {
			t.Fatal(err)
		}
		changed = append(changed, it)
	}
	if len(changed) != 6 {
		t.Fatalf("应有六条变更的模板，实际 %d", len(changed))
	}
	// 固定在入队后、计算完成前，检查接口给策略卡的状态。
	q := srv.strategyStatQueue()
	q.running = true
	if _, err := srv.attachStrategyStats(ctx, changed, true); err != nil {
		t.Fatal(err)
	}
	if len(q.pending) != len(changed) {
		t.Fatalf("模板未全部排队：%+v", q.pending)
	}
	for _, it := range changed {
		e := it.env
		if !e.Pending || e.PendingNote != "规则更新，正在重算" || e.Backtest != nil || len(e.Check) > 0 {
			t.Errorf("%s 等待重算时不应显示旧结论：pending=%v note=%q backtest=%+v check=%s", e.Key, e.Pending, e.PendingNote, e.Backtest, e.Check)
		}
	}
}

func TestThermoSummaryCacheUpgrade(t *testing.T) {
	srv, st := newToolServer(t)
	ctx := t.Context()
	date, err := st.StrategyDataDate(ctx)
	if err != nil {
		t.Fatal(err)
	}
	q := srv.strategyStatQueue()
	q.running = true // 固定在入队后，确认只重算缺基准回撤的有效摘要。
	for _, tc := range []struct {
		key, raw string
		stale    bool
	}{
		{"builtin:thermo-layered", `{"available":true,"maxDD":-0.2}`, true},
		{"builtin:thermo-valuation", `{"available":true,"benchMaxDD":0}`, false},
		{"builtin:thermo-signal", `{"available":false,"reason":"样本不足"}`, false},
		{"builtin:dual-ma", `{"available":true}`, false},
	} {
		it, _, _, err := srv.findStrategy(ctx, tc.key)
		if err != nil {
			t.Fatal(err)
		}
		if err := st.SaveStrategyBacktestStat(ctx, tc.key, it.env.SpecVersion, date, json.RawMessage(tc.raw), time.Now()); err != nil {
			t.Fatal(err)
		}
		if _, err := srv.attachStrategyStats(ctx, []*resolvedStrategy{it}, true); err != nil {
			t.Fatal(err)
		}
		e := it.env
		if e.Pending != tc.stale || (e.Backtest == nil) != tc.stale || tc.stale && !strings.Contains(e.PendingNote, "正在重算") {
			t.Errorf("%s pending=%v note=%q backtest=%+v", tc.key, e.Pending, e.PendingNote, e.Backtest)
		}
	}
	if len(q.pending) != 1 {
		t.Errorf("排队任务：%v", q.pending)
	}
}
