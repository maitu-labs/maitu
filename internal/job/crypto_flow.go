package job

import (
	"context"
	"fmt"
	"math"
	"time"

	"market-thermometer/internal/config"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/store"
)

// v8-G5：永续主动买卖比与大户持仓多空比。同步挂在现有永续同步链路上（syncPerp），粒度与天数复用 oiPeriod/oiDays；
// 聚合进合约指标（LoadCryptoDerivatives），过热、冰点的触发条件不动，只在已触发信号的理由里追加这两个数。
// 回溯深度（2026-12-21 实测）：币安两个接口都只有最近 30 天；OKX 1H 粒度 60 天前有数据、80 天前为空。

// flowFreshAge 是两条新序列在面板和信号理由里出现的最长数据年龄：超过 6 小时（日粒度放宽到 3 个桶）没更新就不显示。
const flowFreshAge = 6 * time.Hour

// DerivativesTaker 是主动买卖比点；BuyVol/SellVol 为主动买入/卖出量（币数，来源不提供时 null）。
type DerivativesTaker struct {
	T       int64    `json:"t"`
	Ratio   float64  `json:"ratio"`
	BuyVol  *float64 `json:"buyVol"`
	SellVol *float64 `json:"sellVol"`
}

func cryptoFlowLabel(kind string) string {
	if kind == store.CryptoFlowTaker {
		return "主动买卖比"
	}
	return "大户持仓多空比"
}

// flowMaxAge 返回序列最新一点允许的最大年龄（max(6h, 3 个桶)）。
func flowMaxAge(period string) time.Duration {
	if d, ok := ds.FlowPeriods[ds.NormalizeFlowPeriod(period)]; ok {
		return max(flowFreshAge, 3*d)
	}
	return flowFreshAge
}

// perpSyncFlow 增量从最后一条之后开始；首轮按 days 取窗口，单轮窗口按粒度换算不超过 PerpMaxPages×100 个桶。
// 源未实现对应可选能力时跳过（不计错误、不发请求）；永续关闭时 syncPerp 不被调用。
func (c *CryptoSyncer) perpSyncFlow(ctx context.Context, src ds.PerpSource, venue, sym, kind, period string, days int) (int, error) {
	var fetch func(from, to int64) ([]store.CryptoFlowPoint, error)
	switch kind {
	case store.CryptoFlowTaker:
		ts, ok := src.(ds.TakerVolumeSource)
		if !ok {
			return 0, nil
		}
		fetch = func(from, to int64) ([]store.CryptoFlowPoint, error) {
			pts, err := ts.TakerVolume(ctx, sym, period, from, to)
			out := make([]store.CryptoFlowPoint, 0, len(pts))
			for _, p := range pts {
				out = append(out, store.CryptoFlowPoint{T: p.T, Ratio: p.Ratio, LongSide: new(p.BuyVol), ShortSide: new(p.SellVol)})
			}
			return out, err
		}
	case store.CryptoFlowTopPosition:
		ts, ok := src.(ds.TopTraderPositionSource)
		if !ok {
			return 0, nil
		}
		fetch = func(from, to int64) ([]store.CryptoFlowPoint, error) {
			pts, err := ts.TopTraderPositionRatio(ctx, sym, period, from, to)
			out := make([]store.CryptoFlowPoint, 0, len(pts))
			for _, p := range pts {
				out = append(out, store.CryptoFlowPoint{T: p.T, Ratio: p.Ratio, LongSide: p.LongPct, ShortSide: p.ShortPct})
			}
			return out, err
		}
	default:
		return 0, fmt.Errorf("未知序列 %q", kind)
	}
	now := c.now().UnixMilli()
	last, err := c.store.LastCryptoFlowT(ctx, venue, sym, kind, period)
	if err != nil {
		return 0, err
	}
	from := now - int64(days)*24*time.Hour.Milliseconds()
	if last > 0 {
		from = last + 1
	}
	to := now
	if periodMS := perpOIPeriodMS[period]; periodMS > 0 {
		if window := int64(ds.PerpMaxPages) * 100 * periodMS; to-from > window {
			to = from + window
		}
	}
	if to <= from {
		return 0, nil
	}
	pts, err := fetch(from, to)
	if err != nil {
		return 0, err
	}
	if err := c.store.SaveCryptoFlow(context.WithoutCancel(ctx), venue, sym, kind, period, pts); err != nil {
		return 0, err
	}
	return len(pts), nil
}

