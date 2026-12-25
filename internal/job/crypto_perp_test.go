package job

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"market-thermometer/internal/config"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

// fakePerpSource 记录每次调用的 [from,to) 窗口，供断言增量与回填口径。
type fakePerpSource struct {
	name     string
	mu       sync.Mutex
	kWindows [][2]int64
	fWindows [][2]int64
	oWindows [][2]int64
	klines   func(from, to int64) ([]ds.Kline, error)
	funding  func(from, to int64) ([]ds.FundingRate, error)
	oi       func(from, to int64) ([]ds.OpenInterest, error)
}

func (f *fakePerpSource) Name() string { return f.name }
func (f *fakePerpSource) Klines(context.Context, string, string, int64, int64) ([]ds.Kline, error) {
	return nil, nil
}
func (f *fakePerpSource) Price(context.Context, string) (float64, error) {
	return 0, errors.New("unused")
}
func (f *fakePerpSource) PerpKlines(_ context.Context, _, _ string, from, to int64) ([]ds.Kline, error) {
	f.mu.Lock()
	f.kWindows = append(f.kWindows, [2]int64{from, to})
	f.mu.Unlock()
	if f.klines != nil {
		return f.klines(from, to)
	}
	return nil, nil
}
func (f *fakePerpSource) FundingHistory(_ context.Context, _ string, from, to int64) ([]ds.FundingRate, error) {
	f.mu.Lock()
	f.fWindows = append(f.fWindows, [2]int64{from, to})
	f.mu.Unlock()
	if f.funding != nil {
		return f.funding(from, to)
	}
	return nil, nil
}
func (f *fakePerpSource) OpenInterestHistory(_ context.Context, _, _ string, from, to int64) ([]ds.OpenInterest, error) {
	f.mu.Lock()
	f.oWindows = append(f.oWindows, [2]int64{from, to})
	f.mu.Unlock()
	if f.oi != nil {
		return f.oi(from, to)
	}
	return nil, nil
}

func newPerpSyncer(t *testing.T, now time.Time, srcs []ds.KlineSource, perp config.CryptoPerp, perpSrcs []ds.KlineSource) (*CryptoSyncer, *store.Store) {
	t.Helper()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "perp-sync.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	c := NewCryptoSyncer(st, srcs, []string{"BTCUSDT"}, map[string]int{"1h": 7}, time.Minute)
	c.now = func() time.Time { return now }
	c.logf = func(string, ...any) {}
	c.ReconfigurePerp(perp, perpSrcs)
	return c, st
}

func enabledPerp() config.CryptoPerp {
	return config.CryptoPerp{Enabled: true, Venues: []string{"okx"}, Symbols: []string{"BTCUSDT"},
		History: map[string]int{"1h": 7}, FundingDays: 7, OIPeriod: "1H", OIDays: 7}
}

// X2：perp 未启用时 PerpSyncOnce 报错且不发任何请求；SyncOnce 也不触碰永续。
func TestPerpSyncDisabledMakesNoCalls(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	src := &fakePerpSource{name: "okx"}
	c, _ := newPerpSyncer(t, now, []ds.KlineSource{src}, config.CryptoPerp{}, []ds.KlineSource{src})
	if err := c.PerpSyncOnce(context.Background()); err == nil {
		t.Fatal("未启用应报错")
	}
	if err := c.SyncOnce(context.Background()); err != nil {
		t.Fatalf("现货同步不应受未启用永续影响：%v", err)
	}
	if len(src.kWindows)+len(src.fWindows)+len(src.oWindows) != 0 {
		t.Fatalf("未启用不应有请求：%+v", src)
	}
}

