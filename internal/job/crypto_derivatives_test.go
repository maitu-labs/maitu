package job

import (
	"context"
	"math"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

// X4：资金费率年化按相邻时间差中位数推算（8h→×1095，4h→×2190），单点间隔未知置 null。
func TestBuildDerivativesFundingAnnualized(t *testing.T) {
	hour := time.Hour.Milliseconds()
	rates := []store.FundingRatePoint{{T: 0, Rate: 0.0001}, {T: 8 * hour, Rate: 0.0002}, {T: 16 * hour, Rate: 0.0003}}
	pts := buildDerivativesFunding(rates)
	if len(pts) != 3 || pts[0].Annualized == nil || math.Abs(*pts[0].Annualized-0.0001*365*24/8) > 1e-12 {
		t.Fatalf("8h 年化 pts=%+v", pts)
	}
	four := buildDerivativesFunding([]store.FundingRatePoint{{T: 0, Rate: 0.0001}, {T: 4 * hour, Rate: 0.0001}})
	if four[0].Annualized == nil || math.Abs(*four[0].Annualized-0.0001*365*24/4) > 1e-12 {
		t.Fatalf("4h 年化 pts=%+v", four)
	}
	one := buildDerivativesFunding([]store.FundingRatePoint{{T: 0, Rate: 0.0001}})
	if one[0].Annualized != nil {
		t.Fatalf("单点年化应为 null：%+v", one)
	}
}

// X4：基差按同一 venue 1h 永续/现货对齐，缺现货跳过，basisPct=basis/spot，不年化。
func TestBuildDerivativesBasis(t *testing.T) {
	ctx := context.Background()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "deriv.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	hour := time.Hour.Milliseconds()
	// okx 永续 3 根（t=0,1h,2h），现货只有 t=0,2h（t=1h 缺）；binance 现货不参与。
	if err := st.SaveKlinesMarket(ctx, "okx", "perp", "BTCUSDT", "1h", []ds.Kline{
		{T: 0, Close: 101}, {T: hour, Close: 102}, {T: 2 * hour, Close: 103},
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveKlinesMarket(ctx, "okx", "spot", "BTCUSDT", "1h", []ds.Kline{
		{T: 0, Close: 100}, {T: 2 * hour, Close: 100},
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveKlinesMarket(ctx, "binance", "spot", "BTCUSDT", "1h", []ds.Kline{{T: hour, Close: 100}}); err != nil {
		t.Fatal(err)
	}
	basis, err := buildDerivativesBasis(ctx, st, "okx", "BTCUSDT", 0)
	if err != nil || len(basis) != 2 {
		t.Fatalf("basis=%+v err=%v", basis, err)
	}
	if basis[0].T != 0 || basis[0].Perp != 101 || basis[0].Spot != 100 || basis[0].Basis != 1 || basis[0].BasisPct != 0.01 {
		t.Fatalf("basis[0]=%+v", basis[0])
	}
	if basis[1].T != 2*hour {
		t.Fatalf("缺现货的 t=1h 应跳过，且不用 binance 补：%+v", basis)
	}
}

// X4：杠杆过热三条件全满足才触发；任一可评估条件不达阈值不触发；缺数据产出说明条目。
func TestEvalOverheat(t *testing.T) {
	hour := time.Hour.Milliseconds()
	day := 24 * hour
	annual := 0.438
	funding := []DerivativesFunding{{T: day, Rate: 0.0004, Annualized: &annual}}
	oi := []DerivativesOI{{T: 0, OIUSD: 100}, {T: day, OIUSD: 120}}
	basis := []DerivativesBasis{{T: 0, BasisPct: 0.0005}, {T: day, BasisPct: 0.01}}
	sig, ok := evalOverheat(funding, oi, basis, "okx", hour)
	if !ok || sig.Kind != "overheat" || sig.Status != "triggered" || len(sig.Reasons) != 3 || sig.AsOf != day {
		t.Fatalf("应触发过热 sig=%+v ok=%v", sig, ok)
	}
	// 年化不足：明确不触发，无条目。
	low := 0.05
	f2 := []DerivativesFunding{{T: day, Rate: 0.00005, Annualized: &low}}
	if _, ok := evalOverheat(f2, oi, basis, "okx", hour); ok {
		t.Fatal("年化 5% 不应触发过热")
	}
	// OI 24h 前缺失：产出缺数据条目。
	if sig, ok := evalOverheat(funding, []DerivativesOI{{T: day, OIUSD: 120}}, basis, "okx", hour); !ok || sig.Status != "insufficient" || len(sig.Reasons) == 0 {
		t.Fatalf("缺 24h 前 OI 应产出说明条目 sig=%+v ok=%v", sig, ok)
	}
	// 基差 24h 前缺失：产出缺数据条目（insufficient，不是触发）。
	if sig, ok := evalOverheat(funding, oi, []DerivativesBasis{{T: day, BasisPct: 0.01}}, "okx", hour); !ok || sig.Status != "insufficient" || len(sig.Reasons) == 0 {
		t.Fatalf("缺 24h 前基差应产出说明条目 sig=%+v ok=%v", sig, ok)
	}
	// 基差率不足：明确不触发。
	b2 := []DerivativesBasis{{T: 0, BasisPct: 0.0005}, {T: day, BasisPct: 0.0005}}
	if _, ok := evalOverheat(funding, oi, b2, "okx", hour); ok {
		t.Fatal("基差率未走阔不应触发过热")
	}
}

// X4：冰点按单期费率≤-0.03% 或年化≤-30%；缺数据产出说明；正值不触发。
func TestEvalFreeze(t *testing.T) {
	// 单期费率触发（不论年化）。
	rate := []DerivativesFunding{{T: 1000, Rate: -0.0004}}
	if sig, ok := evalFreeze(rate, "okx"); !ok || sig.Kind != "freeze" || sig.Status != "triggered" || len(sig.Reasons) != 1 {
		t.Fatalf("单期 -0.04%% 应触发冰点 sig=%+v ok=%v", sig, ok)
	}
	// 年化触发（单期未达）。
	annual := -0.35
	ann := []DerivativesFunding{{T: 1000, Rate: -0.0001, Annualized: &annual}}
	if sig, ok := evalFreeze(ann, "okx"); !ok || sig.Status != "triggered" || len(sig.Reasons) != 1 {
		t.Fatalf("年化 -35%% 应触发冰点 sig=%+v ok=%v", sig, ok)
	}
	// 正值且年化已知：不触发。
	pos := 0.1
	posFunding := []DerivativesFunding{{T: 1000, Rate: 0.0001, Annualized: &pos}}
	if _, ok := evalFreeze(posFunding, "okx"); ok {
		t.Fatal("正费率不应触发冰点")
	}
	// 缺资金费率：产出说明条目。
	if sig, ok := evalFreeze(nil, "okx"); !ok || sig.Status != "insufficient" || len(sig.Reasons) == 0 {
		t.Fatalf("缺数据应产出说明 sig=%+v ok=%v", sig, ok)
	}
	// 单期未达且年化未知：产出缺数据说明。
	if sig, ok := evalFreeze([]DerivativesFunding{{T: 1000, Rate: 0.0001}}, "okx"); !ok || sig.Status != "insufficient" || len(sig.Reasons) == 0 {
		t.Fatalf("年化未知应产出说明 sig=%+v ok=%v", sig, ok)
	}
}

// X4：LoadCryptoDerivatives 聚合资金费率/持仓量叠加价/基差/多空比与 asOf；无数据返回空数组。
func TestLoadCryptoDerivatives(t *testing.T) {
	ctx := context.Background()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "deriv.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	hour := time.Hour.Milliseconds()
	day := 24 * hour
	n := now.UnixMilli()
	if err := st.SaveFundingRates(ctx, "okx", "BTCUSDT", []ds.FundingRate{
		{T: n - 16*hour, Rate: 0.0004}, {T: n - 8*hour, Rate: 0.0004}, {T: n, Rate: 0.0004},
	}); err != nil {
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
	if err := st.SaveLongShort(ctx, "okx", "BTCUSDT", "1H", []ds.LongShort{{T: n, Ratio: 3.9}}); err != nil {
		t.Fatal(err)
	}
	d, err := LoadCryptoDerivatives(ctx, st, "okx", "BTCUSDT", "1H", 7, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Funding) != 3 || len(d.OI) != 2 || len(d.Basis) != 2 || len(d.LSR) != 1 {
		t.Fatalf("序列长度 funding=%d oi=%d basis=%d lsr=%d", len(d.Funding), len(d.OI), len(d.Basis), len(d.LSR))
	}
	if d.OI[1].Price == nil || *d.OI[1].Price != 101 || d.OI[0].Price == nil || *d.OI[0].Price != 100.05 {
		t.Fatalf("持仓量叠加价 oi=%+v", d.OI)
	}
	if d.AsOf.Funding != n || d.AsOf.OI != n || d.AsOf.Basis != n || d.AsOf.LSR != n {
		t.Fatalf("asOf=%+v", d.AsOf)
	}
	if len(d.Signals) != 1 || d.Signals[0].Kind != "overheat" || d.Signals[0].Status != "triggered" {
		t.Fatalf("应触发过热 signals=%+v", d.Signals)
	}
	// 日视图仍需 24 小时前的相邻点。显示曲线不扩窗，当前判断和告警不随天数变。
	for _, days := range []int{1, 7, 30} {
		got, err := LoadCryptoDerivatives(ctx, st, "okx", "BTCUSDT", "1H", days, now.Add(time.Minute))
		if err != nil || !reflect.DeepEqual(got.Signals, d.Signals) || got.Settled == nil || got.Settled.T != n {
			t.Fatalf("%d 天状态不一致: %v %+v", days, err, got.Signals)
		}
		if days == 1 && (len(got.OI) != 1 || len(got.Basis) != 1) {
			t.Fatal("一天视图不应夹带昨天的对照点")
		}
	}
	stale, err := LoadCryptoDerivatives(ctx, st, "okx", "BTCUSDT", "1H", 7, now.Add(4*time.Hour))
	if err != nil || len(stale.Basis) != 2 || len(stale.Signals) != 1 || stale.Signals[0].Status != signalInsufficient {
		t.Fatalf("过期时保留曲线但不亮灯: %v %+v", err, stale.Signals)
	}
	// 无数据：空数组不报错。
	empty, err := LoadCryptoDerivatives(ctx, st, "binance", "ETHUSDT", "1H", 7, now)
	if err != nil || len(empty.Funding) != 0 || len(empty.OI) != 0 || len(empty.Basis) != 0 || len(empty.LSR) != 0 {
		t.Fatalf("无数据应空数组 empty=%+v err=%v", empty, err)
	}

	// 同币不同所的结算方向相反，另一币种无结算。固定时钟对照告警与各档曲线，断更后分别撤下。
	if err := st.SaveFundingRates(ctx, "binance", "BTCUSDT", []ds.FundingRate{{T: n, Rate: -0.0003}}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		venue, symbol string
		rate          *float64
		hours         int
		want          string
	}{
		{"okx", "BTCUSDT", new(0.0004), 0, "overheat"},
		{"okx", "BTCUSDT", new(0.0004), 4, ""},
		{"okx", "BTCUSDT", nil, 13, ""},
		{"binance", "BTCUSDT", new(-0.0003), 0, "freeze"},
		{"binance", "BTCUSDT", new(-0.0003), 4, "freeze"},
		{"binance", "BTCUSDT", nil, 13, ""},
		{"binance", "ETHUSDT", nil, 0, ""},
	} {
		at := now.Add(time.Duration(tc.hours) * time.Hour)
		alert, err := ComputePerpMetrics(ctx, st, tc.venue, tc.symbol, "1H", at)
		want := map[string]float64{"overheat": 1, "freeze": -1}[tc.want]
		if err != nil || (alert.Signal == nil) != (tc.rate == nil) || (alert.Signal != nil && *alert.Signal != want) {
			t.Fatalf("%+v 告警不符: %+v %v", tc, alert, err)
		}
		for _, days := range []int{1, 7, 30} {
			view, err := LoadCryptoDerivatives(ctx, st, tc.venue, tc.symbol, "1H", days, at)
			got := view.Settled
			if err != nil || (got == nil) != (tc.rate == nil) || (got != nil && (got.Rate != *tc.rate || got.T != n)) {
				t.Fatalf("%+v %d 天结算不符: %+v %v", tc, days, got, err)
			}
			var lit string
			for _, signal := range view.Signals {
				if signal.Status == signalTriggered {
					lit += signal.Kind
				}
			}
			if lit != tc.want {
				t.Fatalf("%+v %d 天信号不符: %+v", tc, days, view.Signals)
			}
		}
	}
}

// RQ4：资金费率只有一个点（年化为 null）且缺 OI/基差时，信号均为 insufficient，不能当作触发。
func TestDerivativesSignalsInsufficientSingleFundingPoint(t *testing.T) {
	ctx := context.Background()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "deriv-single.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	if err := st.SaveFundingRates(ctx, "okx", "BTCUSDT", []ds.FundingRate{{T: now.UnixMilli(), Rate: 0.0001}}); err != nil {
		t.Fatal(err)
	}
	d, err := LoadCryptoDerivatives(ctx, st, "okx", "BTCUSDT", "1H", 7, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Signals) == 0 {
		t.Fatal("缺数据应产出说明条目")
	}
	for _, sig := range d.Signals {
		if sig.Status != "insufficient" {
			t.Fatalf("单点资金费率/缺 OI/基差应为 insufficient：%+v", sig)
		}
	}
}
