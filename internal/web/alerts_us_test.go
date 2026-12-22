package web

// v8-G4：美股价格告警的保存与监控状态（方案 4.8、Y8）。

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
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
	yClose := time.Date(2026, 12, 18, 15, 59, 0, 0, ny)
	fresh := now.Add(-20 * time.Second)
	for _, tc := range []struct {
		name           string
		in             usWatchInput
		state, message string
	}{
		{"没装插件", usWatchInput{inSession: true, open: open, now: now, last: now}, "paused", "已暂停：美股插件未运行"},
		{"休市", usWatchInput{installed: true, now: now, nextOpen: next}, "closed", "休市中，开盘后自动监控（北京 12-22 22:30）"},
		{"休市且不知道下次开盘", usWatchInput{installed: true, now: now}, "closed", "休市中，开盘后自动监控"},
		{"刚开盘还没取到", usWatchInput{installed: true, inSession: true, open: open, now: open.Add(2 * time.Minute)}, "watching", "监控中"},
		{"正常", usWatchInput{installed: true, inSession: true, open: open, now: now, last: fresh, lastEval: fresh}, "watching", "监控中"},
		{"本时段一直没取到", usWatchInput{installed: true, inSession: true, open: open, now: now}, "stale", "美股报价暂时取不到，本时段还没取到过"},
		{"上个时段取到过", usWatchInput{installed: true, inSession: true, open: open, now: now, last: open.Add(-18 * time.Hour)}, "stale", "美股报价暂时取不到，本时段还没取到过"},
		{"中途断了", usWatchInput{installed: true, inSession: true, open: open, now: now, last: time.Date(2026, 12, 21, 10, 20, 0, 0, ny), lastEval: time.Date(2026, 12, 21, 10, 20, 0, 0, ny)}, "stale", "美股报价暂时取不到 · 上次取到 北京 23:20"},
		// Fable 建议 2：插件在应答，但开盘 10 分钟后收到的全是停在昨收的帧——规则一条也触发不了，不写“监控中”。
		{"整晚只有昨收帧", usWatchInput{installed: true, inSession: true, open: open, now: now, last: fresh, quoteAt: yClose}, "waiting", "今晚尚未收到实时报价 · 报价停在 美东 12-18 15:59"},
		{"只有昨收帧且没拿到报价", usWatchInput{installed: true, inSession: true, open: open, now: now, last: fresh}, "waiting", "今晚尚未收到实时报价"},
		{"开盘不到 10 分钟只有昨收帧", usWatchInput{installed: true, inSession: true, open: open, now: open.Add(8 * time.Minute), last: open.Add(7 * time.Minute), quoteAt: yClose}, "watching", "监控中"},
	} {
		state, message := usAlertWatchState(tc.in)
		if state != tc.state || message != tc.message {
			t.Errorf("%s: %s %q, want %s %q", tc.name, state, message, tc.state, tc.message)
		}
	}
}

// Fable 建议 4：格式对、但美股清单和插件搜索都没有的代码（手误如 AAPLL）不能存成规则；上游出错时不拦。
func TestUSCodeKnown(t *testing.T) {
	search := func(hits []ds.Security, err error) func() ([]ds.Security, error) {
		return func() ([]ds.Security, error) { return hits, err }
	}
	never := func() ([]ds.Security, error) { t.Fatal("search should not be called"); return nil, nil }
	if ok, found := usCodeKnown("AAPL", true, nil, true, never); !ok || found != nil {
		t.Fatal("code in the list is known")
	}
	if ok, _ := usCodeKnown("AAPL", false, errors.New("db"), true, never); !ok {
		t.Fatal("list read error must not block saving")
	}
	if ok, _ := usCodeKnown("AAPL", false, nil, false, never); !ok {
		t.Fatal("without the plugin the check is skipped (enabled rules are refused elsewhere)")
	}
	if ok, found := usCodeKnown("TSM", false, nil, true, search([]ds.Security{{Symbol: "TSMX"}, {Symbol: "TSM", NameCn: "台积电"}}, nil)); !ok || found == nil || found.NameCn != "台积电" {
		t.Fatalf("exact plugin hit is known and added to the list: %v %+v", ok, found)
	}
	if ok, _ := usCodeKnown("AAPLL", false, nil, true, search([]ds.Security{{Symbol: "AAPL"}}, nil)); ok {
		t.Fatal("AAPLL is not a US code")
	}
	if ok, _ := usCodeKnown("AAPLL", false, nil, true, search(nil, nil)); ok {
		t.Fatal("no search hits means unknown")
	}
	if ok, _ := usCodeKnown("AAPL", false, nil, true, search(nil, errors.New("timeout"))); !ok {
		t.Fatal("search error must not block saving")
	}
}
