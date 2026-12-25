package okx

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	ds "market-thermometer/internal/datasource"
)

func TestPaceIntervalAndCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := new(Source)
		start := time.Now()
		for range 2 {
			if err := s.pace(t.Context(), rubikPace); err != nil {
				t.Fatal(err)
			}
		}
		if elapsed := time.Since(start); elapsed != rubikPace {
			t.Fatalf("interval %v, want %v", elapsed, rubikPace)
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if err := s.pace(ctx, rubikPace); err != context.Canceled || time.Since(start) != rubikPace {
			t.Fatalf("cancelled wait: %v", err)
		}
	})
}

// 只给本地分页服务器使用。每次应答后推进到可以发下一次请求的状态。
type pageTransport struct {
	http.RoundTripper
	source *Source
}

func (p pageTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	res, err := p.RoundTripper.RoundTrip(req)
	p.source.mu.Lock()
	p.source.next = time.Time{}
	p.source.mu.Unlock()
	return res, err
}

func offlinePages(srv *httptest.Server, now func() time.Time) *Source {
	client := *srv.Client()
	s := &Source{base: srv.URL, http: &client, now: now}
	client.Transport = pageTransport{client.Transport, s}
	return s
}

func TestPerpInstID(t *testing.T) {
	for in, want := range map[string]string{"BTCUSDT": "BTC-USDT-SWAP", "ETHUSDC": "ETH-USDC-SWAP", "SOLUSDT": "SOL-USDT-SWAP"} {
		if got := PerpInstID(in); got != want {
			t.Errorf("%s → %s, want %s", in, got, want)
		}
	}
}

// X2：永续 K 线 instId 映射为 -SWAP，按 after 向前翻页，不足一页即终止，结果升序且过滤 [from,to)。
func TestPerpKlinesPaging(t *testing.T) {
	const hour = int64(3600_000)
	to := int64(1796328000000)
	from := to - 102*hour
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		q := r.URL.Query()
		if r.URL.Path != "/api/v5/market/history-candles" || q.Get("instId") != "BTC-USDT-SWAP" || q.Get("bar") != "1H" {
			t.Errorf("bad request %s", r.URL)
		}
		after, _ := strconv.ParseInt(q.Get("after"), 10, 64)
		n := 100
		if after == to-100*hour {
			n = 2
		}
		fmt.Fprint(w, `{"code":"0","msg":"","data":[`)
		for i := 1; i <= n; i++ {
			if i > 1 {
				fmt.Fprint(w, ",")
			}
			fmt.Fprintf(w, `["%d","100","120","90","110","5","500","55000","1"]`, after-int64(i)*hour)
		}
		fmt.Fprint(w, `]}`)
	}))
	defer srv.Close()
	s := offlinePages(srv, func() time.Time { return time.UnixMilli(to + hour) })
	ks, err := s.PerpKlines(context.Background(), "BTCUSDT", "1h", from, to)
	if err != nil || len(ks) != 102 {
		t.Fatalf("klines=%d err=%v", len(ks), err)
	}
	if ks[0].T != from || ks[101].T != to-hour || requests.Load() != 2 {
		t.Fatalf("range [%d,%d] requests=%d", ks[0].T, ks[101].T, requests.Load())
	}
}

// X2：空页立即终止；单次调用最多 ds.PerpMaxPages 页。
func TestPerpKlinesEmptyPageAndPageCap(t *testing.T) {
	const hour = int64(3600_000)
	to := int64(1796328000000)
	var requests atomic.Int32
	var emptyDone atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if !emptyDone.Swap(true) {
			fmt.Fprint(w, `{"code":"0","msg":"","data":[]}`)
			return
		}
		after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
		fmt.Fprint(w, `{"code":"0","msg":"","data":[`)
		for i := 1; i <= 100; i++ {
			if i > 1 {
				fmt.Fprint(w, ",")
			}
			fmt.Fprintf(w, `["%d","100","120","90","110","5","500","55000","1"]`, after-int64(i)*hour)
		}
		fmt.Fprint(w, `]}`)
	}))
	defer srv.Close()
	s := offlinePages(srv, func() time.Time { return time.UnixMilli(to + hour) })
	ks, err := s.PerpKlines(context.Background(), "BTCUSDT", "1h", to-hour, to)
	if err != nil || len(ks) != 0 || requests.Load() != 1 {
		t.Fatalf("empty page: klines=%d requests=%d err=%v", len(ks), requests.Load(), err)
	}
	requests.Store(0)
	ks, err = s.PerpKlines(context.Background(), "BTCUSDT", "1h", 0, to)
	if err != nil || requests.Load() != int32(ds.PerpMaxPages) || len(ks) != ds.PerpMaxPages*100 {
		t.Fatalf("page cap: klines=%d requests=%d err=%v", len(ks), requests.Load(), err)
	}
}

