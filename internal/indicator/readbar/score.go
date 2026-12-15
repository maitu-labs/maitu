package readbar

import "fmt"

// 五因子透明评分（只做多）：趋势、动量、力度、量能、大周期（周线），各 0–20，合计 0–100。
// 打分规则移植自 GPT-6.3 Astra 指标规格第 5 节“做多分数”（MIT License，见 readbar.go 包注释），大周期改用周线。
// 每个因子给出得分与逐条原因，前端悬停展示；任一输入缺失时 Complete=false（缺失项按 0 分计并写明原因），
// 不完整的分数不参与“上穿阈值”的设置判断。

// 因子键。
const (
	FactorTrend    = "trend"
	FactorMomentum = "momentum"
	FactorStrength = "strength"
	FactorVolume   = "volume"
	FactorHTF      = "htf"
)

// Factor 是一项因子的得分与原因。
type Factor struct {
	Key     string   `json:"key"`
	Name    string   `json:"name"`
	Score   int      `json:"score"`
	Max     int      `json:"max"`
	Reasons []string `json:"reasons"`
	// Missing 为 true 表示这一项有输入缺失（暖机不足或缺开高低 / 成交量）。
	Missing bool `json:"missing,omitempty"`
}

// Score 是五因子做多分数。
type Score struct {
	Total    int      `json:"total"`
	Factors  []Factor `json:"factors"`
	Complete bool     `json:"complete"`
}

