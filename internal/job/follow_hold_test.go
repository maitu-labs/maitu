package job

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"market-thermometer/internal/backtest"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/engine"
	"market-thermometer/internal/market"
	"market-thermometer/internal/notify"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
	"market-thermometer/internal/strategy/registry"
)

const (
	keyLayered   = "builtin:thermo-layered"
	keyValuation = "builtin:thermo-valuation"
)

// holdStocks 是全市场日线源：600010 是唯一有 200 日均线的股票，它的最新日线没到时算不出当天的市场广度。
type holdStocks struct{ bars map[string][]ds.StockBar }

func (*holdStocks) Name() string { return "hold-stocks" }
func (*holdStocks) ListStocks(context.Context) ([]ds.Stock, error) {
	return []ds.Stock{{Code: "600000", Kind: ds.KindStock}, {Code: "600010", Kind: ds.KindStock}, {Code: "510300", Kind: ds.KindFund}}, nil
}
func (h *holdStocks) Bars(_ context.Context, code, from, _ string) ([]ds.StockBar, error) {
	var out []ds.StockBar
	for _, b := range h.bars[code] {
		if b.Date >= from {
			out = append(out, b)
		}
	}
	return out, nil
}

type holdEnv struct {
	r       *Runner
	src     *holdStocks
	clock   time.Time
	account int64
	thermo  int64 // 条件择时：大盘温度 ≤ 100 买入
	value   int64 // 条件择时：大盘估值分位 ≤ 100 买入
	n       int   // 已写入的交易日序号
}

// addDay 写入一个交易日的核心指标与重点标的日线（极速同步能拿到的）；全市场日线（600010）只放进数据源。
func (e *holdEnv) addDay(t *testing.T, days ...string) {
	t.Helper()
	ctx := t.Context()
	points := map[ds.MetricID][]ds.Point{}
	bars := map[string][]ds.StockBar{}
	for _, d := range days {
		i := float64(e.n)
		for metric, v := range map[ds.MetricID]float64{
			ds.CNHS300Close: 4000 + 200*math.Sin(i/20), ds.CNHS300PE: 20 - i*0.01, ds.CNBondY10: 2.5,
			ds.CNCSIAllAmount: 1e12 * (1 + 0.3*math.Sin(i/9)), ds.CNMarketFloatMV: 5e13, ds.CNMarginBuy: 8e10 * (1 + 0.3*math.Cos(i/11)),
		} {
			points[metric] = append(points[metric], ds.Point{Date: d, Value: v})
		}
		for _, code := range []string{"600000", "510300"} {
			if d >= "2026-11-30" {
				bars[code] = append(bars[code], ds.StockBar{Date: d, Close: 4 + float64(e.n%3)/100, Mult: 1})
			}
		}
		e.src.bars["600010"] = append(e.src.bars["600010"], ds.StockBar{Date: d, Close: 10 + math.Sin(i/15), Mult: 1})
		e.n++
	}
	for metric, pts := range points {
		if _, err := e.r.store.UpsertPoints(ctx, metric, "fixture", pts, e.clock); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.r.store.SaveStockBars(ctx, "fixture", bars); err != nil {
		t.Fatal(err)
	}
}

func (e *holdEnv) score(t *testing.T) {
	t.Helper()
	if _, err := Score(t.Context(), e.r.store, e.r.runtime(t.Context()).hub, e.r.mkt, e.clock); err != nil {
		t.Fatal(err)
	}
}

// fillBreadth 走真实入口：全市场日线与广度任务（调度的重试也是它），补齐当天的市场广度并重算分数。
func (e *holdEnv) fillBreadth(t *testing.T) {
	t.Helper()
	status, err := e.r.RunBreadth(t.Context(), false)
	if err != nil || status.State != "done" {
		t.Fatalf("全市场任务：%+v %v", status, err)
	}
}

func (e *holdEnv) proposals(t *testing.T) map[string][]store.SimProposal {
	t.Helper()
	list, err := e.r.store.SimProposals(t.Context(), e.account)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]store.SimProposal{}
	for _, p := range list {
		out[p.StrategyKey+"@"+p.SignalDate] = append(out[p.StrategyKey+"@"+p.SignalDate], p)
	}
	return out
}

