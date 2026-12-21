package job

import (
	"context"
	"fmt"
	"math"
	"sort"
	"time"

	"market-thermometer/internal/store"
)

// X4 合约指标聚合：资金费率（年化按实测结算间隔）、持仓量叠加永续收盘价、基差（永续-现货，不年化）、多空比，
// 以及杠杆过热/冰点共振信号。全部来自本地 DuckDB（同步任务写入），只读不发网络请求。
// 基差取舍：永续无到期日，基差不做年化（年化只用于资金费率）；见 docs/phase8-plan.md X4。

// 共振信号阈值（X4，来源 phase8-plan X4 规格）。常量集中于此，含义见各行注释，文档同步列出。
const (
	// overheatFundingAnnual：杠杆过热要求最新资金费率年化 ≥ 30%（多头付费过热）。
	overheatFundingAnnual = 0.30
	// overheatOIGrowth24h：杠杆过热要求持仓量 USD 价值 24 小时增幅 ≥ 10%（杠杆加仓）。
	overheatOIGrowth24h = 0.10
	// overheatBasisPct：杠杆过热要求最新基差率 ≥ 0.1% 且高于 24 小时前（升水走阔）。
	overheatBasisPct = 0.001
	// freezeFundingRate：冰点按单期资金费率 ≤ -0.03% 判断（不论结算间隔，空头付费极端）。
	freezeFundingRate = -0.0003
	// freezeFundingAnnual：冰点也可按年化 ≤ -30% 判断。
	freezeFundingAnnual = -0.30
)

// oiPeriodInterval 把持仓量粒度映射到永续 K 线周期（叠加同一时刻收盘价用）。
var oiPeriodInterval = map[string]string{"5m": "5m", "1H": "1h", "1D": "1d"}

// DerivativesFunding 是资金费率点；Annualized 按实测结算间隔中位数推算，间隔不足时为 null。
type DerivativesFunding struct {
	T          int64    `json:"t"`
	Rate       float64  `json:"rate"`
	Annualized *float64 `json:"annualized"`
}

// DerivativesOI 是持仓量点；Price 为同一时刻永续收盘价（无对应 K 线时 null）。
type DerivativesOI struct {
	T     int64    `json:"t"`
	OI    *float64 `json:"oi"`
	OIUSD float64  `json:"oiUsd"`
	Price *float64 `json:"price"`
}

// DerivativesBasis 是基差点（同一 venue 1h 永续与现货收盘价对齐）；BasisPct=Basis/Spot，不年化。
type DerivativesBasis struct {
	T        int64   `json:"t"`
	Perp     float64 `json:"perp"`
	Spot     float64 `json:"spot"`
	Basis    float64 `json:"basis"`
	BasisPct float64 `json:"basisPct"`
}

// DerivativesLSR 是多空账户比点；LongPct/ShortPct 为占比小数（0–1，来源不提供时 null）。
type DerivativesLSR struct {
	T        int64    `json:"t"`
	Ratio    float64  `json:"ratio"`
	LongPct  *float64 `json:"longPct"`
	ShortPct *float64 `json:"shortPct"`
}

// 信号状态（RQ4）：只有 triggered 算信号；insufficient 仅说明缺什么数据，不能显示成过热/冰点。
const (
	signalTriggered    = "triggered"
	signalInsufficient = "insufficient"
)

// DerivativesSignal 是一条共振信号；reasons 为中文纯文本（触发条件值或缺少的数据）。
// Status 为 triggered（真正触发）或 insufficient（数据不足，仅说明）。
type DerivativesSignal struct {
	Kind    string   `json:"kind"` // overheat / freeze
	Status  string   `json:"status"`
	Venue   string   `json:"venue"`
	Reasons []string `json:"reasons"`
	AsOf    int64    `json:"asOf"`
}

// DerivativesAsOf 是各序列最后一个点的时间（无数据为 0）。
type DerivativesAsOf struct {
	Funding int64 `json:"funding"`
	OI      int64 `json:"oi"`
	Basis   int64 `json:"basis"`
	LSR     int64 `json:"lsr"`
	// v8-G5：主动买卖比、大户持仓多空比（序列已过期不返回时为 0）。
	Taker       int64 `json:"taker"`
	TopPosition int64 `json:"topPosition"`
}

