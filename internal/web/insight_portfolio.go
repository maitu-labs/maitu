package web

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"market-thermometer/internal/ai/facts"
	"market-thermometer/internal/ai/insight"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
)

// v4 P16：组合页首屏“复盘医生”结论卡（方案 7.7、8.4）。
//
// subject = 模拟盘账户 ID。事实包只读：job.PreviewSim 在内存里回放账户（不写撮合结果），
// 排雷沿用调仓提案排雷的本地规则（screenProposal：ST/退市简称、近 30 天重要负面新闻与公告、减持、解禁、业绩预亏）。
// 没配模型时直接用规则版；配了模型时按事实包哈希缓存（持仓按收盘价估值，同一天事实不变就一直命中），
// 刷新间隔内沿用已有的 AI 版。新闻与公告标题只进 Pack.External（不可信分隔块），不进事实文本。
// 只描述风险与集中度，不判断涨跌、不给买卖指令或调仓数量（仓位建议仍只来自规则，见 v3 决策 D1）。

const (
	// InsightLimitPortfolioDoctor 是复盘医生结论卡的默认每日模型调用上限（设置页可调）。
	InsightLimitPortfolioDoctor = 20

	pdTotalRet  = "账户总收益"
	pdBenchRet  = "同期沪深300"
	pdExcess    = "相对沪深300 超额"
	pdMaxDD     = "最大回撤"
	pdHoldings  = "持仓只数"
	pdStockPct  = "持仓市值占总资产"
	pdTop1      = "第一大持仓"
	pdTop1Pct   = "第一大持仓占总资产"
	pdTop3Pct   = "前三大持仓合计占总资产"
	pdWorst     = "浮亏最大的持仓"
	pdWorstPct  = "浮亏最大的持仓浮动盈亏"
	pdRedN      = "触发高风险排雷规则的持仓"
	pdRedNames  = "高风险持仓"
	pdYellowN   = "需要关注的持仓"
	pdYellowNms = "需要关注的持仓名单"

	// 集中度提示的门槛：第一大持仓超过总资产三成、前三大超过六成。
	pdTop1Heavy = 30.0
	pdTop3Heavy = 60.0
	// 规则版把浮亏最大的持仓单独点出来的门槛（浮动盈亏 ≤ −8%）。
	pdWorstLoss = -8.0
)

func init() {
	registerInsightKind(func(s *Server) insight.Kind {
		return insight.Kind{
			Name: "portfolio_doctor", Label: "复盘医生", DailyLimit: InsightLimitPortfolioDoctor, Refresh: 6 * time.Hour, Reasoning: true,
			Instruction: "你是“复盘医生”。用白话总结这个模拟盘账户现在最值得注意的持仓风险：收益和同期沪深300 比怎么样、" +
				"持仓是不是过于集中、哪只浮亏最大、哪些持仓触发了排雷规则（ST、负面新闻与公告、减持、解禁、业绩预亏）。" +
				"只描述风险与事实，不判断涨跌，不写利好、利空、偏多、偏空，不给买入、卖出、加仓、减仓的建议或数量。",
			Subject: portfolioDoctorSubject,
			Build:   s.portfolioDoctorPack,
			Rule:    portfolioDoctorRule,
		}
	})
}

// portfolioDoctorSubject 接受 12 或 sim:12，返回账户 ID 的十进制串。
func portfolioDoctorSubject(v string) (string, error) {
	v = strings.TrimPrefix(strings.TrimSpace(v), "sim:")
	id, err := strconv.ParseInt(v, 10, 64)
	if err != nil || id <= 0 {
		return "", errors.New("复盘医生的 subject 须为模拟盘账户 ID")
	}
	return strconv.FormatInt(id, 10), nil
}

// portfolioDoctorPack 组事实包（只读）。账户不存在或空仓时返回 Empty 并说明怎么办。
func (s *Server) portfolioDoctorPack(ctx context.Context, subject string) (*facts.Pack, error) {
	id, _ := strconv.ParseInt(subject, 10, 64)
	v, err := job.PreviewSim(ctx, s.store, s.hub, market.CN, id, s.now())
	if errors.Is(err, sql.ErrNoRows) {
		p := facts.NewPack("portfolio_doctor", subject)
		p.Empty, p.Reason = true, "这个模拟盘账户不存在或已删除"
		return p, nil
	}
	if err != nil {
		return nil, err
	}
	var screen []ScreenItem
	if codes := heldCodes(v); len(codes) > 0 {
		if screen, err = s.screenProposal(ctx, codes); err != nil {
			return nil, err
		}
	}
	return portfolioDoctorFacts(v, screen, s.now()), nil
}

func heldCodes(v *job.SimView) []string {
	out := []string{}
	for _, p := range v.State.Positions {
		if p.Qty > 0 && len(out) < screenMaxCodes {
			out = append(out, p.Code)
		}
	}
	return out
}

func pdName(v *job.SimView, code string) string {
	if name := strings.TrimSpace(v.Names[code]); name != "" {
		return name + " " + code
	}
	return code
}