// X2：首次回填按 history 天数取窗口，写入 market='perp'，现货不受影响。
func TestPerpSyncFirstBackfillWindow(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	src := &fakePerpSource{name: "okx", klines: func(from, to int64) ([]ds.Kline, error) {
		return []ds.Kline{{T: from, Open: 1, High: 2, Low: 0.5, Close: 1.5, Volume: 10, Quote: 100}}, nil
	}}
	c, st := newPerpSyncer(t, now, nil, enabledPerp(), []ds.KlineSource{src})
	if err := c.PerpSyncOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	day := 24 * time.Hour.Milliseconds()
	wantFrom := now.UnixMilli() - 7*day
	if len(src.kWindows) != 1 || src.kWindows[0] != [2]int64{wantFrom, now.UnixMilli()} {
		t.Fatalf("kline 窗口=%+v want [%d,%d]", src.kWindows, wantFrom, now.UnixMilli())
	}
	if len(src.fWindows) != 1 || src.fWindows[0] != [2]int64{wantFrom, now.UnixMilli()} {
		t.Fatalf("funding 窗口=%+v", src.fWindows)
	}
	if len(src.oWindows) != 1 || src.oWindows[0] != [2]int64{wantFrom, now.UnixMilli()} {
		t.Fatalf("oi 窗口=%+v", src.oWindows)
	}
	ks, err := st.CryptoBars(context.Background(), "okx", "perp", "BTCUSDT", "1h", 0, 0)
	if err != nil || len(ks) != 1 {
		t.Fatalf("perp bars=%+v err=%v", ks, err)
	}
	spot, err := st.Klines(context.Background(), "BTCUSDT", "1h", 0, 0)
	if err != nil || len(spot) != 0 {
		t.Fatalf("现货不应有数据：%+v err=%v", spot, err)
	}
}

