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
	stock := Curve{Dates: []string{c.Dates[0], c.Dates[365]}, Equity: []float64{1, 1.1}}
	check(Align([]Curve{stock, c}, &stock))
}
