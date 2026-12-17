package web

// 风险地图与交易计划（只做多；结构参照 GPT-6.3 Astra 的信号格式 agent/astra-signal.schema.json，MIT）：
//
//   - 价位与仓位全部由服务端算（readbar.BuildRisk）：入场 = 最近收盘，止损 = 入场 − 1.5×ATR，目标 1.5R / 3R，
//     仓位按设置页的账户规模与每笔风险% 计算、100 股一手向下取整；止损或目标超出下一交易日涨跌停价时提示。
//   - 结论只有可买 / 观望 / 放弃。五因子评分还没通过回测时最多给“观望”，并写明“评分尚未经回测验证，仅作描述”；
//     达标后才放开“可买”（readbarScoreStatus）。
//   - 规则版与 AI 版同一结构：结论 + 置信度，价位、缺的条件、理由（≤3）、顾虑（≤3）、失效条件、可能失败、下一步。
//     AI 只能在规则结论基础上降级（可买 → 观望 / 放弃），不能升级；越界整段作废、退回规则版（insight.Kind.Validate）。

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"
	"time"

	"market-thermometer/internal/ai/facts"
	"market-thermometer/internal/ai/insight"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/indicator/readbar"
	"market-thermometer/internal/store"
)

// 五因子评分的回测验证状态：pending（回测还没跑完）、failed（未达标，仅作描述）、passed（达标，可出“可买”）。
const (
	scoreStatusPending = "pending"
	scoreStatusFailed  = "failed"
	scoreStatusPassed  = "passed"
)

// readbarScoreStatus 是当前状态：2026-12-15 全历史回测未达标（样本外翻负、按月配对不如随机入场），
// 见 docs/ux-review/2026-12-15-astra-readbar.md。分数只作描述，结论不出“可买”。
const readbarScoreStatus = scoreStatusFailed

// readbarThreshold 是“分数上穿阈值”的阈值（与 readbar 默认一致）。
const readbarThreshold = 70

func scoreStatusText(status string) string {
	switch status {
	case scoreStatusPassed:
		return ""
	case scoreStatusFailed:
		return "评分未通过回测，仅作描述"
	default:
		return "评分尚未经回测验证，仅作描述"
	}
}

// 结论。
const (
	planLong = "LONG"
	planWait = "WAIT"
	planSkip = "SKIP"
)

var planLabels = map[string]string{planLong: "可买", planWait: "观望", planSkip: "放弃"}
var planRank = map[string]int{"放弃": 0, "观望": 1, "可买": 2}

// 卡住结论的原因（代码 → 白话，不含数字）。
var planBlockText = map[string]string{
	"no_data":           "本地日线不足，算不出 ATR 或评分",
	"high_vol":          "行情处于高波动，参考规格在高波动时不给设置",
	"trend_down":        "行情处于下降趋势，只做多时不逆势",
	"limit_up_board":    "最近一根是一字涨停，按收盘价买不进",
	"score_incomplete":  "五因子评分有缺项（暖机不足或缺开高低、成交量）",
	"below_threshold":   "五因子分数还没到阈值",
	"not_fresh_cross":   "分数已在阈值上方，但不是当天上穿",
	"structure_bearish": "摆动高点、低点同步降低，结构没有配合",
	"score_unverified":  "评分尚未经回测验证，仅作描述",
	"score_failed":      "评分未通过回测，仅作描述，不作为买入信号",
}

// planDecision 是规则结论（接口与事实包共用）。
type planDecision struct {
	Decision   string   `json:"decision"` // LONG | WAIT | SKIP
	Label      string   `json:"label"`    // 可买 | 观望 | 放弃
	Confidence int      `json:"confidence"`
	Blocks     []string `json:"blocks"`  // 卡住结论的原因代码，按重要性排序
	Missing    []string `json:"missing"` // 白话
}

