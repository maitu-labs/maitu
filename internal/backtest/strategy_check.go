package backtest

// v6-W4a：策略体检（防过拟合，方案 4.7）。5 项全部由服务端用现有引擎确定性计算，不用模型：
//
//	① 交易次数 ② 样本外 ③ 参数扰动 ④ 成本加倍 ⑤ 常识
//
// 阈值集中在下面的常量里（CheckThresholds 是给体检卡 ⓘ 用的原文），测试锁住数值，改阈值只改这里。
// 调用方负责一次性加载行情（指数或个股点、轮动池），这里只在内存里重复跑回测（约 26 次）。

import (
	"context"
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"

	"market-thermometer/internal/perf"
)

// 体检阈值（方案 4.7 表格，第一次定，终审人可调）。
const (
	CheckDefaultSplit = "2021-01-01" // 样本外分界：沿用回测默认

	CheckTradesPass          = 10 // ① 全区间完整买卖 ≥ 10 轮
	CheckTradesOOSPass       = 3  //    且样本外 ≥ 3 轮
	CheckTradesCaution       = 6  //    6–9 轮为谨慎；< 6 轮或样本外 0 轮未通过
	CheckRebalancesPass      = 24 //    轮动：调仓 ≥ 24 次
	CheckRebalancesCaution   = 12 //    轮动：12–23 次为谨慎
	CheckOOSDrawdownImprove  = 0.3
	CheckPerturbPct          = 0.2 // ③ 每个数值参数单独 ±20%（整数至少 ±1）
	CheckPerturbMaxGroups    = 24
	CheckPerturbPassShare    = 0.8
	CheckPerturbCautionShare = 0.6
	CheckPerturbMaxCAGRDrop  = 0.03 // 最差一组年化比原参数低不超过 3 个百分点
	CheckPerturbSmallGroups  = 5    //    组数少于 5 时不看比例：全守住通过；有掉档但最差一组低不超过 3 个百分点谨慎
	CheckCostMultiplier      = 2.0  // ④ 成本和滑点翻倍
	CheckCostFloorBps        = 10.0 //    原成本为 0 时按 10bp 算“翻倍后”（默认万 5 的两倍）
	CheckExposureMin         = 0.05 // ⑤ 持仓时间占比 5%–95%
	CheckExposureMax         = 0.95
	CheckExposureBuyAndHold  = 0.99 //    > 99% 等于买入持有
	CheckStopLossVolMultiple = 2.0  //    止损幅度不小于标的日波动中位数的 2 倍
	CheckAttemptsHint        = 5    // 同一条草稿试了 5 个以上版本时提示
	CheckStatusPass          = "pass"
	CheckStatusCaution       = "caution"
	CheckStatusFail          = "fail"
	CheckStatusUnsupported   = "unsupported"
	checkItemTrades          = "trades"
	checkItemOOS             = "oos"
	checkItemPerturb         = "perturb"
	checkItemCost            = "cost"
	checkItemSanity          = "sanity"
	checkPP                  = 100
)

// CheckThresholds 是每一项的判定原文（体检卡 ⓘ 显示）。
var CheckThresholds = map[string]string{
	checkItemTrades:  "通过：全区间完整买卖 ≥ 10 轮且样本外 ≥ 3 轮（轮动、多因子：调仓 ≥ 24 次，多因子只数候选股不少于持股数 2 倍的调仓期）；谨慎：6–9 轮（轮动、多因子 12–23 次）；未通过：< 6 轮（轮动、多因子 < 12 次）或样本外 0 轮",
	checkItemOOS:     fmt.Sprintf("至少需要 %d 个样本外交易日。通过：样本外年化 ≥ 基准；谨慎：年化低于基准但最大回撤比基准小三成以上；未通过：样本不足，或年化低于基准且回撤没有明显改善", minAnnualDays),
	checkItemPerturb: "全区间分三档：跑赢（年化 ≥ 基准）、少赚但更稳（年化低于基准，但为正且最大回撤比基准小三成以上）、跑输（其余）。每个数值参数单独 ±20%（整数至少 ±1），买卖共用的同一个数一起动，最多 24 组。通过：≥ 80% 的组没有掉到跑输档，且最差一组年化比原参数低不超过 3 个百分点；谨慎：60%–80%；未通过：< 60% 或最差一组低 3 个百分点以上。组数少于 5 时：全部守住通过；有掉档但最差一组低不超过 3 个百分点谨慎，超过未通过。原参数本身跑输时只看最差一组：低不超过 3 个百分点谨慎，超过未通过",
	checkItemCost:    "成本和滑点翻倍，全区间按同样三档。通过：翻倍后仍跑赢；谨慎：原成本跑赢、翻倍后不再跑赢，或原成本就是少赚但更稳、翻倍后没掉到跑输，或成本已到上限、实际没能翻倍；未通过：原成本就跑输，或原成本少赚但更稳、翻倍后掉到跑输",
	checkItemSanity:  "通过：持仓时间占比 5%–95%、买入条件历史上触发过、止损幅度不小于标的日波动中位数的 2 倍；谨慎：有一项不满足；未通过：买入条件从未触发或持仓占比 > 99%",
}

