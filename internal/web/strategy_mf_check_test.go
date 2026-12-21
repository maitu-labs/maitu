package web

import (
	"encoding/json"
	"math"
	"net/http"
	"strings"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
)

// v7-W5b：多因子体检随卡片摘要在后台算：摘要任务跑完后，库里这条方案有 3 项体检（交易次数、样本外、成本加倍），
// 体检接口带 key 返回它；还没算出来时回 202 并排队。
func TestMultiFactorCheckRidesOnStatJob(t *testing.T) {
	h, cookies, st, srv := newChatServer(t, "", nil)
	ctx := t.Context()
	var days []string
	for d := time.Date(2025, 1, 2, 0, 0, 0, 0, time.UTC); len(days) < 200; d = d.AddDate(0, 0, 1) {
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
	raw, _ := json.Marshal(map[string]any{"kind": "multifactor", "name": "动量体检", "spec": map[string]any{
		"from": days[0], "weights": map[string]any{"momentum": 100}, "topN": 3, "rebalance": "weekly", "costBps": 5, "stampDutyBps": 5}})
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
	date, err := st.StrategyDataDate(ctx)
	if err != nil {
		t.Fatal(err)
	}
	srv.computeStrategyStat(ctx, strategyStatJob{key: created.Key, specVersion: created.Strategy.SpecVersion, dataDate: date, kind: "multifactor"})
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
// 自动模拟按它拦，多因子又没有“重新体检”按钮。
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