// loadDerivativesFlow 读取 [from,now] 内两条序列；最新一点超过 flowMaxAge 的整条不返回（面板不显示、理由不引用）。
func loadDerivativesFlow(ctx context.Context, st *store.Store, venue, symbol, period string, from int64, now time.Time) ([]DerivativesTaker, []DerivativesLSR, error) {
	maxAge := flowMaxAge(period).Milliseconds()
	fresh := func(pts []store.CryptoFlowPoint) bool {
		return len(pts) > 0 && now.UnixMilli()-pts[len(pts)-1].T <= maxAge
	}
	taker := []DerivativesTaker{}
	tpts, err := st.CryptoFlows(ctx, venue, symbol, store.CryptoFlowTaker, period, from, 0)
	if err != nil {
		return nil, nil, err
	}
	if fresh(tpts) {
		for _, p := range tpts {
			taker = append(taker, DerivativesTaker{T: p.T, Ratio: p.Ratio, BuyVol: p.LongSide, SellVol: p.ShortSide})
		}
	}
	top := []DerivativesLSR{}
	ppts, err := st.CryptoFlows(ctx, venue, symbol, store.CryptoFlowTopPosition, period, from, 0)
	if err != nil {
		return nil, nil, err
	}
	if fresh(ppts) {
		for _, p := range ppts {
			top = append(top, DerivativesLSR{T: p.T, Ratio: p.Ratio, LongPct: p.LongSide, ShortPct: p.ShortSide})
		}
	}
	return taker, top, nil
}

// 主动买卖比列序自检（Fable 评审 #170 必须补 1）：OKX 的列序 [ts, sellVol, buyVol] 一旦被交易所改反，
// 页面上的“主动买入占优”会整个颠倒且不报错。同步完一轮后，同一交易对两家都有最近 24 小时的数据时，
// 按同一时间桶比较两家买卖比的方向，一致率低于一半就在同步日志里写一条警告。只写日志，不改数据、不拦显示。
const (
	takerAgreementWindow     = 24 * time.Hour
	takerAgreementMin        = 0.5
	takerAgreementMinBuckets = 6 // 参与比较的桶太少时不下结论
)

// takerAgreement 按时间桶对齐两家主动买卖比，比较方向（两位小数下大于 1 或小于 1；任一边等于 1.00 的桶不参与）。
// 返回方向一致的比例和参与比较的桶数。
func takerAgreement(a, b []store.CryptoFlowPoint) (float64, int) {
	side := func(r float64) int {
		switch v := math.Round(r * 100); {
		case v > 100:
			return 1
		case v < 100:
			return -1
		}
		return 0
	}
	byT := make(map[int64]int, len(b))
	for _, p := range b {
		byT[p.T] = side(p.Ratio)
	}
	same, n := 0, 0
	for _, p := range a {
		sb, ok := byT[p.T]
		sa := side(p.Ratio)
		if !ok || sa == 0 || sb == 0 {
			continue
		}
		n++
		if sa == sb {
			same++
		}
	}
	if n == 0 {
		return 0, 0
	}
	return float64(same) / float64(n), n
}