// decidePlan 给出规则结论。置信度 = 五因子分数；评分不完整时最高 40，有因子低于 12 分或前方摆动高点挡在第一目标之前时最高 80。
func decidePlan(rb *stockReadbar, status string) planDecision {
	d := planDecision{Decision: planWait, Blocks: []string{}, Missing: []string{}}
	finish := func() planDecision {
		d.Label = planLabels[d.Decision]
		for _, b := range d.Blocks {
			d.Missing = append(d.Missing, planBlockText[b])
		}
		return d
	}
	if rb == nil || rb.Reading == nil {
		d.Blocks = append(d.Blocks, "no_data")
		return finish()
	}
	r := rb.Reading
	sc := r.Score
	conf := sc.Total
	if !sc.Complete {
		conf = min(conf, 40)
	}
	for _, f := range sc.Factors {
		if f.Score < 12 {
			conf = min(conf, 80)
		}
	}
	if blockedByLevel(rb) {
		conf = min(conf, 80)
	}
	d.Confidence = max(conf, 0)
	switch {
	case r.Regime == readbar.RegimeHighVol:
		d.Blocks = append(d.Blocks, "high_vol")
	case r.Regime == readbar.RegimeTrendDown:
		d.Blocks = append(d.Blocks, "trend_down")
	}
	if r.Candle.LimitUp && r.Candle.OneWord {
		d.Blocks = append(d.Blocks, "limit_up_board")
	}
	if len(d.Blocks) > 0 {
		d.Decision = planSkip
		return finish()
	}
	if status == scoreStatusFailed {
		// 评分没通过回测：分数上穿与否不再是买入条件，不写“还没到阈值 / 等上穿”这类像待触发信号的话。
		d.Blocks = append(d.Blocks, "score_failed")
		if rb.Risk == nil || r.Regime == "" {
			d.Blocks = append(d.Blocks, "no_data")
		}
		return finish()
	}
	switch {
	case rb.Risk == nil || r.Regime == "":
		d.Blocks = append(d.Blocks, "no_data")
	case !sc.Complete:
		d.Blocks = append(d.Blocks, "score_incomplete")
	case sc.Total < readbarThreshold:
		d.Blocks = append(d.Blocks, "below_threshold")
	case !r.Setup:
		d.Blocks = append(d.Blocks, "not_fresh_cross")
	}
	if r.Structure.Bias == readbar.Bearish {
		d.Blocks = append(d.Blocks, "structure_bearish")
	}
	if len(d.Blocks) == 0 {
		switch status {
		case scoreStatusPassed:
			d.Decision = planLong
		case scoreStatusFailed:
			d.Blocks = append(d.Blocks, "score_failed")
		default:
			d.Blocks = append(d.Blocks, "score_unverified")
		}
	}
	return finish()
}

// blockedByLevel：最近摆动高点在入场价与第一目标之间（前方有关键位挡路）。
func blockedByLevel(rb *stockReadbar) bool {
	if rb == nil || rb.Reading == nil || rb.Risk == nil || rb.Reading.Structure.SwingHigh == nil {
		return false
	}
	h := rb.Reading.Structure.SwingHigh.Price
	return h > rb.Risk.Entry && h < rb.Risk.Target1
}

// ---- 事实包 ----

const planPrefix = "交易计划｜"

const (
	plDecision  = "规则结论"
	plConf      = "置信度"
	plStatus    = "评分验证"
	plMissing   = "还缺的条件"
	plScore     = "五因子分数"
	plThreshold = "分数阈值"
	plFactorTag = "五因子｜"
	plEntry     = "参考入场价"
	plStop      = "止损价"
	plATRMult   = "止损距离（ATR 倍数）"
	plATR       = "ATR"
	plRisk      = "每股风险"
	plT1        = "第一目标"
	plT2        = "第二目标"
	plT1R       = "第一目标（风险倍数）"
	plT2R       = "第二目标（风险倍数）"
	plLimitUp   = "下一交易日涨停价"
	plLimitDown = "下一交易日跌停价"
	plBlocked   = "挡在第一目标之前的摆动高点"
)

