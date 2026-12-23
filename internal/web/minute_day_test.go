package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bensema/gotdx/proto"
	"golang.org/x/crypto/bcrypt"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/quote"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

// ---------------- 纯函数 ----------------

func TestWeekdaysBetween(t *testing.T) {
	d := func(s string) time.Time { return mustDate(s) }
	cases := []struct {
		from, to string
		want     int
	}{
		{"2026-12-18", "2026-12-21", 1}, // 周五 → 周一
		{"2026-12-14", "2026-12-21", 5},
		{"2026-12-21", "2026-12-21", 0},
		{"2026-12-21", "2026-12-18", 0},
		{"2026-11-20", "2026-12-21", 21},
	}
	for _, c := range cases {
		if got := weekdaysBetween(d(c.from), d(c.to)); got != c.want {
			t.Errorf("%s→%s: %d want %d", c.from, c.to, got, c.want)
		}
	}
}

// fakeDaily 是按日期升序的一串日线，fetch 按通达信口径（start 为从最新往前数的偏移）切片。
type fakeDaily struct {
	bars  []minuteDayBar
	calls int
}

func (f *fakeDaily) fetch(start, count int) ([]minuteDayBar, error) {
	f.calls++
	n := len(f.bars)
	hi := n - start
	if hi <= 0 {
		return nil, nil
	}
	lo := max(0, hi-count)
	return append([]minuteDayBar(nil), f.bars[lo:hi]...), nil
}

// tradingBars 生成 [from, to] 之间的工作日日线，skip 里的日期不出日线（节假日、停牌）。
func tradingBars(from, to string, skip map[string]bool) []minuteDayBar {
	var out []minuteDayBar
	for d := mustDate(from); !d.After(mustDate(to)); d = d.AddDate(0, 0, 1) {
		key := d.Format("2006-01-02")
		if d.Weekday() == time.Saturday || d.Weekday() == time.Sunday || skip[key] {
			continue
		}
		c := float64(len(out) + 1)
		out = append(out, minuteDayBar{Date: key, Open: c, High: c + 0.5, Low: c - 0.5, Close: c})
	}
	return out
}

// dailyWith 是 2024 年起到 2026-12-21 的工作日日线，按日期覆盖成给定的几根。
func dailyWith(over ...minuteDayBar) *fakeDaily {
	bars := tradingBars("2024-01-02", "2026-12-21", nil)
	for _, o := range over {
		for i := range bars {
			if bars[i].Date == o.Date {
				bars[i] = o
			}
		}
	}
	return &fakeDaily{bars: bars}
}

func TestLocateDaily(t *testing.T) {
	today := mustDate("2026-12-21")
	// 每年约 12 个工作日休市，让工作日估算偏离真实偏移
	skip := map[string]bool{}
	for y := 2000; y <= 2026; y++ {
		for _, md := range []string{"01-01", "02-10", "02-11", "02-12", "02-13", "05-01", "05-02", "10-01", "10-02", "10-03", "10-04", "10-05"} {
			skip[fmt.Sprintf("%d-%s", y, md)] = true
		}
	}
	f := &fakeDaily{bars: tradingBars("2005-01-04", "2026-12-21", skip)}
	idx := map[string]int{}
	for i, b := range f.bars {
		idx[b.Date] = i
	}
	for _, date := range []string{"2026-12-18", "2026-11-20", "2025-12-19", "2021-12-20", "2016-12-20", "2006-12-20", "2005-01-05"} {
		f.calls = 0
		bar, prev, found, err := locateDaily(f.fetch, mustDate(date), today)
		if err != nil || !found {
			t.Fatalf("%s: found=%v err=%v", date, found, err)
		}
		i := idx[date]
		if bar.Date != date || prev.Date != f.bars[i-1].Date {
			t.Fatalf("%s: bar=%s prev=%s want prev %s", date, bar.Date, prev.Date, f.bars[i-1].Date)
		}
		if f.calls > 4 {
			t.Fatalf("%s: %d requests", date, f.calls)
		}
	}
	// 节假日（页内但没有日线）、上市前、今天之后都是找不到
	for _, date := range []string{"2026-10-01", "2004-06-01"} {
		if _, _, found, err := locateDaily(f.fetch, mustDate(date), today); found || err != nil {
			t.Fatalf("%s should not be found: %v %v", date, found, err)
		}
	}
	// 历史很短（新上市）时也能找到这一天和前一根
	g := &fakeDaily{bars: tradingBars("2026-12-01", "2026-12-21", nil)}
	if bar, prev, found, _ := locateDaily(g.fetch, mustDate("2026-12-02"), today); !found || bar.Date != "2026-12-02" || prev.Date != "2026-12-01" {
		t.Fatalf("near the oldest bar: %v %s %s", found, bar.Date, prev.Date)
	}
	// 请求失败如实返回
	boom := func(int, int) ([]minuteDayBar, error) { return nil, errors.New("down") }
	if _, _, found, err := locateDaily(boom, mustDate("2026-11-20"), today); found || err == nil {
		t.Fatal("fetch error must surface")
	}
}