var checkLabels = map[string]string{checkItemTrades: "交易次数", checkItemOOS: "样本外", checkItemPerturb: "参数扰动", checkItemCost: "成本加倍", checkItemSanity: "常识"}

// CheckItem 是一项体检结果。
type CheckItem struct {
	ID        string   `json:"id"`
	Label     string   `json:"label"`
	Status    string   `json:"status"` // pass | caution | fail
	Value     *float64 `json:"value"`  // 这一项最关键的一个数字（轮数、样本外超额、跑赢比例……），没有时为 null
	Unit      string   `json:"unit"`   // 轮 | 次 | pp | % | 空
	Threshold string   `json:"threshold"`
	Detail    string   `json:"detail"`
	Reason    string   `json:"reason,omitempty"` // 谨慎、未通过时的一句话原因（卡片在标签后显示）
}

// CheckHint 是不算进总评的提示。
type CheckHint struct {
	ID   string `json:"id"` // attempts | ai_origin
	Text string `json:"text"`
}

// CheckBacktest 是原参数的回测摘要。
type CheckBacktest struct {
	From         string   `json:"from"`
	To           string   `json:"to"`
	Split        string   `json:"split"`
	CAGR         *float64 `json:"cagr"`
	BenchCAGR    *float64 `json:"benchCagr"`
	OOSCAGR      *float64 `json:"oosCagr"`
	OOSBenchCAGR *float64 `json:"oosBenchCagr"`
	MaxDD        float64  `json:"maxDD"`
	BenchMaxDD   float64  `json:"benchMaxDD"`
	Trades       int      `json:"trades"`
	OOSTrades    int      `json:"oosTrades"`
	Unit         string   `json:"unit"` // 轮（完整买卖）| 次（调仓）
	Exposure     float64  `json:"exposure"`
}

// CheckResult 是体检结果。Status 为 unsupported 时 Reason 写明原因，Items 为空。
type CheckResult struct {
	Status          string         `json:"status"`
	SampleDays      int            `json:"sampleDays,omitempty"`
	EligiblePeriods int            `json:"eligiblePeriods,omitempty"`
	Reason          string         `json:"reason,omitempty"`
	Headline        string         `json:"headline,omitempty"` // 总评的一句话原因，如“交易次数：只有 3 轮买卖，样本太少”；全部通过为空
	Items           []CheckItem    `json:"items"`
	Hints           []CheckHint    `json:"hints"`
	Backtest        *CheckBacktest `json:"backtest"`
	Runs            int            `json:"runs"` // 本次体检跑的回测次数
}

// CheckOptions 是不影响总评的上下文：第几版、是否 AI 生成（生成时看到的数据截止日）。
type CheckOptions struct {
	Attempt  int
	AIOrigin bool
	AIDataTo string
}

// CheckUnsupported 返回“本轮不做体检”的结构化结果。
func CheckUnsupported(reason string) CheckResult {
	return CheckResult{Status: CheckStatusUnsupported, Reason: reason, Items: []CheckItem{}, Hints: []CheckHint{}}
}

// ---- 评级（纯函数，测试逐项锁住） ----

// 每个 grade 函数返回 (状态, 完整说明, 一句话原因)。原因只在谨慎和未通过时有，给策略卡片在标签后面直接显示
// （例如“未通过体检 · 只有 3 轮买卖，样本太少”）；完整说明给体检卡展开看。

func gradeTrades(total, oos int, rotation bool) (string, string, string) {
	if rotation {
		detail := fmt.Sprintf("全区间调仓 %d 次、样本外 %d 次，样本太少，结果没有意义", total, oos)
		switch {
		case total < CheckRebalancesCaution:
			return CheckStatusFail, detail, fmt.Sprintf("只调仓 %d 次，样本太少", total)
		case oos == 0:
			return CheckStatusFail, detail, "样本外一次调仓都没有"
		case total < CheckRebalancesPass:
			return CheckStatusCaution, fmt.Sprintf("全区间调仓 %d 次，样本偏少", total), fmt.Sprintf("只调仓 %d 次，样本偏少", total)
		}
		return CheckStatusPass, fmt.Sprintf("全区间调仓 %d 次，其中样本外 %d 次", total, oos), ""
	}
	detail := fmt.Sprintf("全区间完整买卖 %d 轮、样本外 %d 轮，样本太少，胜率没有意义", total, oos)
	switch {
	case total < CheckTradesCaution:
		return CheckStatusFail, detail, fmt.Sprintf("只有 %d 轮买卖，样本太少，胜率没有意义", total)
	case oos == 0:
		return CheckStatusFail, detail, "样本外没有一轮完整买卖，胜率没有意义"
	case total < CheckTradesPass || oos < CheckTradesOOSPass:
		return CheckStatusCaution, fmt.Sprintf("全区间完整买卖 %d 轮、样本外 %d 轮，样本偏少", total, oos), fmt.Sprintf("%d 轮买卖、样本外 %d 轮，样本偏少", total, oos)
	}
	return CheckStatusPass, fmt.Sprintf("全区间完整买卖 %d 轮，其中样本外 %d 轮", total, oos), ""
}

