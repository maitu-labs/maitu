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

func TestTrackTier(t *testing.T) {
	lagging, beating := f64(-0.025), f64(0.01)
	liveUp := job.TrackLive{N: 40, AvgExcess: f64(0.004)}
	liveDown := job.TrackLive{N: 40, AvgExcess: f64(-0.004)}
	liveRetOnly := job.TrackLive{N: 40, AvgRet: f64(0.02)}
	cases := []struct {
		name       string
		bt         *float64
		live       job.TrackLive
		sufficient bool
		want       string
	}{
		{"backtest lags, no live", lagging, job.TrackLive{}, false, tierAvoid},
		{"backtest lags even if live beats", lagging, liveUp, true, tierAvoid},
		{"backtest beats, live insufficient", beating, job.TrackLive{Count: 5}, false, tierWatch},
		{"backtest beats, live beats", beating, liveUp, true, tierTrust},
		{"backtest beats, live lags", beating, liveDown, true, tierAvoid},
		{"no backtest, no samples", nil, job.TrackLive{}, false, tierWatch},
		{"no backtest, live beats", nil, liveUp, true, tierTrust},
		{"no backtest, live return only", nil, liveRetOnly, true, tierTrust},
		{"no backtest, live lags", nil, liveDown, true, tierAvoid},
	}
	for _, c := range cases {
		got, reason := trackTier(c.bt, c.live, c.sufficient)
		if got != c.want || reason == "" {
			t.Errorf("%s: tier=%s reason=%q, want %s", c.name, got, reason, c.want)
		}
	}
}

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
		// 只有择时信号一行有推送开关，默认开（方案 0.5 C1）
		if want := row.Kind == store.SignalTiming; row.Push.Configurable != want || row.Push.Enabled != want || row.Push.Master {
			t.Fatalf("push = %+v for %s", row.Push, row.Kind)
		}
		// 旧字段保留一个版本、值照旧
		if row.Tier != tierWatch || row.TierReason == "" {
			t.Fatalf("legacy tier = %+v", row)
		}
		if (row.Kind == store.SignalPosition || row.Kind == store.SignalTiming) != row.Live.Versioned {
			t.Fatalf("versioned = %+v", row)
		}
	}
	for _, kind := range append(store.SignalKinds, store.SignalNewsAI) {
		if !kinds[kind] {
			t.Fatalf("missing kind %s", kind)
		}
	}
	if resp.Counts[tierWatch] != len(resp.Rows) {
		t.Fatalf("legacy counts = %v rows = %d", resp.Counts, len(resp.Rows))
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
	// 只算 12-03 那条正式底部信号：5 个交易日后是 12-10（周四）
	if lv := timing.Live; lv.Recorded != 1 || lv.Observed != 2 || lv.Since != "2026-12-03" || lv.FirstDue != "2026-12-10" || lv.Verdict != job.TrackLiveCollecting {
		t.Fatalf("timing live = %+v", lv)
	}
	if timing.LiveCount != 1 {
		t.Fatalf("legacy liveCount = %d", timing.LiveCount)
	}
	if resp.LiveSince != "2026-12-01" || resp.FirstDue != "2026-12-10" || resp.AnyMatured {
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
	beat := &trackBacktest{Signals: 18, Excess: 0.031}
	ret := 0.012
	if got := timingPushLine(beat, job.TrackLive{N: 32, AvgRet: &ret}, 20); got != "回测 18 次，20 日平均跑赢随机买入 3.1%；上线 32 次，20 日平均方向化收益 +1.2%" {
		t.Fatalf("beating = %q", got)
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
	empty, _ := json.Marshal(job.PresetBacktest{Preset: "big-value", Factor: "value", From: "2023-12-11", To: "2026-12-10",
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

// 有足够样本的方案回测：总表里是近似回测、按期计样本、年化超额、结论跑赢；战绩条带上调仓次数、选出股票的次数和原样方案。
func TestPresetBacktestCarriesReplayableSpec(t *testing.T) {
	h, st := newTestServerStore(t)
	ck := testAdminCookies(t, h)
	p, _ := screen.FindPreset("big-value")
	spec, _ := job.PresetBacktestSpec(p, "2023-12-11", "2026-12-10")
	ok, _ := json.Marshal(job.PresetBacktest{Preset: p.ID, Factor: p.Factor, From: "2023-12-12", To: "2026-12-10", CAGR: 0.08,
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
			if !bt.Available || !bt.Approx || !bt.Annual || bt.Unit != "期" || bt.N != 37 || bt.Verdict != btWin || bt.Baseline != "沪深300" ||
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
	if bt.Periods != 37 || bt.Picked != 35 || bt.Spec == nil || bt.Spec.From != "2023-12-11" || bt.Spec.Weights["value"] != 100 ||
		bt.Spec.Screen == nil || bt.Spec.Screen.PEMax == nil || *bt.Spec.Screen.PEMax != 15 {
		t.Fatalf("backtest = %+v spec = %+v", bt, bt.Spec)
	}
}
