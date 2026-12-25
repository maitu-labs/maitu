package backtest

import (
	"math"
	"testing"
	"time"
)

func rotationSeries(closes ...float64) []CustomSeriesPoint {
	out := []CustomSeriesPoint{}
	for i, close := range closes {
		if close > 0 {
			date := time.Date(2026, 1, i+1, 0, 0, 0, 0, time.UTC).Format(time.DateOnly)
			out = append(out, CustomSeriesPoint{Date: date, Close: close})
		}
	}
	return out
}

func TestRotationEqualWeightAndCost(t *testing.T) {
	spec := RotationSpec{Universe: []string{"510300", "159915"}, Lookback: 2, Top: 2, Factor: "roc", Frequency: "days", Every: 1, Weighting: "equal", Filter: "positive", Split: "2026-01-05"}
	prices := map[string][]CustomSeriesPoint{"510300": rotationSeries(90, 95, 100, 110, 120, 130, 140), "159915": rotationSeries(85, 90, 100, 105, 110, 115, 120)}
	free := RunRotation(spec, prices)
	if len(free.Dates) != 7 || free.Weights["cash"][2] != 1 || math.Abs(free.Weights["510300"][3]-.5) > 1e-9 || math.Abs(free.Weights["159915"][3]-.5) > 1e-9 {
		t.Fatalf("positions should change at next close: %+v", free.Weights)
	}
	spec.CostBps = 10
	paid := RunRotation(spec, prices)
	if math.Abs(paid.Equity[3]-1/1.001) > 1e-12 || paid.Equity[6] >= free.Equity[6] || paid.InSample == nil || paid.OutSample == nil || len(paid.Yearly) != 1 {
		t.Fatalf("cost and period stats: %+v", paid)
	}
}

func TestRotationSafeAssetAndMissingTradingDay(t *testing.T) {
	spec := RotationSpec{Universe: []string{"510300", "159915"}, Lookback: 2, Top: 1, Factor: "roc", Frequency: "days", Every: 1, Weighting: "equal", Filter: "positive", SafeAsset: "511010"}
	prices := map[string][]CustomSeriesPoint{
		"510300": rotationSeries(100, 98, 96, 108, 0, 110, 112),
		"159915": rotationSeries(100, 99, 98, 97, 96, 95, 94),
		"511010": rotationSeries(100, 100, 100, 100, 100, 100, 100),
	}
	result := RunRotation(spec, prices)
	if result.Weights["511010"][3] != 1 || result.Weights["510300"][4] != 0 || result.Weights["cash"][4] != 1 || result.Weights["510300"][6] != 1 {
		t.Fatalf("safe asset, missing day and later fill: %+v", result.Weights)
	}
}

func TestRotationReportsClosedAndOpenHoldingRounds(t *testing.T) {
	spec := RotationSpec{Universe: []string{"510300", "159915"}, Lookback: 2, Top: 1, Factor: "roc", Frequency: "days", Every: 1, Weighting: "equal", Filter: "none"}
	prices := map[string][]CustomSeriesPoint{
		"510300": rotationSeries(90, 94, 100, 110, 115, 116, 117),
		"159915": rotationSeries(100, 100, 100, 106, 150, 160, 170),
	}
	result := RunRotation(spec, prices)
	if len(result.Trades) != 2 {
		t.Fatalf("unexpected rotation trades: %+v", result.Trades)
	}
	closed, open := result.Trades[0], result.Trades[1]
	if closed.Code != "510300" || closed.Open || closed.BuyDate != "2026-01-04" || closed.SellDate != "2026-01-06" || closed.HoldDays != 2 || math.Abs(closed.Ret-(116.0/110-1)) > 1e-12 {
		t.Fatalf("closed trade: %+v", closed)
	}
	if open.Code != "159915" || !open.Open || open.BuyDate != closed.SellDate || math.Abs(open.Ret-(170.0/160-1)) > 1e-12 {
		t.Fatalf("open trade: %+v", open)
	}
	spec.CostBps = 10
	paid := RunRotation(spec, prices)
	if len(paid.Trades) != 2 || paid.Trades[0].Ret >= closed.Ret || paid.Trades[1].Ret >= open.Ret {
		t.Fatalf("rotation trade returns did not reflect fees: %+v", paid.Trades)
	}
}

func TestRotationBenchmarkInvestsFullyAndAddsNewListingAtRebalance(t *testing.T) {
	spec := RotationSpec{Universe: []string{"510300", "159915"}, Lookback: 2, Top: 1, Factor: "roc", Frequency: "days", Every: 2, Weighting: "equal", Filter: "none"}
	result := RunRotation(spec, map[string][]CustomSeriesPoint{
		"510300": rotationSeries(10, 20, 30, 40, 40, 60),
		"159915": rotationSeries(0, 0, 10, 10, 20, 20),
	})
	want := []float64{1, 2, 3, 4, 6, 7}
	if len(result.BenchEquity) != len(want) {
		t.Fatalf("benchmark equity: %v", result.BenchEquity)
	}
	for i, value := range want {
		if math.Abs(result.BenchEquity[i]-value) > 1e-12 {
			t.Fatalf("benchmark equity=%v, want %v", result.BenchEquity, want)
		}
	}
}

func TestRotationTiedScoresUseCode(t *testing.T) {
	prices := map[string][]CustomSeriesPoint{"510300": rotationSeries(10, 10, 10, 10, 11), "510500": rotationSeries(10, 10, 10, 10, 9)}
	for _, codes := range [][]string{{"510300", "510500"}, {"510500", "510300"}} {
		spec := rotationLimitSpec()
		spec.Universe = codes
		res := RunRotation(spec, prices)
		if len(res.Equity) != 5 || !same(res.Equity[4], 1.1) {
			t.Errorf("codes=%v equity=%v", codes, res.Equity)
		}
	}
}

func TestRotationBenchmarkWaitsForResume(t *testing.T) {
	spec := rotationLimitSpec()
	spec.Universe = []string{"510300", "510500"}
	prices := map[string][]CustomSeriesPoint{"510300": rotationSeries(10, 0, 9, 9), "510500": rotationSeries(0, 10, 10, 12)}
	res := RunRotation(spec, prices)
	if len(res.BenchEquity) != 4 || !same(res.BenchEquity[2], .9) || !same(res.BenchEquity[3], .99) {
		t.Fatalf("benchmark=%v", res.BenchEquity)
	}
}

func TestRotationZeroVolumeBlocksTrades(t *testing.T) {
	spec := rotationLimitSpec()
	a := rotationSeries(10, 11, 12, 12, 12, 12)
	b := rotationSeries(12, 11, 10, 10, 10, 10)
	a[3].VolumeKnown = true
	res := RunRotation(spec, map[string][]CustomSeriesPoint{"510300": a, "159915": b})
	if len(res.Dates) != 6 || res.Weights["cash"][3] != 1 || !same(res.Weights["510300"][4], 1) {
		t.Fatalf("weights=%v", res.Weights)
	}
}