// X2：增量从最后一条之后开始——K 线重拉 2 根，资金费率/持仓量 from=last+1。
func TestPerpSyncIncrementalFromLast(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	hour := time.Hour.Milliseconds()
	ctx := context.Background()
	src := &fakePerpSource{name: "okx"}
	c, st := newPerpSyncer(t, now, nil, enabledPerp(), []ds.KlineSource{src})
	if err := st.SaveKlinesMarket(ctx, "okx", "perp", "BTCUSDT", "1h", []ds.Kline{{T: now.UnixMilli() - 3*hour, Close: 1}}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveFundingRates(ctx, "okx", "BTCUSDT", []ds.FundingRate{{T: now.UnixMilli() - 8*hour, Rate: 0.0001}}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveOpenInterest(ctx, "okx", "BTCUSDT", "1H", []ds.OpenInterest{{T: now.UnixMilli() - 2*hour, OIUSD: 1}}); err != nil {
		t.Fatal(err)
	}
	if err := c.PerpSyncOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if src.kWindows[0][0] != now.UnixMilli()-5*hour || src.kWindows[0][1] != now.UnixMilli() {
		t.Fatalf("kline 增量窗口=%+v", src.kWindows[0])
	}
	if src.fWindows[0][0] != now.UnixMilli()-8*hour+1 {
		t.Fatalf("funding 增量应从 last+1 开始：%+v", src.fWindows[0])
	}
	if src.oWindows[0][0] != now.UnixMilli()-2*hour+1 {
		t.Fatalf("oi 增量应从 last+1 开始：%+v", src.oWindows[0])
	}
}

// X2：最新已同步但历史未回填完时，向更早回填（to=first），窗口不超过 history 起点。
func TestPerpSyncHistoryBackfillProgressesBackward(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	hour := time.Hour.Milliseconds()
	ctx := context.Background()
	src := &fakePerpSource{name: "okx"}
	perp := enabledPerp()
	perp.History = map[string]int{"1h": 10}
	c, st := newPerpSyncer(t, now, nil, perp, []ds.KlineSource{src})
	if err := st.SaveKlinesMarket(ctx, "okx", "perp", "BTCUSDT", "1h", []ds.Kline{
		{T: now.UnixMilli() - 100*hour, Close: 1}, {T: now.UnixMilli(), Close: 2},
	}); err != nil {
		t.Fatal(err)
	}
	if err := c.PerpSyncOnce(ctx); err != nil {
		t.Fatal(err)
	}
	want := [2]int64{now.UnixMilli() - 240*hour, now.UnixMilli() - 100*hour}
	if src.kWindows[0] != want {
		t.Fatalf("回填窗口=%+v want %+v", src.kWindows[0], want)
	}
}

// X2：停机大缺口按 20 页保守窗口分轮推进，单轮窗口不超过 2000 根 1h。
func TestPerpSyncLargeGapChunked(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	hour := time.Hour.Milliseconds()
	ctx := context.Background()
	src := &fakePerpSource{name: "okx"}
	c, st := newPerpSyncer(t, now, nil, enabledPerp(), []ds.KlineSource{src})
	if err := st.SaveKlinesMarket(ctx, "okx", "perp", "BTCUSDT", "1h", []ds.Kline{{T: now.UnixMilli() - 5000*hour, Close: 1}}); err != nil {
		t.Fatal(err)
	}
	if err := c.PerpSyncOnce(ctx); err != nil {
		t.Fatal(err)
	}
	w := src.kWindows[0]
	if w[0] != now.UnixMilli()-5002*hour || w[1]-w[0] != int64(ds.PerpMaxPages)*100*hour {
		t.Fatalf("大缺口窗口=%+v", w)
	}
}

// X2/RQ6：永续失败计入错误但不影响现货同步落库（现货同步的根仍在；RQ6 基差补齐可能另补根）。
func TestPerpFailureDoesNotAffectSpot(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	ctx := context.Background()
	spot := &fakeSpotSource{name: "okx"}
	perpSrc := &fakePerpSource{name: "okx",
		klines:  func(int64, int64) ([]ds.Kline, error) { return nil, errors.New("perp down") },
		funding: func(int64, int64) ([]ds.FundingRate, error) { return nil, errors.New("perp down") },
		oi:      func(int64, int64) ([]ds.OpenInterest, error) { return nil, errors.New("perp down") },
	}
	c, st := newPerpSyncer(t, now, []ds.KlineSource{spot}, enabledPerp(), []ds.KlineSource{perpSrc})
	err := c.SyncOnce(ctx)
	if err == nil {
		t.Fatal("永续失败应计入错误")
	}
	ks, kerr := st.CryptoBars(ctx, "okx", "spot", "BTCUSDT", "1h", 0, 0)
	if kerr != nil || len(ks) < 1 {
		t.Fatalf("现货应正常落库：%+v err=%v", ks, kerr)
	}
}

type fakeSpotSource struct{ name string }

func (f *fakeSpotSource) Name() string { return f.name }
func (f *fakeSpotSource) Klines(_ context.Context, _, _ string, from, _ int64) ([]ds.Kline, error) {
	return []ds.Kline{{T: from, Open: 1, High: 2, Low: 0.5, Close: 1.5, Volume: 10, Quote: 100}}, nil
}
func (f *fakeSpotSource) Price(context.Context, string) (float64, error) { return 1, nil }

// fakeLSRSource 在 fakePerpSource 之上实现可选的 LongShortRatioSource，记录多空比请求窗口。
type fakeLSRSource struct {
	fakePerpSource
	lMu      sync.Mutex
	lWindows [][2]int64
	lsr      func(from, to int64) ([]ds.LongShort, error)
}

func (f *fakeLSRSource) LongShortRatio(_ context.Context, _, _ string, from, to int64) ([]ds.LongShort, error) {
	f.lMu.Lock()
	f.lWindows = append(f.lWindows, [2]int64{from, to})
	f.lMu.Unlock()
	if f.lsr != nil {
		return f.lsr(from, to)
	}
	return nil, nil
}

// X4：LongShortRatio 为可选能力——源未实现时跳过（不报错、不写库）。
func TestPerpSyncLSROptionalSkip(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	src := &fakePerpSource{name: "okx"} // 未实现 LongShortRatioSource
	c, st := newPerpSyncer(t, now, nil, enabledPerp(), []ds.KlineSource{src})
	if err := c.PerpSyncOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	pts, err := st.LongShorts(context.Background(), "okx", "BTCUSDT", "1H", 0, 0)
	if err != nil || len(pts) != 0 {
		t.Fatalf("未实现应跳过 pts=%+v err=%v", pts, err)
	}
}

// X4：多空比同步复用 oiPeriod/oiDays，首轮按天数取窗口，增量从 last+1，写入 crypto_lsr。
func TestPerpSyncLSRIncremental(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	src := &fakeLSRSource{fakePerpSource: fakePerpSource{name: "okx"}, lsr: func(from, to int64) ([]ds.LongShort, error) {
		return []ds.LongShort{{T: from, Ratio: 3.9}}, nil
	}}
	c, st := newPerpSyncer(t, now, nil, enabledPerp(), []ds.KlineSource{src})
	if err := c.PerpSyncOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	day := 24 * time.Hour.Milliseconds()
	wantFrom := now.UnixMilli() - 7*day
	if len(src.lWindows) != 1 || src.lWindows[0] != [2]int64{wantFrom, now.UnixMilli()} {
		t.Fatalf("lsr 窗口=%+v want [%d,%d]", src.lWindows, wantFrom, now.UnixMilli())
	}
	pts, err := st.LongShorts(context.Background(), "okx", "BTCUSDT", "1H", 0, 0)
	if err != nil || len(pts) != 1 || pts[0].Ratio != 3.9 {
		t.Fatalf("pts=%+v err=%v", pts, err)
	}
	if err := c.PerpSyncOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(src.lWindows) != 2 || src.lWindows[1][0] != pts[0].T+1 {
		t.Fatalf("增量应从 last+1：%+v", src.lWindows)
	}
}

// httpSpotSource 经 httptest 服务器发真实 HTTP 请求（计数），模拟现货拉取。
type httpSpotSource struct {
	name   string
	url    string
	client *http.Client
	bars   func(from, to int64) []ds.Kline
}

func (s *httpSpotSource) Name() string { return s.name }
func (s *httpSpotSource) Klines(ctx context.Context, _, _ string, from, to int64) ([]ds.Kline, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	resp.Body.Close()
	if s.bars != nil {
		return s.bars(from, to), nil
	}
	return nil, nil
}
func (s *httpSpotSource) Price(context.Context, string) (float64, error) { return 1, nil }

func hourlyBars(from, to, hour int64) []ds.Kline {
	var ks []ds.Kline
	for t := from; t < to; t += hour {
		ks = append(ks, ds.Kline{T: t, Open: 1, High: 2, Low: 0.5, Close: 1.5, Volume: 10, Quote: 100})
	}
	return ks
}

// RQ6：现货 1h 已完整覆盖基差窗口时不发任何请求（httptest 计数为 0）。
func TestPerpSyncSpotBasisSkipsWhenComplete(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	hour := time.Hour.Milliseconds()
	ctx := context.Background()
	end := now.UnixMilli()
	start := end - 7*24*hour
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
	}))
	defer srv.Close()
	spot := &httpSpotSource{name: "okx", url: srv.URL, client: srv.Client(), bars: func(from, to int64) []ds.Kline { return hourlyBars(from, to, hour) }}
	c, st := newPerpSyncer(t, now, []ds.KlineSource{spot}, enabledPerp(), []ds.KlineSource{&fakePerpSource{name: "okx"}})
	if err := st.SaveKlinesMarket(ctx, "okx", "spot", "BTCUSDT", "1h", hourlyBars(start, end, hour)); err != nil {
		t.Fatal(err)
	}
	n, err := c.perpSyncSpotBasis(ctx, "okx", "BTCUSDT", 7)
	if err != nil || n != 0 || requests.Load() != 0 {
		t.Fatalf("已有完整数据不应重复拉取 n=%d requests=%d err=%v", n, requests.Load(), err)
	}
}

