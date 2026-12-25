package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"market-thermometer/internal/datasource/tdx"
	"market-thermometer/internal/job"
)

// v4 P8：首页一个请求取齐首屏；每一项与单独请求同一路径，失败的项只写 error（前端对这一项回落单独请求）。
func TestHomeBundle(t *testing.T) {
	srv, h, _ := newTestServerWithStore(t)
	srv.home.market.SetNewClient(func() tdx.MarketScanClient { return fakeHomeScan{} })
	srv.home.market.Start(func(func(context.Context)) bool { return true })
	srv.home.quotes = func(ctx context.Context, items []keyedQuote, now time.Time) (map[string]LiveQuote, error) {
		return map[string]LiveQuote{}, nil
	}
	// 指数名单不联网（云图接口会按需刷新沪深300 与中证A500 名单）。
	fetchErr := func(context.Context, string) ([]string, error) { return nil, errors.New("测试不联网") }
	srv.cloudState().syncer.SetFetchers(fetchErr, fetchErr)
	srv.home.market.ScanNow(t.Context())
	cookies := testAdminCookies(t, h)

	resp := getJSON(t, h, cookies, "/api/home/bundle").(map[string]any)
	items, _ := resp["items"].(map[string]any)
	want := map[string]string{
		"status": "/api/market/status", "market": "/api/home/market", "myday": "/api/home/my-day",
		"overview": "/api/overview?recent=60", "strategy": "/api/strategies/home",
		"health": "/api/data/health", "cloud": "/api/market/cloud?scope=all&size=mv&top=12",
		"brief": "/api/ai/insight?kind=today_brief&subject=auto",
	}
	if len(items) != len(want) {
		t.Fatalf("首屏各项：%v", items)
	}
	for name, path := range want {
		it, _ := items[name].(map[string]any)
		if it["path"] != path {
			t.Fatalf("%s 的 path：%v", name, it["path"])
		}
		if it["error"] != nil && it["error"] != "" {
			// 测试库里没有打分数据等，个别项可以失败，但必须带状态码与白话原因。
			if it["status"] == nil {
				t.Fatalf("%s 失败要带状态码：%v", name, it)
			}
			continue
		}
		if it["data"] == nil {
			t.Fatalf("%s 没有数据：%v", name, it)
		}
	}
	market, _ := items["market"].(map[string]any)["data"].(map[string]any)
	if market["sufficient"] != true {
		t.Fatalf("市场带与单独请求一致：%v", market)
	}
	brief, _ := items["brief"].(map[string]any)["data"].(map[string]any)
	if brief["kind"] != todayBriefKind || brief["configured"] != false || brief["mode"] != "rule" {
		t.Fatalf("没配模型时今日一句话是规则版：%v", brief)
	}
	// 第三行：异动、值得关注、重要资讯和专题数据。
	lower := getJSON(t, h, cookies, "/api/home/bundle?part=lower").(map[string]any)
	litems, _ := lower["items"].(map[string]any)
	if len(litems) != 4 {
		t.Fatalf("第三行四项（含 T2 今天哪些股票有情况）：%v", litems)
	}
	if sit, _ := litems["situations"].(map[string]any)["data"].(map[string]any); sit["available"] != false {
		t.Fatalf("没装专题数据插件时不可用：%v", sit)
	}
	for name, path := range map[string]string{"unusual": "/api/tdx/unusual?limit=8&mine=1", "watchworthy": "/api/home/watchworthy",
		"news": "/api/news?category=all&collapse=cluster&limit=5&minImportance=2"} {
		if it, _ := litems[name].(map[string]any); it["path"] != path {
			t.Fatalf("%s 的 path：%v", name, it)
		}
	}
	if ww, _ := litems["watchworthy"].(map[string]any); ww["data"] == nil {
		t.Fatalf("值得关注：%v", ww)
	}
	if code := do(h, http.MethodGet, "/api/home/bundle", "", nil, "").Code; code != http.StatusUnauthorized {
		t.Fatalf("未登录应 401：%d", code)
	}
}

