package job

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

// fakeFlowSource 在 fakePerpSource 之上实现两个 v8-G5 可选能力，记录请求窗口。
type fakeFlowSource struct {
	fakePerpSource
	flowMu      sync.Mutex
	takerWins   [][2]int64
	topWins     [][2]int64
	takerErr    error
	takerPeriod string
}

func (f *fakeFlowSource) TakerVolume(_ context.Context, _, period string, from, to int64) ([]ds.TakerVolume, error) {
	f.flowMu.Lock()
	f.takerWins = append(f.takerWins, [2]int64{from, to})
	f.takerPeriod = period
	f.flowMu.Unlock()
	if f.takerErr != nil {
		return nil, f.takerErr
	}
	tv, _ := ds.NewTakerVolume(from, 90, 100)
	return []ds.TakerVolume{tv}, nil
}

func (f *fakeFlowSource) TopTraderPositionRatio(_ context.Context, _, _ string, from, to int64) ([]ds.LongShort, error) {
	f.flowMu.Lock()
	f.topWins = append(f.topWins, [2]int64{from, to})
	f.flowMu.Unlock()
	long, short := 0.6657, 0.3343
	return []ds.LongShort{{T: from, Ratio: 1.9911, LongPct: &long, ShortPct: &short}}, nil
}

// 源没实现可选能力：跳过，不报错、不写库。
func TestPerpSyncFlowOptionalSkip(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	src := &fakePerpSource{name: "okx"}
	c, st := newPerpSyncer(t, now, nil, enabledPerp(), []ds.KlineSource{src})
	if err := c.PerpSyncOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{store.CryptoFlowTaker, store.CryptoFlowTopPosition} {
		if pts, err := st.CryptoFlows(context.Background(), "okx", "BTCUSDT", kind, "1H", 0, 0); err != nil || len(pts) != 0 {
			t.Fatalf("%s 未实现应跳过 pts=%+v err=%v", kind, pts, err)
		}
	}
}

// 首轮按 oiDays 取窗口、粒度复用 oiPeriod；增量从 last+1；分量照实入库；一项失败只记错误，不影响另一项。
func TestPerpSyncFlowIncremental(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	src := &fakeFlowSource{fakePerpSource: fakePerpSource{name: "okx"}}
	c, st := newPerpSyncer(t, now, nil, enabledPerp(), []ds.KlineSource{src})
	if err := c.PerpSyncOnce(ctx); err != nil {
		t.Fatal(err)
	}
	wantFrom := now.UnixMilli() - 7*24*time.Hour.Milliseconds()
	if len(src.takerWins) != 1 || src.takerWins[0] != [2]int64{wantFrom, now.UnixMilli()} || src.takerPeriod != "1H" {
		t.Fatalf("taker 窗口=%v period=%s", src.takerWins, src.takerPeriod)
	}
	if len(src.topWins) != 1 || src.topWins[0] != [2]int64{wantFrom, now.UnixMilli()} {
		t.Fatalf("top 窗口=%v", src.topWins)
	}
	taker, err := st.CryptoFlows(ctx, "okx", "BTCUSDT", store.CryptoFlowTaker, "1H", 0, 0)
	if err != nil || len(taker) != 1 || taker[0].Ratio != 0.9 || taker[0].LongSide == nil || *taker[0].LongSide != 90 || *taker[0].ShortSide != 100 {
		t.Fatalf("taker=%+v err=%v", taker, err)
	}
	top, err := st.CryptoFlows(ctx, "okx", "BTCUSDT", store.CryptoFlowTopPosition, "1H", 0, 0)
	if err != nil || len(top) != 1 || top[0].Ratio != 1.9911 || top[0].LongSide == nil || *top[0].LongSide != 0.6657 {
		t.Fatalf("top=%+v err=%v", top, err)
	}
	src.takerErr = fmt.Errorf("boom")
	if err := c.PerpSyncOnce(ctx); err == nil {
		t.Fatal("主动买卖比失败应计入错误")
	}
	if len(src.takerWins) != 2 || src.takerWins[1][0] != taker[0].T+1 {
		t.Fatalf("增量应从 last+1：%v", src.takerWins)
	}
	if len(src.topWins) != 2 || src.topWins[1][0] != top[0].T+1 {
		t.Fatalf("主动买卖比失败不应影响大户多空比：%v", src.topWins)
	}
}

