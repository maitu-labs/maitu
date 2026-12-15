package readbar

import (
	"math"
	"math/rand"
	"reflect"
	"testing"
	"time"
)

func day(i int) string {
	return time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, i).Format(time.DateOnly)
}

// tradingDays 生成 n 个工作日日期（跳过周末），保证周线分组接近真实。
func tradingDays(n int) []string {
	out := make([]string, 0, n)
	t := time.Date(2020, 1, 6, 0, 0, 0, 0, time.UTC)
	for len(out) < n {
		if wd := t.Weekday(); wd != time.Saturday && wd != time.Sunday {
			out = append(out, t.Format(time.DateOnly))
		}
		t = t.AddDate(0, 0, 1)
	}
	return out
}

// randomBars 生成随机游走日 K（带开高低与成交量）。
func randomBars(n int, seed int64, drift, vol float64) []Bar {
	r := rand.New(rand.NewSource(seed))
	dates := tradingDays(n)
	out := make([]Bar, n)
	c := 10.0
	for i := range out {
		o := c * (1 + r.NormFloat64()*0.005)
		c = c * (1 + drift + r.NormFloat64()*vol)
		h := math.Max(o, c) * (1 + math.Abs(r.NormFloat64())*0.01)
		l := math.Min(o, c) * (1 - math.Abs(r.NormFloat64())*0.01)
		out[i] = Bar{Date: dates[i], Open: o, High: h, Low: l, Close: c, Volume: 1e6 * (1 + r.Float64())}
	}
	return out
}

func f(x float64) *float64 { return &x }

func approx(t *testing.T, name string, got *float64, want float64) {
	t.Helper()
	if got == nil {
		t.Fatalf("%s = nil, want %v", name, want)
	}
	if math.Abs(*got-want) > 1e-6 {
		t.Fatalf("%s = %v, want %v", name, *got, want)
	}
}

func TestPatternsInSpecOrder(t *testing.T) {
	bull := &Bar{Open: 10, High: 10.5, Low: 9.5, Close: 10.2} // 前一根阳线
	bear := &Bar{Open: 10.2, High: 10.5, Low: 9.5, Close: 10} // 前一根阴线
	cases := []struct {
		name string
		cur  Bar
		prev *Bar
		atr  float64
		want string
	}{
		{"一字板", Bar{Open: 11, High: 11, Low: 11, Close: 11}, bull, 0.5, PatternFlat},
		{"阳包阴", Bar{Open: 9.9, High: 10.6, Low: 9.8, Close: 10.3}, bear, 0.5, PatternBullishEngulfing},
		{"阴包阳", Bar{Open: 10.3, High: 10.6, Low: 9.8, Close: 9.9}, bull, 0.5, PatternBearishEngulfing},
		{"吞没优先于光头光脚", Bar{Open: 9.9, High: 10.31, Low: 9.89, Close: 10.3}, bear, 0.5, PatternBullishEngulfing},
		{"十字星", Bar{Open: 10, High: 10.4, Low: 9.6, Close: 10.05}, bull, 0.5, PatternDoji},
		{"锤头", Bar{Open: 10.3, High: 10.42, Low: 9.6, Close: 10.4}, bull, 0.5, PatternHammer},
		{"射击之星", Bar{Open: 9.7, High: 10.5, Low: 9.6, Close: 9.6}, bull, 0.5, PatternShootingStar},
		{"光头光脚阳线", Bar{Open: 10.21, High: 11.0, Low: 10.2, Close: 10.99}, bull, 0.5, PatternBullishMarubozu},
		{"光头光脚阴线", Bar{Open: 10.99, High: 11.0, Low: 10.2, Close: 10.21}, bull, 0.5, PatternBearishMarubozu},
		{"内包线", Bar{Open: 9.9, High: 10.3, Low: 9.7, Close: 10.15}, bull, 0.5, PatternInsideBar},
		{"外包线", Bar{Open: 10.1, High: 10.8, Low: 9.2, Close: 10.4}, bull, 0.5, PatternOutsideBar},
		{"大振幅阳线", Bar{Open: 10.4, High: 11.6, Low: 10.0, Close: 11.2}, bull, 0.8, PatternWideRangeBull},
		{"大振幅阴线", Bar{Open: 11.2, High: 11.6, Low: 10.0, Close: 10.4}, bull, 0.8, PatternWideRangeBear},
		{"普通", Bar{Open: 10.4, High: 11.0, Low: 10.0, Close: 10.8}, bull, 0.8, PatternNone},
		{"前一根缺开高低：判断不了", Bar{Open: 10.4, High: 11.0, Low: 10.0, Close: 10.8}, &Bar{Close: 10.2}, 0.8, ""},
		{"ATR 缺失：大振幅判断不了", Bar{Open: 10.4, High: 11.0, Low: 10.0, Close: 10.8}, bull, math.NaN(), ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := pattern(tc.cur, tc.prev, tc.prev.hasOHLC(), tc.atr)
			if got != tc.want {
				t.Fatalf("pattern = %q, want %q", got, tc.want)
			}
			if tc.want != "" && PatternName(tc.want) == "" {
				t.Fatalf("pattern %s 缺中文名", tc.want)
			}
		})
	}
}

