package registry

import (
	"math"
	"testing"
	"time"

	"market-thermometer/internal/backtest"
)

func TestCryptoAnnualization(t *testing.T) {
	r := backtest.CustomResult{Days: 366, Spec: backtest.CustomSpec{Target: backtest.CustomTarget{Kind: "crypto"}}}
	r.Summary.Turnover = new(2.0)
	if v := FromCustomResult(r).Turnover; v == nil {
		t.Error("missing turnover")
	} else if math.Abs(*v-2) > 1e-9 {
		t.Errorf("turnover %g", *v)
	}
	c := Curve{Periods: r.Spec.Periods()}
	for i := range 366 {
		c.Dates = append(c.Dates, time.Date(2025, 1, 1+i, 0, 0, 0, 0, time.UTC).Format(time.DateOnly))
		c.Equity = append(c.Equity, 1+float64(i)/3650)
	}
	check := func(out CompareResult) {
		t.Helper()
		if out.Benchmark == nil || out.Note == "" {
			t.Fatalf("missing benchmark or calendar note")
		}
		for _, s := range append(out.Series, *out.Benchmark) {
			if s.CAGR == nil {
				t.Error("missing CAGR")
			} else if math.Abs(*s.CAGR-.1) > 1e-9 {
				t.Errorf("wrong annualization: %g", *s.CAGR)
			}
		}
	}
	check(Align([]Curve{c}, &c))
	stock := Curve{}
	for i := range 26 {
		j := i * 365 / 25
		stock.Dates = append(stock.Dates, c.Dates[j])
		stock.Equity = append(stock.Equity, c.Equity[j])
	}
	check(Align([]Curve{stock, c}, &stock))
}

func TestCompareAnnualizationAfterAlignment(t *testing.T) {
	c := Curve{Periods: 365}
	for i := range 30 {
		c.Dates = append(c.Dates, time.Date(2026, 1, i+1, 0, 0, 0, 0, time.UTC).Format(time.DateOnly))
		c.Equity = append(c.Equity, 1+.01*float64(i))
	}
	for _, n := range []int{2, 25, 26} {
		short := Curve{Dates: c.Dates[:n], Equity: c.Equity[:n], Periods: c.Periods}
		out := Align([]Curve{c, short}, &c)
		if out.Benchmark == nil || (out.Benchmark.CAGR != nil) != (n >= 26) {
			t.Errorf("benchmark n=%d: %+v", n, out.Benchmark)
		}
		for _, s := range out.Series {
			if s.TotalRet == nil || s.MaxDD == nil || (s.CAGR != nil) != (n >= 26) || (s.Excess != nil) != (n >= 26) {
				t.Errorf("n=%d: %+v", n, s)
			}
		}
	}
}