func TestHomeBundleRunTimeoutAndPanic(t *testing.T) {
	srv, _, _ := newTestServerWithStore(t)
	r := httptest.NewRequest(http.MethodGet, "/api/home/bundle", nil)
	release := make(chan struct{})
	defer close(release)
	start := time.Now()
	slow := srv.homeBundleRun(r, "/api/slow", func(w http.ResponseWriter, r *http.Request) { <-release }, 50*time.Millisecond)
	if slow.Status != http.StatusGatewayTimeout || slow.Error == "" || time.Since(start) > 2*time.Second {
		t.Fatalf("超时的项单独报错、不拖住整包：%+v", slow)
	}
	boom := srv.homeBundleRun(r, "/api/boom", func(w http.ResponseWriter, r *http.Request) { panic("boom") }, time.Second)
	if boom.Status != http.StatusInternalServerError || boom.Data != nil {
		t.Fatalf("panic 只影响这一项：%+v", boom)
	}
	bad := srv.homeBundleRun(r, "/api/bad", func(w http.ResponseWriter, r *http.Request) { writeErr(w, http.StatusBadRequest, "参数不对") }, time.Second)
	if bad.Status != http.StatusBadRequest || bad.Error != "参数不对" {
		t.Fatalf("错误原样带回：%+v", bad)
	}
	ok := srv.homeBundleRun(r, "/api/ok?x=1", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("x") != "1" || r.Header.Get("Accept-Encoding") != "" {
			writeErr(w, http.StatusBadRequest, "子请求要带查询串、不要压缩")
			return
		}
		writeJSON(w, http.StatusOK, map[string]int{"n": 1})
	}, time.Second)
	if ok.Error != "" || !strings.Contains(string(ok.Data), `"n":1`) {
		t.Fatalf("正常项：%+v", ok)
	}
}

type homeRankClient struct {
	fakeTDXClient
	calls atomic.Int32
}

func (f *homeRankClient) TopBoard(size uint8) (tdx.TopBoard, error) {
	f.calls.Add(1)
	return f.fakeTDXClient.TopBoard(size)
}

func homeRankFixture(t *testing.T) (*Server, http.Handler, *homeRankClient) {
	t.Helper()
	s, h, st := newTestServerWithStore(t)
	s.home.market.Start(func(func(context.Context)) bool { return true })
	s.home.loopOnce.Do(func() {})
	f := &homeRankClient{}
	f.top.Increase = []tdx.TopBoardItem{{Code: "600519", Market: tdx.MarketSH, Price: 1800, Value: 10}, {Code: "600000", Market: tdx.MarketSH, Price: 10, Value: 3}}
	s.tdxMonitor = job.NewTDXMonitor(st)
	s.tdxMonitor.SetNewClient(func() (tdx.MonitorClient, error) { return f, nil })
	t.Cleanup(s.tdxMonitor.Close)
	return s, h, f
}

const homeRankPath = "/api/tdx/top-board?type=rise&limit=8"

func TestHomeLowerSkipsCollapsedRank(t *testing.T) {
	_, h, f := homeRankFixture(t)
	cookies := testAdminCookies(t, h)
	lower := getJSON(t, h, cookies, "/api/home/bundle?part=lower").(map[string]any)
	items := lower["items"].(map[string]any)
	if items["rank"] != nil || items["news"].(map[string]any)["data"] == nil || f.calls.Load() != 0 {
		t.Fatalf("收起时应只取资讯等内容，榜单调用 %d 次: %v", f.calls.Load(), items)
	}
	opened := getJSON(t, h, cookies, homeRankPath)
	if len(listAt("items")(opened)) != 2 || f.calls.Load() != 1 {
		t.Fatalf("首次展开应只取一次榜单，实际 %d 次: %v", f.calls.Load(), opened)
	}
}

func TestHomeRankOnDemandMatchesBundle(t *testing.T) {
	s, h, _ := homeRankFixture(t)
	cookies := testAdminCookies(t, h)
	// 两种路径都读同一份快照，连 asOf、cached、顺序和每个字段一起比较。
	s.tdxMonitor.TopBoard(t.Context(), "rise", 8)
	r := httptest.NewRequest(http.MethodGet, "/api/home/bundle?part=lower", nil)
	old := s.homeBundleRun(r, homeRankPath, s.tdxTopBoard, homeBundleItemTimeout)
	var want map[string]any
	if err := json.Unmarshal(old.Data, &want); err != nil || want["available"] != true {
		t.Fatalf("旧榜单: %+v %v", old, err)
	}
	if got := getJSON(t, h, cookies, homeRankPath); !reflect.DeepEqual(got, want) {
		t.Fatalf("展开后榜单 = %v，旧聚合榜单 = %v", got, want)
	}
}