// RQ6：现货 1h 有缺失时发请求补齐缺失段，补齐后窗口完整；现货源未安装时跳过不报错。
func TestPerpSyncSpotBasisFillsMissing(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	hour := time.Hour.Milliseconds()
	ctx := context.Background()
	end := now.UnixMilli()
	start := end - 7*24*hour
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
	}))
	defer srv.Close()
	spot := &httpSpotSource{name: "okx", url: srv.URL, client: srv.Client(), bars: func(from, to int64) []ds.Kline { return hourlyBars(from, to, hour) }}
	c, st := newPerpSyncer(t, now, []ds.KlineSource{spot}, enabledPerp(), []ds.KlineSource{&fakePerpSource{name: "okx"}})
	// 只预写前 2 根，其余缺失。
	if err := st.SaveKlinesMarket(ctx, "okx", "spot", "BTCUSDT", "1h", hourlyBars(start, start+2*hour, hour)); err != nil {
		t.Fatal(err)
	}
	n, err := c.perpSyncSpotBasis(ctx, "okx", "BTCUSDT", 7)
	if err != nil || n == 0 || requests.Load() == 0 {
		t.Fatalf("缺失应触发补齐 n=%d requests=%d err=%v", n, requests.Load(), err)
	}
	ks, err := st.CryptoBars(ctx, "okx", "spot", "BTCUSDT", "1h", start, end)
	if err != nil || int64(len(ks)) != (end-start)/hour {
		t.Fatalf("补齐后窗口应完整 len=%d want %d err=%v", len(ks), (end-start)/hour, err)
	}
	// 现货源未安装：跳过，不报错、不发请求。
	c2, _ := newPerpSyncer(t, now, nil, enabledPerp(), []ds.KlineSource{&fakePerpSource{name: "okx"}})
	if n, err := c2.perpSyncSpotBasis(ctx, "okx", "BTCUSDT", 7); err != nil || n != 0 {
		t.Fatalf("现货源未安装应跳过 n=%d err=%v", n, err)
	}
}

