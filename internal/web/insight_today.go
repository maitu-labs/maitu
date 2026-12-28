package web

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"market-thermometer/internal/ai/facts"
	"market-thermometer/internal/ai/insight"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/engine"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
)

// v4 P8：首页“今日一句话”（kind=today_brief，方案 7.2、8.4）。
// subject 是时段：pre 盘前 / live 盘中（含午休）/ post 盘后（含休市日）；不传或传 auto 时按当前北京时间判定。
// 一份事实包结构、三套规则模板：
//   - 盘前：上一交易日回顾 + 今天要盯的事（自选与持仓的公告和异常、今明两天的公司事件）+ 仓位建议；
//   - 盘中：现在市场在做什么（家数、成交额与较上一交易日同一时刻、指数、领涨领跌一级行业）+ 我的股票；
//   - 盘后：今天发生了什么、我的股票表现如何、仓位建议有没有变。
//
// 仓位只复述规则结果（engine.CurrentAdvice，与首页仓位卡同源），不让模型改仓位、不给买卖建议；
// 重要资讯标题只放进不可信块（External），不进事实、不参与数字核对。后台按时段预生成（homeLoop → pregenTodayBrief），
// 用户打开首页时直接读缓存。事实包构建只读。

const (
	todayBriefKind = "today_brief"
	briefPhasePre  = "pre"
	briefPhaseLive = "live"
	briefPhasePost = "post"
)

const briefHolidayNote = "今天休市，市场数据是最近一个交易日的收盘"

var briefPhaseLabel = map[string]string{briefPhasePre: "盘前", briefPhaseLive: "盘中", briefPhasePost: "盘后"}

// 事实标签（规则模板按标签取数；模型看到的也是这些白话标签）。
const (
	tbUp              = "上涨家数"
	tbDown            = "下跌家数"
	tbLimitUp         = "涨停家数"
	tbLimitDown       = "跌停家数"
	tbAmount          = "沪深成交额"
	tbSameChg         = "成交额较上一交易日同一时刻"
	tbFullChg         = "成交额较上一交易日全天"
	tbPrevTotal       = "上一交易日全天成交额"
	tbIndexTag        = "（指数涨跌幅）"
	tbGainTag         = "（领涨一级行业）"
	tbLoseTag         = "（领跌一级行业）"
	tbMine            = "自选和持仓"
	tbFlagged         = "今天有情况的自选和持仓"
	tbFlaggedPrev     = "上一交易日以来有情况的自选和持仓" // 开盘前、休市日：列的是上一交易日的涨跌和之后的消息
	tbStockPctTag     = "（今日涨跌幅）"
	tbStockWhyTag     = "（今天的情况）"
	tbStockWhyPrevTag = "（上一交易日以来的情况）"
	// 开盘前、休市日：报价还是上一交易日的，个股涨跌不写成今天的
	tbStockPctPrevTag = "（上一交易日涨跌幅）"
	briefPrevDay      = "上一交易日"
	tbPnL             = "模拟盘持仓今日盈亏"
	tbPnLPrev         = "模拟盘持仓上一交易日盈亏" // 开盘前、休市日：报价还是上一交易日的
	tbStockWeight     = "模拟盘股票仓位"
	tbAdvice          = "建议仓位（规则结果）"
	tbPrevAdvice      = "上一交易日建议仓位（规则结果）"
	tbTier            = "估值档"
	tbTrack           = "仓位规则回测年化超额"
	tbEventTag        = "（今明两天的公司事件）"
)

func init() {
	registerInsightKind(func(s *Server) insight.Kind {
		return insight.Kind{
			Name: todayBriefKind, Label: "今日一句话", DailyLimit: InsightLimitTodayBrief, Refresh: 90 * time.Minute,
			Instruction: "按说明里的时段写首页“今日一句话”：盘前写上一交易日回顾和今天要先看的事（自选与持仓的公告和异常、今明两天的公司事件、仓位建议）；" +
				"盘中写现在市场在做什么（涨跌家数、成交额与较上一交易日、领涨领跌的一级行业）和我的股票；" +
				"盘后写今天发生了什么、我的股票表现如何、仓位建议有没有变。仓位建议只能照抄事实包里的规则结果，不评论该不该调仓，不给目标价和买卖建议。",
			Subject: func(v string) (string, error) {
				switch v {
				case "", "auto":
					ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
					defer cancel()
					return briefPhaseWithTrades(todayBriefPhaseAt(s.now(), s.tradingDayAt(ctx, s.now())), s.now(), s.home.market.Status().NoTrades), nil
				case briefPhasePre, briefPhaseLive, briefPhasePost:
					return v, nil
				}
				return "", errors.New("今日一句话的 subject 只能是 auto / pre / live / post")
			},
			Build: s.todayBriefPack,
			Rule:  todayBriefRule,
			// v9 L13-A（v7 终审 P2-3）：成交额格、家数格约 1 分钟更新一次，沿用中的 AI 速览不能和它们说反话。
			Outdated: todayBriefOutdated,
			// 周五深夜生成的那份，周六零点后不再沿用：它写的是“今天普跌”“今天有情况的”。
			SameDay: true,
		}
	})
}

// todayBriefPhaseAt：非交易日一律盘后（回顾最近一个交易日）；交易日 9:25 前盘前、15:00 前盘中（午休也算盘中）、之后盘后。
// v7 W1：9:25 集合竞价撮合后市场数据已是今天的，盘前那份“回顾上一交易日”就过时了，从这时起按盘中写（旧的盘前速览不再沿用）。
func todayBriefPhaseAt(now time.Time, tradingDay bool) string {
	if !tradingDay {
		return briefPhasePost
	}
	local := now.In(ds.Shanghai)
	m := local.Hour()*60 + local.Minute()
	switch {
	case m < 9*60+25:
		return briefPhasePre
	case m < 15*60:
		return briefPhaseLive
	}
	return briefPhasePost
}

