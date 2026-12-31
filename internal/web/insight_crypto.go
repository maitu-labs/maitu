package web

import (
	"context"
	"errors"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"market-thermometer/internal/ai/facts"
	"market-thermometer/internal/ai/insight"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
)

// v4 P15：加密“永续与资金费率”页的一句话解读（方案 7.8、8.4）：资金费率与多空比说明了什么。
//
// subject = 交易对[:交易所]，例如 BTCUSDT:okx；不写交易所时取永续配置里的第一个。
// 事实包只读本地库（job.LoadCryptoDerivatives，与页面图表同一份数据），规则版与 AI 版用同一份事实。
// 只描述多空双方谁在付费、谁更拥挤，不判断涨跌（不写偏多 / 偏空、利好 / 利空，不进信号战绩）。

const (
	// InsightLimitCryptoNote 是“资金费率与多空比说明了什么”的默认每日模型调用上限（设置页可调）。
	InsightLimitCryptoNote = 20

	cryptoDerivDays = 7

	cdFundingAnnual = "最新资金费率（年化）"
	cdFundingRate   = "最新单期资金费率"
	cdFundingPos    = "近 7 天资金费率为正的期数"
	cdFundingAll    = "近 7 天资金费率期数"
	cdLSR           = "最新多空账户比"
	cdLongPct       = "多头账户占比"
	cdLSRPrev       = "24h 前多空账户比"
	cdOIUSD         = "最新持仓量（美元）"
	cdOIChange      = "持仓量 24h 变化"
	cdBasis         = "最新基差率（永续相对现货）"
	cdSignal        = "已触发的共振信号"
	// v8-G5
	cdTaker  = "最新主动买卖比"
	cdTopPos = "最新大户持仓多空比"
)

// fundingAnnualHot 与 job 里“杠杆过热”的资金费率门槛一致（年化 30%）。
const fundingAnnualHot = 30.0

var cryptoSubjectRe = regexp.MustCompile(`^([A-Z0-9]{2,15}USDT)(?::(okx|binance))?$`)

func init() {
	registerInsightKind(func(s *Server) insight.Kind {
		return insight.Kind{
			Name: "crypto_derivatives", Label: "资金费率与多空比解读", DailyLimit: InsightLimitCryptoNote, Refresh: 30 * time.Minute,
			Instruction: "用白话解释这个永续合约的资金费率、多空账户比、持仓量与基差说明了什么：现在是做多的一方在付钱还是做空的一方在付钱、" +
				"哪一方更拥挤、持仓量是在增加还是减少；有主动买卖比、大户持仓多空比时顺带说是主动买盘还是主动卖盘占优、大户多空持仓谁多；只描述仓位拥挤程度，不判断涨跌，不写偏多、偏空、看多、看空、利好、利空，" +
				"单期费率和年化只取有效结算，不从历史统计推断当前付费方向或拥挤程度。不给开仓或平仓建议；时间写成“24h”“近 7 天”，不要写“N 小时”。",
			Subject:  s.cryptoDerivSubject,
			Build:    s.cryptoDerivPack,
			Rule:     cryptoDerivRule,
			Outdated: cryptoDerivOutdated,
		}
	})
}

// cryptoDerivSubject 规范化 subject：交易对大写，缺交易所时补上永续配置里的第一个（没有配置时用 okx）。
func (s *Server) cryptoDerivSubject(v string) (string, error) {
	sym, ven, hasVenue := strings.Cut(strings.TrimSpace(v), ":")
	norm := strings.ToUpper(sym)
	if hasVenue {
		norm += ":" + strings.ToLower(ven)
	}
	m := cryptoSubjectRe.FindStringSubmatch(norm)
	if m == nil {
		return "", errors.New("资金费率解读的 subject 须为交易对加可选交易所，例如 BTCUSDT:okx")
	}
	symbol, venue := m[1], strings.ToLower(m[2])
	if venue == "" {
		venue = "okx"
		if c := s.opt.Crypto; c != nil {
			if vs := c.PerpConfig().Venues; len(vs) > 0 {
				venue = vs[0]
			}
		}
	}
	return symbol + ":" + venue, nil
}

func cryptoVenueName(v string) string {
	if v == "binance" {
		return "币安"
	}
	return "OKX"
}

