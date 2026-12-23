package job

import (
	"errors"
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"market-thermometer/internal/backtest"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

func cryptoBacktestFixture(t *testing.T) (*Runner, time.Time) {
	t.Helper()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "crypto-bt.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	start := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	var spot, perp []ds.Kline
	for i := range 200 {
		ts := start.AddDate(0, 0, i).UnixMilli()
		c := 100 * math.Pow(1.002, float64(i)) * (1 + 0.05*math.Sin(float64(i)/9))
		spot = append(spot, ds.Kline{T: ts, Open: c, High: c * 1.01, Low: c * 0.99, Close: c, Volume: 1000})
		perp = append(perp, ds.Kline{T: ts, Open: c * 1.001, High: c * 1.011, Low: c * 0.991, Close: c * 1.001, Volume: 2000})
	}
	if err := st.SaveKlinesMarket(t.Context(), "binance", "spot", "BTCUSDT", "1d", spot); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveKlinesMarket(t.Context(), "okx", "perp", "BTCUSDT", "1d", perp); err != nil {
		t.Fatal(err)
	}
	// 「现在」在第 200 根日 K（未收盘）当天：第 199 根（索引 199）尚未收盘须剔除
	now := start.AddDate(0, 0, 199).Add(6 * time.Hour)
	r := NewRunner(st, &ds.Hub{}, market.CN, now)
	r.now = func() time.Time { return now }
	return r, now
}

func cryptoSpec(market, venue string) backtest.CustomSpec {
	return backtest.CustomSpec{
		Target:      backtest.CustomTarget{Kind: "crypto", Code: "btc-usdt", Market: market, Venue: venue},
		From:        "2025-01-01",
		BuyRules:    []backtest.CustomRule{{Type: "price_ma", Op: "gt", Param1: 10}},
		SellRules:   []backtest.CustomRule{{Type: "price_ma", Op: "lt", Param1: 10}},
		PositionPct: 1, CostBps: 10, StopLossPct: 8,
	}
}

func TestCryptoCustomBacktestSpotAndPerp(t *testing.T) {
	r, _ := cryptoBacktestFixture(t)
	ctx := t.Context()
	spot, err := r.RunCustomBacktest(ctx, cryptoSpec("", ""), false)
	if err != nil {
		t.Fatal(err)
	}
	if spot.Spec.Target.Code != "BTCUSDT" || spot.Spec.Target.Venue != "binance" || spot.Spec.Target.Market != "spot" || spot.Days != 199 {
		t.Fatalf("spot target=%+v days=%d", spot.Spec.Target, spot.Days)
	}
	if spot.To != "2025-07-18" {
		t.Fatalf("unclosed daily bar not dropped: to=%s", spot.To)
	}
	if spot.Summary.Trades == 0 || len(spot.Equity) != spot.Days {
		t.Fatalf("no trades: %+v", spot.Summary)
	}
	// 加密按 365 天年化
	bench := spot.BenchEquity
	want := math.Pow(bench[len(bench)-1]/bench[0], 365.0/float64(len(bench)-1)) - 1
	if math.Abs(spot.Summary.BenchCAGR-want) > 1e-4 { // 指标保留 4 位小数；按 242 天年化会相差数倍
		t.Fatalf("bench CAGR %.6f want %.6f (365-day annualization)", spot.Summary.BenchCAGR, want)
	}
	perp, err := r.RunCustomBacktest(ctx, cryptoSpec("perp", "okx"), false)
	if err != nil || perp.Spec.Target.Venue != "okx" || perp.Days != 199 {
		t.Fatalf("perp: %+v %v", perp.Spec.Target, err)
	}
	if _, err := r.RunCustomBacktest(ctx, cryptoSpec("perp", "binance"), false); err == nil || !strings.Contains(err.Error(), "本地没有") {
		t.Fatalf("missing venue data: %v", err)
	}
	// 参数扫描与样本内外复用同一引擎
	spec := cryptoSpec("", "")
	spec.Split = "2025-05-01"
	split, err := r.RunCustomBacktest(ctx, spec, false)
	if err != nil || split.InSample == nil || split.OutSample == nil {
		t.Fatalf("in/out sample: %v", err)
	}
	scan, err := r.ScanCustomBacktest(ctx, cryptoSpec("", ""), []backtest.ScanAxis{{Field: "stopLossPct", Values: []float64{5, 10}}})
	if err != nil || len(scan.Cells) != 1 || len(scan.Cells[0]) != 2 {
		t.Fatalf("scan: %+v %v", scan, err)
	}
}

func TestCryptoCustomBacktestRejectsAShareRulesAndSimFollow(t *testing.T) {
	r, now := cryptoBacktestFixture(t)
	ctx := t.Context()
	for name, mutate := range map[string]func(*backtest.CustomSpec){
		"thermo": func(s *backtest.CustomSpec) {
			s.BuyRules = append(s.BuyRules, backtest.CustomRule{Type: "thermo", Op: "lt", Value: 30})
		},
		"pe": func(s *backtest.CustomSpec) {
			s.SellRules = append(s.SellRules, backtest.CustomRule{Type: "pe", Op: "gt", Value: 30})
		},
		"dividend": func(s *backtest.CustomSpec) {
			s.BuyRules = append(s.BuyRules, backtest.CustomRule{Type: "div_yield", Op: "gt", Value: 3})
		},
		"benchmark": func(s *backtest.CustomSpec) { s.Benchmark = "000300" },
		"symbol":    func(s *backtest.CustomSpec) { s.Target.Code = "比特币" },
		"market":    func(s *backtest.CustomSpec) { s.Target.Market = "futures" },
	} {
		spec := cryptoSpec("", "")
		mutate(&spec)
		if _, err := r.RunCustomBacktest(ctx, spec, false); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if err := validateFollowTarget(cryptoSpec("", "")); !errors.Is(err, ErrCryptoNotTradable) {
		t.Fatalf("follow target: %v", err)
	}
	if _, _, err := r.planFromStrategy(ctx, 1, cryptoSpec("", ""), StrategyRef{AllocPct: 1}, now); !errors.Is(err, ErrCryptoNotTradable) {
		t.Fatalf("plan from strategy: %v", err)
	}
}

func TestCryptoStrategiesAreKeptOutOfComboAndWatch(t *testing.T) {
	r, _ := cryptoBacktestFixture(t)
	ctx := t.Context()
	id, err := r.store.SaveCustomStrategy(ctx, store.CustomStrategyItem{Name: "BTC 均线", Spec: cryptoSpec("", "")}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	_, err = r.RunComboBacktest(ctx, []ComboSelection{{StrategyID: id}, {Thermo: "hold"}}, nil, "fixed_monthly", backtest.ComboPeriod{})
	if !errors.Is(err, ErrCryptoNoCombo) {
		t.Fatalf("combo with a crypto strategy: %v", err)
	}
}
