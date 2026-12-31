package web

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"market-thermometer/internal/backtest"
	"market-thermometer/internal/engine"
	"market-thermometer/internal/job"
	"market-thermometer/internal/screen"
	"market-thermometer/internal/store"
)

func TestPositionHitRate(t *testing.T) {
	closes := []float64{10, 11, 12, 11, 10, 9}
	// 偏多（0.8）后 1 日涨 → 命中（前两天）；偏空（0.2）后 1 日跌 → 命中；0.5 不计；
	// 第 5 天偏多但之后跌 → 不中；最后一天没有前瞻收益不计。共 4 次，命中 3 次。
	weights := []float64{0.8, 0.8, 0.2, 0.5, 0.8, 0.8}
	n, rate := positionHitRate(weights, closes, 1)
	if n != 4 || rate == nil || !near(*rate, 0.75) {
		t.Fatalf("n=%d rate=%v", n, rate)
	}
	if n, rate := positionHitRate([]float64{0.5, 0.5}, []float64{1, 2}, 1); n != 0 || rate != nil {
		t.Fatalf("neutral only: n=%d rate=%v", n, rate)
	}
}

func TestTimingAdverseMedian(t *testing.T) {
	signals := []backtest.Signal{
		{Source: "thermometer", Side: 1, MAE: f64(-0.10)},
		{Source: "thermometer", Side: -1, MAE: f64(0.04)}, // 看空信号后最多涨了 4%：不利 −4%
		{Source: "thermometer", Side: 1, MAE: f64(-0.02)},
		{Source: "valuation", Side: 1, MAE: f64(-0.50)}, // 其他来源不计
	}
	got := timingAdverseMedian(signals)
	if got == nil || !near(*got, -0.04) {
		t.Fatalf("median = %v", got)
	}
	if timingAdverseMedian(nil) != nil {
		t.Fatal("no signals should be nil")
	}
}

func TestOriginalPresetInLibrary(t *testing.T) {
	h, st := newTestServerStore(t)
	p, _ := screen.FindPreset("big-value")
	spec, _ := job.PresetBacktestSpec(p, "2023-12-11", "2026-12-10")
	if _, err := st.SaveMultiFactorStrategy(t.Context(), store.MultiFactorStrategy{Name: "测试原方案", Spec: spec}, time.Now()); err != nil {
		t.Fatal(err)
	}
	var list struct {
		Items []struct{ Name, PresetID string }
	}
	if err := json.Unmarshal(strategyRequester(t, h)("GET", "/api/strategies", "", 200), &list); err != nil {
		t.Fatal(err)
	}
	for _, item := range list.Items {
		if item.Name == "测试原方案" && item.PresetID == p.ID {
			return
		}
	}
	t.Fatal("策略库列表缺少原方案标识")
}

func TestOriginalPresetAnnualTie(t *testing.T) {
	bench := 0.05
	for _, cagr := range []float64{0.049, 0.051} {
		excess := cagr - bench
		if got := backtestVerdict(&excess, true); got != btTie {
			t.Errorf("原方案年化 %v，应持平，实际 %s", cagr, got)
		}
		if got := backtestVerdict(&excess, false); got == btTie {
			t.Errorf("普通策略不能套用原方案边界")
		}
	}
}