// CryptoDerivatives 是单交易所合约指标聚合结果。
type CryptoDerivatives struct {
	Symbol  string               `json:"symbol"`
	Venue   string               `json:"venue"`
	Days    int                  `json:"days"`
	Funding []DerivativesFunding `json:"funding"`
	OI      []DerivativesOI      `json:"oi"`
	Basis   []DerivativesBasis   `json:"basis"`
	LSR     []DerivativesLSR     `json:"lsr"`
	// v8-G5：主动买卖比、大户持仓多空比；最新一点超过 6 小时（日粒度 3 个桶）没更新时为空数组。
	Taker       []DerivativesTaker  `json:"taker"`
	TopPosition []DerivativesLSR    `json:"topPosition"`
	Signals     []DerivativesSignal `json:"signals"`
	AsOf        DerivativesAsOf     `json:"asOf"`
}

// CryptoDerivativesSummary 是 resonance 的 derivatives 字段（聚合各永续交易所信号）。
type CryptoDerivativesSummary struct {
	Signals []DerivativesSignal `json:"signals"`
}

// LoadCryptoDerivatives 读取本地库聚合单交易所合约指标；无数据返回空数组不报错。
func LoadCryptoDerivatives(ctx context.Context, st *store.Store, venue, symbol, oiPeriod string, days int, now time.Time) (CryptoDerivatives, error) {
	out := CryptoDerivatives{Symbol: symbol, Venue: venue, Days: days,
		Funding: []DerivativesFunding{}, OI: []DerivativesOI{}, Basis: []DerivativesBasis{}, LSR: []DerivativesLSR{}, Signals: []DerivativesSignal{},
		Taker: []DerivativesTaker{}, TopPosition: []DerivativesLSR{}}
	from := now.UnixMilli() - int64(days)*24*time.Hour.Milliseconds()

	rates, err := st.FundingRates(ctx, venue, symbol, from, 0)
	if err != nil {
		return out, err
	}
	out.Funding = buildDerivativesFunding(rates)

	obs, err := st.OpenInterests(ctx, venue, symbol, oiPeriod, from, 0)
	if err != nil {
		return out, err
	}
	var priceByT map[int64]float64
	if interval := oiPeriodInterval[oiPeriod]; interval != "" {
		bars, berr := st.CryptoBars(ctx, venue, "perp", symbol, interval, from, 0)
		if berr != nil {
			return out, berr
		}
		priceByT = make(map[int64]float64, len(bars))
		for _, b := range bars {
			priceByT[b.T] = b.Close
		}
	}
	for _, o := range obs {
		p := DerivativesOI{T: o.T, OI: o.OI, OIUSD: o.OIUSD}
		if c, ok := priceByT[o.T]; ok {
			p.Price = new(c)
		}
		out.OI = append(out.OI, p)
	}

	out.Basis, err = buildDerivativesBasis(ctx, st, venue, symbol, from)
	if err != nil {
		return out, err
	}

	ls, err := st.LongShorts(ctx, venue, symbol, oiPeriod, from, 0)
	if err != nil {
		return out, err
	}
	for _, p := range ls {
		out.LSR = append(out.LSR, DerivativesLSR{T: p.T, Ratio: p.Ratio, LongPct: p.LongPct, ShortPct: p.ShortPct})
	}

	if n := len(out.Funding); n > 0 {
		out.AsOf.Funding = out.Funding[n-1].T
	}
	if n := len(out.OI); n > 0 {
		out.AsOf.OI = out.OI[n-1].T
	}
	if n := len(out.Basis); n > 0 {
		out.AsOf.Basis = out.Basis[n-1].T
	}
	if n := len(out.LSR); n > 0 {
		out.AsOf.LSR = out.LSR[n-1].T
	}
	out.Signals = derivativeSignals(out.Funding, out.OI, out.Basis, venue, perpOIPeriodMS[oiPeriod])

	// v8-G5：主动买卖比、大户持仓多空比。触发条件不动，只在已触发信号的理由末尾追加（withFlowReasons）。
	out.Taker, out.TopPosition, err = loadDerivativesFlow(ctx, st, venue, symbol, oiPeriod, from, now)
	if err != nil {
		return out, err
	}
	if n := len(out.Taker); n > 0 {
		out.AsOf.Taker = out.Taker[n-1].T
	}
	if n := len(out.TopPosition); n > 0 {
		out.AsOf.TopPosition = out.TopPosition[n-1].T
	}
	out.Signals = withFlowReasons(out.Signals, out.Taker, out.TopPosition)
	return out, nil
}

