package job

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

func TestCompositeNewsImportantValidation(t *testing.T) {
	base := func(c store.AlertCondition) store.CompositeAlert {
		return store.CompositeAlert{Name: "排雷", Conditions: []store.AlertCondition{c, {Kind: "stock", Code: "600000", Metric: "rsi14", Op: "gte", Threshold: 70}}}
	}
	ok := base(store.AlertCondition{Kind: "stock", Code: "600000", Metric: "news_important", Op: "gte", Threshold: 2})
	if err := ok.Validate(); err != nil || ok.Conditions[0].WindowHours != store.DefaultNewsWindowHours {
		t.Fatalf("valid rule: %v %+v", err, ok.Conditions[0])
	}
	for name, c := range map[string]store.AlertCondition{
		"cross":     {Kind: "stock", Code: "600000", Metric: "news_important", Op: "cross_up", Threshold: 2},
		"threshold": {Kind: "stock", Code: "600000", Metric: "news_important", Op: "gte", Threshold: 4},
		"crypto":    {Kind: "crypto", Code: "BTC-USDT", Metric: "news_important", Op: "gte", Threshold: 1},
		"window":    {Kind: "stock", Code: "600000", Metric: "news_important", Op: "gte", Threshold: 1, WindowHours: 200},
	} {
		a := base(c)
		if a.Validate() == nil {
			t.Errorf("%s accepted", name)
		}
	}
	// 收盘指标不进入实时订阅
	r := &AlertEngine{}
	if topics := r.compositeTopics([]store.CompositeAlert{ok}); len(topics) != 0 {
		t.Fatalf("news rule subscribed to realtime topics: %v", topics)
	}
}

func TestDailyCompositeNewsImportantTriggersOnceAndRespectsWindow(t *testing.T) {
	ctx := t.Context()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "news-alert.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	date := time.Date(2026, 12, 1, 18, 0, 0, 0, ds.Shanghai)
	alert, err := st.SaveCompositeAlert(ctx, store.CompositeAlert{Name: "持仓排雷", Logic: "and", Conditions: []store.AlertCondition{
		{Kind: "stock", Code: "600000", Metric: "news_important", Op: "gte", Threshold: 2, WindowHours: 24},
		{Kind: "stock", Code: "600000", Metric: "price", Op: "gte", Threshold: 1},
	}, CooldownMin: 60}, date)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveStockBars(ctx, "fixture", map[string][]ds.StockBar{"600000": {{Date: "2026-11-30", Close: 10, Mult: 1}, {Date: "2026-12-01", Close: 10, Mult: 1}, {Date: "2026-12-02", Close: 10, Mult: 1}}}); err != nil {
		t.Fatal(err)
	}
	news := func(id string, at time.Time, importance int, codes ...string) ds.NewsItem {
		return ds.NewsItem{ID: id, Source: "fixture", TS: at.UnixMilli(), Title: id, Codes: codes, Importance: importance, ClusterID: id, Market: "cn", FirstSeen: at.UnixMilli()}
	}
	if _, err := st.SaveNews(ctx, []ds.NewsItem{
		news("old", date.Add(-30*time.Hour), 3, "600000"),   // 窗口外
		news("other", date.Add(-2*time.Hour), 3, "600001"),  // 其他证券
		news("minor", date.Add(-1*time.Hour), 1, "600000"),  // 重要度不够
		news("future", date.Add(30*time.Hour), 3, "600000"), // 晚于评估时刻
	}); err != nil {
		t.Fatal(err)
	}
	hub := NewLiveQuoteHub(nil, nil, func() bool { return false })
	defer hub.Close()
	now := date
	engine := NewAlertEngine(st, hub, nil, func() time.Time { return now })
	if err := engine.EvaluateDaily(ctx, "2026-12-01"); err != nil {
		t.Fatal(err)
	}
	if logs, _ := st.PriceAlertLogs(ctx, 10); len(logs) != 0 {
		t.Fatalf("triggered without qualifying news: %+v", logs)
	}
	if _, err := st.SaveNews(ctx, []ds.NewsItem{news("risk", date.AddDate(0, 0, 1).Add(-3*time.Hour), 2, "sh600000")}); err != nil {
		t.Fatal(err)
	}
	now = date.AddDate(0, 0, 1)
	for range 2 { // 同一交易日重复评估只触发一次
		if err := engine.EvaluateDaily(ctx, "2026-12-02"); err != nil {
			t.Fatal(err)
		}
	}
	logs, err := st.PriceAlertLogs(ctx, 10)
	if err != nil || len(logs) != 1 || logs[0].AlertID != -alert.ID || !strings.Contains(logs[0].Message, "持仓排雷") {
		t.Fatalf("news alert logs=%+v err=%v", logs, err)
	}
}
