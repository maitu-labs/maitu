package readbar

import "math"

// 风险地图（参考 GPT-6.3 Astra 指标规格第 7 节，MIT License，见 readbar.go 包注释）：只做多。
// 入场 = 信号棒收盘价；止损 = 入场 − ATRMult × ATR；风险 R = 入场 − 止损；目标 1 / 2 = 入场 + Target1R / Target2R × R。
// 按市场取规则（MarketRules）：价格按最小价位取整；仓位 = 账户 × 每笔风险% ÷ R，按最小买入单位（A 股 100 股一手、
// 美股 1 股）向下取整，且不超过账户能买的数量；有涨跌停的市场用入场价当前收算出下一交易日的涨跌停价，
// 止损低于跌停价、目标高于涨停价时给出提示；美股没有涨跌停，不给这些提示。

// RiskSettings 是风险地图参数（设置页可调，零值用默认）。
type RiskSettings struct {
	Account float64 `json:"account"` // 账户规模（元），默认 10 万
	// AccountUSD 是美股账户规模（美元），默认 1 万；美股风险地图按它算仓位（美股不和人民币资产合并，不换汇）。
	AccountUSD float64 `json:"accountUsd"`
	RiskPct    float64 `json:"riskPct"`  // 每笔风险占账户的百分比，默认 1
	ATRMult    float64 `json:"atrMult"`  // 止损距离 = 几倍 ATR，默认 1.5
	Target1R   float64 `json:"target1R"` // 目标 1 = 几倍 R，默认 1.5
	Target2R   float64 `json:"target2R"` // 目标 2 = 几倍 R，默认 3
}

// DefaultRiskSettings 是默认参数（与参考规格一致，账户 10 万元、美股账户 1 万美元、每笔风险 1%）。
func DefaultRiskSettings() RiskSettings {
	return RiskSettings{Account: 100000, AccountUSD: 10000, RiskPct: 1, ATRMult: 1.5, Target1R: 1.5, Target2R: 3}
}

// Normalize 把参数夹到合理范围：缺省或非法时用默认值。
func (s RiskSettings) Normalize() RiskSettings {
	d := DefaultRiskSettings()
	clamp := func(v, lo, hi, def float64) float64 {
		if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
			return def
		}
		return math.Min(hi, math.Max(lo, v))
	}
	s.Account = clamp(s.Account, 1000, 1e10, d.Account)
	s.AccountUSD = clamp(s.AccountUSD, 1000, 1e9, d.AccountUSD)
	s.RiskPct = clamp(s.RiskPct, 0.1, 10, d.RiskPct)
	s.ATRMult = clamp(s.ATRMult, 0.5, 5, d.ATRMult)
	s.Target1R = clamp(s.Target1R, 0.5, 10, d.Target1R)
	s.Target2R = clamp(s.Target2R, 0.5, 20, d.Target2R)
	if s.Target2R <= s.Target1R {
		s.Target2R = math.Min(20, s.Target1R*2)
	}
	return s
}

// LotSize 是 A 股一手的股数。
const LotSize = 100

// MarketRules 是风险地图按市场取的规则（方案 8.6）：A 股一手 100 股、按板块判断涨跌停；美股 1 股、没有涨跌停。
type MarketRules struct {
	LotSize   int     // 最小买入单位（股）；≤0 按 1 股
	LimitRate float64 // 涨跌幅；≤0 不判断涨跌停
	Digits    int     // 价格小数位
}

// CNRules 返回 A 股规则：一手 100 股，limitRate 是板块涨跌幅。
func CNRules(limitRate float64, digits int) MarketRules {
	return MarketRules{LotSize: LotSize, LimitRate: limitRate, Digits: digits}
}

// ForUS 返回按美股账户（美元）算仓位的参数：Account 换成 AccountUSD，其余不变。
func (s RiskSettings) ForUS() RiskSettings {
	s = s.Normalize()
	s.Account = s.AccountUSD
	return s
}

