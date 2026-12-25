package job

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/engine"
	"market-thermometer/internal/market"
	"market-thermometer/internal/notify"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

func TestAlertCrossingCooldownDisabledAndConcurrentDelivery(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "alerts.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	start := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	rule := store.PriceAlert{Kind: "stock", Code: "600519", Metric: "price", Op: "gte", Threshold: 100, Enabled: true, CooldownMin: 60}
	rule, err = st.SavePriceAlert(ctx, rule, start)
	if err != nil {
		t.Fatal(err)
	}
	hub := NewLiveQuoteHub(nil, nil, func() bool { return false })
	defer hub.Close()
	events, release := hub.Subscribe("alerts")
	defer release()
	engine := NewAlertEngine(st, hub, nil, func() time.Time { return start })
	pushes := make(chan notify.Message, 4)
	engine.send = func(_ context.Context, o Outgoing) { pushes <- o.Message }
	done := make(chan struct{})
	go func() { defer close(done); engine.Run(ctx) }()
	defer func() { cancel(); <-done }()
	observe := func(min int, price float64) {
		t.Helper()
		at := start.Add(time.Duration(min) * time.Minute)
		if err := engine.observe(ctx, rule, price, at, at); err != nil {
			t.Fatal(err)
		}
	}
	observe(0, 105) // Establish an initial baseline inside the condition.
	observe(1, 99)
	observe(2, 100)
	observe(3, 99)
	observe(4, 105)  // Cooldown prevents a notification.
	observe(61, 105) // Remaining inside the range does not retrigger.
	observe(62, 99)
	var wg sync.WaitGroup
	var failed atomic.Bool
	for range 8 {
		wg.Go(func() {
			at := start.Add(63 * time.Minute)
			if err := engine.observe(ctx, rule, 101, at, at); err != nil {
				failed.Store(true)
			}
		})
	}
	wg.Wait()
	if failed.Load() {
		t.Fatal("concurrent observations returned errors")
	}
	deactivated := rule
	deactivated.Enabled = false
	if _, err := st.SavePriceAlert(ctx, deactivated, start); err != nil {
		t.Fatal(err)
	}
	observe(125, 99)
	observe(126, 102)
	logs, err := st.PriceAlertLogs(ctx, 50)
	if err != nil || len(logs) != 2 || logs[0].Value != 101 || logs[1].Value != 100 {
		t.Fatalf("unexpected alert history: %v, %v", logs, err)
	}
	for i := len(logs) - 1; i >= 0; i-- {
		select {
		case event := <-events:
			if event.Type != "alert_triggered" || event.Data.(store.PriceAlertLog).ID != logs[i].ID {
				t.Fatalf("unexpected SSE event %v", event)
			}
		case <-time.After(time.Second):
			t.Fatal("missing SSE event")
		}
		select {
		case push := <-pushes:
			if len(push.Lines) != 2 || !strings.HasPrefix(push.Lines[1], "触发时间：") || push.Lines[0] != logs[i].Message {
				t.Fatalf("unexpected notification %v", push)
			}
		case <-time.After(time.Second):
			t.Fatal("missing notification")
		}
	}
}

