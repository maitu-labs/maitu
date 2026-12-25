package tencent

import (
	"context"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
)

func TestExRightsMult(t *testing.T) {
	cases := []struct {
		prev float64
		fh   string
		want float64
	}{
		{13.93, "10派4.1元", 13.93 / (13.93 - 0.41)}, // 600000 2025-07-16，stockdb 记为 1.03
		{20, "10送3转2派1元", 20 / ((20 - 0.1) / 1.5)}, // 送转 + 派现
		{10, "10转增4股", 10 / (10.0 / 1.4)},          // 只有转增
		{10, "不分配不转增", 1},                          // 无法解析
	}
	for _, c := range cases {
		if got := ExRightsMult(c.prev, c.fh); math.Abs(got-c.want) > 1e-9 {
			t.Errorf("%q: got %v want %v", c.fh, got, c.want)
		}
	}
	if m := ExRightsMult(13.93, "10派4.1元"); math.Abs(m-1.03) > 0.001 {
		t.Fatalf("should match stockdb mult 1.03, got %v", m)
	}
}

// fixture 结构取自 2026-11 实测响应（截取）。
const fixture = `{"code":0,"msg":"","data":{"sh600000":{"day":[
["2025-07-15","14.150","13.930","14.200","13.830","766732.000"],
["2025-07-16","13.540","13.480","13.600","13.260","814269.000",{"nd":"2024","fh_sh":"4.1","djr":"2025-07-15","cqr":"2025-07-16","FHcontent":"10派4.1元"}],
["2025-07-17","13.480","13.440","13.500","13.300","0.000"]]}}}`

func TestParseKlineAndBars(t *testing.T) {
	raw, err := parseKline([]byte(fixture), "sh600000")
	if err != nil {
		t.Fatal(err)
	}
	bars := toBars(raw)
	if len(bars) != 2 { // 成交量为 0 的一根丢弃
		t.Fatalf("bars %+v", bars)
	}
	if bars[0].Mult != 1 || math.Abs(bars[1].Mult-13.93/13.52) > 1e-9 || bars[1].Close != 13.48 {
		t.Fatalf("bars %+v", bars)
	}
}

// 被 WAF 拦截（501）后只请求一次，随后熔断、直接失败，不再打到服务端。
func TestBlockedCircuitBreaker(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusNotImplemented)
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		r.URL.Scheme, r.URL.Host = u.Scheme, u.Host
		return http.DefaultTransport.RoundTrip(r)
	})}
	s := &Source{http: client, now: time.Now, gate: &ds.Pacer{Name: "test", Cooldown: time.Minute}}
	ctx := context.Background()
	if _, err := s.Bars(ctx, "600000", "2026-01-01", "2026-02-01"); err == nil {
		t.Fatal("want error")
	}
	if _, err := s.Bars(ctx, "600001", "2026-01-01", "2026-02-01"); err == nil {
		t.Fatal("want fast failure while blocked")
	}
	if calls != 1 {
		t.Fatalf("want exactly 1 request, got %d", calls)
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// P9-A3：app_config 经 JSON 往返后数字变成 float64，interval_ms 仍须生效。
func TestIntervalOptionSurvivesJSON(t *testing.T) {
	var opts map[string]any
	if err := json.Unmarshal([]byte(`{"interval_ms":1500}`), &opts); err != nil {
		t.Fatal(err)
	}
	src, err := ds.BuildStock(Name, ds.Env{HTTP: http.DefaultClient, Now: time.Now, Options: opts})
	if err != nil {
		t.Fatal(err)
	}
	if got := src.(*Source).interval; got != 1500*time.Millisecond {
		t.Fatalf("interval = %v, want 1.5s", got)
	}
}

// M9：同一熔断下的多个腾讯源实例（热重载重建、个股/基金两条链路）共享冷却：一处被拦截，另一处不再请求。
func TestSharedGateAcrossInstances(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusNotImplemented)
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		r.URL.Scheme, r.URL.Host = u.Scheme, u.Host
		return http.DefaultTransport.RoundTrip(r)
	})}
	gate := &ds.Pacer{Name: "腾讯", Cooldown: time.Minute}
	a := &Source{http: client, now: time.Now, gate: gate}
	b := &Source{http: client, now: time.Now, gate: gate}
	ctx := context.Background()
	if _, err := a.Bars(ctx, "600000", "2026-01-01", "2026-02-01"); err == nil {
		t.Fatal("want error")
	}
	if _, err := b.Bars(ctx, "600001", "2026-01-01", "2026-02-01"); err == nil {
		t.Fatal("another instance must fail fast while the shared gate is cooling down")
	}
	if calls != 1 {
		t.Fatalf("want exactly 1 request, got %d", calls)
	}
}

