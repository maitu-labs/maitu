package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"market-thermometer/internal/config"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/store"
)

type onboardingResp struct {
	FirstSeenAt  string            `json:"firstSeenAt"`
	Done         map[string]string `json:"done"`
	Collapsed    bool              `json:"collapsed"`
	Dismissed    bool              `json:"dismissed"`
	WhatsNewSeen string            `json:"whatsNewSeen"`
	Ready        bool              `json:"ready"`
	First        bool              `json:"first"`
	Facts        onboardingFacts   `json:"facts"`
}

func decodeOnboarding(t *testing.T, code int, body []byte) onboardingResp {
	t.Helper()
	var out onboardingResp
	if code != http.StatusOK {
		t.Fatalf("status %d: %s", code, body)
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("decode: %v %s", err, body)
	}
	return out
}

// 已有数据的实例第一次打开：清单出现，已有一只自选即打勾。删除后保留进度。
func TestOnboardingAutoTicksFromRealState(t *testing.T) {
	h, st := newTestServerStore(t)
	cookies := testAdminCookies(t, h)
	ctx := t.Context()
	now := liveClock(10, 0)

	w := do(h, "GET", "/api/onboarding", "", cookies, "")
	first := decodeOnboarding(t, w.Code, w.Body.Bytes())
	if !first.First || first.FirstSeenAt == "" || len(first.Done) != 0 || !first.Ready {
		t.Fatalf("fresh instance: %+v", first)
	}
	if w := do(h, "GET", "/api/onboarding", "", cookies, ""); decodeOnboarding(t, w.Code, w.Body.Bytes()).First {
		t.Fatal("second read must not be first")
	}

	if err := st.WatchStock(ctx, store.SecStock, "000001", now); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SavePriceAlert(ctx, store.PriceAlert{Kind: "stock", Code: "600519", Name: "贵州茅台", Metric: "pe_pct", Op: "lte", Threshold: 20, Enabled: true, CooldownMin: 60}, now); err != nil {
		t.Fatal(err)
	}
	w = do(h, "GET", "/api/onboarding", "", cookies, "")
	got := decodeOnboarding(t, w.Code, w.Body.Bytes())
	if got.Done[onboardWatchlist] == "" || got.Done[onboardNotify] == "" || got.Done[onboardAI] != "" {
		t.Fatalf("derived ticks: %+v", got.Done)
	}
	if got.Facts.WatchCount != 1 || got.Facts.AlertCount != 1 {
		t.Fatalf("facts: %+v", got.Facts)
	}

	if err := st.UnwatchStock(ctx, store.SecStock, "000001"); err != nil {
		t.Fatal(err)
	}
	w = do(h, "GET", "/api/onboarding", "", cookies, "")
	if got := decodeOnboarding(t, w.Code, w.Body.Bytes()); got.Done[onboardWatchlist] == "" || got.Facts.WatchCount != 0 {
		t.Fatalf("ticks must be sticky: %+v", got)
	}
}

func TestOnboardingPutMarksCollapseAndWhatsNew(t *testing.T) {
	h := newTestServer(t)
	cookies := testAdminCookies(t, h)
	const origin = "http://mt.local"

	for _, body := range []string{
		`{"mark":["watchlist"]}`, // 服务端现算的项不接受上报
		`{"mark":["nope"]}`,
		`{"whatsNewSeen":"<script>"}`,
		`{"unknown":true}`,
	} {
		if w := do(h, "PUT", "/api/onboarding", body, cookies, origin); w.Code != http.StatusBadRequest {
			t.Fatalf("%s: %d %s", body, w.Code, w.Body)
		}
	}

	w := do(h, "PUT", "/api/onboarding", `{"mark":["quote","position"],"collapsed":true,"whatsNewSeen":"2026.12-v4"}`, cookies, origin)
	got := decodeOnboarding(t, w.Code, w.Body.Bytes())
	if got.Done[onboardQuote] == "" || got.Done[onboardPosition] == "" || !got.Collapsed || got.WhatsNewSeen != "2026.12-v4" {
		t.Fatalf("put: %+v", got)
	}
	// 再标一次不改时间。
	stamp := got.Done[onboardQuote]
	w = do(h, "PUT", "/api/onboarding", `{"mark":["quote"],"dismissed":true}`, cookies, origin)
	got = decodeOnboarding(t, w.Code, w.Body.Bytes())
	if got.Done[onboardQuote] != stamp || !got.Dismissed || !got.Collapsed {
		t.Fatalf("re-mark / dismiss: %+v", got)
	}
	// 重新打开清单（dismissed=false）同时展开首页上手条。
	w = do(h, "PUT", "/api/onboarding", `{"dismissed":false}`, cookies, origin)
	if got = decodeOnboarding(t, w.Code, w.Body.Bytes()); got.Dismissed || got.Collapsed || got.WhatsNewSeen != "2026.12-v4" {
		t.Fatalf("reopen: %+v", got)
	}
	// 未登录不可读写。
	if w := do(h, "GET", "/api/onboarding", "", nil, ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated: %d", w.Code)
	}
}

