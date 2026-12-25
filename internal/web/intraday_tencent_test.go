package web

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
)

// 腾讯 qt.gtimg.cn 批量报价的真实响应格式（2026-12-11 盘中实测，名称换成 ASCII，GBK 原文不进源码）：
// 每行 v_<前缀><代码>="…~…";，行间换行，最后一行也以 ";\n" 结尾；查无此代码时返回 v_pv_none_match="1";。
const tencentBatchSample = `v_sh600519="1~MOUTAI~600519~1525.51~1525.52~1538.68~11918~5202~6716~1525.40~6~1525.39~1~1525.30~1~1524.72~3~1524.63~4~1525.49~1~1525.51~10~1525.58~1~1525.80~1~1525.86~3~~20261211101025~-0.01~-0.00~1538.68~1510.60~1525.51/11918/1813586961~11918~181359~0.10~23.21~~1538.68~1510.60~1.84~19070.12~19070.12~7.03~1678.07~1372.97~1.73~-1~1521.76~22.19~23.17~~~-0.09~181358.6961~0.0000~0~   A~GP-A~13.07~0.83~3.41~30.29~26.74~1539.98~1151.01~3.61~6.29~18.70~1250081601~1250081601~-3.23~7.06~1250081601~~~12.17~0.23~~CNY~0~___D__F__N~1526.00~-30~";
v_sz000001="51~PAB~000001~12.08~12.09~12.10~378936~164455~214410~12.08~303~12.07~2835~12.06~3261~12.05~5760~12.04~3925~12.09~3764~12.10~6854~12.11~6130~12.12~7856~12.13~5363~~20261211101027~-0.01~-0.08~12.13~12.00~12.08/378936/457261831~378936~45726~0.20~5.39~~12.13~12.00~1.08~2344.21~2344.23~0.49~13.30~10.88~1.68~-13883~12.07~4.49~5.50~~~0.02~45726.1831~0.0000~0~   A~GP-A~11.84~-0.90~5.04~7.81~0.73~12.51~9.74~-1.23~0.08~4.13~19405684991~19405918198~-30.15~17.61~19405684991~~~12.26~0.00~~CNY~0~~12.00~17896~";
v_pv_none_match="1";
`