func (e *holdEnv) holds(t *testing.T) map[string]*FollowHoldInfo {
	t.Helper()
	view, err := e.r.SimBindingsView(t.Context(), e.account, e.clock)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]*FollowHoldInfo{}
	for _, b := range view {
		out[b.StrategyKey] = b.Hold
	}
	return out
}

// followHoldFixture：2026-12-01 收盘后，核心指标都到了、全市场日线没到，分数缺“市场广度”一维（12-21、12-22 的形态）。
func followHoldFixture(t *testing.T) *holdEnv {
	t.Helper()
	ctx := t.Context()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "hold.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	e := &holdEnv{src: &holdStocks{bars: map[string][]ds.StockBar{}}, clock: at("2026-12-01", "17:31")}
	e.r = NewRunner(st, &ds.Hub{}, market.CN, e.clock)
	e.r.now = func() time.Time { return e.clock }
	e.r.SetStocks([]ds.StockSource{e.src}, 1)
	list, _ := e.src.ListStocks(ctx)
	if err := st.UpsertStockList(ctx, list, e.clock); err != nil {
		t.Fatal(err)
	}
	var days []string
	for d := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC); len(days) < 620; d = d.AddDate(0, 0, -1) {
		if d.Weekday() != time.Saturday && d.Weekday() != time.Sunday {
			days = append([]string{d.Format(time.DateOnly)}, days...)
		}
	}
	e.addDay(t, days...)
	all := e.src.bars["600010"]
	if err := st.SaveStockBars(ctx, "fixture", map[string][]ds.StockBar{"600010": all[:len(all)-1]}); err != nil {
		t.Fatal(err)
	}
	if err := e.r.computeDerived(ctx, true); err != nil {
		t.Fatal(err)
	}
	e.score(t)
	rule := func(name, typ string) int64 {
		id, err := st.SaveCustomStrategy(ctx, store.CustomStrategyItem{Name: name, Spec: backtest.CustomSpec{
			Target: backtest.CustomTarget{Kind: "stock", Code: "600000"}, From: "2026-11-30", PositionPct: 1,
			BuyRules: []backtest.CustomRule{{Type: typ, Op: "lte", Value: 100}}, StopLossPct: 10,
		}}, e.clock)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	e.thermo, e.value = rule("看温度", "thermo"), rule("看估值分位", "valuation")
	e.account = newAccount(t, e.r, e.clock, "降级日", 1000000)
	var in []SimBindingInput
	for _, key := range []string{keyLayered, keyValuation, CustomStrategyKey(e.thermo), CustomStrategyKey(e.value)} {
		in = append(in, SimBindingInput{StrategyKey: key, AllocPct: 0.25, Mode: store.SimFollowProposal})
	}
	if _, err := e.r.SetSimBindings(ctx, e.account, in, e.clock); err != nil {
		t.Fatal(err)
	}
	return e
}

