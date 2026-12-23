package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/plugin/ext"
	"market-thermometer/internal/store"
)

// webResearchUS 是带 news.list、financials.quarterly 的假美股插件（v8 G1 0.2 的形状）。
type webResearchUS struct {
	webFakeUS
	name string
	mu   *sync.Mutex
	news map[string]func() (ds.MarketNews, error)
	fin  map[string]func() ([]ds.MarketFinancial, error)
	log  *[]string
}

func (f webResearchUS) Name() string { return f.name }

func (f webResearchUS) record(s string) {
	f.mu.Lock()
	*f.log = append(*f.log, s)
	f.mu.Unlock()
}

func (f webResearchUS) calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), *f.log...)
}

func (f webResearchUS) News(_ context.Context, _, symbol string, limit int) (ds.MarketNews, error) {
	f.record("news:" + symbol)
	if limit != usNewsLimit {
		return ds.MarketNews{}, errors.New("limit 应为 30")
	}
	if r := f.news[symbol]; r != nil {
		return r()
	}
	return ds.MarketNews{}, nil
}

func (f webResearchUS) Financials(_ context.Context, _, symbol string, _ int) ([]ds.MarketFinancial, error) {
	f.record("fin:" + symbol)
	if r := f.fin[symbol]; r != nil {
		return r()
	}
	return nil, nil
}

func mountResearchUS(t *testing.T) webResearchUS {
	t.Helper()
	f := webResearchUS{name: "fake-us-research", mu: &sync.Mutex{}, log: &[]string{},
		news: map[string]func() (ds.MarketNews, error){}, fin: map[string]func() ([]ds.MarketFinancial, error){}}
	ds.UpsertMarket(f.Name(), func(ds.Env) (ds.MarketSource, error) { return f, nil })
	t.Cleanup(func() { ds.UnregisterMarket(f.Name()) })
	return f
}

func seedUSSecurities(t *testing.T, st *store.Store) {
	t.Helper()
	if _, err := st.UpsertIntlSecurities(t.Context(), []store.IntlSecurity{
		{Market: "US", Symbol: "AAPL", Exchange: "NASDAQ", NameCN: "苹果", NameEN: "Apple Inc.", Type: "stock", Currency: "USD", Lot: 1},
		{Market: "US", Symbol: "BABA", Exchange: "NYSE", NameCN: "阿里巴巴", NameEN: "Alibaba Group Holding Limited", Type: "adr", Currency: "USD", Lot: 1},
		{Market: "US", Symbol: "ACU", Exchange: "NYSE American", NameCN: "Acme United Corporation.", NameEN: "Acme United Corporation.", Type: "stock", Currency: "USD", Lot: 1},
		{Market: "US", Symbol: "QQQ", Exchange: "NASDAQ", NameCN: "纳指100ETF-Invesco", Type: "etf", Currency: "USD", Lot: 1},
		{Market: "US", Symbol: "SPX", Exchange: "INDEX", NameCN: "标普500", Type: "index", Currency: "USD", Lot: 1},
	}, time.Now()); err != nil {
		t.Fatal(err)
	}
}

func decodeUSNews(t *testing.T, body []byte) usNewsResp {
	t.Helper()
	var r usNewsResp
	if err := json.Unmarshal(body, &r); err != nil {
		t.Fatalf("bad json %s: %v", body, err)
	}
	return r
}

