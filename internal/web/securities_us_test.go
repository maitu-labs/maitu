package web

import (
	"encoding/json"
	"net/http"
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
	// 方案 U3：美股读盘走同一路由，没装插件时 404，不给任何读盘数据。
	if w := do(h, http.MethodGet, "/api/securities/us/AAPL/readbar", "", cookies, ""); w.Code != http.StatusNotFound {
		t.Fatalf("没装插件时美股读盘应 404：%d %s", w.Code, w.Body)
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

// 休市时给出下一个开市日（节假日、普通周末都算），开市的日子不给；两个接口都要有，美股页开着时靠状态接口更新。
func TestUSNextOpenDay(t *testing.T) {
	srv, h, st := newTestServerWithStore(t)
	cookies := testAdminCookies(t, h)
	mountFakeUS(t, webFakeUS{})
	next := func(now time.Time) (day map[string]any) {
		t.Helper()
		srv.now = func() time.Time { return now }
		for _, path := range []string{"/api/securities/us/AAPL", "/api/us/status"} {
			got, _ := usDecode(t, do(h, http.MethodGet, path, "", cookies, "").Body.String())["nextOpenDay"].(map[string]any)
			if day != nil && got["date"] != day["date"] {
				t.Fatalf("两个接口不一致：%v %v", day, got)
			}
			day = got
		}
		return day
	}
	bj := ds.Shanghai
	if d := next(time.Date(2026, 12, 26, 1, 0, 0, 0, bj)); d["date"] != "2026-12-28" || d["openAt"] != "2026-12-28 22:30" {
		t.Fatalf("圣诞节应写 12-28 开市：%v", d)
	}
	if d := next(time.Date(2026, 12, 20, 12, 0, 0, 0, bj)); d["date"] != "2026-12-21" {
		t.Fatalf("普通周末应写周一开市：%v", d)
	}
	if d := next(time.Date(2026, 12, 24, 23, 0, 0, 0, bj)); d != nil {
		t.Fatalf("开市日不写：%v", d)
	}
	if err := st.UpsertMarketCalendar(t.Context(), "US", []ds.MarketDay{{Date: "2026-12-28", Open: false, Note: "临时休市"}}, "manual", time.Now()); err != nil {
		t.Fatal(err)
	}
	if d := next(time.Date(2026, 12, 26, 1, 0, 0, 0, bj)); d["date"] != "2026-12-29" {
		t.Fatalf("应以日历表为准：%v", d)
	}
}

// 2026-12-25 凌晨（美东还是 12-24）页面没有提示次日圣诞休市：接口要给出下一个休市日或提前收盘日，普通周末不算。
func TestUSNextSpecialDay(t *testing.T) {
	srv, h, st := newTestServerWithStore(t)
	cookies := testAdminCookies(t, h)
	mountFakeUS(t, webFakeUS{})
	next := func(now time.Time) map[string]any {
		t.Helper()
		srv.now = func() time.Time { return now }
		w := do(h, http.MethodGet, "/api/securities/us/AAPL", "", cookies, "")
		day, _ := usDecode(t, w.Body.String())["nextSpecialDay"].(map[string]any)
		return day
	}
	bj := ds.Shanghai
	if d := next(time.Date(2026, 12, 25, 2, 5, 0, 0, bj)); d["date"] != "2026-12-25" || d["open"] != false || d["reason"] != "圣诞节" {
		t.Fatalf("平安夜收盘后应提示圣诞休市：%v", d)
	}
	// 12-26、12-27 是周末，跳过；下一个是元旦
	if d := next(time.Date(2026, 12, 25, 20, 0, 0, 0, bj)); d["date"] != "2027-01-01" || d["open"] != false {
		t.Fatalf("圣诞当天应提示元旦：%v", d)
	}
	if d := next(time.Date(2026, 11, 27, 1, 0, 0, 0, bj)); d["date"] != "2026-11-27" || d["earlyClose"] != "13:00" || d["closeAt"] != "2026-11-28 02:00" {
		t.Fatalf("感恩节当天应提示次日提前收盘：%v", d)
	}
	// 表里手动补的临时休市优先
	if err := st.UpsertMarketCalendar(t.Context(), "US", []ds.MarketDay{{Date: "2026-12-29", Open: false, Note: "临时休市"}}, "manual", time.Now()); err != nil {
		t.Fatal(err)
	}
	if d := next(time.Date(2026, 12, 25, 20, 0, 0, 0, bj)); d["date"] != "2026-12-29" || d["reason"] != "临时休市" {
		t.Fatalf("应以日历表为准：%v", d)
	}
}