// 生产路径默认与指数备用源（ds.FetchIndexDailyTencent）共用 ds.TencentKline。
func TestDefaultGateIsSharedTencentKline(t *testing.T) {
	src, err := ds.BuildStock(Name, ds.Env{HTTP: http.DefaultClient, Now: time.Now})
	if err != nil {
		t.Fatal(err)
	}
	if src.(*Source).breaker() != ds.TencentKline {
		t.Fatal("tencent source must default to ds.TencentKline")
	}
}

// 备用源也要带上开高低与成交量（成交量换算为股），否则回退写入的日线在 K 线上画不出蜡烛。
func TestBarsCollectOHLCV(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(fixture))
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		r.URL.Scheme, r.URL.Host = u.Scheme, u.Host
		return http.DefaultTransport.RoundTrip(r)
	})}
	now := func() time.Time { return time.Date(2025, 7, 20, 20, 0, 0, 0, ds.Shanghai) }
	s := &Source{http: client, now: now, gate: &ds.Pacer{Name: "test", Cooldown: time.Minute}}
	bars, err := s.Bars(context.Background(), "600000", "2025-07-01", "2025-07-18")
	if err != nil || len(bars) != 2 {
		t.Fatalf("bars: %+v %v", bars, err)
	}
	var _ ds.ExtCollector = s
	ext := s.TakeExt()["600000"]
	if len(ext) != len(bars) {
		t.Fatalf("ext must align with bars: %+v", ext)
	}
	want := ds.StockExt{Date: "2025-07-16", Open: 13.54, High: 13.6, Low: 13.26, Volume: 814269 * 100}
	if ext[1] != want {
		t.Fatalf("ext[1] = %+v, want %+v", ext[1], want)
	}
	if again := s.TakeExt(); again != nil {
		t.Fatalf("TakeExt should clear: %+v", again)
	}
	// 科创板成交量本来就是股，不再乘 100。
	raw, _ := parseKline([]byte(fixture), "sh600000")
	if _, e := toBarsExt(raw, "688981"); e[0].Volume != 766732 {
		t.Fatalf("688 volume: %+v", e[0])
	}
}

func TestExRightsWindowStart(t *testing.T) {
	for _, missing := range []bool{false, true} {
		s := &Source{now: time.Now, gate: &ds.Pacer{}, http: &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
			params := strings.Split(r.URL.Query().Get("param"), ",")
			rows := []string{}
			if !missing && params[2] <= "2025-01-02" {
				rows = append(rows, `["2025-01-02","10","10","10","10","1"]`)
			}
			if params[3] >= "2025-07-16" {
				rows = append(rows, `["2025-07-15","9","9","9","9","0"]`, `["2025-07-16","5","5","5","5","1",{"FHcontent":"10送10"}]`)
			}
			body := `{"data":{"sh600000":{"day":[` + strings.Join(rows, ",") + `]}}}`
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
		})}}
		bars, err := s.Bars(t.Context(), "600000", "2025-07-16", "2025-07-16")
		ext := s.TakeExt()["600000"]
		if missing {
			if err == nil || len(bars)+len(ext) != 0 {
				t.Errorf("缺昨收仍写入 %v %v", bars, ext)
			}
		} else if err != nil || len(bars) != 1 || bars[0].Mult != 2 || len(ext) != 1 || ext[0].Date != "2025-07-16" {
			t.Errorf("窗口首日除权 %v %v %v", bars, ext, err)
		}
	}
}
