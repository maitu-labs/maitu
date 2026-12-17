package market

import (
	"fmt"
	"strings"

	ds "market-thermometer/internal/datasource"
)

// 宿主市场规则（Meta）与插件协议 market.meta（ds.MarketMeta）的映射。
//
// 口径只有一份：交易规则（时区、时段、币种、一手、涨跌停、当天能否卖出、配色惯例）一律以宿主的 Meta 为准，
// 页面、风险地图、轮询窗口都读 Meta；插件的 market.meta 只用来
//   - 取“数据授权说明”（DataLicense，例如“非交易所授权数据”）这类宿主自己不知道的展示信息；
//   - 与宿主规则逐项核对，发现插件口径不同时记日志、在插件状态里提示（不让插件改宿主规则）。
// 日历同理：Day 与 ds.MarketDay 是同一个类型（见 nyse.go）。

// Protocol 把宿主规则写成协议 market.meta 的形状（核对与展示共用）。
func (m *Meta) Protocol() ds.MarketMeta {
	out := ds.MarketMeta{
		Market: m.ID, Timezone: m.TZ, Currency: m.Currency, LotSize: m.LotSize,
		SameDayExit: m.SameDaySell, ColorConvention: string(m.Palette), LimitRule: "none",
	}
	for i, s := range m.Regular {
		name := "regular"
		if len(m.Regular) > 1 {
			name = fmt.Sprintf("regular%d", i+1)
		}
		out.Sessions = append(out.Sessions, ds.MarketSession{Name: name, Open: s.Open.String(), Close: s.Close.String()})
	}
	if m.Limit != LimitRuleNone {
		out.LimitRule = "percent"
	}
	if m.ID == USMeta.ID {
		below := 1.0
		out.PriceTicks = []ds.PriceTick{{Below: &below, Tick: 0.0001}, {Tick: 0.01}}
	}
	return out
}

// CheckPluginMeta 逐项核对插件给的 market.meta 与宿主规则，返回白话的差异（没有差异返回 nil）。
// 只核对会影响页面口径的字段：时区、币种、常规时段、一手股数、有没有涨跌停、当天能否卖出。
// 插件可以多给盘前盘后时段（name 为 pre / post），不算差异。
func CheckPluginMeta(m *Meta, p ds.MarketMeta) []string {
	var diffs []string
	if !strings.EqualFold(p.Market, m.ID) {
		diffs = append(diffs, fmt.Sprintf("市场 %q 与 %s 不一致", p.Market, m.ID))
	}
	if p.Timezone != m.TZ {
		diffs = append(diffs, fmt.Sprintf("时区 %s，宿主按 %s", p.Timezone, m.TZ))
	}
	if !strings.EqualFold(p.Currency, m.Currency) {
		diffs = append(diffs, fmt.Sprintf("币种 %s，宿主按 %s", p.Currency, m.Currency))
	}
	var regular []string
	for _, s := range p.Sessions {
		if s.Name == "pre" || s.Name == "post" {
			continue
		}
		regular = append(regular, s.Open+"–"+s.Close)
	}
	var want []string
	for _, s := range m.Regular {
		want = append(want, s.Open.String()+"–"+s.Close.String())
	}
	if strings.Join(regular, ",") != strings.Join(want, ",") {
		diffs = append(diffs, fmt.Sprintf("常规时段 %s，宿主按 %s", strings.Join(regular, "、"), strings.Join(want, "、")))
	}
	if p.LotSize != m.LotSize {
		diffs = append(diffs, fmt.Sprintf("一手 %d 股，宿主按 %d 股", p.LotSize, m.LotSize))
	}
	if (p.LimitRule != "none") != m.HasPriceLimit() {
		diffs = append(diffs, fmt.Sprintf("涨跌停规则 %s 与宿主不一致", p.LimitRule))
	}
	if p.SameDayExit != m.SameDaySell {
		diffs = append(diffs, "当天买入能否当天卖出与宿主不一致")
	}
	return diffs
}