// addPlanFacts 写入规则结论、五因子分数与风险地图价位（不写股数：仓位只在界面表格里展示）。
func addPlanFacts(p *facts.Pack, rb *stockReadbar, d planDecision, status string) {
	day := ""
	if rb != nil {
		day = rb.AsOf
	}
	src := "规则计算（readbar 五因子与风险地图）"
	p.AddText(planPrefix+plDecision, d.Label, day, src)
	p.Add(planPrefix+plConf, float64(d.Confidence), "分", day, "置信度 = 五因子分数；有缺项最高 40，有因子低于 12 分或前方摆动高点挡路最高 80")
	if t := scoreStatusText(status); t != "" {
		p.AddText(planPrefix+plStatus, t, day, "回测报告见 docs/ux-review")
	}
	if len(d.Missing) > 0 {
		p.AddText(planPrefix+plMissing, strings.Join(d.Missing, "；"), day, src)
	}
	if rb == nil || rb.Reading == nil {
		return
	}
	sc := rb.Reading.Score
	if len(sc.Factors) == 5 {
		p.Add(planPrefix+plScore, float64(sc.Total), "分", day, "五因子各 0–20 分：趋势、动量、力度、量能、大周期（周线）")
		p.Add(planPrefix+plThreshold, readbarThreshold, "分", day, src)
		for _, f := range sc.Factors {
			p.Add(planPrefix+plFactorTag+f.Name, float64(f.Score), "分", day, strings.Join(f.Reasons, "；"))
		}
	}
	m := rb.Risk
	if m == nil {
		return
	}
	price := func(label string, v float64) {
		if v > 0 {
			p.Add(planPrefix+label, round2(v), facts.UnitYuan, day, "风险地图（不复权价）")
		}
	}
	price(plEntry, m.Entry)
	price(plStop, m.Stop)
	p.Add(planPrefix+plATRMult, m.Settings.ATRMult, facts.UnitMultiple, day, "设置页可调")
	p.Add(planPrefix+plATR, round2(m.ATR), facts.UnitYuan, day, "14 日 ATR（Wilder 平滑）")
	price(plRisk, m.Risk)
	price(plT1, m.Target1)
	price(plT2, m.Target2)
	p.Add(planPrefix+plT1R, m.Settings.Target1R, facts.UnitMultiple, day, "设置页可调")
	p.Add(planPrefix+plT2R, m.Settings.Target2R, facts.UnitMultiple, day, "设置页可调")
	if m.LimitUp > 0 {
		price(plLimitUp, m.LimitUp)
		price(plLimitDown, m.LimitDown)
	}
	if blockedByLevel(rb) {
		h := rb.Reading.Structure.SwingHigh
		p.Add(planPrefix+plBlocked, round2(h.Price), facts.UnitYuan, h.Date, readbarSrc)
	}
}

// ---- 规则版文本 ----

// 计划要点的前缀（前端按它们拆成小节）。
var planSections = []string{"价位", "涨跌停", "缺的条件", "理由", "顾虑", "失效条件", "可能失败", "下一步"}

func yuan(f facts.Fact) string { return trimNum(f.Value) + " 元" + cite(f) }