func TestAnatomy(t *testing.T) {
	prev := &Bar{Date: day(0), Open: 10, High: 10.5, Low: 9.5, Close: 10}
	c := anatomy(Bar{Date: day(1), Open: 10.2, High: 11, Low: 10, Close: 10.9, Volume: 100}, prev, 0.5)
	if c.Direction != "bull" {
		t.Fatalf("direction = %q", c.Direction)
	}
	approx(t, "body", c.BodyPct, 70)
	approx(t, "upper", c.UpperWickPct, 10)
	approx(t, "lower", c.LowerWickPct, 20)
	approx(t, "closePos", c.ClosePosPct, 90)
	approx(t, "rangeAtr", c.RangeATR, 2)
	approx(t, "gap", c.GapPct, 2)
	approx(t, "change", c.ChangePct, 9)
	if c.ClosedAbovePrevHigh == nil || !*c.ClosedAbovePrevHigh || *c.ClosedBelowPrevLow {
		t.Fatalf("收破前高判断错：%+v", c)
	}

	// 一字板：振幅为 0，各占比为 null，形态 FLAT。
	one := anatomy(Bar{Date: day(1), Open: 11, High: 11, Low: 11, Close: 11, Volume: 100, LimitUp: true}, prev, 0.5)
	if !one.OneWord || one.Pattern != PatternFlat || one.BodyPct != nil || one.ClosePosPct != nil || !one.LimitUp {
		t.Fatalf("一字板解剖错：%+v", one)
	}
	approx(t, "一字板 rangeAtr", one.RangeATR, 0)

	// 缺开高低：只有收盘与涨跌幅，其余为 null，不编值。
	miss := anatomy(Bar{Date: day(1), Close: 10.5}, prev, 0.5)
	if miss.Direction != "" || miss.Open != nil || miss.BodyPct != nil || miss.Pattern != "" || miss.GapPct != nil || miss.ClosedAbovePrevHigh != nil {
		t.Fatalf("缺开高低时应为 null：%+v", miss)
	}
	approx(t, "缺开高低 change", miss.ChangePct, 5)

	// 前一根缺开高低：收破前高为 null。
	after := anatomy(Bar{Date: day(2), Open: 10.5, High: 11, Low: 10.4, Close: 10.9}, &Bar{Close: 10.5}, 0.5)
	if after.ClosedAbovePrevHigh != nil || after.PrevHigh != nil || after.Pattern != "" {
		t.Fatalf("前一根缺开高低时应为 null：%+v", after)
	}
}

// 不重绘：第 k 根的结果只取决于前 k+1 根，截掉后面的 K 线不改变它。
func TestSeriesPrefixInvariant(t *testing.T) {
	bars := randomBars(700, 7, 0.0005, 0.02)
	bars[300] = Bar{Date: bars[300].Date, Close: bars[300].Close} // 中间夹一根缺开高低
	full := Series(bars, Options{})
	for _, k := range []int{0, 1, 5, 13, 30, 120, 210, 299, 300, 301, 320, 450, 699} {
		part := Series(bars[:k+1], Options{})
		if !reflect.DeepEqual(part[k], full[k]) {
			t.Fatalf("第 %d 根的结果随后面的 K 线变化：\n截断 %+v\n完整 %+v", k, part[k], full[k])
		}
	}
}

