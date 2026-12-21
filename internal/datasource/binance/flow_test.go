package binance

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// v8-G5 假接口：按真实语义回区间内“最新”的 limit 条（实测如此），并拒绝 30 天以前的 startTime（-1130）。
func flowServer(t *testing.T, now time.Time, path string, row func(ts int64) map[string]string) (*httptest.Server, *[][2]int64) {
	t.Helper()
	var mu sync.Mutex
	var windows [][2]int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.URL.Path != path || q.Get("symbol") != "BTCUSDT" || q.Get("period") != "1h" {
			t.Errorf("bad request %s", r.URL)
		}
		start, _ := strconv.ParseInt(q.Get("startTime"), 10, 64)
		end, _ := strconv.ParseInt(q.Get("endTime"), 10, 64)
		limit, _ := strconv.Atoi(q.Get("limit"))
		mu.Lock()
		windows = append(windows, [2]int64{start, end})
		mu.Unlock()
		if start < now.Add(-30*24*time.Hour).UnixMilli() {
			fmt.Fprint(w, `{"msg":"parameter 'startTime' is invalid.","code":-1130}`)
			return
		}
		hour := time.Hour.Milliseconds()
		last := min(end, now.UnixMilli()) // 连同未收盘的当前桶一起回，由源丢掉
		last -= last % hour
		var rows []map[string]string
		for ts := last; ts >= start && len(rows) < limit; ts -= hour {
			m := row(ts)
			m["timestamp"] = strconv.FormatInt(ts, 10)
			rows = append([]map[string]string{m}, rows...)
		}
		// timestamp 在真实接口里是数字。
		var out []map[string]any
		for _, m := range rows {
			o := map[string]any{}
			for k, v := range m {
				if k == "timestamp" {
					n, _ := strconv.ParseInt(v, 10, 64)
					o[k] = n
				} else {
					o[k] = v
				}
			}
			out = append(out, o)
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	return srv, &windows
}

// 切窗口：每页不超过 500 个桶，起点夹到 30 天以内；31 天前的起点不会触发 -1130；按区间前段不漏。
func TestTakerVolumeWindowsAndRetention(t *testing.T) {
	now := time.Date(2026, 12, 21, 8, 30, 0, 0, time.UTC)
	buy, sell := 6248.842, 6278.919 // 运行时相除，和源里同一精度
	hour := time.Hour.Milliseconds()
	srv, windows := flowServer(t, now, "/futures/data/takerlongshortRatio", func(ts int64) map[string]string {
		if ts%(5*hour) == 0 {
			return map[string]string{"buyVol": "10", "sellVol": "0", "buySellRatio": "0"} // 卖出量为 0：丢掉
		}
		return map[string]string{"buyVol": "6248.842", "sellVol": "6278.919", "buySellRatio": "0.9952"}
	})
	defer srv.Close()
	s := &Source{bases: []string{srv.URL}, http: srv.Client(), now: func() time.Time { return now }, perpBase: srv.URL}
	from := now.Add(-45 * 24 * time.Hour).UnixMilli()
	pts, err := s.TakerVolume(context.Background(), "BTCUSDT", "1H", from, now.UnixMilli())
	if err != nil {
		t.Fatal(err)
	}
	if len(*windows) != 2 {
		t.Fatalf("30 天 720 个桶应切成 2 页：%v", *windows)
	}
	floor := now.Add(-30*24*time.Hour + time.Hour).UnixMilli()
	floor -= floor % hour
	if (*windows)[0][0] != floor {
		t.Fatalf("起点应夹到 30 天以内 %d，实际 %d", floor, (*windows)[0][0])
	}
	if pts[0].T != floor {
		t.Fatalf("区间前段漏了：首条 %d want %d", pts[0].T, floor)
	}
	lastClosed := now.UnixMilli() - hour
	lastClosed -= lastClosed % hour
	if pts[len(pts)-1].T != lastClosed {
		t.Fatalf("末条应是最后一个已收盘桶 %d，实际 %d", lastClosed, pts[len(pts)-1].T)
	}
	for i, p := range pts {
		if p.T%(5*hour) == 0 {
			t.Fatalf("卖出量为 0 的桶应丢掉：%+v", p)
		}
		if i > 0 && p.T <= pts[i-1].T {
			t.Fatalf("应升序去重：%d after %d", p.T, pts[i-1].T)
		}
		if p.BuyVol != buy || p.SellVol != sell || p.Ratio != buy/sell {
			t.Fatalf("数值 %+v", p)
		}
	}
	if _, err := s.TakerVolume(context.Background(), "BTCUSDT", "2h", from, now.UnixMilli()); err == nil {
		t.Fatal("非法粒度应报错")
	}
}

// 大户持仓多空比：longAccount/shortAccount 是持仓占比；占比越界时只留比值；比值非正丢掉。
func TestTopTraderPositionRatio(t *testing.T) {
	now := time.Date(2026, 12, 21, 8, 30, 0, 0, time.UTC)
	hour := time.Hour.Milliseconds()
	srv, _ := flowServer(t, now, "/futures/data/topLongShortPositionRatio", func(ts int64) map[string]string {
		switch {
		case ts%(7*hour) == 0:
			return map[string]string{"longAccount": "0.5", "shortAccount": "0.5", "longShortRatio": "0"}
		case ts%(3*hour) == 0:
			return map[string]string{"longAccount": "1.5", "shortAccount": "-0.5", "longShortRatio": "1.9911"}
		}
		return map[string]string{"longAccount": "0.6657", "shortAccount": "0.3343", "longShortRatio": "1.9911"}
	})
	defer srv.Close()
	s := &Source{bases: []string{srv.URL}, http: srv.Client(), now: func() time.Time { return now }, perpBase: srv.URL}
	pts, err := s.TopTraderPositionRatio(context.Background(), "BTCUSDT", "1h", now.Add(-2*24*time.Hour).UnixMilli(), now.UnixMilli())
	if err != nil || len(pts) == 0 {
		t.Fatalf("pts=%d err=%v", len(pts), err)
	}
	for _, p := range pts {
		switch {
		case p.T%(7*hour) == 0:
			t.Fatalf("比值为 0 应丢掉：%+v", p)
		case p.T%(3*hour) == 0:
			if p.LongPct != nil || p.ShortPct != nil || p.Ratio != 1.9911 {
				t.Fatalf("占比越界应只留比值：%+v", p)
			}
		default:
			if p.LongPct == nil || *p.LongPct != 0.6657 || p.ShortPct == nil || *p.ShortPct != 0.3343 || p.Ratio != 1.9911 {
				t.Fatalf("pt=%+v", p)
			}
		}
	}
}

// 沿用 fapi 451 短路：短路期内不再发请求。
func TestTakerVolume451Gate(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		w.WriteHeader(http.StatusUnavailableForLegalReasons)
	}))
	defer srv.Close()
	now := time.Now()
	s := &Source{bases: []string{srv.URL}, http: srv.Client(), now: time.Now, perpBase: srv.URL}
	from := now.Add(-2 * time.Hour).UnixMilli()
	if _, err := s.TakerVolume(context.Background(), "BTCUSDT", "1H", from, now.UnixMilli()); err == nil {
		t.Fatal("451 应报错")
	}
	if _, err := s.TopTraderPositionRatio(context.Background(), "BTCUSDT", "1H", from, now.UnixMilli()); err == nil {
		t.Fatal("短路期内应直接报错")
	}
	if n.Load() != 1 {
		t.Fatalf("451 短路不应二次请求：%d", n.Load())
	}
}

