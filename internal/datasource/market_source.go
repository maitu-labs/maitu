package datasource

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
)

// MarketSource 是非 A 股市场包（插件协议 v2 的 market_source，美股、港股等）的宿主侧接口。
// 与 StockSource 分开：StockSource 的语义是“6 位代码 + 收盘价 + 除权乘数 + 进 A 股全市场同步”，
// 海外市场的代码混进去会污染选股、广度与因子快照。
//
// 约定：
//   - 日线日期一律是交易所当地日期（YYYY-MM-DD），不要换算成北京日期；
//   - 分钟 K、报价时间戳一律是 Unix 毫秒（UTC）；
//   - 方法只有在插件声明了对应能力（见 MarketCap*）时才会真正调用，否则返回 ErrNotSupported。
type MarketSource interface {
	Name() string
	Markets() []string
	Meta(ctx context.Context, market string) (MarketMeta, error)
	Calendar(ctx context.Context, market, from, to string) ([]MarketDay, error)
	ListSecurities(ctx context.Context, market, cursor string) ([]Security, string, error)
	SearchSecurities(ctx context.Context, market, q string, limit int) ([]Security, error)
	Quotes(ctx context.Context, market string, symbols []string) (QuoteSnapshot, error)
	DailyBars(ctx context.Context, market, symbol, from, to, adjust string) ([]MarketDailyBar, error)
	IntradayBars(ctx context.Context, market, symbol, period string, fromMs, toMs int64) ([]IntradayBar, error)
	Actions(ctx context.Context, market, symbol, from string) ([]CorporateAction, error)
	Fundamentals(ctx context.Context, market string, symbols []string) ([]MarketFundamental, error)
}

// market_source 的能力名（清单 capabilities 或 initialize 回包中声明）。
const (
	MarketCapMeta         = "meta"
	MarketCapCalendar     = "calendar"
	MarketCapSecurities   = "securities"
	MarketCapSearch       = "search"
	MarketCapQuotes       = "quotes"
	MarketCapDaily        = "bars.daily"
	MarketCapIntraday     = "bars.intraday"
	MarketCapActions      = "actions"
	MarketCapFundamentals = "fundamentals"
)

// IntradayPeriods 是 bars.intraday 支持的周期。
var IntradayPeriods = []string{"1m", "5m", "15m", "30m", "60m"}

// MarketSession 是一个交易时段（交易所当地时间 HH:MM）。name：pre | regular | post | 其他（如 A 股的 am / pm）。
type MarketSession struct {
	Name  string `json:"name"`
	Open  string `json:"open"`
	Close string `json:"close"`
}

// PriceTick 是最小价位档：价格低于 Below 时最小变动为 Tick；Below 省略表示其余价格。
type PriceTick struct {
	Below *float64 `json:"below,omitempty"`
	Tick  float64  `json:"tick"`
}

// MarketMeta 是 market.meta 的返回：市场规则。
type MarketMeta struct {
	Market          string          `json:"market"`
	Timezone        string          `json:"timezone"` // IANA 时区，如 America/New_York
	Currency        string          `json:"currency"` // ISO 4217，如 USD
	Sessions        []MarketSession `json:"sessions"`
	LotSize         int             `json:"lotSize"`               // 最小交易单位（股）
	PriceTicks      []PriceTick     `json:"priceTicks"`            // 最小价位
	LimitRule       string          `json:"limitRule"`             // none | percent
	LimitPct        float64         `json:"limitPct,omitempty"`    // limitRule=percent 时的涨跌幅限制（如 0.1）
	SameDayExit     bool            `json:"sameDayExit"`           // 当天买入能否当天卖出
	ColorConvention string          `json:"colorConvention"`       // red_up | green_up
	Note            string          `json:"note,omitempty"`        // 白话说明
	DataLicense     string          `json:"dataLicense,omitempty"` // 数据授权说明，如“非交易所授权数据”
}

// MarketDay 是 market.calendar 的一天（交易所当地日期）。
type MarketDay struct {
	Date       string `json:"date"`
	Open       bool   `json:"open"`
	EarlyClose string `json:"earlyClose,omitempty"` // 提前收盘时间 HH:MM
	Note       string `json:"note,omitempty"`
}