func TestPerpResumesRecentStatsAfterDowntime(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	src := &fakePerpSource{name: "binance"}
	c, st := newPerpSyncer(t, now, nil, enabledPerp(), nil)
	ctx := t.Context()
	if err := st.SaveOpenInterest(ctx, src.name, "BTCUSDT", "5m", []ds.OpenInterest{{T: now.AddDate(0, 0, -45).UnixMilli(), OIUSD: 1}}); err != nil {
		t.Fatal(err)
	}
	// 正常配置的 5m 只回填两天，停机后的增量同样不能越过这个边界。
	if _, err := c.perpSyncOI(ctx, src, src.name, "BTCUSDT", "5m", 2); err != nil {
		t.Fatal(err)
	}
	if len(src.oWindows) != 1 || src.oWindows[0] != [2]int64{now.AddDate(0, 0, -2).UnixMilli(), now.UnixMilli()} {
		t.Errorf("two day window=%v", src.oWindows)
	}
	stale := now.AddDate(0, 0, -45).UnixMilli()
	ls := &fakeLSRSource{fakePerpSource: fakePerpSource{name: src.name}}
	if err := st.SaveLongShort(ctx, src.name, "BTCUSDT", "5m", []ds.LongShort{{T: stale, Ratio: 1}}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.perpSyncLSR(ctx, ls, src.name, "BTCUSDT", "5m", 2); err != nil {
		t.Fatal(err)
	}
	flow := &fakeFlowSource{fakePerpSource: fakePerpSource{name: src.name}}
	for _, kind := range []string{store.CryptoFlowTaker, store.CryptoFlowTopPosition} {
		if err := st.SaveCryptoFlow(ctx, src.name, "BTCUSDT", kind, "5m", []store.CryptoFlowPoint{{T: stale, Ratio: 1}}); err != nil {
			t.Fatal(err)
		}
		if _, err := c.perpSyncFlow(ctx, flow, src.name, "BTCUSDT", kind, "5m", 2); err != nil {
			t.Fatal(err)
		}
	}
	for _, wins := range [][][2]int64{ls.lWindows, flow.takerWins, flow.topWins} {
		if len(wins) != 1 || wins[0] != src.oWindows[0] {
			t.Errorf("inconsistent windows=%v", wins)
		}
	}
	src.oWindows = nil
	// 更长的窗口也要先裁剪保留期，空段继续往前扫。
	for range 2 {
		if _, err := c.perpSyncOI(ctx, src, src.name, "BTCUSDT", "5m", 60); err != nil {
			t.Fatal(err)
		}
	}
	if len(src.oWindows) != 2 || src.oWindows[0][1] != now.UnixMilli() || src.oWindows[1][1] != src.oWindows[0][0] || src.oWindows[1][0] < now.AddDate(0, 0, -30).UnixMilli() {
		t.Errorf("windows=%v", src.oWindows)
	}
}

func TestPerpNewContractFundingBackfill(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	listed := now.AddDate(0, 0, -30).UnixMilli()
	src := &fakePerpSource{name: "binance", funding: func(from, to int64) ([]ds.FundingRate, error) {
		if from <= listed && to > listed {
			return []ds.FundingRate{{T: listed, Rate: .0001}, {T: now.Add(-time.Minute).UnixMilli(), Rate: .0001}}, nil
		}
		return nil, nil
	}}
	c, st := newPerpSyncer(t, now, nil, enabledPerp(), nil)
	ctx := t.Context()
	for range 3 {
		if _, err := c.perpSyncFunding(ctx, src, src.name, "BTCUSDT", 180); err != nil {
			t.Fatal(err)
		}
	}
	if last, err := st.LastFundingRateT(ctx, src.name, "BTCUSDT"); err != nil || last == 0 {
		t.Errorf("last=%d err=%v", last, err)
	}
	if len(src.fWindows) != 3 || src.fWindows[0][1] != now.UnixMilli() || src.fWindows[1][1] > listed || src.fWindows[2][1] != src.fWindows[1][0] {
		t.Errorf("windows=%v", src.fWindows)
	}
}

func TestFundingHistoryYieldsToNewSettlement(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 5, 0, 0, time.UTC)
	c, st := newPerpSyncer(t, now, nil, enabledPerp(), nil)
	c.now = func() time.Time { return now }
	ctx := t.Context()
	oldErr := errors.New("old window failed")
	src := &fakePerpSource{name: "binance", funding: func(from, to int64) ([]ds.FundingRate, error) {
		if to != now.UnixMilli() {
			return nil, oldErr
		}
		return []ds.FundingRate{{T: now.Truncate(time.Hour).UnixMilli(), Rate: .0001}}, nil
	}}
	run := func(want error) {
		t.Helper()
		if _, err := c.perpSyncFunding(ctx, src, src.name, "BTCUSDT", 180); !errors.Is(err, want) {
			t.Errorf("got %v want %v", err, want)
		}
	}
	run(nil)
	run(oldErr)
	c = NewCryptoSyncer(st, nil, []string{"BTCUSDT"}, map[string]int{"1h": 7}, time.Minute)
	c.now = func() time.Time { return now }
	now = now.Add(time.Minute)
	run(nil)
	if len(src.fWindows) != 2 {
		t.Errorf("未退避 %v", src.fWindows)
	}
	now = now.Add(time.Hour)
	run(oldErr) // 先写最新结算，再重试到期的历史窗
	if got, err := st.LastFundingRateT(ctx, src.name, "BTCUSDT"); err != nil || got != now.Truncate(time.Hour).UnixMilli() {
		t.Errorf("最新结算=%d err=%v windows=%v", got, err, src.fWindows)
	}
	run(nil) // 再次失败后重新退避
	if len(src.fWindows) != 4 || src.fWindows[len(src.fWindows)-1] != src.fWindows[1] {
		t.Errorf("旧窗丢失 %v", src.fWindows)
	}
}

