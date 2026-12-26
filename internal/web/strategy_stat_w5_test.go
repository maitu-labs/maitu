package web

import (
	"encoding/json"
	"market-thermometer/internal/backtest"
	"market-thermometer/internal/store"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/strategy/registry"
)

// v7-W5：多因子一条要算几分钟，排在规则、轮动、温度计之后；同类保持原来的顺序。
func TestStrategyStatQueueRunsCheapKindsFirst(t *testing.T) {
	jobs := []strategyStatJob{
		{key: "mf:1", kind: registry.KindMultiFactor},
		{key: "builtin:ma200", kind: registry.KindRule},
		{key: "mf:2", kind: registry.KindMultiFactor},
		{key: "builtin:thermo-valuation", kind: registry.KindThermo},
		{key: "cs:3", kind: registry.KindRotation},
	}
	orderStrategyStatJobs(jobs)
	want := []string{"builtin:ma200", "builtin:thermo-valuation", "cs:3", "mf:1", "mf:2"}
	for i, j := range jobs {
		if j.key != want[i] {
			t.Fatalf("排序 = %v，想要 %v", jobs, want)
		}
	}
}

// v7-W5：数据日期前进后，卡片先挂上一个数据日期的摘要（pending=true，摘要里的 dataTo 是旧日期），不再空着；
// 排队期间数据日期变了的任务按新日期重新排队，不悄悄丢掉；“立即计算”当场算到当前数据日期。
func TestStrategyStatStaleSummaryRequeueAndComputeNow(t *testing.T) {
	h, cookies, st, srv := newChatServer(t, "", nil)
	ctx := t.Context()
	seedIndexBars(t, st, "000905")
	hs300 := func(date string) {
		t.Helper()
		if err := st.UpsertIndexBars(ctx, "000300", "test", []ds.IndexDailyBar{{Date: date, Close: 4000}}, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	hs300("2025-01-02")
	spec := map[string]any{"target": map[string]any{"kind": "index", "code": "000905", "name": "中证500"}, "buyLogic": "and", "sellLogic": "or", "from": "2014-01-01", "to": "2024-12-31", "costBps": 5, "execLag": 1,
		"buyRules": []any{map[string]any{"type": "ma_cross", "op": "cross_up", "param1": 10, "param2": 30}}, "sellRules": []any{map[string]any{"type": "ma_cross", "op": "cross_down", "param1": 10, "param2": 30}}}
	raw, _ := json.Marshal(map[string]any{"kind": "rule", "name": "摘要旧日期", "spec": spec})
	rec := do(h, http.MethodPost, "/api/strategies", string(raw), cookies, "http://mt.local")
	var created struct {
		Key      string `json:"key"`
		Strategy struct {
			SpecVersion string `json:"specVersion"`
		} `json:"strategy"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil || created.Key == "" {
		t.Fatalf("create = %d %s", rec.Code, rec.Body)
	}
	idle := func() {
		t.Helper()
		q := srv.strategyStatQueue()
		for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			q.mu.Lock()
			busy := q.running || len(q.pending) > 0
			q.mu.Unlock()
			if !busy {
				return
			}
		}
		t.Fatal("strategy stat queue did not go idle")
	}
	type envelope struct {
		Pending  bool `json:"pending"`
		Backtest *struct {
			DataTo string `json:"dataTo"`
		} `json:"backtest"`
	}
	detail := func() envelope {
		t.Helper()
		var v envelope
		rec := do(h, http.MethodGet, "/api/strategies/"+created.Key, "", cookies, "")
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &v) != nil {
			t.Fatalf("detail = %d %s", rec.Code, rec.Body)
		}
		return v
	}
	idle()
	if v := detail(); v.Backtest == nil || v.Backtest.DataTo != "2025-01-02" {
		t.Fatalf("新建后后台应算出当前日期的摘要：%+v", v.Backtest)
	}

	// 数据日期前进：这次请求挂的是旧摘要并标 pending（挂摘要在排队之前，和后台算得多快无关）。
	hs300("2025-01-03")
	if v := detail(); !v.Pending || v.Backtest == nil || v.Backtest.DataTo != "2025-01-02" {
		t.Fatalf("数据日期前进后应先挂旧摘要并标正在更新：%+v", v)
	}
	idle()
	if v := detail(); v.Pending || v.Backtest == nil || v.Backtest.DataTo != "2025-01-03" {
		t.Fatalf("后台算完后应换成新日期：%+v", v)
	}

	// 排队期间数据日期变了：旧日期的任务按新日期重新排队并算出来。
	hs300("2025-01-06")
	srv.computeStrategyStat(ctx, strategyStatJob{key: created.Key, specVersion: created.Strategy.SpecVersion, dataDate: "2025-01-03", kind: registry.KindRule})
	idle()
	stats, err := st.StrategyStats(ctx, []string{created.Key})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, row := range stats[created.Key] {
		found = found || (row.SpecVersion == created.Strategy.SpecVersion && row.DataTo == "2025-01-06")
	}
	if !found {
		t.Fatalf("数据日期变了的任务应按新日期重新排队算出：%+v", stats[created.Key])
	}

	// 立即计算：当场算到当前数据日期，返回信封。
	hs300("2025-01-07")
	rec = do(h, http.MethodPost, "/api/strategies/"+created.Key+"/stat", "", cookies, "http://mt.local")
	var now struct {
		Strategy envelope `json:"strategy"`
	}
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &now) != nil {
		t.Fatalf("compute now = %d %s", rec.Code, rec.Body)
	}
	if now.Strategy.Backtest == nil || now.Strategy.Backtest.DataTo != "2025-01-07" || now.Strategy.Pending {
		t.Fatalf("立即计算后应是当前日期的摘要：%+v", now.Strategy)
	}
	// 202 两条路（Fable 评审 #148 建议）：
	// ① 后台队列此刻正在算同一条：不另开一份，直接回 202。
	hs300("2025-01-08")
	job := strategyStatJob{key: created.Key, specVersion: created.Strategy.SpecVersion, dataDate: "2025-01-08", kind: registry.KindRule}
	q := srv.strategyStatQueue()
	q.mu.Lock()
	q.current = job.id()
	q.mu.Unlock()
	rec = do(h, http.MethodPost, "/api/strategies/"+created.Key+"/stat", "", cookies, "http://mt.local")
	q.mu.Lock()
	q.current = ""
	q.mu.Unlock()
	if rec.Code != http.StatusAccepted || !strings.Contains(rec.Body.String(), `"running":true`) {
		t.Fatalf("队列正在算同一条 = %d %s", rec.Code, rec.Body)
	}
	// ② 等待时间内没算完（这里先占住“立即计算”的槽，让后台那份排着）：回 202，放开槽后接着算完落库。
	strategyStatNowSlot <- struct{}{}
	wait := strategyStatNowWait
	strategyStatNowWait = 50 * time.Millisecond
	rec = do(h, http.MethodPost, "/api/strategies/"+created.Key+"/stat", "", cookies, "http://mt.local")
	strategyStatNowWait = wait
	<-strategyStatNowSlot
	if rec.Code != http.StatusAccepted || !strings.Contains(rec.Body.String(), `"running":true`) {
		t.Fatalf("没算完 = %d %s", rec.Code, rec.Body)
	}
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if srv.strategyStatFresh(ctx, created.Key, "2025-01-08") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("放开槽后应接着算完")
		}
	}
	if rec := do(h, http.MethodPost, "/api/strategies/cs:999999/stat", "", cookies, "http://mt.local"); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown key = %d %s", rec.Code, rec.Body)
	}
}

func TestBenchmarkCacheRechecksMissingTail(t *testing.T) {
	_, _, st, s := newChatServer(t, "", nil)
	ctx := t.Context()
	bars := []ds.IndexDailyBar{{Date: "2024-12-23", Close: 100}, {Date: "2024-12-24", Close: 101}, {Date: "2024-12-26", Close: 102}}
	put := func(code string, rows []ds.IndexDailyBar) {
		if err := st.UpsertIndexBars(ctx, code, "fixture", rows, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	put("000300", bars)
	put("global:NDX", bars[:2])
	spec := backtest.CustomSpec{Target: backtest.CustomTarget{Kind: "index", Code: "000300"}, Benchmark: "global:NDX", From: bars[0].Date, To: bars[2].Date, BuyRules: []backtest.CustomRule{{Type: "roc", Op: "gt", Param1: 1, Value: 0}}, StopLossPct: 8}
	id, err := st.CreateCustomStrategy(ctx, store.CustomStrategyItem{Name: "基准待补", Spec: spec}, store.StrategySourceUser, nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	key := registry.KeyPrefixCustom + strconv.FormatInt(id, 10)
	lookup := func() *resolvedStrategy {
		t.Helper()
		it, _, _, err := s.findStrategy(ctx, key)
		if err != nil {
			t.Fatal(err)
		}
		return it
	}
	it := lookup()
	date, err := st.StrategyDataDate(ctx)
	if err != nil {
		t.Fatal(err)
	}
	j := strategyStatJob{key: key, specVersion: it.env.SpecVersion, dataDate: date, kind: it.env.Kind}
	s.computeStrategyStat(ctx, j)
	read := func() *registry.BacktestSummary {
		t.Helper()
		r := lookup()
		if _, err := s.attachStrategyStats(ctx, []*resolvedStrategy{r}, false); err != nil {
			t.Fatal(err)
		}
		return r.env.Backtest
	}
	if got := read(); got == nil || !strings.Contains(got.Reason, "global:NDX") {
		t.Fatalf("未记录临时缺数 %+v", got)
	}
	put("global:NDX", bars[2:])
	if got := read(); got != nil {
		t.Fatalf("补齐后沿用旧摘要 %+v", got)
	}
	s.computeStrategyStat(ctx, j)
	if got := read(); got == nil || got.To != bars[2].Date {
		t.Errorf("补齐后截止日 %+v", got)
	}
}