func (e *holdEnv) savePending(t *testing.T, key, date string) store.SimProposal {
	t.Helper()
	def, err := e.r.ResolveStrategy(t.Context(), key, e.clock)
	if err != nil {
		t.Fatal(err)
	}
	p, err := e.r.store.SaveSimProposal(t.Context(), store.SimProposal{AccountID: e.account, StrategyKey: key, SignalDate: date,
		Plan: json.RawMessage(`{"orders":[],"targets":[]}`), Mode: store.SimFollowProposal, Status: "pending", SpecVersion: def.SpecVersion}, e.clock)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// 降级时用到温度的策略不出提案、旧的待确认提案不动，纯估值的照出；补齐后只出一次最终结果，巡检也只推一次。
func TestFollowWaitsForCompleteScoreThenProposesOnce(t *testing.T) {
	e := followHoldFixture(t)
	ctx, r := t.Context(), e.r
	thermoKey, valueKey := CustomStrategyKey(e.thermo), CustomStrategyKey(e.value)
	old := e.savePending(t, keyLayered, "2026-11-30")
	partial := e.savePending(t, thermoKey, "2026-12-01") // 当天已按不完整的分数出过一份（例如升级前）

	if err := r.store.SetCustomStrategyWatch(ctx, e.thermo, true); err != nil {
		t.Fatal(err)
	}
	watcher := NewStrategyWatcher(r, nil)
	var pushed []notify.Message
	watcher.send = func(_ context.Context, o Outgoing) { pushed = append(pushed, o.Message) }
	r.SetStrategyWatcher(watcher)

	for range 2 {
		r.followSimAccounts(ctx, e.clock)
	}
	if err := watcher.Evaluate(ctx, "2026-12-01"); err != nil || len(pushed) != 0 {
		t.Fatalf("降级时巡检不推送：%+v %v", pushed, err)
	}
	got := e.proposals(t)
	if len(got[keyLayered+"@2026-12-01"]) != 0 || len(got[keyValuation+"@2026-12-01"]) != 1 || len(got[valueKey+"@2026-12-01"]) != 1 {
		t.Fatalf("降级时只有不用温度的策略出提案：%+v", got)
	}
	if p := got[keyLayered+"@2026-11-30"]; len(p) != 1 || p[0].Status != "pending" {
		t.Fatalf("旧的待确认提案不能被取代：%+v", p)
	}
	if p := got[thermoKey+"@2026-12-01"]; len(p) != 1 || p[0].ID != partial.ID || p[0].Status != "pending" {
		t.Fatalf("当天已有的提案先不动：%+v", p)
	}
	if _, ok, _ := loadTrackState(ctx, r.store, keyLayered); ok {
		t.Fatal("降级时不记策略信号")
	}
	holds := e.holds(t)
	if h := holds[keyLayered]; h == nil || h.Closed || h.Text != "今天分数缺「市场广度」维度，等补齐后再评估" || h.Tip == "" {
		t.Fatalf("策略跟踪的说明：%+v", h)
	}
	if holds[thermoKey] == nil || holds[keyValuation] != nil || holds[valueKey] != nil {
		t.Fatalf("只有用到温度的策略要等：%+v", holds)
	}
	// 这时批准旧提案：提示稍后再批，不标成已失效。
	if _, err := r.ApproveSimProposal(ctx, e.account, old.ID, e.clock); err == nil || errors.Is(err, store.ErrSimProposalChanged) || !strings.Contains(err.Error(), "市场广度") {
		t.Fatalf("降级时批准旧提案：%v", err)
	}
	if p, err := r.store.SimProposal(ctx, e.account, old.ID); err != nil || p.Status != "pending" {
		t.Fatalf("批准失败不能作废旧提案：%+v %v", p, err)
	}

	e.clock = at("2026-12-01", "18:05")
	e.fillBreadth(t)
	select {
	case date := <-watcher.missed:
		for range 2 {
			if err := watcher.evaluateMissed(ctx, date); err != nil {
				t.Fatal(err)
			}
		}
	default:
		t.Fatal("补齐后应再巡检一次")
	}
	if len(pushed) != 1 {
		t.Fatalf("同一天只推一次最终结果：%+v", pushed)
	}
	r.followSimAccounts(ctx, e.clock) // 之后的例行同步不再重复出
	got = e.proposals(t)
	for _, key := range []string{keyLayered, keyValuation, thermoKey, valueKey} {
		if p := got[key+"@2026-12-01"]; len(p) != 1 || p[0].Status != "pending" {
			t.Fatalf("补齐后每条策略各一份提案，%s：%+v", key, p)
		}
	}
	if p := got[keyLayered+"@2026-11-30"]; len(p) != 1 || p[0].Status != "superseded" {
		t.Fatalf("新提案出来后旧提案才失效：%+v", p)
	}
	fresh := got[thermoKey+"@2026-12-01"][0]
	var plan RebalancePlan
	if err := json.Unmarshal(fresh.Plan, &plan); err != nil || len(plan.Orders) == 0 || fresh.ID == partial.ID {
		t.Fatalf("当天的旧清单应换成最终结果并换 id：%+v %v", fresh, err)
	}
	if _, err := r.ApproveSimProposal(ctx, e.account, partial.ID, e.clock); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("旧清单不能再批准：%v", err)
	}
	for key, h := range e.holds(t) {
		if h != nil {
			t.Fatalf("补齐后不再提示，%s：%+v", key, h)
		}
	}
}