// briefPhaseWithTrades：9:25–9:30 之间全市场扫描还没扫到今天的成交（noTrades）时仍按盘前写——
// 快照还是上一交易日收盘，不能用盘中模板写成“现在涨多跌少……”。扫到集合竞价的成交后再换成盘中。
func briefPhaseWithTrades(phase string, now time.Time, noTrades bool) string {
	local := now.In(ds.Shanghai)
	if phase == briefPhaseLive && noTrades && local.Hour()*60+local.Minute() < 9*60+30 {
		return briefPhasePre
	}
	return phase
}

// tradingDayAt：周末不是交易日；交易日历读失败时按工作日处理。
func (s *Server) tradingDayAt(ctx context.Context, now time.Time) bool {
	local := now.In(ds.Shanghai)
	if wd := local.Weekday(); wd == time.Saturday || wd == time.Sunday {
		return false
	}
	open, err := s.store.IsTradingDay(ctx, local.Format(time.DateOnly))
	return err != nil || open
}

// ---- 输入与事实包（纯函数，单测覆盖） ----

type briefPct struct {
	Name string
	Pct  float64 // 百分数（2.09 = 2.09%）
}

type briefStock struct {
	Name, Code string
	Pct        *float64 // 百分数；9:15 前的空报价为 nil
	Prev       bool     // Pct 与大涨大跌是上一交易日的
	AsOf       string   // Pct 的报价时刻（2006-01-02 15:04），没有时用“我的今天”的时刻
	Tags       string   // 不带数字的原因词（“大跌、有公告、跌破 20 日线”），完整原因在“我的今天”列表里
}

type briefMine struct {
	Total, Flagged int
	Top            []briefStock // 最要紧的前 3 只
	PnL            *float64     // 元
	PnLAsOf        string       // PnL 的报价时刻
	PnLPrev        bool         // PnL 是上一交易日的（持仓报价都不是今天的）
	StockWeight    *float64     // 0–1
	AsOf           string
}

type briefPosition struct {
	Weight     float64  // 0–1
	PrevWeight *float64 // 上一交易日的规则结果
	Tier       string   // 中文估值档
	Date       string
	Excess     *float64 // 回测年化超额（小数）
	// NoTemp（v7 H3）：最新交易日的温度没算出（缺两维及以上）；NoTempDims 是缺的维度名。仓位建议只按估值档与已有信号。
	NoTemp     bool
	NoTempDims []string
	Baseline   string // 对照基线
	From       string
}

type todayBriefInput struct {
	Phase     string
	AsOf      string // 市场数据时间（2006-01-02 15:04）
	HasMarket bool
	Scan      job.HomeMarketStatus // 缺快照时说明原因
	NoTrades  bool
	Up, Down  int
	LimitUp   int
	LimitDown int
	Amount    float64  // 沪深成交额（元）
	SameChg   *float64 // 较上一交易日同一时刻（百分数）
	PrevTotal float64  // 上一交易日全天（元）
	PrevDay   string
	Final     bool // 扫描在收盘之后：今天的成交额已是全天
	Holiday   bool // 今天休市：市场数据是最近一个交易日的收盘
	IdxAsOf   string
	Indices   []briefPct
	Gainers   []briefPct
	Losers    []briefPct
	Mine      briefMine
	Position  *briefPosition
	Events    []string // 今明两天的公司事件（本地事件日历的结构化字段：“名称 明天 解禁”）
	News      []string // 重要资讯标题（外部不可信）
	Health    []string // 不完整的数据项
}

const (
	briefScanning = "全市场行情还在扫描"
	briefFailed   = "全市场行情读取失败，稍后自动重试"
	briefWaiting  = "全市场行情等待下一轮扫描"
	briefScanSrc  = "通达信全市场扫描"
	briefMineSrc  = "自选、组合与模拟盘（首页“我的”同源）"
	briefPosSrc   = "温度计规则（首页“仓位建议”同源）"
	briefTrackSrc = "温度计回测（信号表现同源）"
)

