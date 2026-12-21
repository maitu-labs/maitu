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
	_, h, st := usMinuteDayServer(t, func(_ context.Context, date uint32, cat uint8, code string) ([]proto.ExTickChartData, string, error) {
		calls.Add(1)
		if date == 20260612 && cat == types.ExCategoryUSStock && code == "KLAC" {
			return exList(390, 254.54), "tdx-ex", nil
		}
		return nil, "", nil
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
	srv, h, _ := usMinuteDayServer(t, func(_ context.Context, date uint32, cat uint8, code string) ([]proto.ExTickChartData, string, error) {
		calls.Add(1)
		if fail.Load() {
			return nil, "", errors.New("dial tcp: i/o timeout")
		}
		if code == "A_IXIC" {
			return exList(390, 22617.73), "tdx-ex", nil
		}
		return nil, "", nil // 超出范围：全 0
	})
	cookies := testAdminCookies(t, h)
	// 超出范围：写明只能回看约 1 年；一小时内同一天不再换遍主站
	_, md := getMinuteDay(t, h, cookies, "/api/securities/us/AAPL/minute-day?date=2025-06-20")
	if md.Available || !strings.Contains(md.Reason, "约 1 年") {
		t.Fatalf("out of range: %+v", md)
	}
	n := calls.Load()
	getMinuteDay(t, h, cookies, "/api/securities/us/AAPL/minute-day?date=2025-06-20")
	if calls.Load() != n {
		t.Fatal("a day that missed on every host is not retried within the hour")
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