func gradeOOS(out *CustomMetrics) (string, string, string) {
	if out == nil || out.Days < 2 {
		return CheckStatusFail, "样本外区间没有行情，无法检验", "样本外没有行情"
	}
	if !CanAnnualize(out.Days) {
		return CheckStatusFail, fmt.Sprintf("样本外只有 %d 个交易日，至少需要 %d 个才能比较年化收益", out.Days, minAnnualDays), "样本外天数不足"
	}
	excess := (out.CAGR - out.BenchCAGR) * checkPP
	if out.CAGR >= out.BenchCAGR {
		return CheckStatusPass, fmt.Sprintf("样本外年化 %s，基准 %s，多 %.1f 个百分点", pctText(out.CAGR), pctText(out.BenchCAGR), excess), ""
	}
	// 回撤是负数：策略回撤绝对值 ≤ 基准的 70% 才算“小三成以上”。
	if out.BenchMaxDD < 0 && -out.MaxDD <= -out.BenchMaxDD*(1-CheckOOSDrawdownImprove) {
		return CheckStatusCaution, fmt.Sprintf("样本外年化比基准少 %.1f 个百分点，但最大回撤 %s 比基准 %s 小三成以上（少赚但更稳）", -excess, pctText(out.MaxDD), pctText(out.BenchMaxDD)),
			fmt.Sprintf("样本外少赚 %.1f 个百分点，但回撤更小", -excess)
	}
	return CheckStatusFail, fmt.Sprintf("样本外年化比基准少 %.1f 个百分点，回撤也没有明显改善", -excess), fmt.Sprintf("样本外跑输基准 %.1f 个百分点", -excess)
}

// 三种引擎共用样本外评级、差额和体检摘要，缺少年化时三处都不给数。
func (bt *CheckBacktest) oosItem(all CustomMetrics, out *CustomMetrics) CheckItem {
	bt.CAGR, bt.BenchCAGR = all.AnnualizedReturns()
	bt.OOSCAGR, bt.OOSBenchCAGR = out.AnnualizedReturns()
	status, detail, reason := gradeOOS(out)
	var excess *float64
	if bt.OOSCAGR != nil && bt.OOSBenchCAGR != nil {
		excess = new(math.Round((*bt.OOSCAGR-*bt.OOSBenchCAGR)*1000) / 10)
	}
	return newCheckItem(checkItemOOS, status, detail, reason, excess, "pp")
}

// 全区间三档（③④ 共用）。
const (
	tierWin    = "win"    // 跑赢：年化 ≥ 基准
	tierSteady = "steady" // 少赚但更稳：年化低于基准，但为正且最大回撤比基准小三成以上
	tierLose   = "lose"   // 跑输：其余
)

// fullTier 给全区间结果分档。
func fullTier(m CustomMetrics) string {
	switch {
	case m.CAGR >= m.BenchCAGR:
		return tierWin
	case m.CAGR > 0 && m.BenchMaxDD < 0 && -m.MaxDD <= -m.BenchMaxDD*(1-CheckOOSDrawdownImprove):
		return tierSteady
	}
	return tierLose
}

// tierText 用一句话写出某一档的数字。
func tierText(m CustomMetrics) string {
	diff := (m.CAGR - m.BenchCAGR) * checkPP
	switch fullTier(m) {
	case tierWin:
		return fmt.Sprintf("年化比基准多 %.1f 个百分点", diff)
	case tierSteady:
		return fmt.Sprintf("年化比基准少 %.1f 个百分点，但最大回撤 %s 比基准 %s 小三成以上（少赚但更稳）", -diff, pctText(m.MaxDD), pctText(m.BenchMaxDD))
	}
	return fmt.Sprintf("年化比基准少 %.1f 个百分点，回撤也没有明显改善", -diff)
}

// gradePerturb：held 是没有掉到跑输档的组数，worstDrop 是最差一组年化比原参数低多少（小数）。
func gradePerturb(baseTier string, held, groups int, worstDrop float64) (string, string, string) {
	if groups == 0 {
		return CheckStatusCaution, "没有可以扰动的数值参数", "没有可以扰动的数值参数"
	}
	drop := max(0, worstDrop) * checkPP
	tooFar := worstDrop > CheckPerturbMaxCAGRDrop
	farReason := fmt.Sprintf("相邻参数年化最多低 %.1f 个百分点", drop)
	if baseTier == tierLose {
		text := fmt.Sprintf("原参数没有跑赢基准，见成本加倍一项；%d 组相邻参数里最差一组年化比原参数低 %.1f 个百分点", groups, drop)
		if tooFar {
			return CheckStatusFail, text, farReason
		}
		return CheckStatusCaution, text, "原参数没有跑赢基准"
	}
	dropped := groups - held
	text := fmt.Sprintf("%d 组里 %d 组没有掉到跑输档，最差一组年化比原参数低 %.1f 个百分点", groups, held, drop)
	if tooFar {
		return CheckStatusFail, text + "。换个相邻参数就不行了", farReason
	}
	if groups < CheckPerturbSmallGroups {
		// 组数少（通常只有一两个数值参数）撑不起“未通过”：没超过 3 个百分点的掉档只记谨慎。
		if dropped == 0 {
			return CheckStatusPass, text, ""
		}
		return CheckStatusCaution, fmt.Sprintf("%d 组里 %d 组不再跑赢基准，最差一组年化低 %.1f 个百分点", groups, dropped, drop),
			fmt.Sprintf("相邻参数有 %d 组不再跑赢基准", dropped)
	}
	share := float64(held) / float64(groups)
	switch {
	case share < CheckPerturbCautionShare:
		return CheckStatusFail, text + "。换个相邻参数就不行了", fmt.Sprintf("相邻参数 %d 组里 %d 组掉到跑输", groups, dropped)
	case share < CheckPerturbPassShare:
		return CheckStatusCaution, text, fmt.Sprintf("相邻参数 %d 组里 %d 组掉到跑输", groups, dropped)
	}
	return CheckStatusPass, text, ""
}