// todayBriefFacts 把输入压成事实包（纯函数）。
func todayBriefFacts(in todayBriefInput) *facts.Pack {
	p := facts.NewPack(todayBriefKind, in.Phase)
	p.AsOf = in.AsOf
	p.Note("时段：" + briefPhaseLabel[in.Phase])
	if in.HasMarket {
		switch {
		case in.Holiday: // v7 W1：按交易日历判断今天（briefAmountInput），交易日盘前不会是 true
			p.Note(briefHolidayNote)
		case in.NoTrades || in.Phase == briefPhasePre:
			p.Note("今天还没开盘，市场数据是上一交易日收盘")
		}
		p.Add(tbUp, float64(in.Up), facts.UnitCount, in.AsOf, briefScanSrc)
		p.Add(tbDown, float64(in.Down), facts.UnitCount, in.AsOf, briefScanSrc)
		p.Add(tbLimitUp, float64(in.LimitUp), facts.UnitCount, in.AsOf, briefScanSrc)
		p.Add(tbLimitDown, float64(in.LimitDown), facts.UnitCount, in.AsOf, briefScanSrc)
		if in.Amount > 0 {
			p.Add(tbAmount, in.Amount, facts.UnitYuan, in.AsOf, briefScanSrc)
			switch {
			case in.Phase == briefPhasePre || in.NoTrades:
				// 盘前的成交额就是上一交易日的全天，不再和更早一天比。
			case in.Phase == briefPhasePost && in.Final && in.PrevTotal > 0:
				p.Add(tbFullChg, math.Round((in.Amount/in.PrevTotal-1)*1e4)/100, facts.UnitPct, in.AsOf, briefScanSrc+"（与上一交易日 "+in.PrevDay+" 全天比）")
			case in.SameChg != nil:
				p.Add(tbSameChg, *in.SameChg, facts.UnitPct, in.AsOf, briefScanSrc+"（与上一交易日同一时刻比）")
			case in.PrevTotal > 0:
				// 盘中没有可比的分钟曲线：只给上一交易日全天，不拿半天和全天比放量缩量。
				p.Add(tbPrevTotal, in.PrevTotal, facts.UnitYuan, in.PrevDay, "本地日线（上一交易日 "+in.PrevDay+"）")
			}
		}
	}
	for i, q := range in.Indices {
		if i >= 4 {
			break
		}
		p.Add(q.Name+tbIndexTag, q.Pct, facts.UnitPct, in.IdxAsOf, "实时行情（腾讯）")
	}
	const indSrc = "通达信行业板块（全市场扫描汇总）"
	for i, g := range in.Gainers {
		if i < 3 && g.Pct > 0 {
			p.Add(g.Name+tbGainTag, g.Pct, facts.UnitPct, in.AsOf, indSrc)
		}
	}
	for i, g := range in.Losers {
		if i < 3 && g.Pct < 0 {
			p.Add(g.Name+tbLoseTag, g.Pct, facts.UnitPct, in.AsOf, indSrc)
		}
	}
	m := in.Mine
	if m.Total > 0 {
		p.Add(tbMine, float64(m.Total), facts.UnitShares, m.AsOf, briefMineSrc)
		flaggedLabel, whyTag := tbFlagged, tbStockWhyTag
		if in.Phase == briefPhasePre || in.Holiday {
			flaggedLabel, whyTag = tbFlaggedPrev, tbStockWhyPrevTag
		}
		p.Add(flaggedLabel, float64(m.Flagged), facts.UnitShares, m.AsOf, briefMineSrc)
		for i, st := range m.Top {
			if i >= 3 {
				break
			}
			who := st.Name + "（" + st.Code + "）"
			if st.Pct != nil {
				tag := tbStockPctTag
				if st.Prev {
					tag = tbStockPctPrevTag
				}
				p.Add(who+tag, *st.Pct, facts.UnitPct, cmp.Or(st.AsOf, m.AsOf), "实时行情")
			}
			p.AddText(who+whyTag, st.Tags, m.AsOf, briefMineSrc)
		}
		if m.PnL != nil {
			label := tbPnL
			if m.PnLPrev {
				label = tbPnLPrev
			}
			p.Add(label, math.Round(*m.PnL), facts.UnitYuan, cmp.Or(m.PnLAsOf, m.AsOf), "模拟盘持仓（按昨收到现价）")
		}
		if m.StockWeight != nil {
			p.Add(tbStockWeight, math.Round(*m.StockWeight*1000)/10, facts.UnitPct, m.AsOf, "模拟盘股票市值 ÷ 账户总资产")
		}
	}
	if pos := in.Position; pos != nil {
		if pos.NoTemp {
			p.Note(briefNoTempNote(pos.NoTempDims))
		}
		p.Add(tbAdvice, math.Round(pos.Weight*100), facts.UnitPct, pos.Date, briefPosSrc)
		p.AddText(tbTier, pos.Tier, pos.Date, briefPosSrc)
		if pos.PrevWeight != nil {
			p.Add(tbPrevAdvice, math.Round(*pos.PrevWeight*100), facts.UnitPct, pos.Date, briefPosSrc)
		}
		if pos.Excess != nil {
			src := briefTrackSrc
			if pos.Baseline != "" {
				src += "，对照" + pos.Baseline
			}
			if pos.From != "" {
				src += "，" + pos.From + " 起"
			}
			p.Add(tbTrack, math.Round(*pos.Excess*1e4)/100, facts.UnitPP, pos.Date, src)
		} else {
			p.Note("仓位规则的回测战绩暂时没有，建议仓位只作参考")
		}
	}
	for i, e := range in.Events {
		if i >= 4 {
			break
		}
		p.AddText("公司事件"+tbEventTag, e, in.AsOf, "本地事件日历")
	}
	for i, title := range in.News {
		if i >= 5 {
			break
		}
		p.External = append(p.External, clipRunes(strings.TrimSpace(title), 60))
	}
	if len(in.Health) > 0 {
		p.Note("数据健康提示：" + strings.Join(in.Health, "、") + "不完整，相关结论仅供参考")
	}
	if !in.HasMarket {
		note := briefWaiting
		switch {
		case in.Scan.Scanning: // 重试期间仍留着上一轮的错误。
			note = briefScanning
		case in.Scan.LastError != "":
			note = briefFailed
		}
		p.Note(note)
		if m.Total == 0 && in.Position == nil {
			p.Empty, p.Reason = true, note
		}
	}
	return p
}

// ---- 规则模板（纯函数；输出能过 facts.Cite 核对） ----

type briefFacts struct{ p *facts.Pack }

func (b briefFacts) find(label string) (facts.Fact, bool) {
	for _, f := range b.p.Facts {
		if f.Label == label {
			return f, true
		}
	}
	return facts.Fact{}, false
}

// pnl 是持仓盈亏（今天的，或开盘前、休市日上一交易日的）。
func (b briefFacts) pnl() (facts.Fact, bool) {
	if f, ok := b.find(tbPnL); ok {
		return f, true
	}
	return b.find(tbPnLPrev)
}

