package web

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/store"
)

func usHealthRow(dataset, name, status, reason string, okAgo, failedAgo time.Duration, now time.Time) usEarningsRow {
	st := store.IntlFetchState{Status: status, Reason: reason, CheckedAt: now.UTC().Format(time.RFC3339)}
	if okAgo > 0 {
		st.LastOKAt = now.Add(-okAgo).UTC().Format(time.RFC3339)
	}
	if failedAgo > 0 {
		st.FailedSince = now.Add(-failedAgo).UTC().Format(time.RFC3339)
	}
	return usEarningsRow{key: job.USEarningsKey{Dataset: dataset, Symbol: name}, name: name, state: st}
}

// v8：什么时候报、什么时候不报。
func TestUSEarningsDomain(t *testing.T) {
	now := time.Date(2026, 12, 22, 18, 0, 0, 0, ds.Shanghai)
	next := time.Date(2026, 12, 23, 17, 0, 0, 0, ds.Shanghai)
	const ev, es, h = store.IntlDatasetEvents, store.IntlDatasetEstimates, time.Hour
	fine := usHealthRow(ev, "苹果", store.IntlFetchOK, "", h, 0, now)

	// 只有一天没取到：沿用昨天的，不报
	oneDay := usHealthRow(ev, "微软", store.IntlFetchFailed, "插件的上游限流，稍后重试", 25*h, h, now)
	d := usEarningsDomain([]usEarningsRow{fine, oneDay}, now, next, false)
	if d.Status != job.HealthOK || d.Fix != nil || !strings.Contains(d.Detail, "微软：最近一次没取到，沿用上次的") || *d.Coverage != 1 {
		t.Fatalf("一天没取到不报：%+v", d)
	}

	// 连着两天没取到：报，带立即重试、什么时候自动再取、原因
	twoDays := usHealthRow(ev, "微软", store.IntlFetchFailed, "插件的上游限流，稍后重试", 49*h, 25*h, now)
	never := usHealthRow(es, "特斯拉", store.IntlFetchFailed, "插件的上游暂时不可用", 0, 2*h, now)
	d = usEarningsDomain([]usEarningsRow{fine, twoDays, never}, now, next, false)
	if d.Status != job.HealthPartial || d.Fix == nil || d.Fix.Action != "sync.us-earnings" || d.Fix.Label != "立即重试" || d.Syncing ||
		d.Recover != "也会在北京 12-23 17:00 自动再取" || d.LastError == nil || d.Detail != "财报日取不到：微软；一致预期取不到：特斯拉（12-21 17:00 起失败）" {
		t.Fatalf("两天没取到要报：%+v", d)
	}
	if d.Minor {
		t.Fatalf("3 只里 2 只取不到是多数，要上首页：%+v", d)
	}
	if d = usEarningsDomain([]usEarningsRow{twoDays}, now, next, false); d.Status != job.HealthStale || d.Minor {
		t.Fatalf("全部过期：%+v", d)
	}
	if d = usEarningsDomain([]usEarningsRow{never}, now, next, true); d.Status != job.HealthMissing || !strings.Contains(d.Recover, "不会自动再取") {
		t.Fatalf("从没取到过、没开每日任务：%+v", d)
	}

	// 个别取不到（不超过一半）：只在数据健康页列出，不计入首页和顶栏；同一只两类都取不到只算一只
	alsoEst := usHealthRow(es, "微软", store.IntlFetchFailed, "插件的上游限流，稍后重试", 49*h, 25*h, now)
	d = usEarningsDomain([]usEarningsRow{fine, twoDays, alsoEst}, now, next, false)
	if status, problems := job.HealthRollup([]job.HealthDomain{d}); !d.Minor || d.Status != job.HealthPartial || d.Fix == nil || status != job.HealthOK || problems != 0 {
		t.Fatalf("2 只里 1 只取不到不上首页：%+v", d)
	}
	// 今天的每日同步马上就跑：不写成明天
	if d = usEarningsDomain([]usEarningsRow{twoDays}, now, now, false); d.Recover != "也会在几分钟内自动再取" {
		t.Fatalf("马上就跑：%+v", d)
	}

	// 还在自动重试：算正在补齐，不计入异常
	twoDays.retrying = true
	d = usEarningsDomain([]usEarningsRow{fine, twoDays}, now, next, false)
	if _, problems := job.HealthRollup([]job.HealthDomain{d}); !d.Syncing || d.Fix != nil || d.Recover == "" || problems != 0 {
		t.Fatalf("重试期间不报：%+v", d)
	}

	// 每日同步没有跑：3 天没查过才报；没开每日任务时不报
	idle := usHealthRow(ev, "苹果", store.IntlFetchOK, "", 73*h, 0, now)
	idle.state.CheckedAt = idle.state.LastOKAt
	if d = usEarningsDomain([]usEarningsRow{idle}, now, next, false); d.Status != job.HealthStale || d.Fix == nil || d.Detail != "财报日没有更新：苹果（超过 3 天没有同步）" {
		t.Fatalf("3 天没同步：%+v", d)
	}
	if d = usEarningsDomain([]usEarningsRow{idle}, now, next, true); d.Status != job.HealthOK {
		t.Fatalf("没开每日任务不报：%+v", d)
	}
}

