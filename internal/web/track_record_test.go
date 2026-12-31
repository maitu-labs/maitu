package web

import (
	"encoding/json"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"market-thermometer/internal/backtest"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/engine"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/screen"
	"market-thermometer/internal/store"
)

func TestTrackRecordEndpoint(t *testing.T) {
	h, st := newTestServerStore(t)
	ck := testAdminCookies(t, h)
	for _, path := range []string{"/api/track-record", "/api/track-record?kind=nope", "/api/track-record?kind=position&horizon=7"} {
		if w := do(h, http.MethodGet, path, "", ck, ""); w.Code != http.StatusBadRequest {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body)
		}
	}
	// 空库：没有回测、没有上线记录，verdict 为 insufficient，不报错
	w := do(h, http.MethodGet, "/api/track-record?kind=position", "", ck, "")
	var resp trackRecordResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); w.Code != http.StatusOK || err != nil {
		t.Fatalf("position: %d %s (%v)", w.Code, w.Body, err)
	}
	if resp.Subject != "CN" || resp.Horizon != 20 || resp.Backtest != nil || resp.Reason == "" || resp.Verdict != verdictInsufficient || resp.Sufficient || resp.Live.Count != 0 || resp.MinSamples != job.TrackMinSamples {
		t.Fatalf("empty position = %+v", resp)
	}
	// 复评 P2-10：核心历史没补齐时不出回测数字，写“历史数据补齐后计算”
	if resp.Reason != trackHistoryPending {
		t.Fatalf("empty position reason = %q", resp.Reason)
	}
	// 上线记录只有次数（样本不足不出比率）
	now := time.Date(2026, 11, 20, 2, 0, 0, 0, time.UTC)
	for i, d := range []string{"2026-11-18", "2026-11-19"} {
		id, _, err := st.AppendSignal(t.Context(), store.SignalRecord{Kind: store.SignalNews, Subject: "600519", EmittedAt: now, TradeDate: d, DedupKey: "news:" + d})
		if err != nil {
			t.Fatal(err)
		}
		excess := 0.01 * float64(i+1)
		if err := st.SaveSignalOutcomes(t.Context(), []store.SignalOutcome{{SignalID: id, Horizon: 5, EntryDate: d, ExitDate: d, Ret: 0.02, Excess: &excess}}, now); err != nil {
			t.Fatal(err)
		}
	}
	w = do(h, http.MethodGet, "/api/track-record?kind=news&subject=600519&horizon=5", "", ck, "")
	resp = trackRecordResponse{}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); w.Code != http.StatusOK || err != nil {
		t.Fatalf("news: %d %s (%v)", w.Code, w.Body, err)
	}
	if resp.Live.Count != 2 || resp.Live.N != 2 || resp.Live.EntryDays != 2 || resp.Live.AvgRet != nil || resp.Live.Since != "2026-11-18" || resp.Verdict != verdictInsufficient || resp.Backtest != nil {
		t.Fatalf("news = %+v", resp)
	}
	// 选股预设：回测还没算出来时说明原因
	w = do(h, http.MethodGet, "/api/track-record?kind=screener&subject=garp", "", ck, "")
	resp = trackRecordResponse{}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); w.Code != http.StatusOK || err != nil || resp.Backtest != nil || resp.Reason == "" {
		t.Fatalf("screener: %d %s (%v)", w.Code, w.Body, err)
	}
}

