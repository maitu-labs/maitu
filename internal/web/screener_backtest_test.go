package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"market-thermometer/internal/backtest"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/screen"
	"market-thermometer/internal/store"
)

func TestScreenerBacktestSpecFromFilters(t *testing.T) {
	spec, ranking, code, msg := sbtSpec(screenerBacktestRequest{
		Filters: map[string]string{"kind": "stock", "mvMin": "100", "divYieldMin": "3", "amtMin": "5000", "industry": "881389", "volRatioMin": "9"},
		Sort:    "divYieldTtm",
	}, "2026-12-11")
	if code != 0 {
		t.Fatalf("%d %s", code, msg)
	}
	if spec.From != "2023-12-11" || spec.To != "2026-12-11" || spec.TopN != 10 || spec.Rebalance != "monthly" || !spec.ExcludeST {
		t.Fatalf("spec %+v", spec)
	}
	if spec.MinAvgAmount != 5000 || spec.Screen == nil || spec.Screen.AmtMin != nil || spec.Screen.Kind != "" {
		t.Fatalf("amtMin must move to minAvgAmount and kind must be cleared: %+v %+v", spec, spec.Screen)
	}
	if spec.Screen.MVMin == nil || *spec.Screen.MVMin != 100 || spec.Screen.Industry != "881389" {
		t.Fatalf("screen %+v", spec.Screen)
	}
	if spec.Weights["dividend"] != 100 || len(spec.Weights) != 1 || !strings.Contains(ranking, "股息率") {
		t.Fatalf("weights %v ranking %q", spec.Weights, ranking)
	}
	if _, _, code, _ := sbtSpec(screenerBacktestRequest{Filters: map[string]string{"kind": "fund"}}, "2026-12-11"); code != http.StatusBadRequest {
		t.Fatalf("fund must be rejected, got %d", code)
	}
	// 同一日历修订号下，同一组条件同一数据日复用任务，数据日变了则新建。
	a, _, _, _ := sbtSpec(screenerBacktestRequest{Filters: map[string]string{"mvMin": "100"}}, "2026-12-11")
	b, _, _, _ := sbtSpec(screenerBacktestRequest{Filters: map[string]string{"mvMin": "100", "kind": "stock"}}, "2026-12-11")
	c, _, _, _ := sbtSpec(screenerBacktestRequest{Filters: map[string]string{"mvMin": "100"}}, "2026-12-12")
	if sbtID(a, 0, "v") != sbtID(b, 0, "v") || sbtID(a, 0, "v") == sbtID(c, 0, "v") {
		t.Fatal("job id must distinguish data dates for the same conditions")
	}
}

func TestScreenerBacktestWeights(t *testing.T) {
	w, label := sbtWeights(map[string]float64{"value": 50, "momentum": 50, "bogus": 10}, "mv")
	if len(w) != 2 || w["value"] != 50 || !strings.Contains(label, "综合打分") {
		t.Fatalf("%v %q", w, label)
	}
	w, label = sbtWeights(nil, "mv")
	if w["value"] != 30 || w["lowVol"] != 20 || !strings.Contains(label, "没有对应因子") {
		t.Fatalf("%v %q", w, label)
	}
	if w, _ := sbtWeights(nil, "pb"); w["pb"] != 100 {
		t.Fatalf("%v", w)
	}
}

