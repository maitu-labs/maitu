// Package readbar 是“K 线读盘”的纯函数实现：对已收盘的日 K 逐根给出 K 线解剖、形态、摆动结构、行情状态、
// 相对成交量、周线偏向与五因子透明评分。不读库、不联网；输出与输入逐根对齐，每根只用它自己及以前的数据
// （摆动高低点要等右侧 5 根收盘才确认，周线只用上一根已收盘的周线），所以截掉后面的 K 线不会改变前面的结果。
//
// 规则移植自 GPT-6.3 Astra 指标规格（docs/SPECIFICATION.md、docs/PACKET_SCHEMA.md，
// https://github.com/Allencake/tradingview-indicator-for-GPT-6.3-ASTRA ，MIT License，Copyright (c) 2026 roan-maverick），
// 用 Go 重写并按 A 股日线调整：大周期用周线（取上一根已收盘的周线）；缺开高低、停牌、暖机不足时输出 null 而不是 0 或 50；
// 一字板（最高 = 最低）记为 FLAT，各占比为 null；涨跌停由调用方按不复权价判断后传入；
// ATR 百分位按 ATR / 收盘价排名（日线上价格水平变化大，绝对 ATR 不可比）。
package readbar

import (
	"fmt"
	"math"
	"time"
)

// Bar 是一根已收盘的日 K。价格须同一复权口径（建议前复权：最后一根等于真实价格）。
type Bar struct {
	Date  string  `json:"date"` // YYYY-MM-DD
	Open  float64 `json:"open"` // ≤0 表示当天缺开高低（只有收盘价）
	High  float64 `json:"high"`
	Low   float64 `json:"low"`
	Close float64 `json:"close"`
	// Volume 是与价格同口径换算后的成交量（股）；≤0 表示缺失。
	Volume float64 `json:"volume"`
	// LimitUp / LimitDown：收盘价触及涨停 / 跌停（调用方按不复权价与板块涨跌幅判断）。
	LimitUp   bool `json:"limitUp,omitempty"`
	LimitDown bool `json:"limitDown,omitempty"`
	// OpenLimitUp：开盘价就在涨停价（含一字涨停），按开盘价买不进；LockedLimitDown：最高价不高于跌停价（全天封在跌停），
	// 卖不出。只有回测用，由 Adjust 按不复权价判断。
	OpenLimitUp     bool `json:"-"`
	LockedLimitDown bool `json:"-"`
}

func (b Bar) hasOHLC() bool { return b.Open > 0 && b.High > 0 && b.Low > 0 && b.Close > 0 }

// Options 是参数（零值用默认，默认值与参考规格一致）。
type Options struct {
	EMAFast, EMAMid, EMASlow int     // 20 / 50 / 200
	SlopeLen                 int     // 慢均线斜率回看，5
	RSILen                   int     // 14
	RSIOverbought            float64 // 75
	ADXLen                   int     // 14
	ADXTrend                 float64 // 20
	VolLen                   int     // 20
	ATRLen                   int     // 14
	ATRPctLen                int     // 100
	HighVolPct               float64 // 90
	SwingLen                 int     // 5
	HTFEMALen                int     // 周线 EMA 长度，50
	Recent                   int     // 最近 K 线根数，5
	Threshold                int     // 设置分数阈值，70
}

func (o Options) norm() Options {
	def := func(v *int, d int) {
		if *v <= 0 {
			*v = d
		}
	}
	deff := func(v *float64, d float64) {
		if *v <= 0 {
			*v = d
		}
	}
	def(&o.EMAFast, 20)
	def(&o.EMAMid, 50)
	def(&o.EMASlow, 200)
	def(&o.SlopeLen, 5)
	def(&o.RSILen, 14)
	deff(&o.RSIOverbought, 75)
	def(&o.ADXLen, 14)
	deff(&o.ADXTrend, 20)
	def(&o.VolLen, 20)
	def(&o.ATRLen, 14)
	def(&o.ATRPctLen, 100)
	deff(&o.HighVolPct, 90)
	def(&o.SwingLen, 5)
	def(&o.HTFEMALen, 50)
	def(&o.Recent, 5)
	def(&o.Threshold, 70)
	return o
}