func TestOnboardingReadyWaitsForCorePhasesOnly(t *testing.T) {
	phases := func(core, names, watch, stocks string) []job.InitPhase {
		return []job.InitPhase{{Key: "core", State: core}, {Key: "names", State: names}, {Key: "watchlist", State: watch}, {Key: "stocks", State: stocks}}
	}
	for _, tc := range []struct {
		st   job.InitStatus
		want bool
	}{
		{job.InitStatus{State: job.InitIdle}, true},
		{job.InitStatus{State: job.InitDone}, true},
		{job.InitStatus{State: job.InitPaused, Phases: phases(job.PhasePending, job.PhasePending, job.PhasePending, job.PhasePending)}, true},
		{job.InitStatus{State: job.InitRunning, Phases: phases(job.PhaseRunning, job.PhasePending, job.PhasePending, job.PhasePending)}, false},
		{job.InitStatus{State: job.InitRunning, Phases: phases(job.PhaseDone, job.PhaseDone, job.PhaseRunning, job.PhasePending)}, false},
		// 全市场日线要跑数小时：核心三步完成（含失败、跳过）就出清单。
		{job.InitStatus{State: job.InitRunning, Phases: phases(job.PhaseDone, job.PhaseFailed, job.PhaseSkipped, job.PhaseRunning)}, true},
	} {
		if got := onboardingReady(tc.st); got != tc.want {
			t.Fatalf("%+v: got %v", tc.st, got)
		}
	}
}

func onboardingScreenerFixture(t *testing.T, prep, stocks string) *Server {
	t.Helper()
	s, _, st := newTestServerWithStore(t)
	s.now = func() time.Time { return at("2026-12-31", 15, 29) }
	status := job.InitStatus{State: job.InitDone, Phases: []job.InitPhase{
		{Key: "prep", State: prep}, {Key: "stocks", State: stocks},
		{Key: "valuation", State: job.PhaseSkipped}, {Key: "fundamentals", State: job.PhaseSkipped},
	}}
	if err := st.SaveJSON(t.Context(), job.SettingInitState, status); err != nil {
		t.Fatal(err)
	}
	s.opt.Init = job.NewInitializer(s.runner)
	return s
}

func checkOnboardingScreener(t *testing.T, s *Server, pending bool, reason string) {
	t.Helper()
	v, err := s.loadOnboarding(t.Context())
	if err != nil || v.Facts.ScreenerPending != pending || !strings.Contains(v.Facts.ScreenerNote, reason) {
		t.Fatalf("选股等待=%t，提示应含 %q，得到 %+v，错误 %v", pending, reason, v.Facts, err)
	}
}

func TestOnboardingManualEmptyScreener(t *testing.T) {
	s := onboardingScreenerFixture(t, job.PhaseSkipped, job.PhaseSkipped)
	if err := s.store.SetSetting(t.Context(), job.SettingFullStocksMode, job.FullStocksManual); err != nil {
		t.Fatal(err)
	}
	checkOnboardingScreener(t, s, true, "手动同步")
}

func TestOnboardingExpiredPrep(t *testing.T) {
	s := onboardingScreenerFixture(t, job.PhaseDone, job.PhaseSkipped)
	const day = "2026-12-30"
	if err := s.store.PublishPrepScreener(t.Context(), day, []store.ScreenerRow{{Kind: store.SecStock, Code: "600001", Date: day, Close: 10}}); err != nil {
		t.Fatal(err)
	}
	checkOnboardingScreener(t, s, false, "")
	s.now = func() time.Time { return at("2026-12-31", 15, 30) }
	checkOnboardingScreener(t, s, true, "过期")
}

