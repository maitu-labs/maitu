package web

import (
	"math"
	"reflect"
	"testing"
	"time"

	"market-thermometer/internal/backtest"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/engine"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/strategy"
)

func TestThermoHistoryMatchesRepeatedSignals(t *testing.T) {
	srv, _, st := newTestServerWithStore(t)
	ctx := t.Context()
	close := weekdayPoints("2018-01-01", 1100, 3000)
	pe := weekdayPoints("2018-01-01", 1100, 12)
	for i := range close {
		close[i].Value += 300 * math.Sin(float64(i)/25)
		pe[i].Value += 3 * math.Sin(float64(i)/50)
	}
	for metric, points := range map[ds.MetricID][]ds.Point{ds.CNHS300Close: close, ds.CNHS300PE: pe} {
		if _, err := st.UpsertPoints(ctx, metric, "fixture", points, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	p := engine.CalibratedParams()
	p.ValuationMode = engine.ValuationPE
	days, _, err := job.LoadDays(ctx, st, srv.hub, market.CN, p)
	if err != nil {
		t.Fatal(err)
	}
	_, events := engine.RunSignals(days, p.SignalRules())
	want := backtest.Run(days, events, trackBacktestConfig(p))
	got, reason := runThermometerBacktest(ctx, srv, p)
	if reason != "" || len(want.Events) == 0 || !reflect.DeepEqual(got, want) {
		t.Fatalf("different backtest: %s, days=%d/%d events=%d/%d", reason, got.Days, want.Days, len(got.Events), len(want.Events))
	}
}

func TestCompareRunsSignalsOncePerParamsAndGeneration(t *testing.T) {
	srv, _, st := newTestServerWithStore(t)
	ctx := t.Context()
	item, _, _, err := srv.findStrategy(ctx, "builtin:thermo-layered")
	if err != nil {
		t.Fatal(err)
	}
	var gen uint64
	calls := 0
	ov := compareOverrides{history: shareThermoHistory(func() uint64 { return gen }, func(p engine.Params) (strategy.Result, error) {
		calls++
		result, _, err := job.Run(ctx, st, srv.hub, market.CN, p)
		return result, err
	})}
	if _, err := st.UpsertPoints(ctx, ds.CNHS300Close, "fixture", weekdayPoints("2020-01-01", 300, 3000), time.Now()); err != nil {
		t.Fatal(err)
	}
	run := func() strategyRun {
		t.Helper()
		r, err := srv.runStrategyEngine(ctx, item, ov, false)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if a, b := run(), run(); calls != 1 || !reflect.DeepEqual(a, b) {
		t.Fatalf("same saved parameters: %d runs", calls)
	}
	gen++
	run()
	p := *item.params
	p.Signal.Pullback++
	item.params = &p
	run()
	if calls != 3 {
		t.Fatalf("data revision and changed rule must each rerun: %d", calls)
	}
}