func longScore(p *Point, o Options) Score {
	ind, c := p.Ind, p.Candle
	s := Score{Complete: true}
	add := func(f Factor) {
		f.Max = 20
		if f.Reasons == nil {
			f.Reasons = []string{}
		}
		s.Total += f.Score
		if f.Missing {
			s.Complete = false
		}
		s.Factors = append(s.Factors, f)
	}
	cmp := func(ok bool, pts int, yes, no string) (int, string) {
		if ok {
			return pts, fmt.Sprintf("%s +%d", yes, pts)
		}
		return 0, no
	}

	// 趋势：EMA 快 > 中 +7；中 > 慢 +7；收盘 > 快均线 +6。
	trend := Factor{Key: FactorTrend, Name: "趋势"}
	if ind.EMAFast == nil || ind.EMAMid == nil || ind.EMASlow == nil {
		trend.Missing = true
		trend.Reasons = append(trend.Reasons, fmt.Sprintf("日线不足 %d 根，EMA%d 还没算出来", o.EMASlow, o.EMASlow))
	} else {
		f, m, sl := *ind.EMAFast, *ind.EMAMid, *ind.EMASlow
		for _, it := range []struct {
			ok      bool
			pts     int
			yes, no string
		}{
			{f > m, 7, fmt.Sprintf("EMA%d 在 EMA%d 上方", o.EMAFast, o.EMAMid), fmt.Sprintf("EMA%d 不在 EMA%d 上方", o.EMAFast, o.EMAMid)},
			{m > sl, 7, fmt.Sprintf("EMA%d 在 EMA%d 上方", o.EMAMid, o.EMASlow), fmt.Sprintf("EMA%d 不在 EMA%d 上方", o.EMAMid, o.EMASlow)},
			{c.Close > f, 6, fmt.Sprintf("收盘在 EMA%d 上方", o.EMAFast), fmt.Sprintf("收盘不在 EMA%d 上方", o.EMAFast)},
		} {
			pts, why := cmp(it.ok, it.pts, it.yes, it.no)
			trend.Score += pts
			trend.Reasons = append(trend.Reasons, why)
		}
	}
	add(trend)

	// 动量：RSI > 50 +10（RSI ≥ 超买线时只 +4）；MACD 柱 > 0 +5；柱子上行 +5。
	mom := Factor{Key: FactorMomentum, Name: "动量"}
	if ind.RSI == nil {
		mom.Missing = true
		mom.Reasons = append(mom.Reasons, "RSI 还没算出来")
	} else {
		r := *ind.RSI
		switch {
		case r >= o.RSIOverbought:
			mom.Score += 4
			mom.Reasons = append(mom.Reasons, fmt.Sprintf("RSI %.0f 进入超买区（≥%.0f），只 +4", r, o.RSIOverbought))
		case r > 50:
			mom.Score += 10
			mom.Reasons = append(mom.Reasons, fmt.Sprintf("RSI %.0f 高于 50 +10", r))
		default:
			mom.Reasons = append(mom.Reasons, fmt.Sprintf("RSI %.0f 不高于 50", r))
		}
	}
	if ind.MACDHist == nil || ind.MACDHistRising == nil {
		mom.Missing = true
		mom.Reasons = append(mom.Reasons, "MACD 柱还没算出来")
	} else {
		pts, why := cmp(*ind.MACDHist > 0, 5, "MACD 柱在零轴上方", "MACD 柱不在零轴上方")
		mom.Score += pts
		mom.Reasons = append(mom.Reasons, why)
		pts, why = cmp(*ind.MACDHistRising, 5, "MACD 柱比上一根高", "MACD 柱没有比上一根高")
		mom.Score += pts
		mom.Reasons = append(mom.Reasons, why)
	}
	add(mom)

	// 力度：DI+ > DI− +10；同时 ADX ≥ 趋势阈值再 +10。
	str := Factor{Key: FactorStrength, Name: "力度"}
	if ind.DIPlus == nil || ind.DIMinus == nil || ind.ADX == nil {
		str.Missing = true
		str.Reasons = append(str.Reasons, "DMI / ADX 还没算出来（需要连续完整的开高低）")
	} else {
		up := *ind.DIPlus > *ind.DIMinus
		pts, why := cmp(up, 10, fmt.Sprintf("DI+ %.0f 高于 DI− %.0f", *ind.DIPlus, *ind.DIMinus), fmt.Sprintf("DI+ %.0f 不高于 DI− %.0f", *ind.DIPlus, *ind.DIMinus))
		str.Score += pts
		str.Reasons = append(str.Reasons, why)
		switch {
		case up && *ind.ADX >= o.ADXTrend:
			str.Score += 10
			str.Reasons = append(str.Reasons, fmt.Sprintf("ADX %.0f ≥ %.0f，趋势有力度 +10", *ind.ADX, o.ADXTrend))
		default:
			str.Reasons = append(str.Reasons, fmt.Sprintf("ADX %.0f（DI+ 领先且 ADX ≥ %.0f 才加分）", *ind.ADX, o.ADXTrend))
		}
	}
	add(str)

	// 量能：阳线且相对量 ≥ 1.5 得 20；阳线且 ≥ 1.0 得 12；阳线但低于均量得 6；否则 0。
	vol := Factor{Key: FactorVolume, Name: "量能"}
	switch {
	case c.Direction == "":
		vol.Missing = true
		vol.Reasons = append(vol.Reasons, "当天缺开高低，看不出阴阳")
	case c.Direction != "bull":
		vol.Reasons = append(vol.Reasons, "不是阳线，量能不加分")
	case c.RelVol == nil:
		vol.Missing = true
		vol.Score = 6
		vol.Reasons = append(vol.Reasons, "阳线，但相对成交量缺失，按低于均量计 +6")
	case *c.RelVol >= 1.5:
		vol.Score = 20
		vol.Reasons = append(vol.Reasons, fmt.Sprintf("阳线放量（%.2f 倍 %d 日均量）+20", *c.RelVol, o.VolLen))
	case *c.RelVol >= 1.0:
		vol.Score = 12
		vol.Reasons = append(vol.Reasons, fmt.Sprintf("阳线，成交量 %.2f 倍 %d 日均量 +12", *c.RelVol, o.VolLen))
	default:
		vol.Score = 6
		vol.Reasons = append(vol.Reasons, fmt.Sprintf("阳线但缩量（%.2f 倍 %d 日均量）+6", *c.RelVol, o.VolLen))
	}
	add(vol)

	// 大周期：上一根已收盘周线在周线 EMA 上方 20；持平或数据不足 10；下方 0。
	h := Factor{Key: FactorHTF, Name: "大周期"}
	switch ind.HTFBias {
	case HTFUp:
		h.Score = 20
		h.Reasons = append(h.Reasons, fmt.Sprintf("上一根周线（%s）收在 %d 周 EMA 上方 +20", ind.HTFWeek, o.HTFEMALen))
	case HTFDown:
		h.Reasons = append(h.Reasons, fmt.Sprintf("上一根周线（%s）收在 %d 周 EMA 下方", ind.HTFWeek, o.HTFEMALen))
	case HTFFlat:
		h.Score = 10
		h.Reasons = append(h.Reasons, fmt.Sprintf("上一根周线（%s）与 %d 周 EMA 持平 +10", ind.HTFWeek, o.HTFEMALen))
	default:
		h.Score = 10
		h.Reasons = append(h.Reasons, fmt.Sprintf("已收盘周线不足 %d 根，按中性计 +10", o.HTFEMALen))
	}
	add(h)
	return s
}