// fakeCapUS 是能声明能力的假美股插件（caps 为空表示 0.1.1）。
type fakeCapUS struct {
	webFakeUSEarn
	caps []string
}

func (f fakeCapUS) Name() string                { return "fake-us-caps" }
func (f fakeCapUS) HasCapability(c string) bool { return slices.Contains(f.caps, c) }

// 没装插件、插件低于 0.2.0、没有自选美股个股时没有这一项；有失败时首页横幅同源的接口里报出来，点“立即重试”后转为正在补齐。
func TestUSEarningsHealthEndpoint(t *testing.T) {
	now := time.Date(2026, 12, 22, 18, 0, 0, 0, ds.Shanghai)
	srv, h, st := newTestServerWithStore(t)
	srv.now = func() time.Time { return now }
	cookies, ctx := testAdminCookies(t, h), t.Context()
	domain := func() map[string]any {
		t.Helper()
		srv.invalidateDataHealth()
		for _, d := range listAt("domains")(getJSON(t, h, cookies, "/api/data/health")) {
			if d["domain"] == job.HealthDomainUSEarnings {
				return d
			}
		}
		return nil
	}
	mount := func(caps ...string) {
		f := fakeCapUS{caps: caps}
		ds.UpsertMarket(f.Name(), func(ds.Env) (ds.MarketSource, error) { return f, nil })
		t.Cleanup(func() { ds.UnregisterMarket(f.Name()) })
	}
	fail := func(code string) {
		t.Helper()
		if err := st.SetIntlFetchState(ctx, job.USMarketID, code, store.IntlDatasetEvents, store.IntlFetchFailed, "插件的上游暂时不可用", "", now.Add(-3*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.UpsertIntlSecurities(ctx, []store.IntlSecurity{{Market: "US", Symbol: "AAPL", NameCN: "苹果", Type: "stock"}, {Market: "US", Symbol: "SPX", NameCN: "标普500", Type: "index"}}, now); err != nil {
		t.Fatal(err)
	}
	if err := st.WatchStock(ctx, store.SecUS, "SPX", now); err != nil {
		t.Fatal(err)
	}
	fail("SPX")
	fail("AAPL") // 看过但没加自选
	if d := domain(); d != nil {
		t.Fatalf("没装插件：%v", d)
	}
	mount(ds.MarketCapEvents, ds.MarketCapEstimates)
	if d := domain(); d != nil {
		t.Fatalf("自选里只有指数：%v", d)
	}
	if err := st.WatchStock(ctx, store.SecUS, "AAPL", now); err != nil {
		t.Fatal(err)
	}
	mount(ds.MarketCapQuotes) // 0.1.1
	if d := domain(); d != nil {
		t.Fatalf("插件低于 0.2.0：%v", d)
	}
	mount(ds.MarketCapEvents, ds.MarketCapEstimates)
	d := domain()
	if d == nil || d["status"] != job.HealthMissing || d["detail"] != "财报日取不到：苹果（12-22 15:00 起失败）" || d["fix"] == nil {
		t.Fatalf("应报出来：%v", d)
	}
	w := do(h, http.MethodPost, "/api/data/health/fix", `{"domain":"us.earnings"}`, cookies, "http://mt.local")
	if w.Code != http.StatusAccepted || !strings.Contains(w.Body.String(), "已开始立即重试") {
		t.Fatalf("立即重试：%d %s", w.Code, w.Body)
	}
	if d = domain(); d["syncing"] != true || d["fix"] != nil {
		t.Fatalf("重试期间算正在补齐：%v", d)
	}
}