func TestWarmupIsNull(t *testing.T) {
	bars := randomBars(60, 3, 0, 0.02)
	pts := Series(bars, Options{})
	last := pts[len(pts)-1]
	if last.Ind.EMASlow != nil || last.Ind.Stack != "" || last.Regime != "" || last.Ind.ATRPct != nil {
		t.Fatalf("暖机不足应为 null：%+v", last.Ind)
	}
	if last.Ind.HTFBias != HTFNA {
		t.Fatalf("周线不足应为 N/A，得到 %q", last.Ind.HTFBias)
	}
	if last.Score.Complete {
		t.Fatalf("暖机不足的分数不应完整")
	}
	if pts[0].Ind.RSI != nil || pts[0].Candle.RelVol != nil {
		t.Fatalf("首根 RSI / 相对量应为 null")
	}
	if pts[0].Setup || last.Setup {
		t.Fatalf("不完整分数不应触发设置")
	}
}

func TestRelativeVolume(t *testing.T) {
	bars := randomBars(40, 1, 0, 0.02)
	for i := range bars {
		bars[i].Volume = 1000
	}
	bars[39].Volume = 2900 // 20 根均量 = (19×1000 + 2900)/20 = 1095
	pts := Series(bars, Options{})
	approx(t, "relVol", pts[39].Candle.RelVol, 2900.0/1095)
	bars[30].Volume = 0 // 停牌 / 缺量：窗口内有缺失时为 null
	pts = Series(bars, Options{})
	if pts[39].Candle.RelVol != nil {
		t.Fatalf("窗口内缺量时相对量应为 null")
	}
}

func TestSwingsConfirmAfterRightBars(t *testing.T) {
	// 0..9 平，10 是高点，之后回落；高点要到第 15 根收盘才确认。
	var bars []Bar
	dates := tradingDays(40)
	for i := 0; i < 40; i++ {
		h := 10.0
		switch {
		case i == 10:
			h = 12
		case i > 10 && i <= 20:
			h = 11 - float64(i-10)*0.05
		}
		bars = append(bars, Bar{Date: dates[i], Open: h - 0.3, High: h, Low: h - 0.5, Close: h - 0.2})
	}
	s := swings(bars, 5)
	if s[14].SwingHigh != nil {
		t.Fatalf("第 14 根时高点还不该确认")
	}
	if s[15].SwingHigh == nil || s[15].SwingHigh.Price != 12 || s[15].SwingHigh.Date != dates[10] {
		t.Fatalf("第 15 根应确认 %s 的高点 12，得到 %+v", dates[10], s[15].SwingHigh)
	}
}

func TestStructureBiasAndBreak(t *testing.T) {
	// 两个抬高的波段：高点 11→12，低点 9→10；随后收盘突破 12。
	path := []float64{10, 10, 10, 10, 10, 10, 11, 10.5, 10.2, 10, 9.6, 9, 9.6, 10, 10.5, 11, 11.5, 12, 11.5, 11, 10.6, 10.3, 10, 10.4, 10.8, 11, 11.3, 11.6, 11.8, 11.9, 12.5}
	dates := tradingDays(len(path))
	bars := make([]Bar, len(path))
	for i, p := range path {
		bars[i] = Bar{Date: dates[i], Open: p, High: p + 0.05, Low: p - 0.05, Close: p}
	}
	bars[len(bars)-2].Close, bars[len(bars)-1].Close = 11.9, 12.5
	s := swings(bars, 5)
	last := s[len(s)-1]
	if last.SwingHigh == nil || math.Abs(last.SwingHigh.Price-12.05) > 1e-9 {
		t.Fatalf("最近摆动高点应为 12.05：%+v", last.SwingHigh)
	}
	if last.Event != BreakUp {
		t.Fatalf("应为向上突破，得到 %q", last.Event)
	}
	if last.Bias != Bullish {
		t.Fatalf("高低点同步抬高应为 BULLISH，得到 %q（%+v %+v %+v %+v）", last.Bias, last.SwingHigh, last.PrevSwingHigh, last.SwingLow, last.PrevSwingLow)
	}
}

