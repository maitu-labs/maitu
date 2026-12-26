package registry

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"market-thermometer/internal/backtest"
	"market-thermometer/internal/engine"
	"market-thermometer/internal/screen"
)

// 白话 summary 全部由服务端从 spec 确定性生成，不用模型写（方案 D6、原则 19）。
// v6-W7：条件择时和轮动的白话只有一份，在 internal/backtest/strategy_draft.go（一句话建策略和策略库共用），这里直接调它；
// 前端只读服务端给的 summary，不自己拼。

func pct(x float64) string {
	return strconv.FormatFloat(math.Round(x*1000)/10, 'f', -1, 64) + "%"
}

func num(x float64) string { return strconv.FormatFloat(x, 'f', -1, 64) }

// RuleSummary 是条件择时策略的一句白话（与一句话建策略返回的 summary 同一个函数）。
func RuleSummary(s backtest.CustomSpec) string {
	return backtest.SummarizeCustomSpec(s)
}

// RotationSummary 是轮动策略的一句白话。names 是代码 → 名称（可为空，缺名称时只写代码）。
func RotationSummary(s backtest.RotationSpec, names map[string]string) string {
	return backtest.SummarizeRotationSpec(s, names)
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
	if p, ok := screen.FindPreset(s.PresetID); ok {
		return fmt.Sprintf("按「%s」原排序，%s调仓持有前 %d 只（%s）", p.Label, freq, topN, weighting)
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