// cryptoDerivPack 组事实包（只读本地库）。永续没开、品种不在监控里或还没同步到数据时返回 Empty 并说明怎么补。
func (s *Server) cryptoDerivPack(ctx context.Context, subject string) (*facts.Pack, error) {
	symbol, venue, _ := strings.Cut(subject, ":")
	p := facts.NewPack("crypto_derivatives", subject)
	c := s.opt.Crypto
	perp := c.PerpConfig()
	switch {
	case c == nil || !perp.Enabled:
		p.Empty, p.Reason = true, "永续合约行情还没开启：点本页的“开启永续合约行情”或右上角“交易所与代理”，几分钟后就有资金费率与多空比"
		return p, nil
	case !slices.Contains(perp.Symbols, symbol):
		p.Empty, p.Reason = true, symbol+" 不在永续监控品种里：在右上角“交易所与代理”里加上它"
		return p, nil
	case !slices.Contains(perp.Venues, venue):
		p.Empty, p.Reason = true, "永续数据交易所里没有 "+cryptoVenueName(venue)+"：在右上角“交易所与代理”里打开它"
		return p, nil
	}
	d, err := job.LoadCryptoDerivatives(ctx, s.store, venue, symbol, perp.OIPeriod, cryptoDerivDays, s.now())
	if err != nil {
		return nil, err
	}
	return cryptoDerivFacts(d, s.now()), nil
}

func cryptoAsOf(ms int64) string {
	if ms <= 0 {
		return ""
	}
	return time.UnixMilli(ms).In(ds.Shanghai).Format("2006-01-02 15:04")
}

// valueAt 返回不晚于 t 的最后一个点的下标；没有返回 -1。
func valueAt(n int, at func(int) int64, t int64) int {
	idx := -1
	for i := 0; i < n; i++ {
		if at(i) <= t {
			idx = i
		}
	}
	return idx
}

// cryptoDerivFacts 把合约指标聚合结果转成事实包（纯函数，单测覆盖）。
func cryptoDerivFacts(d job.CryptoDerivatives, now time.Time) *facts.Pack {
	p := facts.NewPack("crypto_derivatives", d.Symbol+":"+d.Venue)
	venue := cryptoVenueName(d.Venue)
	src := venue + " 永续 · 本地同步"
	if d.Settled == nil && len(d.Funding) == 0 && len(d.LSR) == 0 && len(d.OI) == 0 {
		p.Empty, p.Reason = true, "还没有同步到 "+d.Symbol+" 的资金费率与多空比，等下一轮永续同步（通常几分钟）"
		return p
	}
	p.AsOf = now.In(ds.Shanghai).Format("2006-01-02 15:04")
	if last := d.Settled; last != nil {
		at := cryptoAsOf(last.T)
		if last.Annualized != nil {
			p.Add(cdFundingAnnual, *last.Annualized*100, facts.UnitPct, at, src+"（按实测结算间隔折算）")
		}
		p.Add(cdFundingRate, last.Rate*100, facts.UnitPct, at, src)
		p.Note("结算时间（北京时间）" + at)
		p.Note("资金费率为正：做多的一方按期付钱给做空的一方，说明做多的人更多、更愿意付费；为负则相反")
	} else {
		p.Note("暂无有效结算，不能判断当前付费方向和拥挤程度")
	}
	if n := len(d.Funding); n > 0 {
		at := cryptoAsOf(d.Funding[n-1].T)
		pos := 0
		for _, f := range d.Funding {
			if f.Rate > 0 {
				pos++
			}
		}
		p.Add(cdFundingPos, float64(pos), facts.UnitTimes, at, src)
		p.Add(cdFundingAll, float64(n), facts.UnitTimes, at, src)
	} else {
		p.Note("还没有资金费率数据")
	}
	if n := len(d.LSR); n > 0 {
		last := d.LSR[n-1]
		at := cryptoAsOf(last.T)
		p.Add(cdLSR, last.Ratio, facts.UnitNone, at, src+"（多头账户数 / 空头账户数）")
		if last.LongPct != nil {
			p.Add(cdLongPct, *last.LongPct*100, facts.UnitPct, at, src)
		}
		if i := valueAt(n, func(i int) int64 { return d.LSR[i].T }, last.T-24*time.Hour.Milliseconds()); i >= 0 && i < n-1 {
			p.Add(cdLSRPrev, d.LSR[i].Ratio, facts.UnitNone, cryptoAsOf(d.LSR[i].T), src)
		}
	} else {
		p.Note("这家交易所没有多空账户比数据")
	}
	// v8-G5：只取未过期的序列（LoadCryptoDerivatives 已按 6 小时规则筛过）；没有就不写，不补说明。
	if n := len(d.Taker); n > 0 {
		last := d.Taker[n-1]
		p.Add(cdTaker, last.Ratio, facts.UnitNone, cryptoAsOf(last.T), src+"（主动买入量 / 主动卖出量）")
	}
	if n := len(d.TopPosition); n > 0 {
		last := d.TopPosition[n-1]
		p.Add(cdTopPos, last.Ratio, facts.UnitNone, cryptoAsOf(last.T), src+"（大户多头持仓 / 空头持仓）")
	}
	if n := len(d.OI); n > 0 {
		last := d.OI[n-1]
		at := cryptoAsOf(last.T)
		if last.OIUSD > 0 {
			p.Add(cdOIUSD, last.OIUSD, "美元", at, src)
		}
		if i := valueAt(n, func(i int) int64 { return d.OI[i].T }, last.T-24*time.Hour.Milliseconds()); i >= 0 && i < n-1 && d.OI[i].OIUSD > 0 && last.OIUSD > 0 {
			p.Add(cdOIChange, (last.OIUSD/d.OI[i].OIUSD-1)*100, facts.UnitPct, at, src)
		}
	}
	if n := len(d.Basis); n > 0 {
		last := d.Basis[n-1]
		p.Add(cdBasis, last.BasisPct*100, facts.UnitPct, cryptoAsOf(last.T), src+"（同一交易所 1 小时收盘价）")
	}
	var fired []string
	for _, sig := range d.Signals {
		if d.Settled != nil && sig.Status == "triggered" {
			fired = append(fired, signalName(sig.Kind))
		}
	}
	if len(fired) > 0 {
		p.AddText(cdSignal, strings.Join(fired, "、"), p.AsOf, "共振信号规则（资金费率、持仓量、基差同时满足）")
	}
	p.Note("这里只描述多空双方的仓位拥挤程度，不判断涨跌")
	return p
}

