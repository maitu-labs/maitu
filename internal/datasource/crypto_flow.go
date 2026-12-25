package datasource

import (
	"context"
	"math"
	"strings"
	"time"
)

// v8-G5：永续合约的主动买卖比与大户持仓多空比（可选能力，调用方对 PerpSource 做类型断言）。
// period 用统一粒度（5m/1H/1D）；区间 [from,to) UTC 毫秒，结果按时间升序，只含已收盘的整桶
// （OKX 最新一桶未收盘，数值还会变，不能按 last+1 增量存下半桶）。
// 回溯深度（2026-12-21 实测）：币安两个接口都只认最近 30 天的 startTime（31 天报 -1130）；
// OKX rubik 1H 粒度 60 天有数据、80 天为空。

// TakerVolume 是一桶主动买卖量（币数）。Ratio = BuyVol / SellVol；SellVol 为 0 的桶由源丢弃，不用 0 冒充。
type TakerVolume struct {
	T       int64
	BuyVol  float64
	SellVol float64
	Ratio   float64
}

// TakerVolumeSource 提供主动买卖量（币安 takerlongshortRatio、OKX taker-volume-contract）。
type TakerVolumeSource interface {
	TakerVolume(ctx context.Context, symbol, period string, from, to int64) ([]TakerVolume, error)
}

// TopTraderPositionSource 提供大户持仓多空比（币安 topLongShortPositionRatio、OKX long-short-position-ratio-contract-top-trader）。
// Ratio 为大户多头持仓 / 空头持仓；LongPct/ShortPct 为多/空持仓占比（0–1，OKX 只给比值，为 nil）。
type TopTraderPositionSource interface {
	TopTraderPositionRatio(ctx context.Context, symbol, period string, from, to int64) ([]LongShort, error)
}

// BinanceStatsDays 是币安持仓量、多空比与主动成交数据的保留天数。
const BinanceStatsDays = 30

// FlowPeriods 是两个新序列支持的统一粒度及其桶长。
var FlowPeriods = map[string]time.Duration{"5m": 5 * time.Minute, "1H": time.Hour, "1D": 24 * time.Hour}

// NormalizeFlowPeriod 把大小写不一的粒度写法归一（1h → 1H、1d → 1D、5M → 5m）；不认识的原样返回。
func NormalizeFlowPeriod(p string) string {
	switch strings.ToLower(p) {
	case "5m":
		return "5m"
	case "1h":
		return "1H"
	case "1d":
		return "1D"
	}
	return p
}

// FlowBucketClosed 判断起点为 t、长度为 d 的桶在 now 时是否已收盘。
func FlowBucketClosed(t int64, d time.Duration, now time.Time) bool {
	return t+d.Milliseconds() <= now.UnixMilli()
}

// NewTakerVolume 校验并构造一桶主动买卖量：数值须有限、非负，卖出量须为正（否则比值无意义）。
func NewTakerVolume(t int64, buy, sell float64) (TakerVolume, bool) {
	if math.IsNaN(buy) || math.IsInf(buy, 0) || math.IsNaN(sell) || math.IsInf(sell, 0) || buy < 0 || sell <= 0 {
		return TakerVolume{}, false
	}
	return TakerVolume{T: t, BuyVol: buy, SellVol: sell, Ratio: buy / sell}, true
}

// ValidRatio 判断比值是否可用（有限且为正）。
func ValidRatio(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v > 0
}