// stockPlanRule 是交易计划的规则版：每个数字带 [F#]，结论不超过规则允许的范围。
func stockPlanRule(p *facts.Pack) string {
	pl := func(label string) (facts.Fact, bool) { return findFact(p, planPrefix+label) }
	kl := func(label string) (facts.Fact, bool) { return findFact(p, rbPrefixToday+label) }
	dec, ok := pl(plDecision)
	if !ok {
		return "结论：观望，数据不足，暂时给不出交易计划。"
	}
	conf, _ := pl(plConf)
	missing, hasMissing := pl(plMissing)
	head := "结论：" + dec.Text + "（置信度 " + facts.Count(conf.Value) + " 分" + cite(conf) + "）"
	if hasMissing {
		first, _, _ := strings.Cut(missing.Text, "；")
		head += "：" + first + cite(missing)
	}
	lines := []string{head + "。"}

	entry, okE := pl(plEntry)
	stop, okS := pl(plStop)
	t1, ok1 := pl(plT1)
	t2, ok2 := pl(plT2)
	if okE && okS && ok1 && ok2 {
		s := "- 价位：参考入场 " + yuan(entry) + "（最近收盘），止损 " + yuan(stop)
		if m, ok := pl(plATRMult); ok {
			s += "（入场减 " + trimNum(m.Value) + " 倍 ATR" + cite(m)
			if a, ok := pl(plATR); ok {
				s += "，ATR 为 " + yuan(a)
			}
			s += "）"
		}
		s += "，第一目标 " + yuan(t1) + "、第二目标 " + yuan(t2)
		r1, okR1 := pl(plT1R)
		r2, okR2 := pl(plT2R)
		if okR1 && okR2 {
			s += "（每股风险的 " + trimNum(r1.Value) + " 倍" + cite(r1) + "与 " + trimNum(r2.Value) + " 倍" + cite(r2) + "）"
		}
		lines = append(lines, s+"。")
		var warn []string
		if lo, ok := pl(plLimitDown); ok && stop.Value < lo.Value {
			warn = append(warn, "止损 "+yuan(stop)+"低于下一交易日跌停价 "+yuan(lo)+"，单日跌停封死时可能卖不出")
		}
		if up, ok := pl(plLimitUp); ok {
			switch {
			case t1.Value > up.Value:
				warn = append(warn, "第一目标 "+yuan(t1)+"已高于下一交易日涨停价 "+yuan(up)+"，一个交易日内到不了")
			case t2.Value > up.Value:
				warn = append(warn, "第二目标 "+yuan(t2)+"高于下一交易日涨停价 "+yuan(up)+"，一个交易日内到不了")
			}
		}
		if len(warn) > 0 {
			lines = append(lines, "- 涨跌停："+strings.Join(warn, "；")+"。")
		}
	}

	score, okSc := pl(plScore)
	thr, _ := pl(plThreshold)
	var weakest facts.Fact
	var factors []facts.Fact
	for _, f := range p.Facts {
		if strings.HasPrefix(f.Label, planPrefix+plFactorTag) {
			factors = append(factors, f)
			if weakest.ID == "" || f.Value < weakest.Value {
				weakest = f
			}
		}
	}
	fname := func(f facts.Fact) string { return strings.TrimPrefix(f.Label, planPrefix+plFactorTag) }
	if hasMissing {
		s := "- 缺的条件：" + missing.Text + cite(missing)
		if okSc {
			s += "；五因子分数 " + facts.Count(score.Value) + " 分" + cite(score) + "，阈值 " + facts.Count(thr.Value) + " 分" + cite(thr)
		}
		lines = append(lines, s+"。")
	}

	var reasons, concerns []string
	for _, f := range factors {
		if f.Value >= 14 && len(reasons) < 2 {
			reasons = append(reasons, fname(f)+" "+facts.Count(f.Value)+" 分"+cite(f))
		}
	}
	if ev, ok := kl(rbEvent); ok && strings.Contains(ev.Text, "突破") {
		s := ev.Text + cite(ev)
		if h, ok := kl(rbSwingHigh); ok {
			s += " " + yuan(h)
		}
		reasons = append(reasons, s)
	}
	if f, ok := kl(rbRelVol); ok && f.Value >= 1.5 {
		reasons = append(reasons, "放量，成交量是 20 日均量的 "+trimNum(f.Value)+" 倍"+cite(f))
	}
	if f, ok := kl(rbClosePos); ok && f.Value >= 70 {
		reasons = append(reasons, "收在全天振幅的 "+trimNum(f.Value)+"% 高位"+cite(f))
	}
	if f, ok := kl(rbHTF); ok && strings.Contains(f.Text, "上方") {
		reasons = append(reasons, f.Text+cite(f))
	}
	if st, ok := pl(plStatus); ok { // 评分还没通过回测：放在顾虑第一条，不被截掉
		concerns = append(concerns, st.Text+cite(st))
	}
	for _, f := range factors {
		if f.Value <= 6 {
			concerns = append(concerns, fname(f)+"只有 "+facts.Count(f.Value)+" 分"+cite(f))
		}
	}
	if b, ok := pl(plBlocked); ok && ok1 {
		concerns = append(concerns, "最近摆动高点 "+yuan(b)+"挡在第一目标 "+yuan(t1)+"之前")
	}
	if f, ok := kl(rbUpper); ok && f.Value >= 40 {
		concerns = append(concerns, "上影线占 "+trimNum(f.Value)+"%"+cite(f))
	}
	if f, ok := kl(rbRegime); ok && (strings.Contains(f.Text, "震荡") || strings.Contains(f.Text, "高波动") || strings.Contains(f.Text, "下降")) {
		concerns = append(concerns, "行情状态："+f.Text+cite(f))
	}
	clip := func(xs []string) []string {
		if len(xs) > 3 {
			return xs[:3]
		}
		return xs
	}
	if len(reasons) > 0 {
		lines = append(lines, "- 理由："+strings.Join(clip(reasons), "；")+"。")
	} else {
		lines = append(lines, "- 理由：暂时没有足够的加分项。")
	}
	if len(concerns) > 0 {
		lines = append(lines, "- 顾虑："+strings.Join(clip(concerns), "；")+"。")
	} else {
		lines = append(lines, "- 顾虑：按规则没有发现明显的扣分项。")
	}

	if okS {
		s := "- 失效条件：收盘跌破止损 " + yuan(stop)
		if lo, ok := kl(rbSwingLow); ok && lo.Value > stop.Value && okE && lo.Value < entry.Value {
			s += "，或先跌破最近摆动低点 " + yuan(lo)
		}
		lines = append(lines, s+"。")
	}

	why := "次日低开或冲高回落，价格先碰到止损；单根 K 线的形态不保证后续走势"
	if f, ok := kl(rbRegime); ok && strings.Contains(f.Text, "震荡") {
		why = "震荡行情里向上突破常常又回到区间里，价格先碰到止损"
	} else if f, ok := kl(rbUpper); ok && f.Value >= 40 {
		why = "上影线偏长，高位有卖压，次日容易回落"
	} else if f, ok := kl(rbRelVol); ok && f.Value < 1 {
		why = "量能没有放大，上涨缺少跟进，容易冲高回落"
	}
	lines = append(lines, "- 可能失败："+why+"。")

	next := ""
	switch {
	case strings.Contains(missing.Text, "未通过回测"):
		next = "评分不作为买入信号；价位与仓位只供你自己下单时参考，先看下一根日 K 能否守住参考入场价"
		if okE {
			next += " " + yuan(entry)
		}
	case strings.Contains(missing.Text, "高波动"):
		next = "等波动回落、行情不再是高波动后再看"
	case strings.Contains(missing.Text, "下降趋势"):
		next = "等收盘重新站上 200 日均线、200 日均线不再下行"
	case strings.Contains(missing.Text, "一字涨停"):
		next = "等涨停打开、能按正常价格成交后再看"
	case strings.Contains(missing.Text, "还没到阈值") && okSc && weakest.ID != "":
		next = "看五因子分数能否上穿阈值 " + facts.Count(thr.Value) + " 分" + cite(thr) + "，最弱的一项是" + fname(weakest) + " " + facts.Count(weakest.Value) + " 分" + cite(weakest)
	case strings.Contains(missing.Text, "不是当天上穿"):
		next = "等分数回落后再次上穿阈值，或按自己的规则决定"
	case okE && okS:
		next = "看下一根日 K 能否守在参考入场 " + yuan(entry) + "上方，收盘跌破止损 " + yuan(stop) + "即离场"
	default:
		next = "等本地日线补齐后再看"
	}
	lines = append(lines, "- 下一步："+next+"。")
	return strings.Join(lines, "\n")
}