// 形态（按参考规格的判断顺序，命中第一个即上报）。
const (
	PatternFlat             = "FLAT"
	PatternBullishEngulfing = "BULLISH_ENGULFING"
	PatternBearishEngulfing = "BEARISH_ENGULFING"
	PatternDoji             = "DOJI"
	PatternHammer           = "HAMMER"
	PatternShootingStar     = "SHOOTING_STAR"
	PatternBullishMarubozu  = "BULLISH_MARUBOZU"
	PatternBearishMarubozu  = "BEARISH_MARUBOZU"
	PatternInsideBar        = "INSIDE_BAR"
	PatternOutsideBar       = "OUTSIDE_BAR"
	PatternWideRangeBull    = "WIDE_RANGE_BULL"
	PatternWideRangeBear    = "WIDE_RANGE_BEAR"
	PatternNone             = "NONE"
)

// 行情状态（先命中先生效）。
const (
	RegimeHighVol   = "HIGH_VOLATILITY"
	RegimeTrendUp   = "TREND_UP"
	RegimeTrendDown = "TREND_DOWN"
	RegimeRange     = "RANGE"
)

// 结构偏向、结构事件、均线排列、斜率、周线偏向。
const (
	Bullish   = "BULLISH"
	Bearish   = "BEARISH"
	Mixed     = "MIXED"
	BreakUp   = "BREAK_UP"
	BreakDown = "BREAK_DOWN"
	EventNone = "NONE"
	Rising    = "RISING"
	Falling   = "FALLING"
	Flat      = "FLAT"
	HTFUp     = "UP"
	HTFDown   = "DOWN"
	HTFFlat   = "FLAT"
	HTFNA     = "N/A"
)

// Candle 是一根 K 线的解剖。缺开高低的日子只有 Close / ChangePct，其余为 null。
type Candle struct {
	Date      string   `json:"date"`
	Open      *float64 `json:"open"`
	High      *float64 `json:"high"`
	Low       *float64 `json:"low"`
	Close     float64  `json:"close"`
	Volume    *float64 `json:"volume"`
	Direction string   `json:"direction,omitempty"` // bull | bear | flat；缺开盘价时为空
	// 占振幅的百分比（0–100）；振幅为 0（一字板）或缺开高低时为 null。
	BodyPct      *float64 `json:"bodyPct"`
	UpperWickPct *float64 `json:"upperWickPct"`
	LowerWickPct *float64 `json:"lowerWickPct"`
	// ClosePosPct：收盘在当日振幅中的位置，0 = 收在最低，100 = 收在最高。
	ClosePosPct *float64 `json:"closePosPct"`
	RangeATR    *float64 `json:"rangeAtr"`  // 振幅 / ATR
	RangePct    *float64 `json:"rangePct"`  // 振幅 / 前收 × 100
	ChangePct   *float64 `json:"changePct"` // 收盘相对前收，%
	GapPct      *float64 `json:"gapPct"`    // 开盘相对前收，%
	PrevHigh    *float64 `json:"prevHigh"`
	PrevLow     *float64 `json:"prevLow"`
	// 收盘高于前一根最高 / 低于前一根最低；前一根缺开高低时为 null。
	ClosedAbovePrevHigh *bool    `json:"closedAbovePrevHigh"`
	ClosedBelowPrevLow  *bool    `json:"closedBelowPrevLow"`
	Pattern             string   `json:"pattern,omitempty"` // 判断不了（缺数据）时为空
	RelVol              *float64 `json:"relVol"`            // 成交量 / 20 日均量（含当根）
	LimitUp             bool     `json:"limitUp,omitempty"`
	LimitDown           bool     `json:"limitDown,omitempty"`
	OneWord             bool     `json:"oneWord,omitempty"` // 一字板：最高 = 最低
}

// Level 是一个确认的摆动点。
type Level struct {
	Price float64 `json:"price"`
	Date  string  `json:"date"`
}

