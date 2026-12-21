package binance

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
)

// X2：U 本位 K 线 symbol 原样使用 BTCUSDT，startTime/endTime 向前翻页，不足一页终止，升序且过滤窗口。
func TestPerpKlinesPaging(t *testing.T) {
	const hour = int64(3600_000)
	to := int64(1796328000000)
	from := to - 1002*hour
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		q := r.URL.Query()
		if r.URL.Path != "/fapi/v1/klines" || q.Get("symbol") != "BTCUSDT" || q.Get("interval") != "1h" {
			t.Errorf("bad request %s", r.URL)
		}
		if q.Get("endTime") != strconv.FormatInt(to-1, 10) {
			t.Errorf("endTime=%s want %d", q.Get("endTime"), to-1)
		}
		start, _ := strconv.ParseInt(q.Get("startTime"), 10, 64)
		n := 2
		if start == from {
			n = 1000
		}
		fmt.Fprint(w, "[")
		for i := range n {
			if i > 0 {
				fmt.Fprint(w, ",")
			}
			fmt.Fprintf(w, `[%d,"100","120","90","110","5",%d,"550",10,"2.5","275","0"]`, start+int64(i)*hour, start+int64(i)*hour+hour-1)
		}
		fmt.Fprint(w, "]")
	}))
	defer srv.Close()
	s := &Source{bases: []string{srv.URL}, http: srv.Client(), now: func() time.Time { return time.UnixMilli(to + hour) }, perpBase: srv.URL}
	ks, err := s.PerpKlines(context.Background(), "BTCUSDT", "1h", from, to)
	if err != nil || len(ks) != 1002 || requests.Load() != 2 {
		t.Fatalf("klines=%d requests=%d err=%v", len(ks), requests.Load(), err)
	}
	if ks[0].T != from || ks[1001].T != to-hour || ks[0].Quote != 550 {
		t.Fatalf("range [%d,%d] quote=%v", ks[0].T, ks[1001].T, ks[0].Quote)
	}
}

// X2：资金费率历史对象行（fundingTime 数字、fundingRate 字符串），满页继续翻页，升序。
func TestPerpFundingHistoryPaging(t *testing.T) {
	const eightH = int64(8 * 3600_000)
	to := int64(1796328000000)
	from := to - 1002*eightH
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		q := r.URL.Query()
		if r.URL.Path != "/fapi/v1/fundingRate" || q.Get("symbol") != "BTCUSDT" {
			t.Errorf("bad request %s", r.URL)
		}
		start, _ := strconv.ParseInt(q.Get("startTime"), 10, 64)
		// 真实结算时间在 8h 网格上；startTime=last+1 需向上取整到下一网格点。
		first := start
		if rem := (start - from) % eightH; rem != 0 {
			first += eightH - rem
		}
		n := 2
		if start == from {
			n = 1000
		}
		fmt.Fprint(w, "[")
		for i := range n {
			if i > 0 {
				fmt.Fprint(w, ",")
			}
			fmt.Fprintf(w, `{"symbol":"BTCUSDT","fundingTime":%d,"fundingRate":"0.0001","markPrice":"50000","rateType":"Regular"}`, first+int64(i)*eightH)
		}
		fmt.Fprint(w, "]")
	}))
	defer srv.Close()
	s := &Source{bases: []string{srv.URL}, http: srv.Client(), now: time.Now, perpBase: srv.URL}
	rates, err := s.FundingHistory(context.Background(), "BTCUSDT", from, to)
	if err != nil || len(rates) != 1002 || requests.Load() != 2 {
		t.Fatalf("rates=%d requests=%d err=%v", len(rates), requests.Load(), err)
	}
	if rates[0].T != from || rates[1001].T != to-eightH || rates[0].Rate != 0.0001 {
		t.Fatalf("range [%d,%d]", rates[0].T, rates[1001].T)
	}
}