// flagged 是有情况的只数；prev 为 true 表示按上一交易日以来算（开盘前、休市日）。
func (b briefFacts) flagged() (f facts.Fact, prev bool) {
	if f, ok := b.find(tbFlagged); ok {
		return f, false
	}
	return b.find(tbFlaggedPrev)
}

func (b briefFacts) tagged(tag string) []facts.Fact {
	var out []facts.Fact
	for _, f := range b.p.Facts {
		if strings.HasSuffix(f.Label, tag) {
			out = append(out, f)
		}
	}
	return out
}

// briefAbsPct 写不带符号的百分比（方向用“涨 / 跌”“放量 / 缩量”说）。
func briefAbsPct(v float64) string { return strings.TrimLeft(facts.Pct(v), "+−") }

func briefTone(up, down float64) string {
	switch {
	case up >= 1.5*down && up > 0:
		return "普涨"
	case down >= 1.5*up && down > 0:
		return "普跌"
	case up > down:
		return "涨多跌少"
	case down > up:
		return "跌多涨少"
	}
	return "涨跌互现"
}

// breadthClause：“普涨（上涨 3,120 家[F1]、下跌 1,800 家[F2]）”。
func (b briefFacts) breadthClause() string {
	up, ok1 := b.find(tbUp)
	down, ok2 := b.find(tbDown)
	if !ok1 || !ok2 {
		return ""
	}
	return briefTone(up.Value, down.Value) + "（上涨 " + facts.Count(up.Value) + " 家" + cite(up) + "、下跌 " + facts.Count(down.Value) + " 家" + cite(down) + "）"
}

// amountClause：“沪深成交额 1.71 万亿元[F5]，较上一交易日同一时刻放量 8.20%[F6]”。
func (b briefFacts) amountClause() string {
	amount, ok := b.find(tbAmount)
	if !ok {
		return ""
	}
	out := "沪深成交额 " + facts.Money(amount.Value) + cite(amount)
	word := func(v float64) string {
		if v < 0 {
			return "缩量"
		}
		return "放量"
	}
	if f, ok := b.find(tbSameChg); ok {
		out += "，较上一交易日同一时刻" + word(f.Value) + " " + briefAbsPct(f.Value) + cite(f)
	} else if f, ok := b.find(tbFullChg); ok {
		out += "，较上一交易日全天" + word(f.Value) + " " + briefAbsPct(f.Value) + cite(f)
	} else if f, ok := b.find(tbPrevTotal); ok {
		out += "（上一交易日全天 " + facts.Money(f.Value) + cite(f) + "）"
	}
	return out
}

func (b briefFacts) industryPoint() string {
	var gain, lose []string
	for _, f := range b.tagged(tbGainTag) {
		gain = append(gain, strings.TrimSuffix(f.Label, tbGainTag)+" "+facts.Pct(f.Value)+cite(f))
	}
	for _, f := range b.tagged(tbLoseTag) {
		lose = append(lose, strings.TrimSuffix(f.Label, tbLoseTag)+" "+facts.Pct(f.Value)+cite(f))
	}
	var parts []string
	if len(gain) > 0 {
		parts = append(parts, "领涨 "+strings.Join(gain, "、"))
	}
	if len(lose) > 0 {
		parts = append(parts, "领跌 "+strings.Join(lose, "、"))
	}
	if len(parts) == 0 {
		return ""
	}
	return "行业：" + strings.Join(parts, "；") + "。"
}

func (b briefFacts) indexPoint() string {
	var idx []string
	for _, f := range b.tagged(tbIndexTag) {
		idx = append(idx, strings.TrimSuffix(f.Label, tbIndexTag)+" "+facts.Pct(f.Value)+cite(f))
	}
	if len(idx) == 0 {
		return ""
	}
	return "指数：" + strings.Join(idx, "，") + "。"
}

// stockList：“贵州茅台 −6.10%[F9]（大跌、有公告[F10]）、…”。
func (b briefFacts) stockList() string {
	var parts []string
	for _, why := range append(b.tagged(tbStockWhyTag), b.tagged(tbStockWhyPrevTag)...) {
		who := strings.TrimSuffix(strings.TrimSuffix(why.Label, tbStockWhyTag), tbStockWhyPrevTag)
		name := who
		if i := strings.Index(who, "（"); i > 0 {
			name = who[:i]
		}
		part := name
		if pct, ok := b.find(who + tbStockPctTag); ok {
			part += " " + facts.Pct(pct.Value) + cite(pct)
		} else if pct, ok := b.find(who + tbStockPctPrevTag); ok {
			part += " " + briefPrevDay + " " + facts.Pct(pct.Value) + cite(pct)
		}
		parts = append(parts, part+"（"+why.Text+cite(why)+"）")
	}
	return strings.Join(parts, "、")
}

// minePoint：“我的股票：自选和持仓 12 只[F7]里有 2 只今天有情况[F8]：…”。
func (b briefFacts) minePoint(phase string, withPnL bool) string {
	total, ok := b.find(tbMine)
	if !ok {
		return ""
	}
	flagged, prev := b.flagged()
	since := "今天"
	if prev && phase != briefPhasePre {
		since = briefPrevDay + "以来" // 休市日
	}
	head := "我的股票：自选和持仓 " + facts.Count(total.Value) + " 只" + cite(total)
	var out string
	if flagged.Value <= 0 {
		when := since
		if phase == briefPhasePre {
			when = "昨晚到今晨"
		}
		out = head + when + "都没有需要留意的情况" + cite(flagged)
	} else {
		when := since
		if phase == briefPhasePre {
			when = "" // 开盘前列的是上一交易日的涨跌和昨晚以来的消息
		}
		out = head + "里" + when + "有情况的 " + facts.Count(flagged.Value) + " 只" + cite(flagged)
		if list := b.stockList(); list != "" {
			out += "：" + list
		}
	}
	if pnl, ok := b.pnl(); ok && withPnL {
		sign := ""
		if pnl.Value > 0 {
			sign = "+"
		}
		out += "；" + pnl.Label + " " + sign + facts.Money(pnl.Value) + cite(pnl)
	}
	return out + "。"
}