// portfolioDoctorFacts 把账户回放结果与排雷结果转成事实包（纯函数，单测覆盖）。
func portfolioDoctorFacts(v *job.SimView, screen []ScreenItem, now time.Time) *facts.Pack {
	p := facts.NewPack("portfolio_doctor", strconv.FormatInt(v.Account.ID, 10))
	asOf := v.State.AsOf
	src := "模拟盘回放（收盘价估值）"
	type holding struct {
		code    string
		weight  float64 // 占总资产 %
		pnlPct  float64 // 浮动盈亏 %
		hasCost bool
	}
	var hs []holding
	value := 0.0
	for _, pos := range v.State.Positions {
		if pos.Qty <= 0 {
			continue
		}
		value += pos.Value
		h := holding{code: pos.Code}
		if v.State.Equity > 0 {
			h.weight = pos.Value / v.State.Equity * 100
		}
		if pos.Cost > 0 {
			h.pnlPct, h.hasCost = pos.PnL/pos.Cost*100, true
		}
		hs = append(hs, h)
	}
	if len(hs) == 0 {
		p.Empty, p.Reason = true, "当前空仓，没有持仓可诊断：按建议调仓或手工下单成交后，这里会给出复盘结论"
		return p
	}
	p.AsOf = now.In(ds.Shanghai).Format("2006-01-02 15:04")

	st := v.Stats
	if v.Account.Cash > 0 && v.State.Equity > 0 {
		p.Add(pdTotalRet, (v.State.Equity/v.Account.Cash-1)*100, facts.UnitPct, asOf, src)
	}
	if st.BenchRet != nil {
		p.Add(pdBenchRet, *st.BenchRet*100, facts.UnitPct, asOf, "沪深300 价格指数，与账户同一区间")
	}
	if st.ExcessRet != nil {
		p.Add(pdExcess, *st.ExcessRet*100, facts.UnitPP, asOf, src)
	}
	if st.TradingDays >= 2 {
		p.Add(pdMaxDD, st.MaxDD*100, facts.UnitPct, asOf, src)
	}
	p.Add(pdHoldings, float64(len(hs)), facts.UnitShares, asOf, src)
	if v.State.Equity > 0 {
		p.Add(pdStockPct, value/v.State.Equity*100, facts.UnitPct, asOf, src)
	}

	sort.SliceStable(hs, func(i, j int) bool { return hs[i].weight > hs[j].weight })
	p.AddText(pdTop1, pdName(v, hs[0].code), asOf, src)
	p.Add(pdTop1Pct, hs[0].weight, facts.UnitPct, asOf, src)
	if len(hs) >= 3 {
		p.Add(pdTop3Pct, hs[0].weight+hs[1].weight+hs[2].weight, facts.UnitPct, asOf, src)
	}

	worst := -1
	for i, h := range hs {
		if h.hasCost && h.pnlPct < 0 && (worst < 0 || h.pnlPct < hs[worst].pnlPct) {
			worst = i
		}
	}
	if worst >= 0 {
		p.AddText(pdWorst, pdName(v, hs[worst].code), asOf, src)
		p.Add(pdWorstPct, hs[worst].pnlPct, facts.UnitPct, asOf, src+"（相对持仓成本，含买入费用）")
	}

	var red, yellow []string
	for _, it := range screen {
		name := pdName(v, it.Code)
		switch it.Level {
		case "red":
			red = append(red, name)
		case "yellow":
			yellow = append(yellow, name)
		default:
			continue
		}
		for i, reason := range it.Reasons {
			if i >= 3 {
				break
			}
			// 新闻与公告标题是外部文本：只进 External，由解读生成器包进不可信分隔块。
			p.External = append(p.External, name+" "+reason.Date+" "+screenKindText(reason.Kind)+"："+clipText(reason.Text, 80))
		}
	}
	today := now.In(ds.Shanghai).Format(time.DateOnly)
	ruleSrc := "调仓排雷规则（ST、近 30 天重要负面新闻与公告、减持、解禁、业绩预亏）"
	p.Add(pdRedN, float64(len(red)), facts.UnitShares, today, ruleSrc)
	p.AddText(pdRedNames, strings.Join(red, "、"), today, ruleSrc)
	p.Add(pdYellowN, float64(len(yellow)), facts.UnitShares, today, ruleSrc)
	p.AddText(pdYellowNms, strings.Join(yellow, "、"), today, ruleSrc)

	if st.TradingDays < 20 {
		p.Note("账户运行不满 20 个交易日，收益与回撤主要是噪声，先看集中度与排雷")
	}
	p.Note("持仓按最新收盘价估值；排雷只看本地已入库的新闻、公告与公司事件，没入库的不会被发现")
	p.Note("这里只描述风险与集中度，不判断涨跌，也不替你下单；调仓仍要在本页预览并通过模拟盘风控")
	return p
}

func screenKindText(kind string) string {
	switch kind {
	case "st":
		return "风险警示"
	case "announcement":
		return "公告"
	case "lockup":
		return "解禁"
	case "holder_trade":
		return "股东减持"
	case "earnings_forecast":
		return "业绩预告"
	}
	return "新闻"
}

