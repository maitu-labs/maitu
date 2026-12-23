package web

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/store"
)

// openUS 是能声明能力、能答季度财务的假美股插件（v8 G7）。
type openUS struct {
	fakeCapUS
	mu    *sync.Mutex
	calls *[]string
	rows  func(symbol string) ([]ds.MarketFinancial, error)
}

func (f openUS) Financials(_ context.Context, _, symbol string, _ int) ([]ds.MarketFinancial, error) {
	f.mu.Lock()
	*f.calls = append(*f.calls, symbol)
	f.mu.Unlock()
	return f.rows(symbol)
}

func (f openUS) asked() int { f.mu.Lock(); defer f.mu.Unlock(); return len(*f.calls) }

func mountOpenUS(t *testing.T, rows func(string) ([]ds.MarketFinancial, error), caps ...string) openUS {
	t.Helper()
	f := openUS{fakeCapUS: fakeCapUS{caps: caps}, mu: &sync.Mutex{}, calls: &[]string{}, rows: rows}
	ds.UpsertMarket(f.Name(), func(ds.Env) (ds.MarketSource, error) { return f, nil })
	t.Cleanup(func() { ds.UnregisterMarket(f.Name()) })
	return f
}

func twoQuarters(cur string) []ds.MarketFinancial {
	return []ds.MarketFinancial{
		{PeriodEnd: "2026-09-30", PeriodType: ds.PeriodQuarter, Revenue: fin(2e11), Currency: cur, Source: "fake"},
		{PeriodEnd: "2026-06-30", PeriodType: ds.PeriodQuarter, Revenue: fin(1.9e11), Currency: cur, Source: "fake"},
	}
}

var v8USCaps = []string{ds.MarketCapEvents, ds.MarketCapEstimates, ds.MarketCapNews, ds.MarketCapFinancials}

// P2-2：打开不在自选里的个股——第一次就有“财务”（正在取），不带 ensure 不打插件；带 ensure 后在后台取一次，取到后就有季度表；
// 指数、ETF 和没有对应能力的插件不取、不出现。
func TestUSFinancialsOnOpen(t *testing.T) {
	_, h, st := newTestServerWithStore(t)
	cookies, ctx := testAdminCookies(t, h), t.Context()
	seedUSSecurities(t, st)
	get := func(path string) usFinancialsResp {
		t.Helper()
		return decodeUSFin(t, do(h, http.MethodGet, "/api/securities/us/"+path, "", cookies, "").Body.Bytes())
	}
	old := mountOpenUS(t, func(string) ([]ds.MarketFinancial, error) { return twoQuarters("USD"), nil }, ds.MarketCapQuotes)
	if r := get("MSFT/financials?ensure=1"); r.Available || r.Pending || r.NeedsFetch || old.asked() != 0 {
		t.Fatalf("插件 0.1.1：什么都没有，也不取：%+v", r)
	}
	f := mountOpenUS(t, func(string) ([]ds.MarketFinancial, error) { return twoQuarters("USD"), nil }, v8USCaps...)
	if err := st.SetIntlFetchState(ctx, "US", "MSFT", store.IntlDatasetEstimates, store.IntlFetchNone, "", "", time.Now()); err != nil {
		t.Fatal(err)
	}
	if r := get("MSFT/financials"); !r.Available || !r.Pending || !r.NeedsFetch || len(r.Quarters) != 0 || f.asked() != 0 {
		t.Fatalf("第一次打开就应有“财务”，写正在取，还没打插件：%+v", r)
	}
	get("MSFT/financials?ensure=1")
	get("MSFT/financials?ensure=1")
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) && len(get("MSFT/financials").Quarters) == 0 {
		time.Sleep(20 * time.Millisecond)
	}
	if r := get("MSFT/financials?ensure=1"); len(r.Quarters) != 2 || r.Pending || r.NeedsFetch || f.asked() != 1 {
		t.Fatalf("取到后有季度表，7 天内不再取（取了 %d 次）：%+v", f.asked(), r)
	}
	if r := get("QQQ/financials?ensure=1"); r.Available || r.Pending || r.NeedsFetch || f.asked() != 1 {
		t.Fatalf("ETF：%+v", r)
	}
}

