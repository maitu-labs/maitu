package job

import (
	"math"
	"path/filepath"
	"testing"
	"time"

	"market-thermometer/internal/quote"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

// v7-W3：盘中“涨跌幅 (%)”告警的口径。A 股、ETF、指数快照的 ChangePct 是比率，告警阈值是百分数；
// 之前直接拿比率比阈值，≥5 永远不触发、≥0 只要涨就触发。加密的 Pct24h 本来就是百分数，不能再乘。
func TestAlertSampleChangeIsPercent(t *testing.T) {
	cn := func(kind, code string) quote.Quote {
		return quote.Quote{Kind: kind, Code: code, Price: 105, PreClose: 100, ChangePct: 0.05, Time: "2026-12-21 10:00:00", Trading: true}
	}
	for _, q := range []quote.Quote{cn("stock", "600519"), cn("fund", "510300"), cn("index", "sh000300")} {
		price, change, at, needTrading, ok := alertSample(q)
		if !ok || !needTrading || price != 105 || change == nil || math.Abs(*change-5) > 1e-9 || at.IsZero() {
			t.Fatalf("%s:%s sample = %v %v %v %v %v, want price 105 change 5%%", q.Kind, q.Code, price, change, at, needTrading, ok)
		}
	}

	pct := 6.5
	price, change, _, needTrading, ok := alertSample(CryptoTick{Symbol: "BTCUSDT", Price: 90000, Pct24h: &pct, Time: time.Now()})
	if !ok || needTrading || price != 90000 || change == nil || *change != 6.5 {
		t.Fatalf("crypto sample = %v %v %v %v, want change 6.5 unchanged", price, change, needTrading, ok)
	}

	// 停牌、非交易时段的快照不参与评估。
	closed := cn("stock", "600519")
	closed.Trading = false
	if _, _, _, _, ok := alertSample(closed); ok {
		t.Fatal("non-trading quote must not be sampled")
	}
	// 昨收缺失时涨跌幅算不出（NaN），价格照常参与。
	noPre := cn("stock", "600519")
	noPre.PreClose = 0
	if _, change, _, _, ok := alertSample(noPre); !ok || change == nil || !math.IsNaN(*change) {
		t.Fatalf("missing preClose should give NaN change, got %v %v", change, ok)
	}
	// 美股没有告警链路：美股报价不是告警样本。
	if _, _, _, _, ok := alertSample(USQuote{Symbol: "AAPL", Price: 200, Pct: 1.5}); ok {
		t.Fatal("US quotes have no alert path")
	}
}

// 端到端：A 股涨跌幅 ≥4% 的规则，快照从 +3% 走到 +5% 时触发一次，记录里的值是百分数 5。
func TestStockChangePctAlertTriggersOnPercentThreshold(t *testing.T) {
	ctx := t.Context()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "change-pct.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	start := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	rule, err := st.SavePriceAlert(ctx, store.PriceAlert{Kind: "stock", Code: "600519", Metric: "change_pct", Op: "gte", Threshold: 4, Enabled: true, CooldownMin: 60}, start)
	if err != nil {
		t.Fatal(err)
	}
	hub := NewLiveQuoteHub(nil, nil, func() bool { return true })
	defer hub.Close()
	engine := NewAlertEngine(st, hub, nil, func() time.Time { return start })
	for i, ratio := range []float64{0.03, 0.05} {
		_, change, _, _, ok := alertSample(quote.Quote{Kind: "stock", Code: "600519", Price: 100 * (1 + ratio), PreClose: 100, ChangePct: ratio, Time: "2026-12-21 10:00:00", Trading: true})
		if !ok {
			t.Fatal("sample rejected")
		}
		at := start.Add(time.Duration(i) * time.Minute)
		if err := engine.observe(ctx, rule, *change, at, at); err != nil {
			t.Fatal(err)
		}
	}
	logs, err := st.PriceAlertLogs(ctx, 10)
	if err != nil || len(logs) != 1 || math.Abs(logs[0].Value-5) > 1e-9 {
		t.Fatalf("want one trigger at 5%%, got %+v, %v", logs, err)
	}
}
