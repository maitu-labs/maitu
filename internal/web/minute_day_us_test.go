package web

import (
	"context"
	"errors"
	"math"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bensema/gotdx/proto"
	"github.com/bensema/gotdx/types"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
)

func TestUSExTargetAndSplitHelpers(t *testing.T) {
	for code, want := range map[string]struct {
		cat  uint8
		code string
		ok   bool
	}{
		"AAPL": {types.ExCategoryUSStock, "AAPL", true}, "QQQ": {types.ExCategoryUSStock, "QQQ", true},
		"IXIC": {types.ExCategoryIntlIndex, "A_IXIC", true}, "NDX": {types.ExCategoryIntlIndex, "A_NDX", true}, "SOX": {types.ExCategoryIntlIndex, "A_SOX", true},
		"SPX": {0, "", false}, "DJI": {0, "", false},
	} {
		cat, c, ok := usExTarget(code)
		if cat != want.cat || c != want.code || ok != want.ok {
			t.Errorf("%s → %d %s %v", code, cat, c, ok)
		}
	}
	actions := []store.IntlAction{{ExDate: "2026-06-12", SplitRatio: 10}, {ExDate: "2026-03-01", CashDiv: 0.3}}
	if r, ok := usSplitOn(actions, "2026-06-12"); !ok || r != 10 {
		t.Fatalf("split on ex date: %v %v", r, ok)
	}
	if _, ok := usSplitOn(actions, "2026-03-01"); ok {
		t.Fatal("a cash dividend is not a split")
	}
	// KLAC 2026-06-12 10:1：前收 2411.64、开盘 245 → 疑似拆股；跌 38%、跌 70%（3.3 倍，不接近整数）不算。
	// 注意：跌一半与 1 拆 2 只看比值分不开，没有拆股记录时宁可不算涨跌。
	if !usSuspectedSplit(2411.64, 245) || !usSuspectedSplit(100, 400.5) || usSuspectedSplit(100, 62) || usSuspectedSplit(100, 30) || usSuspectedSplit(100, 80) {
		t.Fatal("suspected split heuristic")
	}
}

func TestUSPointsMapping(t *testing.T) {
	loc := market.USMeta.Location()
	open := time.Date(2026, 11, 27, 9, 30, 0, 0, loc) // 感恩节次日，13:00 提前收盘
	list := make([]proto.ExTickChartData, 390)
	for k := range list {
		list[k] = proto.ExTickChartData{Time: "22:31", Price: 300 + float64(k)/100, Avg: 299, Vol: 1000}
	}
	pts := usPointsFromEx(list, open, 210, true)
	if len(pts) != 210 || pts[0].Label != "09:31" || pts[209].Label != "13:00" || pts[0].Avg != 299 || pts[0].Vol != 1000 {
		t.Fatalf("ex points: n=%d first=%+v last=%+v", len(pts), pts[0], pts[len(pts)-1])
	}
	if pts[209].Vol != 1000+180*1000 {
		t.Fatalf("volume after the early close folds into the last minute: %v", pts[209].Vol)
	}
	if idx := usPointsFromEx(list, open, 390, false); idx[0].Avg != 0 {
		t.Fatal("index points carry no average")
	}
	ms := open.UnixMilli()
	bars := []ds.IntradayBar{
		{T: ms + 60_000, Close: 101, Volume: 300},
		{T: ms, Close: 100, Volume: 100},
		{T: ms, Close: 100, Volume: 100}, // 重复的一根去掉
		{T: ms - 60_000, Close: 99},      // 开盘前的不要
		{T: ms + 400*60_000, Close: 1},   // 收盘后的不要
	}
	yp := usPointsFromBars(bars, open, 390, true)
	if len(yp) != 2 || yp[0].I != 0 || yp[1].I != 1 || yp[1].Label != "09:32" || math.Abs(yp[1].Avg-(100*100+101*300)/400.0) > 1e-9 {
		t.Fatalf("yahoo points: %+v", yp)
	}
}

