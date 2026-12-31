package web

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/engine"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

func newTestServer(t *testing.T) http.Handler {
	h, _ := newTestServerStore(t)
	return h
}

func TestMetricCoverageMergesOverlappingDates(t *testing.T) {
	h, st := newTestServerStore(t)
	for source, dates := range map[string][]string{
		"eastmoney": {"2026-11-30", "2026-12-01"},
		"csindex":   {"2005-01-04", "2026-11-30"},
	} {
		var points []ds.Point
		for _, date := range dates {
			points = append(points, ds.Point{Date: date, Value: 100})
		}
		if _, err := st.UpsertPoints(t.Context(), ds.CNHS300Close, source, points, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	w := do(h, http.MethodGet, "/api/metrics", "", testAdminCookies(t, h), "")
	var metrics []metricView
	if err := json.Unmarshal(w.Body.Bytes(), &metrics); w.Code != http.StatusOK || err != nil {
		t.Fatalf("metrics: %d %s (%v)", w.Code, w.Body, err)
	}
	for _, metric := range metrics {
		if metric.ID != ds.CNHS300Close {
			continue
		}
		if metric.Days != 3 || metric.First != "2005-01-04" || metric.Last != "2026-12-01" || len(metric.Sources) != 2 || metric.Sources[0].Days != 2 || metric.Sources[1].Days != 2 {
			t.Fatalf("coverage: %+v", metric)
		}
		return
	}
	t.Fatal("missing HS300 close metric")
}

func newTestServerStore(t *testing.T) (http.Handler, *store.Store) {
	t.Helper()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "t.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	hub, err := ds.NewHub(ds.Env{}, []string{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	hash, _ := bcrypt.GenerateFromPassword([]byte("correct-horse"), bcrypt.MinCost)
	return New(Options{PasswordHash: string(hash)}, st, hub, job.NewRunner(st, hub, market.CN, time.Now())).Handler(), st
}

func do(h http.Handler, method, path, body string, cookies []*http.Cookie, origin string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://localhost"+path, strings.NewReader(body))
	r.RemoteAddr = "10.0.0.1:1234"
	if origin == "http://mt.local" {
		origin = "http://localhost"
	}
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	for _, c := range cookies {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestAuthFlow(t *testing.T) {
	h := newTestServer(t)
	if w := do(h, "GET", "/api/metrics", "", nil, ""); w.Code != 401 {
		t.Fatalf("unauthenticated: %d", w.Code)
	}
	w := do(h, "POST", "/api/auth/login", `{"password":"correct-horse"}`, nil, "http://mt.local")
	if w.Code != 200 {
		t.Fatalf("login: %d %s", w.Code, w.Body)
	}
	cookies := w.Result().Cookies()
	if len(cookies) == 0 || cookies[0].Name != sessionCookie || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteLaxMode {
		t.Fatalf("cookie %+v", cookies)
	}
	if w := do(h, "GET", "/api/metrics", "", cookies, ""); w.Code != 200 || !strings.Contains(w.Body.String(), "cn.hs300.close") || strings.Contains(w.Body.String(), `"route":null`) {
		t.Fatalf("metrics: %d %s", w.Code, w.Body)
	}
	if w := do(h, "POST", "/api/auth/logout", "", cookies, "http://evil.example"); w.Code != 403 {
		t.Fatalf("cross-origin write must be rejected: %d", w.Code)
	}
	if w := do(h, "POST", "/api/auth/logout", "", cookies, "http://mt.local"); w.Code != 200 {
		t.Fatalf("logout: %d", w.Code)
	}
	if w := do(h, "GET", "/api/metrics", "", cookies, ""); w.Code != 401 {
		t.Fatalf("after logout: %d", w.Code)
	}
}

func TestUnknownAPIRouteRequiresAuthentication(t *testing.T) {
	h := newTestServer(t)
	if w := do(h, http.MethodGet, "/api/not-registered", "", nil, ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("unknown API route bypassed auth: %d %s", w.Code, w.Body)
	}
}

func TestLoginRateLimit(t *testing.T) {
	h := newTestServer(t)
	for i := range loginMaxFails {
		if w := do(h, "POST", "/api/auth/login", `{"password":"wrong"}`, nil, ""); w.Code != 401 {
			t.Fatalf("attempt %d: %d", i, w.Code)
		}
	}
	// 锁定后即使口令正确也拒绝
	if w := do(h, "POST", "/api/auth/login", `{"password":"correct-horse"}`, nil, ""); w.Code != 429 {
		t.Fatalf("want 429, got %d", w.Code)
	}
}

func TestOverviewEncodesNaNAsNull(t *testing.T) {
	h, st := newTestServerStore(t)
	ctx := context.Background()
	p, _ := st.ActiveParams(ctx, time.Now())
	nan := math.NaN()
	_ = st.ReplaceScores(ctx, "CN", p.Version(), []engine.Day{
		{Date: "2026-11-23", Close: 1, ERP: nan, V: nan, T: [4]float64{nan, nan, nan, nan}, TBase: nan, TPct: nan, TS: nan,
			Heat: nan, Leverage: nan, RSID: nan, RSIW: nan, RMix: nan},
		{Date: "2026-11-24", Close: 2, ERP: 0.06, V: 14.5, Tier: "cheap", T: [4]float64{40, 13, nan, 4}, TBase: 19, TPct: 5, TS: 5.2,
			Heat: 1.8, Leverage: 7, RSID: 30, RSIW: 35, RMix: 33},
	})
	login := do(h, "POST", "/api/auth/login", `{"password":"correct-horse"}`, nil, "")
	ck := login.Result().Cookies()
	for _, path := range []string{"/api/overview", "/api/scores"} {
		w := do(h, "GET", path, "", ck, "")
		var v map[string]any
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &v) != nil {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body)
		}
	}
	w := do(h, "GET", "/api/overview", "", ck, "")
	if !strings.Contains(w.Body.String(), `"tS":5.2`) || !strings.Contains(w.Body.String(), `"t":[40,13,null,4]`) {
		t.Fatalf("overview body %s", w.Body)
	}
	var overview struct {
		Recent []struct {
			ERP *float64 `json:"erp"`
		} `json:"recent"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &overview); err != nil || len(overview.Recent) != 2 || overview.Recent[0].ERP != nil || overview.Recent[1].ERP == nil || *overview.Recent[1].ERP != .06 {
		t.Fatalf("overview ERP preview data: %+v (%v)", overview, err)
	}
}

func TestBacktestAndParamsAPI(t *testing.T) {
	h, st := newTestServerStore(t)
	ctx := context.Background()
	// 只有收盘价：其余维度缺失，引擎应照常返回（T 为空、无信号），接口不报错
	var pts []ds.Point
	d := time.Date(2019, 1, 1, 0, 0, 0, 0, time.UTC)
	for len(pts) < 400 {
		if wd := d.Weekday(); wd != time.Saturday && wd != time.Sunday {
			pts = append(pts, ds.Point{Date: d.Format("2006-01-02"), Value: 3000 + float64(len(pts)%50)})
		}
		d = d.AddDate(0, 0, 1)
	}
	if _, err := st.UpsertPoints(ctx, ds.CNHS300Close, "csindex", pts, time.Now()); err != nil {
		t.Fatal(err)
	}
	ck := do(h, "POST", "/api/auth/login", `{"password":"correct-horse"}`, nil, "").Result().Cookies()

	w := do(h, "POST", "/api/backtest", `{"config":{"from":"2019-06-01","split":"2020-01-01"}}`, ck, "http://mt.local")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"strategies"`) {
		t.Fatalf("backtest: %d %s", w.Code, w.Body.String()[:min(300, w.Body.Len())])
	}
	if w := do(h, "POST", "/api/backtest", `{"params":{"timingWindow":0}}`, ck, ""); w.Code != 400 {
		t.Fatalf("invalid params should be rejected: %d", w.Code)
	}
	if w := do(h, "POST", "/api/params", `{"name":"","params":{}}`, ck, ""); w.Code != 400 {
		t.Fatalf("empty name should be rejected: %d", w.Code)
	}
	if w := do(h, "POST", "/api/params", `{"name":"试验一","params":{"emaSpan":5},"activate":true}`, ck, ""); w.Code != 200 {
		t.Fatalf("save params: %d %s", w.Code, w.Body)
	}
	w = do(h, "GET", "/api/params", "", ck, "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "试验一") {
		t.Fatalf("list params: %d %s", w.Code, w.Body)
	}
	p, _ := st.ActiveParams(ctx, time.Now())
	if p.EMASpan != 5 || p.TimingWindow != 750 { // 未提交的字段保留默认值
		t.Fatalf("active params not merged with defaults: %+v", p)
	}
	if w := do(h, "GET", "/api/signals", "", ck, ""); w.Code != 200 {
		t.Fatalf("signals: %d", w.Code)
	}
}

func TestFundsAPI(t *testing.T) {
	h, st := newTestServerStore(t)
	ctx := context.Background()
	_ = st.ReplaceFundInfo(ctx, []ds.FundInfo{{Code: "110022", Name: "易方达消费行业股票", Type: "股票型"}, {Code: "000001", Name: "华夏成长混合", Type: "混合型"}}, time.Now())
	_ = st.SaveFundNAV(ctx, "110022", "test", []ds.FundNAV{{Date: "2026-11-23", NAV: 2.995, AccNAV: 3.115}, {Date: "2026-11-24", NAV: 2.985, AccNAV: 3.105}})
	ck := do(h, "POST", "/api/auth/login", `{"password":"correct-horse"}`, nil, "").Result().Cookies()
	if w := do(h, "GET", "/api/funds/search?q=%E6%B6%88%E8%B4%B9", "", ck, ""); w.Code != 200 || !strings.Contains(w.Body.String(), "110022") || strings.Contains(w.Body.String(), "000001") {
		t.Fatalf("search: %d %s", w.Code, w.Body)
	}
	if w := do(h, "POST", "/api/funds/watch", `{"code":"11002"}`, ck, ""); w.Code != 400 {
		t.Fatalf("bad code accepted: %d", w.Code)
	}
	if w := do(h, "POST", "/api/funds/watch", `{"code":"110022"}`, ck, ""); w.Code != 200 {
		t.Fatalf("watch: %d %s", w.Code, w.Body)
	}
	w := do(h, "GET", "/api/funds", "", ck, "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"last":"2026-11-24"`) || !strings.Contains(w.Body.String(), `"nav":2.985`) {
		t.Fatalf("funds: %d %s", w.Code, w.Body)
	}
	if w := do(h, "GET", "/api/funds/110022/nav", "", ck, ""); w.Code != 200 || !strings.Contains(w.Body.String(), "3.105") {
		t.Fatalf("nav: %d %s", w.Code, w.Body)
	}
	if w := do(h, "DELETE", "/api/funds/watch/110022", "", ck, ""); w.Code != 200 {
		t.Fatalf("unwatch: %d", w.Code)
	}
	if w := do(h, "POST", "/api/jobs/funds", "", ck, ""); w.Code != 400 { // 测试服务器未配置基金数据源
		t.Fatalf("funds job without source: %d %s", w.Code, w.Body)
	}
}

// 未配置加密行情 / 预测市场时（同步器为 nil）各接口不能崩溃。
func TestCryptoPMUnconfigured(t *testing.T) {
	h := newTestServer(t)
	ck := do(h, "POST", "/api/auth/login", `{"password":"correct-horse"}`, nil, "").Result().Cookies()
	for _, c := range []struct {
		method, path, body string
		code               int
	}{
		{"GET", "/api/crypto", "", 200},
		{"GET", "/api/crypto/klines?symbol=BTCUSDT&interval=1h", "", 400},
		{"GET", "/api/crypto/price?symbol=BTCUSDT", "", 400},
		{"POST", "/api/crypto/sync", "", 400},
		{"GET", "/api/pm", "", 200},
		{"GET", "/api/pm/events?series=btc-up-or-down-15m", "", 200},
		{"GET", "/api/pm/events/btc-updown-15m-1", "", 400},
		{"GET", "/api/pm/search?q=btc", "", 400},
		{"GET", "/api/pm/book?token=1", "", 400},
		{"POST", "/api/pm/watch", `{"slug":"x"}`, 400},
		{"POST", "/api/pm/sync", "", 400},
	} {
		w := do(h, c.method, c.path, c.body, ck, "")
		if w.Code != c.code || (c.code == 200 && strings.Contains(w.Body.String(), `"configured":true`)) {
			t.Errorf("%s %s: %d %s", c.method, c.path, w.Code, w.Body)
		}
	}
}

func TestMetricLagExcludesHoliday(t *testing.T) {
	f := newHoldingsFixture(t)
	h := f.srv.Handler()
	w := do(h, http.MethodGet, "/api/metrics", "", testAdminCookies(t, h), "")
	var metrics []metricView
	if err := json.Unmarshal(w.Body.Bytes(), &metrics); err != nil {
		t.Fatal(err)
	}
	for _, m := range metrics {
		if m.ID == ds.CNHS300Close {
			if m.Last != "2026-12-31" || m.BehindTradingDays != 0 {
				t.Fatalf("元旦后首日盘中，上次收盘未滞后：%+v", m)
			}
			return
		}
	}
	t.Fatal("缺沪深300收盘")
}