func signalName(kind string) string {
	switch kind {
	case "overheat":
		return "杠杆过热"
	case "freeze":
		return "冰点"
	}
	return kind
}

func cdCite(f facts.Fact) string { return "[" + f.ID + "]" }

// cdRate 写资金费率：单期费率常见量级是 0.01%，保留 4 位小数。
func cdRate(v float64) string { return facts.Signed(v, 4) + "%" }

// cdAbs 写不带符号的小数（比值、占比、金额恒为正）。
func cdAbs(v float64, decimals int) string {
	return strconv.FormatFloat(math.Abs(v), 'f', decimals, 64)
}

func cdRatio(v float64) string { return cdAbs(v, 2) }

func cdUSD(v float64) string {
	switch {
	case v >= 1e8:
		return cdAbs(v/1e8, 2) + " 亿美元"
	case v >= 1e4:
		return cdAbs(v/1e4, 2) + " 万美元"
	}
	return facts.Count(v) + " 美元"
}

// 结算或触发信号变化时，刷新窗口内改用最新规则摘要，不沿用旧 AI 结论。
func cryptoDerivOutdated(used []facts.Fact, current *facts.Pack) bool {
	previous := &facts.Pack{Facts: used}
	for _, label := range []string{cdFundingRate, cdFundingAnnual, cdSignal} {
		a, had := findFact(previous, label)
		b, has := findFact(current, label)
		if had != has || a.Value != b.Value || a.Text != b.Text || label == cdFundingRate && a.AsOf != b.AsOf {
			return true
		}
	}
	return false
}

