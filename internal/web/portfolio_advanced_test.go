package web

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/portfolio"
	"market-thermometer/internal/store"
)

func TestPortfolioAdvancedAndTrialWeightsUseSavedHoldings(t *testing.T) {
	h, st := newTestServerStore(t)
	ctx := t.Context()
	now := time.Now()
	items := []store.PortfolioItem{{Kind: store.SecFund, Code: "510300", Weight: .65}, {Kind: store.SecFund, Code: "159915", Weight: .35}}
	id, err := st.SavePortfolio(ctx, store.Portfolio{Name: "风险测试组合", Items: items}, now)
	if err != nil {
		t.Fatal(err)
	}
	dates := []string{"2024-01-02", "2024-01-03", "2024-01-04", "2024-01-05", "2024-01-08"}
	stocks := map[string][]ds.StockBar{}
	var bench []ds.Point
	for i, date := range dates {
		bench = append(bench, ds.Point{Date: date, Value: 3000 + float64(i)})
		for j, item := range items {
			stocks[item.Code] = append(stocks[item.Code], ds.StockBar{Date: date, Close: 10 + float64(i+j)*float64(1+(i+j)%3), Mult: 1})
		}
	}
	if _, err := st.UpsertPoints(ctx, ds.CNHS300Close, "csindex", bench, now); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveStockBars(ctx, "fixture", stocks); err != nil {
		t.Fatal(err)
	}
	cookies := do(h, http.MethodPost, "/api/auth/login", `{"password":"correct-horse"}`, nil, "").Result().Cookies()
	path := fmt.Sprintf("/api/portfolios/%d", id)
	if _, err := st.UpsertPoints(ctx, ds.CNHS300TRClose, ds.HS300TREstimatedSource, bench, now); err != nil {
		t.Fatal(err)
	}
	analyze := func(start string) portfolio.Output {
		t.Helper()
		w := do(h, http.MethodGet, path+"/analysis?dca=100&start="+start, "", cookies, "")
		var reply struct{ Result portfolio.Output }
		if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil || w.Code != http.StatusOK {
			t.Fatalf("analysis: %d %s (%v)", w.Code, w.Body, err)
		}
		return reply.Result
	}
	tr := []ds.Point{{Date: dates[0], Value: 100}, {Date: dates[2], Value: 104}, {Date: dates[3], Value: 106}, {Date: dates[4], Value: 110}}
	if _, err := st.UpsertPoints(ctx, ds.CNHS300TRClose, "csindex", tr, now); err != nil {
		t.Fatal(err)
	}
	for _, start := range dates[:2] {
		r := analyze(start)
		if r.From != start || r.BenchGap != dates[1] || r.Bench != nil || len(r.BenchNAV) != 0 || r.Beta != nil || len(r.Years) != 1 || r.Years[0].Excess != nil || r.DCA == nil || r.DCA.BenchValue != nil || r.DCA.Invested != 100 {
			t.Fatalf("missing real TR should preserve portfolio only: %+v", r)
		}
	}
	if r := analyze(dates[2]); r.Bench == nil || math.Abs(r.Bench.TotalRet-(110.0/104-1)) > 1e-10 {
		t.Fatalf("gap outside requested dates: %+v", r)
	}
	if _, err := st.UpsertPoints(ctx, ds.CNHS300TRClose, "csindex", []ds.Point{{Date: dates[1], Value: 102}}, now); err != nil {
		t.Fatal(err)
	}
	if r := analyze(""); r.Bench == nil || math.Abs(r.Bench.TotalRet-.1) > 1e-10 || r.DCA == nil || r.DCA.BenchValue == nil || *r.DCA.BenchValue != 110 {
		t.Fatalf("expected real TR for portfolio and DCA: %+v", r)
	}
	w := do(h, http.MethodGet, path+"/advanced?maxWeight=0.6", "", cookies, "")
	var advanced portfolio.AdvancedOutput
	if err := json.Unmarshal(w.Body.Bytes(), &advanced); err != nil || w.Code != http.StatusOK || len(advanced.Allocation.Cloud) != 300 || len(advanced.Stress) != 6 {
		t.Fatalf("advanced result: %d %s (%v)", w.Code, w.Body, err)
	}
	if b := advanced.Stress[4].Benchmark; b == nil || math.Abs(b.Return-.1) > 1e-10 {
		t.Fatalf("stress benchmark: %+v", b)
	}
	w = do(h, http.MethodPost, path+"/analysis", `{"weights":{"fund:510300":0.35,"fund:159915":0.65}}`, cookies, "http://mt.local")
	var reply struct{ Portfolio store.Portfolio }
	if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil || w.Code != http.StatusOK || len(reply.Portfolio.Items) != 2 || reply.Portfolio.Items[0].Weight != .35 {
		t.Fatalf("trial result: %d %s (%v)", w.Code, w.Body, err)
	}
	saved, err := st.Portfolio(ctx, id)
	if err != nil || saved.Items[0].Weight != .65 {
		t.Fatalf("trial changed the saved portfolio: %v (%v)", saved, err)
	}
	w = do(h, http.MethodPost, path+"/analysis", `{"weights":{"fund:588000":1}}`, cookies, "http://mt.local")
	if w.Code != http.StatusBadRequest {
		t.Fatalf("accepted a security outside the portfolio: %d", w.Code)
	}
}