// 证券类型。
const (
	SecurityStock = "stock"
	SecurityETF   = "etf"
	SecurityIndex = "index"
	SecurityADR   = "adr"
	SecurityFund  = "fund"
	SecurityOther = "other"
)

// Security 是 securities.list / securities.search 的一条。
type Security struct {
	Symbol   string `json:"symbol"`
	Exchange string `json:"exchange,omitempty"`
	NameCn   string `json:"nameCn,omitempty"`
	NameEn   string `json:"nameEn,omitempty"`
	Type     string `json:"type"`
	Currency string `json:"currency,omitempty"`
	Lot      int    `json:"lot,omitempty"`
	Delisted bool   `json:"delisted,omitempty"`
}

// Quote 是 quotes.snapshot 的一条报价。TS 为成交（或交易所）时间，Unix 毫秒。
type Quote struct {
	Symbol    string  `json:"symbol"`
	Price     float64 `json:"price"`
	PrevClose float64 `json:"prevClose,omitempty"`
	Open      float64 `json:"open,omitempty"`
	High      float64 `json:"high,omitempty"`
	Low       float64 `json:"low,omitempty"`
	Volume    float64 `json:"volume,omitempty"`
	Amount    float64 `json:"amount,omitempty"`
	TS        int64   `json:"ts"`
	Delayed   bool    `json:"delayed"`
	DelaySec  int     `json:"delaySec,omitempty"`
	Session   string  `json:"session,omitempty"` // pre | regular | post | closed
	Source    string  `json:"source,omitempty"`  // 插件内部的上游名，如 yahoo / tencent
}

// QuoteSnapshot 是 quotes.snapshot 的返回。PollHintSec 是插件建议的轮询间隔（秒）。
type QuoteSnapshot struct {
	AsOf        int64   `json:"asOf"`
	PollHintSec int     `json:"pollHintSec,omitempty"`
	Items       []Quote `json:"items"`
}

// MarketDailyBar 是 bars.daily 的一根日线，Date 为交易所当地日期。
type MarketDailyBar struct {
	Date   string  `json:"date"`
	Open   float64 `json:"o"`
	High   float64 `json:"h"`
	Low    float64 `json:"l"`
	Close  float64 `json:"c"`
	Volume float64 `json:"v"`
	Amount float64 `json:"amount,omitempty"`
}

// IntradayBar 是 bars.intraday 的一根分钟 K，T 为该根 K 线开始时间（Unix 毫秒）。
type IntradayBar struct {
	T      int64   `json:"t"`
	Open   float64 `json:"o"`
	High   float64 `json:"h"`
	Low    float64 `json:"l"`
	Close  float64 `json:"c"`
	Volume float64 `json:"v"`
	Amount float64 `json:"amount,omitempty"`
}

// CorporateAction 是 corporate.actions 的一条：拆股（Split，新股数/旧股数，如 4 表示 1 拆 4）或现金分红（每股）。
type CorporateAction struct {
	ExDate  string  `json:"exDate"`
	Split   float64 `json:"split,omitempty"`
	CashDiv float64 `json:"cashDiv,omitempty"`
}

// MarketFundamental 是 fundamentals.snapshot 的一条；缺失的字段为 null。
type MarketFundamental struct {
	Symbol        string   `json:"symbol"`
	MarketCap     *float64 `json:"marketCap"`
	PeTTM         *float64 `json:"peTtm"`
	PB            *float64 `json:"pb"`
	DividendYield *float64 `json:"dividendYield"`
	AsOf          string   `json:"asOf,omitempty"`
}

type MarketFactory func(env Env) (MarketSource, error)

var (
	marketMu  sync.RWMutex
	marketReg = map[string]MarketFactory{}
)

func UpsertMarket(name string, f MarketFactory) {
	marketMu.Lock()
	defer marketMu.Unlock()
	marketReg[name] = f
}

func UnregisterMarket(name string) {
	marketMu.Lock()
	defer marketMu.Unlock()
	delete(marketReg, name)
}

