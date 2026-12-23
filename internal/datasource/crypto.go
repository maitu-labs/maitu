package datasource

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"
)

// 加密货币 K 线数据插件（7×24 交易，时间一律用 UTC 毫秒）。数据同步进本地库长期保存。

// Kline 是一根 K 线。T 为开盘时间（UTC 毫秒）。
type Kline struct {
	T      int64   `json:"t"`
	Open   float64 `json:"o"`
	High   float64 `json:"h"`
	Low    float64 `json:"l"`
	Close  float64 `json:"c"`
	Volume float64 `json:"v"` // 基础币数量
	Quote  float64 `json:"q"` // 计价币成交额（如 USDT）
}

// 支持的周期。
var KlineIntervals = map[string]time.Duration{
	"1m": time.Minute, "5m": 5 * time.Minute, "15m": 15 * time.Minute,
	"1h": time.Hour, "4h": 4 * time.Hour, "1d": 24 * time.Hour,
}

// KlineSource 是加密货币 K 线数据插件。symbol 用统一写法，如 BTCUSDT。
type KlineSource interface {
	Name() string
	// Klines 返回开盘时间在 [from, to)（UTC 毫秒）内、已收盘的 K 线，按时间升序。
	Klines(ctx context.Context, symbol, interval string, from, to int64) ([]Kline, error)
	// Price 返回最新成交价（实时，用于策略与模拟盘）。
	Price(ctx context.Context, symbol string) (float64, error)
}

// KlineFactory 构造一个加密 K 线插件。
type KlineFactory func(env Env) (KlineSource, error)

var (
	klineMu  sync.RWMutex
	klineReg = map[string]KlineFactory{}
)

// RegisterKline 由插件在 init() 中调用。
func RegisterKline(name string, f KlineFactory) {
	klineMu.Lock()
	defer klineMu.Unlock()
	if _, dup := klineReg[name]; dup {
		panic("datasource: duplicate kline plugin " + name)
	}
	klineReg[name] = f
}

func UpsertKline(name string, f KlineFactory) {
	klineMu.Lock()
	defer klineMu.Unlock()
	klineReg[name] = f
}

func UnregisterKline(name string) {
	klineMu.Lock()
	defer klineMu.Unlock()
	delete(klineReg, name)
}

// BuildKline 按名称构造加密 K 线插件。
func BuildKline(name string, env Env) (KlineSource, error) {
	klineMu.RLock()
	f, ok := klineReg[name]
	klineMu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("datasource: unknown kline plugin %q", name)
	}
	return f(env)
}

// ClosedKlines 去掉尚未收盘的最后一根、按时间去重排序。
func ClosedKlines(ks []Kline, interval string, now time.Time) []Kline {
	d := KlineIntervals[interval]
	sort.Slice(ks, func(i, j int) bool { return ks[i].T < ks[j].T })
	out := ks[:0]
	for _, k := range ks {
		if d > 0 && k.T+d.Milliseconds() > now.UnixMilli() {
			continue
		}
		if len(out) > 0 && out[len(out)-1].T == k.T {
			continue
		}
		out = append(out, k)
	}
	return out
}

// PerpMaxPages 限制 PerpSource 单次调用的翻页数（单轮每个 venue/symbol 温和限速）；
// 调用方按返回数据的首尾时间继续翻页。
const PerpMaxPages = 20

// FundingRate 是永续合约一条已结算资金费率。T 为结算时间（UTC 毫秒）。
type FundingRate struct {
	T    int64
	Rate float64
}

// OpenInterest 是永续合约一条持仓量快照。T 为 UTC 毫秒；
// OI 为币本位数量（来源不提供时为 nil，如 OKX rubik 仅 USD 口径），OIUSD 为 USD 价值。
type OpenInterest struct {
	T     int64
	OI    *float64
	OIUSD float64
}

// PerpSource 是可选的永续合约行情接口，调用方对 KlineSource 做类型断言判断是否实现。
// symbol 用统一写法（如 BTCUSDT）；区间为 [from,to) UTC 毫秒，结果按时间升序。
// MarkKlines 留待后续轮次；LongShortRatio 为可选能力（LongShortRatioSource，X4）。
type PerpSource interface {
	PerpKlines(ctx context.Context, symbol, interval string, from, to int64) ([]Kline, error)
	FundingHistory(ctx context.Context, symbol string, from, to int64) ([]FundingRate, error)
	OpenInterestHistory(ctx context.Context, symbol, period string, from, to int64) ([]OpenInterest, error)
}

// LongShort 是永续合约一条多空账户比快照。T 为 UTC 毫秒；
// Ratio 为多头账户数/空头账户数比值；LongPct/ShortPct 为多/空账户占比（0–1，来源不提供时为 nil，
// 如 OKX rubik 仅比值），不能用 0 冒充缺失（同 RN2）。
type LongShort struct {
	T        int64
	Ratio    float64
	LongPct  *float64
	ShortPct *float64
}

// LongShortRatioSource 是可选的多空账户比接口，调用方对 PerpSource 做类型断言判断是否实现。
// period 用统一粒度（5m/1H/1D）；区间 [from,to) UTC 毫秒，结果按时间升序。
type LongShortRatioSource interface {
	LongShortRatio(ctx context.Context, symbol, period string, from, to int64) ([]LongShort, error)
}

// ContractValueSource 是可选的永续合约面值接口，调用方对 KlineSource 做类型断言判断是否实现。
// OKX liquidation-orders 的 sz 为张数，需 ctVal（每张合约对应的币数）换算成币数；
// 取不到时调用方把数量按未知（null）处理，不能推送错误数值。
type ContractValueSource interface {
	ContractValue(ctx context.Context, symbol string) (float64, error)
}