func TestTencentQuoteKeyNormalizes(t *testing.T) {
	for raw, want := range map[string]string{
		"v_sh600519=":      "sh600519",
		"\nv_sz000001=":    "sz000001",
		"sh600519=":        "sh600519",
		" v_sh600519 = ":   "sh600519",
		"v_SH600519=":      "sh600519",
		"sz000001":         "sz000001",
		"\r\nv_sh510300 =": "sh510300",
	} {
		if got := tencentQuoteKey(raw); got != want {
			t.Errorf("tencentQuoteKey(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestParseTencentQuotesRealBatchFormat(t *testing.T) {
	now := time.Date(2026, 12, 11, 2, 10, 30, 0, time.UTC) // 北京时间 10:10:30
	lookup := map[string]job.StockQuoteRequest{
		"sh600519": {Kind: "stock", Code: "600519"},
		"sz000001": {Kind: "stock", Code: "000001"},
		"sh600000": {Kind: "stock", Code: "600000"}, // 请求了但响应里没有：不得凭空生成
	}
	got := parseTencentQuotes(tencentBatchSample, lookup, now)
	if len(got) != 2 {
		t.Fatalf("want 2 quotes, got %d: %+v", len(got), got)
	}
	mt, ok := got["stock:600519"]
	if !ok || mt.Price != 1525.51 || mt.PreClose != 1525.52 || mt.Source != "tencent" || mt.Time != "2026-12-11 10:10:25" {
		t.Fatalf("600519 quote: %+v", mt)
	}
	if len(mt.Bids) != 5 || len(mt.Asks) != 5 || mt.Bids[0].Price != 1525.40 || mt.Asks[0].Price != 1525.49 {
		t.Fatalf("600519 five levels: bids=%+v asks=%+v", mt.Bids, mt.Asks)
	}
	if pa := got["stock:000001"]; pa.Price != 12.08 || pa.Volume != 378936*100 {
		t.Fatalf("000001 quote: %+v", pa)
	}
	if _, ok := got["stock:600000"]; ok {
		t.Fatal("600000 was not in the response")
	}
	// 无 v_ 前缀、等号两侧空白、末尾无换行也要能解析。
	loose := strings.ReplaceAll(strings.ReplaceAll(tencentBatchSample, "v_sh600519=", " sh600519 = "), ";\n", ";")
	if got := parseTencentQuotes(loose, lookup, now); len(got) != 2 {
		t.Fatalf("loose format: want 2 quotes, got %d", len(got))
	}
}

type tencentRoundTrip func(*http.Request) (*http.Response, error)

func (f tencentRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func tencentStubPool(body string) *tdxIntradayPool {
	return &tdxIntradayPool{http: &http.Client{Transport: tencentRoundTrip(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}, Request: r}, nil
	})}}
}

func tencentHostHealth() ds.SourceHealth {
	for _, h := range ds.SourceHealthSnapshot() {
		if h.Host == "qt.gtimg.cn" {
			return h
		}
	}
	return ds.SourceHealth{}
}

func TestFetchTencentQuotesBatch(t *testing.T) {
	now := time.Date(2026, 12, 11, 2, 10, 30, 0, time.UTC)
	requests := []job.StockQuoteRequest{{Kind: "stock", Code: "600519"}, {Kind: "stock", Code: "000001"}}
	got, err := tencentStubPool(tencentBatchSample).fetchTencentQuotes(context.Background(), requests, now)
	if err != nil || len(got) != 2 || got["stock:600519"].Price != 1525.51 || got["stock:000001"].Price != 12.08 {
		t.Fatalf("batch quotes: %+v, %v", got, err)
	}
}

// HTTP 200 但解析出 0 条：必须作为失败返回，并把数据源健康里那次成功改记为失败。
func TestFetchTencentQuotesEmptyCountsAsFailure(t *testing.T) {
	now := time.Date(2026, 12, 11, 2, 10, 30, 0, time.UTC)
	requests := []job.StockQuoteRequest{{Kind: "stock", Code: "699999"}}
	before := tencentHostHealth()
	got, err := tencentStubPool("v_pv_none_match=\"1\";\n").fetchTencentQuotes(context.Background(), requests, now)
	if !errors.Is(err, errTencentQuotesEmpty) || len(got) != 0 {
		t.Fatalf("empty batch must fail: %+v, %v", got, err)
	}
	after := tencentHostHealth()
	if after.Requests-before.Requests != 1 || after.Successes != before.Successes || after.Failures-before.Failures != 1 {
		t.Fatalf("source health must record the empty batch as a failure: before=%+v after=%+v", before, after)
	}
	// 没有任何可请求的代码时不发请求、不记失败。
	if got, err := tencentStubPool("").fetchTencentQuotes(context.Background(), []job.StockQuoteRequest{{Kind: "stock", Code: "abc"}}, now); err != nil || len(got) != 0 {
		t.Fatalf("no valid codes: %+v, %v", got, err)
	}
	if h := tencentHostHealth(); h.Requests != after.Requests {
		t.Fatalf("no request expected without valid codes: %+v", h)
	}
}

// 多分片时某一片全部查无，不能让整轮报价作废：其他分片的报价照常返回。
func TestLoadSecurityQuotesSkipsEmptyChunk(t *testing.T) {
	pool := &tdxIntradayPool{http: &http.Client{Transport: tencentRoundTrip(func(r *http.Request) (*http.Response, error) {
		body := "v_pv_none_match=\"1\";\n"
		if strings.Contains(r.URL.String(), "sh600519") {
			body = tencentBatchSample
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}, Request: r}, nil
	})}}
	s := &Server{intraday: pool, now: func() time.Time { return time.Date(2026, 12, 11, 2, 10, 30, 0, time.UTC) }}
	requests := []job.StockQuoteRequest{{Kind: "stock", Code: "600519"}}
	for i := 1; len(requests) < 50; i++ {
		requests = append(requests, job.StockQuoteRequest{Kind: "stock", Code: fmt.Sprintf("6000%02d", i)})
	}
	requests = append(requests, job.StockQuoteRequest{Kind: "stock", Code: "699999"}) // 第二片只有一只查无此代码
	got, err := s.loadSecurityQuotes(context.Background(), requests)
	if err != nil || len(got) != 1 || got["stock:600519"] == nil {
		t.Fatalf("empty second chunk must not drop the first: %d quotes, %v", len(got), err)
	}
	// 所有分片都为空时才作为失败返回。
	if _, err := s.loadSecurityQuotes(context.Background(), requests[50:]); !errors.Is(err, errTencentQuotesEmpty) {
		t.Fatalf("all-empty batch must fail: %v", err)
	}
}

func TestTencentExchangeClockREST(t *testing.T) {
	now := time.Date(2026, 12, 14, 9, 31, 0, 0, ds.Shanghai)
	line, _, _ := strings.Cut(tencentBatchSample, "\n")
	for _, stamp := range []string{"", "broken", "20261214093190"} {
		if q, err := parseTencentQuote("stock", "600519", strings.Replace(line, "20261211101025", stamp, 1), now); err == nil {
			t.Errorf("bad source time %q became %s", stamp, q.Time)
		}
	}
	q, err := parseTencentQuote("stock", "600519", line, now)
	if err != nil || !q.ExchangeTime || q.Time != "2026-12-11 10:10:25" {
		t.Fatalf("valid exchange time: %+v %v", q, err)
	}
}