// RegisteredMarkets 返回已挂载的 market_source 名称（排序后）。
func RegisteredMarkets() []string {
	marketMu.RLock()
	defer marketMu.RUnlock()
	out := make([]string, 0, len(marketReg))
	for k := range marketReg {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// BuildMarket 按名称构造 market_source。
func BuildMarket(name string, env Env) (MarketSource, error) {
	marketMu.RLock()
	f, ok := marketReg[name]
	marketMu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("datasource: unknown market source %q", name)
	}
	return f(env)
}

// MaxSecurityPages 是 ListAllSecurities 最多翻的页数。
const MaxSecurityPages = 50

// ListAllSecurities 翻完 securities.list 的全部分页：最多 MaxSecurityPages 页，游标重复或为空即停止。
func ListAllSecurities(ctx context.Context, src MarketSource, market string) ([]Security, error) {
	var out []Security
	seen := map[string]bool{}
	cursor := ""
	for range MaxSecurityPages {
		items, next, err := src.ListSecurities(ctx, market, cursor)
		if err != nil {
			return nil, err
		}
		out = append(out, items...)
		if next == "" || seen[next] {
			return out, nil
		}
		seen[next] = true
		cursor = next
	}
	return out, fmt.Errorf("%s 的证券清单超过 %d 页，已截断", market, MaxSecurityPages)
}

// BatchLimiter 是 market_source 可选实现的接口：一次批量请求（quotes.snapshot、fundamentals.snapshot）最多几只。
// 外部插件按清单的 maxBatch 实现；没实现时调用方按 DefaultMarketBatch 分批。
type BatchLimiter interface {
	MaxBatch() int
}

// DefaultMarketBatch 是没有声明 maxBatch 时的分批大小（与插件清单的默认值同量级、偏保守）。
const DefaultMarketBatch = 20

// MarketBatch 返回 src 一次批量请求的上限（至少 1）。
func MarketBatch(src MarketSource) int {
	if b, ok := src.(BatchLimiter); ok && b.MaxBatch() > 0 {
		return b.MaxBatch()
	}
	return DefaultMarketBatch
}

// MarketSourceFor 返回已挂载、声明提供 market（如 US，大小写不敏感）的第一个 market_source（按名称排序，结果稳定）。
// 只读清单与协商结果，不调用任何数据方法；没有时 ok 为 false。
func MarketSourceFor(market string, env Env) (src MarketSource, name string, ok bool) {
	for _, n := range RegisteredMarkets() {
		s, err := BuildMarket(n, env)
		if err != nil || s == nil || IsDisabled(s) {
			continue
		}
		if providesMarket(s, market) {
			return s, n, true
		}
	}
	return nil, "", false
}

func providesMarket(s MarketSource, market string) bool {
	for _, mk := range s.Markets() {
		if strings.EqualFold(mk, market) {
			return true
		}
	}
	return false
}

// Disabler 由可以在 Web 上停用的数据源（外部插件的适配器）实现。停用的插件仍挂在注册表里（重新启用不必重装），
// 但它的每次调用都会失败；宿主按“没有在运行”处理：按市场或数据集找提供方时跳过它，入口随之隐藏。
type Disabler interface {
	Disabled() bool
}

// IsDisabled 判断数据源是否已在 Web 上停用；没实现 Disabler 的内置数据源总是启用的。
func IsDisabled(src any) bool {
	d, ok := src.(Disabler)
	return ok && d.Disabled()
}

// 某个市场的 market_source 状态（MarketSourceState 的返回值）。
const (
	MarketSourceReady    = "ready"    // 有启用的插件提供这个市场
	MarketSourceDisabled = "disabled" // 装了提供这个市场的插件，但都已停用
	MarketSourceMissing  = "missing"  // 没有任何插件声明提供这个市场
)

// MarketSourceState 返回某个市场的数据源状态和插件名：有启用的就是 ready（与 MarketSourceFor 选中的同一个）；
// 只有停用的是 disabled（名称取第一个停用的）；都没有是 missing（名称为空）。
func MarketSourceState(market string, env Env) (name, state string) {
	disabled := ""
	for _, n := range RegisteredMarkets() {
		s, err := BuildMarket(n, env)
		if err != nil || s == nil || !providesMarket(s, market) {
			continue
		}
		if !IsDisabled(s) {
			return n, MarketSourceReady
		}
		if disabled == "" {
			disabled = n
		}
	}
	if disabled != "" {
		return disabled, MarketSourceDisabled
	}
	return "", MarketSourceMissing
}