func TestOnboardingFormalAfterFailure(t *testing.T) {
	s := onboardingScreenerFixture(t, job.PhaseFailed, job.PhaseFailed)
	checkOnboardingScreener(t, s, true, "失败")
	rows := make(map[string][]ds.StockBar)
	var stocks []ds.Stock
	for i := range store.StockUniverseMin {
		code := fmt.Sprintf("60%04d", i)
		stocks = append(stocks, ds.Stock{Kind: ds.KindStock, Code: code})
		rows[code] = []ds.StockBar{{Date: "2026-12-30", Close: 10, Mult: 1}}
	}
	if err := s.store.UpsertStockList(t.Context(), stocks, s.now()); err != nil {
		t.Fatal(err)
	}
	if err := s.store.SaveStockBars(t.Context(), "fixture", rows); err != nil {
		t.Fatal(err)
	}
	checkOnboardingScreener(t, s, false, "")
}

func TestOnboardingNotifyTuned(t *testing.T) {
	cfg := config.Default()
	if notifyTuned(cfg) {
		t.Fatal("default config is not tuned")
	}
	cfg.News.Notify.Thresholds["crypto"] = config.NotifyUrgent
	if !notifyTuned(cfg) {
		t.Fatal("changed threshold counts as tuned")
	}
	cfg = config.Default()
	cfg.News.Push.Enabled = true
	if !notifyTuned(cfg) {
		t.Fatal("bot push enabled counts as tuned")
	}
	if !reflect.DeepEqual(derivedOnboardingDone(onboardingFacts{}), []string(nil)) {
		t.Fatal("empty watchlist must not count")
	}
	if got := derivedOnboardingDone(onboardingFacts{WatchCount: 3, NotifyTuned: true, AIConfigured: true}); !reflect.DeepEqual(got, []string{onboardWatchlist, onboardNotify, onboardAI}) {
		t.Fatalf("derived: %v", got)
	}
}

func TestParsePastedCodes(t *testing.T) {
	text := "代码\t名称\nSH600519 贵州茅台\nsz000001,平安银行；300750.SZ\n1601318\n0000858\n2830799\n600519\n20261211 202612\n159915、(510300)"
	var got []string
	codes, names := parsePastedCodes(text)
	if len(names) != 2 || names[0].Text != "贵州茅台" || names[1].Text != "平安银行" {
		t.Fatalf("names: %+v（表头不算名称）", names)
	}
	for _, c := range codes {
		got = append(got, c.Code+"/"+c.Market)
	}
	want := []string{"600519/sh", "000001/sz", "300750/sz", "601318/sh", "000858/sz", "830799/bj", "202612/", "159915/", "510300/"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v\nwant %v", got, want)
	}
	for code, market := range map[string]string{"600519": "sh", "510300": "sh", "000001": "sz", "159915": "sz", "300750": "sz", "830799": "bj", "430047": "bj", "920001": "bj", "900901": "sh"} {
		if got := codeMarket(code); got != market {
			t.Fatalf("%s: %s", code, got)
		}
	}
}

func TestFirstWatchSearchNeedsNamedStocks(t *testing.T) {
	s, _, st := newTestServerWithStore(t)
	ctx, now := t.Context(), liveClock(10, 0)
	if err := st.SaveNames(ctx, map[string]string{"000001": "平安银行"}, now); err != nil {
		t.Fatal(err)
	}
	if s.onboardingFacts(ctx).SearchReady {
		t.Fatal("有名称、没有证券名录时还不能搜索")
	}
	if err := st.UpsertStockList(ctx, []ds.Stock{{Code: "000001", Kind: "stock"}}, now); err != nil {
		t.Fatal(err)
	}
	if !s.onboardingFacts(ctx).SearchReady {
		t.Fatal("搜索就绪不需要等待选股日线")
	}
}

