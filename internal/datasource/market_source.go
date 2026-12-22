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
	// v8-G0：财报日、一致预期、个股资讯、季度财务（能力 events / estimates / news / financials）。
	// 只扩不改，协议版本仍是 2：老插件没声明这些能力时返回 ErrNotSupported，宿主不调用。
	Events(ctx context.Context, market string, symbols []string) (MarketEvents, error)
	Estimates(ctx context.Context, market string, symbols []string) (MarketEstimates, error)
	News(ctx context.Context, market, symbol string, limit int) (MarketNews, error)
	Financials(ctx context.Context, market, symbol string, limit int) ([]MarketFinancial, error)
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
	// v8-G0
	MarketCapEvents     = "events"     // events.upcoming
	MarketCapEstimates  = "estimates"  // estimates.snapshot
	MarketCapNews       = "news"       // news.list
	MarketCapFinancials = "financials" // financials.quarterly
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

// ---- v8-G0：财报日、一致预期、个股资讯、季度财务 ----

// MarketFetchFailure 是批量方法里“取失败”的一只：白话原因和失败时间（RFC3339 UTC，空表示插件没给）。
type MarketFetchFailure struct {
	Symbol string `json:"symbol"`
	Reason string `json:"reason"`
	At     string `json:"at,omitempty"`
}

// MarketBatchStatus 是批量方法（events.upcoming、estimates.snapshot）的三个代码列表。
// 请求里的每个代码恰好落在 items、None、Pending、Failed 四者之一（宿主校验后保证）：
//   - None：查过了，本来就没有（ETF、指数）→ 页面整块不出现；
//   - Pending：插件还没取到、已排进后台 → 沿用上次的数据，稍后再调；
//   - Failed：取失败 → 写一行原因和失败时间，不能当作“没有”。
type MarketBatchStatus struct {
	None    []string             `json:"none,omitempty"`
	Pending []string             `json:"pending,omitempty"`
	Failed  []MarketFetchFailure `json:"failed,omitempty"`
}

// 事件类型与财报时点。
const (
	MarketEventEarnings = "earnings"
	EarningsBeforeOpen  = "bmo" // 盘前
	EarningsAfterClose  = "amc" // 盘后
)

// MarketEvent 是 events.upcoming 的一条。Date / DateEnd 是交易所当地日期（美股为美东日期），不要换算成北京日期。
type MarketEvent struct {
	Symbol    string `json:"symbol"`
	Type      string `json:"type"`              // earnings
	Date      string `json:"date"`              // YYYY-MM-DD
	DateEnd   string `json:"dateEnd,omitempty"` // 预估区间的结束日；不早于 Date
	Estimated *bool  `json:"estimated"`         // 日期是否为预估；nil 表示插件没说（不知道），按“日期待确认”处理，不能当作已确认
	Timing    string `json:"timing"`            // bmo | amc | ""（不知道）
	AsOf      string `json:"asOf,omitempty"`    // 插件从上游取到的时间，RFC3339 UTC
	Source    string `json:"source,omitempty"`
}

// MarketEvents 是 events.upcoming 的返回。同一代码可以有多条（不同日期）。
type MarketEvents struct {
	Items []MarketEvent `json:"items"`
	MarketBatchStatus
	// Dropped 是宿主校验时丢掉过条目的代码与原因（v8-G3：留痕用，不来自插件、不进 JSON）。整只都被丢的同时在 Failed 里。
	Dropped map[string]string `json:"-"`
}

// MarketRatings 是分析师评级分布（家数）。
type MarketRatings struct {
	StrongBuy  int `json:"strongBuy"`
	Buy        int `json:"buy"`
	Hold       int `json:"hold"`
	Sell       int `json:"sell"`
	StrongSell int `json:"strongSell"`
}