// RN4：币安 fundingTime 带毫秒抖动，归整到整秒（t - t%1000），与 OKX 整点结算对齐。
func TestPerpFundingTimeTruncatedToSecond(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[{"symbol":"BTCUSDT","fundingTime":1795766400001,"fundingRate":"0.0001"},{"symbol":"BTCUSDT","fundingTime":1795795200003,"fundingRate":"0.0002"}]`)
	}))
	defer srv.Close()
	s := &Source{bases: []string{srv.URL}, http: srv.Client(), now: time.Now, perpBase: srv.URL}
	rates, err := s.FundingHistory(context.Background(), "BTCUSDT", 1795766400000, 1795800000000)
	if err != nil || len(rates) != 2 {
		t.Fatalf("rates=%d err=%v", len(rates), err)
	}
	if rates[0].T != 1795766400000 || rates[1].T != 1795795200000 {
		t.Fatalf("fundingTime 应归整到整秒：[%d,%d]", rates[0].T, rates[1].T)
	}
}

// X2：持仓量 period 统一写法 1H 映射为币安 1h，币本位 OI 与 USD 价值分别解析，满页翻页。
func TestPerpOpenInterestHistory(t *testing.T) {
	const hour = int64(3600_000)
	to := int64(1796328000000)
	from := to - 502*hour
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		q := r.URL.Query()
		if r.URL.Path != "/futures/data/openInterestHist" || q.Get("symbol") != "BTCUSDT" || q.Get("period") != "1h" {
			t.Errorf("bad request %s", r.URL)
		}
		start, _ := strconv.ParseInt(q.Get("startTime"), 10, 64)
		n := 2
		if start == from {
			n = 500
		}
		fmt.Fprint(w, "[")
		for i := range n {
			if i > 0 {
				fmt.Fprint(w, ",")
			}
			fmt.Fprintf(w, `{"symbol":"BTCUSDT","sumOpenInterest":"120914.773","sumOpenInterestValue":"6384940367.756","timestamp":%d}`, start+int64(i)*hour)
		}
		fmt.Fprint(w, "]")
	}))
	defer srv.Close()
	s := &Source{bases: []string{srv.URL}, http: srv.Client(), now: func() time.Time { return time.UnixMilli(to) }, perpBase: srv.URL} // v8-G5：接口只认 30 天内的起点，钉住 now
	obs, err := s.OpenInterestHistory(context.Background(), "BTCUSDT", "1H", from, to)
	if err != nil || len(obs) != 502 || requests.Load() != 2 {
		t.Fatalf("obs=%d requests=%d err=%v", len(obs), requests.Load(), err)
	}
	if obs[0].T != from || obs[501].T != to-hour || obs[0].OI == nil || *obs[0].OI != 120914.773 || obs[0].OIUSD != 6384940367.756 {
		t.Fatalf("obs[0]=%+v", obs[0])
	}
	if _, err := s.OpenInterestHistory(context.Background(), "BTCUSDT", "2h", from, to); err == nil {
		t.Fatal("非法 period 应报错")
	}
}

// X2：451 短路 fapi 30 分钟，短路期内不再请求直接报错；到期后恢复探测。
func TestPerp451ShortCircuit(t *testing.T) {
	var requests atomic.Int32
	var recovered atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if !recovered.Load() {
			w.WriteHeader(http.StatusUnavailableForLegalReasons)
			return
		}
		fmt.Fprint(w, `[{"symbol":"BTCUSDT","fundingTime":1796313600000,"fundingRate":"0.0001"}]`)
	}))
	defer srv.Close()
	nowVal := time.UnixMilli(1796328000000)
	s := &Source{bases: []string{srv.URL}, http: srv.Client(), now: func() time.Time { return nowVal }, perpBase: srv.URL}
	if _, err := s.FundingHistory(context.Background(), "BTCUSDT", 1796313600000, 1796328000000); err == nil {
		t.Fatal("451 应报错")
	}
	if requests.Load() != 1 {
		t.Fatalf("requests=%d", requests.Load())
	}
	_, err := s.FundingHistory(context.Background(), "BTCUSDT", 1796313600000, 1796328000000)
	if err == nil || !strings.Contains(err.Error(), "短路") || requests.Load() != 1 {
		t.Fatalf("短路期内应直接报错且不请求：err=%v requests=%d", err, requests.Load())
	}
	recovered.Store(true)
	nowVal = nowVal.Add(ds.VenueBlockCooldown + time.Minute)
	rates, err := s.FundingHistory(context.Background(), "BTCUSDT", 1796313600000, 1796328000000)
	if err != nil || len(rates) != 1 || requests.Load() != 2 {
		t.Fatalf("恢复探测：rates=%d requests=%d err=%v", len(rates), requests.Load(), err)
	}
}

// X2：429 限频单次请求立即失败，不重试（GetBodyOnce）。
func TestPerp429NoRetry(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()
	s := &Source{bases: []string{srv.URL}, http: srv.Client(), now: time.Now, perpBase: srv.URL}
	if _, err := s.PerpKlines(context.Background(), "BTCUSDT", "1h", 1796313600000, 1796328000000); err == nil {
		t.Fatal("429 应报错")
	}
	if requests.Load() != 1 {
		t.Fatalf("429 不应重试：requests=%d", requests.Load())
	}
}

// X4：多空账户比（真实夹具）：longAccount/shortAccount 占比（0–1）+ longShortRatio 比值；非法 period 拒绝。
func TestLongShortRatio(t *testing.T) {
	raw, err := os.ReadFile("testdata/global_long_short_account_ratio.json")
	if err != nil {
		t.Fatal(err)
	}
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		q := r.URL.Query()
		if r.URL.Path != "/futures/data/globalLongShortAccountRatio" || q.Get("symbol") != "BTCUSDT" || q.Get("period") != "1h" {
			t.Errorf("bad request %s", r.URL)
		}
		_, _ = w.Write(raw)
	}))
	defer srv.Close()
	s := &Source{bases: []string{srv.URL}, http: srv.Client(), now: func() time.Time { return time.UnixMilli(1796356800000) }, perpBase: srv.URL} // v8-G5：钉住 now
	from, to := int64(1796346000000), int64(1796356800000)
	pts, err := s.LongShortRatio(context.Background(), "BTCUSDT", "1H", from, to)
	if err != nil || len(pts) != 3 || requests.Load() != 1 {
		t.Fatalf("pts=%d requests=%d err=%v", len(pts), requests.Load(), err)
	}
	if pts[0].T != 1796346000000 || pts[2].T != 1796353200000 {
		t.Fatalf("range [%d,%d]", pts[0].T, pts[2].T)
	}
	if pts[0].Ratio != 4.2029 || pts[0].LongPct == nil || *pts[0].LongPct != 0.8078 || pts[0].ShortPct == nil || *pts[0].ShortPct != 0.1922 {
		t.Fatalf("pts[0]=%+v", pts[0])
	}
	if _, err := s.LongShortRatio(context.Background(), "BTCUSDT", "2h", from, to); err == nil {
		t.Fatal("非法 period 应报错")
	}
}

// X4：LSR 沿用 fapi 451 短路（VenueGate），短路期内不再发请求。
func TestLongShortRatio451Gate(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusUnavailableForLegalReasons)
	}))
	defer srv.Close()
	s := &Source{bases: []string{srv.URL}, http: srv.Client(), now: func() time.Time { return time.UnixMilli(1796356800000) }, perpBase: srv.URL} // v8-G5：钉住 now
	if _, err := s.LongShortRatio(context.Background(), "BTCUSDT", "1H", 1796346000000, 1796356800000); err == nil {
		t.Fatal("451 应报错")
	}
	if _, err := s.LongShortRatio(context.Background(), "BTCUSDT", "1H", 1796346000000, 1796356800000); err == nil {
		t.Fatal("短路期内应直接报错")
	}
	if requests.Load() != 1 {
		t.Fatalf("451 短路不应二次请求：requests=%d", requests.Load())
	}
}
