package datasource

import (
	"math"
	"strconv"
	"strings"
)

// v5 W5：加密现货交易对清单（币安 exchangeInfo、OKX instruments）与全市场 24h 行情（按成交额排序、24h 关键位）。
// 只读公共接口，不需要账户或 API Key；具体请求在 binance/symbols.go、okx/symbols.go。

// CryptoSymbolQuotes 是可以加入关注的计价币：和 okx.InstID 的拆分规则一致（USDT、USDC、USD、BTC、ETH），
// 其他计价（EUR、TRY、BNB…）在两家交易所之间拆不准，同步链路取不到，所以清单里不列。
var CryptoSymbolQuotes = []string{"USDT", "USDC", "USD", "BTC", "ETH"}

// CryptoSymbol 是交易所现货交易对清单的一行。Symbol 用统一写法（BTCUSDT）。
type CryptoSymbol struct {
	Symbol string `json:"symbol"`
	Base   string `json:"base"`
	Quote  string `json:"quote"`
}

// CryptoTicker24h 是交易所给出的滚动 24 小时行情（按统一写法的交易对索引）。缺失的字段为 nil，不用 0 冒充。
type CryptoTicker24h struct {
	Last        *float64 `json:"last"`
	Open        *float64 `json:"open24h"`
	High        *float64 `json:"high24h"`
	Low         *float64 `json:"low24h"`
	QuoteVolume *float64 `json:"quoteVolume24h"` // 计价币成交额（如 USDT）
}

// SplitCryptoSymbol 按 CryptoSymbolQuotes 把统一写法拆成基础币与计价币（BTCUSDT → BTC、USDT）；拆不出时 ok=false。
// 规则与 okx.InstID 相同：按 USDT、USDC、USD、BTC、ETH 的顺序取第一个匹配的后缀。
func SplitCryptoSymbol(symbol string) (base, quote string, ok bool) {
	for _, q := range CryptoSymbolQuotes {
		if strings.HasSuffix(symbol, q) && len(symbol) > len(q) {
			return symbol[:len(symbol)-len(q)], q, true
		}
	}
	return "", "", false
}

// SyncableCryptoSymbol 判断交易所给出的基础币 / 计价币能不能进同步链路：
// 计价币在支持列表里，且统一写法拆回来与原值一致（例如基础币以 USD 结尾、计价为 T 这类拆不回的不收）。
func SyncableCryptoSymbol(base, quote string) (CryptoSymbol, bool) {
	base, quote = strings.ToUpper(strings.TrimSpace(base)), strings.ToUpper(strings.TrimSpace(quote))
	if base == "" || quote == "" {
		return CryptoSymbol{}, false
	}
	for _, r := range base + quote {
		if (r < 'A' || r > 'Z') && (r < '0' || r > '9') {
			return CryptoSymbol{}, false
		}
	}
	symbol := base + quote
	b, q, ok := SplitCryptoSymbol(symbol)
	if !ok || b != base || q != quote {
		return CryptoSymbol{}, false
	}
	return CryptoSymbol{Symbol: symbol, Base: base, Quote: quote}, true
}

// OptionalPositive 把交易所返回的数字字符串解析成正数指针；空串、非数、非有限或不大于 0 时返回 nil（缺失，不用 0 冒充）。
func OptionalPositive(raw string) *float64 {
	v, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
		return nil
	}
	return &v
}
