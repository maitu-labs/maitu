package web

// K 线读盘（借鉴 GPT-6.3 Astra 指标规格，规则见 internal/indicator/readbar）：
//
//   - 只读已收盘的日 K：晚于 ds.LatestFinalDate 的日线不进读盘；交易时段里今天这根还没收盘，读的是上一交易日，事实包写明。
//   - 前复权口径（最后一根等于真实价格），除权日不会被读成跳空大跌；涨跌停按不复权价与板块涨跌幅判断。
//   - 缺开高低、停牌、暖机不足的字段为 null，事实包里不出现，规则句也不写（不满屏 0）。
//   - 事实走 internal/ai/facts：每个数字带 [F#]，规则版与 AI 版共用；“今天发生了什么”只放 K 线解剖、量能、
//     收破前高前低与结构事件（描述性），个股诊断再加摆动结构、行情状态与周线偏向（“K 线与结构”一节）。

import (
	"context"
	"math"
	"net/http"
	"strings"
	"time"

	"market-thermometer/internal/ai/facts"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/indicator/readbar"
	"market-thermometer/internal/market"
	"market-thermometer/internal/sim"
	"market-thermometer/internal/store"
)

const readbarSrc = "本地日线（前复权，只用已收盘的日 K）"

// money 把价格事实写成“10.85 元[F3]”或“187.5 美元[F3]”（单位取事实自己的）。
func money(f facts.Fact) string {
	unit := f.Unit
	if unit == "" {
		unit = facts.UnitYuan
	}
	return trimNum(f.Value) + " " + unit + cite(f)
}

// stockReadbar 是一只证券最后一根已收盘日 K 的读盘结果。
type stockReadbar struct {
	Code     string `json:"code"`
	Kind     string `json:"kind"`
	Name     string `json:"name"`
	Market   string `json:"market"`   // CN / US
	Currency string `json:"currency"` // CNY / USD
	// Tradable 为 false 时不给风险地图（美股指数不能直接买卖）。
	Tradable bool             `json:"tradable"`
	AsOf     string           `json:"asOf"`    // 读盘所用日 K 的日期
	Pending  bool             `json:"pending"` // 交易时段：今天这根还没收盘，不参与读盘
	Stale    bool             `json:"stale"`   // 最近一根日 K 早于最新定稿交易日 5 个自然日以上（停牌或本地未同步）
	Reading  *readbar.Reading `json:"reading"`
	// Risk 是按设置页参数算出的风险地图（ATR 缺失时为 nil）。
	Risk *readbar.RiskMap `json:"risk"`
	// Series 是全部日 K 的逐根结果（风险地图、评分走势用）；接口不返回。
	bars   []readbar.Bar
	points []readbar.Point
	// unit 是事实包里价格的单位（元 / 美元），digits 是价格保留的小数位。
	unit   string
	digits int
}

// priceUnit 返回价格单位（A 股“元”，美股“美元”）。
func (rb *stockReadbar) priceUnit() string {
	if rb == nil || rb.unit == "" {
		return facts.UnitYuan
	}
	return rb.unit
}

// roundPrice 按价格小数位取整（A 股 2 位；美股 1 美元以下 4 位）。
func (rb *stockReadbar) roundPrice(v float64) float64 {
	if rb == nil || rb.digits <= 2 {
		return round2(v)
	}
	k := math.Pow10(rb.digits)
	return math.Round(v*k) / k
}

// loadReadbarBars 读本地日线与扩展字段，裁掉未定稿的日 K，换算成前复权读盘输入。
// 返回读盘输入、板块涨跌幅与价格小数位。
func (s *Server) loadReadbarBars(ctx context.Context, kind, code, name string) ([]readbar.Bar, float64, int, error) {
	rate, digits, limitOn := readbarLimits(kind, code, name)
	bars, err := s.store.StockBars(ctx, code, "")
	if err != nil {
		return nil, rate, digits, err
	}
	ext, err := s.store.StockExt(ctx, code)
	if err != nil {
		return nil, rate, digits, err
	}
	days := readbarRawDays(bars, ext, ds.LatestFinalDate(s.now()))
	return readbar.AdjustWith(days, limitOn, digits), rate, digits, nil
}