// 截止仍缺：当天不出并写明原因，之后补齐也不补出；下一个交易日照常评估。
func TestFollowSkipsTheDayWhenStillIncompleteAtDeadline(t *testing.T) {
	e := followHoldFixture(t)
	ctx, r := t.Context(), e.r
	r.followSimAccounts(ctx, e.clock)
	e.clock = at("2026-12-01", "22:30")
	if h := e.holds(t)[keyLayered]; h == nil || !h.Closed || h.Text != "今天没出提案：分数缺「市场广度」维度，到 22:00 没补齐" {
		t.Fatalf("截止后的说明：%+v", h)
	}
	e.fillBreadth(t)
	r.followSimAccounts(ctx, e.clock)
	if p := e.proposals(t)[keyLayered+"@2026-12-01"]; len(p) != 0 {
		t.Fatalf("截止后补齐，当天不补出：%+v", p)
	}
	e.clock = at("2026-12-02", "09:00")
	r.followSimAccounts(ctx, e.clock) // 次日盘前：还没有当天收盘，什么也不出
	if h := e.holds(t)[keyLayered]; h == nil || !strings.HasPrefix(h.Text, "12-01 没出提案") {
		t.Fatalf("次日盘前的说明：%+v", h)
	}
	if p := e.proposals(t)[keyLayered+"@2026-12-01"]; len(p) != 0 {
		t.Fatalf("次日盘前不补出：%+v", p)
	}

	e.clock = at("2026-12-02", "17:31")
	e.addDay(t, "2026-12-02")
	e.score(t)
	r.followSimAccounts(ctx, e.clock)
	e.fillBreadth(t)
	if p := e.proposals(t)[keyLayered+"@2026-12-02"]; len(p) != 1 || p[0].Status != "pending" {
		t.Fatalf("下一个交易日照常评估：%+v", p)
	}
	if h := e.holds(t)[keyLayered]; h != nil {
		t.Fatalf("评估后不再提示：%+v", h)
	}
}

// 多因子不用温度，但当天全市场日线没到齐（广度没算出来）时也先不评估；决策日被拦下的，下一次评估补上。
func TestMultiFactorWaitsForFullMarketBars(t *testing.T) {
	r, days, now := multiFactorFixture(t)
	ctx := t.Context()
	completeMFDay(t, r, days[len(days)-1])
	last := days[len(days)-1]
	item, err := r.store.SaveMultiFactorStrategy(ctx, store.MultiFactorStrategy{Name: "动量", Spec: backtest.MultiFactorSpec{
		From: days[0], Weights: map[string]float64{"momentum": 100}, TopN: 3}}, now)
	if err != nil {
		t.Fatal(err)
	}
	key := MultiFactorKey(item.ID)
	account := newAccount(t, r, now, "多因子", 1000000)
	if _, err := r.SetSimBindings(ctx, account, []SimBindingInput{{StrategyKey: key, AllocPct: 0.5, Mode: store.SimFollowProposal}}, now); err != nil {
		t.Fatal(err)
	}
	def, err := r.ResolveStrategy(ctx, key, now)
	if err != nil {
		t.Fatal(err)
	}
	// 上一期已提交；昨天是决策日但被拦下、没补上。
	if _, err := r.store.SaveSimProposal(ctx, store.SimProposal{AccountID: account, StrategyKey: key, SignalDate: days[len(days)-5],
		Plan: json.RawMessage(`{}`), Mode: store.SimFollowProposal, Status: "submitted"}, now); err != nil {
		t.Fatal(err)
	}
	if err := r.store.SaveJSON(ctx, followHoldKey(key), followHold{Date: days[len(days)-2], SpecVersion: def.SpecVersion, Gap: "全市场日线没到齐", Decision: true}); err != nil {
		t.Fatal(err)
	}
	breadth := func(date string) {
		if _, err := r.store.UpsertPoints(ctx, ds.CNBreadthMA200, "local", []ds.Point{{Date: date, Value: 50}}, now); err != nil {
			t.Fatal(err)
		}
	}
	breadth(days[len(days)-2])
	r.followSimAccounts(ctx, now)
	hold, ok, err := loadFollowHold(ctx, r.store, key, def.SpecVersion)
	if err != nil || !ok || hold.Date != last || hold.Gap != "全市场日线没到齐" || !hold.Decision {
		t.Fatalf("日线没到齐时先不评估：%+v %v %v", hold, ok, err)
	}
	if list, _ := r.store.SimProposals(ctx, account); len(list) != 1 {
		t.Fatalf("日线没到齐时不出提案：%+v", list)
	}
	breadth(last)
	r.followAfterRescore(ctx)
	list, err := r.store.SimProposals(ctx, account)
	if err != nil || len(list) != 2 || list[0].SignalDate != last || list[0].Status != "pending" {
		t.Fatalf("补齐后按决策日补一份：%+v %v", list, err)
	}
	if _, ok, _ := loadFollowHold(ctx, r.store, key, def.SpecVersion); ok {
		t.Fatal("评估后清掉拦截记录")
	}
}