func f64(v float64) *float64 { return &v }

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func TestTrackVerdictFollowsBacktest(t *testing.T) {
	res := backtest.Result{From: "2014-01-02", To: "2026-11-30", Strategies: []backtest.Strategy{
		{Name: "layered", CAGR: 0.036, TotalRet: 0.579, MaxDD: -0.238},
		{Name: "valuation", CAGR: 0.061, TotalRet: 1.17, MaxDD: -0.30},
		{Name: "hold", CAGR: 0.045},
	}, Config: backtest.Config{From: "2014-01-01", CostBps: 5, ExecLag: 1}}
	bt, reason := positionBacktest(res)
	if reason != "" || bt == nil || bt.Strategy.Label != "估值底仓 + 温度加减仓" || bt.Baseline.Label != "只看估值" || bt.Hold == nil {
		t.Fatalf("position backtest = %+v %q", bt, reason)
	}
	if !near(bt.Excess, -0.025) {
		t.Fatalf("excess = %v", bt.Excess)
	}
	// 跑输估值基线：即使上线样本充足且为正，也以回测为准
	live := job.TrackLive{AvgExcess: f64(0.02)}
	if v := trackVerdict(bt, live, true); v != verdictLags {
		t.Fatalf("verdict = %s", v)
	}
	res.Strategies[0].CAGR = 0.07
	bt, _ = positionBacktest(res)
	if v := trackVerdict(bt, job.TrackLive{}, false); v != verdictBeats {
		t.Fatalf("verdict beats = %s", v)
	}
	// 没有回测：上线样本充足时看平均超额，否则 insufficient
	if v := trackVerdict(nil, job.TrackLive{AvgExcess: f64(-0.01)}, true); v != verdictLags {
		t.Fatalf("live lags = %s", v)
	}
	if v := trackVerdict(nil, job.TrackLive{AvgRet: f64(0.01)}, true); v != verdictBeats {
		t.Fatalf("live beats = %s", v)
	}
	if v := trackVerdict(nil, job.TrackLive{AvgExcess: f64(0.5)}, false); v != verdictInsufficient {
		t.Fatalf("insufficient = %s", v)
	}
	if _, reason := positionBacktest(backtest.Result{}); reason == "" {
		t.Fatal("missing strategies should explain")
	}
	// V14b：规则已是“只看估值”时，战绩取估值档曲线、对照买入持有（不拿规则和它自己比）
	res.Config.Position.Rule = engine.PositionRuleValuation
	bt, reason = positionBacktest(res)
	if reason != "" || bt.Strategy.Name != "valuation" || bt.Baseline.Name != "hold" || bt.Baseline.Label != "买入持有" || !near(bt.Excess, 0.061-0.045) {
		t.Fatalf("valuation rule backtest = %+v %q", bt, reason)
	}
}

func TestTimingBacktestDirectionalEdge(t *testing.T) {
	res := backtest.Result{Config: backtest.Config{Horizons: []int{1, 5, 20, 60}},
		BaseRate: []backtest.HStat{{}, {}, {N: 1000, Mean: f64(0.01)}, {}},
		Groups: []backtest.Group{
			{Source: "thermometer", Side: 1, Period: "all", Horizons: []backtest.HStat{{}, {}, {N: 3, Mean: f64(0.04), WinRate: f64(1)}, {}}},
			{Source: "thermometer", Side: -1, Period: "all", Horizons: []backtest.HStat{{}, {}, {N: 1, Mean: f64(0.03), WinRate: f64(0)}, {}}},
			{Source: "thermometer", Side: 1, Period: "out", Horizons: []backtest.HStat{{}, {}, {N: 9, Mean: f64(-1)}, {}}},
			{Source: "valuation", Side: 1, Period: "all", Horizons: []backtest.HStat{{}, {}, {N: 9, Mean: f64(-1)}, {}}},
		}}
	bt, reason := timingBacktest(res, 20)
	if reason != "" || bt.Signals != 4 {
		t.Fatalf("timing = %+v %q", bt, reason)
	}
	// 底部 3 次 +4%（基线 +1%）、顶部 1 次 +3%（看跌却涨）：方向化收益 (0.12-0.03)/4，超额 (0.12-0.03)/4 − 0.01
	if !near(*bt.AvgRet, 0.0225) || !near(bt.Excess, 0.0125) || !near(*bt.HitRate, 0.75) || !near(*bt.BaseRet, 0.01) {
		t.Fatalf("timing stats = %+v avg=%v hit=%v", bt, *bt.AvgRet, *bt.HitRate)
	}
	if _, reason := timingBacktest(res, 60); reason == "" {
		t.Fatal("missing base rate should explain")
	}
}