func TestOnboardingWatchPreview(t *testing.T) {
	h, st := newTestServerStore(t)
	cookies := testAdminCookies(t, h)
	ctx := t.Context()
	now := liveClock(10, 0)
	if err := st.UpsertStockList(ctx, []ds.Stock{{Code: "600519", Kind: "stock"}, {Code: "000001", Kind: "stock"}, {Code: "510300", Kind: "fund"}, {Code: "600087", Kind: "stock", Delisted: true}}, now); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveNames(ctx, map[string]string{"600519": "贵州茅台", "000001": "平安银行", "510300": "沪深300ETF"}, now); err != nil {
		t.Fatal(err)
	}
	if err := st.WatchStock(ctx, store.SecStock, "600519", now); err != nil {
		t.Fatal(err)
	}
	body := `{"text":"SH600519 贵州茅台\n000001\n510300.SH\nSH000001\n202612\n600087"}`
	w := do(h, "POST", "/api/onboarding/watch-preview", body, cookies, "http://mt.local")
	var got struct {
		Items     []watchPreviewItem `json:"items"`
		Skipped   []watchPreviewSkip `json:"skipped"`
		Truncated bool               `json:"truncated"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); w.Code != http.StatusOK || err != nil {
		t.Fatalf("preview: %d %s %v", w.Code, w.Body, err)
	}
	wantItems := []watchPreviewItem{
		{Kind: "stock", Code: "600519", Name: "贵州茅台", Watched: true},
		{Kind: "stock", Code: "000001", Name: "平安银行"},
		{Kind: "fund", Code: "510300", Name: "沪深300ETF"},
	}
	if !reflect.DeepEqual(got.Items, wantItems) || got.Truncated {
		t.Fatalf("items: %+v", got.Items)
	}
	// SH000001 在 000001 之后出现，按同一代码去重，所以只剩 202612（不在清单）与 600087（退市）。
	if len(got.Skipped) != 2 || got.Skipped[0].Token != "202612" || got.Skipped[1].Reason != "已退市" {
		t.Fatalf("skipped: %+v", got.Skipped)
	}
	w = do(h, "POST", "/api/onboarding/watch-preview", `{"text":"SH000001"}`, cookies, "http://mt.local")
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || len(got.Items) != 0 || len(got.Skipped) != 1 || got.Skipped[0].Reason != "指数或其他市场的代码，暂不支持加自选" {
		t.Fatalf("index code: %s", w.Body)
	}
}

// 只写名称的一行也能认；认不出的要列出来，不能不声不响丢掉（L14 演练第 18 条）。
func TestOnboardingWatchPreviewByName(t *testing.T) {
	h, st := newTestServerStore(t)
	cookies := testAdminCookies(t, h)
	ctx, now := t.Context(), liveClock(10, 0)
	if err := st.UpsertStockList(ctx, []ds.Stock{{Code: "600519", Kind: "stock"}, {Code: "600036", Kind: "stock"}, {Code: "000002", Kind: "stock"},
		{Code: "600087", Kind: "stock", Delisted: true}, {Code: "510300", Kind: "fund"}, {Code: "159919", Kind: "fund"}}, now); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveNames(ctx, map[string]string{"600519": "贵州茅台", "600036": "招商银行", "000002": "万  科Ａ", "600087": "退市长油", "510300": "沪深300ETF", "159919": "沪深300ETF"}, now); err != nil {
		t.Fatal(err)
	}
	preview := func(text string) (codes, skipped string) {
		t.Helper()
		body, _ := json.Marshal(map[string]string{"text": text})
		w := do(h, "POST", "/api/onboarding/watch-preview", string(body), cookies, "http://mt.local")
		var got struct {
			Items   []watchPreviewItem `json:"items"`
			Skipped []watchPreviewSkip `json:"skipped"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &got); w.Code != http.StatusOK || err != nil {
			t.Fatalf("%d %s %v", w.Code, w.Body, err)
		}
		var a, b []string
		for _, it := range got.Items {
			a = append(a, it.Code)
		}
		for _, it := range got.Skipped {
			b = append(b, it.Token)
		}
		return strings.Join(a, ","), strings.Join(b, ",")
	}
	for _, c := range []struct{ name, text, codes, skipped string }{
		{"演练里的写法", "600519\n招商银行\n999999", "600519,600036", "999999"},
		{"一行多只", "贵州茅台、招商银行", "600519,600036", ""},
		{"代码与名称混在一行", "600519,招商银行", "600519,600036", ""},
		{"名称里有空格、全角字母", "万 科A", "000002", ""},
		{"导出的表格：名称和行业不重复加、不报错", "代码\t名称\t现价\t所属行业\r\n600036\t招商银行\t41.2\t银行", "600036", ""},
		{"名称认不出要说", "招商银行\n不存在的公司", "600036", "不存在的公司"},
		{"重名、退市", "沪深300ETF\n退市长油", "", "沪深300ETF,退市长油"},
	} {
		if codes, skipped := preview(c.text); codes != c.codes || skipped != c.skipped {
			t.Errorf("%s：加入 %q、没有加入 %q，应为 %q、%q", c.name, codes, skipped, c.codes, c.skipped)
		}
	}
}
