package csindex

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
)

func TestParsePerf(t *testing.T) {
	body := `{"code":"200","msg":"Success","data":[
		{"tradeDate":"20000101","indexCode":"000300","close":1000,"peg":13.0,"tradingValue":1},
		{"tradeDate":"20110629","indexCode":"000300","close":3000,"peg":null,"tradingValue":null},
		{"tradeDate":"20261124","indexCode":"000300","close":3963.82,"peg":13.06,"tradingValue":5068.66}]}`
	rows, err := ParsePerf([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	// 20000101 是周六（非交易日），应丢弃
	if len(rows) != 2 || rows[1].Date != "2026-11-24" {
		t.Fatalf("rows %+v", rows)
	}
	pe := Points(rows, func(r Row) *float64 { return r.PE })
	if len(pe) != 1 || pe[0].Value != 13.06 { // 2011-06-29 PE 为空，跳过
		t.Fatalf("pe %+v", pe)
	}
	cl := Points(rows, func(r Row) *float64 { return r.Close })
	if len(cl) != 2 || cl[0].Date != "2011-06-29" {
		t.Fatalf("close %+v", cl)
	}
}

// 实测响应（2026-12-20 抓取，startDate=20210101&endDate=20210106）：第一行是元旦的回显行，
// 除日期外与 2021-01-04 完全相同；早先按两年一段回填时这一行被当成 2021-01-01 的收盘价写进了本地库。
const perfHolidayEcho = `{"code":"200","msg":"Success","data":[
{"tradeDate":"20210101","indexCode":"000300","indexNameCnAll":"沪深300指数","indexNameCn":"沪深300","indexNameEnAll":"CSI 300 Index","indexNameEn":"CSI 300","open":5212.93,"high":5284.43,"low":5190.94,"close":5267.72,"change":56.43,"changePct":1.08,"tradingVol":2.11711382E10,"tradingValue":4527.96,"consNumber":300.0,"peg":17.41},
{"tradeDate":"20210104","indexCode":"000300","indexNameCnAll":"沪深300指数","indexNameCn":"沪深300","indexNameEnAll":"CSI 300 Index","indexNameEn":"CSI 300","open":5212.93,"high":5284.43,"low":5190.94,"close":5267.72,"change":56.43,"changePct":1.08,"tradingVol":2.11711382E10,"tradingValue":4527.96,"consNumber":300.0,"peg":17.41},
{"tradeDate":"20210105","indexCode":"000300","indexNameCnAll":"沪深300指数","indexNameCn":"沪深300","indexNameEnAll":"CSI 300 Index","indexNameEn":"CSI 300","open":5245.84,"high":5368.5,"low":5234.38,"close":5368.5,"change":100.79,"changePct":1.91,"tradingVol":2.24931159E10,"tradingValue":4980.42,"consNumber":300.0,"peg":17.7},
{"tradeDate":"20210106","indexCode":"000300","indexNameCnAll":"沪深300指数","indexNameCn":"沪深300","indexNameEnAll":"CSI 300 Index","indexNameEn":"CSI 300","open":5386.51,"high":5433.47,"low":5341.43,"close":5417.67,"change":49.16,"changePct":0.92,"tradingVol":1.93773444E10,"tradingValue":4444.34,"consNumber":300.0,"peg":17.88}],"success":true}`

func TestParsePerfDropsHolidayEcho(t *testing.T) {
	rows, err := ParsePerf([]byte(perfHolidayEcho))
	if err != nil {
		t.Fatal(err)
	}
	var dates []string
	for _, r := range rows {
		dates = append(dates, r.Date)
	}
	if strings.Join(dates, ",") != "2021-01-04,2021-01-05,2021-01-06" {
		t.Fatalf("dates %v", dates)
	}
	if *rows[0].Close != 5267.72 {
		t.Fatalf("2021-01-04 close %v", *rows[0].Close)
	}
}

// 实测 H00300（沪深300 全收益）在 2018-06-18 端午有一行：收盘价与前后都不同，成交量、成交额为 0。
// 早年（2005 年）所有行的成交量都是 0，这种响应不能整段丢。
func TestParsePerfDropsIdleHolidayRow(t *testing.T) {
	body := `{"code":"200","data":[
		{"tradeDate":"20180615","indexCode":"H00300","close":4613.77,"tradingVol":8548889325.0,"tradingValue":1095.35},
		{"tradeDate":"20180618","indexCode":"H00300","close":4614.35,"tradingVol":0.0,"tradingValue":0.0},
		{"tradeDate":"20180619","indexCode":"H00300","close":4451.68,"tradingVol":16070654210.0,"tradingValue":1938.49}]}`
	rows, err := ParsePerf([]byte(body))
	if err != nil || len(rows) != 2 || rows[0].Date != "2018-06-15" || rows[1].Date != "2018-06-19" {
		t.Fatalf("rows %+v err %v", rows, err)
	}
	early := `{"code":"200","data":[
		{"tradeDate":"20050101","indexCode":"H00300","close":982.79,"tradingVol":0.0,"tradingValue":0.0},
		{"tradeDate":"20050104","indexCode":"H00300","close":982.79,"tradingVol":0.0,"tradingValue":0.0},
		{"tradeDate":"20050105","indexCode":"H00300","close":992.56,"tradingVol":0.0,"tradingValue":0.0}]}`
	rows, err = ParsePerf([]byte(early))
	if err != nil || len(rows) != 2 || rows[0].Date != "2005-01-04" {
		t.Fatalf("early rows %+v err %v", rows, err)
	}
}

// 实测 H00300 跨“成交量从无到有”的变化点（2009-10-21 起才有成交量）：两年一段的 2009–2010 段就是这样，
// 前半段成交量为 0 的真实交易日一行都不能丢。
const perfVolumeStarts = `{"code":"200","data":[
{"tradeDate":"20091012","indexCode":"H00300","close":3296.41,"tradingVol":0.0,"tradingValue":0.0},
{"tradeDate":"20091013","indexCode":"H00300","close":3345.45,"tradingVol":0.0,"tradingValue":0.0},
{"tradeDate":"20091014","indexCode":"H00300","close":3375.65,"tradingVol":0.0,"tradingValue":0.0},
{"tradeDate":"20091015","indexCode":"H00300","close":3388.46,"tradingVol":0.0,"tradingValue":0.0},
{"tradeDate":"20091016","indexCode":"H00300","close":3390.62,"tradingVol":0.0,"tradingValue":0.0},
{"tradeDate":"20091019","indexCode":"H00300","close":3482.09,"tradingVol":0.0,"tradingValue":0.0},
{"tradeDate":"20091020","indexCode":"H00300","close":3532.73,"tradingVol":0.0,"tradingValue":0.0},
{"tradeDate":"20091021","indexCode":"H00300","close":3524.06,"tradingVol":8348894002.0,"tradingValue":1174.45},
{"tradeDate":"20091022","indexCode":"H00300","close":3501.11,"tradingVol":6093658334.0,"tradingValue":879.79},
{"tradeDate":"20091023","indexCode":"H00300","close":3570.07,"tradingVol":8672542956.0,"tradingValue":1209.09},
{"tradeDate":"20091026","indexCode":"H00300","close":3571.1,"tradingVol":6844252456.0,"tradingValue":978.01},
{"tradeDate":"20091027","indexCode":"H00300","close":3467.01,"tradingVol":7420955106.0,"tradingValue":1052.29},
{"tradeDate":"20091028","indexCode":"H00300","close":3482.29,"tradingVol":6259484984.0,"tradingValue":862.29},
{"tradeDate":"20091029","indexCode":"H00300","close":3396.23,"tradingVol":6130535440.0,"tradingValue":844.15},
{"tradeDate":"20091030","indexCode":"H00300","close":3431.08,"tradingVol":6064706273.0,"tradingValue":842.26}]}`

func TestParsePerfKeepsRowsBeforeVolumeStarts(t *testing.T) {
	rows, err := ParsePerf([]byte(perfVolumeStarts))
	if err != nil || len(rows) != 15 || rows[0].Date != "2009-10-12" || rows[6].Date != "2009-10-20" {
		t.Fatalf("real response: %d rows %v", len(rows), err)
	}
	// 合成：前 10 行成交量为 0、后 10 行有成交量，全部保留；后段中间夹一行零成交，只丢这一行。
	var b strings.Builder
	b.WriteString(`{"code":"200","data":[`)
	day := time.Date(2009, 9, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 21; {
		if wd := day.Weekday(); wd != time.Saturday && wd != time.Sunday {
			vol := 0.0
			if i >= 10 && i != 15 {
				vol = 1e9 + float64(i)
			}
			if i > 0 {
				b.WriteString(",")
			}
			fmt.Fprintf(&b, `{"tradeDate":"%s","close":%d,"tradingVol":%g,"tradingValue":%g}`, day.Format("20060102"), 3000+i, vol, vol/1e7)
			i++
		}
		day = day.AddDate(0, 0, 1)
	}
	b.WriteString(`]}`)
	rows, err = ParsePerf([]byte(b.String()))
	if err != nil || len(rows) != 20 {
		t.Fatalf("synthetic: %d rows %v", len(rows), err)
	}
	for _, r := range rows {
		if *r.Close == 3015 {
			t.Fatalf("idle row between two traded days should be dropped: %+v", r)
		}
	}
}

// 增量同步从假期第一天开始、到假期最后一天为止（endDate 多传 1 天落在节后第一个交易日）：
// 实测接口回 [假期第一天的回显行, 节后第一天]；回显行先被认出，节后那天再按 to 裁掉，结果为空，不能留下假期行。
func TestFetchPerfHolidayWindowKeepsNothing(t *testing.T) {
	body := `{"code":"200","data":[
		{"tradeDate":"20251001","close":4709.48,"open":4650.1,"tradingVol":34767869600.0,"tradingValue":5000.1,"peg":14.1},
		{"tradeDate":"20251009","close":4709.48,"open":4650.1,"tradingVol":34767869600.0,"tradingValue":5000.1,"peg":14.1}]}`
	client := &http.Client{Transport: transportFunc(func(req *http.Request) (*http.Response, error) {
		if got := req.URL.Query().Get("startDate") + "-" + req.URL.Query().Get("endDate"); got != "20251001-20251009" {
			return nil, fmt.Errorf("wrong window %s", got)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	from := time.Date(2025, 10, 1, 0, 0, 0, 0, time.UTC)
	rows, err := FetchPerf(t.Context(), client, "000300", from, from.AddDate(0, 0, 7))
	if err != nil || len(rows) != 0 {
		t.Fatalf("rows %+v err %v", rows, err)
	}
	// 窗口跨过节后第一天：只留真实的那一天。
	rows, err = ParsePerf([]byte(body))
	if err != nil || len(rows) != 1 || rows[0].Date != "2025-10-09" {
		t.Fatalf("rows %+v err %v", rows, err)
	}
}

func TestParsePerfError(t *testing.T) {
	if _, err := ParsePerf([]byte(`{"code":"500","msg":"服务器异常","data":null}`)); err == nil {
		t.Fatal("want error")
	}
}

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestFetchCloseAndPESharePerfRequest(t *testing.T) {
	var calls atomic.Int32
	client := &http.Client{Transport: transportFunc(func(req *http.Request) (*http.Response, error) {
		calls.Add(1)
		if req.URL.Query().Get("endDate") != "20261201" {
			return nil, fmt.Errorf("wrong endDate: %s", req.URL.Query().Get("endDate"))
		}
		time.Sleep(30 * time.Millisecond)
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"code":"200","data":[{"tradeDate":"20261130","close":4114.32,"peg":13.37},{"tradeDate":"20261201","close":5000,"peg":14}]}`))}, nil
	})}
	now := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	s := &Source{http: client, now: func() time.Time { return now }}
	var wg sync.WaitGroup
	for _, metric := range []struct {
		id    ds.MetricID
		value float64
	}{{ds.CNHS300Close, 4114.32}, {ds.CNHS300PE, 13.37}} {
		wg.Go(func() {
			pts, err := s.Fetch(t.Context(), metric.id, now.AddDate(0, 0, -2), now)
			if err != nil || len(pts) != 1 || pts[0].Value != metric.value {
				t.Errorf("%s: %v, %v", metric.id, pts, err)
			}
		})
	}
	wg.Wait()
	if n := calls.Load(); n != 1 {
		t.Fatalf("upstream requests: %d", n)
	}
}

// 仅用于本地夹具，进程级限速和取消另有独立用例。
func offlinePace(ctx context.Context) error { return ctx.Err() }

func TestPerfCacheDoesNotKeep403(t *testing.T) {
	cache := PerfCache{pace: offlinePace}
	now := time.Now()
	_, err := cache.Fetch(t.Context(), "000300", now, now, func(context.Context) ([]Row, error) {
		return nil, &ds.HTTPError{Status: 403}
	})
	if !ds.IsBlocked(err) {
		t.Fatalf("expected first request to be rejected: %v", err)
	}
	rows, err := cache.Fetch(t.Context(), "000300", now, now, func(context.Context) ([]Row, error) {
		return []Row{{Date: now.Format(time.DateOnly), Close: new(100.0)}}, nil
	})
	if err != nil || len(rows) != 1 {
		t.Fatalf("retry: %v %v", rows, err)
	}
}

// 估值雷达与外部插件通过 SharedPerfCache 预热的结果，内置指标源直接复用，不再请求官网。
func TestSourceUsesSharedPerfCache(t *testing.T) {
	if SharedPerfCache() != SharedPerfCache() {
		t.Fatal("shared cache is not a single instance")
	}
	from := time.Date(2025, 3, 3, 0, 0, 0, 0, time.UTC)
	to := from.AddDate(0, 0, 4)
	if _, err := SharedPerfCache().Fetch(t.Context(), "000300", from, to, func(context.Context) ([]Row, error) {
		return []Row{{Date: "2025-03-05", Close: new(5800.0), PE: new(25.0)}}, nil
	}); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	client := &http.Client{Transport: transportFunc(func(*http.Request) (*http.Response, error) {
		calls.Add(1)
		return nil, fmt.Errorf("unexpected upstream request")
	})}
	s := &Source{http: client, now: func() time.Time { return to.AddDate(0, 0, 1) }}
	pts, err := s.Fetch(t.Context(), ds.CNHS300PE, from, to)
	if err != nil || len(pts) != 1 || pts[0].Value != 25 || calls.Load() != 0 {
		t.Fatalf("shared cache miss: %v %v calls=%d", pts, err, calls.Load())
	}
}

// V3：临时失败（5xx、超时）按退避重试，每次重试都经过限速；403 立即返回、不重试也不入缓存。
func TestPerfCacheRetriesTransientFailures(t *testing.T) {
	cache := PerfCache{backoff: []time.Duration{0, 0, 0}}
	now := time.Now()
	paced := 0
	cache.pace = func(ctx context.Context) error { paced++; return ctx.Err() }
	calls := 0
	rows, err := cache.Fetch(t.Context(), "000300", now, now, func(context.Context) ([]Row, error) {
		calls++
		if calls < 3 {
			return nil, &ds.HTTPError{Status: 502}
		}
		return []Row{{Date: now.Format(time.DateOnly), Close: new(100.0)}}, nil
	})
	if err != nil || len(rows) != 1 || calls != 3 || paced != 3 {
		t.Fatalf("rows=%v err=%v calls=%d paced=%d", rows, err, calls, paced)
	}

	blocked := PerfCache{pace: offlinePace, backoff: []time.Duration{0, 0, 0}}
	calls = 0
	if _, err := blocked.Fetch(t.Context(), "000300", now, now, func(context.Context) ([]Row, error) {
		calls++
		return nil, &ds.HTTPError{Status: 403}
	}); !ds.IsBlocked(err) || calls != 1 {
		t.Fatalf("403 must not be retried: err=%v calls=%d", err, calls)
	}

	failing := PerfCache{pace: offlinePace, backoff: []time.Duration{0, 0}}
	calls = 0
	if _, err := failing.Fetch(t.Context(), "000300", now, now, func(context.Context) ([]Row, error) {
		calls++
		return nil, context.DeadlineExceeded
	}); err == nil || calls != 2 {
		t.Fatalf("persistent timeout: err=%v calls=%d", err, calls)
	}
	rows, err = failing.Fetch(t.Context(), "000300", now, now, func(context.Context) ([]Row, error) {
		return []Row{{Date: now.Format(time.DateOnly), Close: new(101.0)}}, nil
	})
	if err != nil || len(rows) != 1 || *rows[0].Close != 101 {
		t.Fatalf("failures must not be cached: %v %v", rows, err)
	}
}

func TestRetryablePerf(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{&ds.HTTPError{Status: 403}, false},
		{&ds.HTTPError{Status: 429}, false},
		{&ds.HTTPError{Status: 404}, false},
		{&ds.HTTPError{Status: 503}, true},
		{fmt.Errorf("csindex perf 000300: %w", context.DeadlineExceeded), true},
		{fmt.Errorf("csindex: code 500: 服务器异常"), false},
	} {
		if got := retryablePerf(tc.err); got != tc.want {
			t.Errorf("%v: got %v want %v", tc.err, got, tc.want)
		}
	}
}

func TestPerfSegmentsSplitLongRanges(t *testing.T) {
	from := time.Date(2005, 1, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	segs := PerfSegments(from, to)
	if len(segs) != 11 || !segs[0][0].Equal(from) || !segs[len(segs)-1][1].Equal(to) {
		t.Fatalf("segments: %v", segs)
	}
	for i := 1; i < len(segs); i++ {
		if !segs[i][0].Equal(segs[i-1][1].AddDate(0, 0, 1)) {
			t.Fatalf("segments must be contiguous: %v / %v", segs[i-1], segs[i])
		}
	}
	if short := PerfSegments(to.AddDate(0, 0, -10), to); len(short) != 1 {
		t.Fatalf("daily incremental range must stay one request: %v", short)
	}
}

func TestFetchPerfSegmentsMergesAndRetriesPerSegment(t *testing.T) {
	cache := PerfCache{pace: offlinePace, backoff: []time.Duration{0, 0}}
	from := time.Date(2021, 1, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, 6, 30, 0, 0, 0, 0, time.UTC)
	calls := map[string]int{}
	rows, err := FetchPerfSegments(t.Context(), &cache, "000300", from, to, func(_ context.Context, a, b time.Time) ([]Row, error) {
		key := a.Format(time.DateOnly)
		calls[key]++
		if key == "2023-01-01" && calls[key] == 1 {
			return nil, &ds.HTTPError{Status: 502} // 中间一段第一次失败，只重试这一段
		}
		return []Row{{Date: a.Format(time.DateOnly), Close: new(1.0)}, {Date: b.Format(time.DateOnly), Close: new(2.0)}}, nil
	})
	if err != nil || len(rows) != 6 || rows[0].Date != "2021-01-01" || rows[len(rows)-1].Date != "2026-06-30" {
		t.Fatalf("rows=%v err=%v", rows, err)
	}
	if calls["2021-01-01"] != 1 || calls["2023-01-01"] != 2 || calls["2025-01-01"] != 1 {
		t.Fatalf("calls: %v", calls)
	}
}

// V3：同一时刻只有一个中证官网请求在途（不同指数、不同区间也一样）。
func TestPerfCacheSerializesRequests(t *testing.T) {
	cache := PerfCache{pace: offlinePace}
	var inFlight, peak atomic.Int32
	var wg sync.WaitGroup
	now := time.Now()
	for i := range 3 {
		wg.Go(func() {
			_, _ = cache.Fetch(t.Context(), fmt.Sprintf("00098%d", i), now, now, func(context.Context) ([]Row, error) {
				n := inFlight.Add(1)
				for {
					old := peak.Load()
					if n <= old || peak.CompareAndSwap(old, n) {
						break
					}
				}
				time.Sleep(20 * time.Millisecond)
				inFlight.Add(-1)
				return []Row{{Date: now.Format(time.DateOnly), Close: new(1.0)}}, nil
			})
		})
	}
	wg.Wait()
	if peak.Load() != 1 {
		t.Fatalf("concurrent csindex requests: %d", peak.Load())
	}
}

// V3：长历史某一段被 403 时，带回失败前已拿到的部分（调用方先落库，下次从断点续拉）。
func TestFetchReturnsPartialHistoryOnBlockedSegment(t *testing.T) {
	client := &http.Client{Transport: transportFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Query().Get("startDate") != "19980105" {
			return &http.Response{StatusCode: http.StatusForbidden, Body: io.NopCloser(strings.NewReader("blocked"))}, nil
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"code":"200","data":[{"tradeDate":"19980105","close":1000,"peg":20},{"tradeDate":"19991230","close":1100,"peg":21}]}`))}, nil
	})}
	from := time.Date(1998, 1, 5, 0, 0, 0, 0, time.UTC) // 区间只在本测试里使用，避免命中共享缓存
	to := time.Date(2001, 6, 29, 0, 0, 0, 0, time.UTC)
	s := &Source{http: client, now: func() time.Time { return to.AddDate(0, 0, 1) }}
	_, err := s.Fetch(t.Context(), ds.CNHS300PE, from, to)
	var partial *ds.PartialFetchError
	if !errors.As(err, &partial) || partial.Source != Name || len(partial.Points) != 2 || partial.Points[1].Value != 21 || !ds.IsBlocked(err) {
		t.Fatalf("partial: %+v err=%v", partial, err)
	}
}

func TestPerfCacheFetchOnceDoesNotRetry(t *testing.T) {
	cache := PerfCache{pace: offlinePace, backoff: []time.Duration{0, 0, 0}}
	now := time.Now()
	calls := 0
	if _, err := cache.FetchOnce(t.Context(), "000922", now, now, func(context.Context) ([]Row, error) {
		calls++
		return nil, context.DeadlineExceeded
	}); err == nil || calls != 1 {
		t.Fatalf("FetchOnce must try exactly once: err=%v calls=%d", err, calls)
	}
}

func TestRegisteredSourceDefaultsNowWhenEnvHasNone(t *testing.T) {
	src, err := ds.BuildSource(Name, ds.Env{})
	if err != nil {
		t.Fatal(err)
	}
	if s, ok := src.(*Source); !ok || s.now == nil {
		t.Fatalf("空 Env 建出的中证源缺少时钟：%#v", src)
	}
}