// X2：资金费率历史为对象行，按 after 翻页，升序输出并过滤窗口外记录。
func TestFundingHistoryPaging(t *testing.T) {
	const eightH = int64(8 * 3600_000)
	to := int64(1796328000000)
	from := to - 102*eightH
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		q := r.URL.Query()
		if r.URL.Path != "/api/v5/public/funding-rate-history" || q.Get("instId") != "BTC-USDT-SWAP" {
			t.Errorf("bad request %s", r.URL)
		}
		after, _ := strconv.ParseInt(q.Get("after"), 10, 64)
		n := 100
		if after == to-100*eightH {
			n = 3 // 含一条窗口外记录
		}
		fmt.Fprint(w, `{"code":"0","msg":"","data":[`)
		for i := 1; i <= n; i++ {
			if i > 1 {
				fmt.Fprint(w, ",")
			}
			fmt.Fprintf(w, `{"instId":"BTC-USDT-SWAP","fundingRate":"0.0001","fundingTime":"%d","method":"current_period"}`, after-int64(i)*eightH)
		}
		fmt.Fprint(w, `]}`)
	}))
	defer srv.Close()
	s := offlinePages(srv, time.Now)
	rates, err := s.FundingHistory(context.Background(), "BTCUSDT", from, to)
	if err != nil || len(rates) != 102 || requests.Load() != 2 {
		t.Fatalf("rates=%d requests=%d err=%v", len(rates), requests.Load(), err)
	}
	if rates[0].T != from || rates[101].T != to-eightH || rates[0].Rate != 0.0001 {
		t.Fatalf("range [%d,%d] rate=%v", rates[0].T, rates[101].T, rates[0].Rate)
	}
}

// X2：持仓量 rubik 序列 [ts, oiUsd, volUsd]，币本位 OI 不可得置 nil；按 end 向前翻页；非法 period 拒绝。
func TestOpenInterestHistory(t *testing.T) {
	const hour = int64(3600_000)
	to := int64(1796328000000)
	from := to - 4*hour
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		q := r.URL.Query()
		if r.URL.Path != "/api/v5/rubik/stat/contracts/open-interest-volume" || q.Get("ccy") != "BTC" || q.Get("period") != "1H" {
			t.Errorf("bad request %s", r.URL)
		}
		end, _ := strconv.ParseInt(q.Get("end"), 10, 64)
		if q.Get("begin") != strconv.FormatInt(from, 10) {
			t.Errorf("begin=%s want %d", q.Get("begin"), from)
		}
		n := 2
		fmt.Fprint(w, `{"code":"0","msg":"","data":[`)
		for i := 1; i <= n; i++ {
			if i > 1 {
				fmt.Fprint(w, ",")
			}
			fmt.Fprintf(w, `["%d","2933157039.3258","1585395919.25"]`, end-int64(i)*hour)
		}
		fmt.Fprint(w, `]}`)
	}))
	defer srv.Close()
	s := offlinePages(srv, time.Now)
	obs, err := s.OpenInterestHistory(context.Background(), "BTCUSDT", "1H", from, to)
	if err != nil || len(obs) != 4 || requests.Load() != 2 {
		t.Fatalf("obs=%d requests=%d err=%v", len(obs), requests.Load(), err)
	}
	if obs[0].T != from || obs[3].T != to-hour || obs[0].OIUSD != 2933157039.3258 || obs[0].OI != nil {
		t.Fatalf("obs[0]=%+v obs[3].T=%d", obs[0], obs[3].T)
	}
	if _, err := s.OpenInterestHistory(context.Background(), "BTCUSDT", "2h", from, to); err == nil {
		t.Fatal("非法 period 应报错")
	}
}