func f32(v float32) *float32 { return &v }

func TestExRightsRef(t *testing.T) {
	day := mustDate("2025-12-19")
	at := time.Date(2025, 12, 19, 0, 0, 0, 0, ds.Shanghai)
	// 600519 2025-12-19：每 10 股派 239.57 元，前收 1431.00 → 除权参考价 1407.04（开盘 1410）
	items := []proto.XDXRItem{
		{Category: 1, Date: at, Fenhong: f32(239.57), Songzhuangu: f32(0), Peigu: f32(0), Peigujia: f32(0)},
		{Category: 5, Date: at}, // 股本变化等其他类别不影响价格
	}
	if ref, ok := exRightsRef(1431, items, day, 2); !ok || ref != 1407.04 {
		t.Fatalf("cash dividend: %v %v", ref, ok)
	}
	// 10 送 10 派 5：(20×10 − 5) ÷ 20 = 9.75
	items = []proto.XDXRItem{{Category: 1, Date: at, Fenhong: f32(5), Songzhuangu: f32(10)}}
	if ref, ok := exRightsRef(20, items, day, 2); !ok || ref != 9.75 {
		t.Fatalf("bonus shares: %v %v", ref, ok)
	}
	// 别的日子的除权不算
	if _, ok := exRightsRef(20, items, mustDate("2025-12-18"), 2); ok {
		t.Fatal("other dates must not adjust")
	}
	// 场内基金三位小数
	items = []proto.XDXRItem{{Category: 1, Date: at, Fenhong: f32(0.9)}}
	if ref, ok := exRightsRef(4.668, items, day, 3); !ok || ref != 4.578 {
		t.Fatalf("fund: %v %v", ref, ok)
	}
}

// ---------------- A 股接口 ----------------

type fakeMinuteDaySource struct {
	minute  map[string][]proto.HistoryMinuteTimeData // "market:code:date"
	minErr  error
	daily   *fakeDaily
	xdxr    []proto.XDXRItem
	minuteN atomic.Int32
}

func (f *fakeMinuteDaySource) HistoryMinute(date uint32, market uint8, code string) ([]proto.HistoryMinuteTimeData, error) {
	f.minuteN.Add(1)
	if f.minErr != nil {
		return nil, f.minErr
	}
	return f.minute[fmt.Sprintf("%d:%s:%d", market, code, date)], nil
}

func (f *fakeMinuteDaySource) DailyBars(_ bool, _ uint8, _ string, start, count uint16) ([]minuteDayBar, error) {
	return f.daily.fetch(int(start), int(count))
}

func (f *fakeMinuteDaySource) XDXR(uint8, string) ([]proto.XDXRItem, error) { return f.xdxr, nil }