var planDecisionRe = []string{"可买", "观望", "放弃"}

// stockPlanValidate：AI 结论必须写成可买 / 观望 / 放弃之一，且不能比规则结论更积极。
func stockPlanValidate(p *facts.Pack, text string) string {
	head, _ := insight.Split(text)
	at, word := -1, ""
	for _, w := range planDecisionRe {
		if i := strings.Index(head, w); i >= 0 && (at < 0 || i < at) {
			at, word = i, w
		}
	}
	if word == "" {
		return "AI 结论没有写成可买、观望或放弃，已改用规则摘要"
	}
	rule, ok := findFact(p, planPrefix+plDecision)
	if !ok {
		return "事实包缺规则结论，已改用规则摘要"
	}
	if planRank[word] > planRank[rule.Text] {
		return "AI 结论（" + word + "）比规则结论（" + rule.Text + "）更积极，已改用规则摘要"
	}
	return ""
}

// ---- 解读位置：stock_plan ----

const (
	stockPlanKind         = "stock_plan"
	InsightLimitStockPlan = 30 // 风险地图与交易计划
)

const stockPlanInstruction = `为这只股票写一份只做多的交易计划（结构参照 Astra 信号格式）。本任务的输出格式以这里为准（覆盖通用输出格式里的“2–4 行”）：
第一行以“结论：”开头：结论只能是“可买”“观望”“放弃”之一，不能比事实包里“交易计划｜规则结论”更积极（规则是观望时只能写观望或放弃）；括号里照抄置信度并引用，例如“结论：观望（置信度 55 分[F3]）：……”。观望时说清还缺哪个条件。
随后依次写这几行，每行以“- ”开头：“价位：”（照抄参考入场、止损、第一目标、第二目标并引用，不写股数）、“缺的条件：”（结论是观望或放弃时写）、“理由：”（最多 3 条，用“；”分隔）、“顾虑：”（最多 3 条）、“失效条件：”、“可能失败：”（这笔为什么可能失败）、“下一步：”（下一根日 K 看什么）。
本任务例外：可以写结论和事实包里的入场、止损、第一目标、第二目标价位；但不要写“目标价”“目标位”，用“第一目标”“第二目标”；不写买卖股数，不保证收益，不编造事实包里没有的价位。`