// v4 P18（复评 P2-10）：核心历史缺或只有零星几天（空库初始化时只先拿到近几天）时不出回测数字。
func TestCoreHistoryCovers(t *testing.T) {
	in := func(role market.Role, status, first string) job.CoreInput {
		return job.CoreInput{Role: role, Status: status, First: first}
	}
	full := []job.CoreInput{
		in(market.RoleClose, job.InputOK, "2005-01-04"), in(market.RolePE, job.InputOK, "2011-06-28"), in(market.RoleBondY10, job.InputStale, "2005-01-04"),
		in(market.RoleBreadth, job.InputMissing, ""), in(market.RoleMarginBuy, job.InputDisabled, ""),
	}
	if !coreHistoryCovers(full) {
		t.Fatal("full history (stale latest is fine) must cover the backtest window")
	}
	for name, bad := range map[string]job.CoreInput{
		"short":   in(market.RolePE, job.InputShort, "2026-12-01"),
		"missing": in(market.RoleBondY10, job.InputMissing, ""),
	} {
		list := append(append([]job.CoreInput(nil), full[:1]...), bad)
		if coreHistoryCovers(list) {
			t.Fatalf("%s history must not count as covered", name)
		}
	}
	// 回填起点设得比回测起点晚（历史从 2019 年开始）：照常给回测
	if !coreHistoryCovers([]job.CoreInput{in(market.RoleClose, job.InputOK, "2019-03-01"), in(market.RolePE, job.InputOK, "2019-03-01")}) {
		t.Fatal("a later backfill start must not block the backtest forever")
	}
	if coreHistoryCovers(nil) {
		t.Fatal("no inputs must not count as covered")
	}
}

func TestTimingPeakUsesSameBaselineForLiveAndBacktest(t *testing.T) {
	res := backtest.Result{Config: backtest.Config{Horizons: []int{20}}, BaseRate: []backtest.HStat{{Mean: f64(.02)}},
		Groups: []backtest.Group{{Source: "thermometer", Period: "all", Side: -1, Horizons: []backtest.HStat{{N: job.TrackMinSamples, Mean: f64(-.01)}}}}}
	bt, reason := timingBacktest(res, 20)
	live := job.TrackLiveAgainst(job.TrackLive{N: job.TrackMinSamples, AvgRet: f64(.01)}, f64(.02))
	if reason != "" || bt == nil || !near(bt.Excess, -.01) || live.AvgExcess == nil || !near(bt.Excess, *live.AvgExcess) || timingOverviewStats(res, "", 20).Verdict != btLose {
		t.Fatalf("bt=%+v reason=%s live=%+v", bt, reason, live)
	}
}

func TestPresetTracksBatch(t *testing.T) {
	h, st := newTestServerStore(t)
	ck := testAdminCookies(t, h)
	ctx := t.Context()
	now := time.Now()
	for i := range job.TrackMinSamples + 1 {
		id, _, err := st.AppendSignal(ctx, store.SignalRecord{Kind: store.SignalScreener, Subject: "ma200-up", EmittedAt: now,
			TradeDate: "2026-12-01", DedupKey: "batch:" + strconv.Itoa(i)})
		if err != nil {
			t.Fatal(err)
		}
		if i < job.TrackMinSamples {
			if err := st.SaveSignalOutcomes(ctx, []store.SignalOutcome{
				{SignalID: id, Horizon: 20, EntryDate: "2026-12-01", ExitDate: "2026-12-25", Ret: 0.1, Excess: f64(0.01)},
				{SignalID: id, Horizon: 5, EntryDate: "2026-12-01", ExitDate: "2026-12-08", Ret: -0.2},
			}, now); err != nil {
				t.Fatal(err)
			}
		}
	}
	p, _ := screen.FindPreset("ma200-up")
	spec, _ := job.PresetBacktestSpec(p, "2023-12-11", "2026-12-10")
	raw, _ := json.Marshal(job.PresetBacktest{Days: 750, DataVersion: testScreenerVersion(t, st), Preset: p.ID, Version: job.PresetBacktestVersion, Spec: &spec, From: spec.From, To: spec.To,
		Warnings: []string{"缺前收"}, Rebalances: 37, Picked: 37, Eligible: 37, CAGR: 0.1, BenchCAGR: 0.08, ExcessCAGR: 0.02})
	if err := st.SetSettings(ctx, map[string]string{
		"track.backtest.screener.ma200-up": string(raw),
		"track.backtest.screener.garp":     "{",
		"track.backtest.screener.deep-pb":  `{"preset":"deep-pb","version":4,"eligible":37,"picked":37,"from":"2023-01-01"}`,
	}); err != nil {
		t.Fatal(err)
	}
	w := do(h, http.MethodGet, "/api/track-record/presets", "", ck, "")
	var rows map[string]presetTrack
	if err := json.Unmarshal(w.Body.Bytes(), &rows); w.Code != http.StatusOK || err != nil || len(rows) != len(screen.Presets) {
		t.Fatalf("batch: %d %s (%v)", w.Code, w.Body, err)
	}
	r := rows[p.ID]
	if r.HistoryStatus != "pending" || rows["etf-mom"].HistoryStatus != "" {
		t.Fatalf("只应等待能回测的股票方案 %+v", rows)
	}
	if r.Status != "matched" || r.Backtest == nil || len(r.Backtest.Warnings) != 1 || r.Backtest.Warnings[0] != "缺前收" || r.Backtest.Excess != 0.02 || !r.Sufficient || r.Live.N != job.TrackMinSamples ||
		r.Live.Count != job.TrackMinSamples+1 || r.Live.AvgExcess == nil || !near(*r.Live.AvgExcess, 0.01) || rows["garp"].Status != "error" ||
		rows["deep-pb"].Backtest != nil || rows["deep-pb"].Status != "pending" || rows["etf-mom"].Status != "unsupported" || rows["big-value"].Live.Count != 0 {
		t.Fatal(w.Body.String())
	}
}