// Structure 是摆动结构（左右各 SwingLen 根确认的枢轴）。
type Structure struct {
	Bias          string `json:"bias,omitempty"` // BULLISH | BEARISH | MIXED；摆动点不足两对时为空
	Event         string `json:"event"`          // BREAK_UP | BREAK_DOWN | NONE
	SwingHigh     *Level `json:"swingHigh"`
	SwingLow      *Level `json:"swingLow"`
	PrevSwingHigh *Level `json:"prevSwingHigh"`
	PrevSwingLow  *Level `json:"prevSwingLow"`
}

// Indicators 是这根 K 收盘时的指标值。
type Indicators struct {
	EMAFast        *float64 `json:"emaFast"`
	EMAMid         *float64 `json:"emaMid"`
	EMASlow        *float64 `json:"emaSlow"`
	Stack          string   `json:"stack,omitempty"`     // BULLISH（快 > 中 > 慢）| BEARISH | MIXED
	SlowSlope      string   `json:"slowSlope,omitempty"` // RISING | FALLING | FLAT
	RSI            *float64 `json:"rsi"`
	MACDHist       *float64 `json:"macdHist"`
	MACDHistRising *bool    `json:"macdHistRising"`
	DIPlus         *float64 `json:"diPlus"`
	DIMinus        *float64 `json:"diMinus"`
	ADX            *float64 `json:"adx"`
	ATR            *float64 `json:"atr"`
	ATRPct         *float64 `json:"atrPct"` // ATR / 收盘价在近 ATRPctLen 根里的百分位（0–100）
	// HTF 是周线偏向：上一根已收盘周线的收盘价对比周线 EMA。
	HTFBias  string   `json:"htfBias"`
	HTFClose *float64 `json:"htfClose"`
	HTFEMA   *float64 `json:"htfEma"`
	HTFWeek  string   `json:"htfWeek,omitempty"` // 所用周线最后一个交易日
}

// Point 是一根 K 的完整读盘结果。
type Point struct {
	Candle    Candle     `json:"candle"`
	Ind       Indicators `json:"indicators"`
	Structure Structure  `json:"structure"`
	Regime    string     `json:"regime,omitempty"` // 指标暖机不足时为空
	Score     Score      `json:"score"`
	// Setup：做多分数向上穿越阈值，且行情不是下降趋势、不是高波动（两根分数都完整时才判断）。
	Setup bool `json:"setup"`
}

func fp(x float64) *float64 {
	if !ok(x) {
		return nil
	}
	return &x
}

func bp(b bool) *bool { return &b }

