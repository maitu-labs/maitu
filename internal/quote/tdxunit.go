package quote

import (
	"math"
	"strings"
)

// 通达信协议里价格是整数：个股、指数以“分”为单位（÷100），场内基金（ETF、LOF、REIT、封闭式基金）以“厘”为单位（÷1000）。
// gotdx 各接口的换算口径不一（2026-12-21 盘中对照腾讯实测）：
//   - GetSecurityQuotes（批量报价、五档）一律 ÷100：场内基金全部放大 10 倍（510300 显示 40.76，实际 4.076）；
//   - GetMinuteTimeData / GetTransactionData（分时、逐笔）按代码前缀选单位，只认 51/56/58/15 开头为三位小数：
//     LOF（16、501）、REIT（508、180）、封闭式基金（50）等其余场内基金放大 10 倍（161725 逐笔 6.11，实际 0.611）；
//   - GetKLine（分钟 K、日 K）一律 ÷1000，所有品种都对，不用换算。
// 这里按证券的真实精度把前两类改回来。

// TDXFundCode 判断通达信市场 + 6 位代码是不是场内基金（报价精度 0.001 元）：沪市 5 开头，深市 15/16/18 开头。
func TDXFundCode(market uint8, code string) bool {
	if len(code) != 6 {
		return false
	}
	switch market {
	case MarketSH:
		return code[0] == '5'
	case MarketSZ:
		return strings.HasPrefix(code, "15") || strings.HasPrefix(code, "16") || strings.HasPrefix(code, "18")
	}
	return false
}

// tdxTrueUnit 返回这只证券在通达信协议里的真实价格单位（每元多少个整数单位）。指数一律按分。
func tdxTrueUnit(k Key) float64 {
	if k.Kind != KindIndex && TDXFundCode(k.Market(), k.Symbol()) {
		return 1000
	}
	return 100
}

// gotdxDetailUnit 复刻 gotdx 分时、逐笔解码按代码前缀选的单位（proto.baseUnit）。
func gotdxDetailUnit(code string) float64 {
	if len(code) < 2 {
		return 100
	}
	switch code[:2] {
	case "51", "56", "58", "15":
		return 1000
	}
	return 100
}

// rescale 把按 from 单位解出来的价格改按 to 单位：先还原成协议里的整数，再除以真实单位，避免浮点尾差（4.0760000001）。
func rescale(p, from, to float64) float64 {
	if p == 0 || from == to {
		return p
	}
	return math.Round(p*from) / to
}

// TDXQuotePrice 把 gotdx GetSecurityQuotes 解出的价格（一律 ÷100）换算成真实价格：场内基金再 ÷10。
// market、code 为通达信市场编号与 6 位代码；index 为 true 时（指数）不换算。
func TDXQuotePrice(market uint8, code string, index bool, p float64) float64 {
	if index || !TDXFundCode(market, code) {
		return p
	}
	return rescale(p, 100, 1000)
}

// quotePrice 是 TDXQuotePrice 的 Key 版本。
func (k Key) quotePrice(p float64) float64 {
	return rescale(p, 100, tdxTrueUnit(k))
}

// detailPrice 把 gotdx 分时、逐笔解出的价格换算成真实价格。
func (k Key) detailPrice(p float64) float64 {
	return rescale(p, gotdxDetailUnit(k.Symbol()), tdxTrueUnit(k))
}

// detailAvg 换算分时均价：gotdx 均价不是整数单位（÷unit×100），只按比例缩放、不取整。
func (k Key) detailAvg(p float64) float64 {
	from, to := gotdxDetailUnit(k.Symbol()), tdxTrueUnit(k)
	if p == 0 || from == to {
		return p
	}
	return p * from / to
}
