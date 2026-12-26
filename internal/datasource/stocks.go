package datasource

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync"
)

// 证券类别。
const (
	KindStock = "stock" // 沪深 A 股
	KindFund  = "fund"  // 场内基金（ETF、LOF 等）
)

// ErrNotSupported 表示数据源不支持该操作（如腾讯不提供证券清单），调用方应换用其他来源。
var ErrNotSupported = errors.New("数据源不支持该操作")

// Stock 是一只证券（含已退市）。名称沿用 Stock，Kind 区分股票与场内基金。
type Stock struct {
	Code     string `json:"code"`
	Kind     string `json:"kind"`
	Delisted bool   `json:"delisted"`
}

// StockBar 是个股的一根日 K。Close 为不复权收盘价；Mult 为当日除权乘数（除权日前一日收盘 ÷ 除权参考价，
// 无除权为 1），用于链式计算后复权价：hfq_t = hfq_{t-1} × Close_t × Mult_t / Close_{t-1}。
// 只包含有成交的交易日（停牌日不出现）。
type StockBar struct {
	Date  string  `json:"date"`
	Close float64 `json:"close"`
	Mult  float64 `json:"mult"`
}

// StockSource 是个股 / 场内基金日线数据插件。数据同步进本地库后长期保存。
type StockSource interface {
	Name() string
	// ListStocks 返回全部 A 股与场内基金代码，含已退市（避免幸存者偏差）。不支持时返回 ErrNotSupported。
	ListStocks(ctx context.Context) ([]Stock, error)
	// Bars 返回 [from, to]（YYYY-MM-DD，空为不限）内已定稿的日 K，按日期升序。
	Bars(ctx context.Context, code, from, to string) ([]StockBar, error)
}

type StockBarRequest struct {
	Code string `json:"code"`
	From string `json:"from"`
}

// StockBatchSource is an optional, bounded batch API for recently updated symbols.
// A missing key means that symbol must be retried through the ordinary source chain.
type StockBatchSource interface {
	BarsBatch(ctx context.Context, requests []StockBarRequest, to string) (map[string][]StockBar, error)
}

// StockFactory 构造一个个股数据插件。
type StockFactory func(env Env) (StockSource, error)

var (
	stockMu  sync.RWMutex
	stockReg = map[string]StockFactory{}
	// stockBuiltin 只记 init() 里登记的内置源；外部插件走 UpsertStock。
	stockBuiltin = map[string]bool{}
)

// RegisterStock 由个股插件在 init() 中调用。
func RegisterStock(name string, f StockFactory) {
	stockMu.Lock()
	defer stockMu.Unlock()
	if _, dup := stockReg[name]; dup {
		panic("datasource: duplicate stock plugin " + name)
	}
	stockReg[name], stockBuiltin[name] = f, true
}

// BuiltinStock 判断个股数据源是不是程序自带的。自带的几个都没有北交所的历史日线。
func BuiltinStock(name string) bool {
	stockMu.RLock()
	defer stockMu.RUnlock()
	return stockBuiltin[name]
}

// UpsertStock 动态登记或更新个股数据源插件。
func UpsertStock(name string, f StockFactory) {
	stockMu.Lock()
	defer stockMu.Unlock()
	stockReg[name] = f
	delete(stockBuiltin, name)
}

// UnregisterStock 动态卸载个股数据源插件。
func UnregisterStock(name string) {
	stockMu.Lock()
	defer stockMu.Unlock()
	delete(stockReg, name)
}

// RegisteredStocks 返回全部已登记个股数据源名称。
func RegisteredStocks() []string {
	stockMu.RLock()
	defer stockMu.RUnlock()
	out := make([]string, 0, len(stockReg))
	for k := range stockReg {
		out = append(out, k)
	}
	return out
}

// BuildStock 按名称构造个股插件。
func BuildStock(name string, env Env) (StockSource, error) {
	stockMu.RLock()
	f, ok := stockReg[name]
	stockMu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("datasource: unknown stock plugin %q", name)
	}
	return f(env)
}

// SixDigitCode 判断代码是否由六个 ASCII 数字组成。
func SixDigitCode(code string) bool {
	if len(code) != 6 {
		return false
	}
	for i := range len(code) {
		if code[i] < '0' || code[i] > '9' {
			return false
		}
	}
	return true
}

// ValidBarValue 用于收盘价与除权乘数，排除 NaN 和无穷值。
func ValidBarValue(v float64) bool { return v > 0 && !math.IsInf(v, 1) }

// KindOf 按代码判断证券类别；既不是 A 股也不是场内基金时返回 ""。
func KindOf(code string) string {
	switch {
	case IsAShare(code):
		return KindStock
	case IsExchangeFund(code):
		return KindFund
	}
	return ""
}

// TradingKind 供回测和模拟盘识别交易标的，也接受本地存有日线的北交所股票。
func TradingKind(code string) string {
	if IsBeijingShare(code) {
		return KindStock
	}
	return KindOf(code)
}

// IsExchangeFund 判断是否为沪深场内基金代码（深市 15/16/18 开头，沪市 50/51/52/53/55/56/58 开头）。
func IsExchangeFund(code string) bool {
	if !SixDigitCode(code) {
		return false
	}
	switch code[:2] {
	case "15", "16", "18", "50", "51", "52", "53", "55", "56", "58":
		return true
	}
	return false
}

// MarketPrefix 返回沪深代码的交易所前缀（sh / sz），无法判断时返回 ""。
func MarketPrefix(code string) string {
	if len(code) != 6 {
		return ""
	}
	switch code[0] {
	case '5', '6':
		return "sh"
	case '0', '1', '2', '3':
		return "sz"
	}
	return ""
}

// IsAShare 判断是否为沪深 A 股代码（排除基金、B 股、北交所）。
func IsAShare(code string) bool {
	if !SixDigitCode(code) {
		return false
	}
	switch code[:3] {
	case "000", "001", "002", "003", "300", "301", "302", "600", "601", "603", "605", "688", "689":
		return true
	}
	return false
}

// IsChiNext 判断是否为创业板代码。302 是创业板公司重组更名后换用的号段（2025 年 300114 中航电测 → 302132 中航成飞）。
func IsChiNext(code string) bool {
	return len(code) == 6 && (code[:3] == "300" || code[:3] == "301" || code[:3] == "302")
}

// 上市板块（选股按板块筛选用）。
const (
	BoardMain    = "main"    // 沪深主板
	BoardChiNext = "chinext" // 创业板
	BoardStar    = "star"    // 科创板
	BoardBSE     = "bse"     // 北交所
)

// ListingBoard 按代码号段返回股票的上市板块；不是 A 股股票代码时返回空。
func ListingBoard(code string) string {
	switch {
	case IsBeijingShare(code):
		return BoardBSE
	case !IsAShare(code):
		return ""
	case IsChiNext(code):
		return BoardChiNext
	case code[:3] == "688" || code[:3] == "689":
		return BoardStar
	}
	return BoardMain
}

// IsBeijingShare 识别北交所现行 920 号段和仍见于历史行情的旧号段。
func IsBeijingShare(code string) bool {
	if len(code) != 6 {
		return false
	}
	for _, c := range code {
		if c < '0' || c > '9' {
			return false
		}
	}
	switch code[:2] {
	case "43", "83", "87", "88":
		return true
	}
	return code[:3] == "920"
}