// cryptoDerivRule 是规则模板（纯函数，单测覆盖）：先说谁在付费、哪边更拥挤，再列多空比、持仓量、基差与共振信号。
func cryptoDerivRule(p *facts.Pack) string {
	get := func(label string) (facts.Fact, bool) { return findFact(p, label) }
	var b strings.Builder
	rate, hasRate := get(cdFundingRate)
	annual, hasAnnual := get(cdFundingAnnual)
	all, hasHistory := get(cdFundingAll)
	switch {
	case hasRate:
		b.WriteString("结论：最新资金费率 " + cdRate(rate.Value) + cdCite(rate))
		if hasAnnual {
			b.WriteString("，折合年化 " + facts.Pct(annual.Value) + cdCite(annual))
		}
		switch {
		case math.Abs(rate.Value) < 0.001:
			b.WriteString("，接近零，多空双方大致平衡。")
		case rate.Value > 0 && hasAnnual && annual.Value >= fundingAnnualHot:
			b.WriteString("，做多的一方在付高价费用，多头明显拥挤。")
		case rate.Value > 0:
			b.WriteString("，做多的一方在付钱给做空的一方，多头略多。")
		default:
			b.WriteString("，做空的一方在付钱给做多的一方，空头更拥挤。")
		}
	case hasHistory:
		b.WriteString("结论：资金费率暂无有效结算，仅列历史统计。")
	default:
		b.WriteString("结论：还没有资金费率数据，先看多空账户比与持仓量。")
	}
	if pos, ok := get(cdFundingPos); ok && hasHistory {
		b.WriteString("\n- 近 7 天 " + facts.Count(all.Value) + " 期" + cdCite(all) + "资金费率里有 " + facts.Count(pos.Value) + " 期" + cdCite(pos) + "为正。")
	}
	if lsr, ok := get(cdLSR); ok {
		b.WriteString("\n- 多空账户比 " + cdRatio(lsr.Value) + cdCite(lsr))
		if long, ok := get(cdLongPct); ok {
			b.WriteString("，多头账户占 " + cdAbs(long.Value, 1) + "%" + cdCite(long))
		}
		switch {
		case lsr.Value > 1:
			b.WriteString("，开多的账户多于开空的账户")
		case lsr.Value < 1:
			b.WriteString("，开空的账户多于开多的账户")
		default:
			b.WriteString("，多空账户数相当")
		}
		if prev, ok := get(cdLSRPrev); ok {
			b.WriteString("；24h 前是 " + cdRatio(prev.Value) + cdCite(prev))
		}
		b.WriteString("。")
	}
	if tk, ok := get(cdTaker); ok {
		b.WriteString("\n- 主动买卖比 " + cdRatio(tk.Value) + cdCite(tk))
		// 规则版不写“买入 / 卖出”字样（与资金费率解读同一口径），说成主动买盘 / 卖盘。
		switch {
		case math.Round(tk.Value*100) > 100:
			b.WriteString("，主动买盘占优")
		case math.Round(tk.Value*100) < 100:
			b.WriteString("，主动卖盘占优")
		}
		b.WriteString("。")
	}
	if tp, ok := get(cdTopPos); ok {
		b.WriteString("\n- 大户持仓多空比 " + cdRatio(tp.Value) + cdCite(tp))
		switch {
		case math.Round(tp.Value*100) > 100:
			b.WriteString("，大户多头持仓多于空头持仓")
		case math.Round(tp.Value*100) < 100:
			b.WriteString("，大户空头持仓多于多头持仓")
		}
		b.WriteString("。")
	}
	if oi, ok := get(cdOIUSD); ok {
		b.WriteString("\n- 持仓量 " + cdUSD(oi.Value) + cdCite(oi))
		if chg, ok := get(cdOIChange); ok {
			b.WriteString("，24h 变化 " + facts.Pct(chg.Value) + cdCite(chg))
			switch {
			case chg.Value >= 10:
				b.WriteString("，新开仓明显增加。")
			case chg.Value <= -10:
				b.WriteString("，大量仓位离场。")
			default:
				b.WriteString("，变化不大。")
			}
		} else {
			b.WriteString("。")
		}
	}
	if basis, ok := get(cdBasis); ok {
		b.WriteString("\n- 基差率 " + cdRate(basis.Value) + cdCite(basis))
		if basis.Value >= 0 {
			b.WriteString("，永续比现货贵（升水）。")
		} else {
			b.WriteString("，永续比现货便宜（贴水）。")
		}
	}
	if sig, ok := get(cdSignal); ok {
		b.WriteString("\n- 已触发共振信号：" + sig.Text + cdCite(sig) + "，图表上方有触发条件。")
	}
	return b.String()
}
