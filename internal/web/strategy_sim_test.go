package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"market-thermometer/internal/backtest"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/engine"
	"market-thermometer/internal/job"
	"market-thermometer/internal/sim"
	"market-thermometer/internal/store"
)

func TestStrategySimPreviewThenConfirmedOrders(t *testing.T) {
	h, st := newTestServerStore(t)
	cookies := testAdminCookies(t, h)
	now := time.Now()
	var bars []ds.StockBar
	var benchmark []ds.Point
	for i := range 20 {
		date := time.Date(2026, 1, i+1, 0, 0, 0, 0, time.UTC).Format(time.DateOnly)
		bars = append(bars, ds.StockBar{Date: date, Close: 10 + float64(i)/10, Mult: 1})
		benchmark = append(benchmark, ds.Point{Date: date, Value: 4000 + float64(i)})
	}
	if err := st.SaveStockBars(t.Context(), "mock", map[string][]ds.StockBar{"600519": bars}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertPoints(t.Context(), ds.CNHS300Close, "csindex", benchmark, now); err != nil {
		t.Fatal(err)
	}
	id, err := st.CreateSimAccount(t.Context(), store.SimAccount{Name: "策略模拟盘", Cash: 100000, Start: "2026-01-01", Params: sim.DefaultParams()}, now)
	if err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/api/sim/accounts/%d/from-strategy", id)
	body := `{"spec":` + testStrategySpec
	request := func(payload string) (int, []byte) {
		r := do(h, "POST", path, payload, cookies, "http://mt.local")
		return r.Code, r.Body.Bytes()
	}
	code, raw := request(body + `}`)
	var preview struct {
		Plan    job.RebalancePlan `json:"plan"`
		Confirm string            `json:"confirm"`
	}
	if err := json.Unmarshal(raw, &preview); err != nil || code != http.StatusOK || len(preview.Plan.Orders) != 1 || preview.Confirm == "" || int64(preview.Plan.Orders[0].Qty)%100 != 0 {
		t.Fatalf("preview: %d %s (%v)", code, raw, err)
	}
	if orders, _ := st.SimOrders(t.Context(), id); len(orders) != 0 {
		t.Fatalf("preview placed orders: %+v", orders)
	}
	if code, _ := request(body + `,"confirm":"wrong"}`); code != http.StatusConflict {
		t.Fatalf("stale preview returned %d", code)
	}
	confirmation := body + `,"confirm":"` + preview.Confirm + `"}`
	if code, raw := request(confirmation); code != http.StatusOK {
		t.Fatalf("confirmed strategy order: %d %s", code, raw)
	}
	if code, _ := request(confirmation); code == http.StatusOK {
		t.Fatal("duplicate confirmation succeeded")
	}
	orders, err := st.SimOrders(t.Context(), id)
	if err != nil || len(orders) != 1 || orders[0].Source != "strategy" || orders[0].Status != sim.StatusPending {
		t.Fatalf("stored orders: %+v (%v)", orders, err)
	}

	params := sim.DefaultParams()
	params.MaxOrderAmount = 1000
	limitedID, err := st.CreateSimAccount(t.Context(), store.SimAccount{Name: "限额策略模拟盘", Cash: 100000, Start: "2026-01-01", Params: params}, now)
	if err != nil {
		t.Fatal(err)
	}
	limitedPath := fmt.Sprintf("/api/sim/accounts/%d/from-strategy", limitedID)
	denied := do(h, http.MethodPost, limitedPath, body+`}`, cookies, "http://mt.local")
	if denied.Code != http.StatusBadRequest || !strings.Contains(denied.Body.String(), "超过上限 1,000 元") {
		t.Fatalf("risk-limited strategy preview: %d %s", denied.Code, denied.Body)
	}
	orders, err = st.SimOrders(t.Context(), limitedID)
	if err != nil || len(orders) != 0 {
		t.Fatalf("orders after risk rejection: %+v (%v)", orders, err)
	}
}

// v6-W1b：绑定接口、立即试算，以及 job 层解析出的 specVersion 与 /api/strategies 同口径（两处解析不能漂移）。
func TestSimBindingEndpointsAndResolverParity(t *testing.T) {
	h, st := newTestServerStore(t)
	req := strategyRequester(t, h)
	ctx := t.Context()
	now := time.Now()
	var bars []ds.StockBar
	var benchmark []ds.Point
	for i := range 20 {
		date := time.Date(2026, 1, i+1, 0, 0, 0, 0, time.UTC).Format(time.DateOnly)
		bars = append(bars, ds.StockBar{Date: date, Close: 10 + float64(i)/10, Mult: 1})
		benchmark = append(benchmark, ds.Point{Date: date, Value: 4000 + float64(i)})
	}
	if err := st.SaveStockBars(ctx, "mock", map[string][]ds.StockBar{"600519": bars}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertPoints(ctx, ds.CNHS300Close, "csindex", benchmark, now); err != nil {
		t.Fatal(err)
	}
	var spec backtest.CustomSpec
	if err := json.Unmarshal([]byte(testStrategySpec), &spec); err != nil {
		t.Fatal(err)
	}
	cs, err := st.SaveCustomStrategy(ctx, store.CustomStrategyItem{Name: "茅台动量", Spec: spec}, now)
	if err != nil {
		t.Fatal(err)
	}
	mf, err := st.SaveMultiFactorStrategy(ctx, store.MultiFactorStrategy{Name: "动量", Spec: backtest.MultiFactorSpec{
		From: "2026-01-01", Weights: map[string]float64{"momentum": 100}, TopN: 5}}, now)
	if err != nil {
		t.Fatal(err)
	}
	sid, err := st.CreateThermoStrategy(ctx, "我的温度计", engine.CalibratedParams(), nil, now)
	if err != nil {
		t.Fatal(err)
	}
	csKey := job.CustomStrategyKey(cs)
	list := listStrategiesFor(t, req, "?hidden=1")
	for _, key := range []string{"builtin:ma200", "builtin:phased-dip", "builtin:thermo-layered", "builtin:rotation-all-weather", csKey, job.MultiFactorKey(mf.ID), "thermo:" + sid} {
		def, err := job.ResolveStrategy(ctx, st, key, now)
		item := findStrategyItem(list.Items, key)
		if err != nil || item == nil || def.SpecVersion != item.SpecVersion || def.Kind != item.Kind || def.Name != item.Name || def.Source != item.Source {
			t.Fatalf("%s：job 解析 %+v，注册表 %+v（%v）", key, def, item, err)
		}
	}

	account, err := st.CreateSimAccount(ctx, store.SimAccount{Name: "跟踪", Cash: 100000, Start: "2026-01-01", Params: sim.DefaultParams()}, now)
	if err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/api/sim/accounts/%d/bindings", account)
	var budget struct {
		Equity float64 `json:"equity"`
	}
	if err := json.Unmarshal(req(http.MethodGet, path+"?forBinding=1", "", http.StatusOK), &budget); err != nil || budget.Equity != 100000 {
		t.Fatalf("只读回放应给出可分配资产：%+v %v", budget, err)
	}
	current := findStrategyItem(listStrategiesFor(t, req, "?forBinding=1").Items, csKey)
	if current == nil || current.SpecVersion == "" {
		t.Fatal("跟踪弹窗缺少当前版本")
	}
	draft := `{"strategyKey":"` + csKey + `","allocPct":0.3,"mode":"proposal","specVersion":"` + current.SpecVersion + `"}`
	req(http.MethodPost, path+"/preview", strings.Replace(draft, current.SpecVersion, "old", 1), http.StatusBadRequest)
	req(http.MethodPost, path+"/preview", strings.Replace(draft, "proposal", "auto_sim", 1), http.StatusBadRequest)
	req(http.MethodPost, path+"/preview", draft+"{}", http.StatusBadRequest)
	trial := req(http.MethodPost, path+"/preview", draft, http.StatusOK)
	if strings.Contains(string(trial), `"confirm"`) {
		t.Fatal("跟踪试算不能返回交易确认码")
	}
	if bs, err := st.SimBindings(ctx, account); err != nil || len(bs) != 0 {
		t.Fatalf("试算不应建立绑定：%+v %v", bs, err)
	}
	cookies := testAdminCookies(t, h)
	bad := do(h, http.MethodPut, path, `{"bindings":[{"strategyKey":"`+csKey+`","allocPct":0.3,"mode":"auto_sim"}]}`, cookies, "http://mt.local")
	if bad.Code != http.StatusBadRequest || !strings.Contains(bad.Body.String(), "体检") {
		t.Fatalf("未体检的策略不能自动模拟：%d %s", bad.Code, bad.Body)
	}
	var view struct {
		Bindings   []job.BindingInfo `json:"bindings"`
		Max        int               `json:"max"`
		AllocUsed  float64           `json:"allocUsed"`
		NextEvalAt string            `json:"nextEvalAt"`
	}
	raw := req(http.MethodPut, path, `{"expected":[],"bindings":[`+draft+`]}`, http.StatusOK)
	if err := json.Unmarshal(raw, &view); err != nil || len(view.Bindings) != 1 || view.Max != 4 || view.AllocUsed != 0.3 || view.NextEvalAt == "" ||
		view.Bindings[0].StrategyName != "茅台动量" || view.Bindings[0].CheckStatus != job.CheckNone || view.Bindings[0].AutoBlocked == "" {
		t.Fatalf("绑定列表：%s (%v)", raw, err)
	}
	// 弹窗打开时没有绑定，期间另一个页面新增了一条。旧快照不能覆盖新绑定。
	stale := req(http.MethodPut, path, `{"expected":[],"bindings":[]}`, http.StatusBadRequest)
	if !strings.Contains(string(stale), "刷新") {
		t.Fatalf("跟踪设置已变化，须提示刷新：%s", stale)
	}
	req(http.MethodGet, path, "", http.StatusOK)
	// 也接受直接给数组；两条合计超过 100% 被拒并写明
	over := do(h, http.MethodPut, path, `[{"strategyKey":"builtin:ma200","allocPct":0.7,"mode":"track"},{"strategyKey":"builtin:thermo-valuation","allocPct":0.5,"mode":"track"}]`, cookies, "http://mt.local")
	if over.Code != http.StatusBadRequest || !strings.Contains(over.Body.String(), "合计 120%") {
		t.Fatalf("合计超过 100%%：%d %s", over.Code, over.Body)
	}
	req(http.MethodPost, path+"/"+job.MultiFactorKey(mf.ID)+"/preview", "", http.StatusBadRequest) // 没绑的策略不能试算
	var preview struct {
		Plan       job.RebalancePlan `json:"plan"`
		Date       string            `json:"date"`
		NextEvalAt string            `json:"nextEvalAt"`
		Protected  []job.PlanHolding `json:"protected"`
	}
	raw = req(http.MethodPost, path+"/"+csKey+"/preview", "", http.StatusOK)
	if string(trial) != string(raw) {
		t.Fatalf("绑定前后试算口径不一致：%s / %s", trial, raw)
	}
	if err := json.Unmarshal(raw, &preview); err != nil || preview.Date == "" || preview.NextEvalAt == "" || preview.Plan.AllocPct != 0.3 || preview.Plan.StrategyKey != csKey {
		t.Fatalf("立即试算：%s (%v)", raw, err)
	}
	if proposals, _ := st.SimProposals(ctx, account); len(proposals) != 0 {
		t.Fatalf("立即试算不生成提案：%+v", proposals)
	}
	if orders, _ := st.SimOrders(ctx, account); len(orders) != 0 {
		t.Fatalf("立即试算不下单：%+v", orders)
	}
	// 绑上以后：策略库里这条带 bindings 与 live（跟踪中、积累中）；信号表现多出“我的策略”一行。
	item := findStrategyItem(listStrategiesFor(t, req, "?hidden=1").Items, csKey)
	var live job.StrategyLive
	if item == nil || len(item.Bindings) != 1 || json.Unmarshal(item.Live, &live) != nil || !live.Tracking || live.Verdict != job.TrackLiveCollecting {
		t.Fatalf("策略库 live：%+v", item)
	}
	overview := string(req(http.MethodGet, "/api/track-record/overview", "", http.StatusOK))
	if !strings.Contains(overview, `"key":"strategy:`+csKey+`"`) || !strings.Contains(overview, `"group":"strategy"`) {
		t.Fatalf("信号表现缺“我的策略”行：%.600s", overview)
	}
	req(http.MethodPut, path, `{"bindings":[]}`, http.StatusOK)
	if list, _ := st.SimBindings(ctx, account); len(list) != 0 {
		t.Fatalf("解绑：%+v", list)
	}
}
