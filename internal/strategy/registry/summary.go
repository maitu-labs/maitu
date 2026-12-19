package registry

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"market-thermometer/internal/backtest"
	"market-thermometer/internal/engine"
)

// 白话 summary 全部由服务端从 spec 确定性生成，不用模型写（方案 D6、原则 19）。
// TODO(v6-W7)：W4a 在 internal/backtest/strategy_draft.go 导出了 SummarizeCustomSpec / SummarizeRotationSpec；
// 两边合入后由收尾包统一成一套（RuleSummary / RotationSummary 改为调用它们）。

func pct(x float64) string {
	return strconv.FormatFloat(math.Round(x*1000)/10, 'f', -1, 64) + "%"
}

func num(x float64) string { return strconv.FormatFloat(x, 'f', -1, 64) }

func targetLabel(t backtest.CustomTarget) string {
	name, code := strings.TrimSpace(t.Name), strings.TrimSpace(t.Code)
	switch {
	case t.Kind == "" || t.Kind == "index":
		if name == "" {
			return code
		}
		return name
	case name != "" && code != "" && name != code:
		return name + " " + code
	case code != "":
		return code
	}
	return name
}

func joinRules(rules []backtest.CustomRule, logic string) string {
	parts := make([]string, len(rules))
	for i, r := range rules {
		parts[i] = backtest.DescribeRule(r)
	}
	sep := " 且 "
	if logic == "or" {
		sep = " 或 "
	}
	return strings.Join(parts, sep)
}

// RuleSummary 是条件择时策略的一句白话（买卖条件复用回测引擎的 describeRule）。
func RuleSummary(s backtest.CustomSpec) string {
	target := targetLabel(s.Target)
	if s.Plugin != "" {
		return fmt.Sprintf("%s：由外部插件「%s」给出目标仓位", target, s.Plugin)
	}
	position := s.PositionPct
	if position <= 0 || position > 1 {
		position = 1
	}
	var parts []string
	buy := "满仓买入"
	switch {
	case s.BuyStepPct > 0 && s.BuyStepPct < position-1e-9:
		buy = fmt.Sprintf("每次买入 %s，最多 %s", pct(s.BuyStepPct), pct(position))
	case position < 1:
		buy = "买入至 " + pct(position)
	}
	if len(s.BuyRules) > 0 {
		parts = append(parts, fmt.Sprintf("%s：%s 时%s", target, joinRules(s.BuyRules, s.BuyLogic), buy))
	} else {
		parts = append(parts, target)
	}
	if len(s.SellRules) > 0 {
		sell := "清仓"
		if s.SellStepPct > 0 && s.SellStepPct < 1 {
			sell = "每次卖出 " + pct(s.SellStepPct)
		}
		parts = append(parts, fmt.Sprintf("%s 时%s", joinRules(s.SellRules, s.SellLogic), sell))
	}
	if s.AddDropPct > 0 {
		parts = append(parts, fmt.Sprintf("加仓须比上次买入价再跌 %s%%", num(s.AddDropPct)))
	}
	if s.CooldownDays > 0 {
		parts = append(parts, fmt.Sprintf("两次加减仓至少间隔 %d 个交易日", s.CooldownDays))
	}
	if s.StopLossPct > 0 {
		parts = append(parts, fmt.Sprintf("亏损 %s%% 止损", num(s.StopLossPct)))
	}
	if s.TakeProfitPct > 0 {
		parts = append(parts, fmt.Sprintf("盈利 %s%% 止盈", num(s.TakeProfitPct)))
	}
	if s.TrailingPct > 0 {
		parts = append(parts, fmt.Sprintf("从持仓最高点回落 %s%% 止盈", num(s.TrailingPct)))
	}
	return strings.Join(parts, "；")
}

func poolLabel(codes []string, names map[string]string) string {
	out := make([]string, len(codes))
	for i, code := range codes {
		if name := strings.TrimSpace(names[code]); name != "" && name != code {
			out[i] = name + " " + code
		} else {
			out[i] = code
		}
	}
	return strings.Join(out, "、")
}