func flatMinutes(price float64, vol int) []proto.HistoryMinuteTimeData {
	out := make([]proto.HistoryMinuteTimeData, 240)
	for i := range out {
		out[i] = proto.HistoryMinuteTimeData{Price: price + float64(i%5)/100, Avg: price, Vol: vol}
	}
	out[239].Price = price
	return out
}

func minuteDayServer(t *testing.T, src minuteDaySource) (*Server, http.Handler, []*http.Cookie) {
	t.Helper()
	srv, h, _ := newTestServerWithStore(t)
	srv.now = func() time.Time { return time.Date(2026, 12, 21, 16, 0, 0, 0, ds.Shanghai) }
	srv.mday = newMinuteDayDeps(src)
	return srv, h, testAdminCookies(t, h)
}

func getMinuteDay(t *testing.T, h http.Handler, cookies []*http.Cookie, path string) (int, MinuteDay) {
	t.Helper()
	w := do(h, http.MethodGet, path, "", cookies, "")
	var md MinuteDay
	if w.Code == http.StatusOK {
		if err := json.Unmarshal(w.Body.Bytes(), &md); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
	}
	return w.Code, md
}

func TestSecurityMinuteDayStockExRightsAndCache(t *testing.T) {
	daily := dailyWith(
		minuteDayBar{Date: "2025-12-18", Open: 1433.5, High: 1440, Low: 1425, Close: 1431, Vol: 3e6, Amount: 4.3e9},
		minuteDayBar{Date: "2025-12-19", Open: 1410, High: 1412.45, Low: 1401.01, Close: 1410, Vol: 2650868, Amount: 3.73e9},
	)
	at := time.Date(2025, 12, 19, 0, 0, 0, 0, ds.Shanghai)
	src := &fakeMinuteDaySource{
		minute: map[string][]proto.HistoryMinuteTimeData{"1:600519:20251219": flatMinutes(1410, 100)},
		daily:  daily,
		xdxr:   []proto.XDXRItem{{Category: 1, Date: at, Fenhong: f32(239.57)}},
	}
	// 日线只有 3 根：估算偏移远超历史时也要能找回来
	_, h, cookies := minuteDayServer(t, src)
	code, md := getMinuteDay(t, h, cookies, "/api/securities/stock/600519/minute-day?date=2025-12-19")
	if code != http.StatusOK || !md.Available || len(md.Points) != 240 {
		t.Fatalf("code=%d md=%+v", code, md)
	}
	if md.PreClose != 1407.04 || md.PreCloseNote == "" {
		t.Fatalf("ex-rights pre close: %v %q", md.PreClose, md.PreCloseNote)
	}
	if md.Open != 1410 || md.High != 1412.45 || md.Low != 1401.01 || md.Close != 1410 || md.Points[239].Price != md.Close {
		t.Fatalf("ohlc: %+v", md)
	}
	if math.Abs(md.ChangePct-(1410/1407.04-1)*100) > 1e-9 || !md.HasAvg || md.VolKind != "shares" || md.Session != "cn" {
		t.Fatalf("derived: %+v", md)
	}
	if md.Cached {
		t.Fatal("first response is not from cache")
	}
	// 第二次走缓存，不再请求通达信
	n := src.minuteN.Load()
	if _, md2 := getMinuteDay(t, h, cookies, "/api/securities/stock/600519/minute-day?date=20251219"); !md2.Cached || md2.PreClose != 1407.04 {
		t.Fatalf("cache: %+v", md2)
	}
	if src.minuteN.Load() != n {
		t.Fatal("cached day must not hit the source again")
	}
}