// Series 逐根计算读盘结果，与 bars 等长对齐。bars 须按日期升序、只含已收盘的日 K。
func Series(bars []Bar, opt Options) []Point {
	o := opt.norm()
	n := len(bars)
	out := make([]Point, n)
	if n == 0 {
		return out
	}
	closes, highs, lows, vols := make([]float64, n), make([]float64, n), make([]float64, n), make([]float64, n)
	for i, b := range bars {
		closes[i], highs[i], lows[i], vols[i] = b.Close, nan, nan, nan
		if b.hasOHLC() {
			highs[i], lows[i] = b.High, b.Low
		}
		if b.Volume > 0 {
			vols[i] = b.Volume
		}
	}
	emaF, emaM, emaS := emaSMA(closes, o.EMAFast), emaSMA(closes, o.EMAMid), emaSMA(closes, o.EMASlow)
	rsiV := rsi(closes, o.RSILen)
	hist := macdHist(closes)
	diP, diM, adx := dmi(highs, lows, closes, o.ADXLen)
	atr := rma(trueRange(highs, lows, closes), o.ATRLen)
	// A 股化：ATR 百分位按 ATR / 收盘价排名（参考规格用 ATR 绝对值）。日线上 100 根内价格可能翻倍，
	// 绝对 ATR 会随价格同比例变大，持续上涨的股票会被误判为高波动。
	atrRel := make([]float64, n)
	for i := range atrRel {
		atrRel[i] = nan
		if ok(atr[i]) && closes[i] > 0 {
			atrRel[i] = atr[i] / closes[i]
		}
	}
	atrPct := percentRank(atrRel, o.ATRPctLen)
	volAvg := sma(vols, o.VolLen)
	htf := weeklyBias(bars, o.HTFEMALen)
	sw := swings(bars, o.SwingLen)

	for i, b := range bars {
		p := &out[i]
		var prev *Bar
		if i > 0 {
			prev = &bars[i-1]
		}
		p.Candle = anatomy(b, prev, atr[i])
		if ok(vols[i]) && ok(volAvg[i]) && volAvg[i] > 0 {
			p.Candle.RelVol = fp(vols[i] / volAvg[i])
		}
		ind := &p.Ind
		ind.EMAFast, ind.EMAMid, ind.EMASlow = fp(emaF[i]), fp(emaM[i]), fp(emaS[i])
		if ok(emaF[i]) && ok(emaM[i]) && ok(emaS[i]) {
			switch {
			case emaF[i] > emaM[i] && emaM[i] > emaS[i]:
				ind.Stack = Bullish
			case emaF[i] < emaM[i] && emaM[i] < emaS[i]:
				ind.Stack = Bearish
			default:
				ind.Stack = Mixed
			}
		}
		slopeOK := i >= o.SlopeLen && ok(emaS[i]) && ok(emaS[i-o.SlopeLen])
		if slopeOK {
			switch {
			case emaS[i] > emaS[i-o.SlopeLen]:
				ind.SlowSlope = Rising
			case emaS[i] < emaS[i-o.SlopeLen]:
				ind.SlowSlope = Falling
			default:
				ind.SlowSlope = Flat
			}
		}
		ind.RSI, ind.MACDHist = fp(rsiV[i]), fp(hist[i])
		if i > 0 && ok(hist[i]) && ok(hist[i-1]) {
			ind.MACDHistRising = bp(hist[i] > hist[i-1])
		}
		ind.DIPlus, ind.DIMinus, ind.ADX = fp(diP[i]), fp(diM[i]), fp(adx[i])
		ind.ATR, ind.ATRPct = fp(atr[i]), fp(atrPct[i])
		ind.HTFBias, ind.HTFClose, ind.HTFEMA, ind.HTFWeek = htf[i].bias, fp(htf[i].close), fp(htf[i].ema), htf[i].week

		// 行情状态：按规格顺序，ATR 百分位、慢均线斜率与 ADX 都有值时才判断。
		if ok(atrPct[i]) && slopeOK && ok(adx[i]) {
			switch {
			case atrPct[i] >= o.HighVolPct:
				p.Regime = RegimeHighVol
			case b.Close > emaS[i] && emaS[i] > emaS[i-o.SlopeLen] && adx[i] >= o.ADXTrend:
				p.Regime = RegimeTrendUp
			case b.Close < emaS[i] && emaS[i] < emaS[i-o.SlopeLen] && adx[i] >= o.ADXTrend:
				p.Regime = RegimeTrendDown
			default:
				p.Regime = RegimeRange
			}
		}
		p.Structure = sw[i]
		p.Score = longScore(p, o)
		if i > 0 {
			cur, before := p.Score, out[i-1].Score
			p.Setup = cur.Complete && before.Complete && cur.Total >= o.Threshold && before.Total < o.Threshold &&
				p.Regime != "" && p.Regime != RegimeTrendDown && p.Regime != RegimeHighVol
		}
	}
	return out
}

// anatomy 是 K 线解剖与形态（参考规格第 8 节）。
func anatomy(b Bar, prev *Bar, atr float64) Candle {
	c := Candle{Date: b.Date, Close: b.Close, LimitUp: b.LimitUp, LimitDown: b.LimitDown}
	if b.Volume > 0 {
		c.Volume = fp(b.Volume)
	}
	if prev != nil && prev.Close > 0 {
		c.ChangePct = fp((b.Close/prev.Close - 1) * 100)
	}
	if !b.hasOHLC() {
		return c
	}
	c.Open, c.High, c.Low = fp(b.Open), fp(b.High), fp(b.Low)
	switch {
	case b.Close > b.Open:
		c.Direction = "bull"
	case b.Close < b.Open:
		c.Direction = "bear"
	default:
		c.Direction = "flat"
	}
	rng := b.High - b.Low
	body := math.Abs(b.Close - b.Open)
	up := b.High - math.Max(b.Open, b.Close)
	dn := math.Min(b.Open, b.Close) - b.Low
	if rng > 0 {
		c.BodyPct = fp(body / rng * 100)
		c.UpperWickPct = fp(up / rng * 100)
		c.LowerWickPct = fp(dn / rng * 100)
		c.ClosePosPct = fp((b.Close - b.Low) / rng * 100)
	} else {
		c.OneWord = true
	}
	if ok(atr) && atr > 0 {
		c.RangeATR = fp(rng / atr)
	}
	prevOK := prev != nil && prev.hasOHLC()
	if prev != nil && prev.Close > 0 {
		c.GapPct = fp((b.Open/prev.Close - 1) * 100)
		c.RangePct = fp(rng / prev.Close * 100)
	}
	if prevOK {
		c.PrevHigh, c.PrevLow = fp(prev.High), fp(prev.Low)
		c.ClosedAbovePrevHigh = bp(b.Close > prev.High)
		c.ClosedBelowPrevLow = bp(b.Close < prev.Low)
	}
	c.Pattern = pattern(b, prev, prevOK, atr)
	return c
}

