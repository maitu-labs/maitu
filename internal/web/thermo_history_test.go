package web

import (
	"encoding/json"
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
	srv, h, st := newTestServerWithStore(t)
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

	// 用同一份有实际事件的旧算法结果，核对消融基线、组合子策略和模型体检的全样本。
	if err := st.SaveParams(ctx, "test", p, true, time.Now()); err != nil {
		t.Fatal(err)
	}
	req := strategyRequester(t, h)
	cfg := backtest.DefaultConfig()
	cfg.Position = p.Position
	t.Run("ablation", func(t *testing.T) {
		var result struct{ Rows []backtest.AblationRow }
		if err := json.Unmarshal(req("POST", "/api/backtest/ablation", "{}", 200), &result); err != nil {
			t.Fatal(err)
		}
		if len(result.Rows) == 0 || result.Rows[0].Key != "base" {
			t.Fatal("missing baseline")
		}
		row := result.Rows[0]
		in, out := cfg, cfg
		in.To, out.From = cfg.Split, cfg.Split
		for i, c := range []backtest.Config{cfg, in, out} {
			want := backtest.SummarizeAblation(backtest.Run(days, events, c))
			if got := []backtest.AblationPeriod{row.All, row.In, row.Out}[i]; got != want {
				t.Fatalf("period %d: got %+v, want %+v", i, got, want)
			}
		}
	})
	cfg.CostBps = 5
	legacy := backtest.Run(days, events, cfg)
	t.Run("combo", func(t *testing.T) {
		selections := []job.ComboSelection{{Thermo: "thermometer"}, {Thermo: "layered"}}
		weights := []float64{1, 2}
		period := backtest.ComboPeriod{CostBps: cfg.CostBps}
		var members []backtest.ComboMember
		for _, sel := range selections {
			for _, line := range legacy.Strategies {
				if line.Name == sel.Thermo {
					members = append(members, backtest.ComboMember{Name: line.Label, Dates: legacy.Dates, Equity: line.Equity})
				}
			}
		}
		want, err := backtest.RunStrategyComboPeriod(members, weights, "fixed", period)
		if err != nil {
			t.Fatal(err)
		}
		got, err := srv.runner.RunComboBacktest(ctx, selections, weights, "fixed", period)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("combo mismatch: %v", err)
		}
	})
	t.Run("model health", func(t *testing.T) {
		var result modelHealthResponse
		if err := json.Unmarshal(req("GET", "/api/model/health", "", 200), &result); err != nil {
			t.Fatal(err)
		}
		want, _ := healthPeriod("all", "全样本", legacy)
		for _, row := range result.Periods {
			if row.Key == "all" && row == want {
				return
			}
		}
		t.Fatalf("missing matching full period: %+v, want %+v", result.Periods, want)
	})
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
