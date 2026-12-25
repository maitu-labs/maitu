package job

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"market-thermometer/internal/backtest"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

func TestCustomBacktestSupportsCNAndGlobalIndicesAndCustomBenchmark(t *testing.T) {
	ctx := t.Context()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "indices.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Date(2026, 12, 1, 18, 0, 0, 0, ds.Shanghai)
	r := NewRunner(st, &ds.Hub{}, market.CN, now)
	r.now = func() time.Time { return now }
	var unwanted atomic.Int32
	r.globalIndexFallback = func(context.Context, ds.GlobalMarketDef, time.Time, time.Time) (string, []ds.IndexDailyBar, error) {
		unwanted.Add(1)
		return "", nil, errors.New("unexpected global fetch")
	}
	r.indexFallback = func(context.Context, string, bool, time.Time, time.Time, time.Time) (string, []ds.IndexDailyBar, error) {
		unwanted.Add(1)
		return "", nil, errors.New("unexpected domestic fetch")
	}
	dates := []string{"2026-11-23", "2026-11-24", "2026-11-25", "2026-11-26", "2026-11-27", "2026-11-30"}
	var sample []ds.IndexDailyBar
	for i, date := range dates {
		sample = append(sample, ds.IndexDailyBar{Date: date, Close: float64(100 + 2*i)})
	}
	for _, code := range []string{"399006", "global:NDX"} {
		if err := st.UpsertIndexBars(ctx, code, "fixture", sample, now); err != nil {
			t.Fatal(err)
		}
	}
	// Input dates include target-only sessions and a future benchmark value after the requested span.
	legacy := []ds.Point{{Date: dates[0], Value: 200}, {Date: dates[2], Value: 205}, {Date: dates[5], Value: 208}, {Date: "2026-12-01", Value: 999}}
	if _, err := st.UpsertPoints(ctx, ds.CNHS300Close, "fixture-legacy", legacy, now); err != nil {
		t.Fatal(err)
	}
	spec := backtest.CustomSpec{
		Target: backtest.CustomTarget{Kind: "index"},
		From:   dates[0], To: dates[5],
		BuyRules: []backtest.CustomRule{{Type: "roc", Op: "gt", Param1: 1, Value: 0}}, StopLossPct: 8,
	}
	for _, code := range []string{"399006", "global:NDX"} {
		spec.Target.Code, spec.Benchmark = code, ""
		result, err := r.RunCustomBacktest(ctx, spec, true)
		if err != nil || result.Summary.BenchRet != .1 || result.Days != len(dates) || len(result.Trades) != 1 {
			t.Fatalf("%s default benchmark: %+v, %v", code, result, err)
		}
		spec.Benchmark = "000300"
		result, err = r.RunCustomBacktest(ctx, spec, true)
		if err != nil || result.Summary.BenchRet != .04 || !slices.Equal(result.BenchEquity, []float64{1, 1, 1.025, 1.025, 1.025, 1.04}) {
			t.Fatalf("%s aligned benchmark: %+v, %v", code, result.BenchEquity, err)
		}
	}
	if unwanted.Load() != 0 {
		t.Fatalf("served cached histories with %d external requests", unwanted.Load())
	}
}