// checkTakerAgreement 对一个交易对做列序自检；数据不够时不写任何东西。
func (c *CryptoSyncer) checkTakerAgreement(ctx context.Context, sym, period string, logf func(string, ...any)) {
	from := c.now().Add(-takerAgreementWindow).UnixMilli()
	okx, err := c.store.CryptoFlows(ctx, "okx", sym, store.CryptoFlowTaker, period, from, 0)
	if err != nil {
		return
	}
	bin, err := c.store.CryptoFlows(ctx, "binance", sym, store.CryptoFlowTaker, period, from, 0)
	if err != nil {
		return
	}
	rate, n := takerAgreement(okx, bin)
	if n < takerAgreementMinBuckets || rate >= takerAgreementMin {
		return
	}
	logf("⚠ 永续 %s 主动买卖比自检：最近 24 小时 OKX 与币安方向一致的只有 %.0f%%（%d 个时间桶），低于一半，可能是交易所改了返回列序，请核对 OKX taker-volume-contract 的文档", sym, rate*100, n)
}

// binanceStatsDays 是币安持仓量、多空比、主动买卖比、大户持仓多空比能取到的天数（更早的起点报 -1130）。
const binanceStatsDays = 30

// binanceRetentionNote 在币安首次回填且设置的天数超过 30 时说明“已按 30 天取”，免得用户以为数据不全是故障。
// 四条序列里任何一条还没有数据就算首次回填；之后的增量轮不再提示。
func (c *CryptoSyncer) binanceRetentionNote(ctx context.Context, perp config.CryptoPerp, logf func(string, ...any)) {
	if perp.OIDays <= binanceStatsDays {
		return
	}
	for _, sym := range perp.Symbols {
		lasts := []func() (int64, error){
			func() (int64, error) { return c.store.LastOpenInterestT(ctx, "binance", sym, perp.OIPeriod) },
			func() (int64, error) { return c.store.LastLongShortT(ctx, "binance", sym, perp.OIPeriod) },
			func() (int64, error) {
				return c.store.LastCryptoFlowT(ctx, "binance", sym, store.CryptoFlowTaker, perp.OIPeriod)
			},
			func() (int64, error) {
				return c.store.LastCryptoFlowT(ctx, "binance", sym, store.CryptoFlowTopPosition, perp.OIPeriod)
			},
		}
		for _, last := range lasts {
			if t, err := last(); err == nil && t == 0 {
				logf("ℹ 币安持仓量、多空比、主动买卖比、大户持仓多空比只提供最近 %d 天，设置的 %d 天已按 %d 天取", binanceStatsDays, perp.OIDays, binanceStatsDays)
				return
			}
		}
	}
}

// TakerSideText 是主动买卖比的文字说明：大于 1 主动买入占优，小于 1 主动卖出占优，两位小数下等于 1 时不写。
func TakerSideText(ratio float64) string {
	switch {
	case math.Round(ratio*100) > 100:
		return "主动买入占优"
	case math.Round(ratio*100) < 100:
		return "主动卖出占优"
	}
	return ""
}

// flowReasons 是追加到已触发信号理由里的句子（只描述数值，不加别的解读）；序列为空（无数据或已过期）时不写。
func flowReasons(taker []DerivativesTaker, top []DerivativesLSR) []string {
	var out []string
	if n := len(taker); n > 0 {
		r := taker[n-1].Ratio
		s := fmt.Sprintf("主动买卖比 %.2f", r)
		if side := TakerSideText(r); side != "" {
			s += "（" + side + "）"
		}
		out = append(out, s)
	}
	if n := len(top); n > 0 {
		out = append(out, fmt.Sprintf("大户持仓多空比 %.2f", top[n-1].Ratio))
	}
	return out
}

// withFlowReasons 只给 status=triggered 的信号在理由末尾追加两个比值；kind、status、asOf 和原有理由一律不动（C6）。
func withFlowReasons(signals []DerivativesSignal, taker []DerivativesTaker, top []DerivativesLSR) []DerivativesSignal {
	extra := flowReasons(taker, top)
	if len(extra) == 0 {
		return signals
	}
	out := make([]DerivativesSignal, len(signals))
	for i, s := range signals {
		if s.Status == signalTriggered {
			s.Reasons = append(append([]string(nil), s.Reasons...), extra...)
		}
		out[i] = s
	}
	return out
}
