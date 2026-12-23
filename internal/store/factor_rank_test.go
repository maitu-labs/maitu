package store

import (
	"math"
	"path/filepath"
	"testing"
	"time"

	"market-thermometer/internal/store/storetest"
)

func TestFactorCompositeRanksAreDeterministic(t *testing.T) {
	rows := []ScreenerRow{
		{Code: "600000", Kind: "stock", PETTM: new(10.0), PB: new(1.0), ROE: new(12.0), DivYieldTTM: new(2.0), ProfitYoY: new(8.0), Ret20: new(.1), Ret60: new(.2), Vol20: new(20.0)},
		{Code: "000001", Kind: "stock", PETTM: new(20.0), PB: new(2.0), ROE: new(8.0), DivYieldTTM: new(1.0), ProfitYoY: new(4.0), Ret20: new(.05), Ret60: new(.1), Vol20: new(30.0)},
	}
	one := factorCompositeRanks(rows)
	two := factorCompositeRanks(rows)
	if len(one) != 2 || one["600000"] != two["600000"] || one["000001"] != two["000001"] {
		t.Fatalf("factor ranks are not deterministic: first=%v second=%v", one, two)
	}
	if one["600000"] <= one["000001"] {
		t.Fatalf("expected stronger row to rank higher: %v", one)
	}
}

func TestFactorCompositeRanksAreCrossSectionalPercentilesAndExcludeFunds(t *testing.T) {
	rows := []ScreenerRow{
		{Code: "600000", Kind: "stock", PETTM: new(10.0), PB: new(1.0), ROE: new(30.0), DivYieldTTM: new(3.0), ProfitYoY: new(20.0), Ret20: new(.2), Ret60: new(.3), Vol20: new(10.0)},
		{Code: "000001", Kind: "stock", PETTM: new(20.0), PB: new(2.0), ROE: new(20.0), DivYieldTTM: new(2.0), ProfitYoY: new(10.0), Ret20: new(.1), Ret60: new(.2), Vol20: new(20.0)},
		{Code: "000002", Kind: "stock", PETTM: new(30.0), PB: new(3.0), ROE: new(10.0), DivYieldTTM: new(1.0), ProfitYoY: new(0.0), Ret20: new(0.0), Ret60: new(.1), Vol20: new(30.0)},
		{Code: "510300", Kind: "fund", PETTM: new(1.0), PB: new(.1), ROE: new(100.0), DivYieldTTM: new(20.0), ProfitYoY: new(100.0), Ret20: new(1.0), Ret60: new(1.0), Vol20: new(1.0)},
	}
	ranks := factorCompositeRanks(rows)
	if len(ranks) != 3 {
		t.Fatalf("factor rank should contain stocks only, got %v", ranks)
	}
	for code, want := range map[string]float64{"600000": 100, "000001": 50, "000002": 0} {
		if got := ranks[code]; got != want {
			t.Fatalf("%s composite percentile = %v, want %v (all=%v)", code, got, want, ranks)
		}
	}
}

func TestPercentileRanksHandlesTiesInOneSortedPass(t *testing.T) {
	got := percentileRanks([]float64{3, 1, 1, 2})
	want := []float64{100, 16.666666666666668, 16.666666666666668, 66.66666666666667}
	for i := range want {
		if math.Abs(got[i]-want[i]) > 1e-12 {
			t.Fatalf("percentile rank[%d] = %v, want %v", i, got[i], want[i])
		}
	}
}

func TestStockFactorRankDoesNotUseValuationPercentileFallback(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "factor-rank.db"), Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	value, err := st.StockFactorRank(t.Context(), "600000", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if value != nil {
		t.Fatalf("missing factor rank must stay missing, got %v", *value)
	}
}

func TestStockFactorRankReadsExactDateAndPrunesOldRows(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "factor-rank-data.db"), Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.SaveFactorRanks(t.Context(), "2026-11-01", map[string]float64{"600000": 40}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveFactorRanks(t.Context(), "2026-12-02", map[string]float64{"600000": 82.5}); err != nil {
		t.Fatal(err)
	}
	old, err := st.StockFactorRank(t.Context(), "600000", time.Date(2026, 11, 1, 0, 0, 0, 0, time.Local))
	if err != nil || old != nil {
		t.Fatalf("factor rank older than retention window must be pruned, value=%v err=%v", old, err)
	}
	value, err := st.StockFactorRank(t.Context(), "600000", time.Date(2026, 12, 2, 0, 0, 0, 0, time.Local))
	if err != nil || value == nil || *value != 82.5 {
		t.Fatalf("stored factor rank = %v, err=%v", value, err)
	}
	missing, err := st.StockFactorRank(t.Context(), "600000", time.Date(2026, 12, 1, 0, 0, 0, 0, time.Local))
	if err != nil || missing != nil {
		t.Fatalf("factor rank must require an exact date, value=%v err=%v", missing, err)
	}
}