func TestScreenerBacktestQueue(t *testing.T) {
	q := &screenerBacktestQueue{jobs: map[string]*screenerBacktestJob{}}
	now := time.Date(2026, 12, 11, 20, 0, 0, 0, time.UTC)
	j, start, err := q.submit("a", backtest.MultiFactorSpec{}, "r", "", now, false)
	if err != nil || !start || j.State != "queued" {
		t.Fatalf("%+v %v %v", j, start, err)
	}
	run := q.next(now)
	if run == nil || run.ID != "a" || q.next(now) != nil {
		t.Fatal("only one job runs at a time")
	}
	if _, start, _ := q.submit("b", backtest.MultiFactorSpec{}, "r", "", now, false); start {
		t.Fatal("worker already running; must not start another")
	}
	c, _, _ := q.submit("c", backtest.MultiFactorSpec{}, "r", "", now, false)
	if c.Position != 2 {
		t.Fatalf("position %d, want 2 (running a + queued b)", c.Position)
	}
	// 被新条件取代：排队中的撤掉，正在跑的不动。
	d, _, _ := q.submit("d", backtest.MultiFactorSpec{}, "r", "c", now, false)
	if _, ok := q.get("c", now); ok || d.Position != 2 {
		t.Fatalf("replaced queued job must be dropped; d=%+v", d)
	}
	if _, _, _ = q.submit("e", backtest.MultiFactorSpec{}, "r", "a", now, false); q.jobs["a"].State != "running" {
		t.Fatal("running job must not be cancelled by replaces")
	}
	q.submit("f", backtest.MultiFactorSpec{}, "r", "", now, false)
	if _, _, err := q.submit("g", backtest.MultiFactorSpec{}, "r", "", now, false); err == nil {
		t.Fatal("queue limit")
	}
	q.finish(run, &screenerBacktestSummary{Usable: true}, "", now.Add(90*time.Second), true)
	got, _ := q.get("a", now.Add(time.Hour))
	if got.State != "done" || got.ElapsedMs != 90000 || got.Result == nil {
		t.Fatalf("%+v", got)
	}
	q.pending = nil // 腾出排队名额
	// 算完的任务不按 id 复用（id 里没有股票清单和简称）：再提交就是一个新任务，旧结果不留
	if again, start, _ := q.submit("a", backtest.MultiFactorSpec{}, "r", "", now, false); !start || again.State != "queued" || again.Result != nil {
		t.Fatalf("finished job must be resubmitted, got %+v start=%v", again, start)
	}
	q.pending = nil
	delete(q.jobs, "a")
	for i := 0; i < sbtMaxKept+2; i++ {
		id := "k" + strconv.Itoa(i)
		q.jobs[id] = &screenerBacktestJob{ID: id}
		q.running = id
		q.finish(q.jobs[id], nil, "x", now, true)
	}
	if len(q.kept) != sbtMaxKept {
		t.Fatalf("kept %d", len(q.kept))
	}
	if _, ok := q.get("k0", now); ok {
		t.Fatal("oldest finished job must be evicted")
	}
}

func TestScreenerBacktestSummaryGates(t *testing.T) {
	spec := backtest.MultiFactorSpec{TopN: 10}
	reb := func(n, universe int, picks bool) []backtest.MFRebalance {
		out := make([]backtest.MFRebalance, n)
		for i := range out {
			out[i].Universe = universe
			if picks {
				out[i].Picks = []backtest.MFPick{{Code: "600000"}}
			}
		}
		return out
	}
	res := backtest.MultiFactorResult{Spec: spec, Dates: make([]string, 750), Rebalances: reb(36, 50, true)}
	res.Dates[0], res.Dates[749] = "2023-12-11", "2026-12-11"
	res.Summary.CAGR = 0.08
	if s := sbtSummarize(res, spec, "按「股息率」因子"); !s.Usable || s.Eligible != 36 || !strings.Contains(s.Note, "股息率") {
		t.Fatalf("%+v", s)
	}
	res.Rebalances = reb(36, 5, true)
	if s := sbtSummarize(res, spec, ""); s.Usable || !strings.Contains(s.Reason, "样本不够") {
		t.Fatalf("thin universe: %+v", s)
	}
	res.Rebalances = reb(36, 50, false)
	if s := sbtSummarize(res, spec, ""); s.Usable || !strings.Contains(s.Reason, "一只股票也没选出") {
		t.Fatalf("no picks: %+v", s)
	}
}

func TestScreenerBacktestEndpointNeedsMarketData(t *testing.T) {
	h := newTestServer(t)
	cookies := do(h, http.MethodPost, "/api/auth/login", `{"password":"correct-horse"}`, nil, "").Result().Cookies()
	w := do(h, http.MethodPost, "/api/screener/backtest", `{"filters":{"mvMin":"100"},"sort":"mv"}`, cookies, "")
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "还没同步完") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if w := do(h, http.MethodGet, "/api/screener/backtest/nope", "", cookies, ""); w.Code != http.StatusNotFound {
		t.Fatalf("%d", w.Code)
	}
}