// briefNoTempNote（v7 H3）：温度没算出那天的说明（不带数字，不参与核对）；规则版与 AI 都照这句写，不编温度。
func briefNoTempNote(dims []string) string {
	if len(dims) == 0 {
		return "今天的温度没算出，仓位建议按估值档与已有信号"
	}
	return "今天的温度没算出（缺" + strings.Join(dims, "、") + "），仓位建议按估值档与已有信号"
}

// positionPoint 只复述规则结果：“仓位建议 60%[F12]（估值合理[F13]），与上一交易日相同[F14]；回测年化超额 +1.20 个百分点[F15]”。
func (b briefFacts) positionPoint() string {
	adv, ok := b.find(tbAdvice)
	if !ok {
		return ""
	}
	out := "仓位建议（规则）" + facts.Count(adv.Value) + "%" + cite(adv)
	if tier, ok := b.find(tbTier); ok {
		out += "（估值" + tier.Text + cite(tier) + "）"
	}
	if prev, ok := b.find(tbPrevAdvice); ok {
		if math.Abs(prev.Value-adv.Value) < 0.5 {
			out += "，与上一交易日相同" + cite(prev)
		} else {
			out += "，上一交易日为 " + facts.Count(prev.Value) + "%" + cite(prev)
		}
	}
	if w, ok := b.find(tbStockWeight); ok {
		out += "；你的模拟盘股票仓位 " + strings.TrimLeft(facts.Signed(w.Value, 1), "+") + "%" + cite(w)
	}
	if tr, ok := b.find(tbTrack); ok {
		out += "；这条规则回测年化超额 " + facts.Signed(tr.Value, 2) + " 个百分点" + cite(tr)
	}
	for _, n := range b.p.Notes {
		if strings.HasPrefix(n, "今天的温度没算出") {
			out += "；" + n
		}
	}
	return out + "。"
}

func (b briefFacts) eventPoint() string {
	var evs []string
	for _, f := range b.tagged(tbEventTag) {
		evs = append(evs, f.Text+cite(f))
	}
	if len(evs) == 0 {
		return ""
	}
	return "公司事件：" + strings.Join(evs, "；") + "。"
}

func (b briefFacts) healthNote() bool {
	for _, n := range b.p.Notes {
		if strings.HasPrefix(n, "数据健康提示") {
			return true
		}
	}
	return false
}

func (b briefFacts) scanNote() string {
	for _, n := range b.p.Notes {
		switch n {
		case briefScanning, briefFailed:
			return n
		}
	}
	return briefWaiting
}

// todayBriefRule：一句结论 + 最多 3 条要点（数据不全时再加一条提示）。
func todayBriefRule(p *facts.Pack) string {
	b := briefFacts{p}
	phase := p.Subject
	breadth, amount := b.breadthClause(), b.amountClause()
	market := strings.Join(nonEmpty(breadth, amount), "；")
	var head string
	var points []string
	switch phase {
	case briefPhasePre:
		if market != "" {
			head = "盘前回顾：上一交易日" + market
		} else {
			head = "盘前：" + b.scanNote()
		}
		if flagged, _ := b.flagged(); flagged.Value > 0 {
			head += "；你的自选和持仓里有情况的 " + facts.Count(flagged.Value) + " 只" + cite(flagged) + "，先看它们"
		}
		points = nonEmpty(b.minePoint(phase, true), b.eventPoint(), b.positionPoint(), b.industryPoint(), b.indexPoint())
	case briefPhaseLive:
		if market != "" {
			head = "现在" + market
		} else {
			head = "盘中：" + b.scanNote()
		}
		points = nonEmpty(b.industryPoint(), b.minePoint(phase, true), b.indexPoint(), b.positionPoint())
	default:
		day := "今天"
		for _, n := range p.Notes {
			if n == briefHolidayNote {
				day = "最近一个交易日"
			}
		}
		if market != "" {
			head = day + market
		} else {
			head = "收盘后：" + b.scanNote()
		}
		if pnl, ok := b.pnl(); ok {
			sign := ""
			if pnl.Value > 0 {
				sign = "+"
			}
			head += "；你的" + pnl.Label + " " + sign + facts.Money(pnl.Value) + cite(pnl)
		}
		points = nonEmpty(b.minePoint(phase, false), b.positionPoint(), b.industryPoint(), b.indexPoint())
	}
	if len(points) > 3 {
		points = points[:3]
	}
	if b.healthNote() {
		points = append(points, "部分数据不完整，结论仅供参考，详见“依据”。")
	}
	lines := []string{"结论：" + head + "。"}
	for _, pt := range points {
		lines = append(lines, "- "+pt)
	}
	return strings.Join(lines, "\n")
}

