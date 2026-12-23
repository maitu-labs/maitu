package web

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

// v8-G2：概况的共用函数（方案 4.6、5.2 节要求的 4 根、60 根、美股满一年、加密不满一年、加密 400 根）。

func approx(t *testing.T, name string, got *float64, want float64) {
	t.Helper()
	if got == nil || math.Abs(*got-want) > 1e-6 {
		if got == nil {
			t.Fatalf("%s = null，应为 %.6f", name, want)
		}
		t.Fatalf("%s = %.6f，应为 %.6f", name, *got, want)
	}
}

// dailyBars 从 start 起每天一根（skipWeekend 时跳过周六日），收盘价由 closeAt(i) 给出，高低价各偏 1%。
func dailyBars(start string, n int, skipWeekend bool, closeAt func(i int) float64) []ovBar {
	d, _ := time.Parse(time.DateOnly, start)
	out := make([]ovBar, 0, n)
	for len(out) < n {
		if skipWeekend && (d.Weekday() == time.Saturday || d.Weekday() == time.Sunday) {
			d = d.AddDate(0, 0, 1)
			continue
		}
		c := closeAt(len(out))
		out = append(out, ovBar{Date: d.Format(time.DateOnly), High: c * 1.01, Low: c * 0.99, Close: c})
		d = d.AddDate(0, 0, 1)
	}
	return out
}

func TestComputeOverviewFourBars(t *testing.T) {
	v := computeOverview(dailyBars("2026-12-14", 4, true, func(i int) float64 { return 100 + float64(i) }))
	if v.Bars != 4 || v.FirstDate != "2026-12-14" || v.AsOf != "2026-12-17" {
		t.Fatalf("根数与日期：%+v", v)
	}
	if v.Chg5 != nil || v.Chg20 != nil || v.Chg60 != nil || v.Chg1y != nil || v.High52 != nil || v.MaxDD != nil || v.RangePos != nil {
		t.Fatalf("4 根时近 5 日起都算不出：%+v", v)
	}
	if v.Note != "本地日线从 12-14 起，不足 1 年" {
		t.Fatalf("不足 1 年的说明：%q", v.Note)
	}
}

func TestComputeOverviewSixtyBarsBoundary(t *testing.T) {
	bars := dailyBars("2026-09-01", 60, true, func(i int) float64 { return 100 + float64(i) })
	v := computeOverview(bars)
	// 近 N 根要 N+1 根：60 根时近 60 日算不出，近 5、20 日照常
	if v.Chg60 != nil {
		t.Fatalf("60 根时近 60 日应为 null：%v", *v.Chg60)
	}
	approx(t, "chg5", v.Chg5, (159.0/154-1)*100)
	approx(t, "chg20", v.Chg20, (159.0/139-1)*100)
	v = computeOverview(append(bars, ovBar{Date: "2026-11-24", High: 161, Low: 159, Close: 160}))
	approx(t, "chg60（61 根）", v.Chg60, (160.0/100-1)*100)
}

func TestComputeOverviewUSFullYear(t *testing.T) {
	// 美股 265 根（只跳周末，没有节假日，跨度刚过 365 天）：近 1 年的基准是“不晚于 365 天前”的最后一根，不是 250 根前
	bars := dailyBars("2025-12-01", 265, true, func(i int) float64 {
		switch {
		case i == 100:
			return 200 // 高点
		case i == 150:
			return 80 // 回撤到底
		}
		return 100 + float64(i)*0.1
	})
	bars[120].High = 250 // 52 周最高用最高价，不用收盘价
	bars[150].Low = 70
	v := computeOverview(bars)
	last := bars[len(bars)-1]
	lastDay, _ := time.Parse(time.DateOnly, last.Date)
	cutoff := lastDay.AddDate(0, 0, -365).Format(time.DateOnly)
	base := -1
	for i, b := range bars {
		if b.Date <= cutoff {
			base = i
		}
	}
	if base < 0 || v.YearFrom != bars[base].Date || v.YearFrom > cutoff {
		t.Fatalf("近 1 年基准应为不晚于 %s 的最后一根：%q（第 %d 根）", cutoff, v.YearFrom, base)
	}
	if v.Note != "" {
		t.Fatalf("满一年不应有说明：%q", v.Note)
	}
	approx(t, "chg1y", v.Chg1y, (last.Close/bars[base].Close-1)*100)
	approx(t, "high52", v.High52, 250)
	approx(t, "low52", v.Low52, 70)
	if v.High52Date != bars[120].Date || v.Low52Date != bars[150].Date {
		t.Fatalf("52 周高低日期：%s %s", v.High52Date, v.Low52Date)
	}
	approx(t, "rangePos", v.RangePos, (last.Close-70)/(250-70)*100)
	approx(t, "fromHigh", v.FromHigh, (last.Close/250-1)*100)
	approx(t, "maxDrawdown", v.MaxDD, (80.0/200-1)*100)
	if v.MaxDDFrom != bars[100].Date || v.MaxDDTo != bars[150].Date {
		t.Fatalf("最大回撤起止：%s → %s", v.MaxDDFrom, v.MaxDDTo)
	}
}