func pdCite(f facts.Fact) string { return "[" + f.ID + "]" }

// pdPct 写不带符号的百分比（占比恒为正）。
func pdPct(v float64) string { return strconv.FormatFloat(math.Abs(v), 'f', 1, 64) + "%" }

// portfolioDoctorRule 是规则模板（纯函数，单测覆盖）：结论按“高风险排雷 → 过度集中 → 需关注 → 未发现规则风险”取最要紧的一条，
// 要点依次是收益与基准、集中度、浮亏最大、排雷名单。
func portfolioDoctorRule(p *facts.Pack) string {
	get := func(label string) (facts.Fact, bool) {
		for _, f := range p.Facts {
			if f.Label == label {
				return f, true
			}
		}
		return facts.Fact{}, false
	}
	var b strings.Builder
	n, _ := get(pdHoldings)
	red, hasRed := get(pdRedN)
	redNames, _ := get(pdRedNames)
	yellow, hasYellow := get(pdYellowN)
	yellowNames, _ := get(pdYellowNms)
	top1, hasTop1 := get(pdTop1)
	top1Pct, hasTop1Pct := get(pdTop1Pct)
	top3Pct, hasTop3 := get(pdTop3Pct)
	switch {
	case hasRed && red.Value > 0:
		b.WriteString("结论：" + facts.Count(red.Value) + " 只持仓" + pdCite(red) + "触发高风险排雷规则（" + redNames.Text + pdCite(redNames) + "），先核实下方原文再决定怎么处理。")
	case hasTop1Pct && top1Pct.Value >= pdTop1Heavy:
		b.WriteString("结论：第一大持仓" + top1.Text + pdCite(top1) + "占总资产 " + pdPct(top1Pct.Value) + pdCite(top1Pct) + "，持仓偏集中，单只股票的波动会明显影响整个账户。")
	case hasTop3 && top3Pct.Value >= pdTop3Heavy:
		b.WriteString("结论：前三大持仓合计占总资产 " + pdPct(top3Pct.Value) + pdCite(top3Pct) + "，持仓偏集中。")
	case hasYellow && yellow.Value > 0:
		b.WriteString("结论：" + facts.Count(yellow.Value) + " 只持仓" + pdCite(yellow) + "有需要关注的事件（" + yellowNames.Text + pdCite(yellowNames) + "），其余未发现规则风险。")
	default:
		b.WriteString("结论：" + facts.Count(n.Value) + " 只持仓" + pdCite(n) + "都没有触发排雷规则，持仓集中度正常。")
	}
	if ret, ok := get(pdTotalRet); ok {
		b.WriteString("\n- 账户总收益 " + facts.Pct(ret.Value) + pdCite(ret))
		if bench, ok := get(pdBenchRet); ok {
			b.WriteString("，同期沪深300 " + facts.Pct(bench.Value) + pdCite(bench))
		}
		if ex, ok := get(pdExcess); ok {
			if ex.Value >= 0 {
				b.WriteString("，跑赢 " + strconv.FormatFloat(ex.Value, 'f', 2, 64) + " 个百分点" + pdCite(ex))
			} else {
				b.WriteString("，跑输 " + strconv.FormatFloat(-ex.Value, 'f', 2, 64) + " 个百分点" + pdCite(ex))
			}
		}
		if dd, ok := get(pdMaxDD); ok {
			b.WriteString("；最大回撤 " + facts.Pct(dd.Value) + pdCite(dd))
		}
		b.WriteString("。")
	}
	if stock, ok := get(pdStockPct); ok {
		b.WriteString("\n- " + facts.Count(n.Value) + " 只持仓" + pdCite(n) + "市值占总资产 " + pdPct(stock.Value) + pdCite(stock))
		if hasTop1 && hasTop1Pct {
			b.WriteString("；第一大是" + top1.Text + pdCite(top1) + "，占 " + pdPct(top1Pct.Value) + pdCite(top1Pct))
		}
		if hasTop3 {
			b.WriteString("，前三大合计 " + pdPct(top3Pct.Value) + pdCite(top3Pct))
		}
		b.WriteString("。")
	}
	if worst, ok := get(pdWorst); ok {
		if pct, ok := get(pdWorstPct); ok && pct.Value <= pdWorstLoss {
			b.WriteString("\n- 浮亏最大的是" + worst.Text + pdCite(worst) + "，浮动盈亏 " + facts.Pct(pct.Value) + pdCite(pct) + "，回看当初持有它的理由是否还成立。")
		}
	}
	if hasRed && hasYellow && (red.Value > 0 || yellow.Value > 0) {
		b.WriteString("\n- 排雷：高风险 " + facts.Count(red.Value) + " 只" + pdCite(red) + "、需关注 " + facts.Count(yellow.Value) + " 只" + pdCite(yellow) + "，依据是本地入库的新闻、公告与公司事件。")
	} else if hasRed {
		b.WriteString("\n- 排雷：持仓没有触发 ST、负面公告、减持、解禁、业绩预亏等规则。")
	}
	return b.String()
}