// Y7：AAPL 过滤后每条标题含“苹果”或 AAPL，10 分钟内存缓存；ACU（没有中文名）、ETF、指数不请求插件；
// 插件 -32003 时给 retryAfterSec 且不缓存；插件不提供资讯（0.1.1）时整块不出现；资讯不写 news 表。
func TestUSNewsEndpoint(t *testing.T) {
	srv, h, st := newTestServerWithStore(t)
	cookies := testAdminCookies(t, h)
	clock := time.Date(2026, 12, 22, 9, 0, 0, 0, ds.Shanghai)
	srv.now = func() time.Time { return clock }

	// 没装插件：不出现
	if r := decodeUSNews(t, do(h, http.MethodGet, "/api/securities/us/AAPL/news", "", cookies, "").Body.Bytes()); r.Available || len(r.Items) != 0 {
		t.Fatalf("没装插件时：%+v", r)
	}
	f := mountResearchUS(t)
	seedUSSecurities(t, st)
	aapl := loadUSNewsSample(t, "AAPL")
	f.news["AAPL"] = func() (ds.MarketNews, error) { return aapl, nil }
	f.news["ACU"] = func() (ds.MarketNews, error) { return loadUSNewsSample(t, "ACU"), nil }
	before, _ := st.News(t.Context(), store.NewsQuery{Limit: 500})

	w := do(h, http.MethodGet, "/api/securities/us/aapl/news", "", cookies, "")
	r := decodeUSNews(t, w.Body.Bytes())
	if w.Code != http.StatusOK || !r.Available || len(r.Items) != 14 || r.Dropped != 6 || r.Name != "苹果" || r.Source != "tencent" || r.FetchedAt != clock.UnixMilli() {
		t.Fatalf("AAPL：%d %+v", w.Code, r)
	}
	if !r.Items[0].Lead || r.Items[0].URL == "" {
		t.Fatalf("第一条应是以“苹果”开头的：%+v", r.Items[0])
	}
	// 缓存 10 分钟：9 分钟后不再问插件，10 分钟后再问
	clock = clock.Add(9 * time.Minute)
	do(h, http.MethodGet, "/api/securities/us/AAPL/news", "", cookies, "")
	if n := countCalls(f.calls(), "news:AAPL"); n != 1 {
		t.Fatalf("10 分钟内应只问插件 1 次，问了 %d 次", n)
	}
	clock = clock.Add(time.Minute)
	do(h, http.MethodGet, "/api/securities/us/AAPL/news", "", cookies, "")
	if n := countCalls(f.calls(), "news:AAPL"); n != 2 {
		t.Fatalf("过了 10 分钟应再问，问了 %d 次", n)
	}
	// 没有中文名、ETF、指数：不请求插件，不出现
	for _, c := range []string{"ACU", "QQQ", "SPX", "MSFT"} {
		if r := decodeUSNews(t, do(h, http.MethodGet, "/api/securities/us/"+c+"/news", "", cookies, "").Body.Bytes()); r.Available || len(r.Items) != 0 {
			t.Fatalf("%s 不应有资讯：%+v", c, r)
		}
		if countCalls(f.calls(), "news:"+c) != 0 {
			t.Fatalf("%s 不应请求插件", c)
		}
	}
	// -32003：给 retryAfterSec，不缓存
	f.news["BABA"] = func() (ds.MarketNews, error) { return ds.MarketNews{}, ext.ErrUpstreamDown }
	r = decodeUSNews(t, do(h, http.MethodGet, "/api/securities/us/BABA/news", "", cookies, "").Body.Bytes())
	if r.Available || r.RetryAfterSec != usNewsRetryAfter {
		t.Fatalf("-32003 时：%+v", r)
	}
	f.news["BABA"] = func() (ds.MarketNews, error) { return loadUSNewsSample(t, "BABA"), nil }
	r = decodeUSNews(t, do(h, http.MethodGet, "/api/securities/us/BABA/news", "", cookies, "").Body.Bytes())
	if !r.Available || len(r.Items) != 2 || r.RetryAfterSec != 0 {
		t.Fatalf("BABA 再问一次应有结果：%+v", r)
	}
	// 资讯不写 news 表（不进分级、推送、铃铛、“与我相关”）
	after, _ := st.News(t.Context(), store.NewsQuery{Limit: 500})
	if len(after) != len(before) {
		t.Fatalf("news 表从 %d 条变成 %d 条", len(before), len(after))
	}
}

// 插件还是 0.1.1（没有 news 能力）：整块不出现，不报错；升级后不用等缓存过期。
func TestUSNewsPluginWithoutCapability(t *testing.T) {
	_, h, st := newTestServerWithStore(t)
	cookies := testAdminCookies(t, h)
	f := mountResearchUS(t)
	seedUSSecurities(t, st)
	f.news["AAPL"] = func() (ds.MarketNews, error) { return ds.MarketNews{}, ds.ErrNotSupported }
	w := do(h, http.MethodGet, "/api/securities/us/AAPL/news", "", cookies, "")
	if r := decodeUSNews(t, w.Body.Bytes()); w.Code != http.StatusOK || r.Available || r.RetryAfterSec != 0 {
		t.Fatalf("0.1.1 插件：%d %+v", w.Code, r)
	}
	// 升级到 0.2 后马上就能取（“不支持”不缓存）
	f.news["AAPL"] = func() (ds.MarketNews, error) { return loadUSNewsSample(t, "AAPL"), nil }
	if r := decodeUSNews(t, do(h, http.MethodGet, "/api/securities/us/AAPL/news", "", cookies, "").Body.Bytes()); !r.Available || len(r.Items) != 14 {
		t.Fatalf("插件升级后应马上有资讯：%+v", r)
	}
}

