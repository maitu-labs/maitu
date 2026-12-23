package web

import (
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"market-thermometer/internal/backtest"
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
	// 同一组条件同一数据日 → 同一个任务；数据日变了 → 新任务。
	a, _, _, _ := sbtSpec(screenerBacktestRequest{Filters: map[string]string{"mvMin": "100"}}, "2026-12-11")
	b, _, _, _ := sbtSpec(screenerBacktestRequest{Filters: map[string]string{"mvMin": "100", "kind": "stock"}}, "2026-12-11")
	c, _, _, _ := sbtSpec(screenerBacktestRequest{Filters: map[string]string{"mvMin": "100"}}, "2026-12-12")
	if sbtID(a) != sbtID(b) || sbtID(a) == sbtID(c) {
		t.Fatal("job id must depend on conditions and data date only")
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
	j, start, err := q.submit("a", backtest.MultiFactorSpec{}, "r", "", now)
	if err != nil || !start || j.State != "queued" {
		t.Fatalf("%+v %v %v", j, start, err)
	}
	run := q.next(now)
	if run == nil || run.ID != "a" || q.next(now) != nil {
		t.Fatal("only one job runs at a time")
	}
	if _, start, _ := q.submit("b", backtest.MultiFactorSpec{}, "r", "", now); start {
		t.Fatal("worker already running; must not start another")
	}
	c, _, _ := q.submit("c", backtest.MultiFactorSpec{}, "r", "", now)
	if c.Position != 2 {
		t.Fatalf("position %d, want 2 (running a + queued b)", c.Position)
	}
	// 被新条件取代：排队中的撤掉，正在跑的不动。
	d, _, _ := q.submit("d", backtest.MultiFactorSpec{}, "r", "c", now)
	if _, ok := q.get("c", now); ok || d.Position != 2 {
		t.Fatalf("replaced queued job must be dropped; d=%+v", d)
	}
	if _, _, _ = q.submit("e", backtest.MultiFactorSpec{}, "r", "a", now); q.jobs["a"].State != "running" {
		t.Fatal("running job must not be cancelled by replaces")
	}
	q.submit("f", backtest.MultiFactorSpec{}, "r", "", now)
	if _, _, err := q.submit("g", backtest.MultiFactorSpec{}, "r", "", now); err == nil {
		t.Fatal("queue limit")
	}
	q.finish(run, &screenerBacktestSummary{Usable: true}, "", now.Add(90*time.Second), true)
	got, _ := q.get("a", now.Add(time.Hour))
	if got.State != "done" || got.ElapsedMs != 90000 || got.Result == nil {
		t.Fatalf("%+v", got)
	}
	if again, start, _ := q.submit("a", backtest.MultiFactorSpec{}, "r", "", now); start || again.State != "done" {
		t.Fatal("finished job is reused as cache")
	}
	for i := 0; i < sbtMaxKept+2; i++ {
		id := "k" + strconv.Itoa(i)
		q.jobs[id] = &screenerBacktestJob{ID: id}
		q.running = id
		q.finish(q.jobs[id], nil, "x", now, true)
	}
	if len(q.kept) != sbtMaxKept {
		t.Fatalf("kept %d", len(q.kept))
	}
	if _, ok := q.get("a", now); ok {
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
	res := backtest.MultiFactorResult{Spec: spec, Dates: []string{"2023-12-11", "2026-12-11"}, Rebalances: reb(36, 50, true)}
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
