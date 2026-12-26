package web

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"strings"
	"testing"
	"time"

	"market-thermometer/internal/backtest"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/store"
)

func seedStatCheckMarket(t *testing.T, st *store.Store) string {
	t.Helper()
	ctx := t.Context()
	var days []string
	for d := time.Date(2025, 1, 2, 0, 0, 0, 0, time.UTC); len(days) < 260; d = d.AddDate(0, 0, 1) {
		if d.Weekday() != time.Saturday && d.Weekday() != time.Sunday {
			days = append(days, d.Format(time.DateOnly))
		}
	}
	var bench []ds.Point
	for i, d := range days {
		bench = append(bench, ds.Point{Date: d, Value: 4000 + float64(i)})
	}
	if _, err := st.UpsertPoints(ctx, ds.CNHS300Close, "fixture", bench, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertPoints(ctx, ds.CNHS300TRClose, "csindex", bench, time.Now()); err != nil {
		t.Fatal(err)
	}
	bars := map[string][]ds.StockBar{}
	ext := map[string][]ds.StockExt{}
	var list []ds.Stock
	for k := 0; k < 8; k++ {
		code := "60010" + string(rune('0'+k))
		g := 0.0005 * float64(k-3)
		for i, d := range days {
			pe := 10 + float64((i+k)%7)
			bars[code] = append(bars[code], ds.StockBar{Date: d, Close: 10 * math.Pow(1+g, float64(i)), Mult: 1})
			ext[code] = append(ext[code], ds.StockExt{Date: d, Amount: 5e7, PETTM: &pe})
		}
		list = append(list, ds.Stock{Code: code, Kind: ds.KindStock})
	}
	if err := st.UpsertStockList(ctx, list, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveStockBars(ctx, "fixture", bars); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveStockExt(ctx, ext); err != nil {
		t.Fatal(err)
	}
	return days[0]
}

func waitForMFStatQueue(t *testing.T, srv *Server) {
	t.Helper()
	q := srv.strategyStatQueue()
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		q.mu.Lock()
		busy := q.running || len(q.pending) > 0
		q.mu.Unlock()
		if !busy {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("queue did not go idle")
		}
	}
}

// v7-W5b：多因子体检随卡片摘要在后台算：摘要任务跑完后，库里这条方案有 3 项体检（交易次数、样本外、成本加倍），
// 体检接口带 key 返回它；还没算出来时回 202 并排队。
func TestMultiFactorCheckRidesOnStatJob(t *testing.T) {
	h, cookies, st, srv := newChatServer(t, "", nil)
	ctx := t.Context()
	from := seedStatCheckMarket(t, st)
	raw, _ := json.Marshal(map[string]any{"kind": "multifactor", "name": "动量体检", "spec": map[string]any{
		"from": from, "weights": map[string]any{"momentum": 100}, "topN": 3, "rebalance": "weekly", "costBps": 5, "stampDutyBps": 5}})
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
	waitForMFStatQueue(t, srv)
	rec = do(h, http.MethodPost, "/api/strategies/check", `{"key":"`+created.Key+`"}`, cookies, "http://mt.local")
	var res struct {
		Status    string `json:"status"`
		Persisted bool   `json:"persisted"`
		Runs      int    `json:"runs"`
		Items     []struct {
			ID     string `json:"id"`
			Status string `json:"status"`
		} `json:"items"`
	}
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &res) != nil {
		t.Fatalf("check = %d %s", rec.Code, rec.Body)
	}
	ids := []string{}
	for _, it := range res.Items {
		if it.Status == "" {
			t.Fatalf("每一项都要有结论：%s", rec.Body)
		}
		ids = append(ids, it.ID)
	}
	if strings.Join(ids, ",") != "trades,oos,cost" || res.Status == "" || res.Status == "unsupported" || !res.Persisted || res.Runs != 2 {
		t.Fatalf("多因子体检 = %s", rec.Body)
	}
	// 卡片摘要也是这次回测算出来的（区间短于摘要门槛时写原因，也算有摘要）。
	rec = do(h, http.MethodGet, "/api/strategies/"+created.Key, "", cookies, "")
	if !strings.Contains(rec.Body.String(), `"backtest":{"available":`) || !strings.Contains(rec.Body.String(), `"check":{"status":"`+res.Status+`"`) {
		t.Fatalf("detail = %.600s", rec.Body)
	}
	// 数据日期前进后，当前日期还没有体检：回 202 并排队。
	if err := st.UpsertIndexBars(ctx, "000300", "test", []ds.IndexDailyBar{{Date: "2026-12-31", Close: 4000}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if rec := do(h, http.MethodPost, "/api/strategies/check", `{"key":"`+created.Key+`"}`, cookies, "http://mt.local"); rec.Code != http.StatusAccepted || !strings.Contains(rec.Body.String(), `"pending":true`) {
		t.Fatalf("stale check = %d %s", rec.Code, rec.Body)
	}
}

// v7-W5b：这次体检没算出来（这里是没有行情、回测直接失败）时，保留同一版本上一次的体检结论，不用空值覆盖——
// 自动模拟只能参考当前版本的有效结论。
func TestStrategyStatKeepsPreviousCheckWhenCheckFails(t *testing.T) {
	h, cookies, st, srv := newChatServer(t, "", nil)
	ctx := t.Context()
	raw, _ := json.Marshal(map[string]any{"kind": "multifactor", "name": "没有行情", "spec": map[string]any{
		"from": "2024-01-01", "weights": map[string]any{"value": 100}, "topN": 10, "rebalance": "monthly"}})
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
	waitForMFStatQueue(t, srv)
	prev := json.RawMessage(`{"status":"pass","items":[],"hints":[],"dataTo":"2026-01-02"}`)
	if err := st.SaveStrategyStat(ctx, created.Key, created.Strategy.SpecVersion, "2026-01-02", json.RawMessage(`null`), prev, time.Now()); err != nil {
		t.Fatal(err)
	}
	date, err := st.StrategyDataDate(ctx)
	if err != nil {
		t.Fatal(err)
	}
	srv.computeStrategyStat(ctx, strategyStatJob{key: created.Key, specVersion: created.Strategy.SpecVersion, dataDate: date, kind: "multifactor"})
	stats, err := st.StrategyStats(ctx, []string{created.Key})
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range stats[created.Key] {
		if row.SpecVersion != created.Strategy.SpecVersion {
			continue
		}
		if row.DataTo != date || !strings.Contains(string(row.Backtest), `"available":false`) || !strings.Contains(string(row.Check), `"status":"pass"`) {
			t.Fatalf("回测失败时应写失败原因、保留上一次体检：%+v backtest=%s check=%s", row, row.Backtest, row.Check)
		}
		return
	}
	t.Fatalf("no stat row: %+v", stats)
}

// 第一次排队超时后放开计算名额，不经任何页面请求也应得到完整的体检。
func TestAutoStrategyRequeuesAfterBusy(t *testing.T) {
	srv, st := newToolServer(t)
	ctx, now := t.Context(), time.Now()
	t.Cleanup(job.ForceComputeGate())
	release := occupyFactorGate(t)
	setLimit(t, &multiFactorStatTimeout, time.Second)
	defer srv.runner.Shutdown(context.Background())
	spec := backtest.MultiFactorSpec{From: seedStatCheckMarket(t, st), Weights: map[string]float64{"momentum": 100}, TopN: 3, Rebalance: "weekly"}
	if err := spec.Validate(); err != nil {
		t.Fatal(err)
	}
	saved, err := st.SaveMultiFactorStrategy(ctx, store.MultiFactorStrategy{Name: "排队体检", Spec: spec}, now)
	if err != nil {
		t.Fatal(err)
	}
	key := job.MultiFactorKey(saved.ID)
	account, err := st.CreateSimAccount(ctx, store.SimAccount{Name: "自动跟踪", Cash: 1e5, Start: spec.From}, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = st.ReplaceSimBindings(ctx, account, []store.SimBinding{{StrategyKey: key, Mode: store.SimFollowAuto, AllocPct: .3}}, now); err != nil {
		t.Fatal(err)
	}
	// 当前日期已有摘要，但加倍成本回测或体检曾超时，仍需补算。
	date, err := st.StrategyDataDate(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveStrategyBacktestStat(ctx, key, store.MultiFactorSpecVersion(saved.Spec), date, []byte(`{"available":true}`), now); err != nil {
		t.Fatal(err)
	}
	if srv.strategyStatFresh(ctx, key, date) {
		t.Error("仅有摘要时不能把自动跟踪的体检视为完成")
	}
	srv.refreshAutoStrategyStats(ctx)
	q := srv.strategyStatQueue()
	for until := time.Now().Add(6 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		q.mu.Lock()
		running := q.running
		q.mu.Unlock()
		if !running {
			break
		}
		if time.Now().After(until) {
			t.Fatal("第一次忙时不应占住队列等待重试")
		}
	}
	if def, err := srv.runner.ResolveStrategy(ctx, key, now); err != nil || job.AutoSimBlock(def) == "" {
		t.Fatalf("排队超时后缺体检，自动模拟必须继续拦截: %+v %v", def, err)
	}
	release()
	for until := time.Now().Add(8 * time.Second); time.Now().Before(until); time.Sleep(20 * time.Millisecond) {
		def, err := srv.runner.ResolveStrategy(ctx, key, now)
		if err != nil {
			t.Fatal(err)
		}
		if def.Check == job.CheckPass || def.Check == job.CheckCaution || def.Check == job.CheckFail {
			return
		}
	}
	t.Fatal("首次排队超时后没有自动补齐体检")
}

func TestMultiFactorIncompleteMarketKeepsSummary(t *testing.T) {
	_, _, st, srv := newChatServer(t, "", nil)
	ctx := t.Context()
	spec := backtest.MultiFactorSpec{From: seedStatCheckMarket(t, st), Weights: map[string]float64{"momentum": 100}, TopN: 3, Rebalance: "weekly"}
	saved, err := st.SaveMultiFactorStrategy(ctx, store.MultiFactorStrategy{Name: "正式日线未齐", Spec: spec}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveJSON(ctx, job.SettingInitState, job.InitStatus{State: job.InitPaused}); err != nil {
		t.Fatal(err)
	}
	key := job.MultiFactorKey(saved.ID)
	date, err := st.StrategyDataDate(ctx)
	if err != nil {
		t.Fatal(err)
	}
	reason := srv.computeStrategyStat(ctx, strategyStatJob{key: key, specVersion: store.MultiFactorSpecVersion(saved.Spec), dataDate: date, kind: "multifactor"})
	if rows, err := st.StrategyStats(ctx, []string{key}); err != nil || len(rows[key]) != 0 || !strings.Contains(reason, "还没同步完") {
		t.Fatalf("正式日线未齐不能写失败摘要，原因 %q，记录 %v，错误 %v", reason, rows[key], err)
	}
}

func TestMultiFactorSameDayCorrection(t *testing.T) {
	h, cookies, st, srv := newChatServer(t, "", nil)
	ctx := t.Context()
	spec := backtest.MultiFactorSpec{From: seedStatCheckMarket(t, st), Weights: map[string]float64{"momentum": 100}, TopN: 3, Rebalance: "weekly"}
	spec.ExcludeST, spec.MaxPerIndustry = true, 1 // 摘要、体检和自动跟踪须共用名单版本。
	saved, err := st.SaveMultiFactorStrategy(ctx, store.MultiFactorStrategy{Name: "同日补数", Spec: spec}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	key := job.MultiFactorKey(saved.ID)
	it, _, _, err := srv.findStrategy(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	date, err := st.StrategyDataDate(ctx)
	if err != nil {
		t.Fatal(err)
	}
	srv.computeStrategyStat(ctx, strategyStatJob{key: key, specVersion: it.env.SpecVersion, dataDate: date, kind: "multifactor"})
	if !srv.strategyStatFresh(ctx, key, date) {
		t.Fatal("数据未变时应复用")
	}
	if err := st.SaveStockBars(ctx, "fixture", map[string][]ds.StockBar{"600100": {{Date: date, Close: 999, Mult: 1}}}); err != nil {
		t.Fatal(err)
	}
	if srv.strategyStatFresh(ctx, key, date) {
		t.Error("同日更正后仍复用摘要")
	}
	if def, err := srv.runner.ResolveStrategy(ctx, key, time.Now()); err != nil || def.Check != job.CheckUpdating {
		t.Errorf("自动模拟仍信任旧体检 %q %v", def.Check, err)
	}
	if rec := do(h, http.MethodPost, "/api/strategies/check", `{"key":"`+key+`"}`, cookies, "http://mt.local"); rec.Code != http.StatusAccepted {
		t.Errorf("同日更正后应排队，得到 %d", rec.Code)
	}
}

func TestMultiFactorExplicitCheckQueuesWithoutBinding(t *testing.T) {
	h, cookies, st, srv := newChatServer(t, "", nil)
	ctx := t.Context()
	spec := backtest.MultiFactorSpec{From: seedStatCheckMarket(t, st), Weights: map[string]float64{"momentum": 100}, TopN: 3, Rebalance: "weekly"}
	saved, err := st.SaveMultiFactorStrategy(ctx, store.MultiFactorStrategy{Name: "再体检", Spec: spec}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	key := job.MultiFactorKey(saved.ID)
	it, _, _, err := srv.findStrategy(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	date, err := st.StrategyDataDate(ctx)
	if err != nil {
		t.Fatal(err)
	}
	v := it.env.SpecVersion
	srv.computeStrategyStat(ctx, strategyStatJob{key: key, specVersion: v, dataDate: date, kind: "multifactor"})
	stats, err := st.CurrentStrategyStats(ctx, map[string]string{key: v})
	if err != nil || stats[key].Stale {
		t.Fatal(err)
	}
	var summary map[string]any
	if err := json.Unmarshal(stats[key].Backtest, &summary); err != nil {
		t.Fatal(err)
	}
	summary["checkError"] = "上次成本加倍回测失败"
	raw, _ := json.Marshal(summary)
	if err := st.SaveStrategyStat(ctx, key, v, date, raw, stats[key].Check, time.Now()); err != nil {
		t.Fatal(err)
	}
	q := srv.strategyStatQueue()
	q.mu.Lock()
	q.running = true // 固定后台队列，检查两次请求是否只排一次。
	q.mu.Unlock()
	failed := do(h, http.MethodGet, "/api/strategies/"+key+"?check=1", "", cookies, "")
	if !strings.Contains(failed.Body.String(), `"state":"failed"`) || !strings.Contains(failed.Body.String(), "成本加倍") {
		t.Errorf("旧体检盖住了本轮失败 %s", failed.Body)
	}
	for range 2 {
		rec := do(h, http.MethodPost, "/api/strategies/check", `{"key":"`+key+`"}`, cookies, "http://mt.local")
		if rec.Code != http.StatusAccepted || !strings.Contains(rec.Body.String(), "上次成本加倍回测失败") {
			t.Fatalf("缺体检应排队 %d %s", rec.Code, rec.Body)
		}
	}
	state := func(want string) {
		t.Helper()
		rec := do(h, http.MethodGet, "/api/strategies/"+key+"?check=1", "", cookies, "")
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"state":"`+want+`"`) {
			t.Fatalf("期望 %s，得到 %d %s", want, rec.Code, rec.Body)
		}
	}
	state("queued")
	rec := do(h, http.MethodPost, "/api/strategies/"+key+"/stat", "", cookies, "http://mt.local")
	if rec.Code != http.StatusAccepted {
		t.Fatalf("卡片和体检应共用队列 %d %s", rec.Code, rec.Body)
	}
	q.mu.Lock()
	q.current = q.pending[0].id()
	q.mu.Unlock()
	state("running")
	q.mu.Lock()
	q.current = ""
	pending := q.pending
	clear(q.queued)
	q.pending = make([]strategyStatJob, strategyStatQueueMax)
	q.mu.Unlock()
	if len(pending) != 1 || pending[0].key != key {
		t.Fatalf("排队任务 %+v", pending)
	}
	rec = do(h, http.MethodPost, "/api/strategies/check", `{"key":"`+key+`"}`, cookies, "http://mt.local")
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "队列已满") {
		t.Fatalf("队满应说明原因 %d %s", rec.Code, rec.Body)
	}
	delete(summary, "eligiblePeriods")
	delete(summary, "checkError")
	raw, _ = json.Marshal(summary)
	if err := st.SaveStrategyStat(ctx, key, v, date, raw, nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	q.mu.Lock()
	q.pending = nil
	q.failed[pending[0].id()] = statFailure{version: summary["dataVersion"].(string), reason: "排队超时"}
	q.mu.Unlock()
	for _, path := range []string{"/api/strategies/check", "/api/strategies/" + key + "/stat"} {
		rec = do(h, http.MethodPost, path, `{"key":"`+key+`"}`, cookies, "http://mt.local")
		if rec.Code != http.StatusAccepted {
			t.Errorf("旧版待重算应允许手动重试 %d %s", rec.Code, rec.Body)
		}
	}
	// 即使已有旧摘要，也不能绕开区间内丢失的全收益实值。
	if _, err := st.UpsertPoints(ctx, ds.CNHS300Close, "fixture", []ds.Point{{Date: "2025-01-04", Value: 4010}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	rec = do(h, http.MethodPost, "/api/strategies/check", `{"key":"`+key+`"}`, cookies, "http://mt.local")
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "2025-01-04") {
		t.Fatalf("应指出缺失日期 %d %s", rec.Code, rec.Body)
	}
}

func TestMultiFactorRetryStopsAndWakes(t *testing.T) {
	h, cookies, st, srv := newChatServer(t, "", nil)
	ctx := t.Context()
	spec := backtest.MultiFactorSpec{From: "2025-01-02", Weights: map[string]float64{"momentum": 100}, TopN: 3, Rebalance: "weekly"}
	saved, err := st.SaveMultiFactorStrategy(ctx, store.MultiFactorStrategy{Name: "退避", Spec: spec}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	key := job.MultiFactorKey(saved.ID)
	j := strategyStatJob{key: key, specVersion: store.MultiFactorSpecVersion(saved.Spec), kind: "multifactor"}
	q := srv.strategyStatQueue()
	if !srv.enqueueStrategyStats([]strategyStatJob{j}) {
		t.Fatal("未入队")
	}
	wait := func(f func() bool) {
		t.Helper()
		for until := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			q.mu.Lock()
			ok := f()
			q.mu.Unlock()
			if ok {
				return
			}
			if time.Now().After(until) {
				t.Fatal("体检任务未按预期退避或终止")
			}
		}
	}
	wait(func() bool { return q.wake[j.id()] != nil })
	q.mu.Lock()
	wake := q.wake[j.id()]
	q.mu.Unlock()
	rec := do(h, http.MethodPost, "/api/strategies/check", `{"key":"`+key+`"}`, cookies, "http://mt.local")
	if rec.Code != http.StatusAccepted {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	select {
	case <-wake:
	default:
		t.Fatal("手工体检没有唤醒退避任务")
	}
	wait(func() bool { return q.failed[j.id()].reason != "" })
	if srv.enqueueStrategyStats([]strategyStatJob{j}) {
		t.Fatal("同一错误两次后不应继续定时执行")
	}
	rec = do(h, http.MethodGet, "/api/strategies/"+key+"?check=1", "", cookies, "")
	if !strings.Contains(rec.Body.String(), `"state":"failed"`) || !strings.Contains(rec.Body.String(), "回测失败") {
		t.Fatalf("应说明失败原因 %s", rec.Body)
	}
	if err := st.SaveStockBars(ctx, "fixture", map[string][]ds.StockBar{"600000": {{Date: spec.From, Close: 10, Mult: 1}}}); err != nil {
		t.Fatal(err)
	}
	if !srv.enqueueStrategyStats([]strategyStatJob{j}) {
		t.Fatal("数据更新后应恢复排队")
	}
}
