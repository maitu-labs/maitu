package backtest

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"market-thermometer/internal/perf"
)

// 加密标的（kind=crypto）复用自定义策略的技术面规则引擎：只读本地 DuckDB crypto_bar 的 1d K 线（UTC 日界），
// 小数份额成交（无整手、无涨跌停、无印花税与 T+1），年化按 365 天。
// A 股专属规则（大盘温度、估值分位、PE/PB、财报与股息）没有对应数据，校验时直接报错，不静默返回误导结果。
// 永续（market=perp）回测按 K 线价格计算，不含资金费率收支，结果页需提示。

var cryptoSymbolPattern = regexp.MustCompile(`^[A-Z0-9]{5,20}$`)

// CryptoVenues 是加密回测支持的交易所。
var CryptoVenues = []string{"okx", "binance"}

// cryptoOnlyAShareRules 是加密标的不可用的规则类型。
var cryptoOnlyAShareRules = map[string]string{
	"thermo": "大盘温度", "valuation": "大盘估值分位", "pe": "PE", "pb": "PB",
	"roe": "净资产收益率", "div_yield": "滚动股息率", "profit_yoy": "净利润同比", "debt_ratio": "资产负债率",
}

func validateCryptoTarget(s *CustomSpec) error {
	t := &s.Target
	t.Code = strings.NewReplacer("-", "", "/", "", "_", "").Replace(strings.ToUpper(strings.TrimSpace(t.Code)))
	if !cryptoSymbolPattern.MatchString(t.Code) {
		return fmt.Errorf("加密交易对格式应为 BTCUSDT")
	}
	t.Market = strings.ToLower(strings.TrimSpace(t.Market))
	if t.Market == "" {
		t.Market = "spot"
	}
	if t.Market != "spot" && t.Market != "perp" {
		return fmt.Errorf("加密市场须为现货 spot 或永续 perp")
	}
	t.Venue = strings.ToLower(strings.TrimSpace(t.Venue))
	if t.Venue != "" && !slices.Contains(CryptoVenues, t.Venue) {
		return fmt.Errorf("加密交易所须为 okx 或 binance")
	}
	if s.Benchmark != "" {
		return fmt.Errorf("加密标的暂不支持 A 股指数基准，默认以标的自身买入持有为基准")
	}
	if s.Plugin != "" {
		return fmt.Errorf("加密标的暂不支持外部策略插件")
	}
	for _, rules := range [][]CustomRule{s.BuyRules, s.SellRules} {
		for _, r := range rules {
			if name, ok := cryptoOnlyAShareRules[r.Type]; ok {
				return fmt.Errorf("「%s」条件依赖 A 股数据，不适用于加密标的", name)
			}
		}
	}
	if s.From == "" {
		s.From = "2020-01-01"
	}
	return nil
}

// IsCrypto 表示回测标的为加密交易对。
func (t CustomTarget) IsCrypto() bool { return t.Kind == "crypto" }

// Periods 返回年化周期：加密 7×24 交易按 365 天，其余按 A 股 242 个交易日。
func (s CustomSpec) Periods() int {
	if s.Target.IsCrypto() {
		return perf.CryptoPeriods
	}
	return perf.CNPeriods
}