func TestWeeklyBiasUsesOnlyClosedWeeks(t *testing.T) {
	bars := randomBars(400, 11, 0.001, 0.02)
	base := weeklyBias(bars, 50)
	// 改动最后一周的收盘价，不应影响本周任何一天的周线偏向。
	lastWeek := isoWeek(bars[len(bars)-1].Date)
	mod := append([]Bar(nil), bars...)
	for i := range mod {
		if isoWeek(mod[i].Date) == lastWeek {
			mod[i].Close *= 3
		}
	}
	got := weeklyBias(mod, 50)
	for i := range bars {
		if isoWeek(bars[i].Date) == lastWeek && !reflect.DeepEqual(base[i], got[i]) {
			t.Fatalf("本周未收盘的数据影响了周线偏向：%+v vs %+v", base[i], got[i])
		}
	}
	if base[len(base)-1].bias == HTFNA {
		t.Fatalf("80 周数据应能算出周线偏向")
	}
	if base[len(base)-1].week >= bars[len(bars)-1].Date || isoWeek(base[len(base)-1].week) == lastWeek {
		t.Fatalf("所用周线应是上一周：%s", base[len(base)-1].week)
	}
}

func TestRegimes(t *testing.T) {
	up := randomBars(500, 5, 0.006, 0.01)
	pts := Series(up, Options{})
	last := pts[len(pts)-1]
	if last.Regime != RegimeTrendUp && last.Regime != RegimeHighVol {
		t.Fatalf("持续上涨应为上升趋势（或高波动），得到 %q", last.Regime)
	}
	down := randomBars(500, 5, -0.006, 0.01)
	pts = Series(down, Options{})
	if r := pts[len(pts)-1].Regime; r != RegimeTrendDown && r != RegimeHighVol {
		t.Fatalf("持续下跌应为下降趋势（或高波动），得到 %q", r)
	}
	// 最后一根振幅放大到 ATR 的数倍：ATR 百分位 ≥ 90，高波动优先。
	spike := randomBars(500, 9, 0, 0.02)
	n := len(spike)
	for i := n - 3; i < n; i++ {
		spike[i].High = spike[i].Close * 1.15
		spike[i].Low = spike[i].Close * 0.86
	}
	pts = Series(spike, Options{})
	if r := pts[n-1].Regime; r != RegimeHighVol {
		t.Fatalf("振幅骤增应为高波动，得到 %q（ATR 百分位 %v）", r, *pts[n-1].Ind.ATRPct)
	}
}

func TestScoreFactors(t *testing.T) {
	p := &Point{
		Candle: Candle{Close: 11, Direction: "bull", RelVol: f(1.6)},
		Ind: Indicators{EMAFast: f(10.5), EMAMid: f(10), EMASlow: f(9), RSI: f(60), MACDHist: f(0.1), MACDHistRising: bp(true),
			DIPlus: f(30), DIMinus: f(15), ADX: f(25), HTFBias: HTFUp, HTFWeek: "2024-05-31"},
	}
	s := longScore(p, Options{}.norm())
	if s.Total != 100 || !s.Complete || len(s.Factors) != 5 {
		t.Fatalf("满分场景应为 100 且完整：%+v", s)
	}
	// 超买、缩量阳线、周线向下、ADX 不足。
	p.Ind.RSI, p.Candle.RelVol, p.Ind.HTFBias, p.Ind.ADX = f(80), f(0.8), HTFDown, f(15)
	s = longScore(p, Options{}.norm())
	want := map[string]int{FactorTrend: 20, FactorMomentum: 14, FactorStrength: 10, FactorVolume: 6, FactorHTF: 0}
	for _, fc := range s.Factors {
		if fc.Score != want[fc.Key] {
			t.Fatalf("因子 %s = %d，want %d（%v）", fc.Key, fc.Score, want[fc.Key], fc.Reasons)
		}
		if len(fc.Reasons) == 0 || fc.Max != 20 {
			t.Fatalf("因子 %s 缺原因或满分", fc.Key)
		}
	}
	if s.Total != 50 {
		t.Fatalf("total = %d", s.Total)
	}
	// 阴线量能 0；放量 ≥1.0 得 12；周线不足 10。
	p.Candle.Direction, p.Ind.HTFBias = "bear", HTFNA
	s = longScore(p, Options{}.norm())
	if s.Factors[3].Score != 0 || s.Factors[4].Score != 10 {
		t.Fatalf("阴线量能应 0、周线不足应 10：%+v", s.Factors)
	}
	p.Candle.Direction, p.Candle.RelVol = "bull", f(1.2)
	if s = longScore(p, Options{}.norm()); s.Factors[3].Score != 12 {
		t.Fatalf("阳线 1.2 倍量应 12：%+v", s.Factors[3])
	}
	// 缺开高低：量能缺失，分数不完整。
	p.Candle.Direction = ""
	if s = longScore(p, Options{}.norm()); s.Complete || !s.Factors[3].Missing {
		t.Fatalf("缺开高低时分数应不完整：%+v", s)
	}
}