// 合约指标聚合：两条序列新鲜时随接口返回，已触发信号的理由末尾追加两句；超过 6 小时没更新整条不返回、理由不加。
func TestLoadCryptoDerivativesFlow(t *testing.T) {
	ctx := context.Background()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "deriv-flow.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	hour := time.Hour.Milliseconds()
	day := 24 * hour
	n := now.UnixMilli()
	// 与 TestLoadCryptoDerivatives 同一组触发过热的数据。
	if err := st.SaveFundingRates(ctx, "okx", "BTCUSDT", []ds.FundingRate{{T: n - 16*hour, Rate: 0.0004}, {T: n - 8*hour, Rate: 0.0004}, {T: n, Rate: 0.0004}}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveOpenInterest(ctx, "okx", "BTCUSDT", "1H", []ds.OpenInterest{{T: n - day, OIUSD: 100}, {T: n, OIUSD: 120}}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveKlinesMarket(ctx, "okx", "perp", "BTCUSDT", "1h", []ds.Kline{{T: n - day, Close: 100.05}, {T: n, Close: 101}}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveKlinesMarket(ctx, "okx", "spot", "BTCUSDT", "1h", []ds.Kline{{T: n - day, Close: 100}, {T: n, Close: 100}}); err != nil {
		t.Fatal(err)
	}
	base, err := LoadCryptoDerivatives(ctx, st, "okx", "BTCUSDT", "1H", 7, now)
	if err != nil || len(base.Signals) != 1 || base.Signals[0].Status != signalTriggered || len(base.Signals[0].Reasons) != 3 {
		t.Fatalf("基线应触发过热且 3 条理由：%+v err=%v", base.Signals, err)
	}
	if base.Taker == nil || base.TopPosition == nil || len(base.Taker) != 0 || len(base.TopPosition) != 0 {
		t.Fatalf("没有数据应为空数组（不是 null）：%+v %+v", base.Taker, base.TopPosition)
	}

	buy, sell := 95.0, 100.0
	if err := st.SaveCryptoFlow(ctx, "okx", "BTCUSDT", store.CryptoFlowTaker, "1H", []store.CryptoFlowPoint{
		{T: n - 3*hour, Ratio: 1.2}, {T: n - 2*hour, Ratio: buy / sell, LongSide: &buy, ShortSide: &sell},
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveCryptoFlow(ctx, "okx", "BTCUSDT", store.CryptoFlowTopPosition, "1H", []store.CryptoFlowPoint{{T: n - 7*hour, Ratio: 0.88}}); err != nil {
		t.Fatal(err)
	}
	d, err := LoadCryptoDerivatives(ctx, st, "okx", "BTCUSDT", "1H", 7, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Taker) != 2 || d.Taker[1].BuyVol == nil || *d.Taker[1].BuyVol != 95 || d.AsOf.Taker != n-2*hour {
		t.Fatalf("taker=%+v asOf=%+v", d.Taker, d.AsOf)
	}
	if len(d.TopPosition) != 0 || d.AsOf.TopPosition != 0 {
		t.Fatalf("大户多空比最新一点 7 小时前，超过 6 小时应不返回：%+v", d.TopPosition)
	}
	sig := d.Signals[0]
	if sig.Kind != base.Signals[0].Kind || sig.Status != base.Signals[0].Status || sig.AsOf != base.Signals[0].AsOf {
		t.Fatalf("信号本身不能变：%+v vs %+v", sig, base.Signals[0])
	}
	if !slices.Equal(sig.Reasons[:3], base.Signals[0].Reasons) || len(sig.Reasons) != 4 || sig.Reasons[3] != "主动买卖比 0.95（主动卖出占优）" {
		t.Fatalf("理由应在末尾追加主动买卖比：%q", sig.Reasons)
	}

	if err := st.SaveCryptoFlow(ctx, "okx", "BTCUSDT", store.CryptoFlowTopPosition, "1H", []store.CryptoFlowPoint{{T: n - hour, Ratio: 1.9911}}); err != nil {
		t.Fatal(err)
	}
	d, err = LoadCryptoDerivatives(ctx, st, "okx", "BTCUSDT", "1H", 7, now)
	if err != nil || len(d.TopPosition) != 2 || d.AsOf.TopPosition != n-hour {
		t.Fatalf("top=%+v err=%v", d.TopPosition, err)
	}
	if got := d.Signals[0].Reasons; len(got) != 5 || got[4] != "大户持仓多空比 1.99" {
		t.Fatalf("理由应追加大户持仓多空比：%q", got)
	}
	// 日粒度放宽到 3 个桶：2 天前的点仍算新鲜。
	if err := st.SaveCryptoFlow(ctx, "okx", "BTCUSDT", store.CryptoFlowTaker, "1D", []store.CryptoFlowPoint{{T: n - 2*day, Ratio: 1}}); err != nil {
		t.Fatal(err)
	}
	daily, err := LoadCryptoDerivatives(ctx, st, "okx", "BTCUSDT", "1D", 7, now)
	if err != nil || len(daily.Taker) != 1 {
		t.Fatalf("日粒度 2 天前的点应显示：%+v err=%v", daily.Taker, err)
	}
}

func TestTakerSideText(t *testing.T) {
	for ratio, want := range map[float64]string{1.2: "主动买入占优", 0.8: "主动卖出占优", 1.0: "", 1.004: "", 0.996: "", 1.006: "主动买入占优"} {
		if got := TakerSideText(ratio); got != want {
			t.Errorf("TakerSideText(%v)=%q want %q", ratio, got, want)
		}
	}
}

// Y9 / C6：回放 30 天逐小时评估，加入主动买卖比和大户多空比前后，过热、冰点信号的触发时刻、状态和原有理由完全一致（差异为 0），
// 只有已触发的信号在理由末尾多两句。触发判断用的是改动前原样的 derivativeSignals，这里锁住 withFlowReasons 不改判断。
func TestFlowReasonsReplay30DaysNoTriggerDiff(t *testing.T) {
	hour := time.Hour.Milliseconds()
	day := 24 * hour
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
	const days = 37 // 7 天预热 + 30 天回放
	var rates []store.FundingRatePoint
	var oi []DerivativesOI
	var basis []DerivativesBasis
	var taker []DerivativesTaker
	var top []DerivativesLSR
	oiUSD := 1e9
	for h := int64(0); h < days*24; h++ {
		t0 := start + h*hour
		d, hod := h/24, h%24
		phase := d % 6 // 2、3 日：多头过热；5 日：空头付费冰点；其余平稳
		if hod%8 == 0 {
			rate := 0.0001
			switch phase {
			case 2, 3:
				rate = 0.0004
			case 5:
				rate = -0.0004
			}
			rates = append(rates, store.FundingRatePoint{T: t0, Rate: rate})
		}
		if phase == 2 || phase == 3 {
			oiUSD *= 1.006
		} else if phase == 4 {
			oiUSD /= 1.006
		}
		oi = append(oi, DerivativesOI{T: t0, OIUSD: oiUSD})
		bp := 0.0002
		if phase == 2 || phase == 3 {
			bp = 0.0005 + 0.0001*float64(hod) + 0.002*float64(phase-2)
		}
		basis = append(basis, DerivativesBasis{T: t0, BasisPct: bp})
		taker = append(taker, DerivativesTaker{T: t0, Ratio: 0.8 + 0.02*float64(hod)})
		top = append(top, DerivativesLSR{T: t0, Ratio: 1.5 + 0.01*float64(hod)})
	}
	upTo := func(now int64) ([]store.FundingRatePoint, []DerivativesOI, []DerivativesBasis, []DerivativesTaker, []DerivativesLSR) {
		from := now - 7*day
		var r []store.FundingRatePoint
		for _, p := range rates {
			if p.T >= from && p.T <= now {
				r = append(r, p)
			}
		}
		cut := func(t int64) bool { return t >= from && t <= now }
		var o []DerivativesOI
		for _, p := range oi {
			if cut(p.T) {
				o = append(o, p)
			}
		}
		var b []DerivativesBasis
		for _, p := range basis {
			if cut(p.T) {
				b = append(b, p)
			}
		}
		var tk []DerivativesTaker
		for _, p := range taker {
			if cut(p.T) {
				tk = append(tk, p)
			}
		}
		var tp []DerivativesLSR
		for _, p := range top {
			if cut(p.T) {
				tp = append(tp, p)
			}
		}
		return r, o, b, tk, tp
	}
	var beforeFired, afterFired []string
	for h := int64(7 * 24); h < days*24; h++ {
		now := start + h*hour
		f, o, b, tk, tp := upTo(now)
		_, baseline, _ := evaluatePerp(f, o, b, "okx", "1H", time.UnixMilli(now))
		_, signals, _ := evaluatePerp(f, o, b, "okx", "1H", time.UnixMilli(now))
		after := withFlowReasons(signals, tk, tp)
		if len(baseline) != len(after) {
			t.Fatalf("h=%d 信号条数变了：%+v vs %+v", h, baseline, after)
		}
		for i := range baseline {
			x, y := baseline[i], after[i]
			if x.Kind != y.Kind || x.Status != y.Status || x.Venue != y.Venue || x.AsOf != y.AsOf || !slices.Equal(x.Reasons, y.Reasons[:len(x.Reasons)]) {
				t.Fatalf("h=%d 信号变了：%+v vs %+v", h, x, y)
			}
			extra := len(y.Reasons) - len(x.Reasons)
			if x.Status == signalTriggered {
				beforeFired = append(beforeFired, fmt.Sprintf("%d:%s", now, x.Kind))
				afterFired = append(afterFired, fmt.Sprintf("%d:%s", now, y.Kind))
				if extra != 2 || !strings.HasPrefix(y.Reasons[len(y.Reasons)-2], "主动买卖比 ") || !strings.HasPrefix(y.Reasons[len(y.Reasons)-1], "大户持仓多空比 ") {
					t.Fatalf("h=%d 已触发信号应追加两句：%q", h, y.Reasons)
				}
			} else if extra != 0 {
				t.Fatalf("h=%d 数据不足的条目不应追加：%q", h, y.Reasons)
			}
		}
	}
	if !slices.Equal(beforeFired, afterFired) {
		t.Fatalf("触发时刻有差异")
	}
	var overheat, freeze int
	for _, s := range beforeFired {
		if strings.HasSuffix(s, ":overheat") {
			overheat++
		} else {
			freeze++
		}
	}
	if overheat == 0 || freeze == 0 {
		t.Fatalf("回放样本应同时覆盖过热和冰点：overheat=%d freeze=%d", overheat, freeze)
	}
}

// Fable 评审 #170：主动买卖比列序自检——按时间桶比较两家方向，等于 1.00 的桶不参与。
func TestTakerAgreement(t *testing.T) {
	pts := func(rs ...float64) []store.CryptoFlowPoint {
		out := make([]store.CryptoFlowPoint, len(rs))
		for i, r := range rs {
			out[i] = store.CryptoFlowPoint{T: int64(i), Ratio: r}
		}
		return out
	}
	rate, n := takerAgreement(pts(1.2, 0.8, 1.1, 0.9, 1.0), pts(1.3, 0.7, 0.9, 0.95, 1.2))
	if n != 4 || rate != 0.75 {
		t.Fatalf("rate=%v n=%d", rate, n)
	}
	if rate, n := takerAgreement(pts(1.2), nil); n != 0 || rate != 0 {
		t.Fatalf("没有对齐的桶 rate=%v n=%d", rate, n)
	}
}

// 列序被改反（两家方向大多相反）时只在同步日志里写警告，不改库里的数据；方向一致或桶太少时什么都不写。
func TestCheckTakerAgreementLogsOnly(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	c, st := newPerpSyncer(t, now, nil, enabledPerp(), nil)
	hour := time.Hour.Milliseconds()
	seed := func(sym string, flip bool, buckets int) {
		var okx, bin []store.CryptoFlowPoint
		for i := 1; i <= buckets; i++ {
			r := 1.2
			if i%3 == 0 {
				r = 0.8
			}
			other := r
			if flip {
				other = 1 / r
			}
			okx = append(okx, store.CryptoFlowPoint{T: now.UnixMilli() - int64(i)*hour, Ratio: r})
			bin = append(bin, store.CryptoFlowPoint{T: now.UnixMilli() - int64(i)*hour, Ratio: other})
		}
		if err := st.SaveCryptoFlow(ctx, "okx", sym, store.CryptoFlowTaker, "1H", okx); err != nil {
			t.Fatal(err)
		}
		if err := st.SaveCryptoFlow(ctx, "binance", sym, store.CryptoFlowTaker, "1H", bin); err != nil {
			t.Fatal(err)
		}
	}
	seed("BTCUSDT", true, 20)
	seed("ETHUSDT", false, 20)
	seed("SOLUSDT", true, 3)
	var lines []string
	logf := func(f string, a ...any) { lines = append(lines, fmt.Sprintf(f, a...)) }
	for _, sym := range []string{"BTCUSDT", "ETHUSDT", "SOLUSDT"} {
		c.checkTakerAgreement(ctx, sym, "1H", logf)
	}
	if len(lines) != 1 || !strings.Contains(lines[0], "BTCUSDT") || !strings.Contains(lines[0], "0%") || !strings.HasPrefix(lines[0], "⚠") {
		t.Fatalf("只有方向相反且桶够的 BTCUSDT 应告警：%q", lines)
	}
	got, err := st.CryptoFlows(ctx, "okx", "BTCUSDT", store.CryptoFlowTaker, "1H", 0, 0)
	if err != nil || len(got) != 20 || got[19].Ratio != 1.2 {
		t.Fatalf("自检不应改数据：n=%d err=%v", len(got), err)
	}
}

// 设置天数超过 30（日粒度）时，币安首次回填在同步日志里写明已按 30 天取；不超过 30 天时不写。
func TestBinanceRetentionNote(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		days int
		want bool
	}{{60, true}, {30, false}} {
		perp := enabledPerp()
		perp.Venues, perp.OIPeriod, perp.OIDays = []string{"binance"}, "1D", c.days
		src := &fakeFlowSource{fakePerpSource: fakePerpSource{name: "binance"}}
		syncer, _ := newPerpSyncer(t, now, nil, perp, []ds.KlineSource{src})
		if err := syncer.PerpSyncOnce(context.Background()); err != nil {
			t.Fatal(err)
		}
		got := strings.Contains(strings.Join(syncer.lastLog, "\n"), "已按 30 天取")
		if got != c.want {
			t.Fatalf("days=%d 提示=%v want %v：%q", c.days, got, c.want, syncer.lastLog)
		}
	}
}