// readbarLimits 返回涨跌停幅度、价格小数位与按日期取涨跌停幅度的函数（场内基金统一 10%、3 位小数）。
func readbarLimits(kind, code, name string) (float64, int, func(string) float64) {
	if kind == store.SecFund {
		return 0.1, 3, func(string) float64 { return 0.1 }
	}
	return sim.PriceLimitRate(code, name), 2, func(date string) float64 { return sim.PriceLimitRateOn(code, name, date) }
}

// readbarRawDays 把不复权日线与扩展字段（开高低、成交量）拼成读盘输入，只保留 last 及以前、收盘价有效的日子。
// K 线读盘与首页“放量”共用这一步，两处的量能口径才一致。
func readbarRawDays(bars []ds.StockBar, ext []ds.StockExt, last string) []readbar.RawDay {
	byDate := make(map[string]ds.StockExt, len(ext))
	for _, e := range ext {
		byDate[e.Date] = e
	}
	days := make([]readbar.RawDay, 0, len(bars))
	for _, b := range bars {
		if b.Date > last || !(b.Close > 0) {
			continue
		}
		d := readbar.RawDay{Date: b.Date, Close: b.Close, Mult: b.Mult}
		if e, ok := byDate[b.Date]; ok && e.High > 0 {
			d.Open, d.High, d.Low, d.Volume = e.Open, e.High, e.Low, e.Volume
		}
		days = append(days, d)
	}
	return days
}

// stockReadbar 计算读盘结果；本地没有日线时 Reading 为 nil。
func (s *Server) stockReadbar(ctx context.Context, kind, code string) (*stockReadbar, error) {
	name := s.securityName(ctx, code)
	bars, rate, digits, err := s.loadReadbarBars(ctx, kind, code, name)
	if err != nil {
		return nil, err
	}
	out := &stockReadbar{Code: code, Kind: kind, Name: name, Market: market.CNMeta.ID, Currency: market.CNMeta.Currency, Tradable: true, unit: facts.UnitYuan, digits: 2}
	if len(bars) == 0 {
		return out, nil
	}
	now := s.now().In(ds.Shanghai)
	pts := readbar.Series(bars, readbar.Options{})
	out.bars, out.points = bars, pts
	out.Reading = readbar.ReadAt(bars, pts, len(pts)-1, readbar.Options{})
	out.AsOf = bars[len(bars)-1].Date
	if atr := out.Reading.Ind.ATR; atr != nil {
		settings, _ := s.store.RiskMapSettings(ctx)
		// 一手股数与涨跌停按市场取（方案 8.6）：这里只有 A 股证券，规则来自 market.CNMeta，结果与原先逐位一致。
		rules := readbar.MarketRules{LotSize: market.CNMeta.LotSize, LimitRate: rate, Digits: digits}
		out.Risk = readbar.BuildRiskFor(bars[len(bars)-1].Close, *atr, rules, settings)
	}
	out.Pending = isCNTradingSession(now) && out.AsOf < now.Format(time.DateOnly)
	if t, err := time.ParseInLocation(time.DateOnly, out.AsOf, ds.Shanghai); err == nil {
		if lf, err := time.ParseInLocation(time.DateOnly, ds.LatestFinalDate(now), ds.Shanghai); err == nil && lf.Sub(t) > 5*24*time.Hour {
			out.Stale = true
		}
	}
	return out, nil
}