func TestComputeOverviewCryptoShortAndFullYear(t *testing.T) {
	// 加密 300 根（天天交易）：不足 365 天，近 1 年三样都不出
	short := dailyBars("2026-02-01", 300, false, func(i int) float64 { return 50000 + float64(i) })
	v := computeOverview(short)
	if v.Chg1y != nil || v.High52 != nil || v.Low52 != nil || v.MaxDD != nil || v.RangePos != nil || v.FromHigh != nil {
		t.Fatalf("300 根不该出近 1 年：%+v", v)
	}
	if v.Note != "本地日线从 02-01 起，不足 1 年" || v.Chg60 == nil {
		t.Fatalf("说明与近 60 天：%q %v", v.Note, v.Chg60)
	}
	// 加密 400 根：近 1 年的基准正好是 365 天前那一根（不是 250 根前）
	full := dailyBars("2025-11-01", 400, false, func(i int) float64 { return 100 + float64(i) })
	v = computeOverview(full)
	if want := full[len(full)-1-365]; v.YearFrom != want.Date {
		t.Fatalf("加密近 1 年基准应为 365 天前那根 %s：%s", want.Date, v.YearFrom)
	}
	approx(t, "chg1y", v.Chg1y, (499.0/134-1)*100)
	if v.MaxDD != nil {
		t.Fatalf("一路上涨没有回撤，不写 0：%v", *v.MaxDD)
	}
	approx(t, "rangePos", v.RangePos, (499-134*0.99)/(499*1.01-134*0.99)*100)
}

func TestComputeOverviewMissingHighLowFallsBackToClose(t *testing.T) {
	bars := dailyBars("2025-01-01", 400, false, func(i int) float64 { return 10 + float64(i%7) })
	for i := range bars {
		bars[i].High, bars[i].Low = 0, 0 // 本地缺高低价（库里是 NULL，读出来是 0）
	}
	v := computeOverview(bars)
	approx(t, "low52", v.Low52, 10)
	approx(t, "high52", v.High52, 16)
}

// 美股概况接口：只用不晚于美东定稿日的日线，按拆股前复权（与日 K 接口同一口径）；没装插件时也能读本地日线。
func TestSecurityUSOverviewUsesFinalAdjustedBars(t *testing.T) {
	srv, h, st := newTestServerWithStore(t)
	cookies := testAdminCookies(t, h)
	ctx := context.Background()
	// 北京 2026-12-18 08:00 = 美东 12-17 19:00：定稿到 12-17；库里还有一根 12-18 的（不该算进去）
	srv.now = func() time.Time { return time.Date(2026, 12, 18, 8, 0, 0, 0, ds.Shanghai) }
	var bars []store.IntlBar
	for _, b := range dailyBars("2026-09-01", 80, true, func(i int) float64 { return 100 + float64(i) }) {
		bars = append(bars, store.IntlBar{Date: b.Date, Open: b.Close, High: b.High, Low: b.Low, Close: b.Close, Volume: 1})
	}
	last := bars[len(bars)-1].Date
	if last <= "2026-12-17" {
		bars = append(bars, store.IntlBar{Date: "2026-12-18", Open: 999, High: 999, Low: 999, Close: 999})
	}
	if _, err := st.UpsertIntlBars(ctx, job.USMarketID, "AAPL", "fake", bars); err != nil {
		t.Fatal(err)
	}
	// 12-01 起 1 拆 2：之前的价格除以 2，涨跌幅按复权后的价格算
	if _, err := st.UpsertIntlActions(ctx, job.USMarketID, "AAPL", "fake", []store.IntlAction{{ExDate: "2026-12-01", SplitRatio: 2}}); err != nil {
		t.Fatal(err)
	}
	w := do(h, http.MethodGet, "/api/securities/us/aapl/overview", "", cookies, "")
	var v overviewView
	if err := json.Unmarshal(w.Body.Bytes(), &v); w.Code != http.StatusOK || err != nil {
		t.Fatalf("overview: %d %s", w.Code, w.Body)
	}
	if v.AsOf > "2026-12-17" {
		t.Fatalf("没定稿的日线不该算进去：asOf=%s", v.AsOf)
	}
	adj, _ := adjustSplits(bars, []store.IntlAction{{ExDate: "2026-12-01", SplitRatio: 2}})
	var in []ovBar
	for _, b := range adj {
		if b.Date <= "2026-12-17" {
			in = append(in, ovBar{Date: b.Date, High: b.High, Low: b.Low, Close: b.Close})
		}
	}
	want := computeOverview(in)
	if v.Bars != want.Bars || v.Chg20 == nil || math.Abs(*v.Chg20-*want.Chg20) > 1e-9 {
		t.Fatalf("应与复权后的日线算出的一致：%+v vs %+v", v, want)
	}
	if w := do(h, http.MethodGet, "/api/securities/us/600519/overview", "", cookies, ""); w.Code != http.StatusBadRequest {
		t.Fatalf("A 股代码应拒绝：%d", w.Code)
	}
}

