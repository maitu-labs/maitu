package job

import (
	"context"
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"market-thermometer/internal/config"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

func TestCompositePerpMetricValidation(t *testing.T) {
	perp := func(metric, op string, threshold float64) store.AlertCondition {
		return store.AlertCondition{Kind: "crypto", Code: "btc-usdt", Metric: metric, Op: op, Threshold: threshold}
	}
	ok := store.CompositeAlert{Name: "过热", Conditions: []store.AlertCondition{perp("funding_annual", "gte", 30), perp("perp_signal", "gte", 1)}}
	if err := ok.Validate(); err != nil || ok.Conditions[0].Code != "BTCUSDT" || !ok.HasPerpMetric() {
		t.Fatalf("valid perp rule: %v %+v", err, ok.Conditions)
	}
	if !strings.Contains(ok.DailyEvaluationNote(), "永续") {
		t.Fatalf("perp note: %q", ok.DailyEvaluationNote())
	}
	for name, conditions := range map[string][]store.AlertCondition{
		"stock kind":   {{Kind: "stock", Code: "600000", Metric: "funding_annual", Op: "gte", Threshold: 1}, perp("basis_pct", "gte", 0.1)},
		"cross":        {perp("funding_annual", "cross_up", 30), perp("basis_pct", "gte", 0.1)},
		"signal value": {perp("perp_signal", "gte", 2), perp("basis_pct", "gte", 0.1)},
		"signal op":    {perp("perp_signal", "gte", -1), perp("basis_pct", "gte", 0.1)},
		"mixed price":  {perp("funding_annual", "gte", 30), {Kind: "crypto", Code: "BTCUSDT", Metric: "price", Op: "gte", Threshold: 1}},
		"bad venue":    {{Kind: "crypto", Code: "BTCUSDT", Metric: "basis_pct", Op: "gte", Threshold: 1, Venue: "ftx"}, perp("basis_pct", "gte", 0.1)},
	} {
		a := store.CompositeAlert{Name: name, Conditions: conditions}
		if a.Validate() == nil {
			t.Errorf("%s accepted", name)
		}
	}
	freeze := store.CompositeAlert{Name: "冰点", Conditions: []store.AlertCondition{perp("perp_signal", "lte", -1), perp("funding_annual", "lte", -30)}}
	if err := freeze.Validate(); err != nil {
		t.Fatal(err)
	}
	if topics := (&AlertEngine{}).compositeTopics([]store.CompositeAlert{ok}); len(topics) != 0 {
		t.Fatalf("perp rules must not subscribe to realtime topics: %v", topics)
	}
}

func TestEvaluatePerpTriggersOnLocalDataAndDegradesSafely(t *testing.T) {
	ctx := t.Context()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "perp-alert.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Date(2026, 12, 1, 12, 30, 0, 0, time.UTC)
	hour := time.Hour.Milliseconds()
	base := now.Truncate(time.Hour).UnixMilli()
	// 资金费率每 8 小时 0.04%（年化 43.8%），持仓 24h +20%，基差 1% 且走阔
	var rates []ds.FundingRate
	for i := 6; i >= 0; i-- {
		rates = append(rates, ds.FundingRate{T: base - int64(i)*8*hour, Rate: 0.0004})
	}
	if err := st.SaveFundingRates(ctx, "okx", "BTCUSDT", rates); err != nil {
		t.Fatal(err)
	}
	var oi []ds.OpenInterest
	var perpBars, spotBars []ds.Kline
	for i := 30; i >= 0; i-- {
		ts := base - int64(i)*hour
		oi = append(oi, ds.OpenInterest{T: ts, OIUSD: 1e9 * (1 + 0.2*float64(30-i)/24)})
		perpBars = append(perpBars, ds.Kline{T: ts, Close: 100 + 1*float64(30-i)/30})
		spotBars = append(spotBars, ds.Kline{T: ts, Close: 100})
	}
	if err := st.SaveOpenInterest(ctx, "okx", "BTCUSDT", "1H", oi); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveKlinesMarket(ctx, "okx", "perp", "BTCUSDT", "1h", perpBars); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveKlinesMarket(ctx, "okx", "spot", "BTCUSDT", "1h", spotBars); err != nil {
		t.Fatal(err)
	}
	m, err := ComputePerpMetrics(ctx, st, "okx", "BTCUSDT", "1H", now)
	if err != nil {
		t.Fatal(err)
	}
	if m.FundingAnnual == nil || math.Abs(*m.FundingAnnual-43.8) > 1e-9 || m.OIGrowth24h == nil || math.Abs(*m.OIGrowth24h-(1.25/1.05-1)*100) > 1e-6 ||
		m.BasisPct == nil || math.Abs(*m.BasisPct-1) > 1e-9 || m.Signal == nil || *m.Signal != 1 {
		t.Fatalf("metrics: funding=%v oi=%v basis=%v signal=%v", deref(m.FundingAnnual), deref(m.OIGrowth24h), deref(m.BasisPct), deref(m.Signal))
	}

	alert, err := st.SaveCompositeAlert(ctx, store.CompositeAlert{Name: "BTC 杠杆过热", Logic: "and", CooldownMin: 60, Conditions: []store.AlertCondition{
		{Kind: "crypto", Code: "BTCUSDT", Metric: "funding_annual", Op: "gte", Threshold: 30},
		{Kind: "crypto", Code: "BTCUSDT", Metric: "perp_signal", Op: "gte", Threshold: 1},
	}}, now)
	if err != nil {
		t.Fatal(err)
	}
	hub := NewLiveQuoteHub(nil, nil, func() bool { return false })
	defer hub.Close()
	clock := now
	engine := NewAlertEngine(st, hub, nil, func() time.Time { return clock })
	perpCfg := config.CryptoPerp{Enabled: false, Venues: []string{"okx"}, Symbols: []string{"BTCUSDT"}, OIPeriod: "1H"}
	var pushed []Outgoing
	engine.send = func(_ context.Context, o Outgoing) { pushed = append(pushed, o) }
	engine.SetPerpConfig(func() config.CryptoPerp { return perpCfg })
	if err := engine.EvaluatePerp(ctx); err != nil {
		t.Fatal(err)
	}
	if logs, _ := st.PriceAlertLogs(ctx, 10); len(logs) != 0 {
		t.Fatalf("perp disabled but triggered: %+v", logs)
	}
	perpCfg.Enabled = true
	for range 2 { // 冷却期内只触发一次
		if err := engine.EvaluatePerp(ctx); err != nil {
			t.Fatal(err)
		}
	}
	logs, err := st.PriceAlertLogs(ctx, 10)
	if err != nil || len(logs) != 1 || logs[0].AlertID != -alert.ID {
		t.Fatalf("perp alert logs=%+v err=%v", logs, err)
	}
	if len(pushed) != 1 || pushed[0].Key != fmt.Sprintf("alert:%d", logs[0].ID) {
		t.Fatalf("perp alert not queued for multi-channel delivery: %+v", pushed)
	}
	// 数据过期（13 小时后）：资金费率缺失，按不满足处理
	clock = now.Add(13 * time.Hour)
	stale, err := ComputePerpMetrics(ctx, st, "okx", "BTCUSDT", "1H", clock)
	if err != nil || stale.FundingAnnual != nil || stale.Signal != nil || stale.BasisPct != nil {
		t.Fatalf("stale metrics should be nil: %+v %v", stale, err)
	}
	// 资金费率新鲜但持仓 / 基差停更：过热信号不认（避免用过期的持仓与基差触发）
	freshFunding := append([]ds.FundingRate(nil), rates...)
	for h := int64(1); h <= 5; h++ {
		freshFunding = append(freshFunding, ds.FundingRate{T: base + h*8*hour, Rate: 0.0004})
	}
	if err := st.SaveFundingRates(ctx, "okx", "BTCUSDT", freshFunding); err != nil {
		t.Fatal(err)
	}
	later := now.Add(40 * time.Hour)
	staleBars, err := ComputePerpMetrics(ctx, st, "okx", "BTCUSDT", "1H", later)
	if err != nil || staleBars.FundingAnnual == nil || staleBars.OIGrowth24h != nil || staleBars.BasisPct != nil || staleBars.Signal == nil || *staleBars.Signal != 0 {
		t.Fatalf("overheat must not fire on stale OI/basis: funding=%v oi=%v basis=%v signal=%v", deref(staleBars.FundingAnnual), deref(staleBars.OIGrowth24h), deref(staleBars.BasisPct), deref(staleBars.Signal))
	}
	// 收盘评估路径不认领永续规则
	if err := engine.EvaluateDaily(ctx, "2026-12-01"); err != nil {
		t.Fatal(err)
	}
	saved, err := st.CompositeAlert(ctx, alert.ID)
	if err != nil || saved.LastEvalDate != "" {
		t.Fatalf("daily path claimed a perp rule: %+v %v", saved.LastEvalDate, err)
	}
}

func deref(p *float64) any {
	if p == nil {
		return nil
	}
	return *p
}
