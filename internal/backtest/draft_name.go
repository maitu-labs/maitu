package backtest

import (
	"fmt"
	"strconv"
	"strings"

	ds "market-thermometer/internal/datasource"
)

// v6.1 P2-2：草稿的默认名称是“标的 + 主要条件”的短写法（“沪深300 站上120日线”“红利ETF 温度低于30”），
// 不超过 DraftNameMax 个字；整句白话在 summary 里，名称只给卡片标题用。由服务端生成，页面只读。

// DraftNameMax 是默认名称的字数上限。
const DraftNameMax = 14

// draftShortTarget 是名称里的标的：去掉 ETF 后面的基金公司（“沪深300ETF华泰柏瑞”→“沪深300ETF”），没有名称用代码。
func draftShortTarget(name, code string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		if def, ok := ds.LookupStrategyIndex(strings.TrimSpace(code)); ok {
			name = def.Name
		} else {
			name = strings.TrimSpace(code)
		}
	}
	if i := strings.Index(strings.ToUpper(name), "ETF"); i > 0 {
		name = name[:i+len("ETF")]
	}
	if name == "" {
		return "沪深300"
	}
	return name
}

// draftShortRule 是一条买入规则的短写（不带空格，越短越好）。
func draftShortRule(r CustomRule) string {
	r = RuleWithEngineDefaults(r)
	num := func(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }
	lowHigh := map[string]string{"gt": "高于", "gte": "高于", "lt": "低于", "lte": "低于", "cross_up": "上穿", "cross_down": "下穿"}[r.Op]
	switch r.Type {
	case "price_ma":
		word := map[string]string{"gt": "站上", "gte": "站上", "lt": "跌破", "lte": "跌破", "cross_up": "上穿", "cross_down": "下穿"}[r.Op]
		return fmt.Sprintf("%s%d日线", word, r.Param1)
	case "ma_cross":
		word := map[string]string{"cross_up": "金叉", "cross_down": "死叉", "gt": "多头", "gte": "多头", "lt": "空头", "lte": "空头"}[r.Op]
		return fmt.Sprintf("%d/%d日线%s", r.Param1, r.Param2, word)
	case "thermo":
		return "温度" + lowHigh + num(r.Value)
	case "valuation":
		return "估值" + lowHigh + num(r.Value)
	case "rsi":
		return fmt.Sprintf("RSI%d%s%s", r.Param1, lowHigh, num(r.Value))
	case "macd":
		return "MACD" + map[string]string{"cross_up": "金叉", "cross_down": "死叉"}[r.Op]
	case "pe", "pb":
		return strings.ToUpper(r.Type) + lowHigh + num(r.Value)
	}
	label := map[string]string{"boll": "布林", "roc": "涨幅", "bias": "乖离", "kdj": "KDJ", "drawdown": "回撤", "breakout": "突破",
		"vol_ratio": "量比", "atr_pct": "波动", "roe": "ROE", "div_yield": "股息率", "profit_yoy": "利润增速", "debt_ratio": "负债率"}[r.Type]
	if label == "" {
		return "择时"
	}
	if r.Type == "breakout" {
		return fmt.Sprintf("%d日%s", r.Param1, label)
	}
	return label + lowHigh + num(r.Value)
}

// draftJoin 拼“标的 条件”：spaced=true 时中间留空格；去掉空格时，标的末尾和条件开头都是数字的不拼（免得“中证50010/30”连在一起）。
func draftJoin(target, cond string, spaced bool) (string, bool) {
	t, c := []rune(target), []rune(cond)
	if len(t) == 0 || len(c) == 0 {
		return "", false
	}
	if spaced {
		return target + " " + cond, len(t)+1+len(c) <= DraftNameMax
	}
	digit := func(r rune) bool { return r >= '0' && r <= '9' }
	return target + cond, len(t)+len(c) <= DraftNameMax && !(digit(t[len(t)-1]) && digit(c[0]))
}

// draftFitName 依次试几种条件写法（越往后越短）：先都带空格试一遍，再都不带空格试一遍；都放不下时把标的截到 8 个字、
// 条件截短写“…”，保证不超过 DraftNameMax 个字。
func draftFitName(target string, conds ...string) string {
	for _, spaced := range []bool{true, false} {
		for _, c := range conds {
			if out, ok := draftJoin(target, c, spaced); ok {
				return out
			}
		}
	}
	t, c := []rune(target), []rune(conds[len(conds)-1])
	if len(t) > 8 {
		t = t[:8]
	}
	room := DraftNameMax - len(t) - 1
	if len(c) > room {
		c = append(c[:room-1], '…')
	}
	return string(t) + " " + string(c)
}

// draftBriefRule 是放不下时的更短写法（均线交叉不写周期）。
func draftBriefRule(r CustomRule) string {
	switch r.Type {
	case "rsi":
		return "RSI" + map[string]string{"gt": "高于", "gte": "高于", "lt": "低于", "lte": "低于", "cross_up": "上穿", "cross_down": "下穿"}[r.Op] + strconv.FormatFloat(r.Value, 'f', -1, 64)
	case "ma_cross":
		return "均线" + map[string]string{"cross_up": "金叉", "cross_down": "死叉", "gt": "多头", "gte": "多头", "lt": "空头", "lte": "空头"}[r.Op]
	}
	return draftShortRule(r)
}

// DraftCustomName 是条件择时草稿的默认名称：标的 + 第一条买入条件（有多条时加“等”），没有买入条件时写“择时”。
func DraftCustomName(s CustomSpec) string {
	target := draftShortTarget(s.Target.Name, s.Target.Code)
	if s.Plugin != "" {
		return draftFitName(target, "插件择时")
	}
	if len(s.BuyRules) == 0 {
		return draftFitName(target, "择时")
	}
	first := draftShortRule(s.BuyRules[0])
	conds := []string{first}
	if len(s.BuyRules) > 1 {
		conds = []string{first + "等", first}
	}
	return draftFitName(target, append(conds, draftBriefRule(s.BuyRules[0]))...)
}

// DraftRotationName 是轮动草稿的默认名称：“4只ETF月度轮动”；标的池只有一种名称前缀时带上它不划算，一律写只数。
func DraftRotationName(s RotationSpec, names map[string]string) string {
	kind := "ETF"
	for _, c := range s.Universe {
		if n := names[c]; n != "" && !strings.Contains(strings.ToUpper(n), "ETF") {
			kind = "标的"
			break
		}
	}
	freq := map[string]string{"monthly": "月度", "weekly": "周度"}[s.Frequency]
	if s.Frequency == "days" {
		freq = fmt.Sprintf("每%d日", max(1, s.Every))
	}
	out := fmt.Sprintf("%d只%s%s轮动", len(s.Universe), kind, freq)
	if r := []rune(out); len(r) > DraftNameMax {
		out = string(append(r[:DraftNameMax-1], '…'))
	}
	return out
}