// P2-4：插件回滚到 0.1.1 后，库里以前取到的财报日、一致预期、季度财务都写明是上次取到的；从没取到过的什么都不出现；不触发补取。
func TestUSOldDataAfterPluginRollback(t *testing.T) {
	srv, h, st := newTestServerWithStore(t)
	srv.now = func() time.Time { return earnNow }
	cookies, ctx := testAdminCookies(t, h), t.Context()
	seedUSSecurities(t, st)
	f := mountOpenUS(t, func(string) ([]ds.MarketFinancial, error) { return nil, nil }, ds.MarketCapQuotes)
	at := time.Date(2027, 1, 20, 10, 0, 0, 0, time.UTC)
	yes := true
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(st.WatchStock(ctx, store.SecUS, "AAPL", at))
	check(st.WatchStock(ctx, store.SecUS, "MSFT", at))
	_, err := st.ReplaceIntlEarnings(ctx, "US", "AAPL", "2027-01-20", []ds.MarketEvent{{Symbol: "AAPL", Type: "earnings", Date: "2027-01-28", Timing: "amc", Estimated: &yes, Source: "yahoo"}}, at)
	check(err)
	check(st.UpsertIntlEstimate(ctx, "US", ds.MarketEstimate{Symbol: "AAPL", EpsEstimate: fin(2.35), Currency: "USD", Source: "yahoo"}, at))
	check(st.ReplaceIntlFinancials(ctx, "US", "AAPL", twoQuarters("USD"), at))
	for _, sym := range []string{"AAPL", "MSFT"} { // MSFT：以前一直没取到
		status := map[string]string{"AAPL": store.IntlFetchOK, "MSFT": store.IntlFetchFailed}[sym]
		for _, dataset := range []string{store.IntlDatasetEvents, store.IntlDatasetEstimates, store.IntlFinancialsDataset} {
			check(st.SetIntlFetchState(ctx, "US", sym, dataset, status, "x", "", at))
		}
	}

	view := func(sym string) map[string]any {
		return usDecode(t, do(h, http.MethodGet, "/api/us/earnings/"+sym, "", cookies, "").Body.String())
	}
	v := view("AAPL")
	if v["badge"] != "财报日不再更新 · 上次取到 01-28（预估）" || v["status"] != "unsupported" || v["failed"] != true || v["ensuring"] != nil ||
		v["tip"] != "当前的美股插件不提供财报日，升级后恢复更新 · 上次取到：2027-01-28（预估，Yahoo，01-20 取）" ||
		!strings.HasSuffix(v["riskNote"].(string), "（插件不再更新财报日，这是上次取到的日期。）") {
		t.Fatalf("报价头与风险提示：%v", v)
	}
	// 回滚之前正好在失败：仍按“不再更新”写，不写“暂时取不到”；14 天以外的不出现
	check(st.SetIntlFetchState(ctx, "US", "AAPL", store.IntlDatasetEvents, store.IntlFetchFailed, "插件的上游暂时不可用", "", at))
	if v := view("AAPL"); v["badge"] != "财报日不再更新 · 上次取到 01-28（预估）" || v["status"] != "unsupported" {
		t.Fatalf("失败状态下回滚：%v", v)
	}
	srv.now = func() time.Time { return earnNow.AddDate(0, 0, -20) }
	if v := view("AAPL"); v["badge"] != nil || v["next"] == nil {
		t.Fatalf("离得远的不做常驻提示：%v", v)
	}
	srv.now = func() time.Time { return earnNow }
	if v := view("MSFT"); v["badge"] != nil || v["riskNote"] != nil || v["failed"] != nil || v["ensuring"] != nil {
		t.Fatalf("从没取到过的不出现：%v", v)
	}
	r := decodeUSFin(t, do(h, http.MethodGet, "/api/securities/us/AAPL/financials?ensure=1", "", cookies, "").Body.Bytes())
	if !r.Available || r.Pending || r.NeedsFetch || len(r.Quarters) != 2 || r.State == nil || r.State.Status != "unsupported" ||
		r.EstimateState == nil || r.EstimateState.Kind != "unsupported" || r.EstimateState.LastOK == "" {
		t.Fatalf("财务页签：%+v", r)
	}
	if r := decodeUSFin(t, do(h, http.MethodGet, "/api/securities/us/MSFT/financials", "", cookies, "").Body.Bytes()); r.Available || r.EstimateState != nil || r.State != nil {
		t.Fatalf("没有旧数据的不出现：%+v", r)
	}
	var titles []string
	for _, it := range usDecode(t, do(h, http.MethodGet, "/api/calendar/events", "", cookies, "").Body.String())["items"].([]any) {
		if m := it.(map[string]any); m["kind"] == "us" {
			titles = append(titles, m["title"].(string))
		}
	}
	if len(titles) != 1 || titles[0] != "财报 · 美东 01-28 盘后（北京 01-29 清晨） · 预估 · 上次取到（插件不再更新）" {
		t.Fatalf("事件日历：%v", titles)
	}
	rows := listAt("us")(getJSON(t, h, cookies, "/api/home/global").(map[string]any))
	if len(rows) != 1 || globalTexts(rows[0]) != "美东 01-28 盘后财报 · 预估（上次取到）" {
		t.Fatalf("首页：%v", rows)
	}
	// 资讯：回滚前几分钟刚取过、还在内存缓存里，也不再出现
	srv.usNewsCache().put("AAPL", usNewsResp{Code: "AAPL", Available: true, Items: []usNewsItem{{ID: "1", Title: "苹果"}}}, earnNow, time.Hour)
	if r := decodeUSNews(t, do(h, http.MethodGet, "/api/securities/us/AAPL/news", "", cookies, "").Body.Bytes()); r.Available || len(r.Items) != 0 {
		t.Fatalf("资讯：%+v", r)
	}
	if f.asked() != 0 || job.SharedUSFinancials(st, srv.us) == nil {
		t.Fatalf("不应再问插件：%d 次", f.asked())
	}
}