// todayBriefOutdated：生成当时的事实和最新事实方向相反——放量变缩量（或反过来），或涨多跌少变跌多涨少。
// 持仓盈亏还要核对有无报价、上一交易日与今日的切换，以及盘后正式日线订正的金额。
func todayBriefOutdated(used []facts.Fact, current *facts.Pack) bool {
	value := func(list []facts.Fact, label string) (float64, bool) {
		for _, f := range list {
			if f.Label == label {
				return f.Value, true
			}
		}
		return 0, false
	}
	for _, label := range []string{tbPnL, tbPnLPrev} {
		was, had := value(used, label)
		now, has := value(current.Facts, label)
		if had != has || current.Subject == briefPhasePost && was != now {
			return true
		}
	}
	for _, label := range []string{tbSameChg, tbFullChg} {
		was, ok1 := value(used, label)
		now, ok2 := value(current.Facts, label)
		if ok1 && ok2 && was*now < 0 {
			return true
		}
	}
	upWas, ok1 := value(used, tbUp)
	downWas, ok2 := value(used, tbDown)
	upNow, ok3 := value(current.Facts, tbUp)
	downNow, ok4 := value(current.Facts, tbDown)
	// 缺行情时用当前扫描状态，恢复后也不再沿用缺行情时写的摘要。
	return !ok1 || !ok2 || !ok3 || !ok4 || (upWas-downWas)*(upNow-downNow) < 0
}

func nonEmpty(xs ...string) []string {
	out := make([]string, 0, len(xs))
	for _, x := range xs {
		if x != "" {
			out = append(out, x)
		}
	}
	return out
}

// ---- 取数（只读） ----

// briefAmountInput 填今日速览的成交额对比：与今日页指数带同一份（homeAmountFor），休市日是最近一个交易日全天较它的上一交易日全天。
// v7 W1：
//   - 开盘头 5 分钟（9:30–9:35）不写较上一交易日同一时刻：分钟曲线一分钟一点，首分钟的比例是假缩量（12-21 09:30 写成“缩量 58.52%”）；
//   - “今天休市”看今天是不是交易日，不看行情快照的日期：周末扫过一轮后，周一盘前的快照日期还是周日，以前因此写成休市。
func (s *Server) briefAmountInput(in *todayBriefInput, snap *job.HomeMarketSnapshot, noTrades bool) {
	a := s.homeAmountFor(snap)
	in.Amount = a.Today
	if r, ok := a.Change(); ok && a.Comparable && !noTrades && !amountWarmup(snap.AsOf) {
		v := math.Round(r*1e4) / 100
		in.SameChg = &v
	}
	in.PrevTotal, in.PrevDay = a.PrevTotal, a.PrevDay
	in.Final = a.Final
	in.Holiday = !s.isTradingToday() // 服务一直开着时，周六的快照还是周五收盘那一轮，也要认出今天休市
}

// isTradingToday：今天（北京时间）是不是交易日。只读（lastTradingDayOnOrBefore 不写交易日历）；日历读失败时按交易日处理，
// 宁可写“还没开盘”也不误报休市。
func (s *Server) isTradingToday() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	local := s.now().In(ds.Shanghai)
	today := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, ds.Shanghai)
	last, ok := s.lastTradingDayOnOrBefore(ctx, today)
	return !ok || last.Equal(today)
}

// amountWarmup 报告扫描时刻是否落在开盘头 5 分钟（9:30–9:35，北京时间）：这段时间成交额较上一交易日同一时刻的比例不可信。
// 今日页指数带（todayModel.ts 的 amountCompareShort）用同一个窗口写“开盘统计中”。
func amountWarmup(asOf time.Time) bool {
	local := asOf.In(ds.Shanghai)
	m := local.Hour()*60 + local.Minute()
	return m >= 9*60+30 && m < 9*60+35
}

// todayBriefPack 组“今日一句话”的事实包：首页全市场扫描、指数、一级行业、我的今天、仓位建议与战绩、重要资讯标题、数据健康。
func (s *Server) todayBriefPack(ctx context.Context, phase string) (*facts.Pack, error) {
	s.startHome()
	in := todayBriefInput{Phase: phase}
	now := s.now()
	local := now.In(ds.Shanghai)
	maxAge := time.Minute
	if isCNTradingSession(now) {
		maxAge = 10 * time.Second
	}
	// 与市场带一样，等指数请求结束再读扫描状态，避免断网时一直显示请求前的状态。
	indices, idxAt, _ := s.indexQuotes(ctx, maxAge)
	st := s.home.market.Status()
	if snap := st.Snapshot; snap != nil {
		in.HasMarket, in.NoTrades = true, st.NoTrades
		in.AsOf = snap.AsOf.In(ds.Shanghai).Format("2006-01-02 15:04")
		b := snap.Breadth
		in.Up, in.Down, in.LimitUp, in.LimitDown = b.Up, b.Down, b.LimitUp, b.LimitDown
		s.briefAmountInput(&in, snap, st.NoTrades)
	} else {
		in.Scan = st
		in.Holiday = !s.isTradingToday()
		s.home.market.Kick()
	}
	if len(indices) > 0 {
		in.IdxAsOf = in.AsOf
		if !idxAt.IsZero() {
			in.IdxAsOf = idxAt.In(ds.Shanghai).Format("2006-01-02 15:04")
		}
		for _, q := range indices {
			if q.Price > 0 && q.PreClose > 0 {
				in.Indices = append(in.Indices, briefPct{Name: q.Name, Pct: pct2(q.Pct)})
			}
		}
	}
	if cloud, err := s.marketCloudSummary(ctx, 3); err == nil && cloud.Available {
		for _, g := range cloud.TopGainers {
			in.Gainers = append(in.Gainers, briefPct{Name: g.Name, Pct: g.PctPct})
		}
		for _, g := range cloud.TopLosers {
			in.Losers = append(in.Losers, briefPct{Name: g.Name, Pct: g.PctPct})
		}
	}
	if md, err := s.loadMyDay(ctx); err == nil && md != nil {
		in.Mine, in.Events = briefMineFrom(md)
	}
	in.Position = s.briefPositionInput(ctx)
	if news, err := s.store.News(ctx, store.NewsQuery{MinImportance: 2, SinceTS: dayStartMS(local), Limit: 5, Collapse: "cluster"}); err == nil {
		for _, n := range news {
			if t := strings.TrimSpace(n.Title); t != "" {
				in.News = append(in.News, t)
			}
		}
	}
	if health := s.cachedDataHealth(ctx); health.Problems > 0 {
		for _, d := range health.Domains {
			if d.Status != "ok" && d.Status != "disabled" && !d.Syncing && !d.Minor && len(in.Health) < 4 {
				in.Health = append(in.Health, d.Label)
			}
		}
	}
	return todayBriefFacts(in), nil
}