func countCalls(calls []string, want string) int {
	n := 0
	for _, c := range calls {
		if c == want {
			n++
		}
	}
	return n
}

func fin(v float64) *float64 { return &v }

func decodeUSFin(t *testing.T, body []byte) usFinancialsResp {
	t.Helper()
	var r usFinancialsResp
	if err := json.Unmarshal(body, &r); err != nil {
		t.Fatalf("bad json %s: %v", body, err)
	}
	return r
}

// Y6：财务表只列单季（AAPL 2026-09-26 那期营收是 1144.77 亿，不是全年 4788.34 亿）；BABA 按返回的币种；
// 单季不到 2 期或没有数据时不出现；取失败时保留上一次的数据并带状态；页面请求不打上游。
func TestUSFinancialsEndpoint(t *testing.T) {
	_, h, st := newTestServerWithStore(t)
	cookies := testAdminCookies(t, h)
	if r := decodeUSFin(t, do(h, http.MethodGet, "/api/securities/us/AAPL/financials", "", cookies, "").Body.Bytes()); r.Available {
		t.Fatalf("没装插件时：%+v", r)
	}
	f := mountResearchUS(t)
	seedUSSecurities(t, st)
	ctx := t.Context()
	at := time.Date(2026, 12, 21, 13, 0, 0, 0, time.UTC)
	if err := st.ReplaceIntlFinancials(ctx, "US", "AAPL", []ds.MarketFinancial{
		{PeriodEnd: "2026-09-26", PeriodType: ds.PeriodQuarter, Revenue: fin(114477000000), RevenueYoY: fin(7.9), EPS: fin(1.85), Currency: "USD", Source: "eastmoney"},
		{PeriodEnd: "2026-09-26", PeriodType: ds.PeriodFY, Revenue: fin(478834000000), Currency: "USD", Source: "eastmoney"},
		{PeriodEnd: "2026-06-27", PeriodType: ds.PeriodQuarter, Revenue: fin(94036000000), Currency: "USD", Source: "eastmoney"},
	}, at); err != nil {
		t.Fatal(err)
	}
	if err := st.ReplaceIntlFinancials(ctx, "US", "BABA", []ds.MarketFinancial{
		{PeriodEnd: "2026-09-30", PeriodType: ds.PeriodQuarter, Revenue: fin(271519000000), Currency: "CNY", Source: "eastmoney"},
		{PeriodEnd: "2026-06-30", PeriodType: ds.PeriodQuarter, Revenue: fin(247652000000), Currency: "CNY", Source: "eastmoney"},
	}, at); err != nil {
		t.Fatal(err)
	}
	if err := st.ReplaceIntlFinancials(ctx, "US", "ACU", []ds.MarketFinancial{
		{PeriodEnd: "2026-09-30", PeriodType: ds.PeriodQuarter, Revenue: fin(48000000), Currency: "USD", Source: "eastmoney"},
	}, at); err != nil {
		t.Fatal(err)
	}
	r := decodeUSFin(t, do(h, http.MethodGet, "/api/securities/us/AAPL/financials", "", cookies, "").Body.Bytes())
	if !r.Available || len(r.Quarters) != 2 || *r.Quarters[0].Revenue != 114477000000 || r.Quarters[0].PeriodEnd != "2026-09-26" ||
		r.Currency != "USD" || r.Source != "eastmoney" || r.FetchedAt != "2026-12-21T13:00:00Z" || r.State != nil || r.Estimate != nil {
		t.Fatalf("AAPL：%+v", r)
	}
	if r.Quarters[0].NetIncome != nil || r.Quarters[1].EPS != nil {
		t.Fatal("缺的字段应为 null，不是 0")
	}
	r = decodeUSFin(t, do(h, http.MethodGet, "/api/securities/us/BABA/financials", "", cookies, "").Body.Bytes())
	if !r.Available || r.Currency != "CNY" || r.Quarters[0].Currency != "CNY" {
		t.Fatalf("BABA 应按返回的币种：%+v", r)
	}
	for _, c := range []string{"ACU", "MSFT"} { // 都查过、确认没有（没查过的另见 TestUSFinancialsOnOpen）
		for _, dataset := range []string{store.IntlFinancialsDataset, store.IntlDatasetEstimates} {
			if err := st.SetIntlFetchState(ctx, "US", c, dataset, store.IntlFetchNone, "", "", time.Now()); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, c := range []string{"ACU", "QQQ", "MSFT"} { // 单季只有 1 期 / 没有数据：不出现
		if r := decodeUSFin(t, do(h, http.MethodGet, "/api/securities/us/"+c+"/financials", "", cookies, "").Body.Bytes()); r.Available || len(r.Quarters) != 0 {
			t.Fatalf("%s 不应出现财务：%+v", c, r)
		}
	}
	// 最近一次取失败：照常给上一次的数据，并带状态（页面写原因和取数日期）
	if err := st.SetIntlFetchState(ctx, "US", "AAPL", store.IntlFinancialsDataset, store.IntlFetchFailed, "东财 F10 暂时不可用", "", at.Add(7*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	r = decodeUSFin(t, do(h, http.MethodGet, "/api/securities/us/AAPL/financials", "", cookies, "").Body.Bytes())
	if !r.Available || len(r.Quarters) != 2 || r.State == nil || r.State.Status != "failed" || r.State.Reason != "东财 F10 暂时不可用" {
		t.Fatalf("失败时：%+v", r)
	}
	if calls := f.calls(); len(calls) != 0 {
		t.Fatalf("财务接口只读库，不应请求插件：%v", calls)
	}
}

// 新加美股自选时后台补取一次季度财务。
func TestUSWatchAddFetchesFinancials(t *testing.T) {
	_, h, st := newTestServerWithStore(t)
	cookies := testAdminCookies(t, h)
	f := mountResearchUS(t)
	seedUSSecurities(t, st)
	f.fin["AAPL"] = func() ([]ds.MarketFinancial, error) {
		return []ds.MarketFinancial{
			{PeriodEnd: "2026-09-26", PeriodType: ds.PeriodQuarter, Revenue: fin(114477000000), Currency: "USD", Source: "eastmoney"},
			{PeriodEnd: "2026-06-27", PeriodType: ds.PeriodQuarter, Revenue: fin(94036000000), Currency: "USD", Source: "eastmoney"},
		}, nil
	}
	if w := do(h, http.MethodPost, "/api/us/watch", `{"code":"AAPL"}`, cookies, "http://mt.local"); w.Code != http.StatusOK {
		t.Fatalf("add: %d %s", w.Code, w.Body)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if rows, _ := st.IntlFinancials(t.Context(), "US", "AAPL"); len(rows) == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("加自选后 5 秒内应补取到季度财务；插件调用：%v", f.calls())
		}
		time.Sleep(20 * time.Millisecond)
	}
	if r := decodeUSFin(t, do(h, http.MethodGet, "/api/securities/us/AAPL/financials", "", cookies, "").Body.Bytes()); !r.Available || len(r.Quarters) != 2 {
		t.Fatalf("补取后：%+v", r)
	}
}

// Fable 必须改 1：“财务”页签第一行读 G3a 的 intl_estimate。有一致预期时即使没有季度数据也出现（BABA：预期 CNY、目标价 USD）；
// 一致预期里一样能显示的都没有（ETF 的空记录）时不算有，页签不因它出现。
func TestUSFinancialsEstimateFromG3a(t *testing.T) {
	_, h, st := newTestServerWithStore(t)
	cookies := testAdminCookies(t, h)
	mountResearchUS(t)
	seedUSSecurities(t, st)
	ctx := t.Context()
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	if err := st.UpsertIntlEstimate(ctx, "US", ds.MarketEstimate{Symbol: "BABA", Period: "2026-12-31", EpsEstimate: fin(15.01), RevenueEstimate: fin(280000000000),
		Currency: "CNY", Ratings: &ds.MarketRatings{StrongBuy: 8, Buy: 29, Hold: 2, StrongSell: 1}, TargetMean: fin(190), TargetCurrency: "USD",
		AsOf: "2026-12-22T09:00:00Z", Source: "yahoo"}, now); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertIntlEstimate(ctx, "US", ds.MarketEstimate{Symbol: "QQQ", Source: "yahoo"}, now); err != nil {
		t.Fatal(err)
	}
	r := decodeUSFin(t, do(h, http.MethodGet, "/api/securities/us/BABA/financials", "", cookies, "").Body.Bytes())
	e := r.Estimate
	if !r.Available || e == nil || *e.EPS != 15.01 || e.Currency != "CNY" || e.TargetCurrency != "USD" || e.Ratings == nil || e.Ratings.Buy != 29 ||
		e.AsOf != "2026-12-22T09:00:00Z" || e.Source != "yahoo" || len(r.Quarters) != 0 {
		t.Fatalf("BABA 一致预期：%+v estimate=%+v", r, e)
	}
	if r := decodeUSFin(t, do(h, http.MethodGet, "/api/securities/us/QQQ/financials", "", cookies, "").Body.Bytes()); r.Available || r.Estimate != nil {
		t.Fatalf("全空的一致预期不应让页签出现：%+v", r)
	}
	// 有季度数据也有一致预期：两样都给
	if err := st.ReplaceIntlFinancials(ctx, "US", "BABA", []ds.MarketFinancial{
		{PeriodEnd: "2026-09-30", PeriodType: ds.PeriodQuarter, Revenue: fin(271519000000), Currency: "CNY", Source: "eastmoney"},
		{PeriodEnd: "2026-06-30", PeriodType: ds.PeriodQuarter, Revenue: fin(268953000000), Currency: "CNY", Source: "eastmoney"},
	}, now); err != nil {
		t.Fatal(err)
	}
	if r := decodeUSFin(t, do(h, http.MethodGet, "/api/securities/us/BABA/financials", "", cookies, "").Body.Bytes()); r.Estimate == nil || len(r.Quarters) != 2 || r.Currency != "CNY" {
		t.Fatalf("两样都有时：%+v", r)
	}
}

// v8-G3b 跟进：EPS 口径。一致预期（Yahoo）是每份 ADS、经调整；季度表（东财）是每股普通股、GAAP。
//   - 清单类型是 adr（BABA）：季度表不列 EPS（epsHidden=adr），一致预期标“每份 ADS”；
//   - 财报币种不是 USD、类型不是 adr（TSM 报 TWD）：季度表不列 EPS（epsHidden=currency），不断言是 ADS；
//   - 美国公司（AAPL）：EPS 照常列出。
func TestUSFinancialsEPSBasis(t *testing.T) {
	_, h, st := newTestServerWithStore(t)
	cookies := testAdminCookies(t, h)
	mountResearchUS(t)
	seedUSSecurities(t, st)
	ctx := t.Context()
	if _, err := st.UpsertIntlSecurities(ctx, []store.IntlSecurity{{Market: "US", Symbol: "TSM", Exchange: "NYSE", NameCN: "台积电", Type: "stock", Currency: "USD", Lot: 1}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 22, 8, 0, 0, 0, time.UTC)
	two := func(cur string, eps float64) []ds.MarketFinancial {
		return []ds.MarketFinancial{
			{PeriodEnd: "2026-09-30", PeriodType: ds.PeriodQuarter, Revenue: fin(1e11), EPS: fin(eps), Currency: cur, Source: "eastmoney"},
			{PeriodEnd: "2026-06-30", PeriodType: ds.PeriodQuarter, Revenue: fin(9e10), EPS: fin(eps), Currency: cur, Source: "eastmoney"},
		}
	}
	for sym, rows := range map[string][]ds.MarketFinancial{"BABA": two("CNY", 3.37), "TSM": two("TWD", 29.43), "AAPL": two("USD", 2.11)} {
		if err := st.ReplaceIntlFinancials(ctx, "US", sym, rows, at); err != nil {
			t.Fatal(err)
		}
	}
	get := func(code string) usFinancialsResp {
		return decodeUSFin(t, do(h, http.MethodGet, "/api/securities/us/"+code+"/financials", "", cookies, "").Body.Bytes())
	}
	if r := get("BABA"); r.EPSHidden != "adr" || !r.EstimateADS || r.Quarters[0].EPS != nil {
		t.Fatalf("BABA（adr）：%+v", r)
	}
	if r := get("TSM"); r.EPSHidden != "currency" || r.EstimateADS || r.Quarters[0].EPS != nil {
		t.Fatalf("TSM（TWD，类型 stock）：%+v", r)
	}
	if r := get("AAPL"); r.EPSHidden != "" || r.EstimateADS || r.Quarters[0].EPS == nil || *r.Quarters[0].EPS != 2.11 {
		t.Fatalf("AAPL：%+v", r)
	}
	// 一致预期：BABA 的 EPS 照写（每份 ADS、CNY）；TSM 插件把 EPS 标成 TWD（Yahoo 实为每份 ADS 的美元），币种不可靠，第一行不写 EPS，营收预期照写
	if err := st.UpsertIntlEstimate(ctx, "US", ds.MarketEstimate{Symbol: "BABA", EpsEstimate: fin(15.01), RevenueEstimate: fin(3e11), Currency: "CNY", Source: "yahoo"}, at); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertIntlEstimate(ctx, "US", ds.MarketEstimate{Symbol: "TSM", EpsEstimate: fin(5.16), RevenueEstimate: fin(1.7e12), Currency: "TWD", Source: "yahoo"}, at); err != nil {
		t.Fatal(err)
	}
	if r := get("BABA"); r.Estimate == nil || r.Estimate.EPS == nil || *r.Estimate.EPS != 15.01 {
		t.Fatalf("BABA 一致预期 EPS 应照写：%+v", r.Estimate)
	}
	if r := get("TSM"); r.Estimate == nil || r.Estimate.EPS != nil || r.Estimate.Revenue == nil {
		t.Fatalf("TSM 一致预期不写 EPS、营收照写：%+v", r.Estimate)
	}
	// 2026-12-22 实查：SONY（清单类型 adr、财报 JPY）的 Yahoo EPS 预期是 USD，插件却标成 JPY；NVO（DKK）两边一致但尚未纳入。
	// 只有 USD 和已查实一致的 CNY 照写 EPS，其余（不论是不是 adr）第一行不写 EPS，营收、评级、目标价照写
	if _, err := st.UpsertIntlSecurities(ctx, []store.IntlSecurity{
		{Market: "US", Symbol: "SONY", Exchange: "NYSE", NameCN: "索尼", Type: "adr", Currency: "USD", Lot: 1},
		{Market: "US", Symbol: "NVO", Exchange: "NYSE", NameCN: "诺和诺德", Type: "stock", Currency: "USD", Lot: 1},
	}, time.Now()); err != nil {
		t.Fatal(err)
	}
	for sym, cur := range map[string]string{"SONY": "JPY", "NVO": "DKK"} {
		if err := st.UpsertIntlEstimate(ctx, "US", ds.MarketEstimate{Symbol: sym, EpsEstimate: fin(0.39), RevenueEstimate: fin(3.9e12), Currency: cur,
			TargetMean: fin(30), TargetCurrency: "USD", Source: "yahoo"}, at); err != nil {
			t.Fatal(err)
		}
	}
	if r := get("SONY"); r.Estimate == nil || r.Estimate.EPS != nil || r.Estimate.Revenue == nil || r.Estimate.TargetMean == nil || !r.EstimateADS {
		t.Fatalf("SONY（adr、JPY）一致预期不写 EPS、其余照写：%+v estimate=%+v", r, r.Estimate)
	}
	if r := get("NVO"); r.Estimate == nil || r.Estimate.EPS != nil || r.Estimate.Revenue == nil {
		t.Fatalf("NVO（DKK）一致预期不写 EPS：%+v", r.Estimate)
	}
	if !usEstimateEPSCurrencyOK("USD") || !usEstimateEPSCurrencyOK("CNY") || !usEstimateEPSCurrencyOK("") || usEstimateEPSCurrencyOK("JPY") || usEstimateEPSCurrencyOK("TWD") {
		t.Fatal("usEstimateEPSCurrencyOK")
	}
	// 没有季度数据（没加自选）时按一致预期的币种判断，同样不写 EPS
	if _, err := st.UpsertIntlSecurities(ctx, []store.IntlSecurity{{Market: "US", Symbol: "ASML", Exchange: "NASDAQ", NameCN: "阿斯麦", Type: "stock", Currency: "USD", Lot: 1}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertIntlEstimate(ctx, "US", ds.MarketEstimate{Symbol: "ASML", EpsEstimate: fin(15.39), Currency: "EUR", TargetMean: fin(1967), TargetCurrency: "USD", Source: "yahoo"}, at); err != nil {
		t.Fatal(err)
	}
	if r := get("ASML"); r.EPSHidden != "currency" || r.Estimate == nil || r.Estimate.EPS != nil || r.Estimate.TargetMean == nil {
		t.Fatalf("ASML（没有季度数据、预期 EUR）：%+v estimate=%+v", r, r.Estimate)
	}
}

// v8-G3b 跟进：一致预期只在确实同步失败时写“取不到”；没有分析师覆盖写“没有”；没同步过、还在取时什么都不写。
func TestUSFinancialsEstimateStatus(t *testing.T) {
	_, h, st := newTestServerWithStore(t)
	cookies := testAdminCookies(t, h)
	mountResearchUS(t)
	seedUSSecurities(t, st)
	ctx := t.Context()
	now := time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC)
	rows := []ds.MarketFinancial{
		{PeriodEnd: "2026-09-26", PeriodType: ds.PeriodQuarter, Revenue: fin(1e11), Currency: "USD", Source: "eastmoney"},
		{PeriodEnd: "2026-06-27", PeriodType: ds.PeriodQuarter, Revenue: fin(9e10), Currency: "USD", Source: "eastmoney"},
	}
	for _, sym := range []string{"AAPL", "ACU"} {
		if err := st.ReplaceIntlFinancials(ctx, "US", sym, rows, now); err != nil {
			t.Fatal(err)
		}
	}
	get := func(code string) usFinancialsResp {
		return decodeUSFin(t, do(h, http.MethodGet, "/api/securities/us/"+code+"/financials", "", cookies, "").Body.Bytes())
	}
	// 没同步过：不写
	if r := get("AAPL"); r.EstimateState != nil {
		t.Fatalf("没同步过不应有状态：%+v", r.EstimateState)
	}
	// 还在取（pending）：不写
	_ = st.SetIntlFetchState(ctx, "US", "AAPL", store.IntlDatasetEstimates, store.IntlFetchPending, "", "", now)
	if r := get("AAPL"); r.EstimateState != nil {
		t.Fatalf("pending 不应有状态：%+v", r.EstimateState)
	}
	// 取到过，之后同步失败：照常给上次的数据，状态写开始失败的时间和上次取到的时间
	if err := st.UpsertIntlEstimate(ctx, "US", ds.MarketEstimate{Symbol: "AAPL", EpsEstimate: fin(2.92), Currency: "USD", Source: "yahoo"}, now); err != nil {
		t.Fatal(err)
	}
	_ = st.SetIntlFetchState(ctx, "US", "AAPL", store.IntlDatasetEstimates, store.IntlFetchOK, "", "", now)
	if r := get("AAPL"); r.EstimateState != nil || r.Estimate == nil {
		t.Fatalf("正常时不应有状态：%+v", r)
	}
	_ = st.SetIntlFetchState(ctx, "US", "AAPL", store.IntlDatasetEstimates, store.IntlFetchFailed, "插件的上游暂时不可用", "", now.Add(24*time.Hour))
	r := get("AAPL")
	if r.Estimate == nil || r.EstimateState == nil || r.EstimateState.Kind != "failed" || r.EstimateState.Since == "" || r.EstimateState.LastOK == "" ||
		r.EstimateState.Reason != "插件的上游暂时不可用" {
		t.Fatalf("失败时：estimate=%+v state=%+v", r.Estimate, r.EstimateState)
	}
	// 没有分析师覆盖（插件答 none）属于“本来就没有”：不写“取不到”，也不另写一行
	_ = st.SetIntlFetchState(ctx, "US", "ACU", store.IntlDatasetEstimates, store.IntlFetchNone, "", "", now)
	if r := get("ACU"); r.Estimate != nil || r.EstimateState != nil {
		t.Fatalf("没有覆盖时不应有状态：%+v", r.EstimateState)
	}
}
