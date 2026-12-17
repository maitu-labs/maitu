package web

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/store"
)

// webFakeUS 是挂到 market_source 注册表里的假美股插件（U1 的口径：指数不带 ^，休市 session=closed）。
type webFakeUS struct {
	ds.MarketSource
	delayed bool
}

func (webFakeUS) Name() string      { return "fake-us-web" }
func (webFakeUS) Markets() []string { return []string{"US"} }
func (webFakeUS) MaxBatch() int     { return 50 }

func (webFakeUS) Meta(context.Context, string) (ds.MarketMeta, error) {
	return ds.MarketMeta{Market: "US", Timezone: "America/New_York", Currency: "USD", LotSize: 1, LimitRule: "none", SameDayExit: true,
		Sessions: []ds.MarketSession{{Name: "regular", Open: "09:30", Close: "16:00"}}}, nil
}

func (f webFakeUS) Quotes(_ context.Context, _ string, symbols []string) (ds.QuoteSnapshot, error) {
	ts := time.Date(2026, 12, 17, 20, 59, 0, 0, time.UTC).UnixMilli() // 美东 12-17 15:59
	var items []ds.Quote
	for _, s := range symbols {
		if s == "ZZZZ" {
			continue // 插件不认识的代码
		}
		items = append(items, ds.Quote{Symbol: s, Price: 202, PrevClose: 200, TS: ts, Session: "closed", Delayed: f.delayed, DelaySec: 900, Source: "tencent"})
	}
	return ds.QuoteSnapshot{PollHintSec: 300, Items: items}, nil
}

func (webFakeUS) SearchSecurities(_ context.Context, _, q string, _ int) ([]ds.Security, error) {
	return []ds.Security{{Symbol: "BABA", NameCn: "阿里巴巴", NameEn: "Alibaba Group Holding Ltd", Type: "adr", Exchange: "NYSE"}, {Symbol: "^BAD"}}, nil
}

func (webFakeUS) DailyBars(_ context.Context, _, _, from, to, _ string) ([]ds.MarketDailyBar, error) {
	return []ds.MarketDailyBar{
		{Date: "2024-06-07", Open: 1200, High: 1220, Low: 1190, Close: 1208.88, Volume: 100},
		{Date: "2024-06-10", Open: 120, High: 123, Low: 117, Close: 121.79, Volume: 3000},
	}, nil
}

func (webFakeUS) Actions(context.Context, string, string, string) ([]ds.CorporateAction, error) {
	return []ds.CorporateAction{{ExDate: "2024-06-10", Split: 10}, {ExDate: "2024-06-10", CashDiv: 0.01}}, nil
}

func (webFakeUS) IntradayBars(_ context.Context, _, _, _ string, fromMs, toMs int64) ([]ds.IntradayBar, error) {
	return []ds.IntradayBar{{T: fromMs, Open: 1, High: 2, Low: 1, Close: 2, Volume: 10}}, nil
}

func mountFakeUS(t *testing.T, f webFakeUS) {
	t.Helper()
	ds.UpsertMarket(f.Name(), func(ds.Env) (ds.MarketSource, error) { return f, nil })
	t.Cleanup(func() { ds.UnregisterMarket(f.Name()) })
}

func usDecode(t *testing.T, body string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(body), &m); err != nil {
		t.Fatalf("bad json %q: %v", body, err)
	}
	return m
}

// 没装美股插件：状态 installed=false，全部美股入口都没有数据可显示，也不能加自选、不能订阅美股报价。
func TestUSWithoutPluginEverythingHidden(t *testing.T) {
	srv, h, _ := newTestServerWithStore(t)
	cookies := testAdminCookies(t, h)
	w := do(h, http.MethodGet, "/api/us/status", "", cookies, "")
	if body := usDecode(t, w.Body.String()); w.Code != http.StatusOK || body["installed"] != false || len(body) != 1 {
		t.Fatalf("status: %d %s", w.Code, w.Body)
	}
	w = do(h, http.MethodGet, "/api/securities/us/AAPL", "", cookies, "")
	body := usDecode(t, w.Body.String())
	if body["state"] != usStatePluginMissing || body["available"] != false || body["quote"] != nil || body["security"] != nil {
		t.Fatalf("未安装时不应返回价格：%s", w.Body)
	}
	if w := do(h, http.MethodPost, "/api/us/watch", `{"code":"AAPL"}`, cookies, "http://mt.local"); w.Code != http.StatusConflict {
		t.Fatalf("未安装时不能加美股自选：%d %s", w.Code, w.Body)
	}
	w = do(h, http.MethodGet, "/api/us/overnight", "", cookies, "")
	if body := usDecode(t, w.Body.String()); body["show"] != false {
		t.Fatalf("未安装时首页不显示隔夜美股：%s", w.Body)
	}
	w = do(h, http.MethodGet, "/api/us/search?q=AAPL", "", cookies, "")
	if body := usDecode(t, w.Body.String()); len(body["items"].([]any)) != 0 {
		t.Fatalf("未安装时搜索不应有美股：%s", w.Body)
	}
	if _, msg := srv.planStreamTopics([]string{"us:quote:AAPL"}); msg == "" {
		t.Fatal("未安装时不应放行美股报价主题")
	}
}