// pattern 按规格顺序判断形态；需要前一根开高低或 ATR 而缺失时返回空串（判断不了，不编值）。
func pattern(b Bar, prev *Bar, prevOK bool, atr float64) string {
	o, h, l, c := b.Open, b.High, b.Low, b.Close
	rng := h - l
	body := math.Abs(c - o)
	up := h - math.Max(o, c)
	dn := math.Min(o, c) - l
	if rng <= 0 {
		return PatternFlat
	}
	if !prevOK {
		return ""
	}
	po, pc, ph, pl := prev.Open, prev.Close, prev.High, prev.Low
	switch {
	case c > o && pc < po && c >= po && o <= pc:
		return PatternBullishEngulfing
	case c < o && pc > po && o >= pc && c <= po:
		return PatternBearishEngulfing
	case body/rng <= 0.1:
		return PatternDoji
	case dn >= 2*body && up <= 0.15*rng:
		return PatternHammer
	case up >= 2*body && dn <= 0.15*rng:
		return PatternShootingStar
	case body/rng >= 0.9:
		if c > o {
			return PatternBullishMarubozu
		}
		return PatternBearishMarubozu
	case h < ph && l > pl:
		return PatternInsideBar
	case h > ph && l < pl:
		return PatternOutsideBar
	}
	if !ok(atr) || atr <= 0 {
		return ""
	}
	if rng >= 1.8*atr {
		if c > o {
			return PatternWideRangeBull
		}
		return PatternWideRangeBear
	}
	return PatternNone
}

type htfPoint struct {
	bias       string
	close, ema float64
	week       string
}

// weeklyBias 把日 K 按 ISO 周合成周线，每根日 K 只看它所在周之前、已经收盘的那一周：
// 周收盘 > 周线 EMA 为 UP，< 为 DOWN，= 为 FLAT；周线 EMA 暖机不足为 N/A。
func weeklyBias(bars []Bar, emaLen int) []htfPoint {
	out := make([]htfPoint, len(bars))
	weekOf := make([]int, len(bars))
	var wclose []float64
	var wlast []string
	cur := ""
	for i, b := range bars {
		key := isoWeek(b.Date)
		if key != cur || len(wclose) == 0 {
			wclose = append(wclose, b.Close)
			wlast = append(wlast, b.Date)
			cur = key
		} else {
			wclose[len(wclose)-1] = b.Close
			wlast[len(wlast)-1] = b.Date
		}
		weekOf[i] = len(wclose) - 1
	}
	wema := emaSMA(wclose, emaLen)
	for i := range bars {
		k := weekOf[i] - 1
		out[i] = htfPoint{bias: HTFNA, close: nan, ema: nan}
		if k < 0 || !ok(wema[k]) {
			continue
		}
		out[i] = htfPoint{close: wclose[k], ema: wema[k], week: wlast[k]}
		switch {
		case wclose[k] > wema[k]:
			out[i].bias = HTFUp
		case wclose[k] < wema[k]:
			out[i].bias = HTFDown
		default:
			out[i].bias = HTFFlat
		}
	}
	return out
}

func isoWeek(date string) string {
	t, err := time.Parse(time.DateOnly, date)
	if err != nil {
		return date
	}
	y, w := t.ISOWeek()
	return fmt.Sprintf("%d-%02d", y, w)
}