func TestFundingHistoryCrashBeforeCursorAdvance(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 5, 0, 0, time.UTC)
	c, st := newPerpSyncer(t, now, nil, enabledPerp(), nil)
	ctx := t.Context()
	const key = "crypto.perp.history.binance.BTCUSDT.funding."
	var registered string
	src := &fakePerpSource{name: "binance", funding: func(from, to int64) ([]ds.FundingRate, error) {
		registered, _ = st.Setting(ctx, key)
		return []ds.FundingRate{{T: now.Truncate(time.Hour).UnixMilli(), Rate: .0001}}, nil
	}}
	run := func() {
		t.Helper()
		if _, err := c.perpSyncFunding(ctx, src, src.name, "BTCUSDT", 180); err != nil {
			t.Fatal(err)
		}
	}
	run()
	if registered == "" {
		t.Error("近端入库前未登记待补范围")
	}
	// 模拟近端已入库、游标尚未推进即断电。
	if err := st.SetSetting(ctx, key, registered); err != nil {
		t.Fatal(err)
	}
	src.funding = nil
	run()
	run()
	if src.fWindows[len(src.fWindows)-1][1] > src.fWindows[0][0] {
		t.Fatalf("重启后漏掉旧窗 %v", src.fWindows)
	}
}

func TestFundingHistoryTwoHourInterval(t *testing.T) {
	checkFundingTwoHourHistory(t, false)
}