func TestScreenerBacktestRejectsPartialMarket(t *testing.T) {
	s, _, st := newTestServerWithStore(t)
	ctx := t.Context()
	var list []ds.Stock
	bars := map[string][]ds.StockBar{}
	for i := range 5000 {
		code := strconv.Itoa(600000 + i)
		list = append(list, ds.Stock{Code: code, Kind: ds.KindStock})
		if i < 4000 {
			bars[code] = []ds.StockBar{{Date: "2026-12-25", Close: 10, Mult: 1}}
		}
	}
	if err := st.UpsertStockList(ctx, list, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveStockBars(ctx, "fixture", bars); err != nil {
		t.Fatal(err)
	}
	s.screenerBTQueue().running = "busy"
	defer screenerBTQueues.Delete(s)
	w := httptest.NewRecorder()
	s.screenerBacktestStart(w, httptest.NewRequest(http.MethodPost, "/api/screener/backtest", strings.NewReader("{}")))
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "全市场日线") {
		t.Fatalf("仅 4000/5000，三年回测不应排队：%d %s", w.Code, w.Body)
	}
}

func TestScreenerBacktestCalendarRevision(t *testing.T) {
	s, _, st := newTestServerWithStore(t)
	ctx := t.Context()
	stocks := make([]ds.Stock, sbtMinUniverse)
	bars := make(map[string][]ds.StockBar, len(stocks))
	for i := range stocks {
		code := strconv.Itoa(600000 + i)
		stocks[i] = ds.Stock{Code: code, Kind: ds.KindStock}
		bars[code] = []ds.StockBar{{Date: "2025-01-02", Close: 10, Mult: 1}}
	}
	if err := st.UpsertStockList(ctx, stocks, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveStockBars(ctx, "fixture", bars); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertPoints(ctx, ds.CNHS300Close, "csindex", []ds.Point{{Date: "2025-01-01", Value: 3820.4}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	// 占住队列，避免测试真的启动全市场回测。
	s.screenerBTQueue().running = "busy"
	defer screenerBTQueues.Delete(s)
	start := func() string {
		t.Helper()
		w := httptest.NewRecorder()
		s.screenerBacktestStart(w, httptest.NewRequest(http.MethodPost, "/api/screener/backtest", strings.NewReader("{}")))
		var j screenerBacktestJob
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &j) != nil || j.ID == "" {
			t.Fatal(w.Code, w.Body.String())
		}
		return j.ID
	}
	old := start()
	if start() != old {
		t.Fatal("同一修订号应复用任务")
	}
	if err := st.SaveStockBars(ctx, "fixture", bars); err != nil {
		t.Fatal(err)
	}
	if start() != old {
		t.Fatal("原值重复写入应复用任务")
	}
	bars["600000"][0].Close++
	if err := st.SaveStockBars(ctx, "fixture", bars); err != nil {
		t.Fatal(err)
	}
	if next := start(); next == old {
		t.Fatal("同日行情回填后仍复用旧任务")
	} else {
		old = next
	}
	if n, err := st.DeleteIndexOffDays(ctx, []store.IndexOffDayRow{{Table: "raw_metric", Key: string(ds.CNHS300Close), Source: "csindex", Date: "2025-01-01"}}); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if start() == old {
		t.Error("清理后不应复用旧任务")
	}
	req := httptest.NewRequest(http.MethodGet, "/api/screener/backtest/"+old, nil)
	req.SetPathValue("id", old)
	w := httptest.NewRecorder()
	s.screenerBacktestGet(w, req)
	// 还在排队的旧任务仍可查询：算的时候用的是当时最新的数据，算完的结果不会被后来的提交复用
	if w.Code != http.StatusOK {
		t.Errorf("排队中的任务应能查询 %d", w.Code)
	}
}

func TestScreenerHistoryUsesOfficialTotalReturn(t *testing.T) {
	s, _, st := newTestServerWithStore(t)
	ctx, now := t.Context(), time.Now()
	if err := s.hub.Reload(ds.Env{}, []string{"csindex", "eastmoney"}, map[string][]string{string(ds.CNHS300Close): {"eastmoney", "csindex"}}, nil); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertStockList(ctx, []ds.Stock{{Code: "600001", Kind: ds.KindStock}}, now); err != nil {
		t.Fatal(err)
	}
	var bars []ds.StockBar
	for d := time.Date(2025, 1, 2, 0, 0, 0, 0, time.UTC); len(bars) < 21; d = d.AddDate(0, 0, 1) {
		if d.Weekday() != time.Saturday && d.Weekday() != time.Sunday {
			bars = append(bars, ds.StockBar{Date: d.Format(time.DateOnly), Close: 10, Mult: 1})
		}
	}
	if err := st.SaveStockBars(ctx, "fixture", map[string][]ds.StockBar{"600001": bars}); err != nil {
		t.Fatal(err)
	}
	for source, price := range map[string]float64{"csindex": 120, "eastmoney": 110} {
		if _, err := st.UpsertPoints(ctx, ds.CNHS300TRClose, source, []ds.Point{{Date: bars[0].Date, Value: 100}, {Date: bars[20].Date, Value: price}}, now); err != nil {
			t.Fatal(err)
		}
	}
	w := httptest.NewRecorder()
	s.screener(w, httptest.NewRequest(http.MethodGet, "/api/screener?asOf="+bars[0].Date, nil))
	var res struct {
		Backtest         store.ScreenerBacktestSummary
		CalendarRevision *int64
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &res) != nil || len(res.Backtest.Horizons) == 0 {
		t.Fatal(w.Code, w.Body.String())
	}
	if got := res.Backtest.Horizons[0].BenchRet; got == nil || *got != .2 {
		t.Error("未取中证全收益", w.Body.String())
	}
	if res.CalendarRevision == nil || *res.CalendarRevision != 0 {
		t.Error("缺少日历修订号")
	}
}

func TestScreenerBacktestMatchesStockPresets(t *testing.T) {
	for _, p := range screen.Presets {
		if p.Factor == "" {
			continue
		}
		req := screenerBacktestRequest{Filters: map[string]string{}, Sort: p.Query.Get("sort"), Desc: p.Query.Get("desc")}
		for key := range p.Query {
			req.Filters[key] = p.Query.Get(key)
		}
		spec, _, code, msg := sbtSpec(req, "2026-12-25")
		if code != 0 || spec.PresetID != p.ID || spec.ExcludeST || len(spec.Weights) != 0 || spec.Validate() != nil {
			t.Errorf("%s: %+v %s", p.ID, spec, msg)
		}
		req.Desc = map[string]string{"0": "1", "1": "0"}[req.Desc]
		if other, _, _, _ := sbtSpec(req, "2026-12-25"); other.PresetID != "" || sbtID(spec, 0, "v") == sbtID(other, 0, "v") {
			t.Errorf("%s: 反向排序误用预设", p.ID)
		}
	}
}

func TestScreenerBacktestForce(t *testing.T) {
	now := time.Now()
	q := screenerBacktestQueue{jobs: map[string]*screenerBacktestJob{}}
	submit := func(force bool) screenerBacktestJob {
		j, _, err := q.submit("a", backtest.MultiFactorSpec{}, "", "", now, force)
		if err != nil {
			t.Fatal(err)
		}
		return j
	}
	submit(false)
	j := q.next(now)
	if submit(true).State != "running" {
		t.Fatal("不重复启动运行中的任务")
	}
	q.finish(j, &screenerBacktestSummary{}, "", now, true)
	if got := submit(false); got.State != "queued" || got.Result != nil || len(q.kept) != 0 || q.jobs["a"].force {
		t.Fatal(got)
	}
	q.finish(q.next(now), &screenerBacktestSummary{}, "", now, true)
	if got := submit(true); got.State != "queued" || got.Result != nil || len(q.kept) != 0 || !q.jobs["a"].force {
		t.Fatal(got)
	}
}