// gradeCost：orig 是原成本的全区间结果，doubled 是成本翻倍后的；capped 表示成本已到上限、实际没能翻倍。
func gradeCost(orig, doubled CustomMetrics, capped bool) (string, string, string) {
	o, d := fullTier(orig), fullTier(doubled)
	switch {
	case o == tierLose:
		return CheckStatusFail, "原成本下全区间就跑输基准：" + tierText(orig), "全区间跑输基准"
	case o == tierSteady && d == tierLose:
		return CheckStatusFail, "原成本是少赚但更稳，成本翻倍后掉到跑输：" + tierText(doubled), "成本翻倍后跑输基准"
	case d == tierWin && capped:
		return CheckStatusCaution, "成本已到上限，没能真正翻倍；按上限算" + tierText(doubled), "成本已到上限，没能真正翻倍"
	case d == tierWin:
		return CheckStatusPass, "成本翻倍后" + tierText(doubled), ""
	case o == tierWin:
		return CheckStatusCaution, "原成本跑赢基准，成本翻倍后不再跑赢：" + tierText(doubled), "成本翻倍后不再跑赢基准"
	}
	return CheckStatusCaution, "原成本" + tierText(orig) + "；成本翻倍后" + tierText(doubled), "少赚但更稳：年化低于基准，回撤小三成以上"
}

// sanityFacts 是常识检查的输入。StopLossNeed 为 0 表示没设止损或无法计算波动。
type sanityFacts struct {
	Exposure     float64
	Triggered    bool
	StopLossPct  float64
	StopLossNeed float64 // 日波动中位数 × 2（百分比）
	Rotation     bool
}

func gradeSanity(f sanityFacts) (string, string, string) {
	if !f.Triggered {
		if f.Rotation {
			return CheckStatusFail, "回测区间内一次调仓都没有发生", "一次调仓都没有发生"
		}
		return CheckStatusFail, "买入条件在回测区间内从未触发", "买入条件从未触发"
	}
	if !f.Rotation && f.Exposure > CheckExposureBuyAndHold {
		return CheckStatusFail, fmt.Sprintf("持仓时间占比 %s，等于买入持有", pctText(f.Exposure)), "几乎一直持仓，等于买入持有"
	}
	var issues, reasons []string
	if !f.Rotation && (f.Exposure < CheckExposureMin || f.Exposure > CheckExposureMax) {
		issues = append(issues, fmt.Sprintf("持仓时间占比 %s，不在 5%%–95%% 之间", pctText(f.Exposure)))
		reasons = append(reasons, "持仓时间占比 "+pctText(f.Exposure))
	}
	if f.StopLossPct > 0 && f.StopLossNeed > 0 && f.StopLossPct < f.StopLossNeed {
		issues = append(issues, fmt.Sprintf("止损 %s 小于日波动中位数的 2 倍（%.1f%%），容易被正常波动打掉", strconv.FormatFloat(f.StopLossPct, 'f', -1, 64)+"%", f.StopLossNeed))
		reasons = append(reasons, "止损太紧，容易被正常波动打掉")
	}
	if len(issues) > 0 {
		return CheckStatusCaution, joinCN(issues), reasons[0]
	}
	if f.Rotation {
		return CheckStatusPass, "调仓按计划发生，没有明显不合常理的设置", ""
	}
	return CheckStatusPass, fmt.Sprintf("持仓时间占比 %s，买入条件触发过，止损设置合理", pctText(f.Exposure)), ""
}

// checkHeadline 是总评的一句话原因：第一项未通过的原因，没有未通过时取第一项谨慎的；全部通过为空。
func checkHeadline(items []CheckItem) string {
	for _, want := range []string{CheckStatusFail, CheckStatusCaution} {
		for _, it := range items {
			if it.Status == want && it.Reason != "" {
				return it.Label + "：" + it.Reason
			}
		}
	}
	return ""
}

// overallStatus：有一项未通过就是未通过；没有未通过但有谨慎就是谨慎；全部通过才是通过。
func overallStatus(items []CheckItem) string {
	status := CheckStatusPass
	for _, it := range items {
		if it.Status == CheckStatusFail {
			return CheckStatusFail
		}
		if it.Status == CheckStatusCaution {
			status = CheckStatusCaution
		}
	}
	return status
}

func checkHints(opts CheckOptions) []CheckHint {
	hints := []CheckHint{}
	if opts.Attempt > CheckAttemptsHint {
		hints = append(hints, CheckHint{ID: "attempts", Text: fmt.Sprintf("试得越多，越容易碰巧好看。第 %d 版", opts.Attempt)})
	}
	if opts.AIOrigin {
		to := opts.AIDataTo
		if to == "" {
			to = "生成当天"
		}
		hints = append(hints, CheckHint{ID: "ai_origin", Text: "生成时已经看过截至 " + to + " 的数据，真正的样本外从这一天之后算起"})
	}
	return hints
}