func TestSecurityMinuteDayIndexNoAvg(t *testing.T) {
	src := &fakeMinuteDaySource{
		minute: map[string][]proto.HistoryMinuteTimeData{"1:000001:20261120": flatMinutes(3533.79, 290000)},
		daily: dailyWith(
			minuteDayBar{Date: "2026-11-19", Close: 3577.62},
			minuteDayBar{Date: "2026-11-20", Open: 3527.3, High: 3538.27, Low: 3500.83, Close: 3533.79, Vol: 4.99e10, Amount: 7.02e11},
		),
	}
	_, h, cookies := minuteDayServer(t, src)
	_, md := getMinuteDay(t, h, cookies, "/api/securities/index/sh000001/minute-day?date=2026-11-20")
	if !md.Available || md.HasAvg || md.VolKind != "amount" || md.PreClose != 3577.62 {
		t.Fatalf("index: %+v", md)
	}
	for _, p := range md.Points {
		if p.Avg != 0 {
			t.Fatal("index points must not carry an average price")
		}
	}
	if md.Points[0].Vol != 290000*1e4 {
		t.Fatalf("index minute amount: %v", md.Points[0].Vol)
	}
}

func TestSecurityMinuteDayUnavailable(t *testing.T) {
	src := &fakeMinuteDaySource{
		minute: map[string][]proto.HistoryMinuteTimeData{"1:600150:20240905": flatMinutes(34.9, 0)},
		daily:  &fakeDaily{},
	}
	srv, h, cookies := minuteDayServer(t, src)
	// 停牌：说明原因，不给分时点；结果可缓存
	_, md := getMinuteDay(t, h, cookies, "/api/securities/stock/600150/minute-day?date=2024-09-05")
	if md.Available || !md.Suspended || md.Reason == "" || len(md.Points) != 0 {
		t.Fatalf("suspended: %+v", md)
	}
	if _, md = getMinuteDay(t, h, cookies, "/api/securities/stock/600150/minute-day?date=2024-09-05"); !md.Cached || !md.Suspended {
		t.Fatalf("suspended day should be cached: %+v", md)
	}
	// 没有数据（节假日、上市前、已退市）：说明原因，不缓存
	_, md = getMinuteDay(t, h, cookies, "/api/securities/stock/688981/minute-day?date=2016-12-20")
	if md.Available || md.Suspended || md.Reason == "" {
		t.Fatalf("no data: %+v", md)
	}
	if n, _ := srv.store.MinuteDayCacheRows(context.Background()); n != 1 {
		t.Fatalf("only the suspended day is cached, rows=%d", n)
	}
	// 已退市代码：通达信回 2 字节，按没有数据处理
	src.minErr = errors.New("invalid history minute response length: 2")
	if code, md := getMinuteDay(t, h, cookies, "/api/securities/stock/601989/minute-day?date=2024-09-05"); code != http.StatusOK || md.Available || md.Reason == "" {
		t.Fatalf("delisted: %d %+v", code, md)
	}
	// 周末、当天、未来、坏参数
	src.minErr = nil
	if _, md := getMinuteDay(t, h, cookies, "/api/securities/stock/600519/minute-day?date=2026-11-21"); md.Available || md.Reason == "" {
		t.Fatalf("weekend: %+v", md)
	}
	if _, md := getMinuteDay(t, h, cookies, "/api/securities/stock/600519/minute-day?date=2026-12-21"); !md.Live || md.Available {
		t.Fatalf("today goes to the live time-share tab: %+v", md)
	}
	for _, path := range []string{
		"/api/securities/stock/600519/minute-day?date=2026-12-22",
		"/api/securities/stock/600519/minute-day?date=bad",
		"/api/securities/ofund/000001/minute-day?date=2026-11-20",
	} {
		if code, _ := getMinuteDay(t, h, cookies, path); code != http.StatusBadRequest {
			t.Fatalf("%s: %d", path, code)
		}
	}
	// 通达信不可用：502，白话错误
	src.minErr = errors.New("dial tcp: i/o timeout")
	if code, _ := getMinuteDay(t, h, cookies, "/api/securities/stock/600519/minute-day?date=2026-11-19"); code != http.StatusBadGateway {
		t.Fatalf("upstream down: %d", code)
	}
}