func TestStrategyIndexFetchesAndPersistsMissingGlobalHistory(t *testing.T) {
	ctx := t.Context()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "index-fetch.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Date(2026, 12, 1, 18, 0, 0, 0, ds.Shanghai)
	r := NewRunner(st, &ds.Hub{}, market.CN, now)
	r.now = func() time.Time { return now }
	var calls atomic.Int32
	r.globalIndexFallback = func(_ context.Context, def ds.GlobalMarketDef, from, to time.Time) (string, []ds.IndexDailyBar, error) {
		calls.Add(1)
		if def.Code != "NDX" || from.Format(time.DateOnly) != "2005-01-01" || to.Format(time.DateOnly) != "2026-11-30" {
			return "", nil, errors.New("wrong missing global history range")
		}
		return "fixture", []ds.IndexDailyBar{{Date: "2026-11-27", Close: 20000}, {Date: "2026-11-30", Close: 20100}}, nil
	}
	for range 2 {
		out, err := r.LoadStrategyIndex(ctx, "global:NDX", "2026-11-27", "", true)
		if err != nil || len(out) != 2 || out[1].Close != 20100 {
			t.Fatalf("global history: %+v, %v", out, err)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("global history fetched %d times", calls.Load())
	}
}

func TestBenchmarkRejectsStaleTail(t *testing.T) {
	now := at("2026-12-25", "18:00")
	s, _ := newTestScheduler(t, &now)
	r := s.runner
	r.now = func() time.Time { return now }
	ctx := t.Context()
	failed := errors.New("upstream unavailable")
	r.indexFallback = func(context.Context, string, bool, time.Time, time.Time, time.Time) (string, []ds.IndexDailyBar, error) {
		return "", nil, failed
	}
	for _, code := range []string{"399006", "global:NDX"} {
		if err := r.store.UpsertIndexBars(ctx, code, "fixture", []ds.IndexDailyBar{{Date: "2026-12-23", Close: 95}, {Date: "2026-12-24", Close: 100}}, now); err != nil {
			t.Fatal(err)
		}
	}
	pts := []backtest.CustomSeriesPoint{{Date: "2026-12-24"}, {Date: "2026-12-25"}}
	spec := backtest.CustomSpec{Benchmark: "399006"}
	if _, err := r.applyStrategyBenchmark(ctx, pts, spec, true); !errors.Is(err, failed) {
		t.Errorf("lost cause: %v", err)
	}
	if _, err := r.applyStrategyBenchmark(ctx, pts, spec, false); err == nil {
		t.Error("missing benchmark silently carried")
	}
	spec.Benchmark = "global:NDX"
	if _, err := r.applyStrategyBenchmark(ctx, pts, spec, false); err != nil || pts[1].BenchmarkClose != 100 {
		t.Errorf("holiday: %v %v", pts, err)
	}
}

func TestBenchmarkCommonFinalDate(t *testing.T) {
	now := at("2026-12-24", "18:00")
	s, _ := newTestScheduler(t, &now)
	r, ctx := s.runner, t.Context()
	r.now = func() time.Time { return now }
	bars := []ds.IndexDailyBar{{Date: "2026-12-21", Close: 100}, {Date: "2026-12-22", Close: 101}, {Date: "2026-12-23", Close: 102}, {Date: "2026-12-24", Close: 103}}
	put := func(code string, rows []ds.IndexDailyBar) {
		if err := r.store.UpsertIndexBars(ctx, code, "fixture", rows, now); err != nil {
			t.Fatal(err)
		}
	}
	put("399006", bars)
	put("global:NDX", bars[:3])
	spec := backtest.CustomSpec{Target: backtest.CustomTarget{Kind: "index", Code: "399006"}, Benchmark: "global:NDX", From: bars[0].Date, To: bars[3].Date, BuyRules: []backtest.CustomRule{{Type: "roc", Op: "gt", Param1: 1, Value: 0}}, StopLossPct: 8}
	check := func(want string) {
		t.Helper()
		res, err := r.RunCustomBacktest(ctx, spec, false)
		if err != nil || res.To != want || res.Spec.To != spec.To {
			t.Errorf("截止日=%s 配置=%s err=%v，期望 %s", res.To, res.Spec.To, err, want)
		}
	}
	check("2026-12-23")
	now = at("2026-12-25", "04:30")
	check("2026-12-23")
	now = at("2026-12-25", "08:00")
	if _, err := r.RunCustomBacktest(ctx, spec, false); err == nil {
		t.Error("定稿后缺数仍被沿用")
	}
	put("global:NDX", bars[3:])
	check("2026-12-24")
}