// overviewKlineSource 记录补拉请求；返回 1d K 线（from..to 之间每天一根）。
type overviewKlineSource struct {
	mu    sync.Mutex
	calls int
}

func (*overviewKlineSource) Name() string { return "binance" }
func (o *overviewKlineSource) Klines(_ context.Context, _, iv string, from, to int64) ([]ds.Kline, error) {
	o.mu.Lock()
	o.calls++
	o.mu.Unlock()
	day := (24 * time.Hour).Milliseconds()
	var out []ds.Kline
	for t := from - from%day; t <= to; t += day {
		out = append(out, ds.Kline{T: t, Open: 100, High: 102, Low: 98, Close: 101})
	}
	return out, nil
}
func (*overviewKlineSource) Price(context.Context, string) (float64, error) { return 0, nil }

func cryptoOverviewServer(t *testing.T, src ds.KlineSource, now time.Time) (*store.Store, http.Handler, []*http.Cookie) {
	t.Helper()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "overview.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	syncer := job.NewCryptoSyncer(st, []ds.KlineSource{src}, []string{"BTCUSDT"}, map[string]int{"1h": 7}, 0)
	hub, err := ds.NewHub(ds.Env{}, []string{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	hash, _ := bcrypt.GenerateFromPassword([]byte("correct-horse"), bcrypt.MinCost)
	srv := New(Options{PasswordHash: string(hash), Crypto: syncer}, st, hub, job.NewRunner(st, hub, market.CN, time.Now()))
	srv.now = func() time.Time { return now }
	h := srv.Handler()
	return st, h, testAdminCookies(t, h)
}

// 加密概况接口：只算已收完的 UTC 日线；本地已到昨天那根时不向交易所补；近 1 年按 365 天。
func TestCryptoOverviewClosedBarsOnly(t *testing.T) {
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	src := &overviewKlineSource{}
	st, h, cookies := cryptoOverviewServer(t, src, now)
	day := (24 * time.Hour).Milliseconds()
	today := now.UnixMilli() - now.UnixMilli()%day
	var ks []ds.Kline
	for i := 400; i >= 0; i-- { // 400 根已收完的 + 今天正在走的一根
		c := 100 + float64(400-i)
		ks = append(ks, ds.Kline{T: today - int64(i)*day, Open: c, High: c + 1, Low: c - 1, Close: c})
	}
	if err := st.SaveKlinesMarket(context.Background(), "binance", "spot", "BTCUSDT", "1d", ks); err != nil {
		t.Fatal(err)
	}
	w := do(h, http.MethodGet, "/api/crypto/overview?symbol=BTCUSDT&venue=binance", "", cookies, "")
	var v overviewView
	if err := json.Unmarshal(w.Body.Bytes(), &v); w.Code != http.StatusOK || err != nil {
		t.Fatalf("overview: %d %s", w.Code, w.Body)
	}
	if v.AsOf != "2026-12-20" || v.Venue != "binance" {
		t.Fatalf("应截至 UTC 12-20（今天那根没收完）：%+v", v)
	}
	if v.YearFrom != "2025-12-20" {
		t.Fatalf("近 1 年基准应为 365 天前那根：%s", v.YearFrom)
	}
	if src.calls != 0 {
		t.Fatalf("本地已到昨天，不该向交易所补：%d", src.calls)
	}
	if w := do(h, http.MethodGet, "/api/crypto/overview?symbol=DOGEUSDT", "", cookies, ""); w.Code != http.StatusBadRequest {
		t.Fatalf("没配置的品种应拒绝：%d", w.Code)
	}
}

// 本地没有日线：和 K 线接口一样向交易所补，补回来后照常算。
func TestCryptoOverviewFetchesWhenEmpty(t *testing.T) {
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	src := &overviewKlineSource{}
	_, h, cookies := cryptoOverviewServer(t, src, now)
	w := do(h, http.MethodGet, "/api/crypto/overview?symbol=BTCUSDT", "", cookies, "")
	var v overviewView
	if err := json.Unmarshal(w.Body.Bytes(), &v); w.Code != http.StatusOK || err != nil {
		t.Fatalf("overview: %d %s", w.Code, w.Body)
	}
	if src.calls == 0 || v.Bars < 365 || v.AsOf != "2026-12-20" || v.Chg1y == nil {
		t.Fatalf("应补拉后算出近 1 年：calls=%d %+v", src.calls, v)
	}
}