// X2：HTTP 200 但业务 code 非 0 按失败处理，不解析数据。
func TestPerpBusinessError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"code":"50011","msg":"Rate limit reached","data":[]}`)
	}))
	defer srv.Close()
	s := offlinePages(srv, time.Now)
	if _, err := s.FundingHistory(context.Background(), "BTCUSDT", 0, 1); err == nil {
		t.Fatal("业务错误应返回 error")
	}
}

// RN1：永续 K 线成交量取 volCcy（币数，r[6]），现货仍取 vol（r[5]）；Quote 恒取 r[7]。
func TestPerpKlinesVolumeUsesVolCcy(t *testing.T) {
	const hour = int64(3600_000)
	to := int64(1796328000000)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
		fmt.Fprintf(w, `{"code":"0","msg":"","data":[["%d","100","120","90","110","100","1","11000","1"]]}`, after-hour)
	}))
	defer srv.Close()
	s := offlinePages(srv, func() time.Time { return time.UnixMilli(to + hour) })
	ks, err := s.PerpKlines(context.Background(), "BTCUSDT", "1h", to-hour, to)
	if err != nil || len(ks) != 1 {
		t.Fatalf("klines=%d err=%v", len(ks), err)
	}
	if ks[0].Volume != 1 || ks[0].Quote != 11000 {
		t.Fatalf("perp volume=%v quote=%v, want volCcy=1 quote=11000", ks[0].Volume, ks[0].Quote)
	}
	ks, err = s.Klines(context.Background(), "BTCUSDT", "1h", to-hour, to)
	if err != nil || len(ks) != 1 || ks[0].Volume != 100 || ks[0].Quote != 11000 {
		t.Fatalf("spot klines=%+v err=%v", ks, err)
	}
}

// X4：多空账户比 rubik 序列 [ts, ratio]（真实夹具），占比不可得置 nil；按 end 向前翻页；非法 period 拒绝。
func TestLongShortRatio(t *testing.T) {
	raw, err := os.ReadFile("testdata/long_short_account_ratio.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Data [][]string `json:"data"`
	}
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		q := r.URL.Query()
		if r.URL.Path != "/api/v5/rubik/stat/contracts/long-short-account-ratio" || q.Get("ccy") != "BTC" || q.Get("period") != "1H" {
			t.Errorf("bad request %s", r.URL)
		}
		begin, _ := strconv.ParseInt(q.Get("begin"), 10, 64)
		end, _ := strconv.ParseInt(q.Get("end"), 10, 64)
		fmt.Fprint(w, `{"code":"0","msg":"","data":[`)
		first := true
		for _, row := range fixture.Data {
			ts, _ := strconv.ParseInt(row[0], 10, 64)
			if ts < begin || ts >= end {
				continue
			}
			if !first {
				fmt.Fprint(w, ",")
			}
			first = false
			fmt.Fprintf(w, `[%q,%q]`, row[0], row[1])
		}
		fmt.Fprint(w, `]}`)
	}))
	defer srv.Close()
	s := offlinePages(srv, time.Now)
	from, to := int64(1796331600000), int64(1796353200000)
	pts, err := s.LongShortRatio(context.Background(), "BTCUSDT", "1H", from, to)
	if err != nil || len(pts) != 5 || requests.Load() != 2 {
		t.Fatalf("pts=%d requests=%d err=%v", len(pts), requests.Load(), err)
	}
	if pts[0].T != 1796335200000 || pts[4].T != 1796349600000 {
		t.Fatalf("range [%d,%d]", pts[0].T, pts[4].T)
	}
	if pts[0].Ratio != 3.9 || pts[4].Ratio != 3.78 {
		t.Fatalf("ratio %v %v", pts[0].Ratio, pts[4].Ratio)
	}
	for _, p := range pts {
		if p.LongPct != nil || p.ShortPct != nil {
			t.Fatalf("OKX 占比应为 nil：%+v", p)
		}
	}
	if _, err := s.LongShortRatio(context.Background(), "BTCUSDT", "2h", from, to); err == nil {
		t.Fatal("非法 period 应报错")
	}
}

// RQ1：public/instruments 取 ctVal，每品种只请求一次并缓存；403/451/429 立即失败不重试、不缓存。
func TestContractValue(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		q := r.URL.Query()
		if r.URL.Path != "/api/v5/public/instruments" || q.Get("instType") != "SWAP" || q.Get("instId") != "BTC-USDT-SWAP" {
			t.Errorf("bad request %s", r.URL)
		}
		fmt.Fprint(w, `{"code":"0","msg":"","data":[{"instId":"BTC-USDT-SWAP","ctVal":"0.01","ctValCcy":"BTC","lotSz":"0.01"}]}`)
	}))
	defer srv.Close()
	s := offlinePages(srv, time.Now)
	v, err := s.ContractValue(context.Background(), "BTCUSDT")
	if err != nil || v != 0.01 {
		t.Fatalf("ctVal=%v err=%v", v, err)
	}
	// 第二次命中缓存，不再请求。
	v2, err := s.ContractValue(context.Background(), "BTCUSDT")
	if err != nil || v2 != 0.01 || requests.Load() != 1 {
		t.Fatalf("缓存后应只请求一次 v=%v requests=%d", v2, requests.Load())
	}
}

// RQ1：403/451/429 立即返回错误（单次不重试），不缓存，调用方按取不到 ctVal 处理。
func TestContractValueBlockedStops(t *testing.T) {
	for _, status := range []int{403, 451, 429} {
		var requests atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			requests.Add(1)
			w.WriteHeader(status)
		}))
		s := offlinePages(srv, time.Now)
		if _, err := s.ContractValue(context.Background(), "BTCUSDT"); err == nil {
			t.Fatalf("status %d 应报错", status)
		}
		if requests.Load() != 1 {
			t.Fatalf("status %d 应单次不重试，requests=%d", status, requests.Load())
		}
		srv.Close()
	}
}