func init() {
	registerInsightKind(func(s *Server) insight.Kind {
		memo := newStockPackMemo(func(p *facts.Pack) bool { return p.Empty })
		build := func(ctx context.Context, code string) (*facts.Pack, error) {
			settings, _ := s.store.RiskMapSettings(ctx)
			return memo.get(ctx, code+":"+riskSettingsKey(settings), stockDiagTTL, s.now(), func(ctx context.Context) (*facts.Pack, error) {
				return s.stockPlanPack(ctx, code), nil
			})
		}
		return insight.Kind{
			Name: stockPlanKind, Label: "风险地图与交易计划", DailyLimit: InsightLimitStockPlan, Refresh: 24 * time.Hour, MaxTokens: 1000,
			Instruction: stockPlanInstruction,
			// 解读对象 = 代码:数据日:参数指纹。同一数据日、同一组风险参数只生成一次。
			Subject: func(v string) (string, error) {
				code, err := stockInsightCode(v)
				if err != nil {
					return "", err
				}
				ctx, cancel := context.WithTimeout(context.Background(), stockPackTimeout)
				defer cancel()
				settings, _ := s.store.RiskMapSettings(ctx)
				day := ""
				if p, err := build(ctx, code); err == nil && p != nil && len(p.AsOf) >= 10 {
					day = p.AsOf[:10]
				}
				if day == "" {
					day = s.now().In(ds.Shanghai).Format(time.DateOnly)
				}
				return code + ":" + day + ":" + riskSettingsKey(settings), nil
			},
			Build: func(ctx context.Context, subject string) (*facts.Pack, error) {
				code, _, _ := strings.Cut(subject, ":")
				return build(ctx, code)
			},
			Rule:     stockPlanRule,
			Validate: stockPlanValidate,
		}
	})
}