func newCheckItem(id, status, detail, reason string, value *float64, unit string) CheckItem {
	return CheckItem{ID: id, Label: checkLabels[id], Status: status, Value: value, Unit: unit, Threshold: CheckThresholds[id], Detail: detail, Reason: reason}
}

func pctText(v float64) string { return strconv.FormatFloat(math.Round(v*1000)/10, 'f', -1, 64) + "%" }

func joinCN(parts []string) string {
	out := ""
	for i, p := range parts {
		if i > 0 {
			out += "；"
		}
		out += p
	}
	return out
}

// ---- 条件择时 ----

// CheckCustom 对单标的条件择时策略做 5 项体检；pts 是已加载的行情点（与 RunCustom 同一份输入）。
func CheckCustom(ctx context.Context, pts []CustomSeriesPoint, spec CustomSpec, opts CheckOptions) (CheckResult, error) {
	if spec.Plugin != "" || spec.Rotation != nil {
		return CheckResult{}, fmt.Errorf("体检只适用于可视化规则策略")
	}
	if spec.Split == "" {
		spec.Split = CheckDefaultSplit
	}
	runs := 0
	run := func(s CustomSpec) (CustomResult, error) {
		if err := ctx.Err(); err != nil {
			return CustomResult{}, err
		}
		runs++
		return RunCustom(pts, s), nil
	}
	base, err := run(spec)
	if err != nil {
		return CheckResult{}, err
	}
	if len(base.Dates) < 2 {
		return CheckResult{}, fmt.Errorf("回测区间内有效行情不足两日")
	}
	closed, oos := base.Summary.Trades, 0
	for _, tr := range base.Trades {
		if tr.closedBetween(spec.Split, base.To) {
			oos++
		}
	}
	var items []CheckItem
	status, detail, reason := gradeTrades(closed, oos, false)
	items = append(items, newCheckItem(checkItemTrades, status, detail, reason, new(float64(closed)), "轮"))

	bt := &CheckBacktest{From: base.From, To: base.To, Split: spec.Split,
		MaxDD: base.Summary.MaxDD, BenchMaxDD: base.Summary.BenchMaxDD, Trades: closed, OOSTrades: oos, Unit: "轮", Exposure: base.Summary.Exposure}
	items = append(items, bt.oosItem(base.Summary, base.OutSample))

	variants := customPerturbations(spec)
	var vm []CustomMetrics
	for _, v := range variants {
		res, err := run(v)
		if err != nil {
			return CheckResult{}, err
		}
		vm = append(vm, res.Summary)
	}
	items = append(items, perturbItem(base.Summary, vm))

	doubled := spec
	var capped bool
	doubled.CostBps, capped = doubledCost(spec.CostBps, checkCostCapCustom)
	dres, err := run(doubled)
	if err != nil {
		return CheckResult{}, err
	}
	items = append(items, costItem(base.Summary, dres.Summary, capped))

	facts := sanityFacts{Exposure: base.Summary.Exposure, Triggered: len(base.Trades) > 0, StopLossPct: spec.StopLossPct}
	if spec.StopLossPct > 0 {
		facts.StopLossNeed = CheckStopLossVolMultiple * medianAbsDailyMove(pts, base.From, base.To)
	}
	status, detail, reason = gradeSanity(facts)
	items = append(items, newCheckItem(checkItemSanity, status, detail, reason, new(math.Round(base.Summary.Exposure*1000)/10), "%"))

	return CheckResult{Status: overallStatus(items), Headline: checkHeadline(items), Items: items, Hints: checkHints(opts), Backtest: bt, Runs: runs}, nil
}

// 成本上限（bp）：条件择时引擎不限，按 400 封顶；轮动校验只接受 200 以内。
const (
	checkCostCapCustom   = 400.0
	checkCostCapRotation = 200.0
)

// doubledCost 返回翻倍后的成本，以及是否因为封顶而没能真正翻倍。
func doubledCost(bps, limit float64) (float64, bool) {
	if bps <= 0 {
		return CheckCostFloorBps, false
	}
	want := bps * CheckCostMultiplier
	return min(want, limit), want > limit
}

// perturbItem 汇总参数扰动：没有掉到跑输档的组数、最差一组的降幅。
func perturbItem(base CustomMetrics, variants []CustomMetrics) CheckItem {
	if !CanAnnualize(base.Days) {
		return shortAnnualItem(checkItemPerturb, "%")
	}
	held, worst := 0, 0.0
	for i, m := range variants {
		if !CanAnnualize(m.Days) {
			return shortAnnualItem(checkItemPerturb, "%")
		}
		if fullTier(m) != tierLose {
			held++
		}
		if d := base.CAGR - m.CAGR; i == 0 || d > worst {
			worst = d
		}
	}
	status, detail, reason := gradePerturb(fullTier(base), held, len(variants), worst)
	return newCheckItem(checkItemPerturb, status, detail, reason, shareValue(held, len(variants)), "%")
}