func usMinuteDayServer(t *testing.T, fetch usExFetch) (*Server, http.Handler, *store.Store) {
	t.Helper()
	srv, h, st := newTestServerWithStore(t)
	srv.now = func() time.Time { return time.Date(2026, 12, 21, 22, 0, 0, 0, time.UTC) } // 美东 12-21 17:00
	srv.usExFetch = fetch
	return srv, h, st
}

func exList(n int, price float64) []proto.ExTickChartData {
	out := make([]proto.ExTickChartData, n)
	for k := range out {
		out[k] = proto.ExTickChartData{Price: price + float64(k%7)/100, Avg: price, Vol: 1000}
	}
	out[n-1].Price = price
	return out
}

func TestSecurityUSMinuteDaySplitDayAndCache(t *testing.T) {
	var calls atomic.Int32
	_, h, st := usMinuteDayServer(t, func(_ context.Context, date uint32, cat uint8, code string) ([]proto.ExTickChartData, string, int, error) {
		calls.Add(1)
		if date == 20260612 && cat == types.ExCategoryUSStock && code == "KLAC" {
			return exList(390, 254.54), "tdx-ex", 2, nil
		}
		return nil, "", 6, nil
	})
	ctx := context.Background()
	if _, err := st.UpsertIntlBars(ctx, job.USMarketID, "KLAC", "test", []store.IntlBar{
		{Date: "2026-06-11", Open: 2400, High: 2420, Low: 2390, Close: 2411.64, Volume: 1e6},
		{Date: "2026-06-12", Open: 245, High: 256, Low: 244, Close: 254.54, Volume: 1.0069e7, Amount: 2.5e9},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertIntlActions(ctx, job.USMarketID, "KLAC", "test", []store.IntlAction{{ExDate: "2026-06-12", SplitRatio: 10}}); err != nil {
		t.Fatal(err)
	}
	cookies := testAdminCookies(t, h)
	code, md := getMinuteDay(t, h, cookies, "/api/securities/us/KLAC/minute-day?date=2026-06-12")
	if code != http.StatusOK || !md.Available || len(md.Points) != 390 || md.Session != "us" || md.Slots != 390 || md.TZOffset != -4*3600 {
		t.Fatalf("code=%d md=%+v", code, md)
	}
	if md.Attempts != 2 || md.PriceNote != "" {
		t.Fatalf("attempts and price note on the split day itself: %d %q", md.Attempts, md.PriceNote)
	}
	if md.PreClose != 241.164 || !strings.Contains(md.PreCloseNote, "拆股") {
		t.Fatalf("split-day pre close must be scaled by the ratio: %v %q", md.PreClose, md.PreCloseNote)
	}
	if md.Open != 245 || md.High != 256 || md.Close != 254.54 || md.Volume != 1.0069e7 || math.Abs(md.ChangePct-(254.54/241.164-1)*100) > 1e-9 {
		t.Fatalf("ohlc from the local raw daily bar: %+v", md)
	}
	if want := time.Date(2026, 6, 12, 9, 31, 0, 0, market.USMeta.Location()).Unix(); md.Points[0].T != want || md.Points[0].Label != "09:31" {
		t.Fatalf("first slot at 09:31 ET: %+v", md.Points[0])
	}
	n := calls.Load()
	if _, again := getMinuteDay(t, h, cookies, "/api/securities/us/KLAC/minute-day?date=2026-06-12"); !again.Cached || calls.Load() != n {
		t.Fatal("past US days are cached")
	}
}

func TestSecurityUSMinuteDayRangeAndErrors(t *testing.T) {
	var calls atomic.Int32
	var fail atomic.Bool
	srv, h, _ := usMinuteDayServer(t, func(_ context.Context, date uint32, cat uint8, code string) ([]proto.ExTickChartData, string, int, error) {
		calls.Add(1)
		if fail.Load() {
			return nil, "", 6, errors.New("dial tcp: i/o timeout")
		}
		if code == "A_IXIC" {
			return exList(390, 22617.73), "tdx-ex", 1, nil
		}
		return nil, "", 6, nil // 超出范围：全 0
	})
	cookies := testAdminCookies(t, h)
	// 超出范围：按实测写“稳定可回看约半年……可以稍后重试”，可重试；10 分钟内同一天不再自动换遍主站，用户点“重试”时照取
	_, md := getMinuteDay(t, h, cookies, "/api/securities/us/AAPL/minute-day?date=2025-06-20")
	if md.Available || !strings.Contains(md.Reason, "约半年") || !md.Retryable || md.Attempts != 6 {
		t.Fatalf("out of range: %+v", md)
	}
	n := calls.Load()
	getMinuteDay(t, h, cookies, "/api/securities/us/AAPL/minute-day?date=2025-06-20")
	if calls.Load() != n {
		t.Fatal("a day that missed on every host is not retried automatically within the cooldown")
	}
	getMinuteDay(t, h, cookies, "/api/securities/us/AAPL/minute-day?date=2025-06-20&retry=1")
	if calls.Load() != n+1 {
		t.Fatal("an explicit retry skips the cooldown")
	}
	srv.now = func() time.Time { return time.Date(2026, 12, 21, 22, 11, 0, 0, time.UTC) } // 11 分钟后冷却已过
	getMinuteDay(t, h, cookies, "/api/securities/us/AAPL/minute-day?date=2025-06-20")
	if calls.Load() != n+2 {
		t.Fatal("the cooldown is 10 minutes")
	}
	// 纳斯达克综合：类别 12 的 A_IXIC，不画均价线与量柱
	_, idx := getMinuteDay(t, h, cookies, "/api/securities/us/IXIC/minute-day?date=2026-11-20")
	if !idx.Available || idx.HasAvg || idx.Points[0].Avg != 0 || idx.Points[0].Vol != 0 || idx.Volume != 0 {
		t.Fatalf("index: %+v", idx)
	}
	// 标普 500 扩展行情没有，超出 Yahoo 的 30 天写明
	if _, spx := getMinuteDay(t, h, cookies, "/api/securities/us/SPX/minute-day?date=2026-06-01"); spx.Available || !strings.Contains(spx.Reason, "30 天") {
		t.Fatalf("spx: %+v", spx)
	}
	// 休市、当天、未来、坏参数
	if _, hol := getMinuteDay(t, h, cookies, "/api/securities/us/AAPL/minute-day?date=2026-11-26"); hol.Available || hol.Reason == "" {
		t.Fatalf("thanksgiving: %+v", hol)
	}
	srv.now = func() time.Time { return time.Date(2026, 12, 21, 16, 0, 0, 0, time.UTC) } // 美东 11:00，盘中
	if _, live := getMinuteDay(t, h, cookies, "/api/securities/us/AAPL/minute-day?date=2026-12-21"); !live.Live {
		t.Fatalf("today in session goes to the 1-minute tab: %+v", live)
	}
	for _, path := range []string{"/api/securities/us/AAPL/minute-day?date=2026-12-23", "/api/securities/us/AAPL/minute-day?date=x", "/api/securities/us/a$b/minute-day?date=2026-11-20"} {
		if code, _ := getMinuteDay(t, h, cookies, path); code != http.StatusBadRequest {
			t.Fatalf("%s: %d", path, code)
		}
	}
	// 上游都不通：502
	fail.Store(true)
	if code, _ := getMinuteDay(t, h, cookies, "/api/securities/us/MSFT/minute-day?date=2026-11-19"); code != http.StatusBadGateway {
		t.Fatalf("upstream down: %d", code)
	}
}

// 全局并发上限：同时发 5 个不同日期的请求，任一时刻在取扩展行情的不超过 minuteDayUSConcurrency 个。
func TestSecurityUSMinuteDayConcurrencyCap(t *testing.T) {
	var inFlight, peak atomic.Int32
	release := make(chan struct{})
	_, h, _ := usMinuteDayServer(t, func(_ context.Context, date uint32, cat uint8, code string) ([]proto.ExTickChartData, string, int, error) {
		n := inFlight.Add(1)
		for {
			p := peak.Load()
			if n <= p || peak.CompareAndSwap(p, n) {
				break
			}
		}
		<-release
		inFlight.Add(-1)
		return exList(390, 300), "tdx-ex", 1, nil
	})
	cookies := testAdminCookies(t, h)
	dates := []string{"2026-11-16", "2026-11-17", "2026-11-18", "2026-11-19", "2026-11-20"}
	done := make(chan int, len(dates))
	for _, d := range dates {
		go func(d string) {
			code, _ := getMinuteDay(t, h, cookies, "/api/securities/us/AAPL/minute-day?date="+d)
			done <- code
		}(d)
	}
	deadline := time.Now().Add(3 * time.Second)
	for inFlight.Load() < minuteDayUSConcurrency && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond) // 给其余请求时间去抢闸门
	if got := inFlight.Load(); got != minuteDayUSConcurrency {
		t.Fatalf("in flight while blocked: %d, want %d", got, minuteDayUSConcurrency)
	}
	close(release)
	for range dates {
		if code := <-done; code != http.StatusOK {
			t.Fatalf("queued request: %d", code)
		}
	}
	if p := peak.Load(); p > minuteDayUSConcurrency {
		t.Fatalf("peak concurrency %d exceeds the cap", p)
	}
}

// 这一天之后发生过拆股：卡片注明分时是当时的实际成交价，与前复权日 K 刻度不同。
func TestSecurityUSMinuteDaySplitAfterNote(t *testing.T) {
	_, h, st := usMinuteDayServer(t, func(_ context.Context, date uint32, cat uint8, code string) ([]proto.ExTickChartData, string, int, error) {
		return exList(390, 2400), "tdx-ex", 1, nil
	})
	if _, err := st.UpsertIntlActions(context.Background(), job.USMarketID, "KLAC", "test", []store.IntlAction{{ExDate: "2026-06-12", SplitRatio: 10}}); err != nil {
		t.Fatal(err)
	}
	cookies := testAdminCookies(t, h)
	if _, md := getMinuteDay(t, h, cookies, "/api/securities/us/KLAC/minute-day?date=2026-06-10"); !strings.Contains(md.PriceNote, "实际成交价") {
		t.Fatalf("a day before a later split: %+v", md.PriceNote)
	}
	if _, md := getMinuteDay(t, h, cookies, "/api/securities/us/KLAC/minute-day?date=2026-06-15"); md.PriceNote != "" {
		t.Fatalf("after the split there is no scale difference: %q", md.PriceNote)
	}
}

// 提前收盘日：210 个分钟槽，末点价格对齐日线收盘（扩展行情最后一分钟没更新到收盘竞价价）。
func TestSecurityUSMinuteDayEarlyCloseAlignsClose(t *testing.T) {
	_, h, st := usMinuteDayServer(t, func(_ context.Context, date uint32, cat uint8, code string) ([]proto.ExTickChartData, string, int, error) {
		l := exList(390, 357.80)
		for k := 210; k < 390; k++ {
			l[k] = proto.ExTickChartData{Price: 357.80}
		}
		l[389].Vol = 6646142
		return l, "tdx-ex", 1, nil
	})
	if _, err := st.UpsertIntlBars(context.Background(), job.USMarketID, "AAPL", "test", []store.IntlBar{
		{Date: "2026-11-26", Close: 355.58}, {Date: "2026-11-27", Open: 357.9, High: 359, Low: 356.5, Close: 358.54, Volume: 2.1e7},
	}); err != nil {
		t.Fatal(err)
	}
	cookies := testAdminCookies(t, h)
	_, md := getMinuteDay(t, h, cookies, "/api/securities/us/AAPL/minute-day?date=2026-11-27")
	last := md.Points[len(md.Points)-1]
	if md.Slots != 210 || len(md.Points) != 210 || last.Label != "13:00" || last.Price != 358.54 || last.Vol < 6646142 {
		t.Fatalf("early close: slots=%d n=%d last=%+v", md.Slots, len(md.Points), last)
	}
}
