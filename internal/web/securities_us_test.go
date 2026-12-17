package web

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/market"
)

func TestSecurityUSPluginMissing(t *testing.T) {
	h := newTestServer(t)
	cookies := testAdminCookies(t, h)
	if w := do(h, http.MethodGet, "/api/securities/us/AAPL", "", nil, ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("未登录应 401：%d", w.Code)
	}
	w := do(h, http.MethodGet, "/api/securities/us/AAPL", "", cookies, "")
	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); w.Code != http.StatusOK || err != nil {
		t.Fatalf("us AAPL: %d %s (%v)", w.Code, w.Body, err)
	}
	if body["kind"] != "us" || body["code"] != "AAPL" || body["state"] != "plugin_missing" || body["available"] != false || body["title"] != "还没有安装美股插件" {
		t.Fatalf("状态不符：%v", body)
	}
	// 插件未接入时不返回任何价格字段（前端不会显示一屏 0）
	for _, k := range []string{"price", "close", "quote", "bars", "change"} {
		if _, ok := body[k]; ok {
			t.Fatalf("未安装插件时不应返回 %s：%v", k, body)
		}
	}
	rules, _ := body["rules"].(map[string]any)
	if rules["lotSize"] != float64(1) || rules["priceLimit"] != false || rules["currency"] != "USD" {
		t.Fatalf("美股规则不符：%v", rules)
	}

	// 小写与 - 分隔的类股写法统一成 BRK.B
	for _, raw := range []string{"brk.b", "BRK-B"} {
		w := do(h, http.MethodGet, "/api/securities/us/"+raw, "", cookies, "")
		if err := json.Unmarshal(w.Body.Bytes(), &body); w.Code != http.StatusOK || err != nil || body["code"] != "BRK.B" {
			t.Fatalf("%s：%d %s", raw, w.Code, w.Body)
		}
	}
	// A 股 6 位代码不是美股代码；A 股路由不受影响（us 走子路由仍按原逻辑拒绝）
	for _, path := range []string{"/api/securities/us/600519", "/api/securities/us/A_B", "/api/securities/us/TOOLONGSYMBOL1"} {
		if w := do(h, http.MethodGet, path, "", cookies, ""); w.Code != http.StatusBadRequest {
			t.Fatalf("%s 应 400：%d %s", path, w.Code, w.Body)
		}
	}
	if w := do(h, http.MethodGet, "/api/securities/us/AAPL/readbar", "", cookies, ""); w.Code != http.StatusBadRequest {
		t.Fatalf("A 股读盘路由对 us 类别仍应拒绝：%d %s", w.Code, w.Body)
	}
}

func TestUSSessionToday(t *testing.T) {
	bj := ds.Shanghai
	cases := []struct {
		now             time.Time
		date            string
		open, early     bool
		openAt, closeAt string
	}{
		// 冬令时：北京 22:30 开盘、次日 05:00 收盘；北京 12 月 18 日 04:00 仍是美东 12 月 17 日
		{time.Date(2026, 12, 18, 4, 0, 0, 0, bj), "2026-12-17", true, false, "2026-12-17 22:30", "2026-12-18 05:00"},
		// 夏令时：北京 21:30 开盘、次日 04:00 收盘
		{time.Date(2026, 6, 17, 22, 0, 0, 0, bj), "2026-06-17", true, false, "2026-06-17 21:30", "2026-06-18 04:00"},
		// 感恩节次日 13:00 提前收盘 = 北京次日 02:00
		{time.Date(2026, 11, 27, 23, 0, 0, 0, bj), "2026-11-27", true, true, "2026-11-27 22:30", "2026-11-28 02:00"},
		// 感恩节休市
		{time.Date(2026, 11, 26, 23, 0, 0, 0, bj), "2026-11-26", false, false, "", ""},
	}
	rules := func(date string) market.Day { d, _ := market.NYSEDay(date); return d }
	for _, c := range cases {
		got := usSessionToday(c.now, rules)
		if got.Date != c.date || got.Open != c.open || (got.EarlyClose != "") != c.early || got.OpenAt != c.openAt || got.CloseAt != c.closeAt {
			t.Fatalf("%s：%+v", c.now, got)
		}
	}
}

// market_calendar 里的记录（例如手动补的临时休市）优先于 NYSE 规则。
func TestUSMarketDayPrefersCalendarTable(t *testing.T) {
	srv, _, st := newTestServerWithStore(t)
	ctx := t.Context()
	if d := srv.usMarketDay(ctx, "2026-12-17"); !d.Open || d.EarlyClose != "" {
		t.Fatalf("没有表记录时按规则：%+v", d)
	}
	if err := st.UpsertMarketCalendar(ctx, "US", []ds.MarketDay{
		{Date: "2026-12-17", Open: false, Note: "临时休市"},
		{Date: "2026-12-18", Open: true, EarlyClose: "12:00", Note: "提前收盘"},
	}, "manual", time.Now()); err != nil {
		t.Fatal(err)
	}
	if d := srv.usMarketDay(ctx, "2026-12-17"); d.Open || d.Note != "临时休市" {
		t.Fatalf("表记录应优先：%+v", d)
	}
	if d := srv.usMarketDay(ctx, "2026-12-18"); !d.Open || d.EarlyClose == "" {
		t.Fatalf("提前收盘应来自表：%+v", d)
	}
	got := usSessionToday(time.Date(2026, 12, 18, 23, 0, 0, 0, ds.Shanghai), func(date string) market.Day { return srv.usMarketDay(ctx, date) })
	if got.CloseAt != "2026-12-19 01:00" || got.EarlyClose != "12:00" {
		t.Fatalf("按表里的实际钟点：提前收盘 12:00 = 北京次日 01:00：%+v", got)
	}
}

type fakeUSMarket struct{ ds.MarketSource }

func (fakeUSMarket) Name() string      { return "fake-us" }
func (fakeUSMarket) Markets() []string { return []string{"us"} }

// 挂上声明提供 US 的 market_source 后，状态改为“已安装、看盘页接入中”，仍不返回价格字段。
func TestSecurityUSPluginInstalled(t *testing.T) {
	h := newTestServer(t)
	cookies := testAdminCookies(t, h)
	ds.UpsertMarket("fake-us", func(ds.Env) (ds.MarketSource, error) { return fakeUSMarket{}, nil })
	t.Cleanup(func() { ds.UnregisterMarket("fake-us") })
	w := do(h, http.MethodGet, "/api/securities/us/AAPL", "", cookies, "")
	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); w.Code != http.StatusOK || err != nil {
		t.Fatalf("us AAPL: %d %s (%v)", w.Code, w.Body, err)
	}
	if body["state"] != "plugin_installed" || body["available"] != false || !strings.Contains(body["message"].(string), "fake-us") {
		t.Fatalf("已安装状态不符：%v", body)
	}
	if _, ok := body["price"]; ok {
		t.Fatalf("不应返回价格：%v", body)
	}
}