// riskSettingsKey 是风险参数的短指纹（参数变了换新的解读对象）。
func riskSettingsKey(v readbar.RiskSettings) string {
	sum := sha256.Sum256(fmt.Appendf(nil, "%g|%g|%g|%g|%g", v.Account, v.RiskPct, v.ATRMult, v.Target1R, v.Target2R))
	return hex.EncodeToString(sum[:3])
}

// stockPlanPack 组交易计划事实包：读盘事实（含结构、行情状态）+ 规则结论 + 五因子 + 风险地图价位。
func (s *Server) stockPlanPack(ctx context.Context, code string) *facts.Pack {
	p := facts.NewPack(stockPlanKind, code)
	rb, err := s.stockReadbar(ctx, store.SecStock, code)
	if err != nil || rb == nil || rb.Reading == nil {
		p.Empty, p.Reason = true, "本地还没有这只股票的日线，暂时给不出风险地图"
		return p
	}
	p.AsOf = rb.AsOf
	return stockPlanPackFrom(p, rb, readbarScoreStatus)
}

// stockPlanPackFrom 是组包的纯函数部分（单测覆盖）。
func stockPlanPackFrom(p *facts.Pack, rb *stockReadbar, status string) *facts.Pack {
	p.Note("只做多；价位与仓位由规则计算，参考 Astra 指标规格的风险地图（1.5 倍 ATR 止损，1.5R / 3R 目标，参数可在设置页调整）")
	addReadbarFacts(p, rbPrefixToday, rb, true)
	addPlanFacts(p, rb, decidePlan(rb, status), status)
	return p
}

// ---- 设置：GET / PUT /api/risk-map/settings ----

func (s *Server) riskMapSettingsGet(w http.ResponseWriter, r *http.Request) {
	v, err := s.store.RiskMapSettings(r.Context())
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"settings": v, "defaults": readbar.DefaultRiskSettings()})
}

func (s *Server) riskMapSettingsPut(w http.ResponseWriter, r *http.Request) {
	var in readbar.RiskSettings
	if !decodeJSON(w, r, &in, 1<<12) {
		return
	}
	for _, v := range []float64{in.Account, in.AccountUSD, in.RiskPct, in.ATRMult, in.Target1R, in.Target2R} {
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			writeErr(w, http.StatusBadRequest, "风险地图参数须为正数")
			return
		}
	}
	if in.Target2R > 0 && in.Target1R > 0 && in.Target2R <= in.Target1R {
		writeErr(w, http.StatusBadRequest, "第二目标的风险倍数须大于第一目标")
		return
	}
	saved, err := s.store.SetRiskMapSettings(r.Context(), in, s.now())
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, errors.Join(errors.New("保存风险地图参数失败"), err))
		return
	}
	s.audit(r.Context(), "riskmap.settings", "risk_map", map[string]any{
		"account": saved.Account, "accountUsd": saved.AccountUSD, "riskPct": saved.RiskPct, "atrMult": saved.ATRMult, "target1R": saved.Target1R, "target2R": saved.Target2R,
	})
	writeJSON(w, http.StatusOK, map[string]any{"settings": saved, "defaults": readbar.DefaultRiskSettings()})
}
