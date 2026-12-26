package web

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"market-thermometer/internal/backtest"
	ds "market-thermometer/internal/datasource"
)

func TestHealthPeriodUsesLayeredStrategyAndSharpeDifference(t *testing.T) {
	layeredSharpe, valuationSharpe, thermoSharpe := 0.8, 0.5, 0.2
	row, ok := healthPeriod("3y", "最近 3 年", backtest.Result{
		From: "2024-01-01", To: "2026-12-01",
		Strategies: []backtest.Strategy{
			{Name: "thermometer", TotalRet: 0.1, MaxDD: -0.3, Sharpe: &thermoSharpe},
			{Name: "layered", TotalRet: 0.2, MaxDD: -0.2, Sharpe: &layeredSharpe},
			{Name: "valuation", TotalRet: 0.4, MaxDD: -0.1, Sharpe: &valuationSharpe},
		},
	})
	if !ok || row.Layered != 0.2 || row.ExcessValuation != -0.2 || row.MaxDDDiff != -0.1 || math.Abs(row.SharpeDiff-0.3) > 1e-9 {
		t.Fatalf("unexpected layered health row: %+v", row)
	}
	if row.Thermometer != 0.1 {
		t.Fatalf("thermometer should remain available as an additional column: %+v", row)
	}
}

func TestHealthHoldComparisonsUseLayeredStrategy(t *testing.T) {
	row, ok := healthPeriod("3y", "最近 3 年", backtest.Result{From: "2024-01-01", To: "2026-12-01", Strategies: []backtest.Strategy{
		{Name: "thermometer", TotalRet: .1}, {Name: "layered", TotalRet: .2}, {Name: "hold", TotalRet: .05}, {Name: "ma200", TotalRet: .03},
	}})
	if !ok || math.Abs(row.ExcessHold-.15) > 1e-9 || math.Abs(row.ExcessMA200-.17) > 1e-9 {
		t.Fatalf("hold comparisons should use layered return: %+v", row)
	}
}

func TestHealthStatusDoesNotMarkLargeFullSampleUnderperformanceGreen(t *testing.T) {
	periods := []modelHealthPeriod{
		{Key: "3y", ExcessValuation: 0},
		{Key: "5y", ExcessValuation: -0.03},
		{Key: "all", ExcessValuation: -0.25},
		{Key: "out", ExcessValuation: 0.02},
	}
	status, message := healthStatus(periods)
	if status == "green" || !strings.Contains(message, "5") {
		t.Fatalf("large full-sample underperformance should be visible: %s %s", status, message)
	}
}

// WP-9 遗留：空库时 /api/model/health 曾返回 500；现在返回 200 + sufficient:false，前端按“数据不足”处理。
func TestModelHealthEmptyStoreReturnsInsufficient(t *testing.T) {
	h := newTestServer(t)
	w := do(h, http.MethodGet, "/api/model/health", "", testAdminCookies(t, h), "")
	if w.Code != http.StatusOK {
		t.Fatalf("empty store model health: %d %s", w.Code, w.Body)
	}
	var got modelHealthResponse
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Sufficient || got.Status != "insufficient" || got.Reason == "" || got.GeneratedAt == "" || got.Periods == nil || len(got.Periods) != 0 {
		t.Fatalf("empty store should be insufficient with empty periods: %+v", got)
	}
	if !strings.Contains(w.Body.String(), `"periods":[]`) {
		t.Fatalf("periods must serialize as [] for the frontend: %s", w.Body)
	}
}

func TestModelHealthShortHistoryReturnsInsufficient(t *testing.T) {
	h, st := newTestServerStore(t)
	var points []ds.Point
	day := time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)
	for len(points) < 20 {
		if day.Weekday() != time.Saturday && day.Weekday() != time.Sunday {
			points = append(points, ds.Point{Date: day.Format(time.DateOnly), Value: 4000 + float64(len(points))})
		}
		day = day.AddDate(0, 0, 1)
	}
	if _, err := st.UpsertPoints(t.Context(), ds.CNHS300Close, "csindex", points, time.Now()); err != nil {
		t.Fatal(err)
	}
	w := do(h, http.MethodGet, "/api/model/health", "", testAdminCookies(t, h), "")
	var got modelHealthResponse
	if err := json.Unmarshal(w.Body.Bytes(), &got); w.Code != http.StatusOK || err != nil {
		t.Fatalf("short history: %d %s (%v)", w.Code, w.Body, err)
	}
	if got.Sufficient || got.Status != "insufficient" || !strings.Contains(got.Reason, "交易日") {
		t.Fatalf("short history should be insufficient: %+v", got)
	}
}

type healthWriter struct {
	*httptest.ResponseRecorder
	onHeader func()
}

func (w healthWriter) WriteHeader(code int) {
	w.ResponseRecorder.WriteHeader(code)
	w.onHeader()
}

// 先不让第一份响应发完，模拟两个窗口同时打开估值页。短历史不会写入 24 小时缓存。
func TestModelHealthOverlappingColdRequests(t *testing.T) {
	s, _, st := newTestServerWithStore(t)
	points := []ds.Point{{Date: "2026-12-18", Value: 4000}}
	if _, err := st.UpsertPoints(t.Context(), ds.CNHS300Close, "csindex", points, time.Now()); err != nil {
		t.Fatal(err)
	}
	first, second := httptest.NewRecorder(), httptest.NewRecorder()
	request := func() *http.Request { return httptest.NewRequest(http.MethodGet, "/api/model/health", nil) }
	s.modelHealth(healthWriter{first, func() { s.modelHealth(second, request()) }}, request())
	for _, resp := range []*httptest.ResponseRecorder{first, second} {
		var got modelHealthResponse
		if resp.Code != http.StatusOK || json.Unmarshal(resp.Body.Bytes(), &got) != nil || got.Status != "insufficient" {
			t.Fatalf("overlapping requests: %d %s", resp.Code, resp.Body)
		}
	}
}