func TestSetupNeedsCrossAndRegime(t *testing.T) {
	bars := randomBars(900, 21, 0.001, 0.02)
	pts := Series(bars, Options{})
	saw := false
	for i := 1; i < len(pts); i++ {
		p, q := pts[i], pts[i-1]
		want := p.Score.Complete && q.Score.Complete && p.Score.Total >= 70 && q.Score.Total < 70 &&
			p.Regime != "" && p.Regime != RegimeTrendDown && p.Regime != RegimeHighVol
		if p.Setup != want {
			t.Fatalf("第 %d 根设置判断不一致", i)
		}
		saw = saw || p.Setup
	}
	if !saw {
		t.Fatalf("900 根随机游走里应至少出现一次设置")
	}
}

func TestReadRecent(t *testing.T) {
	bars := randomBars(30, 2, 0, 0.02)
	r := Read(bars, Options{})
	if r == nil || len(r.Recent.Candles) != 5 || r.Recent.Candles[4].Date != bars[29].Date || r.Bars != 30 {
		t.Fatalf("最近 5 根不对：%+v", r)
	}
	if r.Recent.Bull+r.Recent.Bear+r.Recent.Flat+r.Recent.Unknown != 5 {
		t.Fatalf("阴阳计数不对：%+v", r.Recent)
	}
	approx(t, "5 根累计", r.Recent.ChangePct, (bars[29].Close/bars[24].Close-1)*100)
	if Read(nil, Options{}) != nil {
		t.Fatalf("空输入应返回 nil")
	}
}

func TestAdjustAndLimits(t *testing.T) {
	up, down := LimitPrices(10, 1, 0.1, 2)
	if up != 11 || down != 9 {
		t.Fatalf("涨跌停价 = %v / %v", up, down)
	}
	up, _ = LimitPrices(12.35, 1, 0.1, 2) // 13.585 → 13.59
	if up != 13.59 {
		t.Fatalf("四舍五入涨停价 = %v", up)
	}
	days := []RawDay{
		{Date: day(0), Close: 10, Mult: 1, Open: 9.8, High: 10.1, Low: 9.7, Volume: 1000},
		{Date: day(1), Close: 11, Mult: 1, Open: 11, High: 11, Low: 11, Volume: 500},        // 一字涨停
		{Date: day(2), Close: 5.5, Mult: 2, Open: 5.6, High: 5.7, Low: 5.4, Volume: 4000},   // 10 送 10 除权日
		{Date: day(3), Close: 5.6, Mult: 1, Open: 0, High: 5.7, Low: 5.5, Volume: 3000},     // 缺开盘价
		{Date: day(4), Close: 5.04, Mult: 1, Open: 5.5, High: 5.5, Low: 5.04, Volume: 2000}, // 跌停
		{Date: day(5), Close: 5.2, Mult: 1, Open: 5.1, High: 5.25, Low: 5.0, Volume: 0},     // 缺量
	}
	bars := Adjust(days, 0.1, 2)
	if len(bars) != 6 {
		t.Fatalf("len = %d", len(bars))
	}
	if math.Abs(bars[5].Close-5.2) > 1e-9 {
		t.Fatalf("最后一根应等于真实价格：%v", bars[5].Close)
	}
	// 除权前的价格按前复权减半，成交量翻倍。
	if math.Abs(bars[0].Close-5) > 1e-9 || math.Abs(bars[0].Volume-2000) > 1e-6 || math.Abs(bars[0].High-5.05) > 1e-9 {
		t.Fatalf("前复权换算错：%+v", bars[0])
	}
	if !bars[1].LimitUp || bars[1].LimitDown || !bars[1].OpenLimitUp || bars[1].LockedLimitDown {
		t.Fatalf("一字涨停没标出：%+v", bars[1])
	}
	if bars[4].OpenLimitUp || bars[4].LockedLimitDown {
		t.Fatalf("跌停但盘中有成交，不算封死：%+v", bars[4])
	}
	if bars[2].LimitUp || bars[2].LimitDown {
		t.Fatalf("除权日 5.5 相对除权前收 5.5 不是涨跌停：%+v", bars[2])
	}
	if bars[3].hasOHLC() || math.Abs(bars[3].Close-5.6) > 1e-9 {
		t.Fatalf("缺开盘价应按缺开高低处理：%+v", bars[3])
	}
	if !bars[4].LimitDown {
		t.Fatalf("跌停没标出：%+v", bars[4])
	}
	if bars[5].Volume != 0 {
		t.Fatalf("缺量应保持 0：%+v", bars[5])
	}
	pts := Series(bars, Options{})
	if c := pts[2].Candle; c.ChangePct == nil || math.Abs(*c.ChangePct) > 1e-9 || c.GapPct == nil || *c.GapPct < 1.8 {
		t.Fatalf("除权日不应显示为跳空大跌：%+v", c)
	}
}