func TestSecurityMinuteDayDailyMissingFallsBack(t *testing.T) {
	src := &fakeMinuteDaySource{
		minute: map[string][]proto.HistoryMinuteTimeData{"0:000001:20261120": flatMinutes(12.22, 1000)},
		daily:  &fakeDaily{},
	}
	srv, h, cookies := minuteDayServer(t, src)
	_, md := getMinuteDay(t, h, cookies, "/api/securities/stock/000001/minute-day?date=2026-11-20")
	if !md.Available || md.OHLCNote == "" || md.Close != 12.22 || md.High < md.Low {
		t.Fatalf("fallback ohlc: %+v", md)
	}
	if n, _ := srv.store.MinuteDayCacheRows(context.Background()); n != 0 {
		t.Fatal("estimated OHLC must not be cached")
	}
}

// ---------------- 加密 ----------------

type minuteSource struct {
	name  string
	calls atomic.Int32
	from  atomic.Int64
}

func (m *minuteSource) Name() string { return m.name }
func (m *minuteSource) Klines(_ context.Context, _ string, iv string, from, to int64) ([]ds.Kline, error) {
	m.calls.Add(1)
	m.from.Store(from)
	var out []ds.Kline
	for t := from; t < to; t += time.Minute.Milliseconds() {
		c := 100 + float64((t/60000)%10)
		out = append(out, ds.Kline{T: t, Open: c, High: c + 1, Low: c - 1, Close: c, Volume: 2, Quote: 2 * c})
	}
	return out, nil
}
func (m *minuteSource) Price(context.Context, string) (float64, error) { return 100, nil }

func TestBuildCryptoMinuteDay(t *testing.T) {
	day := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	start := day.UnixMilli()
	ks := []ds.Kline{
		{T: start - 60000, Close: 99},
		{T: start, Open: 99.5, High: 101, Low: 99, Close: 100, Volume: 1, Quote: 100},
		{T: start + 2*60000, Open: 100, High: 104, Low: 98, Close: 102, Volume: 3, Quote: 306},
		{T: start + 24*3600*1000, Close: 1}, // 次日的不算
	}
	md := buildCryptoMinuteDay("BTCUSDT", day, ks)
	if !md.Available || md.PreClose != 99 || md.Open != 99.5 || md.High != 104 || md.Low != 98 || md.Close != 102 {
		t.Fatalf("ohlc: %+v", md)
	}
	if len(md.Points) != 2 || md.Points[0].I != 0 || md.Points[1].I != 2 || md.Points[1].Avg != 406.0/4 {
		t.Fatalf("points: %+v", md.Points)
	}
	if md.Volume != 4 || md.Amount != 406 || md.Session != "utc24" || md.VolKind != "base" {
		t.Fatalf("totals: %+v", md)
	}
	if empty := buildCryptoMinuteDay("BTCUSDT", day, nil); empty.Available || empty.Reason == "" {
		t.Fatalf("empty: %+v", empty)
	}
}