// swings 逐根给出截至当根已确认的摆动结构。枢轴 j 在 j+L 根收盘时确认：最高价严格高于左侧 L 根、
// 不低于右侧 L 根（相等时只认最早那根）；窗口内有缺开高低的 K 线时不认。
func swings(bars []Bar, L int) []Structure {
	out := make([]Structure, len(bars))
	var h1, h2, l1, l2 *Level
	for i := range bars {
		j := i - L
		if j-L >= 0 {
			window := bars[j-L : i+1]
			allOK := true
			for _, b := range window {
				if !b.hasOHLC() {
					allOK = false
					break
				}
			}
			if allOK {
				isH, isL := true, true
				for k := j - L; k <= i; k++ {
					if k == j {
						continue
					}
					if k < j {
						isH = isH && bars[j].High > bars[k].High
						isL = isL && bars[j].Low < bars[k].Low
					} else {
						isH = isH && bars[j].High >= bars[k].High
						isL = isL && bars[j].Low <= bars[k].Low
					}
				}
				if isH {
					h2, h1 = h1, &Level{Price: bars[j].High, Date: bars[j].Date}
				}
				if isL {
					l2, l1 = l1, &Level{Price: bars[j].Low, Date: bars[j].Date}
				}
			}
		}
		s := Structure{Event: EventNone, SwingHigh: h1, SwingLow: l1, PrevSwingHigh: h2, PrevSwingLow: l2}
		if h1 != nil && h2 != nil && l1 != nil && l2 != nil {
			switch {
			case h1.Price > h2.Price && l1.Price > l2.Price:
				s.Bias = Bullish
			case h1.Price < h2.Price && l1.Price < l2.Price:
				s.Bias = Bearish
			default:
				s.Bias = Mixed
			}
		}
		if i > 0 {
			c, pc := bars[i].Close, bars[i-1].Close
			switch {
			case h1 != nil && c > h1.Price && pc <= h1.Price:
				s.Event = BreakUp
			case l1 != nil && c < l1.Price && pc >= l1.Price:
				s.Event = BreakDown
			}
		}
		out[i] = s
	}
	return out
}

// Recent 是最近若干根 K 的序列摘要。
type Recent struct {
	Candles   []Candle `json:"candles"` // 从旧到新，最后一根是当前 K
	Bull      int      `json:"bull"`
	Bear      int      `json:"bear"`
	Flat      int      `json:"flat"`
	Unknown   int      `json:"unknown"`   // 缺开高低、看不出阴阳
	ChangePct *float64 `json:"changePct"` // 这几根的累计涨跌幅（相对第一根之前的收盘），%
}

// Reading 是最后一根已收盘 K 的读盘结果。
type Reading struct {
	Point
	Recent Recent `json:"recent"`
	Bars   int    `json:"bars"` // 参与计算的日 K 根数
}

// Read 计算 bars 最后一根的读盘结果；bars 为空时返回 nil。
func Read(bars []Bar, opt Options) *Reading {
	if len(bars) == 0 {
		return nil
	}
	o := opt.norm()
	pts := Series(bars, o)
	return ReadAt(bars, pts, len(bars)-1, o)
}

// ReadAt 用已算好的 Series 结果给出第 i 根的读盘结果。
func ReadAt(bars []Bar, pts []Point, i int, opt Options) *Reading {
	if i < 0 || i >= len(pts) {
		return nil
	}
	o := opt.norm()
	r := &Reading{Point: pts[i], Bars: i + 1}
	from := max(0, i-o.Recent+1)
	for k := from; k <= i; k++ {
		c := pts[k].Candle
		r.Recent.Candles = append(r.Recent.Candles, c)
		switch c.Direction {
		case "bull":
			r.Recent.Bull++
		case "bear":
			r.Recent.Bear++
		case "flat":
			r.Recent.Flat++
		default:
			r.Recent.Unknown++
		}
	}
	if from > 0 && bars[from-1].Close > 0 {
		r.Recent.ChangePct = fp((bars[i].Close/bars[from-1].Close - 1) * 100)
	}
	return r
}