func TestRepairOHLC(t *testing.T) {
	// 开高低按前复权存（约为不复权价的一半）：按收盘口径放大。
	o, h, l, good := RepairOHLC(5.1, 5.2, 4.9, 10.1, 5.05)
	if !good || math.Abs(h-10.4) > 1e-9 || math.Abs(l-9.8) > 1e-9 || math.Abs(o-10.2) > 1e-9 {
		t.Fatalf("口径修复错：%v %v %v %v", o, h, l, good)
	}
	// 最高价低于收盘价：夹紧。
	_, h, _, _ = RepairOHLC(10, 10.05, 9.9, 10.1, 10.1)
	if h != 10.1 {
		t.Fatalf("夹紧错：%v", h)
	}
	if _, _, _, good := RepairOHLC(0, 10.2, 9.9, 10.1, 10.1); good {
		t.Fatalf("缺开盘价应返回 false")
	}
}

func TestIndicatorsMatchPineDefinitions(t *testing.T) {
	xs := []float64{1, 2, 3, 4, 5}
	e := emaSMA(xs, 3)
	if !math.IsNaN(e[1]) || e[2] != 2 || e[3] != 3 || e[4] != 4 {
		t.Fatalf("emaSMA = %v", e)
	}
	r := rma(xs, 2)
	if r[1] != 1.5 || r[2] != 2.25 {
		t.Fatalf("rma = %v", r)
	}
	pr := percentRank([]float64{1, 2, 3, 2.5}, 3)
	if math.Abs(pr[3]-200.0/3) > 1e-9 {
		t.Fatalf("percentRank = %v", pr)
	}
	// 单边上涨：DI+ 远高于 DI−，ADX 高；RSI 为 100。
	n := 60
	hs, ls, cs := make([]float64, n), make([]float64, n), make([]float64, n)
	for i := range cs {
		cs[i] = 10 + float64(i)*0.1
		hs[i], ls[i] = cs[i]+0.05, cs[i]-0.05
	}
	p, m, a := dmi(hs, ls, cs, 14)
	if !(p[n-1] > 50 && m[n-1] == 0 && a[n-1] > 90) {
		t.Fatalf("dmi = %v %v %v", p[n-1], m[n-1], a[n-1])
	}
	if v := rsi(cs, 14); v[n-1] != 100 || !math.IsNaN(v[13]) || math.IsNaN(v[14]) {
		t.Fatalf("rsi = %v", v)
	}
	if h := macdHist(cs); !math.IsNaN(h[32]) || math.IsNaN(h[33]) {
		t.Fatalf("macd 暖机应为 34 根：%v %v", h[32], h[33])
	}
}