func shortAnnualItem(id, unit string) CheckItem {
	return newCheckItem(id, CheckStatusFail, fmt.Sprintf("至少需要 %d 个交易日才能比较年化收益", minAnnualDays), "回测天数不足", nil, unit)
}

func costItem(orig, doubled CustomMetrics, capped bool) CheckItem {
	if !CanAnnualize(orig.Days) || !CanAnnualize(doubled.Days) {
		return shortAnnualItem(checkItemCost, "pp")
	}
	status, detail, reason := gradeCost(orig, doubled, capped)
	return newCheckItem(checkItemCost, status, detail, reason, new(math.Round((doubled.CAGR-doubled.BenchCAGR)*1000)/10), "pp")
}

func shareValue(beats, groups int) *float64 {
	if groups == 0 {
		return nil
	}
	return new(math.Round(float64(beats)/float64(groups)*1000) / 10)
}

type perturbParam struct {
	get    func(*CustomSpec) float64
	set    func(*CustomSpec, float64)
	int    bool
	lo, hi float64 // 合法取值范围（hi 为 0 表示不限）
}

// checkValueBounds 是阈值有固定范围的规则：扰动后夹回范围内（RSI 90 上浮两成不能变成 108）。
var checkValueBounds = map[string][2]float64{"thermo": {0, 100}, "valuation": {0, 100}, "rsi": {0, 100}}

// customPerturbations 逐个数值参数生成 ±20% 的变体（整数至少 ±1），最多 CheckPerturbMaxGroups 组。
// 买入、卖出里同一类规则的同一个数（如 200 日均线择时的“200”、双均线的 20 和 60）算一个参数，一起扰动：
// 只动一边会变成“买 160 日线、卖 200 日线”这种结构不同的策略，不是“相邻参数”。
func customPerturbations(spec CustomSpec) []CustomSpec {
	type ref struct {
		buy bool
		i   int
	}
	type slot struct {
		field   string // param1 | param2 | value
		integer bool
		value   float64
		refs    []ref
		bounds  [2]float64
	}
	var slots []*slot
	index := map[string]*slot{}
	add := func(buy bool, i int, r CustomRule, field string, value float64, integer bool) {
		key := r.Type + "|" + field + "|" + strconv.FormatFloat(value, 'g', -1, 64)
		if sl, ok := index[key]; ok {
			sl.refs = append(sl.refs, ref{buy, i})
			return
		}
		sl := &slot{field: field, integer: integer, value: value, refs: []ref{{buy, i}}}
		if field == "value" {
			sl.bounds = checkValueBounds[r.Type]
		}
		index[key] = sl
		slots = append(slots, sl)
	}
	for side, rules := range [][]CustomRule{spec.BuyRules, spec.SellRules} {
		for i, r := range rules {
			if DraftPeriodRules[r.Type] && r.Param1 > 0 {
				add(side == 0, i, r, "param1", float64(r.Param1), true)
			}
			if r.Type == "ma_cross" && r.Param2 > 0 {
				add(side == 0, i, r, "param2", float64(r.Param2), true)
			}
			if draftValueRules[r.Type] && !(r.Type == "kdj" && (r.Op == "cross_up" || r.Op == "cross_down")) {
				add(side == 0, i, r, "value", r.Value, false)
			}
		}
	}
	var params []perturbParam
	for _, sl := range slots {
		params = append(params, perturbParam{int: sl.integer, lo: sl.bounds[0], hi: sl.bounds[1],
			get: func(*CustomSpec) float64 { return sl.value },
			set: func(s *CustomSpec, v float64) {
				for _, rf := range sl.refs {
					rules := s.SellRules
					if rf.buy {
						rules = s.BuyRules
					}
					switch sl.field {
					case "param1":
						rules[rf.i].Param1 = int(v)
					case "param2":
						rules[rf.i].Param2 = int(v)
					default:
						rules[rf.i].Value = v
					}
				}
			}})
	}
	for _, f := range []struct {
		get func(*CustomSpec) float64
		set func(*CustomSpec, float64)
	}{
		{func(s *CustomSpec) float64 { return s.StopLossPct }, func(s *CustomSpec, v float64) { s.StopLossPct = v }},
		{func(s *CustomSpec) float64 { return s.TakeProfitPct }, func(s *CustomSpec, v float64) { s.TakeProfitPct = v }},
		{func(s *CustomSpec) float64 { return s.TrailingPct }, func(s *CustomSpec, v float64) { s.TrailingPct = v }},
	} {
		if f.get(&spec) > 0 {
			params = append(params, perturbParam{get: f.get, set: f.set})
		}
	}
	var out []CustomSpec
	for _, p := range params {
		v := p.get(&spec)
		var tried []float64
		for _, next := range perturbValues(v, p.int) {
			if p.hi > p.lo {
				next = min(max(next, p.lo), p.hi)
			}
			// 夹完和原值或上一组相同的跳过。
			if next == v || slices.Contains(tried, next) {
				continue
			}
			tried = append(tried, next)
			if len(out) >= CheckPerturbMaxGroups {
				return out
			}
			cp := copyScanSpec(spec)
			p.set(&cp, next)
			out = append(out, cp)
		}
	}
	return out
}