// briefMineFrom 从“我的今天”取前 3 只有情况的股票（已按严重程度排序）与今明两天的公司事件。
func briefMineFrom(md *mydayResponse) (briefMine, []string) {
	m := briefMine{Total: md.Counts["mine"], Flagged: md.Counts["flagged"], AsOf: clockMinute(md.AsOf)}
	var events []string
	for _, row := range md.Rows {
		if row.Flagged && len(m.Top) < 3 {
			prev := quoteDayBefore(row.QuoteTime, md.AsOf)
			st := briefStock{Name: row.Name, Code: row.Code, Tags: reasonWords(row.Reasons, prev), Prev: prev}
			if len(row.QuoteTime) >= 16 {
				st.AsOf = row.QuoteTime[:16]
			}
			if st.Name == "" {
				st.Name = row.Code
			}
			if row.Pct != nil && !preOpenQuoteTime(row.QuoteTime) && !row.NoTrade {
				v := pct2(*row.Pct)
				st.Pct = &v
			}
			m.Top = append(m.Top, st)
		}
		for _, r := range row.Reasons {
			if r.Kind == "event" && r.Sev >= 2 && len(events) < 4 {
				name := row.Name
				if name == "" {
					name = row.Code
				}
				events = append(events, name+" "+r.Text)
			}
		}
	}
	if h := md.Holdings; h.Available && h.Count > 0 {
		m.PnL = h.DayPnL
		m.PnLPrev = holdQuotesPast(md)
		if t := latestHoldQuote(md); len(t) >= 16 {
			m.PnLAsOf = t[:16]
		}
		if holdQuotesWaiting(md) {
			m.PnL = nil // 今天还没有行情，不写“今日盈亏 0 元”
		}
	}
	m.StockWeight = md.Holdings.StockWeight
	return m, events
}

// latestHoldQuote 是持仓行里最新的报价时刻（YYYY-MM-DD HH:MM:SS），都没有时为空。
func latestHoldQuote(md *mydayResponse) string {
	latest := ""
	for _, row := range md.Rows {
		if row.Group == mydayGroupHold {
			latest = max(latest, row.QuoteTime)
		}
	}
	return latest
}

// preOpenQuoteTime 报告一份报价（YYYY-MM-DD HH:MM:SS）是不是集合竞价（9:15）之前的空报价：行情源 9:10 左右换到今天，
// 价格还是昨收、涨跌和成交量全是 0。前端同一条规则：web/src/preOpenQuote.ts 的 isPreOpenQuote，改一处要一起改。
func preOpenQuoteTime(t string) bool {
	return len(t) >= 16 && t[11:16] < "09:15"
}

// quoteDayBefore 报告报价的日期早于 asOf（RFC3339，北京时间）那一天；没有报价时间时为 false。
func quoteDayBefore(quoteTime, asOf string) bool {
	return len(quoteTime) >= 10 && len(asOf) >= 10 && quoteTime[:10] < asOf[:10]
}

// holdQuotesWaiting 看持仓里最新的一条报价：是空报价就还没有今天的盈亏（前端 todayModel.ts 的 holdingsWaiting 同一口径）。
func holdQuotesWaiting(md *mydayResponse) bool {
	return preOpenQuoteTime(latestHoldQuote(md))
}

// holdQuotesPast 报告持仓的报价是不是都早于今天（开盘前、休市日拿到的是上一交易日收盘）；行上没有报价时间时按今天算。
func holdQuotesPast(md *mydayResponse) bool {
	return quoteDayBefore(latestHoldQuote(md), md.AsOf)
}

// reasonWords 把原因标签压成不带数字的词（“大跌、有公告、跌破 20 日线”）：数字都在事实里另有出处，
// 一句话里引用原因时不再重复数字，避免核对不过。
// prev：涨跌是上一交易日的（开盘前、休市日），大涨大跌前面写明。
func reasonWords(rs []mydayReason, prev bool) string {
	seen := map[string]bool{}
	var out []string
	add := func(w string) {
		if w != "" && !seen[w] && len(out) < 3 {
			seen[w] = true
			out = append(out, w)
		}
	}
	for _, r := range rs {
		switch r.Kind {
		case "move":
			w := strings.TrimSpace(strings.TrimRight(r.Text, "0123456789.% "))
			if prev && w != "" {
				w = briefPrevDay + w
			}
			add(w)
		case "alert":
			add("告警触发")
		case "unusual":
			add("盘中异动")
		case "news":
			if strings.HasPrefix(r.Text, "公告") {
				add("有公告")
			} else {
				add("有相关资讯")
			}
		case "ma":
			add(r.Text) // “跌破 20 日线”：均线周期不参与数字核对
		case "volume":
			add("放量")
		case "event":
			add(strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(r.Text, "今天"), "明天")))
		}
	}
	return strings.Join(out, "、")
}

// clockMinute：RFC3339 → “2006-01-02 15:04”。
func clockMinute(at string) string {
	if t, err := time.Parse(time.RFC3339, at); err == nil {
		return t.In(ds.Shanghai).Format("2006-01-02 15:04")
	}
	return at
}

