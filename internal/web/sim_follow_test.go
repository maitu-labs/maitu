package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"market-thermometer/internal/backtest"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/sim"
	"market-thermometer/internal/store"
)

func TestSimFollowEndpointsValidateModeAndKeepAccountBoundaries(t *testing.T) {
	h, st := newTestServerStore(t)
	cookies := testAdminCookies(t, h)
	ctx := t.Context()
	now := time.Now()
	if _, err := st.UpsertPoints(ctx, ds.CNHS300Close, "csindex", []ds.Point{{Date: "2026-11-27", Value: 4100}}, now); err != nil {
		t.Fatal(err)
	}
	account, err := st.CreateSimAccount(ctx, store.SimAccount{Name: "提案测试", Cash: 10000, Start: "2026-11-30", Params: sim.DefaultParams()}, now)
	if err != nil {
		t.Fatal(err)
	}
	cached, err := st.SimAccount(ctx, account)
	if err != nil || cached.FollowMode != "off" || cached.FollowStrategyID != 0 {
		t.Fatalf("expected safe account defaults: %+v %v", cached, err)
	}
	strategy, err := st.SaveCustomStrategy(ctx, store.CustomStrategyItem{Name: "测试", Spec: backtest.CustomSpec{
		Target: backtest.CustomTarget{Kind: "fund", Code: "510300"}, BuyRules: []backtest.CustomRule{{Type: "roc", Op: "gte", Param1: 1}}, StopLossPct: 8,
	}}, now)
	if err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/api/sim/accounts/%d", account)
	for _, req := range []struct {
		method, suffix, body string
		status               int
	}{
		{http.MethodPut, "/follow", `{"mode":"live"}`, http.StatusBadRequest},
		{http.MethodPut, "/follow", `{"mode":"auto_sim","strategyId":9999}`, http.StatusBadRequest},
		{http.MethodPut, "/follow", fmt.Sprintf(`{"mode":"proposal","strategyId":%d}`, strategy), http.StatusOK},
		{http.MethodGet, "/proposals", "", http.StatusOK},
		{http.MethodPost, "/proposals/9999/approve", `{}`, http.StatusNotFound},
		{http.MethodGet, "/attribution", "", http.StatusOK},
		{http.MethodGet, "/attribution?from=2026-01-05", "", http.StatusOK},
		{http.MethodGet, "/attribution?from=2026-02-30", "", http.StatusBadRequest},
	} {
		w := do(h, req.method, path+req.suffix, req.body, cookies, "http://mt.local")
		if w.Code != req.status {
			t.Fatalf("%s %s: %d %s", req.method, req.suffix, w.Code, w.Body)
		}
		if req.suffix == "/attribution" {
			var out struct {
				Items  []sim.HoldingAttribution
				Equity float64
			}
			if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || out.Items == nil || len(out.Items) != 0 || out.Equity != 10000 {
				t.Fatalf("empty attribution: %+v %v", out, err)
			}
		}
	}
}