// perturbValues 返回 v 的下、上两个扰动值；整数至少变 1 且不小于 1，0 值按 ±1。
func perturbValues(v float64, integer bool) []float64 {
	if integer {
		d := max(1, math.Round(math.Abs(v)*CheckPerturbPct))
		var out []float64
		if v-d >= 1 {
			out = append(out, v-d)
		}
		if v+d <= DraftMaxPeriod {
			out = append(out, v+d)
		}
		return out
	}
	if v == 0 {
		return []float64{-1, 1}
	}
	return []float64{v * (1 - CheckPerturbPct), v * (1 + CheckPerturbPct)}
}

// medianAbsDailyMove 是区间内日涨跌幅绝对值的中位数（百分比）。
func medianAbsDailyMove(pts []CustomSeriesPoint, from, to string) float64 {
	var moves []float64
	for i := 1; i < len(pts); i++ {
		if pts[i].Date < from || pts[i].Date > to || pts[i-1].Close <= 0 || pts[i].Close <= 0 {
			continue
		}
		moves = append(moves, math.Abs(pts[i].Close/pts[i-1].Close-1)*100)
	}
	if len(moves) == 0 {
		return 0
	}
	sort.Float64s(moves)
	mid := len(moves) / 2
	if len(moves)%2 == 0 {
		return (moves[mid-1] + moves[mid]) / 2
	}
	return moves[mid]
}

// ---- 轮动 ----

// CheckRotation 对 ETF 轮动策略做 5 项体检；universe 是已加载的标的池行情。
func CheckRotation(ctx context.Context, universe map[string][]CustomSeriesPoint, spec RotationSpec, opts CheckOptions) (CheckResult, error) {
	if err := ValidateRotationSpec(&spec); err != nil {
		return CheckResult{}, err
	}
	if spec.Split == "" {
		spec.Split = CheckDefaultSplit
	}
	runs := 0
	run := func(s RotationSpec) (RotationResult, error) {
		if err := ctx.Err(); err != nil {
			return RotationResult{}, err
		}
		runs++
		return RunRotation(s, universe), nil
	}
	base, err := run(spec)
	if err != nil {
		return CheckResult{}, err
	}
	if len(base.Dates) < 2 {
		return CheckResult{}, fmt.Errorf("回测区间内有效行情不足两日")
	}
	oos := 0
	for _, idx := range base.RebalanceIndices {
		if idx < len(base.Dates) && base.Dates[idx] >= spec.Split {
			oos++
		}
	}
	total := base.Rebalances
	var items []CheckItem
	status, detail, reason := gradeTrades(total, oos, true)
	items = append(items, newCheckItem(checkItemTrades, status, detail, reason, new(float64(total)), "次"))

	bt := &CheckBacktest{From: base.Summary.From, To: base.Summary.To, Split: spec.Split,
		MaxDD: base.Summary.MaxDD, BenchMaxDD: base.Summary.BenchMaxDD, Trades: total, OOSTrades: oos, Unit: "次", Exposure: base.Summary.Exposure}
	items = append(items, bt.oosItem(base.Summary, base.OutSample))

	variants := rotationPerturbations(spec)
	var vm []CustomMetrics
	for _, v := range variants {
		res, err := run(v)
		if err != nil {
			return CheckResult{}, err
		}
		vm = append(vm, res.Summary)
	}
	items = append(items, perturbItem(base.Summary, vm))

	doubled := spec
	var capped bool
	doubled.CostBps, capped = doubledCost(spec.CostBps, checkCostCapRotation)
	dres, err := run(doubled)
	if err != nil {
		return CheckResult{}, err
	}
	items = append(items, costItem(base.Summary, dres.Summary, capped))

	status, detail, reason = gradeSanity(sanityFacts{Exposure: base.Summary.Exposure, Triggered: total > 0, Rotation: true})
	items = append(items, newCheckItem(checkItemSanity, status, detail, reason, nil, ""))

	return CheckResult{Status: overallStatus(items), Headline: checkHeadline(items), Items: items, Hints: checkHints(opts), Backtest: bt, Runs: runs}, nil
}

// rotationPerturbations 扰动回看周期、持有数、固定调仓间隔、避险均线；不合法的变体（如持有数超出标的池）跳过。
func rotationPerturbations(spec RotationSpec) []RotationSpec {
	type field struct {
		get func(*RotationSpec) int
		set func(*RotationSpec, int)
		on  bool
	}
	fields := []field{
		{func(s *RotationSpec) int { return s.Lookback }, func(s *RotationSpec, v int) { s.Lookback = v }, true},
		{func(s *RotationSpec) int { return s.Top }, func(s *RotationSpec, v int) { s.Top = v }, true},
		{func(s *RotationSpec) int { return s.Every }, func(s *RotationSpec, v int) { s.Every = v }, spec.Frequency == "days"},
		{func(s *RotationSpec) int { return s.FilterMA }, func(s *RotationSpec, v int) { s.FilterMA = v }, spec.Filter == "ma"},
	}
	var out []RotationSpec
	for _, f := range fields {
		if !f.on {
			continue
		}
		for _, v := range perturbValues(float64(f.get(&spec)), true) {
			if len(out) >= CheckPerturbMaxGroups {
				return out
			}
			cp := spec
			cp.Universe = slices.Clone(spec.Universe)
			f.set(&cp, int(v))
			if ValidateRotationSpec(&cp) == nil {
				out = append(out, cp)
			}
		}
	}
	return out
}