// MarketEstimate 是 estimates.snapshot 的一条：除 Symbol 外都可能缺（nil / 空串），缺的就是没有，不能当 0。
// 金额是金额本身（不是“亿”）：EPS、营收预期按 Currency，目标价按 TargetCurrency（两者可能不同，如 BABA 预期按 CNY、目标价按 USD）。
type MarketEstimate struct {
	Symbol          string         `json:"symbol"`
	Period          string         `json:"period,omitempty"` // 预期对应的财季结束日 YYYY-MM-DD
	EpsEstimate     *float64       `json:"epsEstimate"`
	RevenueEstimate *float64       `json:"revenueEstimate"`
	Currency        string         `json:"currency,omitempty"`
	Ratings         *MarketRatings `json:"ratings"`
	TargetMean      *float64       `json:"targetMean"`
	TargetHigh      *float64       `json:"targetHigh"`
	TargetLow       *float64       `json:"targetLow"`
	TargetCurrency  string         `json:"targetCurrency,omitempty"`
	AsOf            string         `json:"asOf,omitempty"` // RFC3339 UTC
	Source          string         `json:"source,omitempty"`
}

// MarketEstimates 是 estimates.snapshot 的返回，每只最多一条。
type MarketEstimates struct {
	Items []MarketEstimate `json:"items"`
	MarketBatchStatus
}

// MarketNewsItem 是 news.list 的一条：第三方文本，按不可信内容处理（宿主已清洗、截断，URL 只放行 http/https）。
type MarketNewsItem struct {
	ID          string   `json:"id"`
	Title       string   `json:"title"`
	URL         string   `json:"url,omitempty"`
	Source      string   `json:"source,omitempty"`
	PublishedAt int64    `json:"publishedAt"` // Unix 毫秒
	Lang        string   `json:"lang,omitempty"`
	Mentions    []string `json:"mentions,omitempty"` // 上游标注的提到的证券（标准化代码），宿主过滤时优先用它
}

// MarketNewsQuery 说明插件是拿什么去查的（腾讯按名称关键词匹配，不是按代码）。
type MarketNewsQuery struct {
	NameCn string `json:"nameCn,omitempty"`
	Symbol string `json:"symbol,omitempty"`
}

// MarketNews 是 news.list 的返回：上游原样交回，相关性过滤在宿主。按发布时间从新到旧。
type MarketNews struct {
	Items []MarketNewsItem `json:"items"`
	Query MarketNewsQuery  `json:"query"`
}

// 财务报告期类型。
const (
	PeriodQuarter = "Q"  // 单季
	PeriodFY      = "FY" // 全年
)

// MarketFinancial 是 financials.quarterly 的一行。金额是金额本身，按 Currency；同比、ROE、毛利率按百分数（12.5 表示 12.5%），单季 ROE 不年化。
type MarketFinancial struct {
	PeriodEnd    string   `json:"periodEnd"`  // YYYY-MM-DD
	PeriodType   string   `json:"periodType"` // Q | FY
	Revenue      *float64 `json:"revenue"`
	RevenueYoY   *float64 `json:"revenueYoY"`
	NetIncome    *float64 `json:"netIncome"`
	NetIncomeYoY *float64 `json:"netIncomeYoY"`
	EPS          *float64 `json:"eps"`
	ROE          *float64 `json:"roe"`
	GrossMargin  *float64 `json:"grossMargin"`
	Currency     string   `json:"currency,omitempty"`
	Source       string   `json:"source,omitempty"`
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

// BatchLimiter 是 market_source 可选实现的接口：一次批量请求（quotes.snapshot、fundamentals.snapshot、events.upcoming、estimates.snapshot）最多几只。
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

// MarketHasCapability 判断市场数据源是否提供某项能力（MarketCap*），不发起调用。外部插件按协商结果或清单判断
// （美股插件 0.1.1 没有 events、estimates）；没实现 HasCapability 的内置数据源算提供。
func MarketHasCapability(src MarketSource, capability string) bool {
	c, ok := src.(interface{ HasCapability(string) bool })
	return !ok || c.HasCapability(capability)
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
