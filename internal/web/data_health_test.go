package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

func newHealthServer(t *testing.T, now time.Time) (http.Handler, *store.Store, *job.Runner) {
	t.Helper()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "health.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	// 内置数据源照常注册（核心指标有路由），但 HTTP 全部离线：一键修复启动的同步不会真的联网。
	hub, err := ds.NewHub(ds.Env{HTTP: &http.Client{Transport: healthOfflineTransport{}}}, []string{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	hash, _ := bcrypt.GenerateFromPassword([]byte("correct-horse"), bcrypt.MinCost)
	runner := job.NewRunner(st, hub, market.CN, time.Date(2005, 1, 1, 0, 0, 0, 0, time.UTC))
	srv := New(Options{PasswordHash: string(hash)}, st, hub, runner)
	srv.now = func() time.Time { return now }
	return srv.Handler(), st, runner
}

type healthOfflineTransport struct{}

func (healthOfflineTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("offline (test)")
}

func getHealth(t *testing.T, h http.Handler, cookies []*http.Cookie) dataHealthResponse {
	t.Helper()
	w := do(h, http.MethodGet, "/api/data/health", "", cookies, "")
	if w.Code != http.StatusOK {
		t.Fatalf("data health: %d %s", w.Code, w.Body)
	}
	var res dataHealthResponse
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	return res
}

func healthDomain(t *testing.T, res dataHealthResponse, key string) job.HealthDomain {
	t.Helper()
	for _, d := range res.Domains {
		if d.Domain == key {
			return d
		}
	}
	t.Fatalf("domain %s missing: %+v", key, res.Domains)
	return job.HealthDomain{}
}

func TestDataHealthEmptyStoreReturnsDomains(t *testing.T) {
	h, _, _ := newHealthServer(t, time.Date(2026, 12, 10, 20, 0, 0, 0, ds.Shanghai))
	res := getHealth(t, h, testAdminCookies(t, h))
	if res.Status == job.HealthOK || res.Problems == 0 || res.Expected != "2026-12-10" || res.GeneratedAt == "" {
		t.Fatalf("empty store should report problems: %+v", res)
	}
	stocks := healthDomain(t, res, job.HealthDomainStocks)
	if stocks.Status != job.HealthDisabled {
		t.Fatalf("no stock source and no bars: %+v", stocks)
	}
	names := healthDomain(t, res, job.HealthDomainNames)
	if names.Status != job.HealthMissing || names.Fix == nil || names.Fix.Action != "sync.names" {
		t.Fatalf("names: %+v", names)
	}
	for _, d := range res.Domains {
		if d.Affects == nil {
			t.Fatalf("affects must be an array: %+v", d)
		}
	}
	if body := do(h, http.MethodGet, "/api/data/health", "", testAdminCookies(t, h), "").Body.String(); strings.Contains(body, `"affects":null`) {
		t.Fatalf("affects should serialize as arrays: %s", body)
	}
}

func weekdayPoints(from string, n int, value float64) []ds.Point {
	day, _ := time.Parse(time.DateOnly, from)
	var out []ds.Point
	for len(out) < n {
		d := day.Format(time.DateOnly)
		if day.Weekday() != time.Saturday && day.Weekday() != time.Sunday && !store.IsBuiltInClosure(d) {
			out = append(out, ds.Point{Date: d, Value: value})
		}
		day = day.AddDate(0, 0, 1)
	}
	return out
}

// S8 的数据制造方式：核心指标停在几天前，状态变成 stale（顶栏黄点），并给出“重新拉取”。
func TestDataHealthStaleCoreMetricAndFix(t *testing.T) {
	now := time.Date(2026, 12, 10, 20, 0, 0, 0, ds.Shanghai)
	h, st, runner := newHealthServer(t, now)
	pts := weekdayPoints("2025-06-02", 360, 4000)
	if last := pts[len(pts)-1].Date; last >= "2026-12-01" {
		t.Fatalf("fixture should end well before expected date: %s", last)
	}
	if _, err := st.UpsertPoints(t.Context(), ds.CNHS300Close, "csindex", pts, now); err != nil {
		t.Fatal(err)
	}
	cookies := testAdminCookies(t, h)
	res := getHealth(t, h, cookies)
	closeDomain := healthDomain(t, res, "core.hs300_close")
	if closeDomain.Status != job.HealthStale || closeDomain.Fix == nil || closeDomain.Fix.Action != "sync.core" {
		t.Fatalf("stale close: %+v", closeDomain)
	}

	if w := do(h, http.MethodPost, "/api/data/health/fix", `{"domain":"nope"}`, cookies, "http://localhost"); w.Code != http.StatusNotFound {
		t.Fatalf("unknown domain: %d %s", w.Code, w.Body)
	}
	if w := do(h, http.MethodPost, "/api/data/health/fix", `{}`, cookies, "http://localhost"); w.Code != http.StatusBadRequest {
		t.Fatalf("empty domain: %d %s", w.Code, w.Body)
	}
	if w := do(h, http.MethodPost, "/api/data/health/fix", `{"domain":"realtime.quotes"}`, cookies, "http://localhost"); w.Code != http.StatusBadRequest {
		t.Fatalf("domain without fix: %d %s", w.Code, w.Body)
	}
	w := do(h, http.MethodPost, "/api/data/health/fix", `{"domain":"core.hs300_close"}`, cookies, "http://localhost")
	if w.Code != http.StatusAccepted {
		t.Fatalf("fix: %d %s", w.Code, w.Body)
	}
	var fix dataHealthFixResult
	if err := json.Unmarshal(w.Body.Bytes(), &fix); err != nil || fix.Action != "sync.core" || fix.Job == nil || fix.Job.Kind != "sync-core" {
		t.Fatalf("fix result: %+v %v", fix, err)
	}
	_ = runner.Cancel(fix.Job.ID) // 只验证派发；不等离线重试的退避
	waitJobDone(t, runner)
}

func waitJobDone(t *testing.T, runner *job.Runner) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if cur := runner.Current(); cur == nil || cur.State != "running" {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("job did not finish")
}

func TestDataHealthResultIsCachedUntilJobChanges(t *testing.T) {
	now := time.Date(2026, 12, 10, 20, 0, 0, 0, ds.Shanghai)
	h, st, _ := newHealthServer(t, now)
	cookies := testAdminCookies(t, h)
	first := getHealth(t, h, cookies)
	if healthDomain(t, first, "core.hs300_close").Status != job.HealthMissing || !first.Critical {
		t.Fatalf("routed close without data is missing and blocks position advice: %+v", first)
	}
	if _, err := st.UpsertPoints(t.Context(), ds.CNHS300Close, "csindex", weekdayPoints("2025-06-02", 400, 4000), now); err != nil {
		t.Fatal(err)
	}
	if second := getHealth(t, h, cookies); healthDomain(t, second, "core.hs300_close").Status != job.HealthMissing {
		t.Fatalf("result should be cached for 60 seconds: %+v", healthDomain(t, second, "core.hs300_close"))
	}
}

func TestSyncingDomainsCoverInitAndSyncJobs(t *testing.T) {
	for kind, want := range map[string]string{
		"sync-core":         "core.hs300_pe",
		"init-stocks":       job.HealthDomainStocks,
		"names":             job.HealthDomainNames,
		"crosscheck-repair": job.HealthDomainStocks,
		"fundamentals":      job.HealthDomainFundamental,
		"init-fundamentals": job.HealthDomainFundamental,
		"init-valuation":    job.HealthDomainFundamental, // 通达信财务文件同时写入财报历史
	} {
		found := false
		for _, key := range syncingDomains(kind) {
			found = found || key == want
		}
		if !found {
			t.Errorf("%s should mark %s as syncing", kind, want)
		}
	}
	if got := syncingDomains("pm-sync"); got != nil {
		t.Fatalf("unrelated job: %v", got)
	}
}

func TestInitPhaseDomainsOnlyCoverUnfinishedWork(t *testing.T) {
	if got := initPhaseDomains("core"); len(got) == 0 || got[0] != "core.hs300_close" {
		t.Fatalf("core phase: %v", got)
	}
	for _, key := range initPhaseDomains("stocks") {
		if strings.HasPrefix(key, "core.hs300") {
			t.Fatalf("stocks phase must not hide core metrics: %v", key)
		}
	}
	if got := initPhaseDomains("indices"); !slices.Equal(got, []string{job.HealthDomainCNIndices, job.HealthDomainGlobal}) {
		t.Fatalf("indices phase: %v", got)
	}
	if initPhaseDomains("watchlist") != nil {
		t.Fatal("watchlist phase does not own a health domain")
	}
}

// 可疑规则端到端（两种分析引擎都会跑到 LatestMetricPoints 与 StockDayCounts）：
// 成交额最后一天是前一天的 6 倍 → core.amount 可疑；当天有日线的证券数比前一交易日少一半 → 全市场日线写明骤降。
func TestDataHealthSuspectRulesEndToEnd(t *testing.T) {
	now := time.Date(2026, 12, 10, 20, 0, 0, 0, ds.Shanghai)
	h, st, _ := newHealthServer(t, now)
	ctx := t.Context()
	amount := weekdayPoints("2025-11-03", 400, 1e12)
	for amount[len(amount)-1].Date > "2026-12-10" {
		amount = amount[:len(amount)-1]
	}
	if amount[len(amount)-1].Date != "2026-12-10" {
		t.Fatalf("fixture should end on the expected date: %s", amount[len(amount)-1].Date)
	}
	amount[len(amount)-1].Value = 6e12
	if _, err := st.UpsertPoints(ctx, ds.CNCSIAllAmount, "csindex", amount, now); err != nil {
		t.Fatal(err)
	}
	var list []ds.Stock
	bars := map[string][]ds.StockBar{}
	for i := range 10 {
		code := fmt.Sprintf("6000%02d", i)
		list = append(list, ds.Stock{Code: code, Kind: ds.KindStock})
		bars[code] = []ds.StockBar{{Date: "2026-12-09", Close: 10, Mult: 1}}
		if i < 5 {
			bars[code] = append(bars[code], ds.StockBar{Date: "2026-12-10", Close: 10.1, Mult: 1})
		}
	}
	if err := st.UpsertStockList(ctx, list, now); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveStockBars(ctx, "test", bars); err != nil {
		t.Fatal(err)
	}
	res := getHealth(t, h, testAdminCookies(t, h))
	amt := healthDomain(t, res, "core.amount")
	if amt.Status != job.HealthSuspect || !strings.Contains(amt.Detail, "6.0 倍") || amt.Fix == nil {
		t.Fatalf("amount jump should be suspect: %+v", amt)
	}
	stocks := healthDomain(t, res, job.HealthDomainStocks)
	if stocks.Status == job.HealthOK || !strings.Contains(stocks.Detail, "比前一交易日 10 只少 50%") {
		t.Fatalf("coverage drop should be described: %+v", stocks)
	}
}

// 数据健康页能发现“只有收盘价”的日线（看盘页 K 线画不出蜡烛与量柱），并说明缺在哪几只。
func TestDataHealthReportsCloseOnlyBars(t *testing.T) {
	now := time.Date(2026, 12, 14, 20, 0, 0, 0, ds.Shanghai)
	h, st, _ := newHealthServer(t, now)
	ctx := t.Context()
	bars := map[string][]ds.StockBar{
		"002594": {{Date: "2026-09-17", Close: 85, Mult: 1}, {Date: "2026-09-18", Close: 84.3, Mult: 1}},
		"600519": {{Date: "2026-09-18", Close: 1500, Mult: 1}},
	}
	if err := st.SaveStockBars(ctx, "tdx", bars); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveStockExt(ctx, map[string][]ds.StockExt{"600519": {{Date: "2026-09-18", Open: 1490, High: 1510, Low: 1480, Volume: 1}}}); err != nil {
		t.Fatal(err)
	}
	// 要数两张全市场的表，重启后可能要一分多钟：第一次请求不等它，后台数完后再给结果。
	cookies := testAdminCookies(t, h)
	d := healthDomain(t, getHealth(t, h, cookies), job.HealthDomainOHLC)
	if d.Status != job.HealthIdle || !strings.Contains(d.Detail, "正在检查") {
		t.Fatalf("first request must not wait for the full scan: %+v", d)
	}
	for deadline := time.Now().Add(10 * time.Second); d.Status == job.HealthIdle && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		d = healthDomain(t, getHealth(t, h, cookies), job.HealthDomainOHLC)
	}
	if d.Status != job.HealthPartial || !strings.Contains(d.Detail, "1 只证券共 2 根日线只有收盘价") || !strings.Contains(d.Detail, "002594") {
		t.Fatalf("close-only bars: %+v", d)
	}
	if d.Coverage == nil || *d.Coverage > 0.34 || d.Fix != nil { // 没有配置个股数据源：说明怎么补，不给按钮
		t.Fatalf("coverage / fix: %+v", d)
	}
}

// v5 F2（复评 P2-5）：修复没有启动时，返回的是“为什么没启动、下一步去哪”的白话原因，而不是笼统的“当前运行模式下不可用”。
func TestRunHealthFixExplainsWhyItDidNotStart(t *testing.T) {
	s := &Server{}
	cases := map[string]string{
		"news.fetch":  "资讯抓取已关闭",
		"sync.boards": "板块同步",
		"sync.crypto": "加密行情模块没有开启",
	}
	for action, want := range cases {
		_, err := s.runHealthFix(t.Context(), job.HealthDomain{Domain: "x", Fix: &job.HealthFix{Action: action, Label: "修复"}})
		if !errors.Is(err, errFixUnavailable) {
			t.Fatalf("%s: want errFixUnavailable, got %v", action, err)
		}
		var why fixUnavailableError
		if !errors.As(err, &why) || !strings.Contains(why.reason, want) {
			t.Fatalf("%s: reason %q should mention %q", action, err, want)
		}
	}
}

func TestTotalReturnHealthCountsOnlyOfficialHistory(t *testing.T) {
	now := time.Date(2026, 12, 10, 20, 0, 0, 0, ds.Shanghai)
	_, st, r := newHealthServer(t, now)
	s := &Server{store: st, runner: r}
	ctx := t.Context()
	days := []ds.Point{{Date: "2026-12-08", Value: 100}, {Date: "2026-12-09", Value: 102}, {Date: "2026-12-10", Value: 105}}
	for _, v := range []struct {
		id     ds.MetricID
		src    string
		points []ds.Point
	}{{ds.CNHS300Close, "tdx", days}, {ds.CNHS300TRClose, "estimated", days}, {ds.CNHS300TRClose, "csindex", []ds.Point{days[0], days[2]}}, {ds.CNHS300TRClose, "csindex", days}} {
		if _, err := st.UpsertPoints(ctx, v.id, v.src, v.points, now); err != nil {
			t.Fatal(err)
		}
		d, _ := s.totalReturnHealth(ctx, days[2].Date, job.HealthCalendar{})
		if v.src == "estimated" && (d.Status != job.HealthMissing || d.Latest != "" || !strings.Contains(d.Source, "外推") || !strings.Contains(d.Note, "暂无其他实值来源")) {
			t.Fatalf("estimate: %+v", d)
		}
		if v.src == "csindex" && len(v.points) == 2 && (d.Status != job.HealthPartial || !strings.Contains(d.Detail, days[1].Date) || d.Coverage == nil || *d.Coverage != 2.0/3) {
			t.Fatalf("middle gap: %+v", d)
		}
		if v.src == "csindex" && len(v.points) == 3 && (d.Status != job.HealthOK || !strings.Contains(d.Source, "实值")) {
			t.Fatalf("ready: %+v", d)
		}
	}
}

func TestHealthProgressMatchesFullStatus(t *testing.T) {
	srv, _, st := newTestServerWithStore(t)
	ctx := t.Context()
	srv.opt.Init = job.NewInitializer(srv.runner)
	srv.opt.Boards = job.NewTDXBoardSyncer(st)
	srv.opt.Init.SetBoards(srv.opt.Boards)
	full, b := srv.opt.Init.Status(ctx), srv.opt.Boards.Progress(ctx)
	want := fmt.Sprintf("-|%s:%s|b:%v:%v", full.State, full.Current, b.Running, b.Ready)
	if got := srv.healthProgress(ctx); got.key != want || got.boards != b {
		t.Fatalf("key = %s, want %s, boards = %+v", got.key, want, got.boards)
	}
}