// RotationSummary 是轮动策略的一句白话。names 是代码 → 名称（可为空，缺名称时只写代码）。
func RotationSummary(s backtest.RotationSpec, names map[string]string) string {
	freq := map[string]string{"weekly": "每周", "monthly": "每月"}[s.Frequency]
	if s.Frequency == "days" {
		freq = fmt.Sprintf("每 %d 个交易日", max(1, s.Every))
	}
	factor := map[string]string{"roc": "涨幅", "sharpe": "夏普比", "slope_r2": "趋势强度（斜率 × R²）"}[s.Factor]
	weight := map[string]string{"equal": "等权", "inverse_vol": "按波动率倒数加权"}[s.Weighting]
	text := fmt.Sprintf("在 %s 中%s按 %d 日%s选前 %d 名%s持有", poolLabel(s.Universe, names), freq, s.Lookback, factor, s.Top, weight)
	var guard string
	switch s.Filter {
	case "positive":
		guard = fmt.Sprintf("%d 日涨幅为负的不买", s.Lookback)
	case "ma":
		guard = fmt.Sprintf("低于 %d 日均线的不买", s.FilterMA)
	}
	if guard != "" {
		text += "；" + guard
		if s.SafeAsset != "" {
			text += "，空出的仓位转入 " + poolLabel([]string{s.SafeAsset}, names)
		}
	}
	return text
}

var mfFactorNames = map[string]string{
	"value": "价值", "pb": "低市净率", "quality": "质量", "dividend": "股息", "growth": "成长", "lowVol": "低波动", "momentum": "动量",
}

// MultiFactorSummary 是多因子方案的一句白话。
func MultiFactorSummary(s backtest.MultiFactorSpec) string {
	type kv struct {
		key string
		w   float64
	}
	var ws []kv
	total := 0.0
	for k, w := range s.Weights {
		if w > 0 {
			ws = append(ws, kv{k, w})
			total += w
		}
	}
	sort.Slice(ws, func(i, j int) bool {
		if ws[i].w != ws[j].w {
			return ws[i].w > ws[j].w
		}
		return ws[i].key < ws[j].key
	})
	factors := make([]string, len(ws))
	for i, f := range ws {
		name := mfFactorNames[f.key]
		if name == "" {
			name = f.key
		}
		factors[i] = name + " " + pct(f.w/total)
	}
	freq := map[string]string{"monthly": "每月", "biweekly": "每两周", "weekly": "每周"}[s.Rebalance]
	if freq == "" {
		freq = "每月"
	}
	weighting := "等权"
	if s.Weighting == "inv_vol" {
		weighting = "按波动率倒数加权"
	}
	topN := s.TopN
	if topN <= 0 {
		topN = 10
	}
	text := fmt.Sprintf("全市场按 %s 打分，%s调仓持有前 %d 只（%s）", strings.Join(factors, "、"), freq, topN, weighting)
	var extra []string
	if s.Screen != nil {
		extra = append(extra, "先按选股条件过滤")
	}
	if s.ExcludeST {
		extra = append(extra, "剔除 ST")
	}
	if s.MaxPerIndustry > 0 {
		extra = append(extra, fmt.Sprintf("单一行业最多 %d 只", s.MaxPerIndustry))
	}
	if s.MinAvgAmount > 0 {
		extra = append(extra, fmt.Sprintf("近 20 日日均成交额不低于 %s 万元", num(s.MinAvgAmount)))
	}
	if len(extra) > 0 {
		text += "；" + strings.Join(extra, "；")
	}
	return text
}

// ThermoSummary 是温度计策略（大盘择时）的一句白话，按持仓规则生成。
func ThermoSummary(p engine.Params) string {
	if p.Position.Rule == engine.PositionRuleValuation {
		return fmt.Sprintf("估值进入便宜档（估值分位 ≤ %s）满仓，进入昂贵档（≥ %s）空仓，合理档不动", num(p.CheapBelow), num(p.ExpensiveAbove))
	}
	pp := p.Position
	return fmt.Sprintf("按估值档定底仓 %s / %s / %s，出现底部信号加 %s，出现顶部信号减 %s",
		pct(pp.BaseCheap), pct(pp.BaseFair), pct(pp.BaseExpensive), pct(pp.Step), pct(pp.Step))
}

// Execution 是成交与成本口径的一句话，如“下一交易日收盘成交 · 单边万 5”。
func Execution(execLag int, costBps float64) string {
	when := "下一交易日收盘成交"
	if execLag == 0 {
		when = "信号当日收盘成交"
	}
	if costBps <= 0 {
		return when + " · 不计成本"
	}
	return when + " · 单边万 " + num(costBps)
}