// securityReadbar 是 GET /api/securities/{kind}/{code}/readbar：读盘结果 + 事实包 + 规则句（每个数字带 [F#]）。
func (s *Server) securityReadbar(w http.ResponseWriter, r *http.Request) {
	kind, code := r.PathValue("kind"), r.PathValue("code")
	var (
		rb     *stockReadbar
		err    error
		status = readbarScoreStatus
	)
	switch {
	case kind == market.USMeta.Kind:
		us, ok := normalizeUSCode(code)
		if !ok {
			writeErr(w, http.StatusBadRequest, "美股代码应为字母，如 AAPL、BRK.B")
			return
		}
		if !s.usInstalled() {
			writeErr(w, http.StatusNotFound, "还没有安装提供美股数据的插件")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
		defer cancel()
		rb, err = s.usReadbar(ctx, us)
		status = usReadbarScoreStatus
	case (kind == store.SecStock || kind == store.SecFund) && reFundCode.MatchString(code):
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		rb, err = s.stockReadbar(ctx, kind, code)
	default:
		writeErr(w, http.StatusBadRequest, "仅支持 6 位股票或场内基金代码，或美股代码")
		return
	}
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	p := facts.NewPack("readbar", rb.Code)
	p.AsOf = rb.AsOf
	addReadbarFacts(p, rbPrefixToday, rb, true)
	dec := decidePlan(rb, status)
	writeJSON(w, http.StatusOK, map[string]any{
		"code": rb.Code, "kind": rb.Kind, "name": rb.Name, "market": rb.Market, "currency": rb.Currency, "tradable": rb.Tradable,
		"asOf": rb.AsOf, "pending": rb.Pending, "stale": rb.Stale,
		"reading": rb.Reading, "facts": p.Facts, "notes": nonNilStrings(p.Notes), "lines": readbarLines(p, rbPrefixToday, true),
		"risk": rb.Risk, "plan": dec, "scoreStatus": status, "scoreStatusText": scoreStatusText(status),
	})
}

func nonNilStrings(xs []string) []string {
	if xs == nil {
		return []string{}
	}
	return xs
}

// ---- 事实与规则句 ----

// 事实标签前缀：“今天发生了什么”与读盘接口用“K 线｜”，个股诊断用小节名“K 线与结构｜”。
const (
	rbPrefixToday = "K 线｜"
	rbSection     = "K 线与结构"
	rbPrefixDiag  = rbSection + dgSep
)

// 事实标签（不含前缀）。
const (
	rbDate      = "读盘日期"
	rbDir       = "K 线方向"
	rbPattern   = "K 线形态"
	rbLimit     = "涨跌停"
	rbChange    = "收盘涨跌幅"
	rbClose     = "收盘价"
	rbBody      = "实体占振幅"
	rbUpper     = "上影线占振幅"
	rbLower     = "下影线占振幅"
	rbClosePos  = "收盘在当日振幅中的位置"
	rbRange     = "振幅"
	rbRangeATR  = "振幅相对 ATR"
	rbGap       = "开盘跳空"
	rbRelVol    = "成交量相对 20 日均量"
	rbPrevHigh  = "前一日最高价"
	rbPrevLow   = "前一日最低价"
	rbEvent     = "结构事件"
	rbSwingHigh = "最近摆动高点"
	rbSwingLow  = "最近摆动低点"
	rbBias      = "摆动结构"
	rbRegime    = "行情状态"
	rbADX       = "ADX"
	rbATRPct    = "ATR 百分位"
	rbHTF       = "周线偏向"
	rbBull5     = "近 5 个交易日阳线根数"
	rbBear5     = "近 5 个交易日阴线根数"
	rbChg5      = "近 5 个交易日累计涨跌幅"
)

func round1(v float64) float64 { return math.Round(v*10) / 10 }

// addReadbarFacts 把读盘结果写进事实包。full=true 时再加摆动结构、行情状态与周线偏向（个股诊断、读盘页签）。
// 没有读盘结果或字段为 null 时不写（说明写进 Notes）。
func addReadbarFacts(p *facts.Pack, prefix string, rb *stockReadbar, full bool) {
	if rb == nil || rb.Reading == nil {
		if rb != nil {
			p.Note("本地还没有这只证券的日线，K 线读盘暂缺")
		}
		return
	}
	r := rb.Reading
	c := r.Candle
	day := c.Date
	if rb.Pending {
		p.Note("K 线读盘只用已收盘的日 K（截至 " + day + "）：今天盘中这根还没收盘，不参与")
	}
	if rb.Stale {
		p.Note("最近一根日 K 是 " + day + "（之后停牌或本地日线未同步），K 线读盘按这一天写")
	}
	src := readbarSrc
	if rb.Market == market.USMeta.ID {
		src = usReadbarSrc
	}
	add := func(label string, v *float64, round func(float64) float64, unit string) {
		if v != nil && !math.IsNaN(*v) && !math.IsInf(*v, 0) {
			p.Add(prefix+label, round(*v), unit, day, src)
		}
	}
	price := func(label string, v float64, asOf string) {
		if v > 0 {
			p.Add(prefix+label, rb.roundPrice(v), rb.priceUnit(), asOf, src)
		}
	}
	p.AddText(prefix+rbDate, day, day, src)
	limitBoard := c.OneWord && (c.LimitUp || c.LimitDown) // 一字涨跌停：只写涨跌停，不再写“平盘”“一字线”与零振幅
	switch {
	case c.Direction == "":
		p.Note(day + " 这根日 K 缺开高低，只能看收盘价，K 线形态与影线暂缺")
	case !limitBoard:
		p.AddText(prefix+rbDir, readbar.DirectionName(c.Direction), day, src)
	}
	if name := readbar.PatternName(c.Pattern); name != "" && c.Pattern != readbar.PatternNone && !limitBoard {
		p.AddText(prefix+rbPattern, name, day, src+"，形态规则参照 Astra 规格")
	}
	switch {
	case c.LimitUp && c.OneWord:
		p.AddText(prefix+rbLimit, "收盘涨停（一字板，全天一个价）", day, "按不复权价与板块涨跌幅判断")
	case c.LimitUp:
		p.AddText(prefix+rbLimit, "收盘涨停", day, "按不复权价与板块涨跌幅判断")
	case c.LimitDown && c.OneWord:
		p.AddText(prefix+rbLimit, "收盘跌停（一字板，全天一个价）", day, "按不复权价与板块涨跌幅判断")
	case c.LimitDown:
		p.AddText(prefix+rbLimit, "收盘跌停", day, "按不复权价与板块涨跌幅判断")
	}
	add(rbChange, c.ChangePct, round2, facts.UnitPct)
	price(rbClose, c.Close, day)
	add(rbBody, c.BodyPct, round1, facts.UnitPct)
	add(rbUpper, c.UpperWickPct, round1, facts.UnitPct)
	add(rbLower, c.LowerWickPct, round1, facts.UnitPct)
	add(rbClosePos, c.ClosePosPct, round1, facts.UnitPct)
	if !c.OneWord {
		add(rbRange, c.RangePct, round2, facts.UnitPct)
		add(rbRangeATR, c.RangeATR, round2, facts.UnitMultiple)
	}
	add(rbGap, c.GapPct, round2, facts.UnitPct)
	add(rbRelVol, c.RelVol, round2, facts.UnitMultiple)
	if c.PrevHigh != nil && c.PrevLow != nil {
		price(rbPrevHigh, *c.PrevHigh, day)
		price(rbPrevLow, *c.PrevLow, day)
	}
	st := r.Structure
	if name := readbar.StructureEventName(st.Event); name != "" {
		p.AddText(prefix+rbEvent, name, day, src+"，摆动点左右各 5 根确认")
	}
	if st.SwingHigh != nil && (full || st.Event == readbar.BreakUp) {
		price(rbSwingHigh, st.SwingHigh.Price, st.SwingHigh.Date)
	}
	if st.SwingLow != nil && (full || st.Event == readbar.BreakDown) {
		price(rbSwingLow, st.SwingLow.Price, st.SwingLow.Date)
	}
	if rc := r.Recent; len(rc.Candles) == 5 && rc.Unknown == 0 {
		p.Add(prefix+rbBull5, float64(rc.Bull), "根", day, src)
		p.Add(prefix+rbBear5, float64(rc.Bear), "根", day, src)
		add(rbChg5, rc.ChangePct, round2, facts.UnitPct)
	}
	if !full {
		return
	}
	if name := readbar.StructureBiasName(st.Bias); name != "" {
		p.AddText(prefix+rbBias, name, day, src+"，摆动点左右各 5 根确认")
	}
	if name := readbar.RegimeName(r.Regime); name != "" {
		p.AddText(prefix+rbRegime, name, day, src+"，ATR 百分位 ≥ 90 为高波动；收盘与 200 日 EMA 及其斜率、ADX ≥ 20 定趋势")
		add(rbADX, r.Ind.ADX, round1, facts.UnitNone)
		add(rbATRPct, r.Ind.ATRPct, func(v float64) float64 { return math.Round(v) }, unitPctile)
	}
	if r.Ind.HTFBias != "" && r.Ind.HTFBias != readbar.HTFNA {
		p.AddText(prefix+rbHTF, readbar.HTFName(r.Ind.HTFBias), r.Ind.HTFWeek, "本地日线合成周线（只用上一根已收盘的周线）")
	}
}

// readbarParts 把读盘事实写成规则句片段（每个数字带 [F#]，只描述形状与位置，不做方向判断）。
func readbarParts(p *facts.Pack, prefix string, full bool) []string {
	get := func(label string) (facts.Fact, bool) { return findFact(p, prefix+label) }
	var parts []string

	// 1. 当天 K 线：方向、形态、涨跌停、涨跌幅。
	var head []string
	if f, ok := get(rbDir); ok {
		head = append(head, f.Text+cite(f))
	}
	if f, ok := get(rbPattern); ok {
		head = append(head, "形态为"+f.Text+cite(f))
	}
	if f, ok := get(rbLimit); ok {
		head = append(head, f.Text+cite(f))
	}
	if f, ok := get(rbChange); ok {
		head = append(head, "收盘涨跌 "+facts.Pct(f.Value)+cite(f))
	}
	if len(head) > 0 {
		parts = append(parts, strings.Join(head, "，"))
	}

	// 2. 收盘位置、实体与长影线。
	var shape []string
	if f, ok := get(rbClosePos); ok {
		where := "中部"
		switch {
		case f.Value >= 70:
			where = "高位"
		case f.Value <= 30:
			where = "低位"
		}
		shape = append(shape, "收在全天振幅的 "+trimNum(f.Value)+"% "+where+cite(f))
	}
	if f, ok := get(rbBody); ok {
		shape = append(shape, "实体占振幅 "+trimNum(f.Value)+"%"+cite(f))
	}
	if f, ok := get(rbUpper); ok && f.Value >= 40 {
		shape = append(shape, "上影线占 "+trimNum(f.Value)+"%"+cite(f))
	}
	if f, ok := get(rbLower); ok && f.Value >= 40 {
		shape = append(shape, "下影线占 "+trimNum(f.Value)+"%"+cite(f))
	}
	if len(shape) > 0 {
		parts = append(parts, strings.Join(shape, "，"))
	}

	// 3. 量能与振幅、跳空。
	var vol []string
	if f, ok := get(rbRelVol); ok {
		word := ""
		switch {
		case f.Value >= 1.5:
			word = "放量，"
		case f.Value < 0.8:
			word = "缩量，"
		}
		vol = append(vol, word+"成交量是 20 日均量的 "+trimNum(f.Value)+" 倍"+cite(f))
	}
	if f, ok := get(rbRange); ok {
		s := "振幅 " + trimNum(f.Value) + "%" + cite(f)
		if a, ok := get(rbRangeATR); ok {
			s += "（ATR 的 " + trimNum(a.Value) + " 倍" + cite(a) + "）"
		}
		vol = append(vol, s)
	}
	if f, ok := get(rbGap); ok && math.Abs(f.Value) >= 1 {
		word := "高开 "
		if f.Value < 0 {
			word = "低开 "
		}
		vol = append(vol, word+trimNum(math.Abs(f.Value))+"%"+cite(f))
	}
	if len(vol) > 0 {
		parts = append(parts, strings.Join(vol, "，"))
	}

	// 4. 收破前一日高低、结构事件。
	var lv []string
	if cl, ok := get(rbClose); ok {
		hi, okH := get(rbPrevHigh)
		lo, okL := get(rbPrevLow)
		switch {
		case okH && cl.Value > hi.Value:
			lv = append(lv, "收盘 "+money(cl)+"，高于前一日最高价 "+money(hi))
		case okL && cl.Value < lo.Value:
			lv = append(lv, "收盘 "+money(cl)+"，低于前一日最低价 "+money(lo))
		}
	}
	if ev, ok := get(rbEvent); ok {
		lvl, okL := get(rbSwingHigh)
		if strings.Contains(ev.Text, "跌破") {
			lvl, okL = get(rbSwingLow)
		}
		s := ev.Text + cite(ev)
		if okL {
			s += " " + money(lvl) + "（" + lvl.AsOf + " 的摆动点）"
		}
		lv = append(lv, s)
	}
	if len(lv) > 0 {
		parts = append(parts, strings.Join(lv, "，"))
	}

	// 5. 最近 5 个交易日。
	if b, ok := get(rbBull5); ok {
		s := "近 5 个交易日阳线 " + facts.Count(b.Value) + " 根" + cite(b)
		if r, ok := get(rbBear5); ok {
			s += "、阴线 " + facts.Count(r.Value) + " 根" + cite(r)
		}
		if c, ok := get(rbChg5); ok {
			s += "，累计 " + facts.Pct(c.Value) + cite(c)
		}
		parts = append(parts, s)
	}
	if !full {
		return parts
	}

	// 6. 结构、行情状态、周线（个股诊断与读盘页签）。
	var ctx []string
	if f, ok := get(rbBias); ok {
		s := f.Text + cite(f)
		if hi, ok := get(rbSwingHigh); ok {
			s += "，最近摆动高点 " + money(hi)
		}
		if lo, ok := get(rbSwingLow); ok {
			s += "、摆动低点 " + money(lo)
		}
		ctx = append(ctx, s)
	}
	if f, ok := get(rbRegime); ok {
		s := "行情状态：" + f.Text + cite(f)
		var sub []string
		if a, ok := get(rbADX); ok {
			sub = append(sub, "ADX "+trimNum(a.Value)+cite(a))
		}
		if a, ok := get(rbATRPct); ok {
			sub = append(sub, "ATR 百分位 "+trimNum(a.Value)+cite(a))
		}
		if len(sub) > 0 {
			s += "（" + strings.Join(sub, "，") + "）"
		}
		ctx = append(ctx, s)
	}
	if f, ok := get(rbHTF); ok {
		ctx = append(ctx, f.Text+cite(f))
	}
	if len(ctx) > 0 {
		parts = append(parts, strings.Join(ctx, "；"))
	}
	return parts
}

// readbarLines 是读盘页签的规则摘要：一行结论 + 若干要点。
func readbarLines(p *facts.Pack, prefix string, full bool) []string {
	parts := readbarParts(p, prefix, full)
	if len(parts) == 0 {
		return []string{}
	}
	out := make([]string, 0, len(parts))
	for _, s := range parts {
		out = append(out, s+"。")
	}
	return out
}