// RiskMap 是一笔只做多计划的价位与仓位。
type RiskMap struct {
	Entry   float64 `json:"entry"`
	ATR     float64 `json:"atr"`
	Stop    float64 `json:"stop"`
	Risk    float64 `json:"risk"` // 每股风险 R = 入场 − 止损
	Target1 float64 `json:"target1"`
	Target2 float64 `json:"target2"`
	// Shares 按每笔风险算出的股数（整手，向下取整）；不够一手时为 0。
	Shares        int     `json:"shares"`
	RiskAmount    float64 `json:"riskAmount"`    // Shares × R
	PositionValue float64 `json:"positionValue"` // Shares × 入场价
	PositionPct   float64 `json:"positionPct"`   // 仓位占账户 %
	CappedByCash  bool    `json:"cappedByCash"`  // 按风险算的股数超过账户能买的，已按账户截断
	// 下一交易日的涨跌停价（以入场价为前收）；不判断涨跌停时为 0。
	LimitUp           float64      `json:"limitUp"`
	LimitDown         float64      `json:"limitDown"`
	StopBelowLimit    bool         `json:"stopBelowLimit"`    // 止损低于下一交易日跌停价：单日跌不到止损，跌停封死时卖不出
	Target1AboveLimit bool         `json:"target1AboveLimit"` // 目标 1 高于下一交易日涨停价：一个交易日内到不了
	Target2AboveLimit bool         `json:"target2AboveLimit"`
	Settings          RiskSettings `json:"settings"`
}

func roundTo(v float64, digits int) float64 {
	s := math.Pow10(digits)
	return math.Round(v*s) / s
}

// BuildRisk 计算 A 股风险地图（一手 100 股）。entry 是不复权收盘价（即前复权序列的最后一根），atr 用同一口径；
// limitRate ≤ 0 时不判断涨跌停；digits 是价格小数位。ATR 缺失、止损不在 0 与入场价之间时返回 nil。
func BuildRisk(entry, atr, limitRate float64, digits int, s RiskSettings) *RiskMap {
	return BuildRiskFor(entry, atr, CNRules(limitRate, digits), s)
}

// BuildRiskFor 按市场规则计算风险地图：仓位按 r.LotSize 向下取整，r.LimitRate ≤ 0 时不给涨跌停价与提示。
func BuildRiskFor(entry, atr float64, r MarketRules, s RiskSettings) *RiskMap {
	s = s.Normalize()
	lot, limitRate, digits := max(r.LotSize, 1), r.LimitRate, r.Digits
	if !(entry > 0) || !ok(atr) || !(atr > 0) {
		return nil
	}
	stop := roundTo(entry-s.ATRMult*atr, digits)
	risk := roundTo(entry-stop, digits)
	if !(stop > 0) || !(risk > 0) {
		return nil
	}
	m := &RiskMap{Entry: entry, ATR: atr, Stop: stop, Risk: risk, Settings: s,
		Target1: roundTo(entry+s.Target1R*risk, digits), Target2: roundTo(entry+s.Target2R*risk, digits)}
	byRisk := int(math.Floor(s.Account*s.RiskPct/100/risk/float64(lot))) * lot
	byCash := int(math.Floor(s.Account/entry/float64(lot))) * lot
	m.Shares = byRisk
	if byCash < byRisk {
		m.Shares, m.CappedByCash = byCash, true
	}
	m.Shares = max(m.Shares, 0)
	m.RiskAmount = roundTo(float64(m.Shares)*risk, 2)
	m.PositionValue = roundTo(float64(m.Shares)*entry, 2)
	m.PositionPct = roundTo(m.PositionValue/s.Account*100, 2)
	if limitRate > 0 {
		m.LimitUp, m.LimitDown = LimitPrices(entry, 1, limitRate, digits)
		m.StopBelowLimit = stop < m.LimitDown
		m.Target1AboveLimit = m.Target1 > m.LimitUp
		m.Target2AboveLimit = m.Target2 > m.LimitUp
	}
	return m
}