func TestUSWithPluginSecurityAndBadge(t *testing.T) {
	srv, h, st := newTestServerWithStore(t)
	cookies := testAdminCookies(t, h)
	mountFakeUS(t, webFakeUS{})
	if _, err := st.UpsertIntlSecurities(t.Context(), []store.IntlSecurity{{Market: "US", Symbol: "AAPL", NameCN: "苹果", NameEN: "Apple Inc.", Type: "stock"}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	w := do(h, http.MethodGet, "/api/us/status", "", cookies, "")
	body := usDecode(t, w.Body.String())
	if body["installed"] != true || body["source"] != "fake-us-web" || body["dataLicense"] != usDataLicenseDefault {
		t.Fatalf("status: %s", w.Body)
	}
	w = do(h, http.MethodGet, "/api/securities/us/aapl", "", cookies, "")
	body = usDecode(t, w.Body.String())
	sec, _ := body["security"].(map[string]any)
	quote, _ := body["quote"].(map[string]any)
	badge, _ := body["badge"].(map[string]any)
	if body["state"] != usStateReady || body["available"] != true || sec["name"] != "苹果" || quote["pct"] != 1.0 || quote["date"] != "2026-12-17" || badge["kind"] != "license" {
		t.Fatalf("security: %s", w.Body)
	}
	// 插件不认识的代码：写原因，不返回 0
	w = do(h, http.MethodGet, "/api/securities/us/ZZZZ", "", cookies, "")
	body = usDecode(t, w.Body.String())
	if body["available"] != false || body["quote"] != nil || !strings.Contains(body["quoteError"].(string), "ZZZZ") {
		t.Fatalf("取不到报价时：%s", w.Body)
	}
	// 美股主题只在装了插件后放行，代码要是统一写法
	if _, msg := srv.planStreamTopics([]string{"us:quote:AAPL", "us:quote:BRK.B"}); msg != "" {
		t.Fatalf("应放行美股主题：%s", msg)
	}
	for _, bad := range []string{"us:quote:aapl", "us:quote:600519", "us:quote:"} {
		if _, msg := srv.planStreamTopics([]string{bad}); msg == "" {
			t.Fatalf("%s 应拒绝", bad)
		}
	}
}

func TestUSDelayedBadge(t *testing.T) {
	_, h, _ := newTestServerWithStore(t)
	cookies := testAdminCookies(t, h)
	mountFakeUS(t, webFakeUS{delayed: true})
	w := do(h, http.MethodGet, "/api/securities/us/NVDA", "", cookies, "")
	body := usDecode(t, w.Body.String())
	if badge, _ := body["badge"].(map[string]any); badge["kind"] != "delayed" || badge["text"] != "延迟约 15 分钟" {
		t.Fatalf("插件标记延迟时角标应显示延迟：%s", w.Body)
	}
}

func TestUSWatchSearchAndIsolation(t *testing.T) {
	_, h, st := newTestServerWithStore(t)
	cookies := testAdminCookies(t, h)
	mountFakeUS(t, webFakeUS{})
	if w := do(h, http.MethodPost, "/api/us/watch", `{"code":"brk-b"}`, cookies, "http://mt.local"); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"BRK.B"`) {
		t.Fatalf("add: %d %s", w.Code, w.Body)
	}
	if w := do(h, http.MethodPost, "/api/us/watch", `{"code":"600519"}`, cookies, "http://mt.local"); w.Code != http.StatusBadRequest {
		t.Fatalf("A 股代码不能进美股自选：%d", w.Code)
	}
	// 插件清单、搜索、报价都不认得的代码不加（免得日线同步天天重试）
	if w := do(h, http.MethodPost, "/api/us/watch", `{"code":"ZZZZ"}`, cookies, "http://mt.local"); w.Code != http.StatusNotFound {
		t.Fatalf("插件不认得的代码应 404：%d %s", w.Code, w.Body)
	}
	w := do(h, http.MethodGet, "/api/us/watch", "", cookies, "")
	if body := usDecode(t, w.Body.String()); len(body["items"].([]any)) != 1 {
		t.Fatalf("watch list: %s", w.Body)
	}
	// A 股自选接口看不到美股
	w = do(h, http.MethodGet, "/api/stocks/watch", "", cookies, "")
	if strings.Contains(w.Body.String(), "BRK.B") {
		t.Fatalf("A 股自选不应出现美股：%s", w.Body)
	}
	// 搜索：本地没有时问插件，结果补进清单；插件返回的不合法代码丢掉
	w = do(h, http.MethodGet, "/api/us/search?q=阿里", "", cookies, "")
	body := usDecode(t, w.Body.String())
	items := body["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["code"] != "BABA" || items[0].(map[string]any)["kind"] != "us" || items[0].(map[string]any)["name"] != "阿里巴巴" {
		t.Fatalf("search: %s", w.Body)
	}
	if _, ok, _ := st.IntlSecurity(t.Context(), "US", "BABA"); !ok {
		t.Fatal("插件搜索结果应补进清单")
	}
	// 纯数字是 A 股代码：不问插件（假插件对任何查询都会回 BABA）
	w = do(h, http.MethodGet, "/api/us/search?q=600519", "", cookies, "")
	if body := usDecode(t, w.Body.String()); len(body["items"].([]any)) != 0 {
		t.Fatalf("纯数字不应问插件：%s", w.Body)
	}
	if w := do(h, http.MethodDelete, "/api/us/watch/BRK.B", "", cookies, "http://mt.local"); w.Code != http.StatusOK {
		t.Fatalf("delete: %d", w.Code)
	}
	if list, _ := st.IntlWatched(t.Context(), store.SecUS); len(list) != 0 {
		t.Fatalf("删除后：%+v", list)
	}
}

// 日线：存不复权，读时按拆股前复权（NVDA 2024-06-10 一拆十）；同一天的分红不调整价格。日期是美东当地日期。
func TestUSDailySplitAdjusted(t *testing.T) {
	_, h, _ := newTestServerWithStore(t)
	cookies := testAdminCookies(t, h)
	mountFakeUS(t, webFakeUS{})
	w := do(h, http.MethodGet, "/api/securities/us/NVDA/daily", "", cookies, "")
	var v usDailyView
	if err := json.Unmarshal(w.Body.Bytes(), &v); w.Code != http.StatusOK || err != nil {
		t.Fatalf("daily: %d %s", w.Code, w.Body)
	}
	if !slices.Equal(v.Dates, []string{"2024-06-07", "2024-06-10"}) || v.Close[1] != 121.79 || v.Close[0] < 120.88 || v.Close[0] > 120.89 || v.Volume[0] != 1000 {
		t.Fatalf("前复权不对：%+v", v)
	}
	if len(v.Splits) != 1 || v.Splits[0].Ratio != 10 {
		t.Fatalf("splits: %+v", v.Splits)
	}
	w = do(h, http.MethodGet, "/api/securities/us/NVDA/intraday?period=1m", "", cookies, "")
	body := usDecode(t, w.Body.String())
	if w.Code != http.StatusOK || len(body["bars"].([]any)) != 1 || len(body["sessions"].([]any)) != 1 {
		t.Fatalf("intraday: %d %s", w.Code, w.Body)
	}
	if w := do(h, http.MethodGet, "/api/securities/us/NVDA/intraday?period=2m", "", cookies, ""); w.Code != http.StatusBadRequest {
		t.Fatalf("不支持的周期：%d", w.Code)
	}
}

func TestAdjustSplitsNoSplit(t *testing.T) {
	bars := []store.IntlBar{{Date: "2026-12-16", Close: 10}, {Date: "2026-12-17", Close: 11}}
	got, splits := adjustSplits(bars, []store.IntlAction{{ExDate: "2026-12-17", CashDiv: 0.2}})
	if splits != nil || got[0].Close != 10 {
		t.Fatalf("只有分红时不调整：%+v %+v", got, splits)
	}
	got, _ = adjustSplits(bars, []store.IntlAction{{ExDate: "2026-12-17", SplitRatio: 0.1}}) // 10 合 1
	if got[0].Close != 100 || got[1].Close != 11 {
		t.Fatalf("合股：%+v", got)
	}
}

// 隔夜美股小卡的显示窗口：最近一次美股收盘起，到其后第一个 A 股交易日 09:30 前（北京时间）。
func TestUSOvernightWindow(t *testing.T) {
	srv, _, _ := newTestServerWithStore(t)
	ctx := t.Context()
	bj := ds.Shanghai
	// A 股日历：12-19、12-20 周末；2027-01-01 元旦休市（内置休市表）
	cases := []struct {
		now  time.Time
		show bool
		date string
	}{
		{time.Date(2026, 12, 18, 5, 0, 0, 0, bj), true, "2026-12-17"},    // 冬令时北京 05:00 收盘那一刻起
		{time.Date(2026, 12, 18, 9, 29, 0, 0, bj), true, "2026-12-17"},   // A 股开盘前
		{time.Date(2026, 12, 18, 9, 30, 0, 0, bj), false, "2026-12-17"},  // A 股开盘后不显示
		{time.Date(2026, 12, 18, 20, 0, 0, 0, bj), false, "2026-12-17"},  // 晚上不显示昨夜的
		{time.Date(2026, 12, 18, 4, 59, 0, 0, bj), false, "2026-12-16"},  // 美股还没收盘
		{time.Date(2026, 12, 20, 15, 0, 0, 0, bj), true, "2026-12-18"},   // 周日：一直显示到周一 A 股开盘
		{time.Date(2026, 12, 21, 9, 0, 0, 0, bj), true, "2026-12-18"},    // 周一开盘前
		{time.Date(2027, 1, 1, 12, 0, 0, 0, bj), true, "2026-12-31"},     // 元旦 A 股休市
		{time.Date(2026, 11, 28, 2, 30, 0, 0, bj), true, "2026-11-27"},   // 感恩节次日提前收盘（北京 02:00）
		{time.Date(2026, 6, 18, 4, 10, 0, 0, bj), true, "2026-06-17"},    // 夏令时北京 04:00 收盘
		{time.Date(2026, 6, 18, 3, 50, 0, 0, bj), false, "2026-06-16"},   // 夏令时还没收盘
		{time.Date(2026, 12, 26, 10, 0, 0, 0, bj), false, "2026-12-24"},  // 周六：美股圣诞休市，上一场平安夜收盘后 A 股 12-25 已开过盘
		{time.Date(2026, 12, 24, 23, 30, 0, 0, bj), false, "2026-12-23"}, // 盘中
	}
	for _, c := range cases {
		date, _, show := srv.usOvernightWindow(ctx, c.now)
		if show != c.show || date != c.date {
			t.Errorf("%s：show=%v date=%s，想要 show=%v date=%s", c.now, show, date, c.show, c.date)
		}
	}
}

func TestUSOvernightCard(t *testing.T) {
	srv, h, st := newTestServerWithStore(t)
	cookies := testAdminCookies(t, h)
	mountFakeUS(t, webFakeUS{})
	for _, code := range []string{"QQQ", "AAPL"} { // QQQ 已在 ETF 组里，自选组不再重复列
		if err := st.WatchStock(t.Context(), store.SecUS, code, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	srv.now = func() time.Time { return time.Date(2026, 12, 18, 8, 0, 0, 0, ds.Shanghai) }
	w := do(h, http.MethodGet, "/api/us/overnight", "", cookies, "")
	body := usDecode(t, w.Body.String())
	if body["show"] != true || body["date"] != "2026-12-17" || body["closeAt"] != "2026-12-18 05:00" {
		t.Fatalf("overnight: %s", w.Body)
	}
	groups := body["groups"].([]any)
	if len(groups) != 4 || groups[0].(map[string]any)["key"] != "index" || len(groups[0].(map[string]any)["items"].([]any)) != len(job.USOvernightIndices) {
		t.Fatalf("分组：%s", w.Body)
	}
	if watch := groups[3].(map[string]any); watch["key"] != "watch" || len(watch["items"].([]any)) != 1 {
		t.Fatalf("自选组只列不在默认标的里的 AAPL：%s", w.Body)
	}
	if body["dataLicense"] != usDataLicenseDefault {
		t.Fatalf("角标固定写非交易所授权数据：%v", body["dataLicense"])
	}
	srv.now = func() time.Time { return time.Date(2026, 12, 18, 10, 0, 0, 0, ds.Shanghai) }
	w = do(h, http.MethodGet, "/api/us/overnight", "", cookies, "")
	if body := usDecode(t, w.Body.String()); body["show"] != false || body["groups"] != nil {
		t.Fatalf("A 股开盘后不显示：%s", w.Body)
	}
}