func TestDailyAlertsReadOnlyFinalDatedLocalIndicators(t *testing.T) {
	ctx := t.Context()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "daily-alerts.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	hub := NewLiveQuoteHub(nil, nil, func() bool { return false })
	defer hub.Close()
	now := time.Date(2026, 11, 30, 18, 0, 0, 0, ds.Shanghai)
	engine := NewAlertEngine(st, hub, nil, func() time.Time { return now })
	for _, rule := range []store.PriceAlert{
		{Kind: "stock", Code: "600519", Metric: "pe_pct", Op: "lte", Threshold: 20, Enabled: true, CooldownMin: 60},
		{Kind: "stock", Code: "600519", Metric: "rsi14", Op: "lte", Threshold: 40, Enabled: true, CooldownMin: 60},
	} {
		if _, err := st.SavePriceAlert(ctx, rule, now.AddDate(0, 0, -1)); err != nil {
			t.Fatal(err)
		}
	}
	var prices []ds.StockBar
	var valuations []ds.StockExt
	for i := range 65 {
		date := now.AddDate(0, 0, i-63).Format(time.DateOnly)
		close, pe := 100+float64(i), 20+float64(i)
		if i == 63 {
			close, pe = 110, 5
		}
		prices = append(prices, ds.StockBar{Date: date, Close: close, Mult: 1})
		valuations = append(valuations, ds.StockExt{Date: date, PETTM: &pe})
	}
	if err := st.SaveStockBars(ctx, "fixture", map[string][]ds.StockBar{"600519": prices}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveStockExt(ctx, map[string][]ds.StockExt{"600519": valuations}); err != nil {
		t.Fatal(err)
	}
	for _, date := range []string{"2026-11-29", "2026-11-30", "2026-11-30"} {
		if err := engine.EvaluateDaily(ctx, date); err != nil {
			t.Fatal(err)
		}
	}
	logs, err := st.PriceAlertLogs(ctx, 10)
	if err != nil || len(logs) != 2 {
		t.Fatalf("expected exact-date local RSI and PE triggers: %v, %v", logs, err)
	}
	if logs[0].Metric != "pe_pct" || logs[0].Value != 1.6 || logs[1].Metric != "rsi14" || logs[1].Value > 40 {
		t.Fatalf("unexpected daily alert values: %v", logs)
	}
}

func TestDailyCompositeAlertsEvaluateMovingAverageAndRSI(t *testing.T) {
	ctx := t.Context()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "composite-daily.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Date(2026, 11, 30, 18, 0, 0, 0, ds.Shanghai)
	alert, err := st.SaveCompositeAlert(ctx, store.CompositeAlert{Name: "收盘复合", Logic: "and", Conditions: []store.AlertCondition{{Kind: "stock", Code: "600519", Metric: "ma20", Op: "gte", Threshold: 100}, {Kind: "stock", Code: "600519", Metric: "rsi14", Op: "gte", Threshold: 50}}, CooldownMin: 1}, now)
	if err != nil {
		t.Fatal(err)
	}
	prices := make([]ds.StockBar, 0, 30)
	for i := range 30 {
		prices = append(prices, ds.StockBar{Date: now.AddDate(0, 0, i-29).Format(time.DateOnly), Close: 100 + float64(i), Mult: 1})
	}
	if err := st.SaveStockBars(ctx, "fixture", map[string][]ds.StockBar{"600519": prices}); err != nil {
		t.Fatal(err)
	}
	hub := NewLiveQuoteHub(nil, nil, func() bool { return false })
	defer hub.Close()
	currentNow := now
	engine := NewAlertEngine(st, hub, nil, func() time.Time { return currentNow })
	if err := engine.EvaluateDaily(ctx, now.Format(time.DateOnly)); err != nil {
		t.Fatal(err)
	}
	currentNow = now.Add(2 * time.Hour)
	if err := engine.EvaluateDaily(ctx, now.Format(time.DateOnly)); err != nil {
		t.Fatal(err)
	}
	logs, err := st.PriceAlertLogs(ctx, 10)
	if err != nil || len(logs) != 1 || logs[0].AlertID != -alert.ID {
		t.Fatalf("composite logs=%v err=%v", logs, err)
	}
}

func TestDailyCompositeEvaluationClaimsMixedRealtimeAndCloseRule(t *testing.T) {
	ctx := t.Context()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "composite-mixed-daily.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	date := time.Date(2026, 11, 30, 18, 0, 0, 0, ds.Shanghai)
	alert, err := st.SaveCompositeAlert(ctx, store.CompositeAlert{
		Name: "实时与收盘混合", Logic: "and", Conditions: []store.AlertCondition{
			{Kind: "stock", Code: "600519", Metric: "price", Op: "gte", Threshold: 100},
			{Kind: "stock", Code: "600519", Metric: "ma20", Op: "gte", Threshold: 100},
		}, CooldownMin: 1,
	}, date)
	if err != nil {
		t.Fatal(err)
	}
	bars := make([]ds.StockBar, 0, 30)
	for i := range 30 {
		bars = append(bars, ds.StockBar{Date: date.AddDate(0, 0, i-29).Format(time.DateOnly), Close: 100 + float64(i), Mult: 1})
	}
	if err := st.SaveStockBars(ctx, "fixture", map[string][]ds.StockBar{"600519": bars}); err != nil {
		t.Fatal(err)
	}
	hub := NewLiveQuoteHub(nil, nil, func() bool { return false })
	defer hub.Close()
	engine := NewAlertEngine(st, hub, nil, func() time.Time { return date })
	if err := engine.EvaluateDaily(ctx, date.Format(time.DateOnly)); err != nil {
		t.Fatal(err)
	}
	items, err := st.CompositeAlerts(ctx)
	if err != nil || len(items) != 1 || items[0].ID != alert.ID || items[0].LastEvalDate != date.Format(time.DateOnly) {
		t.Fatalf("mixed realtime/close rule was not claimed by daily evaluation: items=%v err=%v", items, err)
	}
	logs, err := st.PriceAlertLogs(ctx, 10)
	if err != nil || len(logs) != 1 || logs[0].AlertID != -alert.ID {
		t.Fatalf("mixed realtime/close rule did not trigger: logs=%v err=%v", logs, err)
	}
}

func TestDailyCompositeAlertRetriesAfterMissingBars(t *testing.T) {
	ctx := t.Context()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "composite-retry.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	date := time.Date(2026, 11, 30, 18, 0, 0, 0, ds.Shanghai)
	alert, err := st.SaveCompositeAlert(ctx, store.CompositeAlert{
		Name:  "数据补齐后重试",
		Logic: "and",
		Conditions: []store.AlertCondition{
			{Kind: "stock", Code: "600519", Metric: "price", Op: "gte", Threshold: 100},
			{Kind: "stock", Code: "600519", Metric: "ma20", Op: "gte", Threshold: 100},
		},
		CooldownMin: 1,
	}, date)
	if err != nil {
		t.Fatal(err)
	}
	hub := NewLiveQuoteHub(nil, nil, func() bool { return false })
	defer hub.Close()
	alerts := NewAlertEngine(st, hub, nil, func() time.Time { return date })
	if err := alerts.EvaluateDaily(ctx, date.Format(time.DateOnly)); err != nil {
		t.Fatal(err)
	}
	logs, err := st.PriceAlertLogs(ctx, 10)
	if err != nil || len(logs) != 0 {
		t.Fatalf("missing bars should defer evaluation: logs=%v err=%v", logs, err)
	}
	items, err := st.CompositeAlerts(ctx)
	if err != nil || len(items) != 1 || items[0].LastEvalDate != "" {
		t.Fatalf("missing bars should leave same-day evaluation claim open: items=%v err=%v", items, err)
	}
	bars := make([]ds.StockBar, 0, 20)
	for i := range 20 {
		bars = append(bars, ds.StockBar{Date: date.AddDate(0, 0, i-19).Format(time.DateOnly), Close: 100 + float64(i), Mult: 1})
	}
	if err := st.SaveStockBars(ctx, "fixture", map[string][]ds.StockBar{"600519": bars}); err != nil {
		t.Fatal(err)
	}
	if err := alerts.EvaluateDaily(ctx, date.Format(time.DateOnly)); err != nil {
		t.Fatal(err)
	}
	logs, err = st.PriceAlertLogs(ctx, 10)
	if err != nil || len(logs) != 1 || logs[0].AlertID != -alert.ID {
		t.Fatalf("evaluation should retry after bars arrive: logs=%v err=%v", logs, err)
	}
	items, err = st.CompositeAlerts(ctx)
	if err != nil || len(items) != 1 || items[0].LastEvalDate != date.Format(time.DateOnly) {
		t.Fatalf("successful same-day retry should claim the date: items=%v err=%v", items, err)
	}
}

func TestDailyCompositeFactorRankTriggersWhenDailyRankExists(t *testing.T) {
	ctx := t.Context()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "factor-rank-alert.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	date := time.Date(2026, 11, 30, 18, 0, 0, 0, ds.Shanghai)
	alert, err := st.SaveCompositeAlert(ctx, store.CompositeAlert{Name: "因子排名复合", Logic: "and", Conditions: []store.AlertCondition{{Kind: "stock", Code: "600000", Metric: "factor_rank", Op: "gte", Threshold: 80}, {Kind: "stock", Code: "600000", Metric: "factor_rank", Op: "lte", Threshold: 90}}, CooldownMin: 1}, date)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveFactorRanks(ctx, date.Format(time.DateOnly), map[string]float64{"600000": 82}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveStockBars(ctx, "fixture", map[string][]ds.StockBar{"600000": {{Date: date.Format(time.DateOnly), Close: 10, Mult: 1}}}); err != nil {
		t.Fatal(err)
	}
	hub := NewLiveQuoteHub(nil, nil, func() bool { return false })
	defer hub.Close()
	alerts := NewAlertEngine(st, hub, nil, func() time.Time { return date })
	if err := alerts.EvaluateDaily(ctx, date.Format(time.DateOnly)); err != nil {
		t.Fatal(err)
	}
	logs, err := st.PriceAlertLogs(ctx, 10)
	if err != nil || len(logs) != 1 || logs[0].AlertID != -alert.ID {
		t.Fatalf("factor rank logs=%v err=%v", logs, err)
	}
}

func TestDailyCompositeFactorRankDoesNotTriggerWithoutDailyRank(t *testing.T) {
	ctx := t.Context()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "factor-rank-missing-alert.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	date := time.Date(2026, 11, 30, 18, 0, 0, 0, ds.Shanghai)
	if _, err := st.SaveCompositeAlert(ctx, store.CompositeAlert{Name: "无因子排名", Logic: "and", Conditions: []store.AlertCondition{{Kind: "stock", Code: "600000", Metric: "factor_rank", Op: "gte", Threshold: 80}, {Kind: "stock", Code: "600000", Metric: "price", Op: "gte", Threshold: 1}}, CooldownMin: 1}, date); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveStockBars(ctx, "fixture", map[string][]ds.StockBar{"600000": {{Date: date.Format(time.DateOnly), Close: 10, Mult: 1}}}); err != nil {
		t.Fatal(err)
	}
	hub := NewLiveQuoteHub(nil, nil, func() bool { return false })
	defer hub.Close()
	alerts := NewAlertEngine(st, hub, nil, func() time.Time { return date })
	if err := alerts.EvaluateDaily(ctx, date.Format(time.DateOnly)); err != nil {
		t.Fatal(err)
	}
	logs, err := st.PriceAlertLogs(ctx, 10)
	if err != nil || len(logs) != 0 {
		t.Fatalf("missing factor rank must not trigger: logs=%v err=%v", logs, err)
	}
}

func TestFrontAdjustedSeriesAnchorsOnLatestClose(t *testing.T) {
	got := frontAdjustedSeries([]float64{10, 5, 6}, []float64{1, 2, 1})
	want := []float64{5, 5, 6}
	if len(got) != len(want) {
		t.Fatalf("front-adjusted length = %d, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("front-adjusted[%d] = %v, want %v", i, got[i], want[i])
		}
	}
}

func TestFrontAdjustedSeriesSkipsZeroCloseRows(t *testing.T) {
	got := frontAdjustedSeries([]float64{10, 0, 12}, []float64{1, 1, 1})
	if len(got) != 2 {
		t.Fatalf("invalid close rows should be filtered: %v", got)
	}
	for i, value := range got {
		if math.IsNaN(value) || math.IsInf(value, 0) {
			t.Fatalf("front-adjusted[%d] is non-finite: %v", i, value)
		}
	}
	if got[0] != 10 || got[1] != 12 {
		t.Fatalf("zero-close row should be skipped: %v", got)
	}
}

func TestFrontAdjustedSeriesCarriesMultipliersAcrossInvalidRows(t *testing.T) {
	got := frontAdjustedSeries([]float64{10, 0, 5}, []float64{1, 2, 3})
	if len(got) != 2 || math.Abs(got[0]-5.0/3.0) > 1e-12 || got[1] != 5 {
		t.Fatalf("invalid-row multiplier was not carried forward: %v", got)
	}
}

func TestCompositeStockDailyValueReturnsNilWhenLatestCloseIsInvalid(t *testing.T) {
	bars := make([]ds.StockBar, 20)
	for i := range bars {
		bars[i] = ds.StockBar{Date: time.Date(2026, 1, 1+i, 0, 0, 0, 0, ds.Shanghai).Format(time.DateOnly), Close: 0, Mult: 1}
	}
	for _, metric := range []string{"rsi14", "ma20", "change_pct", "price"} {
		t.Run(metric, func(t *testing.T) {
			value, err := compositeStockDailyValue(store.AlertCondition{Metric: metric}, bars)
			if err != nil {
				t.Fatalf("metric %s returned error: %v", metric, err)
			}
			if value != nil {
				t.Fatalf("metric %s returned %v, want nil", metric, *value)
			}
		})
	}
}

func TestDailyRSIReturnsNilWhenLatestStockCloseIsInvalid(t *testing.T) {
	ctx := t.Context()
	// 新写入已拒绝零价。用旧版主库夹具保留对历史异常数据的读侧防御测试。
	path := filepath.Join(t.TempDir(), "daily-rsi-invalid-close.db")
	legacy, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer legacy.Close()
	if _, err := legacy.Exec(`CREATE TABLE stock_bar(code TEXT,d INTEGER,close REAL,mult REAL,source TEXT,PRIMARY KEY(code,d));
 WITH RECURSIVE days(i) AS (VALUES(0) UNION ALL SELECT i+1 FROM days WHERE i<19)
 INSERT INTO stock_bar SELECT '600519',20261111+i,CASE WHEN i=19 THEN 0 ELSE 100+i%4 END,1,'fixture' FROM days`); err != nil {
		t.Fatal(err)
	}
	if err := legacy.Close(); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	date := time.Date(2026, 11, 30, 18, 0, 0, 0, ds.Shanghai)
	if bars, err := st.StockBars(ctx, "600519", ""); err != nil || len(bars) != 20 || bars[19].Close != 0 || bars[19].Date != date.Format(time.DateOnly) {
		t.Fatalf("旧日线夹具未正确迁移：%v %v", bars, err)
	}
	hub := NewLiveQuoteHub(nil, nil, func() bool { return false })
	defer hub.Close()
	engine := NewAlertEngine(st, hub, nil, func() time.Time { return date })
	value, err := engine.dailyRSI(ctx, store.PriceAlert{Kind: "stock", Code: "600519", Metric: "rsi14"}, date)
	if err != nil {
		t.Fatal(err)
	}
	if value != nil {
		t.Fatalf("invalid latest close should return nil, got RSI %v", *value)
	}
}

func TestCompositeDailyChangePctUsesFrontAdjustedSeries(t *testing.T) {
	ctx := t.Context()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "change-pct-adjusted.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	date := time.Date(2026, 11, 30, 18, 0, 0, 0, ds.Shanghai)
	if err := st.SaveStockBars(ctx, "fixture", map[string][]ds.StockBar{"600000": {
		{Date: date.AddDate(0, 0, -1).Format(time.DateOnly), Close: 10, Mult: 1},
		{Date: date.Format(time.DateOnly), Close: 5, Mult: 2},
	}}); err != nil {
		t.Fatal(err)
	}
	hub := NewLiveQuoteHub(nil, nil, func() bool { return false })
	defer hub.Close()
	alerts := NewAlertEngine(st, hub, nil, func() time.Time { return date })
	value, err := alerts.compositeDailyValue(ctx, store.AlertCondition{Kind: "stock", Code: "600000", Metric: "change_pct"}, date)
	if err != nil || value == nil || *value != 0 {
		t.Fatalf("adjusted change pct = %v, err=%v, want 0", value, err)
	}
}

func TestCompositeCrossUsesPreviousTradingBarBeyondSevenDays(t *testing.T) {
	ctx := t.Context()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "cross-gap.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	date := time.Date(2026, 11, 30, 18, 0, 0, 0, ds.Shanghai)
	alert, err := st.SaveCompositeAlert(ctx, store.CompositeAlert{
		Name:  "长假后上穿",
		Logic: "and",
		Conditions: []store.AlertCondition{
			{Kind: "stock", Code: "600000", Metric: "ma20", Op: "cross_up", Threshold: 90.5},
			{Kind: "stock", Code: "600000", Metric: "rsi14", Op: "gte", Threshold: 50},
		},
		CooldownMin: 1,
	}, date)
	if err != nil {
		t.Fatal(err)
	}
	bars := make([]ds.StockBar, 0, 21)
	for i := range 20 {
		bars = append(bars, ds.StockBar{Date: date.AddDate(0, 0, i-29).Format(time.DateOnly), Close: 90, Mult: 1})
	}
	bars = append(bars, ds.StockBar{Date: date.AddDate(0, 0, -9).Format(time.DateOnly), Close: 90, Mult: 1})
	bars = append(bars, ds.StockBar{Date: date.Format(time.DateOnly), Close: 110, Mult: 1})
	if err := st.SaveStockBars(ctx, "fixture", map[string][]ds.StockBar{"600000": bars}); err != nil {
		t.Fatal(err)
	}
	hub := NewLiveQuoteHub(nil, nil, func() bool { return false })
	defer hub.Close()
	alerts := NewAlertEngine(st, hub, nil, func() time.Time { return date })
	if err := alerts.EvaluateDaily(ctx, date.Format(time.DateOnly)); err != nil {
		t.Fatal(err)
	}
	logs, err := st.PriceAlertLogs(ctx, 10)
	if err != nil || len(logs) != 1 || logs[0].AlertID != -alert.ID {
		t.Fatalf("crossing after a long gap should trigger: logs=%v err=%v", logs, err)
	}
}

func TestCompositeRealtimeRequiresMatchingInstrument(t *testing.T) {
	alert := store.CompositeAlert{Logic: "and", Conditions: []store.AlertCondition{
		{Kind: "stock", Code: "600000", Metric: "price", Op: "gte", Threshold: 10},
		{Kind: "crypto", Code: "BTCUSDT", Metric: "price", Op: "gte", Threshold: 20},
	}}
	engine := &AlertEngine{}
	if engine.compositeSatisfiedForTopic(alert, "crypto:BTCUSDT", 100, nil, time.Now()) {
		t.Fatal("a single crypto tick must not satisfy an AND rule for a different stock")
	}
}

func TestCompositeCrossRequiresAnActualCrossing(t *testing.T) {
	condition := store.AlertCondition{Op: "cross_up", Threshold: 10}
	if !matchComposite(condition, 10, 9) {
		t.Fatal("a value moving from below to the threshold must cross up")
	}
	if matchComposite(condition, 11, 10) {
		t.Fatal("a value already at the threshold must not cross up again")
	}
	if matchComposite(condition, 9, 8) {
		t.Fatal("a value below the threshold must not cross up")
	}
}

func TestCompositeThermoTierSupportsIndexConditions(t *testing.T) {
	ctx := t.Context()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "thermo-index.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	date := time.Date(2026, 11, 30, 18, 0, 0, 0, ds.Shanghai)
	params := engine.DefaultParams()
	if err := st.SaveParams(ctx, "测试参数", params, true, date); err != nil {
		t.Fatal(err)
	}
	if err := st.ReplaceScores(ctx, market.CN.ID, params.Version(), []engine.Day{{Date: date.Format(time.DateOnly), Tier: engine.TierExpensive}}); err != nil {
		t.Fatal(err)
	}
	hub := NewLiveQuoteHub(nil, nil, func() bool { return false })
	defer hub.Close()
	engine := NewAlertEngine(st, hub, nil, func() time.Time { return date })
	value, err := engine.compositeDailyValue(ctx, store.AlertCondition{Kind: "index", Code: "000300", Metric: "thermo_tier"}, date)
	if err != nil || value == nil || *value != 3 {
		t.Fatalf("index thermo tier = %v, err=%v, want 3", value, err)
	}
}

func TestCompositeDailyValueDistinguishesMissingDailyQuote(t *testing.T) {
	ctx := t.Context()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "unsupported-daily.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	hub := NewLiveQuoteHub(nil, nil, func() bool { return false })
	defer hub.Close()
	engine := NewAlertEngine(st, hub, nil, time.Now)
	value, err := engine.compositeDailyValue(ctx, store.AlertCondition{Kind: "crypto", Code: "BTCUSDT", Metric: "price"}, time.Now())
	if value != nil || !errors.Is(err, errCompositeNoDailyValue) {
		t.Fatalf("unsupported daily quote = %v, err=%v", value, err)
	}
}

func TestCompositeDailyEvaluationContinuesAfterRuleError(t *testing.T) {
	ctx := t.Context()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "composite-rule-error.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	date := time.Date(2026, 11, 30, 18, 0, 0, 0, ds.Shanghai)
	if _, err := st.SaveCompositeAlert(ctx, store.CompositeAlert{Name: "bad", Logic: "and", Conditions: []store.AlertCondition{{Kind: "stock", Code: "bad", Metric: "price", Op: "gte", Threshold: 1}, {Kind: "stock", Code: "bad", Metric: "price", Op: "gte", Threshold: 1}}, CooldownMin: 1}, date); err != nil {
		t.Fatal(err)
	}
	good, err := st.SaveCompositeAlert(ctx, store.CompositeAlert{Name: "good", Logic: "and", Conditions: []store.AlertCondition{{Kind: "stock", Code: "good", Metric: "price", Op: "gte", Threshold: 1}, {Kind: "stock", Code: "good", Metric: "price", Op: "gte", Threshold: 1}}, CooldownMin: 1}, date)
	if err != nil {
		t.Fatal(err)
	}
	hub := NewLiveQuoteHub(nil, nil, func() bool { return false })
	defer hub.Close()
	engine := NewAlertEngine(st, hub, nil, func() time.Time { return date })
	err = engine.evaluateCompositeDailyWithValue(ctx, date, func(_ context.Context, condition store.AlertCondition, _ time.Time) (*float64, error) {
		if condition.Code == "bad" {
			return nil, errors.New("synthetic condition failure")
		}
		value := 10.0
		return &value, nil
	})
	if err == nil || !strings.Contains(err.Error(), "bad") {
		t.Fatalf("expected bad rule error, got %v", err)
	}
	logs, err := st.PriceAlertLogs(ctx, 10)
	if err != nil || len(logs) != 1 || logs[0].AlertID != -good.ID {
		t.Fatalf("later rule was not evaluated after error: logs=%v err=%v", logs, err)
	}
}

func TestCompositeDailyEvaluationContinuesAfterRulePanic(t *testing.T) {
	ctx := t.Context()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "composite-rule-panic.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	date := time.Date(2026, 11, 30, 18, 0, 0, 0, ds.Shanghai)
	if _, err := st.SaveCompositeAlert(ctx, store.CompositeAlert{Name: "panic", Logic: "and", Conditions: []store.AlertCondition{{Kind: "stock", Code: "panic", Metric: "price", Op: "gte", Threshold: 1}, {Kind: "stock", Code: "panic", Metric: "price", Op: "gte", Threshold: 1}}, CooldownMin: 1}, date); err != nil {
		t.Fatal(err)
	}
	good, err := st.SaveCompositeAlert(ctx, store.CompositeAlert{Name: "good", Logic: "and", Conditions: []store.AlertCondition{{Kind: "stock", Code: "good", Metric: "price", Op: "gte", Threshold: 1}, {Kind: "stock", Code: "good", Metric: "price", Op: "gte", Threshold: 1}}, CooldownMin: 1}, date)
	if err != nil {
		t.Fatal(err)
	}
	hub := NewLiveQuoteHub(nil, nil, func() bool { return false })
	defer hub.Close()
	engine := NewAlertEngine(st, hub, nil, func() time.Time { return date })
	err = engine.evaluateCompositeDailyWithValue(ctx, date, func(_ context.Context, condition store.AlertCondition, _ time.Time) (*float64, error) {
		if condition.Code == "panic" {
			panic("synthetic condition panic")
		}
		value := 10.0
		return &value, nil
	})
	if err == nil || !strings.Contains(err.Error(), "panic") {
		t.Fatalf("expected panic to be recorded as an error, got %v", err)
	}
	logs, err := st.PriceAlertLogs(ctx, 10)
	if err != nil || len(logs) != 1 || logs[0].AlertID != -good.ID {
		t.Fatalf("later rule was not evaluated after panic: logs=%v err=%v", logs, err)
	}
}

func TestCompositeAlertTopicsAreScopedByCondition(t *testing.T) {
	engine := &AlertEngine{}
	got := engine.compositeTopics([]store.CompositeAlert{{
		ID: 1, Enabled: true, Conditions: []store.AlertCondition{
			{Kind: "stock", Code: "600000", Metric: "price"},
			{Kind: "crypto", Code: "BTCUSDT", Metric: "change_pct"},
		},
	}})
	if len(got["quote:stock:600000"]) != 1 || len(got["crypto:BTCUSDT"]) != 1 {
		t.Fatalf("unexpected scoped topics: %#v", got)
	}
}

func TestCompositeRealtimeSkipsCloseOnlyConditions(t *testing.T) {
	engine := &AlertEngine{}
	alert := store.CompositeAlert{ID: 2, Enabled: true, Conditions: []store.AlertCondition{
		{Kind: "stock", Code: "600000", Metric: "price", Op: "gte", Threshold: 10},
		{Kind: "stock", Code: "600000", Metric: "ma20", Op: "gte", Threshold: 100},
	}}
	if got := engine.compositeTopics([]store.CompositeAlert{alert}); len(got) != 0 {
		t.Fatalf("mixed realtime and close-only rule must not subscribe to quote ticks: %#v", got)
	}
	if engine.compositeSatisfiedForTopic(alert, "quote:stock:600000", 150, nil, time.Now()) {
		t.Fatal("a realtime quote must not evaluate a close-only condition as price")
	}
}

type panicOnceAlertQuote struct {
	panicked *atomic.Bool
}

func (q panicOnceAlertQuote) AlertSample() (float64, float64, time.Time, bool) {
	if q.panicked.CompareAndSwap(false, true) {
		panic("synthetic watch panic")
	}
	return 100, 0, time.Now(), true
}

func TestAlertWatchResubscribesAfterPanic(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "watch-recover.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Now()
	alert, err := st.SaveCompositeAlert(ctx, store.CompositeAlert{
		Name: "重订阅测试", Logic: "and", Conditions: []store.AlertCondition{
			{Kind: "stock", Code: "600519", Metric: "price", Op: "gte", Threshold: 1},
			{Kind: "stock", Code: "600519", Metric: "price", Op: "lte", Threshold: 200},
		}, CooldownMin: 1,
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	hub := NewLiveQuoteHub(nil, nil, func() bool { return true })
	defer hub.Close()
	engine := NewAlertEngine(st, hub, nil, func() time.Time { return now })
	_, stopSide := hub.Subscribe("quote:stock:600519")
	defer stopSide()
	runDone := make(chan struct{})
	go func() {
		defer close(runDone)
		engine.Run(ctx)
	}()
	topic := "quote:stock:600519"
	deadline := time.After(2 * time.Second)
	for {
		hub.mu.Lock()
		_, subscribed := hub.topics[topic]
		hub.mu.Unlock()
		if subscribed {
			break
		}
		select {
		case <-deadline:
			t.Fatal("watch did not subscribe")
		case <-time.After(10 * time.Millisecond):
		}
	}
	quote := panicOnceAlertQuote{panicked: &atomic.Bool{}}
	hub.publish(topic, nil, LiveEvent{Type: "stock_quote", Data: quote}, "")
	deadline = time.After(2 * time.Second)
	for {
		hub.publish(topic, nil, LiveEvent{Type: "stock_quote", Data: quote}, "")
		logs, err := st.PriceAlertLogs(ctx, 10)
		if err != nil {
			t.Fatal(err)
		}
		if len(logs) == 1 && logs[0].AlertID == -alert.ID {
			break
		}
		select {
		case <-deadline:
			t.Fatal("watch did not evaluate after recovering from panic")
		case <-time.After(20 * time.Millisecond):
		}
	}
	cancel()
	<-runDone
}

type repeatedPanicAlertQuote struct {
	panicNow *atomic.Bool
	panics   *atomic.Int32
}

func (q repeatedPanicAlertQuote) AlertSample() (float64, float64, time.Time, bool) {
	if q.panicNow.Load() {
		q.panics.Add(1)
		panic("synthetic repeated watch panic")
	}
	return 100, 0, time.Now(), true
}

func TestAlertWatchIsolatesRepeatedPanicAndResumesAfterRuleChange(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "watch-isolation.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Now()
	alert, err := st.SaveCompositeAlert(ctx, store.CompositeAlert{
		Name: "重复 panic 隔离", Logic: "and", Conditions: []store.AlertCondition{
			{Kind: "stock", Code: "600519", Metric: "price", Op: "gte", Threshold: 1},
			{Kind: "stock", Code: "600519", Metric: "price", Op: "lte", Threshold: 200},
		}, CooldownMin: 1,
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	hub := NewLiveQuoteHub(nil, nil, func() bool { return true })
	defer hub.Close()
	statusEvents, stopStatus := hub.Subscribe("alerts")
	defer stopStatus()
	topic := "quote:stock:600519"
	_, stopSide := hub.Subscribe(topic)
	defer stopSide()
	engine := NewAlertEngine(st, hub, nil, func() time.Time { return now })
	if engine.watchRetryBase != time.Second {
		t.Fatalf("默认重试间隔应从 1 秒起：%v", engine.watchRetryBase)
	}
	// 退避是 1、2、4、8 倍间隔：按 1/5 缩短，比例不变，不必真等 15 秒。
	engine.watchRetryBase = 200 * time.Millisecond
	runDone := make(chan struct{})
	go func() {
		defer close(runDone)
		engine.Run(ctx)
	}()
	deadline := time.After(2 * time.Second)
	for {
		hub.mu.Lock()
		_, subscribed := hub.topics[topic]
		hub.mu.Unlock()
		if subscribed {
			break
		}
		select {
		case <-deadline:
			t.Fatal("watch did not subscribe")
		case <-time.After(10 * time.Millisecond):
		}
	}
	panicNow := &atomic.Bool{}
	panics := &atomic.Int32{}
	quote := repeatedPanicAlertQuote{panicNow: panicNow, panics: panics}
	panicNow.Store(true)
	hub.publish(topic, nil, LiveEvent{Type: "stock_quote", Data: quote}, "")
	earlyCount := make(chan int32, 1) // 前 3 个重试间隔内的次数
	go func() {
		time.Sleep(600 * time.Millisecond)
		earlyCount <- panics.Load()
	}()
	paused := false
	deadline = time.After(20 * time.Second)
	for !paused {
		select {
		case event := <-statusEvents:
			if event.Type == "alert_watch_paused" {
				paused = true
			}
		case <-deadline:
			t.Fatalf("watch did not enter isolation, panics=%d", panics.Load())
		}
	}
	if got := <-earlyCount; got > 3 {
		t.Fatalf("repeated panic hot loop: got %d panics in 3 retry intervals", got)
	}

	panicNow.Store(false)
	alert.Name = "重复 panic 隔离（已修改）"
	alert.Conditions[0].Threshold = 2
	if _, err := st.SaveCompositeAlert(ctx, alert, now); err != nil {
		t.Fatal(err)
	}
	engine.Reload()
	deadline = time.After(2 * time.Second)
	for {
		hub.publish(topic, nil, LiveEvent{Type: "stock_quote", Data: quote}, "")
		logs, err := st.PriceAlertLogs(ctx, 10)
		if err != nil {
			t.Fatal(err)
		}
		if len(logs) == 1 && logs[0].AlertID == -alert.ID {
			break
		}
		select {
		case <-deadline:
			t.Fatal("rule change did not resume evaluation")
		case <-time.After(20 * time.Millisecond):
		}
	}
	cancel()
	<-runDone
}

func TestAlertWatchIsolationSurvivesTradingSessionSwitch(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "watch-session-switch.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Now()
	if _, err := st.SavePriceAlert(ctx, store.PriceAlert{
		Kind: "stock", Code: "600519", Metric: "price", Op: "gte", Threshold: 1, CooldownMin: 1, Enabled: true,
	}, now); err != nil {
		t.Fatal(err)
	}
	var trading atomic.Bool
	trading.Store(true)
	hub := NewLiveQuoteHub(nil, nil, trading.Load)
	defer hub.Close()
	statusEvents, stopStatus := hub.Subscribe("alerts")
	defer stopStatus()
	topic := "quote:stock:600519"
	_, stopSide := hub.Subscribe(topic)
	defer stopSide()
	engine := NewAlertEngine(st, hub, nil, func() time.Time { return now })
	engine.watchRetryBase = 10 * time.Millisecond
	runDone := make(chan struct{})
	go func() {
		defer close(runDone)
		engine.Run(ctx)
	}()
	deadline := time.After(2 * time.Second)
	for {
		hub.mu.Lock()
		_, subscribed := hub.topics[topic]
		hub.mu.Unlock()
		if subscribed {
			break
		}
		select {
		case <-deadline:
			t.Fatal("watch did not subscribe")
		case <-time.After(10 * time.Millisecond):
		}
	}

	panicNow := &atomic.Bool{}
	panics := &atomic.Int32{}
	quote := repeatedPanicAlertQuote{panicNow: panicNow, panics: panics}
	panicNow.Store(true)
	hub.publish(topic, nil, LiveEvent{Type: "stock_quote", Data: quote}, "")
	paused := false
	deadline = time.After(20 * time.Second)
	for !paused {
		select {
		case event := <-statusEvents:
			if event.Type == "alert_watch_paused" {
				paused = true
			}
		case <-deadline:
			t.Fatalf("watch did not enter isolation, panics=%d", panics.Load())
		}
	}
	if got := panics.Load(); got != 5 {
		t.Fatalf("initial isolation panics = %d, want 5", got)
	}

	trading.Store(false)
	engine.Reload()
	time.Sleep(50 * time.Millisecond)
	trading.Store(true)
	engine.Reload()
	time.Sleep(200 * time.Millisecond)
	if got := panics.Load(); got != 5 {
		t.Fatalf("trading session switch restarted isolated watch: panics=%d", got)
	}
	select {
	case event := <-statusEvents:
		if event.Type == "alert_watch_paused" {
			t.Fatal("trading session switch emitted a second pause event")
		}
	default:
	}
	cancel()
	<-runDone
}

func TestAlertWatchClearsPausedStatusWhenRuleIsDeleted(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "watch-delete-status.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Now()
	alert, err := st.SavePriceAlert(ctx, store.PriceAlert{
		Kind: "stock", Code: "600519", Metric: "price", Op: "gte", Threshold: 1, CooldownMin: 1, Enabled: true,
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	var trading atomic.Bool
	trading.Store(true)
	hub := NewLiveQuoteHub(nil, nil, trading.Load)
	defer hub.Close()
	statusEvents, stopStatus := hub.Subscribe("alerts")
	defer stopStatus()
	topic := "quote:stock:600519"
	_, stopSide := hub.Subscribe(topic)
	defer stopSide()
	engine := NewAlertEngine(st, hub, nil, func() time.Time { return now })
	engine.watchRetryBase = 10 * time.Millisecond
	runDone := make(chan struct{})
	go func() {
		defer close(runDone)
		engine.Run(ctx)
	}()
	deadline := time.After(2 * time.Second)
	for {
		hub.mu.Lock()
		_, subscribed := hub.topics[topic]
		hub.mu.Unlock()
		if subscribed {
			break
		}
		select {
		case <-deadline:
			t.Fatal("watch did not subscribe")
		case <-time.After(10 * time.Millisecond):
		}
	}
	panicNow := &atomic.Bool{}
	panics := &atomic.Int32{}
	panicNow.Store(true)
	hub.publish(topic, nil, LiveEvent{Type: "stock_quote", Data: repeatedPanicAlertQuote{panicNow: panicNow, panics: panics}}, "")
	deadline = time.After(5 * time.Second)
	for {
		select {
		case event := <-statusEvents:
			if event.Type == "alert_watch_paused" {
				goto paused
			}
		case <-deadline:
			t.Fatalf("watch did not enter isolation, panics=%d", panics.Load())
		}
	}

paused:
	if statuses := engine.WatchStatuses(); len(statuses) != 1 || statuses[0].Topic != topic {
		t.Fatalf("paused status snapshot = %+v", statuses)
	}
	if err := st.DeletePriceAlert(ctx, alert.ID); err != nil {
		t.Fatal(err)
	}
	engine.Reload()
	deadline = time.After(2 * time.Second)
	for {
		if len(engine.WatchStatuses()) == 0 {
			break
		}
		select {
		case <-deadline:
			t.Fatalf("deleted rule retained paused status: %+v", engine.WatchStatuses())
		case <-time.After(10 * time.Millisecond):
		}
	}
	select {
	case event := <-statusEvents:
		if event.Type != "alert_watch_resumed" || event.Data.(AlertWatchStatus).Topic != topic {
			t.Fatalf("unexpected status cleanup event: %+v", event)
		}
	case <-time.After(time.Second):
		t.Fatal("missing status cleanup event")
	}
	cancel()
	<-runDone
}

func TestAlertWatchRuleChangeDoesNotAnnounceRecoveryBeforeIsolation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "watch-rule-change-retry.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Now()
	alert, err := st.SavePriceAlert(ctx, store.PriceAlert{
		Kind: "stock", Code: "600519", Metric: "price", Op: "gte", Threshold: 1, CooldownMin: 1, Enabled: true,
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	hub := NewLiveQuoteHub(nil, nil, func() bool { return true })
	defer hub.Close()
	statusEvents, stopStatus := hub.Subscribe("alerts")
	defer stopStatus()
	topic := "quote:stock:600519"
	_, stopSide := hub.Subscribe(topic)
	defer stopSide()
	engine := NewAlertEngine(st, hub, nil, func() time.Time { return now })
	engine.watchRetryBase = time.Second
	runDone := make(chan struct{})
	go func() {
		defer close(runDone)
		engine.Run(ctx)
	}()
	deadline := time.After(2 * time.Second)
	for {
		hub.mu.Lock()
		_, subscribed := hub.topics[topic]
		hub.mu.Unlock()
		if subscribed {
			break
		}
		select {
		case <-deadline:
			t.Fatal("watch did not subscribe")
		case <-time.After(10 * time.Millisecond):
		}
	}
	panicNow := &atomic.Bool{}
	panics := &atomic.Int32{}
	panicNow.Store(true)
	hub.publish(topic, nil, LiveEvent{Type: "stock_quote", Data: repeatedPanicAlertQuote{panicNow: panicNow, panics: panics}}, "")
	deadline = time.After(2 * time.Second)
	for {
		if panics.Load() > 0 {
			break
		}
		select {
		case <-deadline:
			t.Fatal("watch did not enter retry backoff")
		case <-time.After(10 * time.Millisecond):
		}
	}
	time.Sleep(100 * time.Millisecond)
	panicNow.Store(false)
	alert.Threshold = 2
	if _, err := st.SavePriceAlert(ctx, alert, now); err != nil {
		t.Fatal(err)
	}
	engine.Reload()
	select {
	case event := <-statusEvents:
		if event.Type == "alert_watch_resumed" {
			t.Fatal("a retry-only rule change announced recovery before isolation")
		}
	case <-time.After(250 * time.Millisecond):
	}
	cancel()
	<-runDone
}

func TestAlertWatchStopsRetryLoopWhenRuleIsDeleted(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "watch-delete-retry.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Now()
	alert, err := st.SaveCompositeAlert(ctx, store.CompositeAlert{
		Name: "删除后停止重试", Logic: "and", Conditions: []store.AlertCondition{
			{Kind: "stock", Code: "600519", Metric: "price", Op: "gte", Threshold: 1},
			{Kind: "stock", Code: "600519", Metric: "price", Op: "lte", Threshold: 200},
		}, CooldownMin: 1,
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	hub := NewLiveQuoteHub(nil, nil, func() bool { return true })
	defer hub.Close()
	engine := NewAlertEngine(st, hub, nil, func() time.Time { return now })
	engine.watchRetryBase = 50 * time.Millisecond
	var loops atomic.Int32
	engine.watchLoopHook = func() { loops.Add(1) }
	runDone := make(chan struct{})
	go func() {
		defer close(runDone)
		engine.Run(ctx)
	}()
	topic := "quote:stock:600519"
	deadline := time.After(2 * time.Second)
	for {
		hub.mu.Lock()
		_, subscribed := hub.topics[topic]
		hub.mu.Unlock()
		if subscribed {
			break
		}
		select {
		case <-deadline:
			t.Fatal("watch did not subscribe")
		case <-time.After(10 * time.Millisecond):
		}
	}
	quote := panicOnceAlertQuote{panicked: &atomic.Bool{}}
	hub.publish(topic, nil, LiveEvent{Type: "stock_quote", Data: quote}, "")
	deadline = time.After(2 * time.Second)
	for {
		hub.mu.Lock()
		_, subscribed := hub.topics[topic]
		hub.mu.Unlock()
		if !subscribed {
			break
		}
		select {
		case <-deadline:
			t.Fatal("watch did not release after panic")
		case <-time.After(time.Millisecond):
		}
	}
	if err := st.DeleteCompositeAlert(ctx, alert.ID); err != nil {
		t.Fatal(err)
	}
	engine.Reload()
	loops.Store(0)
	time.Sleep(150 * time.Millisecond)
	if got := loops.Load(); got > 2 {
		t.Fatalf("deleted rule left retry loop spinning: %d iterations", got)
	}
	cancel()
	<-runDone
}

func TestAlertWatchDoesNotSpinWhenRetrySucceedsOutsideTradingHours(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "watch-off-hours-retry.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Now()
	if _, err := st.SaveCompositeAlert(ctx, store.CompositeAlert{
		Name: "非交易时段重试", Logic: "and", Conditions: []store.AlertCondition{
			{Kind: "stock", Code: "600519", Metric: "price", Op: "gte", Threshold: 1},
			{Kind: "stock", Code: "600519", Metric: "price", Op: "lte", Threshold: 200},
		}, CooldownMin: 1,
	}, now); err != nil {
		t.Fatal(err)
	}
	var trading atomic.Bool
	trading.Store(true)
	hub := NewLiveQuoteHub(nil, nil, trading.Load)
	defer hub.Close()
	engine := NewAlertEngine(st, hub, nil, func() time.Time { return now })
	engine.watchRetryBase = 10 * time.Millisecond
	var loops atomic.Int32
	engine.watchLoopHook = func() { loops.Add(1) }
	runDone := make(chan struct{})
	go func() {
		defer close(runDone)
		engine.Run(ctx)
	}()
	topic := "quote:stock:600519"
	deadline := time.After(2 * time.Second)
	for {
		hub.mu.Lock()
		_, subscribed := hub.topics[topic]
		hub.mu.Unlock()
		if subscribed {
			break
		}
		select {
		case <-deadline:
			t.Fatal("watch did not subscribe")
		case <-time.After(10 * time.Millisecond):
		}
	}
	quote := panicOnceAlertQuote{panicked: &atomic.Bool{}}
	hub.publish(topic, nil, LiveEvent{Type: "stock_quote", Data: quote}, "")
	time.Sleep(20 * time.Millisecond)
	trading.Store(false)
	engine.Reload()
	time.Sleep(80 * time.Millisecond)
	loops.Store(0)
	time.Sleep(100 * time.Millisecond)
	if got := loops.Load(); got > 2 {
		t.Fatalf("retry outside trading hours left main loop spinning: %d iterations", got)
	}
	cancel()
	<-runDone
}

func TestAlertWatchStatusesAreScopedByTopic(t *testing.T) {
	engine := NewAlertEngine(nil, nil, nil, time.Now)
	engine.publishWatchStatus("quote:stock:600519", "贵州茅台已暂停", true)
	engine.publishWatchStatus("crypto:BTCUSDT", "BTC 已暂停", true)
	items := engine.WatchStatuses()
	if len(items) != 2 || items[0].Topic != "crypto:BTCUSDT" || items[1].Topic != "quote:stock:600519" {
		t.Fatalf("watch statuses = %+v", items)
	}
	engine.publishWatchStatus("quote:stock:600519", "", false)
	items = engine.WatchStatuses()
	if len(items) != 1 || items[0].Topic != "crypto:BTCUSDT" {
		t.Fatalf("resuming one topic cleared the wrong statuses: %+v", items)
	}
}

func TestRealtimeCompositeRuleComparisonIgnoresDailyEvaluationDate(t *testing.T) {
	engine := &AlertEngine{}
	base := store.CompositeAlert{ID: 1, Enabled: true, LastEvalDate: "2026-12-02", Conditions: []store.AlertCondition{
		{Kind: "stock", Code: "600519", Metric: "price", Op: "gte", Threshold: 1},
		{Kind: "stock", Code: "600519", Metric: "price", Op: "lte", Threshold: 200},
	}}
	changed := base
	changed.LastEvalDate = "2026-12-03"
	oldRules := engine.alertTopics(nil, []store.CompositeAlert{base})["quote:stock:600519"]
	newRules := engine.alertTopics(nil, []store.CompositeAlert{changed})["quote:stock:600519"]
	if !sameAlertWatchRules(oldRules, newRules) {
		t.Fatalf("daily evaluation date changed realtime subscription rules: old=%+v new=%+v", oldRules, newRules)
	}
}

func TestRealtimeCompositeIsNotClaimedByDailyEvaluation(t *testing.T) {
	ctx := t.Context()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "realtime-daily-claim.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	date := time.Date(2026, 12, 3, 18, 0, 0, 0, ds.Shanghai)
	alert, err := st.SaveCompositeAlert(ctx, store.CompositeAlert{
		Name: "只实时", Logic: "and", Conditions: []store.AlertCondition{
			{Kind: "stock", Code: "600519", Metric: "price", Op: "gte", Threshold: 1},
			{Kind: "stock", Code: "600519", Metric: "price", Op: "lte", Threshold: 200},
		}, CooldownMin: 1,
	}, date)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveStockBars(ctx, "fixture", map[string][]ds.StockBar{"600519": {{Date: date.Format(time.DateOnly), Close: 100, Mult: 1}}}); err != nil {
		t.Fatal(err)
	}
	hub := NewLiveQuoteHub(nil, nil, func() bool { return true })
	defer hub.Close()
	engine := NewAlertEngine(st, hub, nil, func() time.Time { return date })
	if err := engine.evaluateCompositeDaily(ctx, date); err != nil {
		t.Fatal(err)
	}
	items, err := st.CompositeAlerts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].ID != alert.ID || items[0].LastEvalDate != "" {
		t.Fatalf("realtime composite was claimed by daily evaluation: %+v", items)
	}
}