func TestTrackOverviewEndpoint(t *testing.T) {
	h, _ := newTestServerStore(t)
	ck := testAdminCookies(t, h)
	if w := do(h, http.MethodGet, "/api/track-record/overview?horizon=7", "", ck, ""); w.Code != http.StatusBadRequest {
		t.Fatalf("bad horizon: %d", w.Code)
	}
	w := do(h, http.MethodGet, "/api/track-record/overview", "", ck, "")
	var resp trackOverviewResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); w.Code != http.StatusOK || err != nil {
		t.Fatalf("overview: %d %s (%v)", w.Code, w.Body, err)
	}
	if resp.Horizon != 20 || resp.MinSamples != job.TrackMinSamples || len(resp.Rows) < 5 || resp.LiveSince != "" || resp.FirstDue != "" || resp.AnyMatured {
		t.Fatalf("overview = %+v", resp)
	}
	kinds := map[string]bool{}
	for _, row := range resp.Rows {
		kinds[row.Kind] = true
		// 空库：两段都没有数，回测写原因、结论 none；上线 0 记录、积累中；不给任何比率
		if row.Key == "" || row.Backtest.Available || row.Backtest.Note == "" || row.Backtest.Verdict != btNone {
			t.Fatalf("empty backtest = %+v", row)
		}
		lv := row.Live
		if lv.Recorded != 0 || lv.Matured != 0 || lv.MinSamples != job.TrackMinSamples || lv.Verdict != job.TrackLiveCollecting || lv.FirstDue != "" {
			t.Fatalf("empty live = %+v", row)
		}
		if lv.HitRate != nil || lv.AvgExcess != nil || row.Backtest.AvgExcess != nil {
			t.Fatalf("empty row must not carry ratios: %+v", row)
		}
		// 只有择时信号一行有推送开关，默认关
		if want := row.Kind == store.SignalTiming; row.Push.Configurable != want || row.Push.Enabled || row.Push.Master {
			t.Fatalf("push = %+v for %s", row.Push, row.Kind)
		}
		if (row.Kind == store.SignalPosition || row.Kind == store.SignalTiming) != row.Live.Versioned {
			t.Fatalf("versioned = %+v", row)
		}
	}
	for _, kind := range append(store.SignalKinds, store.SignalNewsAI) {
		if kind == store.SignalStrategy {
			continue // v6-W1b：“我的策略”每条绑定的策略一行，没有跟踪的策略时没有这一组
		}
		if !kinds[kind] {
			t.Fatalf("missing kind %s", kind)
		}
	}
	// v6-W7：v5 的旧字段（分档、合成计数）删掉了，响应里不再出现。
	for _, legacy := range []string{`"tier"`, `"tierReason"`, `"counts"`, `"liveCount"`, `"sufficient"`} {
		if strings.Contains(w.Body.String(), legacy) {
			t.Fatalf("legacy field %s still in the response", legacy)
		}
	}
}

// 方案 7.1：择时信号上线只算正式信号（ARMED_BOTTOM、观察级 BUY_DIP 另计），首批到期日按交易日往后数。
func TestTrackOverviewTimingFormalOnlyAndFirstDue(t *testing.T) {
	h, st := newTestServerStore(t)
	ck := testAdminCookies(t, h)
	ctx := t.Context()
	p, err := st.ActiveParams(ctx, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	version := p.Version()
	for i, ev := range []struct {
		date, typ string
		observe   bool
	}{{"2026-12-01", engine.EvArmedBottom, false}, {"2026-12-02", engine.EvBuyDip, true}, {"2026-12-03", engine.EvBuyDip, false}} {
		payload, _ := json.Marshal(map[string]any{"type": ev.typ, "side": 1, "observe": ev.observe})
		emitted, _ := time.ParseInLocation("2006-01-02 15:04", ev.date+" 17:00", time.FixedZone("CST", 8*3600))
		if _, _, err := st.AppendSignal(ctx, store.SignalRecord{Kind: store.SignalTiming, Subject: "CN", EmittedAt: emitted, TradeDate: ev.date,
			ParamsVersion: version, DedupKey: "t" + strconv.Itoa(i), Payload: payload}); err != nil {
			t.Fatal(err)
		}
	}
	w := do(h, http.MethodGet, "/api/track-record/overview?horizon=5", "", ck, "")
	var resp trackOverviewResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); w.Code != http.StatusOK || err != nil {
		t.Fatalf("overview: %d %s (%v)", w.Code, w.Body, err)
	}
	var timing *trackOverviewRow
	for i := range resp.Rows {
		if resp.Rows[i].Kind == store.SignalTiming {
			timing = &resp.Rows[i]
		}
	}
	if timing == nil {
		t.Fatal("no timing row")
	}
	// 只算 12-03 那条正式底部信号：17:00 发出，12-04 入场（和评估侧同一规则），5 个交易日后是 12-11（周五）
	if lv := timing.Live; lv.Recorded != 1 || lv.Observed != 2 || lv.Since != "2026-12-03" || lv.FirstDue != "2026-12-11" || lv.Verdict != job.TrackLiveCollecting {
		t.Fatalf("timing live = %+v", lv)
	}
	if resp.LiveSince != "2026-12-01" || resp.FirstDue != "2026-12-11" || resp.AnyMatured {
		t.Fatalf("top level = since %q due %q matured %v", resp.LiveSince, resp.FirstDue, resp.AnyMatured)
	}
	// 单条战绩接口（首页徽章用）同一口径
	w = do(h, http.MethodGet, "/api/track-record?kind=timing&horizon=5", "", ck, "")
	var rec trackRecordResponse
	if err := json.Unmarshal(w.Body.Bytes(), &rec); w.Code != http.StatusOK || err != nil || rec.Live.Count != 1 || rec.Live.Observed != 2 {
		t.Fatalf("track record: %d %s (%v)", w.Code, w.Body, err)
	}
}