// LoadCryptoDerivativesSignals 聚合多个永续交易所的共振信号（resonance 的 derivatives 字段用）。
func LoadCryptoDerivativesSignals(ctx context.Context, st *store.Store, venues []string, symbol, oiPeriod string, days int, now time.Time) ([]DerivativesSignal, error) {
	out := []DerivativesSignal{}
	for _, venue := range venues {
		d, err := LoadCryptoDerivatives(ctx, st, venue, symbol, oiPeriod, days, now)
		if err != nil {
			return nil, err
		}
		out = append(out, d.Signals...)
	}
	return out, nil
}

// buildDerivativesFunding 年化按序列相邻时间差的中位数推算（不写死 8 小时）；不足两点时间隔未知置 null。
func buildDerivativesFunding(rates []store.FundingRatePoint) []DerivativesFunding {
	out := make([]DerivativesFunding, 0, len(rates))
	var diffs []int64
	for i := 1; i < len(rates); i++ {
		if d := rates[i].T - rates[i-1].T; d > 0 {
			diffs = append(diffs, d)
		}
	}
	var intervalHours float64
	if len(diffs) > 0 {
		sort.Slice(diffs, func(i, j int) bool { return diffs[i] < diffs[j] })
		median := diffs[len(diffs)/2]
		if len(diffs)%2 == 0 {
			median = (diffs[len(diffs)/2-1] + diffs[len(diffs)/2]) / 2
		}
		intervalHours = float64(median) / float64(time.Hour.Milliseconds())
	}
	for _, r := range rates {
		p := DerivativesFunding{T: r.T, Rate: r.Rate}
		if intervalHours > 0 {
			p.Annualized = new(r.Rate * 365 * 24 / intervalHours)
		}
		out = append(out, p)
	}
	return out
}

// buildDerivativesBasis 同一 venue 1h 永续与现货收盘价按时间对齐；任一边缺数据（或现货价非正）跳过，不用其他交易所补。
func buildDerivativesBasis(ctx context.Context, st *store.Store, venue, symbol string, from int64) ([]DerivativesBasis, error) {
	perp, err := st.CryptoBars(ctx, venue, "perp", symbol, "1h", from, 0)
	if err != nil {
		return nil, err
	}
	spot, err := st.CryptoBars(ctx, venue, "spot", symbol, "1h", from, 0)
	if err != nil {
		return nil, err
	}
	spotByT := make(map[int64]float64, len(spot))
	for _, b := range spot {
		spotByT[b.T] = b.Close
	}
	out := []DerivativesBasis{}
	for _, b := range perp {
		sc, ok := spotByT[b.T]
		if !ok || sc <= 0 {
			continue
		}
		basis := b.Close - sc
		out = append(out, DerivativesBasis{T: b.T, Perp: b.Close, Spot: sc, Basis: basis, BasisPct: basis / sc})
	}
	return out, nil
}

// derivativeSignals 评估杠杆过热与冰点；触发或缺数据时各产出一条信号（reasons 说明条件值或缺少的数据）。
func derivativeSignals(funding []DerivativesFunding, oi []DerivativesOI, basis []DerivativesBasis, venue string, oiPeriodMS int64) []DerivativesSignal {
	out := []DerivativesSignal{}
	if sig, ok := evalOverheat(funding, oi, basis, venue, oiPeriodMS); ok {
		out = append(out, sig)
	}
	if sig, ok := evalFreeze(funding, venue); ok {
		out = append(out, sig)
	}
	return out
}