var briefTierLabel = map[string]string{engine.TierCheap: "便宜", engine.TierFair: "合理", engine.TierExpensive: "昂贵"}

// briefPositionInput：当前与上一交易日的仓位建议（engine.CurrentAdvice，与首页仓位卡同一规则）和回测战绩。
// 估值档未知时返回 nil（不给仓位，与首页一致）。
func (s *Server) briefPositionInput(ctx context.Context) *briefPosition {
	p, err := s.store.ActiveParams(ctx, s.now())
	if err != nil {
		return nil
	}
	// v4 P18（复评 P2-4）：仓位这一段只取决于日线级数据，与 /api/overview 同一个数据版本缓存（首页 bundle 里它曾是最慢的一项）。
	version := s.overviewVersion(p.Version(), ds.LatestFinalDate(s.now()))
	if v, ok := s.briefPosCache.get(version); ok {
		return v
	}
	out := s.computeBriefPosition(ctx, p)
	s.briefPosCache.put(version, out)
	return out
}

func (s *Server) computeBriefPosition(ctx context.Context, p engine.Params) *briefPosition {
	days, err := s.store.Scores(ctx, market.CN.ID, p.Version(), "", "")
	if err != nil || len(days) == 0 {
		return nil
	}
	var events []engine.Event
	if raws, err := s.store.Events(ctx, market.CN.ID, p.Version()); err == nil {
		for _, raw := range raws {
			var e engine.Event
			if json.Unmarshal(raw, &e) == nil {
				events = append(events, e)
			}
		}
	}
	advice, ok := engine.CurrentAdvice(days, events, p.Position)
	if !ok {
		return nil
	}
	last := days[len(days)-1]
	out := &briefPosition{Weight: advice.Weight, Tier: briefTierLabel[advice.Tier], Date: last.Date}
	if engine.NoScore(last) {
		out.NoTemp, out.NoTempDims = true, engine.MissingDims(last, p.Weights)
	}
	if out.Tier == "" {
		out.Tier = advice.Tier
	}
	if n := len(days); n > 1 {
		cut := days[n-1].Date
		var prevEvents []engine.Event
		for _, e := range events {
			if e.Date < cut {
				prevEvents = append(prevEvents, e)
			}
		}
		sort.SliceStable(prevEvents, func(i, j int) bool { return prevEvents[i].Date < prevEvents[j].Date })
		if prev, ok := engine.CurrentAdvice(days[:n-1], prevEvents, p.Position); ok {
			w := prev.Weight
			out.PrevWeight = &w
		}
	}
	if res, reason := s.thermometerBacktest(ctx); reason == "" {
		if bt, _ := positionBacktest(res); bt != nil {
			x := bt.Excess
			out.Excess, out.From = &x, bt.From
			if bt.Baseline != nil {
				out.Baseline = bt.Baseline.Label
			}
		}
	}
	return out
}

// ---- 后台按时段预生成 ----

// todayBriefSlots：每个交易日在这些时刻（北京时间，分钟）各预生成一次，共 5 次，配合 90 分钟的沿用间隔不超过每日上限 6 次。
var todayBriefSlots = []int{9*60 + 5, 10 * 60, 11*60 + 35, 14 * 60, 15*60 + 10}

const todayBriefSlotWindow = 30 // 时刻之后 30 分钟内还没生成就补上（服务刚启动、上一轮还在排队）

type todayBriefSchedule struct {
	mu   sync.Mutex
	done map[string]bool // 日期|时刻
	day  string
	open bool // day 是否交易日
}

// todayBriefDue 返回 now 落在哪个预生成时刻的窗口里（时刻 key 与时段）；不在任何窗口里时 ok=false。纯函数。
func todayBriefDue(now time.Time) (key, phase string, ok bool) {
	local := now.In(ds.Shanghai)
	if wd := local.Weekday(); wd == time.Saturday || wd == time.Sunday {
		return "", "", false
	}
	m := local.Hour()*60 + local.Minute()
	for _, slot := range todayBriefSlots {
		if m >= slot && m < slot+todayBriefSlotWindow {
			return local.Format(time.DateOnly) + "|" + time.Date(0, 1, 1, slot/60, slot%60, 0, 0, time.UTC).Format("15:04"),
				todayBriefPhaseAt(now, true), true
		}
	}
	return "", "", false
}

// pregenTodayBrief 在 homeLoop 里每 3 秒调一次：落在预生成窗口、配置了模型、今天是交易日、这个时刻还没排过队时，
// 先 Peek（不调模型），缓存里没有可沿用的 AI 版（Pending）才排队生成。每个时刻最多一次。
func (s *Server) pregenTodayBrief(now time.Time) {
	key, phase, ok := todayBriefDue(now)
	phase = briefPhaseWithTrades(phase, now, s.home.market.Status().NoTrades)
	if !ok || s.ai == nil || !s.ai.Status().EffectiveConfigured {
		return
	}
	c := &s.home.brief
	c.mu.Lock()
	if c.done[key] {
		c.mu.Unlock()
		return
	}
	if c.done == nil || c.day != key[:10] {
		c.done, c.day = map[string]bool{}, key[:10]
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		c.open = s.tradingDayAt(ctx, now)
		cancel()
	}
	c.done[key] = true
	open := c.open
	c.mu.Unlock()
	if !open {
		return
	}
	s.goBackground(func(ctx context.Context) {
		svc := s.insights()
		in, err := svc.Peek(ctx, todayBriefKind, phase)
		if err == nil && in.Pending {
			svc.Enqueue(todayBriefKind, phase)
		}
	})
}