func TestUsesTemperatureByDefinition(t *testing.T) {
	for _, b := range registry.Builtins() {
		def := StrategyDef{Kind: b.Kind, Params: b.Params, Custom: b.Custom, Reference: b.Line == registry.LineSignal}
		want := map[string]bool{"thermo-layered": true, "thermo-signal": true, "phased-dip": true, "thermo-val": true}[b.Slug]
		if got := usesTemperature(def); got != want {
			t.Errorf("%s：用到温度 = %v，应为 %v", b.Slug, got, want)
		}
	}
	layered := engine.LegacyCalibratedParams()
	layered.Position.Step = 0
	if usesTemperature(StrategyDef{Kind: registry.KindThermo, Params: &layered}) {
		t.Error("步长为 0 的分层持仓不受温度影响")
	}
	if usesTemperature(StrategyDef{Kind: registry.KindMultiFactor, MF: &backtest.MultiFactorSpec{}}) {
		t.Error("多因子不用温度")
	}
}

func TestScoreGap(t *testing.T) {
	nan := math.NaN()
	const day = "2026-12-01"
	full := engine.Day{Date: "2026-11-30", Heat: 1, Leverage: 1, Breadth: 1, RMix: 1, T: [4]float64{50, 50, 50, 50}, TS: 50}
	last := func(mod func(*engine.Day)) []engine.Day {
		d := full
		d.Date = day
		mod(&d)
		return []engine.Day{full, d}
	}
	ones := [4]float64{1, 1, 1, 1}
	noBreadth := func(d *engine.Day) { d.Breadth, d.T[2], d.Degraded = nan, nan, true }
	for _, c := range []struct {
		name    string
		days    []engine.Day
		weights [4]float64
		want    string
	}{
		{"完整", last(func(*engine.Day) {}), ones, ""},
		{"缺一维", last(noBreadth), ones, "分数缺「市场广度」维度"},
		{"没算出", last(func(d *engine.Day) { d.Heat, d.Leverage, d.T, d.TS = nan, nan, [4]float64{nan, nan, 50, 50}, nan }), ones, "分数缺「交投热度、两融杠杆」维度"},
		{"预热期没算出", last(func(d *engine.Day) { d.TS = nan }), ones, "分数没算出"},
		{"只用了备用估值", last(func(d *engine.Day) { d.Degraded = true }), ones, ""},
		{"缺的那一维没启用", last(func(d *engine.Day) { d.Breadth, d.T[2] = nan, nan }), [4]float64{1, 1, 0, 1}, ""},
		{"当天没有分数", []engine.Day{full}, ones, "分数没算出"},
		{"从没有分数", nil, ones, "分数没算出"},
	} {
		if got := scoreGap(c.days, day, c.weights).Text; got != c.want {
			t.Errorf("%s：%q，应为 %q", c.name, got, c.want)
		}
	}
	// 从没回填过全市场日线（广度整段没有）又用了备用估值：不能算成缺市场广度。
	d := full
	d.Date, d.Breadth, d.T[2], d.Degraded = day, nan, nan, true
	if got := scoreGap([]engine.Day{d}, day, ones).Text; got != "" {
		t.Errorf("整段没有的维度不算缺：%q", got)
	}
}

// 连续两个以上交易日取不到同一维：写明哪一维、几天；只缺一天的不算。
func TestScoreGapReportsLongMissingDims(t *testing.T) {
	nan := math.NaN()
	day := func(date string, t2, t3 float64) engine.Day {
		return engine.Day{Date: date, Heat: 1, Leverage: 1, Breadth: 1, RMix: 1, T: [4]float64{50, t2, t3, 50}, TS: 50, Degraded: math.IsNaN(t2) || math.IsNaN(t3)}
	}
	ones := [4]float64{1, 1, 1, 1}
	one := scoreGap([]engine.Day{day("2026-11-30", 50, 50), day("2026-12-01", 50, nan)}, "2026-12-01", ones)
	if one.Long != "" || !one.Bars {
		t.Fatalf("只缺一天：%+v", one)
	}
	long := scoreGap([]engine.Day{day("2026-11-27", 50, 50), day("2026-11-30", 50, nan), day("2026-12-01", nan, nan)}, "2026-12-01", ones)
	if long.Text != "分数缺「两融杠杆、市场广度」维度" || long.Long != "「市场广度」连续 2 个交易日缺数据" {
		t.Fatalf("市场广度连续两天：%+v", long)
	}
	lagged := scoreGap([]engine.Day{day("2026-11-30", nan, 50), day("2026-12-01", nan, 50)}, "2026-12-01", ones)
	if lagged.Bars || lagged.Long != "「两融杠杆」连续 2 个交易日缺数据" {
		t.Fatalf("两融杠杆连续两天，和全市场日线无关：%+v", lagged)
	}
}

