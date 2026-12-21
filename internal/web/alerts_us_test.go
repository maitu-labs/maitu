package web

// v8-G4：美股价格告警的保存与监控状态（方案 4.8、Y8）。

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"market-thermometer/internal/store"
)

// 美股插件没装：新建启用的美股规则被拒（白话提示）；停用的规则可以存（规则不丢）；
// 已有的启用规则在 /api/alerts/us-watch 里写“已暂停：美股插件未运行”。
func TestUSPriceAlertWithoutPlugin(t *testing.T) {
	h, st := newTestServerStore(t)
	cookies := testAdminCookies(t, h)
	const origin = "http://mt.local"
	w := do(h, "POST", "/api/alerts", `{"kind":"us","code":"AAPL","name":"苹果","metric":"price","op":"gte","threshold":230}`, cookies, origin)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "美股插件未运行") {
		t.Fatalf("enabled US rule without plugin: %d %s", w.Code, w.Body)
	}
	w = do(h, "POST", "/api/alerts", `{"kind":"us","code":"brk-b","name":"伯克希尔","metric":"rsi14","op":"gte","threshold":70,"enabled":false}`, cookies, origin)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("US rsi14 rule must be rejected: %d %s", w.Code, w.Body)
	}
	w = do(h, "POST", "/api/alerts", `{"kind":"us","code":"brk-b","name":"伯克希尔","metric":"price","op":"gte","threshold":500,"enabled":false}`, cookies, origin)
	var saved store.PriceAlert
	if err := json.Unmarshal(w.Body.Bytes(), &saved); err != nil || w.Code != http.StatusCreated || saved.Code != "BRK.B" || saved.Enabled {
		t.Fatalf("disabled US rule should be saved: %d %s %v", w.Code, w.Body, err)
	}

	// 停用的规则不出现在监控状态里。
	var resp struct {
		Items map[string]usAlertWatchItem `json:"items"`
	}
	w = do(h, "GET", "/api/alerts/us-watch", "", cookies, origin)
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil || w.Code != http.StatusOK || len(resp.Items) != 0 {
		t.Fatalf("us-watch with only disabled rules: %d %s %v", w.Code, w.Body, err)
	}
	// 插件后来被卸载：原来启用的规则还在，状态写“已暂停”。
	if _, err := st.SavePriceAlert(t.Context(), store.PriceAlert{Kind: "us", Code: "AAPL", Name: "苹果", Metric: "price", Op: "gte", Threshold: 230, Enabled: true, CooldownMin: 60}, time.Now()); err != nil {
		t.Fatal(err)
	}
	w = do(h, "GET", "/api/alerts/us-watch", "", cookies, origin)
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil || w.Code != http.StatusOK {
		t.Fatalf("us-watch: %d %s %v", w.Code, w.Body, err)
	}
	item, ok := resp.Items["AAPL"]
	if !ok || item.State != "paused" || item.Message != "已暂停：美股插件未运行" || item.Quote != nil {
		t.Fatalf("paused item = %+v (%v)", item, ok)
	}
	// 规则列表里规则本身还在。
	var rules []store.PriceAlert
	w = do(h, "GET", "/api/alerts", "", cookies, origin)
	if err := json.Unmarshal(w.Body.Bytes(), &rules); err != nil || len(rules) != 2 {
		t.Fatalf("rules kept: %d %s %v", w.Code, w.Body, err)
	}
}

func TestUSAlertWatchState(t *testing.T) {
	ny, _ := time.LoadLocation("America/New_York")
	open := time.Date(2026, 12, 21, 9, 30, 0, 0, ny)
	now := time.Date(2026, 12, 21, 10, 31, 0, 0, ny)
	next := time.Date(2026, 12, 22, 9, 30, 0, 0, ny)
	for _, tc := range []struct {
		name               string
		installed, session bool
		now, last          time.Time
		state, message     string
	}{
		{"没装插件", false, true, now, now, "paused", "已暂停：美股插件未运行"},
		{"休市", true, false, now, time.Time{}, "closed", "休市中，开盘后自动监控（北京 12-22 22:30）"},
		{"刚开盘还没取到", true, true, open.Add(2 * time.Minute), time.Time{}, "watching", "监控中"},
		{"正常", true, true, now, now.Add(-20 * time.Second), "watching", "监控中"},
		{"本时段一直没取到", true, true, now, time.Time{}, "stale", "美股报价暂时取不到，本时段还没取到过"},
		{"上个时段取到过", true, true, now, open.Add(-18 * time.Hour), "stale", "美股报价暂时取不到，本时段还没取到过"},
		{"中途断了", true, true, now, time.Date(2026, 12, 21, 10, 20, 0, 0, ny), "stale", "美股报价暂时取不到 · 上次取到 北京 23:20"},
	} {
		state, message := usAlertWatchState(tc.installed, tc.session, open, tc.now, tc.last, next)
		if state != tc.state || message != tc.message {
			t.Errorf("%s: %s %q, want %s %q", tc.name, state, message, tc.state, tc.message)
		}
	}
	if _, message := usAlertWatchState(true, false, time.Time{}, now, time.Time{}, time.Time{}); message != "休市中，开盘后自动监控" {
		t.Errorf("closed without next open: %q", message)
	}
}
