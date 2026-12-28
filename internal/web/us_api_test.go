package web

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"slices"
	"strings"
	"sync"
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
	if body := usDecode(t, w.Body.String()); w.Code != http.StatusOK || body["installed"] != false || body["pluginState"] != "missing" || len(body) != 2 {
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

// v5 W4：装了美股插件但在插件页停用：和没装一样隐藏全部美股入口（installed=false），
// 但 pluginState=disabled、securities 的 state=plugin_disabled，页面据此提示“到插件页启用”。
type webDisabledUS struct{ webFakeUS }

func (webDisabledUS) Name() string   { return "fake-us-off" }
func (webDisabledUS) Disabled() bool { return true }

func TestUSWithDisabledPluginHidesEntriesButSaysDisabled(t *testing.T) {
	srv, h, _ := newTestServerWithStore(t)
	cookies := testAdminCookies(t, h)
	f := webDisabledUS{}
	ds.UpsertMarket(f.Name(), func(ds.Env) (ds.MarketSource, error) { return f, nil })
	t.Cleanup(func() { ds.UnregisterMarket(f.Name()) })
	w := do(h, http.MethodGet, "/api/us/status", "", cookies, "")
	body := usDecode(t, w.Body.String())
	if body["installed"] != false || body["pluginState"] != "disabled" || body["source"] != "fake-us-off" || body["today"] != nil {
		t.Fatalf("status: %s", w.Body)
	}
	w = do(h, http.MethodGet, "/api/securities/us/AAPL", "", cookies, "")
	body = usDecode(t, w.Body.String())
	if body["state"] != usStatePluginDisabled || body["available"] != false || body["quote"] != nil || !strings.Contains(body["message"].(string), "启用") {
		t.Fatalf("停用时应提示到插件页启用、不返回价格：%s", w.Body)
	}
	if w := do(h, http.MethodGet, "/api/us/search?q=AAPL", "", cookies, ""); len(usDecode(t, w.Body.String())["items"].([]any)) != 0 {
		t.Fatalf("停用时搜索不应有美股：%s", w.Body)
	}
	if _, msg := srv.planStreamTopics([]string{"us:quote:AAPL"}); msg == "" {
		t.Fatal("停用时不应放行美股报价主题")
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
	if body["installed"] != true || body["pluginState"] != "ready" || body["source"] != "fake-us-web" || body["dataLicense"] != usDataLicenseDefault {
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

// 两个插件请求均已发出才允许返回，避免靠一次运行的耗时判断是否并发。
type parallelWebUS struct {
	webFakeUS
	searching, quoting chan struct{}
}

func (f parallelWebUS) SearchSecurities(ctx context.Context, market, q string, limit int) ([]ds.Security, error) {
	close(f.searching)
	select {
	case <-f.quoting:
		return f.webFakeUS.SearchSecurities(ctx, market, q, limit)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (f parallelWebUS) Quotes(ctx context.Context, market string, symbols []string) (ds.QuoteSnapshot, error) {
	close(f.quoting)
	select {
	case <-f.searching:
		return f.webFakeUS.Quotes(ctx, market, symbols)
	case <-ctx.Done():
		return ds.QuoteSnapshot{}, ctx.Err()
	}
}

func TestUSSecurityParallel(t *testing.T) {
	_, h, st := newTestServerWithStore(t)
	cookies := testAdminCookies(t, h)
	f := parallelWebUS{searching: make(chan struct{}), quoting: make(chan struct{})}
	ds.UpsertMarket(f.Name(), func(ds.Env) (ds.MarketSource, error) { return f, nil })
	t.Cleanup(func() { ds.UnregisterMarket(f.Name()) })
	if err := st.WatchStock(t.Context(), store.SecUS, "BABA", time.Now()); err != nil {
		t.Fatal(err)
	}
	w := do(h, http.MethodGet, "/api/securities/us/BABA", "", cookies, "")
	body := usDecode(t, w.Body.String())
	sec, _ := body["security"].(map[string]any)
	quote, _ := body["quote"].(map[string]any)
	if w.Code != http.StatusOK || sec["name"] != "阿里巴巴" || body["watched"] != true || quote["price"] != 202.0 {
		t.Fatalf("missing concurrent result: %s", w.Body)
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

// webSplitDayUS 模拟除权当天盘中：本地日线只到前一天（拆股前的价格），报价已是拆股后的价格，昨收按拆股调整过。
// confirm 表示插件的 corporate.actions 能否按“从本地最后一根起”查到当天的拆股（日线同步那次的远期回看里查不到）。
type webSplitDayUS struct {
	webFakeUS
	confirm     bool
	mu          sync.Mutex
	actionCalls int
}

func (*webSplitDayUS) Name() string { return "fake-us-split" }

func (*webSplitDayUS) Quotes(_ context.Context, _ string, symbols []string) (ds.QuoteSnapshot, error) {
	ts := time.Date(2026, 12, 17, 15, 0, 0, 0, time.UTC).UnixMilli() // 美东 12-17 10:00 盘中
	var items []ds.Quote
	for _, s := range symbols {
		items = append(items, ds.Quote{Symbol: s, Price: 121.5, PrevClose: 120.89, Open: 120.5, High: 122, Low: 120.1, TS: ts, Session: "regular"})
	}
	return ds.QuoteSnapshot{PollHintSec: 15, Items: items}, nil
}

func (*webSplitDayUS) DailyBars(context.Context, string, string, string, string, string) ([]ds.MarketDailyBar, error) {
	return []ds.MarketDailyBar{
		{Date: "2026-12-15", Open: 1180, High: 1200, Low: 1175, Close: 1195, Volume: 100},
		{Date: "2026-12-16", Open: 1200, High: 1220, Low: 1190, Close: 1208.9, Volume: 100},
	}, nil
}

func (f *webSplitDayUS) Actions(_ context.Context, _, _, from string) ([]ds.CorporateAction, error) {
	f.mu.Lock()
	f.actionCalls++
	f.mu.Unlock()
	if f.confirm && from >= "2026-12-16" {
		return []ds.CorporateAction{{ExDate: "2026-12-17", Split: 10}}, nil
	}
	return nil, nil
}

func usDaily(t *testing.T, h http.Handler, cookies []*http.Cookie) usDailyView {
	t.Helper()
	w := do(h, http.MethodGet, "/api/securities/us/NVDA/daily", "", cookies, "")
	var v usDailyView
	if err := json.Unmarshal(w.Body.Bytes(), &v); w.Code != http.StatusOK || err != nil {
		t.Fatalf("daily: %d %s", w.Code, w.Body)
	}
	return v
}

// 除权当天盘中、插件还没给出拆股：历史按报价昨收推算的比例前复权，最后一根与昨收对齐，盘中价接上去不出现假暴跌。
// 同一天 10 分钟内只向插件确认一次。
func TestUSDailySplitDayEstimated(t *testing.T) {
	_, h, _ := newTestServerWithStore(t)
	cookies := testAdminCookies(t, h)
	f := &webSplitDayUS{}
	ds.UpsertMarket(f.Name(), func(ds.Env) (ds.MarketSource, error) { return f, nil })
	t.Cleanup(func() { ds.UnregisterMarket(f.Name()) })
	v := usDaily(t, h, cookies)
	if len(v.Dates) != 2 || !usNear(v.Close[1], 120.89) || !usNear(v.Close[0], 1195*120.89/1208.9) || v.Volume[1] < 999 {
		t.Fatalf("历史应对齐到当天的拆股：%+v", v)
	}
	if len(v.Splits) != 1 || !v.Splits[0].Estimated || v.Splits[0].Date != "2026-12-17" || math.Abs(v.Splits[0].Ratio-10) > 0.001 || !strings.Contains(v.Note, "推算") {
		t.Fatalf("splits=%+v note=%q", v.Splits, v.Note)
	}
	// 盘中价 121.5 接在对齐后的昨收 120.89 后面，涨跌只有 +0.5%，不是 −90%
	if chg := 121.5/v.Close[1] - 1; chg < 0 || chg > 0.01 {
		t.Fatalf("盘中最后一根与历史不同口径：%.4f", chg)
	}
	usDaily(t, h, cookies)
	f.mu.Lock()
	calls := f.actionCalls
	f.mu.Unlock()
	if calls != 2 { // 一次是按需补日线，一次是确认当天拆股；第二次打开不再问插件
		t.Fatalf("向插件确认拆股应克制：%d 次", calls)
	}
}

// 插件已经能查到当天的拆股：用插件的比例并落库；之后（含收盘同步后）读出的口径与盘中相同，前后不出现假跳空。
func TestUSDailySplitDayConfirmedByPlugin(t *testing.T) {
	_, h, st := newTestServerWithStore(t)
	cookies := testAdminCookies(t, h)
	f := &webSplitDayUS{confirm: true}
	ds.UpsertMarket(f.Name(), func(ds.Env) (ds.MarketSource, error) { return f, nil })
	t.Cleanup(func() { ds.UnregisterMarket(f.Name()) })
	first := usDaily(t, h, cookies)
	if len(first.Splits) != 1 || first.Splits[0].Estimated || first.Splits[0].Ratio != 10 || !usNear(first.Close[1], 120.89) {
		t.Fatalf("应用插件给的拆股：%+v", first)
	}
	if acts, _ := st.IntlActions(t.Context(), "US", "NVDA"); len(acts) != 1 || acts[0].ExDate != "2026-12-17" || acts[0].SplitRatio != 10 {
		t.Fatalf("插件给的拆股应落库：%+v", acts)
	}
	second := usDaily(t, h, cookies)
	if !slices.Equal(first.Close, second.Close) || len(second.Splits) != 1 || second.Splits[0].Estimated {
		t.Fatalf("落库后口径应与盘中一致：%+v vs %+v", first.Close, second.Close)
	}
}

func TestPendingSplitRatio(t *testing.T) {
	q := func(date string, prev float64) job.USQuote { return job.USQuote{Date: date, PrevClose: prev} }
	cases := []struct {
		name      string
		lastDate  string
		lastClose float64
		q         job.USQuote
		prevOpen  string
		want      float64
	}{
		{"一拆十", "2026-12-16", 1208.9, q("2026-12-17", 120.89), "2026-12-16", 10},
		{"十合一", "2026-12-16", 0.5, q("2026-12-17", 5), "2026-12-16", 0.1},
		{"五拆四", "2026-12-16", 125, q("2026-12-17", 100), "2026-12-16", 1.25},
		{"正常交易日", "2026-12-16", 100, q("2026-12-17", 100.3), "2026-12-16", 0},
		{"本地落后好几天", "2026-12-10", 120, q("2026-12-17", 100), "2026-12-16", 0},
		{"收盘同步后同一天", "2026-12-17", 121, q("2026-12-17", 120.89), "2026-12-16", 0},
		{"没有昨收", "2026-12-16", 100, q("2026-12-17", 0), "2026-12-16", 0},
	}
	for _, c := range cases {
		r, ok := pendingSplitRatio(c.lastDate, c.lastClose, c.q, func() string { return c.prevOpen })
		if ok != (c.want != 0) || (ok && math.Abs(r-c.want) > 1e-9) {
			t.Errorf("%s：r=%v ok=%v，想要 %v", c.name, r, ok, c.want)
		}
	}
	if splitText(10) != "1 拆 10" || splitText(0.1) != "10 合 1" || splitText(1.25) != "1 拆 1.25" {
		t.Fatalf("splitText: %s / %s", splitText(10), splitText(0.1))
	}
}

func usNear(a, b float64) bool { return math.Abs(a-b) < 1e-6 }

func TestOvernightMatchesFullHistoryWithSplit(t *testing.T) {
	srv, _, st := newTestServerWithStore(t)
	ctx := t.Context()
	bars := []store.IntlBar{
		{Date: "2026-12-10", Close: 80}, {Date: "2026-12-11", Close: 100},
		{Date: "2026-12-14", Close: 51}, {Date: "2026-12-15", Close: 53},
	}
	if _, err := st.UpsertIntlBars(ctx, job.USMarketID, "AAA", "fixture", bars); err != nil {
		t.Fatal(err)
	}
	actions := []store.IntlAction{{ExDate: "2026-12-14", SplitRatio: 2}}
	if _, err := st.UpsertIntlActions(ctx, job.USMarketID, "AAA", "fixture", actions); err != nil {
		t.Fatal(err)
	}
	date := "2026-12-14"
	full, err := st.IntlBars(ctx, job.USMarketID, "AAA", "", date)
	if err != nil || len(full) != 3 {
		t.Fatalf("full=%+v err=%v", full, err)
	}
	adj, _ := adjustSplits(full[len(full)-2:], actions)
	got, ok := srv.usOvernightItem(ctx, "AAA", date, map[string]job.USQuote{"AAA": {Date: "2026-12-15", Price: 53, PrevClose: 51}})
	want := usOvernightItem{Code: "AAA", Date: date, Close: 51, PrevClose: adj[0].Close, Pct: (51/adj[0].Close - 1) * 100}
	if !ok || got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	for _, missing := range []string{"2026-12-10", "2026-12-13"} {
		if _, ok := srv.usOvernightItem(ctx, "AAA", missing, nil); ok {
			t.Fatalf("no valid pair for %s", missing)
		}
	}
}