// 连续两天没补齐：标签写明哪一维、几天，新的收盘日出来到当天评估之前也不消失；补齐后去掉。
func TestFollowHoldWarnsAfterConsecutiveMissingDays(t *testing.T) {
	e := followHoldFixture(t)
	ctx, r := t.Context(), e.r
	r.followSimAccounts(ctx, e.clock)
	if h := e.holds(t)[keyLayered]; h == nil || h.Long != "" {
		t.Fatalf("第一天不提示连续：%+v", h)
	}
	e.clock = at("2026-12-02", "16:00")
	if h := e.holds(t)[keyLayered]; h == nil || !strings.HasPrefix(h.Text, "12-01 没出提案") {
		t.Fatalf("当天评估之前仍显示上一个收盘日的说明：%+v", h)
	}
	e.clock = at("2026-12-02", "17:31")
	e.addDay(t, "2026-12-02")
	e.score(t)
	r.followSimAccounts(ctx, e.clock)
	holds := e.holds(t)
	for _, key := range []string{keyLayered, CustomStrategyKey(e.thermo)} {
		if h := holds[key]; h == nil || h.Long != "「市场广度」连续 2 个交易日缺数据" {
			t.Fatalf("%s 连续两天：%+v", key, h)
		}
	}
	e.fillBreadth(t)
	if h := e.holds(t)[keyLayered]; h != nil {
		t.Fatalf("补齐后去掉：%+v", h)
	}
}

// 全市场同步设为“仅手动”：悬停里说明要手动同步。
func TestFollowHoldTipMentionsManualFullSync(t *testing.T) {
	e := followHoldFixture(t)
	ctx, r := t.Context(), e.r
	r.followSimAccounts(ctx, e.clock)
	if h := e.holds(t)[keyLayered]; h == nil || strings.Contains(h.Tip, "手动") {
		t.Fatalf("自动同步时不提手动：%+v", h)
	}
	if err := r.store.SetSetting(ctx, SettingFullStocksMode, FullStocksManual); err != nil {
		t.Fatal(err)
	}
	for _, clock := range []string{"17:40", "22:30"} {
		e.clock = at("2026-12-01", clock)
		if h := e.holds(t)[keyLayered]; h == nil || !strings.Contains(h.Tip, "要手动同步一次才会评估") {
			t.Fatalf("%s：%+v", clock, h)
		}
	}
}

// 批准旧提案被拒的原因：当天等补齐、截止没补齐、截止后才补齐，三种写法不同；都不作废旧提案。
func TestApproveReasonWhileDataIncomplete(t *testing.T) {
	e := followHoldFixture(t)
	ctx, r := t.Context(), e.r
	old := e.savePending(t, keyLayered, "2026-11-30")
	r.followSimAccounts(ctx, e.clock)
	check := func(name string, want ...string) {
		t.Helper()
		_, err := r.ApproveSimProposal(ctx, e.account, old.ID, e.clock)
		if err == nil || errors.Is(err, store.ErrSimProposalChanged) {
			t.Fatalf("%s：应拒绝但不作废：%v", name, err)
		}
		for _, w := range want {
			if !strings.Contains(err.Error(), w) {
				t.Fatalf("%s 应写明“%s”：%v", name, w, err)
			}
		}
		if p, err := r.store.SimProposal(ctx, e.account, old.ID); err != nil || p.Status != "pending" {
			t.Fatalf("%s：旧提案应保留：%+v %v", name, p, err)
		}
	}
	check("当天等补齐", "今天分数缺「市场广度」维度", "补齐后会重新评估")
	e.clock = at("2026-12-02", "10:00")
	check("昨天没补齐", "12-01 的分数缺「市场广度」维度", "等 12-02 收盘评估后的新提案")
	e.clock = at("2026-12-01", "22:30")
	e.fillBreadth(t)
	e.clock = at("2026-12-02", "10:00")
	check("截止后才补齐", "12-01 的数据到截止后才补齐", "等 12-02 收盘评估后的新提案")
}