// evalOverheat：年化≥30% 且 OI 24h 增幅≥10% 且基差率≥0.1% 且高于 24h 前。
// 任一可评估条件不达阈值即不触发（无条目）；条件所需数据缺失时产出缺数据条目并在 reasons 说明。
func evalOverheat(funding []DerivativesFunding, oi []DerivativesOI, basis []DerivativesBasis, venue string, oiPeriodMS int64) (DerivativesSignal, bool) {
	sig := DerivativesSignal{Kind: "overheat", Venue: venue}
	day := 24 * time.Hour.Milliseconds()
	if oiPeriodMS <= 0 {
		oiPeriodMS = time.Hour.Milliseconds()
	}
	var fa *float64
	var fundingT int64
	if n := len(funding); n > 0 {
		fa = funding[n-1].Annualized
		fundingT = funding[n-1].T
	}
	var oiLatest, oi24 *DerivativesOI
	var oiT int64
	if n := len(oi); n > 0 {
		oiLatest = &oi[n-1]
		oiT = oiLatest.T
		ts := make([]int64, len(oi))
		for i := range oi {
			ts[i] = oi[i].T
		}
		if idx := nearestIndex(ts, oiLatest.T-day, oiPeriodMS); idx >= 0 {
			oi24 = &oi[idx]
		}
	}
	var bLatest, b24 *DerivativesBasis
	var basisT int64
	if n := len(basis); n > 0 {
		bLatest = &basis[n-1]
		basisT = bLatest.T
		ts := make([]int64, len(basis))
		for i := range basis {
			ts[i] = basis[i].T
		}
		if idx := nearestIndex(ts, bLatest.T-day, 2*time.Hour.Milliseconds()); idx >= 0 {
			b24 = &basis[idx]
		}
	}
	fundingMet := fa != nil && *fa >= overheatFundingAnnual
	oiMissing := oiLatest == nil || oi24 == nil || oi24.OIUSD <= 0
	var oiGrowth float64
	oiMet := false
	if !oiMissing {
		oiGrowth = (oiLatest.OIUSD - oi24.OIUSD) / oi24.OIUSD
		oiMet = oiGrowth >= overheatOIGrowth24h
	}
	basisMissing := bLatest == nil || b24 == nil
	basisMet := !basisMissing && bLatest.BasisPct >= overheatBasisPct && bLatest.BasisPct > b24.BasisPct
	// 任一可评估条件不达阈值：明确不触发，无条目。
	if (fa != nil && !fundingMet) || (!oiMissing && !oiMet) || (!basisMissing && !basisMet) {
		return sig, false
	}
	sig.AsOf = max(fundingT, oiT, basisT)
	if fundingMet && oiMet && basisMet {
		sig.Status = signalTriggered
		sig.Reasons = []string{
			fmt.Sprintf("资金费率年化 %.0f%%", *fa*100),
			fmt.Sprintf("持仓量 24 小时增长 %.1f%%", oiGrowth*100),
			fmt.Sprintf("基差率 %.2f%% 高于 24 小时前", bLatest.BasisPct*100),
		}
		return sig, true
	}
	// 无明确不达阈值但缺数据：产出缺数据条目。
	var reasons []string
	if fa == nil {
		reasons = append(reasons, "缺少资金费率年化数据")
	}
	if oiMissing {
		reasons = append(reasons, "缺少 24 小时前持仓量数据")
	}
	if basisMissing {
		reasons = append(reasons, "缺少 24 小时前基差数据")
	}
	sig.Reasons = reasons
	sig.Status = signalInsufficient
	return sig, true
}

// evalFreeze：单期费率≤-0.03% 或年化≤-30%。缺资金费率数据时产出缺数据条目。
func evalFreeze(funding []DerivativesFunding, venue string) (DerivativesSignal, bool) {
	sig := DerivativesSignal{Kind: "freeze", Venue: venue}
	if len(funding) == 0 {
		sig.Reasons = []string{"缺少资金费率数据，无法判断冰点"}
		sig.Status = signalInsufficient
		return sig, true
	}
	last := funding[len(funding)-1]
	sig.AsOf = last.T
	rateMet := last.Rate <= freezeFundingRate
	annualMet := last.Annualized != nil && *last.Annualized <= freezeFundingAnnual
	if rateMet || annualMet {
		var reasons []string
		if rateMet {
			reasons = append(reasons, fmt.Sprintf("单期资金费率 %.4f%%", last.Rate*100))
		}
		if annualMet {
			reasons = append(reasons, fmt.Sprintf("资金费率年化 %.0f%%", *last.Annualized*100))
		}
		sig.Reasons = reasons
		sig.Status = signalTriggered
		return sig, true
	}
	if last.Annualized == nil {
		sig.Reasons = []string{"缺少资金费率年化数据，无法完全判断冰点"}
		sig.Status = signalInsufficient
		return sig, true
	}
	return sig, false
}

// nearestIndex 返回升序时间序列中最接近 target 的下标；最近距离超过 tol 视为缺数据返回 -1。
func nearestIndex(ts []int64, target, tol int64) int {
	best, bestDiff := -1, int64(math.MaxInt64)
	for i, t := range ts {
		d := t - target
		if d < 0 {
			d = -d
		}
		if d < bestDiff {
			best, bestDiff = i, d
		}
	}
	if best >= 0 && bestDiff <= tol {
		return best
	}
	return -1
}