func testScreenerVersion(t *testing.T, st *store.Store) string {
	t.Helper()
	v, err := st.ScreenerBacktestVersion(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestPresetTie(t *testing.T) {
	for _, x := range []float64{-0.001, -0.0005, 0, 0.0005, 0.05 - 0.049} {
		if !presetTied(x) || trackVerdict(&trackBacktest{Kind: store.SignalScreener, Excess: x}, job.TrackLive{}, false) != verdictTie {
			t.Fatalf("应算持平 %v", x)
		}
	}
	if presetTied(-.00101) || presetTied(.00101) {
		t.Fatal("不能扩大持平范围")
	}
}

func TestPresetDataVersionExpiresOnSameDay(t *testing.T) {
	_, st := newTestServerStore(t)
	ctx := t.Context()
	p, _ := screen.FindPreset("big-value")
	spec, _ := job.PresetBacktestSpec(p, "2023-12-25", "2026-12-25")
	b := job.PresetBacktest{Days: 750, Preset: p.ID, Spec: &spec, Version: job.PresetBacktestVersion, DataVersion: testScreenerVersion(t, st) + "|123|2026-01-01T00:00:00Z", From: spec.From, To: spec.To, ExcessCAGR: .001, Picked: 36, Eligible: 35}
	if got := presetOverviewStats(&b); !got.Available || got.Verdict != btTie {
		t.Fatal(got)
	}
	raw, _ := json.Marshal(b)
	if err := st.SetSetting(ctx, "track.backtest.screener.big-value", string(raw)); err != nil {
		t.Fatal(err)
	}
	if old, err := job.CachedPresetBacktest(ctx, st, p.ID); err != nil || old == nil || old.Preset != p.ID {
		t.Fatalf("旧版摘要的全收益抓取时间不应让它失效: %+v %v", old, err)
	}
	if err := st.SetSetting(ctx, "screener.data_version", "10001"); err != nil {
		t.Fatal(err)
	}
	one, err := job.CachedPresetBacktest(ctx, st, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	all, err := job.CachedPresetBacktests(ctx, st)
	if err != nil {
		t.Fatal(err)
	}
	for _, cur := range []*job.PresetBacktest{one, all[p.ID]} {
		if ok, why := cur.Usable(); ok || why != store.ErrMarketChanging.Error() {
			t.Fatal(ok, why)
		}
		if got := presetOverviewStats(cur); !got.Available || !got.Updating || got.To != spec.To {
			t.Fatalf("只供展示的上次成绩丢了 %+v", got)
		}
	}
}

func TestWatchworthyMissingBenchmark(t *testing.T) {
	srv, _, st := newTestServerWithStore(t)
	t.Cleanup(srv.Close)
	ctx := t.Context()
	now := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	p, _ := screen.FindPreset("big-value")
	spec, _ := job.PresetBacktestSpec(p, "2023-12-25", "2026-12-25")
	raw, _ := json.Marshal(job.PresetBacktest{Preset: p.ID, Spec: &spec, Version: job.PresetBacktestVersion, DataVersion: testScreenerVersion(t, st),
		From: spec.From, To: spec.To, Days: 750, Rebalances: 37, Picked: 37, Eligible: 37, ExcessCAGR: .02})
	if err := st.SetSetting(ctx, "track.backtest.screener."+p.ID, string(raw)); err != nil {
		t.Fatal(err)
	}
	var outcomes []store.SignalOutcome
	for i := range job.TrackMinSamples + 1 {
		id, _, err := st.AppendSignal(ctx, store.SignalRecord{Kind: store.SignalScreener, Subject: p.ID, EmittedAt: now,
			TradeDate: "2026-12-01", DedupKey: strconv.Itoa(i), Payload: json.RawMessage(`{"codes":["600000"]}`)})
		if err != nil {
			t.Fatal(err)
		}
		outcomes = append(outcomes, store.SignalOutcome{SignalID: id, Horizon: 20, EntryDate: "2026-12-02", ExitDate: "2026-12-30", MissingTotalReturn: i == 0, Excess: f64(.01)})
	}
	for _, n := range []int{0, job.TrackMinSamples} {
		if err := st.SaveSignalOutcomes(ctx, outcomes[:n+1], now.AddDate(0, 0, 29)); err != nil {
			t.Fatal(err)
		}
		ready, _, _ := srv.watchPresets(ctx)
		if len(ready) != 1 || ready[0].track.LiveN != n || !strings.Contains(ready[0].track.LiveNote, "全收益") || ready[0].track.LiveExcess != nil {
			t.Fatalf("缺基准时只说明原因，已有 %d 次有效样本：%+v", n, ready)
		}
	}
	outcomes[1].Excess = f64(-.5)
	if err := st.SaveSignalOutcomes(ctx, outcomes, now.AddDate(0, 0, 29)); err != nil {
		t.Fatal(err)
	}
	if ready, _, _ := srv.watchPresets(ctx); len(ready) != 0 {
		t.Fatal("缺基准也不能放宽已满 30 次的负超额淘汰条件")
	}
}

func TestPresetTracksPartialClose(t *testing.T) {
	srv, h, st := newTestServerWithStore(t)
	t.Cleanup(srv.Close)
	ck := testAdminCookies(t, h)
	ctx, now := t.Context(), time.Date(2026, 12, 28, 16, 0, 0, 0, time.UTC)
	const prev, today = "2026-12-25", "2026-12-28"
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	p, _ := screen.FindPreset("big-value")
	save := func(to string, version int, excess float64) {
		spec, _ := job.PresetBacktestSpec(p, "2023-12-25", to)
		raw, err := json.Marshal(job.PresetBacktest{Preset: p.ID, Spec: &spec, Version: version, DataVersion: testScreenerVersion(t, st),
			From: spec.From, To: to, Days: 750, Rebalances: 37, Picked: 37, Eligible: 37, ExcessCAGR: excess})
		must(err)
		must(st.SetSetting(ctx, "track.backtest.screener."+p.ID, string(raw)))
	}
	read := func() presetTrack {
		w := do(h, http.MethodGet, "/api/track-record/presets", "", ck, "")
		var rows map[string]presetTrack
		must(json.Unmarshal(w.Body.Bytes(), &rows))
		return rows[p.ID]
	}
	save(prev, job.PresetBacktestVersion, 0.02)
	must(st.UpsertStockList(ctx, []ds.Stock{{Code: "600000", Kind: ds.KindStock}}, now))
	must(st.SaveStockBars(ctx, "fixture", map[string][]ds.StockBar{"600000": {{Date: today, Close: 11, Mult: 1}}}))
	_, err := st.UpsertPoints(ctx, ds.CNHS300Close, "fixture", []ds.Point{{Date: today, Value: 10}}, now)
	must(err)
	if r := read(); !strings.Contains(r.Benchmark, today) || r.Status != "matched" || r.Backtest == nil || r.Backtest.To != prev ||
		!r.Backtest.Updating || r.Backtest.Periods != 37 || r.HistoryStatus != "" {
		t.Fatalf("新日缺全收益不应撤掉旧区间 %+v", r)
	}
	_, _, err = st.AppendSignal(ctx, store.SignalRecord{Kind: store.SignalScreener, Subject: p.ID, EmittedAt: now,
		TradeDate: today, DedupKey: "partial", Payload: json.RawMessage(`{"codes":["600000"]}`)})
	must(err)
	type watchResult struct {
		Items    []watchItem
		Updating bool
		Reason   string
	}
	readWatch := func() (result watchResult) {
		must(json.Unmarshal(do(h, http.MethodGet, "/api/home/watchworthy", "", ck, "").Body.Bytes(), &result))
		return result
	}
	watch := readWatch()
	if len(watch.Items) != 1 || watch.Items[0].TradeDate != today || watch.Items[0].Track.To != prev || !watch.Items[0].Track.Updating {
		t.Fatalf("当日留档和回测截止日必须分开 %+v", watch)
	}
	if it := watch.Items[0]; it.NewEntry || it.Rank != 1 || !it.Track.LiveAvailable || it.Track.LiveN != 0 {
		t.Fatalf("首次留档没有新进，统计成功但还没有到期样本 %+v", it)
	}
	for _, kind := range []string{"", store.SignalScreener} {
		out, err := (aiToolBackend{s: srv}).TrackRecord(ctx, kind, 20)
		must(err)
		var bt map[string]any
		for _, row := range out.(map[string]any)["rows"].([]map[string]any) {
			if row["subject"] == p.ID {
				bt = row["backtest"].(map[string]any)
			}
		}
		if bt["updating"] != true || bt["to"] != prev || bt["verdict"] != nil || bt["avgExcessPct"] != nil {
			t.Fatalf("工具不能把过期回测当结论 %q %+v", kind, bt)
		}
	}
	save(prev, job.PresetBacktestVersion, -0.02)
	_, err = st.UpsertPoints(ctx, ds.CNHS300TRClose, "csindex", []ds.Point{{Date: today, Value: 20}}, now)
	must(err)
	if w := readWatch(); len(w.Items) != 0 || !w.Updating || !strings.Contains(w.Reason, "正在更新") {
		t.Fatalf("上次跑输被排除时也应继续等待 %+v", w)
	}
	save(today, job.PresetBacktestVersion, 0.02)
	if w := readWatch(); len(w.Items) != 1 || w.Updating || w.Items[0].Track.To != today {
		t.Fatalf("更新后应能重新入选并停止等待 %+v", w)
	}
	if r := read(); r.Backtest == nil || r.Backtest.To != today || r.Backtest.Updating || r.Benchmark != "" {
		t.Fatalf("新成绩应替换旧成绩 %+v", r)
	}
	save(prev, job.PresetBacktestVersion-1, 0.02)
	if r := read(); r.Backtest != nil || r.Status != "pending" || r.Reason != job.StrategyUpdatingText {
		t.Fatalf("旧规则仍要重算 %+v", r)
	}
	save(today, job.PresetBacktestVersion, 0.02)
	must(st.SetSetting(ctx, "screener.pending.other", "20261228"))
	if r := read(); r.Backtest == nil || !r.Backtest.Updating || r.Backtest.To != today {
		t.Fatalf("写入期间也应保留成绩 %+v", r)
	}
}

func TestPresetTracksWhileWriting(t *testing.T) {
	h, st := newTestServerStore(t)
	ck := testAdminCookies(t, h)
	if err := st.SetSetting(t.Context(), "screener.pending.other", "20200101"); err != nil {
		t.Fatal(err)
	}
	w := do(h, http.MethodGet, "/api/track-record/presets", "", ck, "")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "正在更新") {
		t.Fatalf("%d %.200s", w.Code, w.Body)
	}
}

func TestScreenerBenchmarkWindow(t *testing.T) {
	h, st := newTestServerStore(t)
	ck := testAdminCookies(t, h)
	ctx, now := t.Context(), time.Now()
	if err := st.UpsertStockList(ctx, []ds.Stock{{Code: "600000", Kind: ds.KindStock}}, now); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveStockBars(ctx, "fixture", map[string][]ds.StockBar{"600000": {{Date: "2024-12-31", Close: 11, Mult: 1}}}); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		day string
		gap bool
	}{{"2021-12-30", false}, {"2025-01-02", false}, {"2022-01-04", true}} {
		if _, err := st.UpsertPoints(ctx, ds.CNHS300Close, "fixture", []ds.Point{{Date: test.day, Value: 10}}, now); err != nil {
			t.Fatal(err)
		}
		for _, path := range []string{"/api/track-record/presets", "/api/multifactor/benchmark?screener=" + url.QueryEscape(`{"filters":{"kind":"stock"}}`)} {
			rec := do(h, http.MethodGet, path, "", ck, "")
			var rows map[string]presetTrack
			var progress job.TotalReturnProgress
			var msg string
			if strings.HasSuffix(path, "/presets") {
				if err := json.Unmarshal(rec.Body.Bytes(), &rows); err != nil {
					t.Fatal(err)
				}
				msg = rows["big-value"].Benchmark
			} else {
				if err := json.Unmarshal(rec.Body.Bytes(), &progress); err != nil {
					t.Fatal(err)
				}
				msg = progress.Screener
			}
			if rec.Code != 200 || (msg != "") != test.gap || test.gap && !strings.Contains(msg, test.day) {
				t.Fatalf("截止日应为 2024-12-31 %s %s %d %q", path, test.day, rec.Code, msg)
			}
		}
	}
}

func TestStrategyLiveComparableSamples(t *testing.T) {
	h, st := newTestServerStore(t)
	ck := testAdminCookies(t, h)
	ctx, now := t.Context(), time.Now()
	const key = "builtin:ma200"
	def, err := job.ResolveStrategy(ctx, st, key, now)
	if err != nil {
		t.Fatal(err)
	}
	const path = "/api/track-record?kind=strategy"
	for _, q := range []string{"", "&subject=cs:999"} {
		if w := do(h, http.MethodGet, path+q, "", ck, ""); w.Code != 400 && w.Code != 404 {
			t.Fatalf("missing strategy %s: %d", q, w.Code)
		}
	}
	read := func(days int) trackRecordResponse {
		t.Helper()
		w := do(h, http.MethodGet, path+"&subject="+key+"&horizon="+strconv.Itoa(days), "", ck, "")
		var resp trackRecordResponse
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &resp) != nil {
			t.Fatalf("get live: %d %s", w.Code, w.Body)
		}
		return resp
	}
	var results []store.SignalOutcome
	for i := range 32 {
		version, source := def.SpecVersion, store.SignalSourceLive
		if i == 30 {
			version = "previous"
		}
		if i == 31 {
			source = store.SignalSourceBacktest
		}
		id, _, err := st.AppendSignal(ctx, store.SignalRecord{Kind: store.SignalStrategy, Subject: key, ParamsVersion: version, Source: source,
			DedupKey: strconv.Itoa(i), EmittedAt: now, TradeDate: "2026-10-09"})
		if err != nil {
			t.Fatal(err)
		}
		hit := i%2 == 0
		for _, days := range []int{1, 5, 20, 60} {
			o := store.SignalOutcome{SignalID: id, Horizon: days, Ret: .02, Hit: &hit}
			switch days {
			case 1:
				o.Excess = f64(0)
				o.Hit = nil
			case 5:
				o.Excess = f64(-.01)
			case 20:
				if i >= 15 {
					o.Excess = f64(.01)
				}
			}
			results = append(results, o)
		}
	}
	if err := st.SaveSignalOutcomes(ctx, results, now); err != nil {
		t.Fatal(err)
	}
	for days, n := range map[int]int{20: 15, 60: 0} {
		r := read(days)
		if r.Live.N != 30 || r.Live.HitN != 30 || r.Live.Hits != 15 || r.Live.HitRate == nil || *r.Live.HitRate != .5 ||
			r.Live.ExcessN == nil || *r.Live.ExcessN != n || r.Sufficient || r.Live.AvgExcess != nil || r.Verdict != verdictInsufficient {
			t.Fatalf("%d days: %+v", days, r)
		}
		lv := liveOverviewStats(r.Live, r.Sufficient, days, store.SignalStrategy)
		if lv.ExcessN == nil || *lv.ExcessN != n || lv.HitRate == nil || *lv.HitRate != .5 || lv.AvgExcess != nil || lv.Verdict != job.TrackLiveCollecting {
			t.Fatalf("overview: %+v", lv)
		}
	}
	if r := read(1); !r.Sufficient || r.Live.AvgExcess == nil || *r.Live.AvgExcess != 0 || r.Live.HitRate != nil || r.Verdict != verdictTie {
		t.Fatalf("zero is comparable: %+v", r)
	}
	if r := read(5); !r.Sufficient || r.Verdict != verdictLags {
		t.Fatalf("loss: %+v", r)
	}
}