// v8-G5 顺带修：持仓量、多空账户比首轮按默认 oiDays=30 取 now-30 天，正踩接口边界（主实例副本实测 http 400，永远同步不上）。
// 现在起点夹到 30 天以内，并按 500 个桶切窗口，区间前段不漏。
func TestOpenInterestAndLSRDefault30Days(t *testing.T) {
	now := time.Date(2026, 12, 21, 8, 30, 0, 0, time.UTC)
	hour := time.Hour.Milliseconds()
	floor := now.Add(-30*24*time.Hour + time.Hour).UnixMilli()
	floor -= floor % hour
	from := now.Add(-30 * 24 * time.Hour).UnixMilli()
	oiSrv, _ := flowServer(t, now, "/futures/data/openInterestHist", func(int64) map[string]string {
		return map[string]string{"symbol": "BTCUSDT", "sumOpenInterest": "120914.773", "sumOpenInterestValue": "6384940367.756"}
	})
	defer oiSrv.Close()
	s := &Source{bases: []string{oiSrv.URL}, http: oiSrv.Client(), now: func() time.Time { return now }, perpBase: oiSrv.URL}
	obs, err := s.OpenInterestHistory(context.Background(), "BTCUSDT", "1H", from, now.UnixMilli())
	if err != nil || len(obs) == 0 || obs[0].T != floor {
		t.Fatalf("持仓量 err=%v n=%d first=%v want %d", err, len(obs), obs, floor)
	}
	lsrSrv, _ := flowServer(t, now, "/futures/data/globalLongShortAccountRatio", func(int64) map[string]string {
		return map[string]string{"symbol": "BTCUSDT", "longAccount": "0.8078", "shortAccount": "0.1922", "longShortRatio": "4.2029"}
	})
	defer lsrSrv.Close()
	s = &Source{bases: []string{lsrSrv.URL}, http: lsrSrv.Client(), now: func() time.Time { return now }, perpBase: lsrSrv.URL}
	pts, err := s.LongShortRatio(context.Background(), "BTCUSDT", "1H", from, now.UnixMilli())
	if err != nil || len(pts) == 0 || pts[0].T != floor {
		t.Fatalf("多空比 err=%v n=%d want first %d", err, len(pts), floor)
	}
	for i := 1; i < len(pts); i++ {
		if pts[i].T != pts[i-1].T+hour {
			t.Fatalf("多空比中间有缺口：%d → %d", pts[i-1].T, pts[i].T)
		}
	}
}
