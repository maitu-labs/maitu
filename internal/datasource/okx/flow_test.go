package okx

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// v8-G5 假 rubik：按 end 向前、每页最多 limit 条、新的在前；包含未收盘的当前桶。
func rubikFlowServer(t *testing.T, now time.Time, path string, row func(ts int64) []string, requests *atomic.Int32) *httptest.Server {
	t.Helper()
	hour := time.Hour.Milliseconds()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		q := r.URL.Query()
		if r.URL.Path != path || q.Get("instId") != "BTC-USDT-SWAP" || q.Get("period") != "1H" {
			t.Errorf("bad request %s", r.URL)
		}
		if strings.Contains(path, "taker-volume") && q.Get("unit") != "0" {
			t.Errorf("主动买卖量应按币数请求 unit=0：%s", r.URL)
		}
		begin, _ := strconv.ParseInt(q.Get("begin"), 10, 64)
		end, _ := strconv.ParseInt(q.Get("end"), 10, 64)
		limit, _ := strconv.Atoi(q.Get("limit"))
		top := now.UnixMilli() - now.UnixMilli()%hour // 当前未收盘桶
		var parts []string
		for ts := top; ts >= begin && len(parts) < limit; ts -= hour {
			if ts >= end {
				continue
			}
			cols := append([]string{strconv.FormatInt(ts, 10)}, row(ts)...)
			parts = append(parts, `["`+strings.Join(cols, `","`)+`"]`)
		}
		fmt.Fprintf(w, `{"code":"0","msg":"","data":[%s]}`, strings.Join(parts, ","))
	}))
}

// 列序 [ts, sellVol, buyVol]：比值 = 第 3 列 / 第 2 列；卖出量为 0 的桶（1D 历史回 "0","0"）丢掉；未收盘桶丢掉；向前翻页。
func TestTakerVolumeColumnsAndPaging(t *testing.T) {
	now := time.Date(2026, 12, 21, 8, 30, 0, 0, time.UTC)
	hour := time.Hour.Milliseconds()
	var requests atomic.Int32
	buy, sell := 1796.4524, 1529.5854 // 运行时相除，和源里的计算同一精度（常量相除是精确值，末位会不同）
	srv := rubikFlowServer(t, now, "/api/v5/rubik/stat/taker-volume-contract", func(ts int64) []string {
		if ts%(6*hour) == 0 {
			return []string{"0", "0"}
		}
		return []string{"1529.5854", "1796.4524"}
	}, &requests)
	defer srv.Close()
	s := &Source{base: srv.URL, http: srv.Client(), now: func() time.Time { return now }}
	from := now.Add(-7 * 24 * time.Hour).UnixMilli()
	pts, err := s.TakerVolume(context.Background(), "BTCUSDT", "1H", from, now.UnixMilli())
	if err != nil {
		t.Fatal(err)
	}
	if requests.Load() < 2 {
		t.Fatalf("168 个桶每页 100 条应翻页：requests=%d", requests.Load())
	}
	top := now.UnixMilli() - now.UnixMilli()%hour
	if len(pts) == 0 || pts[len(pts)-1].T != top-hour {
		t.Fatalf("未收盘桶应丢掉，末条应为 %d：%+v", top-hour, pts[len(pts)-1])
	}
	for i, p := range pts {
		if p.T%(6*hour) == 0 {
			t.Fatalf("0/0 的桶应丢掉：%+v", p)
		}
		if p.SellVol != sell || p.BuyVol != buy || p.Ratio != buy/sell {
			t.Fatalf("列序不对：%+v", p)
		}
		if i > 0 && p.T <= pts[i-1].T {
			t.Fatalf("应升序：%d after %d", p.T, pts[i-1].T)
		}
		if p.T < from {
			t.Fatalf("越过 from：%d", p.T)
		}
	}
	// 应有条数：[from, 当前未收盘桶) 内的整点桶，去掉 6 小时整倍数那些。
	want := 0
	for ts := from - from%hour; ts < top; ts += hour {
		if ts >= from && ts%(6*hour) != 0 {
			want++
		}
	}
	if len(pts) != want {
		t.Fatalf("条数 %d want %d", len(pts), want)
	}
}

// 大户持仓多空比：只给比值，占比为 nil；非正比值丢掉；非法粒度报错。
func TestTopTraderPositionRatioOKX(t *testing.T) {
	now := time.Date(2026, 12, 21, 8, 30, 0, 0, time.UTC)
	hour := time.Hour.Milliseconds()
	var requests atomic.Int32
	srv := rubikFlowServer(t, now, "/api/v5/rubik/stat/contracts/long-short-position-ratio-contract-top-trader", func(ts int64) []string {
		if ts%(5*hour) == 0 {
			return []string{"-1"}
		}
		return []string{"0.8824742323706916"}
	}, &requests)
	defer srv.Close()
	s := &Source{base: srv.URL, http: srv.Client(), now: func() time.Time { return now }}
	pts, err := s.TopTraderPositionRatio(context.Background(), "BTCUSDT", "1h", now.Add(-24*time.Hour).UnixMilli(), now.UnixMilli())
	if err != nil || len(pts) == 0 {
		t.Fatalf("pts=%d err=%v", len(pts), err)
	}
	for _, p := range pts {
		if p.T%(5*hour) == 0 || p.Ratio != 0.8824742323706916 || p.LongPct != nil || p.ShortPct != nil {
			t.Fatalf("pt=%+v", p)
		}
	}
	if _, err := s.TopTraderPositionRatio(context.Background(), "BTCUSDT", "2H", 0, now.UnixMilli()); err == nil {
		t.Fatal("非法粒度应报错")
	}
}