func TestTrackPushToggle(t *testing.T) {
	h, st := newTestServerStore(t)
	ck := testAdminCookies(t, h)
	if w := do(h, http.MethodPut, "/api/track-record/push", `{"key":"position","enabled":false}`, ck, "http://mt.local"); w.Code != http.StatusBadRequest {
		t.Fatalf("not configurable: %d %s", w.Code, w.Body)
	}
	if w := do(h, http.MethodPut, "/api/track-record/push", `{"key":"timing"}`, ck, "http://mt.local"); w.Code != http.StatusBadRequest {
		t.Fatalf("missing enabled: %d %s", w.Code, w.Body)
	}
	w := do(h, http.MethodPut, "/api/track-record/push", `{"key":"timing","enabled":false}`, ck, "http://mt.local")
	var out struct {
		Push trackOverviewPush `json:"push"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); w.Code != http.StatusOK || err != nil || out.Push.Enabled || !out.Push.Configurable {
		t.Fatalf("toggle off: %d %s (%v)", w.Code, w.Body, err)
	}
	if v, _ := st.Setting(t.Context(), job.SettingPushTiming); v != "off" {
		t.Fatalf("setting = %q", v)
	}
	w = do(h, http.MethodGet, "/api/track-record/overview", "", ck, "")
	var resp trackOverviewResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	for _, row := range resp.Rows {
		if row.Kind == store.SignalTiming && row.Push.Enabled {
			t.Fatalf("timing push still on: %+v", row.Push)
		}
	}
}

func TestTimingPushLine(t *testing.T) {
	lag := &trackBacktest{Signals: 20, Excess: -0.022}
	if got := timingPushLine(lag, job.TrackLive{N: 0}, 20); got != "回测 20 次，20 日平均跑输随机买入 2.2%；上线到期 0/30" {
		t.Fatalf("lagging = %q", got)
	}
	// 上线满 30 个到期样本：和回测同一口径，方向化收益减去同一个随机买入基线（评审第 1 条）
	base := 0.004
	beat := &trackBacktest{Signals: 18, Excess: 0.031, BaseRet: &base}
	ret := 0.012
	live := job.TrackLiveAgainst(job.TrackLive{N: 32, AvgRet: &ret}, beat.BaseRet)
	if got := timingPushLine(beat, live, 20); got != "回测 18 次，20 日平均跑赢随机买入 3.1%；上线 32 次，20 日平均跑赢随机买入 0.8%" {
		t.Fatalf("beating = %q", got)
	}
	if got := timingPushLine(nil, job.TrackLive{N: 32, AvgRet: &ret}, 20); got != "暂无回测；上线 32 次，暂无随机买入基线可比" {
		t.Fatalf("no base = %q", got)
	}
	if got := timingPushLine(nil, job.TrackLive{N: 3}, 20); got != "暂无回测；上线到期 3/30" {
		t.Fatalf("no backtest = %q", got)
	}
	for _, bad := range []string{"建议", "胜率", "战绩"} {
		if strings.Contains(timingPushLine(lag, job.TrackLive{}, 20), bad) {
			t.Fatalf("push line contains %q", bad)
		}
	}
}

// V13：从头到尾空仓的方案回测（全市场日线、估值还没补齐时常见）在总表和战绩条里都不当回测成绩，并说明原因。
func TestPresetBacktestWithoutPicksIsNotATrackRecord(t *testing.T) {
	h, st := newTestServerStore(t)
	ck := testAdminCookies(t, h)
	empty, _ := json.Marshal(job.PresetBacktest{DataVersion: testScreenerVersion(t, st), Preset: "big-value", Factor: "value", From: "2023-12-11", To: "2026-12-10",
		BenchCAGR: 0.055, ExcessCAGR: -0.055, Rebalances: 36, Universe: 5000, Version: job.PresetBacktestVersion, ComputedAt: "2026-12-10T10:00:00Z"})
	if err := st.SetSetting(t.Context(), "track.backtest.screener.big-value", string(empty)); err != nil {
		t.Fatal(err)
	}
	w := do(h, http.MethodGet, "/api/track-record/overview", "", ck, "")
	var overview trackOverviewResponse
	if err := json.Unmarshal(w.Body.Bytes(), &overview); w.Code != http.StatusOK || err != nil {
		t.Fatalf("overview: %d %s (%v)", w.Code, w.Body, err)
	}
	found := false
	for _, row := range overview.Rows {
		if row.Kind == store.SignalScreener && row.Subject == "big-value" {
			found = true
			if row.Key != "screener:big-value" || row.Backtest.Available || row.Backtest.AvgExcess != nil || row.Backtest.Verdict != btNone ||
				!strings.Contains(row.Backtest.Note, "一只股票也没选出") {
				t.Fatalf("empty-pick row = %+v", row.Backtest)
			}
		}
	}
	if !found {
		t.Fatal("overview missing big-value")
	}
	w = do(h, http.MethodGet, "/api/track-record?kind=screener&subject=big-value", "", ck, "")
	var rec trackRecordResponse
	if err := json.Unmarshal(w.Body.Bytes(), &rec); w.Code != http.StatusOK || err != nil || rec.Backtest != nil ||
		rec.Verdict != verdictInsufficient || !strings.Contains(rec.Reason, "一只股票也没选出") {
		t.Fatalf("track record: %d %s (%v)", w.Code, w.Body, err)
	}
}

// 有足够样本的方案回测：总表里是同条件同排序回测、按期计样本、年化超额、结论跑赢；战绩条带上调仓次数、选出股票的次数和原样方案。
func TestPresetBacktestCarriesReplayableSpec(t *testing.T) {
	h, st := newTestServerStore(t)
	ck := testAdminCookies(t, h)
	p, _ := screen.FindPreset("big-value")
	spec, _ := job.PresetBacktestSpec(p, "2023-12-11", "2026-12-10")
	ok, _ := json.Marshal(job.PresetBacktest{Days: 750, DataVersion: testScreenerVersion(t, st), Preset: p.ID, Factor: p.Factor, From: "2023-12-12", To: "2026-12-10", CAGR: 0.08,
		BenchCAGR: 0.055, ExcessCAGR: 0.025, MaxDD: -0.21, Rebalances: 37, Picked: 35, Eligible: 35, Universe: 5000, Spec: &spec,
		Version: job.PresetBacktestVersion, ComputedAt: "2026-12-10T10:00:00Z"})
	if err := st.SetSetting(t.Context(), "track.backtest.screener.big-value", string(ok)); err != nil {
		t.Fatal(err)
	}
	w := do(h, http.MethodGet, "/api/track-record/overview", "", ck, "")
	var overview trackOverviewResponse
	if err := json.Unmarshal(w.Body.Bytes(), &overview); w.Code != http.StatusOK || err != nil {
		t.Fatalf("overview: %d %s (%v)", w.Code, w.Body, err)
	}
	for _, row := range overview.Rows {
		if row.Subject == "big-value" {
			bt := row.Backtest
			if !bt.Available || bt.Approx || !bt.Annual || bt.Unit != "期" || bt.N != 37 || bt.Verdict != btWin || bt.Baseline != "沪深300 全收益（含分红）" ||
				bt.AvgExcess == nil || !near(*bt.AvgExcess, 0.025) {
				t.Fatalf("preset backtest = %+v", bt)
			}
		}
	}
	w = do(h, http.MethodGet, "/api/track-record?kind=screener&subject=big-value", "", ck, "")
	var rec trackRecordResponse
	if err := json.Unmarshal(w.Body.Bytes(), &rec); w.Code != http.StatusOK || err != nil || rec.Backtest == nil {
		t.Fatalf("track record: %d %s (%v)", w.Code, w.Body, err)
	}
	bt := rec.Backtest
	if bt.Periods != 37 || bt.Picked != 35 || bt.Spec == nil || bt.Spec.From != "2023-12-11" || bt.Spec.PresetID != p.ID || bt.Spec.ExcludeST || len(bt.Spec.Weights) != 0 ||
		bt.Spec.Screen == nil || bt.Spec.Screen.PEMax == nil || *bt.Spec.Screen.PEMax != 15 {
		t.Fatalf("backtest = %+v spec = %+v", bt, bt.Spec)
	}
}

// v6-W3（评审第 1 条）：择时行满 30 个到期样本后，上线一段和回测同一口径——平均超额 = 方向化收益 − 随机买入基线；
// 回测不可用（基线拿不到）时不给跑赢 / 跑输，结论 unknown，平均超额留空。
func TestTrackOverviewTimingLiveAgainstRandomBuy(t *testing.T) {
	ret := 0.012
	raw := job.TrackLive{Count: 30, N: 30, AvgRet: &ret}
	base := 0.015
	lv := liveOverviewStats(job.TrackLiveAgainst(raw, &base), true, 20, store.SignalTiming)
	if lv.AvgExcess == nil || !near(*lv.AvgExcess, -0.003) || lv.Verdict != job.TrackLiveLose || !strings.Contains(lv.ExcessOf, "减去任意一天买入的平均收益") {
		t.Fatalf("timing live vs base = %+v", lv)
	}
	if lv := liveOverviewStats(raw, true, 20, store.SignalTiming); lv.AvgExcess != nil || lv.Verdict != job.TrackLiveUnknown {
		t.Fatalf("timing live without base = %+v", lv)
	}

	// 接口：空库没有温度计历史（回测不可用），30 个到期的正式择时样本 → unknown，不拿方向化收益冒充超额
	h, st := newTestServerStore(t)
	ck := testAdminCookies(t, h)
	ctx := t.Context()
	p, err := st.ActiveParams(ctx, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	var outcomes []store.SignalOutcome
	for i := 0; i < job.TrackMinSamples; i++ {
		payload, _ := json.Marshal(map[string]any{"type": engine.EvSellPeak, "side": -1, "observe": false})
		id, _, err := st.AppendSignal(ctx, store.SignalRecord{Kind: store.SignalTiming, Subject: "CN", EmittedAt: time.Date(2026, 10, 9, 9, 0, 0, 0, time.UTC),
			TradeDate: "2026-10-09", ParamsVersion: p.Version(), DedupKey: "t30:" + strconv.Itoa(i), Payload: payload})
		if err != nil {
			t.Fatal(err)
		}
		outcomes = append(outcomes, store.SignalOutcome{SignalID: id, Horizon: 20, EntryDate: "2026-10-12", ExitDate: "2026-11-09", Ret: 0.01, MaxDD: -0.02})
	}
	if err := st.SaveSignalOutcomes(ctx, outcomes, time.Now()); err != nil {
		t.Fatal(err)
	}
	w := do(h, http.MethodGet, "/api/track-record/overview", "", ck, "")
	var resp trackOverviewResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); w.Code != http.StatusOK || err != nil {
		t.Fatalf("overview: %d %s (%v)", w.Code, w.Body, err)
	}
	for _, row := range resp.Rows {
		if row.Kind != store.SignalTiming {
			continue
		}
		if row.Live.Matured != 30 || row.Live.Verdict != job.TrackLiveUnknown || row.Live.AvgExcess != nil || !resp.AnyMatured {
			t.Fatalf("timing row without base = %+v", row.Live)
		}
		return
	}
	t.Fatal("no timing row")
}

func TestTrackOverviewEventCoverage(t *testing.T) {
	h, st := newTestServerStore(t)
	ctx := t.Context()
	start := time.Date(2026, 11, 2, 2, 0, 0, 0, time.UTC)
	var outcomes []store.SignalOutcome
	for i := range 30 {
		id, _, err := st.AppendSignal(ctx, store.SignalRecord{Kind: store.SignalUnusual, Subject: "600519",
			TradeDate: "2026-11-02", EmittedAt: start.Add(time.Duration(i) * time.Minute), DedupKey: strconv.Itoa(i)})
		if err != nil {
			t.Fatal(err)
		}
		outcomes = append(outcomes, store.SignalOutcome{SignalID: id, Horizon: 5, EntryDate: "2026-11-02", ExitDate: "2026-11-09", Excess: new(-0.004)})
	}
	if err := st.SaveSignalOutcomes(ctx, outcomes, start.AddDate(0, 0, 7)); err != nil {
		t.Fatal(err)
	}
	w := do(h, http.MethodGet, "/api/track-record/overview?horizon=5", "", testAdminCookies(t, h), "")
	var resp trackOverviewResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	for _, row := range resp.Rows {
		if row.Kind == store.SignalUnusual {
			lv := row.Live
			if lv.Matured != 30 || lv.EntryDays != 1 || lv.Verdict != job.TrackLiveLose || lv.AvgExcess == nil || !near(*lv.AvgExcess, -0.004) {
				t.Fatalf("同一天达到展示门槛，超额仍按事件平均 %+v", lv)
			}
			return
		}
	}
	t.Fatal("缺少异动行")
}

func TestTrackOverviewPositionHitCounts(t *testing.T) {
	h, st := newTestServerStore(t)
	ctx := t.Context()
	p, err := st.ActiveParams(ctx, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	var outcomes []store.SignalOutcome
	for i := range 33 {
		d := time.Date(2026, 9, 1+i, 8, 0, 0, 0, time.UTC)
		id, _, err := st.AppendSignal(ctx, store.SignalRecord{Kind: store.SignalPosition, Subject: "CN",
			EmittedAt: d, TradeDate: d.Format(time.DateOnly), ParamsVersion: p.Version(), DedupKey: "pos" + strconv.Itoa(i)})
		if err != nil {
			t.Fatal(err)
		}
		o := store.SignalOutcome{SignalID: id, Horizon: 5, EntryDate: d.Format(time.DateOnly), ExitDate: d.AddDate(0, 0, 7).Format(time.DateOnly)}
		if i < 30 { // 另三次仓位中性，不参与方向判断。
			o.Hit = new(i < 11)
		}
		outcomes = append(outcomes, o)
	}
	if err := st.SaveSignalOutcomes(ctx, outcomes, time.Now()); err != nil {
		t.Fatal(err)
	}
	w := do(h, http.MethodGet, "/api/track-record/overview?horizon=5", "", testAdminCookies(t, h), "")
	var resp struct {
		Rows []struct {
			Kind string
			Live struct{ Matured, HitN, Hits int }
		}
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil || w.Code != http.StatusOK {
		t.Fatalf("overview: %d %v", w.Code, err)
	}
	for _, row := range resp.Rows {
		if row.Kind == store.SignalPosition {
			if lv := row.Live; lv.Matured != 33 || lv.HitN != 30 || lv.Hits != 11 {
				t.Fatalf("上线仓位应有 33 次到期，30 次参与，11 次命中，得到 %+v", lv)
			}
			return
		}
	}
	t.Fatal("没有仓位建议")
}