func TestFundingHistoryTwoHourRestart(t *testing.T) {
	checkFundingTwoHourHistory(t, true)
}

func checkFundingTwoHourHistory(t *testing.T, restart bool) {
	t.Helper()
	const interval = 120 * time.Minute
	now := time.Date(2026, 12, 25, 12, 5, 0, 0, time.UTC)
	ctx := t.Context()
	_, st := newPerpSyncer(t, now, nil, enabledPerp(), nil)
	fresh := func() *CryptoSyncer {
		c := NewCryptoSyncer(st, nil, []string{"BTCUSDT"}, map[string]int{"1h": 7}, interval)
		c.now = func() time.Time { return now }
		return c
	}
	c := fresh()
	src := &fakePerpSource{name: "binance", funding: func(from, to int64) ([]ds.FundingRate, error) {
		return []ds.FundingRate{{T: time.UnixMilli(to - 1).Truncate(time.Hour).UnixMilli(), Rate: .0001}}, nil
	}}
	run := func() [][2]int64 {
		t.Helper()
		start := len(src.fWindows)
		n, err := c.perpSyncFunding(ctx, src, src.name, "BTCUSDT", 180)
		if err != nil || n != len(src.fWindows)-start {
			t.Fatalf("n=%d err=%v", n, err)
		}
		return src.fWindows[start:]
	}
	first := run()
	if len(first) != 1 || first[0][1] != now.UnixMilli() {
		t.Fatalf("首轮只恢复近端 %v", first)
	}
	before := first[0][0]
	for range 2 { // 180 天减去近端 2000 小时，剩余缺口分两轮补齐。
		now = now.Add(interval)
		if restart {
			c = fresh()
		}
		windows := run()
		if len(windows) != 2 || windows[0][1] != now.UnixMilli() || windows[1][1] != before || windows[1][0] >= before {
			t.Fatalf("近端优先后应再补一段，游标 %d，请求 %v", before, windows)
		}
		before = windows[1][0]
	}
	if before != now.AddDate(0, 0, -180).UnixMilli() {
		t.Fatalf("历史未补到保留期边界 %d", before)
	}
	now = now.Add(interval)
	if got := run(); len(got) != 1 || got[0][1] != now.UnixMilli() {
		t.Fatalf("补齐后应仅取增量 %v", got)
	}
}