// 启动检查：广度补齐后进程在重新评估之前退出。没补齐时不动；补齐了评估一次、巡检推一次；再启动不重复；过了截止不补。
func TestRecheckHeldFollowsOnStart(t *testing.T) {
	setup := func(t *testing.T) (*holdEnv, *[]notify.Message) {
		e := followHoldFixture(t)
		if err := e.r.store.SetCustomStrategyWatch(t.Context(), e.thermo, true); err != nil {
			t.Fatal(err)
		}
		watcher := NewStrategyWatcher(e.r, nil)
		pushed := &[]notify.Message{}
		watcher.send = func(_ context.Context, o Outgoing) { *pushed = append(*pushed, o.Message) }
		e.r.SetStrategyWatcher(watcher)
		e.r.followSimAccounts(t.Context(), e.clock)
		return e, pushed
	}
	// 启动检查；排给巡检循环的补巡检在这里直接做掉。
	recheck := func(t *testing.T, e *holdEnv) {
		t.Helper()
		e.r.RecheckHeldFollows(t.Context())
		select {
		case date := <-e.r.strategyWatcher.missed:
			if err := e.r.strategyWatcher.evaluateMissed(t.Context(), date); err != nil {
				t.Fatal(err)
			}
		default:
		}
	}
	// 只把日线和广度落库，分数和评估都没来得及做。
	fillOnly := func(t *testing.T, e *holdEnv) {
		t.Helper()
		bars := e.src.bars["600010"]
		if err := e.r.store.SaveStockBars(t.Context(), "fixture", map[string][]ds.StockBar{"600010": bars[len(bars)-1:]}); err != nil {
			t.Fatal(err)
		}
		if err := e.r.computeDerived(t.Context(), true); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("补齐后补评一次", func(t *testing.T) {
		e, pushed := setup(t)
		thermoKey := CustomStrategyKey(e.thermo)
		recheck(t, e)
		if got := e.proposals(t); len(got[keyLayered+"@2026-12-01"]) != 0 || len(*pushed) != 0 || e.holds(t)[keyLayered] == nil {
			t.Fatalf("没补齐时照旧等：%+v %+v", got, *pushed)
		}
		fillOnly(t, e)
		e.clock = at("2026-12-01", "18:30")
		for range 2 {
			recheck(t, e)
		}
		got := e.proposals(t)
		if len(got[keyLayered+"@2026-12-01"]) != 1 || len(got[thermoKey+"@2026-12-01"]) != 1 || len(*pushed) != 1 {
			t.Fatalf("补评一次、推一次：%+v %+v", got, *pushed)
		}
		if h := e.holds(t)[keyLayered]; h != nil {
			t.Fatalf("评估后清掉记录：%+v", h)
		}
		if s := e.r.Current(); s == nil || s.Kind != followRecheckKind || s.State != "done" {
			t.Fatalf("补评要占任务槽、做完释放：%+v", s)
		}
		if n := len(e.r.strategyWatcher.dates); n != 0 {
			t.Fatal("启动检查不排完整巡检，免得又触发盘后简报")
		}
	})
	t.Run("同步在跑时跳过，由同步完成后的正常路径评估", func(t *testing.T) {
		e, pushed := setup(t)
		ctx := t.Context()
		p, err := e.r.store.ActiveParams(ctx, e.clock)
		if err != nil {
			t.Fatal(err)
		}
		degraded := func() bool {
			days, err := e.r.store.Scores(ctx, e.r.mkt.ID, p.Version(), "2026-12-01", "2026-12-01")
			if err != nil || len(days) != 1 {
				t.Fatalf("分数：%+v %v", days, err)
			}
			return days[0].Degraded
		}
		jobCtx, id, err := e.r.begin(ctx, fastSyncKind)
		if err != nil {
			t.Fatal(err)
		}
		fillOnly(t, e)
		recheck(t, e)
		if s := e.r.Current(); s.ID != id || s.Kind != fastSyncKind || s.State != "running" {
			t.Fatalf("不能打断正在跑的同步：%+v", s)
		}
		if got := e.proposals(t); !degraded() || len(got[keyLayered+"@2026-12-01"]) != 0 || len(*pushed) != 0 {
			t.Fatalf("同步在跑时不写分数、不评估：%+v %+v", got, *pushed)
		}
		state, detail := "done", "fixture"
		e.r.score(jobCtx, &state, &detail)
		e.r.finishDailySync(jobCtx, id, state, detail, false)
		if got := e.proposals(t); degraded() || len(got[keyLayered+"@2026-12-01"]) != 1 || e.holds(t)[keyLayered] != nil {
			t.Fatalf("同步完成后由正常路径评估一次：%+v", got)
		}
	})
	t.Run("过了截止不补", func(t *testing.T) {
		e, pushed := setup(t)
		fillOnly(t, e)
		e.clock = at("2026-12-01", "22:30")
		recheck(t, e)
		if got := e.proposals(t); len(got[keyLayered+"@2026-12-01"]) != 0 || len(*pushed) != 0 {
			t.Fatalf("过了截止：%+v %+v", got, *pushed)
		}
	})
}

// 甲和丙收盘时都等同一策略。乙后来才绑定，丙解绑后又重新绑定，都不能借甲的等待记录自动下单。
func TestFollowHoldOnlyOriginalBindings(t *testing.T) {
	e := followHoldFixture(t)
	ctx, r := t.Context(), e.r
	key := CustomStrategyKey(e.thermo)
	seedCheck(t, r, key, e.clock, CheckPass)
	bind := func(account int64, on bool) {
		t.Helper()
		var in []SimBindingInput
		if on {
			in = []SimBindingInput{{StrategyKey: key, AllocPct: .5, Mode: store.SimFollowAuto}}
		}
		if _, err := r.SetSimBindings(ctx, account, in, e.clock); err != nil {
			t.Fatal(err)
		}
	}
	def, err := r.ResolveStrategy(ctx, key, e.clock)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.store.SaveJSON(ctx, trackStateKey(key), TrackState{Date: "2026-11-30", SpecVersion: def.SpecVersion}); err != nil {
		t.Fatal(err)
	}
	original := newAccount(t, r, e.clock, "同时等待", 100000)
	bind(original, true)
	rebound := newAccount(t, r, e.clock, "换绑", 100000)
	bind(rebound, true)
	r.followSimAccounts(ctx, e.clock)
	e.clock = at("2026-12-01", "17:55")
	later := newAccount(t, r, e.clock, "收盘后新绑", 100000)
	bind(later, true)
	bind(rebound, false)
	bind(rebound, true)
	r.resumeHeldFollows(ctx, "2026-12-01", e.clock) // 仍然缺数据，不应扩充等待名单。
	for _, id := range []int64{later, rebound} {
		view, err := r.SimBindingsView(ctx, id, e.clock)
		if err != nil || len(view) != 1 || view[0].Hold != nil {
			t.Errorf("新绑定不应显示别人的等待原因，账户 %d，错误 %v", id, err)
		}
	}
	e.clock = at("2026-12-01", "18:05")
	e.fillBreadth(t)
	r.RecheckHeldFollows(ctx)
	if orders, err := r.store.SimOrders(ctx, original); err != nil || len(orders) != 1 {
		t.Fatalf("原自动绑定只补一次，得到 %d 笔 %v", len(orders), err)
	}
	if live, _, err := LiveTrackRecord(ctx, r.store, store.SignalStrategy, key, def.SpecVersion, 20); err != nil || live.Count != 1 {
		t.Fatalf("同策略两个账户应只记一次信号 %+v %v", live, err)
	}
	if got := e.proposals(t)[key+"@2026-12-01"]; len(got) != 1 {
		t.Fatalf("原绑定应只补一份提案，得到 %d 份", len(got))
	}
	for _, id := range []int64{later, rebound} {
		if got, err := r.store.SimOrders(ctx, id); err != nil || len(got) != 0 {
			t.Errorf("新绑定不应参加补评，账户 %d 有委托 %+v %v", id, got, err)
		}
		if got, err := r.store.SimProposals(ctx, id); err != nil || len(got) != 0 {
			t.Errorf("账户 %d 意外生成 %d 份提案 %v", id, len(got), err)
		}
	}
}