func TestCryptoMinuteDayHandler(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "cmd.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	src := &minuteSource{name: "binance"}
	syncer := job.NewCryptoSyncer(st, []ds.KlineSource{src}, []string{"BTCUSDT", "ETHUSDT"}, map[string]int{"1d": 7}, 0)
	hub, err := ds.NewHub(ds.Env{}, []string{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	hash, _ := bcrypt.GenerateFromPassword([]byte("correct-horse"), bcrypt.MinCost)
	srv := New(Options{PasswordHash: string(hash), Crypto: syncer}, st, hub, job.NewRunner(st, hub, market.CN, time.Now()))
	now := time.Date(2026, 12, 21, 6, 30, 0, 0, time.UTC)
	srv.now = func() time.Time { return now }
	h := srv.Handler()
	cookies := testAdminCookies(t, h)

	code, md := getMinuteDay(t, h, cookies, "/api/crypto/minute-day?symbol=BTCUSDT&date=2026-11-20")
	if code != http.StatusOK || !md.Available || len(md.Points) != 1440 || md.Source != "binance" || md.Live {
		t.Fatalf("code=%d n=%d %+v", code, len(md.Points), md.Source)
	}
	if want := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC).UnixMilli() - 60000; src.from.Load() != want {
		t.Fatalf("must fetch from the minute before UTC midnight: %d", src.from.Load())
	}
	if md.Points[1439].Price != md.Close || md.PreClose <= 0 {
		t.Fatalf("close/pre: %+v", md)
	}
	// 历史日缓存
	calls := src.calls.Load()
	if _, md2 := getMinuteDay(t, h, cookies, "/api/crypto/minute-day?symbol=BTCUSDT&date=2026-11-20"); !md2.Cached {
		t.Fatal("past crypto day should be cached")
	}
	if src.calls.Load() != calls {
		t.Fatal("cache hit must not call the source")
	}
	// 当天（UTC）现取不缓存，只到现在
	_, live := getMinuteDay(t, h, cookies, "/api/crypto/minute-day?symbol=BTCUSDT&date=2026-12-21")
	if !live.Live || live.Cached || len(live.Points) > 6*60+31 {
		t.Fatalf("live: %+v n=%d", live.Live, len(live.Points))
	}
	if _, again := getMinuteDay(t, h, cookies, "/api/crypto/minute-day?symbol=BTCUSDT&date=2026-12-21"); again.Cached {
		t.Fatal("today must not be cached")
	}
	for _, path := range []string{
		"/api/crypto/minute-day?symbol=DOGEUSDT&date=2026-11-20",
		"/api/crypto/minute-day?symbol=BTCUSDT&date=2026-12-22",
		"/api/crypto/minute-day?symbol=BTCUSDT&date=2026-11-20&venue=ftx",
	} {
		if code, _ := getMinuteDay(t, h, cookies, path); code != http.StatusBadRequest {
			t.Fatalf("%s: %d", path, code)
		}
	}
	// 指定未安装的交易所：502
	if code, _ := getMinuteDay(t, h, cookies, "/api/crypto/minute-day?symbol=ETHUSDT&date=2026-11-20&venue=okx"); code != http.StatusBadGateway {
		t.Fatalf("missing venue: %d", code)
	}
}

// ETF 份额拆分（没有记成除权除息）：开盘相对昨收跳空超出涨跌幅限制时不算涨跌，写明原因，避免假的 −50%。
func TestImplausibleGapHidesFakeChange(t *testing.T) {
	fund, stock, idx := quoteKey(t, "fund", "510300"), quoteKey(t, "stock", "600519"), quoteKey(t, "index", "sh000001")
	if !implausibleGap(fund, 4.0, 2.01) || implausibleGap(fund, 4.0, 3.65) {
		t.Fatal("fund: a 1:2 split gap is implausible, a 9% gap is not")
	}
	if implausibleGap(stock, 10, 7.2) || !implausibleGap(stock, 10, 5) {
		t.Fatal("stock: 28% is within the 30% BJ limit, 50% is not")
	}
	if implausibleGap(idx, 3000, 1000) || implausibleGap(fund, 0, 2) {
		t.Fatal("indices and days without a pre close are never flagged")
	}
	src := &fakeMinuteDaySource{
		minute: map[string][]proto.HistoryMinuteTimeData{"1:510300:20261120": flatMinutes(2.009, 1000)},
		daily: dailyWith(
			minuteDayBar{Date: "2026-11-19", Close: 4.018},
			minuteDayBar{Date: "2026-11-20", Open: 2.01, High: 2.02, Low: 2.0, Close: 2.009},
		),
	}
	_, h, cookies := minuteDayServer(t, src)
	_, md := getMinuteDay(t, h, cookies, "/api/securities/fund/510300/minute-day?date=2026-11-20")
	if !md.Available || md.PreClose != 0 || md.ChangePct != 0 || md.PreCloseNote == "" {
		t.Fatalf("split day: %+v", md)
	}
}

func quoteKey(t *testing.T, kind, code string) quote.Key {
	t.Helper()
	k, ok := quote.ParseKey(kind, code)
	if !ok {
		t.Fatalf("bad key %s:%s", kind, code)
	}
	return k
}