// ---- 多因子（v7-W5b，v6 附录 C 承诺）----

// CheckMultiFactorItems 是多因子体检做的项目：交易次数（有效调仓期数）、样本外、成本加倍（方案 4.7：多因子只做 ①②④）。
// 参数扰动要再跑十几次全市场截面回测（每次几分钟），常识一项的持仓占比、止损对多因子没有意义，这两项不做。
var CheckMultiFactorItems = []string{checkItemTrades, checkItemOOS, checkItemCost}

// checkCostCapMultiFactor 是多因子方案校验允许的成本上限（bp）。
const checkCostCapMultiFactor = 200.0

// MultiFactorDoubledCost 返回成本加倍那次回测要用的方案（只翻倍佣金与滑点，印花税是法定的不动），以及是否因为封顶没能真正翻倍。
func MultiFactorDoubledCost(spec MultiFactorSpec) (MultiFactorSpec, bool) {
	out := spec
	var capped bool
	out.CostBps, capped = doubledCost(spec.CostBps, checkCostCapMultiFactor)
	return out, capped
}

// multiFactorMetrics 把多因子净值曲线 [lo, hi) 压成体检用的指标（年化、最大回撤及基准的对应值）。
func multiFactorMetrics(period string, res MultiFactorResult, lo, hi int) CustomMetrics {
	n := len(res.Dates)
	if n == 0 || len(res.Equity) != n || len(res.Bench) != n {
		return CustomMetrics{Period: period}
	}
	pos := make([]float64, n)
	for i := range pos {
		pos[i] = 1
	}
	return calcCustomMetrics(period, res.Dates, res.Equity, res.Bench, pos, nil, lo, hi, perf.Config{})
}

// CheckMultiFactor 对多因子方案做 3 项体检。base 是原方案的回测，doubled 是成本加倍后的回测（MultiFactorDoubledCost），
// capped 表示成本已到上限、实际没能翻倍；split 为空时用默认样本外分界。只在内存里评级，不再跑回测。
//
//   - 交易次数：数“有效调仓期”（这一期候选股不少于持股数的 2 倍，排序才有意义，与回测页样本判定同一条规则），口径同轮动：
//     ≥ 24 次通过，12–23 次谨慎，< 12 次或样本外 0 次未通过。
//   - 样本外：分界日之后的年化对比沪深300，三档同条件择时。
//   - 成本加倍：全区间三档（跑赢 / 少赚但更稳 / 跑输），口径同 v6 附录 C。
func CheckMultiFactor(base, doubled MultiFactorResult, capped bool, split string, opts CheckOptions) (CheckResult, error) {
	if split == "" {
		split = CheckDefaultSplit
	}
	n := len(base.Dates)
	if n < 2 || len(base.Equity) != n || len(base.Bench) != n {
		return CheckResult{}, fmt.Errorf("回测区间内有效行情不足两日")
	}
	total, largest := EligiblePeriods(base)
	if reason := MultiFactorSampleReason(base.Spec.TopN, total, largest, n); reason != "" {
		res := CheckUnsupported("样本不足，不评。" + reason)
		res.SampleDays, res.EligiblePeriods, res.Runs = n, total, 1
		return res, nil
	}
	if len(doubled.Dates) < 2 {
		return CheckResult{}, fmt.Errorf("成本加倍的回测没有结果")
	}
	need := max(1, base.Spec.TopN) * MFUniverseMultiple
	oos := 0
	for _, rb := range base.Rebalances {
		if rb.Universe >= need && rb.Exec >= split {
			oos++
		}
	}
	var items []CheckItem
	status, detail, reason := gradeTrades(total, oos, true)
	detail += fmt.Sprintf("（只数候选股不少于持股数 %d 倍的调仓期，共 %d 期里有 %d 期）", MFUniverseMultiple, len(base.Rebalances), total)
	items = append(items, newCheckItem(checkItemTrades, status, detail, reason, new(float64(total)), "次"))

	all := multiFactorMetrics("all", base, 0, n)
	lo := sort.SearchStrings(base.Dates, split)
	var out *CustomMetrics
	if lo < n-1 {
		m := multiFactorMetrics("out", base, lo, n)
		out = &m
	}
	bt := &CheckBacktest{From: base.Dates[0], To: base.Dates[n-1], Split: split,
		MaxDD: all.MaxDD, BenchMaxDD: all.BenchMaxDD, Trades: total, OOSTrades: oos, Unit: "次", Exposure: 1}
	oosCheck := bt.oosItem(all, out)
	if lo == 0 && out != nil {
		oosCheck.Detail = "回测从 " + base.Dates[0] + " 开始，整段都在样本外：" + oosCheck.Detail
	}
	items = append(items, oosCheck)

	dn := len(doubled.Dates)
	dm := multiFactorMetrics("all", doubled, 0, dn)
	items = append(items, costItem(all, dm, capped))

	return CheckResult{SampleDays: n, EligiblePeriods: total, Status: overallStatus(items), Headline: checkHeadline(items), Items: items, Hints: checkHints(opts), Backtest: bt, Runs: 2}, nil
}
