package backtest

// v6-W4a：一句话建策略的本地规则解析（方案 4.7）。
//
// 解析器只认一组固定句式，产出现成的声明式结构（CustomRule / RotationSpec），不执行任何文本：
//   - 条件择时：标的（指数名、6 位代码、本地证券简称）、均线（MA20 / 均线20 / 20 日均线 / 20 日线）、
//     均线交叉、阈值类指标（大盘温度、估值分位、RSI、PE、PB、ROE……）、止损止盈；
//     省略主语的后半句（“跌破卖出”“高于 70 卖出”）沿用前半句的指标与周期；同一段里的“买入…卖出…”会拆开。
//   - 轮动：“从【510300、510500】里每月持有近【60】日涨幅最高的【1】只”。
//
// 识别不了的片段放进 Ignored（不报错），由调用方决定交给模型还是直接提示用户。
// 旧接口（ParseStrategyDraft）保持严格语义：有任何片段识别不了就返回错误。

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"market-thermometer/internal/datasource"
)

type StrategyDraft struct {
	BuyLogic      string       `json:"buyLogic"`
	BuyRules      []CustomRule `json:"buyRules"`
	SellLogic     string       `json:"sellLogic"`
	SellRules     []CustomRule `json:"sellRules"`
	StopLossPct   float64      `json:"stopLossPct"`
	TakeProfitPct float64      `json:"takeProfitPct"`
	TrailingPct   float64      `json:"trailingPct"`
}

// DraftResolver 把原话里的证券代码或简称对到本地证券清单（只读）。
type DraftResolver interface {
	// ResolveCode 认 6 位代码：本地证券清单里的股票或场内基金。
	ResolveCode(code string) (CustomTarget, bool)
	// ResolveName 认证券简称（精确匹配）。
	ResolveName(name string) (CustomTarget, bool)
}

// DraftIgnored 是一段没识别的原话与原因。
type DraftIgnored struct {
	Text   string `json:"text"`
	Reason string `json:"reason"`
}

// 没识别的原因（同一套文字也用于旧接口的错误信息）。
const (
	draftReasonUnknown = "没识别"
	draftReasonNoSide  = "没说是买入还是卖出"
	draftReasonCode    = "本地证券清单里没有这个代码或名称"
)

// DraftParse 是一句话的解析结果。
type DraftParse struct {
	Kind     string        `json:"kind"` // rule | rotation
	Draft    StrategyDraft `json:"draft"`
	Target   *CustomTarget `json:"target,omitempty"`
	Rotation *RotationSpec `json:"rotation,omitempty"`
	Ignored  []DraftIgnored
	Warnings []string
	// Touched 记下原话明确提到的部分（修改时只覆盖这些）：buy、sell、stopLossPct、takeProfitPct、trailingPct、target，
	// 轮动为 universe、lookback、factor、frequency、top。
	Touched map[string]bool
}

// Recognized 表示原话里至少识别出一处。
func (p DraftParse) Recognized() bool { return len(p.Touched) > 0 }

var (
	draftParts    = regexp.MustCompile(`[，,；;。\n！!？?]+`)
	draftMAPat    = `(?:(?:MA|均线)(\d{1,3})|(\d{1,3})(?:个交易日|日|天)(?:移动平均线|均线|线))`
	draftMA       = regexp.MustCompile(`(?i)` + draftMAPat + `(上穿|下穿|金叉|死叉|站上|跌破|高于|低于)` + draftMAPat)
	draftPriceMA  = regexp.MustCompile(`(?i)(?:价格|收盘价|收盘|股价|指数)?(站上|跌破|上穿|下穿|突破|高于|低于)` + draftMAPat)
	draftMetric   = `(大盘温度|温度|估值分位|RSI\d*|PE(?:\(TTM\))?|PB|ROE|股息率|净利润同比|资产负债率|负债率)`
	draftCmpWords = `(不高于|不低于|大于等于|小于等于|大于|小于|高于|低于|达到|超过|跌破|突破|跌到|涨到|>=|<=|≥|≤|>|<)`
	draftNumber   = `(-?\d+(?:\.\d+)?)`
	// 阈值：“温度低于 30”；后置写法：“温度 30 以下”。
	draftThreshold     = regexp.MustCompile(`(?i)` + draftMetric + draftCmpWords + draftNumber)
	draftThresholdPost = regexp.MustCompile(`(?i)` + draftMetric + draftNumber + `(以下|以上)`)
	draftMACD          = regexp.MustCompile(`(?i)(MACD|KDJ)(金叉|死叉)`)
	draftBreakout      = regexp.MustCompile(`(?:突破|创)(\d{1,3})(?:个交易日|日|天)新高|跌破(\d{1,3})(?:个交易日|日|天)新低`)
	// 省略主语：“跌破”“下穿”“高于 70”（沿用上一条规则的指标与周期）。
	draftBareCross     = regexp.MustCompile(`(站上|跌破|突破|上穿|下穿|金叉|死叉)`)
	draftBareThreshold = regexp.MustCompile(draftCmpWords + draftNumber)
	draftRisk          = regexp.MustCompile(`(移动止盈|固定止盈|固定止损|回撤止盈|止盈|止损)(?:线)?(?:改成|改为|调到|调成|设为|设成|为|=)?(\d+(?:\.\d+)?)%`)
	draftRiskPost      = regexp.MustCompile(`(\d+(?:\.\d+)?)%(?:的)?(移动止盈|固定止盈|固定止损|止盈|止损)`)
	draftRiskOff       = regexp.MustCompile(`(?:取消|去掉|不要|不设|关闭)(移动止盈|固定止盈|固定止损|止盈|止损)`)
	draftBuyWords      = []string{"买入", "加仓", "建仓", "买进"}
	draftSellWords     = []string{"卖出", "减仓", "清仓", "卖掉", "离场"}
	draftNoise         = regexp.MustCompile(`(?:买入|加仓|建仓|买进|卖出|减仓|清仓|卖掉|离场|同时|并且|或者|满足|各条件|全部|任一|任意|条件|当前|如果|当|若|则|就|再|时|且|和|并|或|的|后|[%°:：、])`)
	draftTargetEdge    = regexp.MustCompile(`^(?:标的是|标的为|标的|对|用|把|当|若|如果|[:：])+|(?:的时候|时)+$`)

	draftDigits = regexp.MustCompile(`\d+`)
	// 轮动句式。
	draftRotPoolTail = regexp.MustCompile(`(?:这\d*只|这些|几只)$`)
	draftRotPoolSep  = regexp.MustCompile(`[、,/和及与]+`)
	draftRotFreq     = regexp.MustCompile(`每(?:个)?(月|周|星期)|每(\d{1,3})(?:个)?(?:交易日|天|日)|(月度|周度)`)
	draftRotRank     = regexp.MustCompile(`(?:近|最近|过去)?(\d{1,3})(?:个交易日|日|天)(?:的)?(涨跌幅|涨幅|收益率|收益|动量|夏普比率|夏普)`)
	draftRotTop      = regexp.MustCompile(`(?:最高|最大|最强|最好|靠前)?的?(?:前)?(\d{1,2})(?:只|个)`)
	draftRotLook     = regexp.MustCompile(`回看(?:期|周期|天数)?(?:改成|改为|设为|为)?(\d{1,3})(?:个交易日|日|天)?`)
	draftRotNoise    = regexp.MustCompile(`(?:轮动|调仓|持有|买入|改成|改为|换成|只|个|的|最高|最大|最强|最好|排名|靠前|前|每|按|里|中|和|并|[、,:：])`)
)

var draftCmpOp = map[string]string{"≥": "gte", ">=": "gte", "不低于": "gte", "大于等于": "gte", "达到": "gte", "涨到": "gte",
	"≤": "lte", "<=": "lte", "不高于": "lte", "小于等于": "lte", "跌到": "lte",
	">": "gt", "大于": "gt", "高于": "gt", "超过": "gt", "突破": "gt", "<": "lt", "小于": "lt", "低于": "lt", "跌破": "lt"}

var draftMetricType = map[string]string{"温度": "thermo", "大盘温度": "thermo", "估值分位": "valuation", "PE": "pe", "PE(TTM)": "pe", "PB": "pb",
	"ROE": "roe", "股息率": "div_yield", "净利润同比": "profit_yoy", "资产负债率": "debt_ratio", "负债率": "debt_ratio"}

// draftValueRules 是按阈值（Value）比较的规则类型：省略主语的“高于 70”只能沿用这些。
var draftValueRules = map[string]bool{"rsi": true, "roc": true, "bias": true, "kdj": true, "drawdown": true, "vol_ratio": true, "atr_pct": true,
	"thermo": true, "valuation": true, "pe": true, "pb": true, "roe": true, "div_yield": true, "profit_yoy": true, "debt_ratio": true}

// NeedsThreshold 区分比较数值的规则和比较两条线的规则。KDJ 交叉比较 K、D，不用 J 值。
func (r CustomRule) NeedsThreshold() bool {
	return draftValueRules[r.Type] && !(r.Type == "kdj" && (r.Op == "cross_up" || r.Op == "cross_down"))
}

// DraftPeriodRules 是 Param1 表示周期的规则类型（ma_cross 另有 Param2）。
var DraftPeriodRules = map[string]bool{"ma_cross": true, "price_ma": true, "rsi": true, "boll": true, "roc": true, "bias": true, "kdj": true,
	"drawdown": true, "breakout": true, "vol_ratio": true, "atr_pct": true}

type draftAlias struct{ name, code string }

// draftIndexAlias 是原话里可以直接写的指数名（策略指数表里的名称加常见简称），按名称长度降序、再按名称排好，匹配结果与 map 顺序无关。
func draftIndexAlias() []draftAlias {
	set := map[string]string{"沪深300指数": "000300", "HS300": "000300", "上证综指": "000001", "创业板": "399006", "中证全指": "000985"}
	for _, d := range datasource.StrategyIndices() {
		set[draftASCIIUpper(d.Name)] = d.Code
	}
	for _, d := range datasource.MajorIndices {
		set[draftASCIIUpper(d.Short)] = d.Code
	}
	out := make([]draftAlias, 0, len(set))
	for name, code := range set {
		out = append(out, draftAlias{name, code})
	}
	slices.SortFunc(out, func(a, b draftAlias) int {
		if len(a.name) != len(b.name) {
			return len(b.name) - len(a.name)
		}
		return strings.Compare(a.name, b.name)
	})
	return out
}

// draftASCIIUpper 只把 ASCII 字母转大写：字节长度不变，按它算出的下标可以直接切原文。
func draftASCIIUpper(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'a' && c <= 'z' {
			b[i] = c - 'a' + 'A'
		}
	}
	return string(b)
}

// DraftNormalize 全角转半角、去空白和方括号（句式芯片的可改处用【】标出）。
func DraftNormalize(text string) string {
	var b strings.Builder
	for _, r := range text {
		if r >= 0xFF01 && r <= 0xFF5E {
			r -= 0xFEE0
		}
		if unicode.IsSpace(r) || r == 0x3000 || strings.ContainsRune("【】[]「」『』〔〕", r) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// ParseStrategyDraft 是旧接口的严格解析：有任何片段识别不了、或有条件没说买入还是卖出，就返回错误。
func ParseStrategyDraft(text string) (StrategyDraft, error) {
	p := ParseStrategyText(text, nil)
	for _, ig := range p.Ignored {
		if ig.Reason == draftReasonNoSide {
			return p.Draft, fmt.Errorf("请为这段条件指定买入或卖出：%s", ig.Text)
		}
		return p.Draft, fmt.Errorf("无法完整识别条件：%s", ig.Text)
	}
	if p.Kind == "rotation" {
		return p.Draft, fmt.Errorf("轮动句式请用新版一句话建策略")
	}
	return p.Draft, ValidateStrategyDraft(p.Draft)
}

// ParseStrategyText 解析一句话；resolver 为 nil 时只认策略指数表里的指数，不认个股和基金。
func ParseStrategyText(text string, resolver DraftResolver) DraftParse {
	norm := DraftNormalize(text)
	if rot, ok := parseRotationDraft(norm, resolver); ok {
		return rot
	}
	return parseRuleDraft(norm, resolver)
}

// ---- 条件择时 ----

type draftState struct {
	out      *DraftParse
	resolver DraftResolver
	alias    []draftAlias
	last     *CustomRule
	pending  []CustomRule
	lastSide string
}

func parseRuleDraft(norm string, resolver DraftResolver) DraftParse {
	out := DraftParse{Kind: "rule", Draft: StrategyDraft{BuyLogic: "and", SellLogic: "or", BuyRules: []CustomRule{}, SellRules: []CustomRule{}}, Touched: map[string]bool{}}
	st := &draftState{out: &out, resolver: resolver, alias: draftIndexAlias()}
	for _, raw := range draftParts.Split(norm, -1) {
		part := strings.TrimSpace(raw)
		if part == "" {
			continue
		}
		part = st.risk(part)
		if part == "" {
			continue
		}
		part = st.target(part)
		for _, sub := range draftSplitActions(part) {
			st.clause(sub)
		}
	}
	if len(st.pending) > 0 {
		if st.lastSide != "" {
			st.add(st.lastSide, st.pending, "")
		} else {
			var texts []string
			for _, r := range st.pending {
				texts = append(texts, describeRule(r))
			}
			out.Ignored = append(out.Ignored, DraftIgnored{Text: strings.Join(texts, "，"), Reason: draftReasonNoSide})
		}
	}
	return out
}

// risk 取出止损止盈（“止损 8%”“8% 止损”“止损改成 10%”“取消止损”），返回剩下的文字。
func (st *draftState) risk(part string) string {
	set := func(kind string, value float64) {
		switch kind {
		case "移动止盈", "回撤止盈":
			st.out.Draft.TrailingPct = value
			st.out.Touched["trailingPct"] = true
		case "止盈", "固定止盈":
			st.out.Draft.TakeProfitPct = value
			st.out.Touched["takeProfitPct"] = true
		case "止损", "固定止损":
			st.out.Draft.StopLossPct = value
			st.out.Touched["stopLossPct"] = true
		}
	}
	for _, m := range draftRisk.FindAllStringSubmatch(part, -1) {
		v, _ := strconv.ParseFloat(m[2], 64)
		set(m[1], v)
	}
	part = draftRisk.ReplaceAllString(part, "")
	for _, m := range draftRiskPost.FindAllStringSubmatch(part, -1) {
		v, _ := strconv.ParseFloat(m[1], 64)
		set(m[2], v)
	}
	part = draftRiskPost.ReplaceAllString(part, "")
	for _, m := range draftRiskOff.FindAllStringSubmatch(part, -1) {
		set(m[1], 0)
	}
	part = draftRiskOff.ReplaceAllString(part, "")
	return strings.TrimSpace(part)
}

// target 取出指数名或 6 位代码作为标的（只取第一个），返回剩下的文字。
func (st *draftState) target(part string) string {
	upper := draftASCIIUpper(part)
	// 指数名：取最长的命中（同长取名称序在前的）；后面紧跟 ETF、基金、增强等字样时是基金名，不当指数。
	bestAt, bestLen, bestCode := -1, 0, ""
	for _, a := range st.alias {
		name, code := a.name, a.code
		at := strings.Index(upper, name)
		if at < 0 || len(name) <= bestLen {
			continue
		}
		rest := upper[at+len(name):]
		if strings.HasPrefix(rest, "ETF") || strings.HasPrefix(rest, "LOF") || strings.HasPrefix(rest, "基金") || strings.HasPrefix(rest, "增强") {
			continue
		}
		bestAt, bestLen, bestCode = at, len(name), code
	}
	if bestAt >= 0 {
		end := bestAt + bestLen
		if strings.HasPrefix(part[end:], "指数") {
			end += len("指数")
		}
		if st.out.Target == nil {
			def, _ := datasource.LookupStrategyIndex(bestCode)
			st.out.Target = &CustomTarget{Kind: "index", Code: def.Code, Name: def.Name}
			st.out.Touched["target"] = true
		}
		return part[:bestAt] + part[end:]
	}
	// 6 位代码（后面跟“日”“天”的是周期，不是代码）。
	for _, loc := range draftDigits.FindAllStringIndex(part, -1) {
		if loc[1]-loc[0] != 6 {
			continue
		}
		rest := part[loc[1]:]
		if strings.HasPrefix(rest, "日") || strings.HasPrefix(rest, "天") || strings.HasPrefix(rest, "个交易日") {
			continue
		}
		code := part[loc[0]:loc[1]]
		t, ok := st.resolveCode(code)
		if !ok {
			st.out.Ignored = append(st.out.Ignored, DraftIgnored{Text: code, Reason: draftReasonCode})
		} else if st.out.Target == nil {
			st.out.Target = &t
			st.out.Touched["target"] = true
		}
		return part[:loc[0]] + part[loc[1]:]
	}
	return part
}

func (st *draftState) resolveCode(code string) (CustomTarget, bool) {
	if st.resolver != nil {
		if t, ok := st.resolver.ResolveCode(code); ok {
			return t, true
		}
	}
	if def, ok := datasource.LookupStrategyIndex(code); ok {
		return CustomTarget{Kind: "index", Code: def.Code, Name: def.Name}, true
	}
	return CustomTarget{}, false
}

// draftSplitActions 拆开同一段里的“买入…卖出…”：动作词在句尾时按动作词之后拆，在句首时按动作词之前拆。
func draftSplitActions(part string) []string {
	type hit struct{ at, end int }
	var hits []hit
	for _, w := range append(slices.Clone(draftBuyWords), draftSellWords...) {
		for i := 0; ; {
			j := strings.Index(part[i:], w)
			if j < 0 {
				break
			}
			hits = append(hits, hit{i + j, i + j + len(w)})
			i += j + len(w)
		}
	}
	if len(hits) < 2 {
		return []string{part}
	}
	slices.SortFunc(hits, func(a, b hit) int { return a.at - b.at })
	var out []string
	prev := 0
	if hits[0].at == 0 { // 动作词在前：“买入温度低于30卖出温度高于70”
		for _, h := range hits[1:] {
			out = append(out, part[prev:h.at])
			prev = h.at
		}
	} else { // 动作词在后：“温度低于30买入高于70卖出”
		for _, h := range hits[:len(hits)-1] {
			out = append(out, part[prev:h.end])
			prev = h.end
		}
	}
	return append(out, part[prev:])
}

func draftSide(text string) string {
	buy := slices.ContainsFunc(draftBuyWords, func(w string) bool { return strings.Contains(text, w) })
	sell := slices.ContainsFunc(draftSellWords, func(w string) bool { return strings.Contains(text, w) })
	switch {
	case buy && !sell:
		return "buy"
	case sell && !buy:
		return "sell"
	}
	return ""
}

// clause 解析一个只含一个动作（或没有动作）的子句。
func (st *draftState) clause(sub string) {
	side := draftSide(sub)
	rules, rest := st.rules(sub)
	// 剩下的文字先试着当证券简称（“贵州茅台站上 120 日线买入”）。
	if leftover := draftSqueeze(draftNoise.ReplaceAllString(rest, "")); leftover != "" {
		name := draftTargetEdge.ReplaceAllString(draftSqueeze(draftStripActions(rest)), "")
		if st.out.Target == nil && st.resolver != nil && name != "" {
			if t, ok := st.resolver.ResolveName(name); ok {
				st.out.Target = &t
				st.out.Touched["target"] = true
				leftover = ""
			}
		}
		if leftover != "" {
			st.out.Ignored = append(st.out.Ignored, DraftIgnored{Text: draftTrimText(rest), Reason: draftReasonUnknown})
		}
	}
	if len(rules) == 0 {
		return
	}
	if side == "" {
		st.pending = append(st.pending, rules...)
		return
	}
	st.add(side, append(st.pending, rules...), sub)
	st.pending = nil
}

func (st *draftState) add(side string, rules []CustomRule, text string) {
	st.lastSide = side
	if side == "buy" {
		st.out.Draft.BuyRules = append(st.out.Draft.BuyRules, rules...)
		st.out.Touched["buy"] = true
		if strings.Contains(text, "或") || strings.Contains(text, "任一") {
			st.out.Draft.BuyLogic = "or"
		}
		return
	}
	st.out.Draft.SellRules = append(st.out.Draft.SellRules, rules...)
	st.out.Touched["sell"] = true
	if strings.Contains(text, "且") || strings.Contains(text, "同时") {
		st.out.Draft.SellLogic = "and"
	}
}

// draftSqueeze 去掉全部空白（识别时被替换掉的片段留下的是空格）。
func draftSqueeze(s string) string { return strings.Join(strings.Fields(s), "") }

func draftStripActions(s string) string {
	for _, w := range append(slices.Clone(draftBuyWords), draftSellWords...) {
		s = strings.ReplaceAll(s, w, "")
	}
	return strings.TrimSpace(s)
}

func draftTrimText(s string) string {
	s = draftSqueeze(draftStripActions(s))
	r := []rune(s)
	if len(r) > 40 {
		return string(r[:40]) + "…"
	}
	if s == "" {
		return "（空）"
	}
	return s
}

func draftMAPeriod(a, b string) int {
	if a == "" {
		a = b
	}
	n, _ := strconv.Atoi(a)
	return n
}

// rules 识别一个子句里的规则，返回规则和没被识别的剩余文字。
func (st *draftState) rules(part string) ([]CustomRule, string) {
	var out []CustomRule
	push := func(r CustomRule) {
		out = append(out, r)
		rc := r
		st.last = &rc
	}
	part = draftMA.ReplaceAllStringFunc(part, func(v string) string {
		m := draftMA.FindStringSubmatch(v)
		op := map[string]string{"上穿": "cross_up", "金叉": "cross_up", "下穿": "cross_down", "死叉": "cross_down", "站上": "gt", "高于": "gt", "跌破": "lt", "低于": "lt"}[m[3]]
		push(CustomRule{Type: "ma_cross", Op: op, Param1: draftMAPeriod(m[1], m[2]), Param2: draftMAPeriod(m[4], m[5])})
		return " "
	})
	part = draftPriceMA.ReplaceAllStringFunc(part, func(v string) string {
		m := draftPriceMA.FindStringSubmatch(v)
		op := map[string]string{"站上": "gt", "突破": "gt", "高于": "gt", "跌破": "lt", "低于": "lt", "上穿": "cross_up", "下穿": "cross_down"}[m[1]]
		push(CustomRule{Type: "price_ma", Op: op, Param1: draftMAPeriod(m[2], m[3])})
		return " "
	})
	part = draftMACD.ReplaceAllStringFunc(part, func(v string) string {
		m := draftMACD.FindStringSubmatch(v)
		op := "cross_up"
		if m[2] == "死叉" {
			op = "cross_down"
		}
		r := CustomRule{Type: strings.ToLower(m[1]), Op: op}
		if r.Type == "kdj" {
			r.Param1 = 9
		}
		push(r)
		return " "
	})
	part = draftBreakout.ReplaceAllStringFunc(part, func(v string) string {
		m := draftBreakout.FindStringSubmatch(v)
		if m[1] != "" {
			n, _ := strconv.Atoi(m[1])
			push(CustomRule{Type: "breakout", Op: "gt", Param1: n})
		} else {
			n, _ := strconv.Atoi(m[2])
			push(CustomRule{Type: "breakout", Op: "lt", Param1: n})
		}
		return " "
	})
	threshold := func(metric, cmp, num string) {
		v, _ := strconv.ParseFloat(num, 64)
		key := strings.ToUpper(metric)
		r := CustomRule{Op: draftCmpOp[cmp], Value: v}
		if strings.HasPrefix(key, "RSI") {
			r.Type = "rsi"
			r.Param1, _ = strconv.Atoi(strings.TrimPrefix(key, "RSI"))
			if r.Param1 == 0 {
				r.Param1 = 14
			}
		} else {
			r.Type = draftMetricType[key]
		}
		push(r)
	}
	part = draftThreshold.ReplaceAllStringFunc(part, func(v string) string {
		m := draftThreshold.FindStringSubmatch(v)
		threshold(m[1], m[2], m[3])
		return " "
	})
	part = draftThresholdPost.ReplaceAllStringFunc(part, func(v string) string {
		m := draftThresholdPost.FindStringSubmatch(v)
		cmp := "低于"
		if m[3] == "以上" {
			cmp = "高于"
		}
		threshold(m[1], cmp, m[2])
		return " "
	})
	// 省略主语的写法沿用上一条规则（本子句或前面子句里最后识别的一条）。只有去掉这些省略写法、动作词和虚词后
	// 什么都不剩时才沿用：“MACD柱高于0卖出”“跌破3000点卖出”里有认不出的主语，整段算没识别，不能套成上一条规则。
	trial := draftBareCross.ReplaceAllString(draftBareThreshold.ReplaceAllString(part, " "), " ")
	if draftSqueeze(draftNoise.ReplaceAllString(trial, "")) != "" {
		return out, strings.TrimSpace(part)
	}
	part = draftBareThreshold.ReplaceAllStringFunc(part, func(v string) string {
		if st.last == nil || !draftValueRules[st.last.Type] {
			return v
		}
		m := draftBareThreshold.FindStringSubmatch(v)
		val, _ := strconv.ParseFloat(m[2], 64)
		push(CustomRule{Type: st.last.Type, Op: draftCmpOp[m[1]], Param1: st.last.Param1, Param2: st.last.Param2, Value: val})
		return " "
	})
	part = draftBareCross.ReplaceAllStringFunc(part, func(v string) string {
		if st.last == nil {
			return v
		}
		switch st.last.Type {
		case "price_ma":
			op := map[string]string{"站上": "gt", "突破": "gt", "跌破": "lt", "上穿": "cross_up", "金叉": "cross_up", "下穿": "cross_down", "死叉": "cross_down"}[v]
			push(CustomRule{Type: "price_ma", Op: op, Param1: st.last.Param1})
		case "ma_cross", "macd", "kdj":
			op := map[string]string{"站上": "gt", "突破": "gt", "跌破": "lt", "上穿": "cross_up", "金叉": "cross_up", "下穿": "cross_down", "死叉": "cross_down"}[v]
			push(CustomRule{Type: st.last.Type, Op: op, Param1: st.last.Param1, Param2: st.last.Param2})
		default:
			return v
		}
		return " "
	})
	return out, strings.TrimSpace(part)
}

// ---- 轮动 ----

func parseRotationDraft(norm string, resolver DraftResolver) (DraftParse, bool) {
	pool := draftRotPoolSpan(norm)
	if pool == nil || !(draftRotTop.MatchString(norm) || draftRotRank.MatchString(norm) || strings.Contains(norm, "轮动")) {
		return DraftParse{}, false
	}
	out := DraftParse{Kind: "rotation", Touched: map[string]bool{"universe": true}}
	spec := &RotationSpec{Factor: "roc", Frequency: "monthly", Top: 1, Weighting: "equal", Filter: "none"}
	out.Rotation = spec
	alias := draftIndexAlias()
	for _, token := range draftRotPoolSep.Split(draftRotPoolTail.ReplaceAllString(norm[pool[1]:pool[2]], ""), -1) {
		token = strings.TrimSpace(token)
		if token == "" {
			continue
		}
		code := ""
		if validRotationCode(token) {
			if resolver == nil {
				code = token
			} else if t, ok := resolver.ResolveCode(token); ok {
				code = t.Code
			}
		} else if resolver != nil {
			if t, ok := resolver.ResolveName(token); ok && validRotationCode(t.Code) && t.Kind != "index" {
				code = t.Code
			}
		}
		if code == "" {
			reason := draftReasonCode
			if slices.ContainsFunc(alias, func(a draftAlias) bool { return a.name == draftASCIIUpper(token) }) {
				reason = "轮动只支持场内证券代码，指数请换成对应的 ETF"
			}
			out.Ignored = append(out.Ignored, DraftIgnored{Text: token, Reason: reason})
			continue
		}
		if !slices.Contains(spec.Universe, code) {
			spec.Universe = append(spec.Universe, code)
		}
	}
	rest := norm[:pool[0]] + " " + norm[pool[3]:]
	rest = applyRotationEdits(&out, rest)
	if _, ok := out.Touched["lookback"]; !ok {
		spec.Lookback = 20
		out.Warnings = append(out.Warnings, "没说按多少天的涨幅排名，按近 20 个交易日")
	}
	if leftover := draftSqueeze(draftRotNoise.ReplaceAllString(rest, "")); leftover != "" {
		out.Ignored = append(out.Ignored, DraftIgnored{Text: draftTrimText(rest), Reason: draftReasonUnknown})
	}
	return out, true
}

// draftRotPoolSpan 找“从……里”（或“在……中”）的标的池：返回 [整段起点, 池起点, 池终点, 整段终点]。
// 优先取第一个“里 / 里面 / 当中 / 之中”；都没有时取“每 / 持有 / 按”之前最后一个“中”（名称里也可能有“中”，如中证500ETF）。
func draftRotPoolSpan(s string) []int {
	i, word := strings.Index(s, "从"), "从"
	if i < 0 {
		i, word = strings.Index(s, "在"), "在"
	}
	if i < 0 {
		return nil
	}
	start := i + len(word)
	after := s[start:]
	end, termLen := -1, 0
	for _, term := range []string{"里面", "当中", "之中", "里"} {
		if j := strings.Index(after, term); j > 0 && (end < 0 || j < end) {
			end, termLen = j, len(term)
		}
	}
	if end < 0 {
		limit := len(after)
		for _, stop := range []string{"每", "持有", "按"} {
			if j := strings.Index(after, stop); j >= 0 && j < limit {
				limit = j
			}
		}
		if j := strings.LastIndex(after[:limit], "中"); j > 0 {
			end, termLen = j, len("中")
		}
	}
	if end <= 0 {
		return nil
	}
	return []int{i, start, start + end, start + end + termLen}
}

// ParseRotationEdit 解析对轮动策略的修改（“改成每周”“持有前 2 只”“回看改成 20 日”），只填原话提到的字段。
func ParseRotationEdit(text string) DraftParse {
	out := DraftParse{Kind: "rotation", Rotation: &RotationSpec{}, Touched: map[string]bool{}}
	for _, raw := range draftParts.Split(DraftNormalize(text), -1) {
		rest := applyRotationEdits(&out, raw)
		if leftover := draftSqueeze(draftRotNoise.ReplaceAllString(rest, "")); leftover != "" {
			out.Ignored = append(out.Ignored, DraftIgnored{Text: draftTrimText(rest), Reason: draftReasonUnknown})
		}
	}
	return out
}

func applyRotationEdits(out *DraftParse, rest string) string {
	spec := out.Rotation
	if m := draftRotFreq.FindStringSubmatch(rest); m != nil {
		switch {
		case m[1] == "月" || m[3] == "月度":
			spec.Frequency, spec.Every = "monthly", 0
		case m[1] == "周" || m[1] == "星期" || m[3] == "周度":
			spec.Frequency, spec.Every = "weekly", 0
		default:
			spec.Frequency = "days"
			spec.Every, _ = strconv.Atoi(m[2])
		}
		out.Touched["frequency"] = true
		rest = draftRotFreq.ReplaceAllString(rest, " ")
	}
	if m := draftRotRank.FindStringSubmatch(rest); m != nil {
		spec.Lookback, _ = strconv.Atoi(m[1])
		spec.Factor = "roc"
		if strings.HasPrefix(m[2], "夏普") {
			spec.Factor = "sharpe"
		}
		out.Touched["lookback"], out.Touched["factor"] = true, true
		rest = draftRotRank.ReplaceAllString(rest, " ")
	}
	if m := draftRotLook.FindStringSubmatch(rest); m != nil {
		spec.Lookback, _ = strconv.Atoi(m[1])
		out.Touched["lookback"] = true
		rest = draftRotLook.ReplaceAllString(rest, " ")
	}
	if m := draftRotTop.FindStringSubmatch(rest); m != nil {
		spec.Top, _ = strconv.Atoi(m[1])
		out.Touched["top"] = true
		rest = draftRotTop.ReplaceAllString(rest, " ")
	}
	return rest
}

// ---- 校验 ----

// 草稿取值范围（方案 4.7：越界整份拒绝）。
const (
	DraftMaxRules   = 12
	DraftMaxPeriod  = 500
	DraftMaxPercent = 300
)

// DraftRuleTypes 与 DraftRuleOps 是草稿允许的规则类型与比较符（与自定义策略引擎一致）。
var (
	DraftRuleTypes = []string{"ma_cross", "price_ma", "rsi", "macd", "boll", "roc", "bias", "kdj", "drawdown", "breakout", "vol_ratio", "atr_pct", "thermo", "valuation", "pe", "pb", "roe", "div_yield", "profit_yoy", "debt_ratio"}
	DraftRuleOps   = []string{"gt", "gte", "lt", "lte", "cross_up", "cross_down"}
)

// 与 indicatorCache 各指标的下限一致，避免引擎悄悄改用其他周期。
func draftMinPeriod(typ string) int {
	switch typ {
	case "roc":
		return 1
	case "kdj":
		return 3
	case "boll":
		return 5
	default:
		if DraftPeriodRules[typ] {
			return 2
		}
		return 0
	}
}

// DraftRuleGuide 供模型生成规则和只读试算共用。回撤幅度的方向和成交说明共用映射。
func DraftRuleGuide() string {
	var periods, ops, thresholds []string
	for _, typ := range DraftRuleTypes {
		if (CustomRule{Type: typ}).NeedsThreshold() {
			thresholds = append(thresholds, typ)
		}
		if lo := draftMinPeriod(typ); lo > 0 {
			periods = append(periods, fmt.Sprintf("%s ≥ %d", typ, lo))
		}
	}
	for _, op := range DraftRuleOps {
		ops = append(ops, op+" 表示回撤 "+ruleOpText(CustomRule{Type: "drawdown", Op: op}))
	}
	return fmt.Sprintf("周期上限 %d。param1 必填的规则及最小值为 %s。ma_cross 还需 param2 ≥ 2。其余周期省略或填 0。%s 必须写数字 value（允许 0，不能填 null），kdj 的 cross_up、cross_down 除外。drawdown 的 value 填正数百分比（如 12.5），op 比较带符号跌幅，%s。", DraftMaxPeriod, strings.Join(periods, "、"), strings.Join(thresholds, "、"), strings.Join(ops, "、"))
}

// ValidateDraftRules 只校验新草稿及试算输入，不改变已保存策略的兼容行为。
func ValidateDraftRules(side string, rules []CustomRule) error {
	for i, r := range rules {
		at := fmt.Sprintf("%s[%d]", side, i)
		if !slices.Contains(DraftRuleTypes, r.Type) {
			return fmt.Errorf("%s.type 不在白名单", at)
		}
		if !slices.Contains(DraftRuleOps, r.Op) {
			return fmt.Errorf("%s.op 不在白名单", at)
		}
		lo := draftMinPeriod(r.Type)
		if lo == 0 && r.Param1 != 0 {
			return fmt.Errorf("%s 不使用 param1", at)
		}
		if r.Param1 < lo || r.Param1 > DraftMaxPeriod {
			return fmt.Errorf("%s.param1=%d 超出 %d–%d", at, r.Param1, lo, DraftMaxPeriod)
		}
		if r.Type == "ma_cross" {
			if r.Param2 < lo || r.Param2 > DraftMaxPeriod {
				return fmt.Errorf("%s.param2=%d 超出 %d–%d", at, r.Param2, lo, DraftMaxPeriod)
			}
		} else if r.Param2 != 0 {
			return fmt.Errorf("%s 不使用 param2", at)
		}
		if !finiteDraftValue(r.Value) || math.Abs(r.Value) > 1e6 {
			return fmt.Errorf("%s.value 不是有效数字", at)
		}
		switch r.Type {
		case "thermo", "valuation", "rsi":
			if r.Value < 0 || r.Value > 100 {
				return fmt.Errorf("%s.value=%g 超出 0–100", at, r.Value)
			}
		case "drawdown":
			if math.Abs(r.Value) > 100 {
				return fmt.Errorf("%s.value 回撤幅度超过 100%%", at)
			}
		}
	}
	return nil
}

func ValidateStrategyDraft(d StrategyDraft) error {
	if len(d.BuyRules) < 1 || len(d.BuyRules) > DraftMaxRules || len(d.SellRules) > DraftMaxRules || (len(d.SellRules) == 0 && d.StopLossPct == 0 && d.TakeProfitPct == 0 && d.TrailingPct == 0) {
		return fmt.Errorf("草稿需要买入规则及卖出规则或止盈止损")
	}
	if !slices.Contains([]string{"and", "or"}, d.BuyLogic) || !slices.Contains([]string{"and", "or"}, d.SellLogic) {
		return fmt.Errorf("草稿逻辑须为 and 或 or")
	}
	for _, risk := range []float64{d.StopLossPct, d.TakeProfitPct, d.TrailingPct} {
		if !finiteDraftValue(risk) || risk < 0 || risk > DraftMaxPercent {
			return fmt.Errorf("止盈止损百分比超出范围")
		}
	}
	if err := ValidateDraftRules("buyRules", d.BuyRules); err != nil {
		return err
	}
	return ValidateDraftRules("sellRules", d.SellRules)
}

func finiteDraftValue(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

// ---- 白话说明（服务端确定性生成，不用模型写） ----

var plainOp = map[string]string{"gt": "高于", "gte": "不低于", "lt": "低于", "lte": "不高于", "cross_up": "上穿", "cross_down": "下穿"}

// draftEngineDefaults 是周期写 0 时引擎实际使用的默认周期（与 evalRule 一致）。
var draftEngineDefaults = map[string]int{"ma_cross": 20, "price_ma": 200, "rsi": 14, "boll": 20, "roc": 20, "bias": 20, "kdj": 9,
	"drawdown": 60, "breakout": 20, "vol_ratio": 20, "atr_pct": 14}

// RuleWithEngineDefaults 把用到周期却写 0 的规则补成引擎实际使用的周期（ma_cross 的慢线默认 60），
// 白话说明和交给模型的 base 都用它，免得说明与回测对不上。
func RuleWithEngineDefaults(r CustomRule) CustomRule {
	if d, ok := draftEngineDefaults[r.Type]; ok && r.Param1 <= 0 {
		r.Param1 = d
	}
	if r.Type == "ma_cross" && r.Param2 <= 0 {
		r.Param2 = 60
	}
	return r
}

// plainRule 把一条规则写成白话（“收盘价站上 120 日均线”“大盘温度低于 30”）。
func plainRule(r CustomRule) string {
	r = RuleWithEngineDefaults(r)
	num := func(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }
	switch r.Type {
	case "price_ma":
		word := map[string]string{"gt": "站上", "gte": "站上", "lt": "跌破", "lte": "跌破", "cross_up": "上穿", "cross_down": "下穿"}[r.Op]
		return fmt.Sprintf("收盘价%s %d 日均线", word, r.Param1)
	case "ma_cross":
		return fmt.Sprintf("%d 日均线%s %d 日均线", r.Param1, plainOp[r.Op], r.Param2)
	case "thermo":
		return "大盘温度" + plainOp[r.Op] + " " + num(r.Value)
	case "valuation":
		return "大盘估值分位" + plainOp[r.Op] + " " + num(r.Value)
	case "rsi":
		return fmt.Sprintf("RSI%d %s %s", r.Param1, plainOp[r.Op], num(r.Value))
	case "pe":
		return "PE(TTM)" + plainOp[r.Op] + " " + num(r.Value)
	case "pb":
		return "PB" + plainOp[r.Op] + " " + num(r.Value)
	case "roe", "div_yield", "profit_yoy", "debt_ratio":
		name := map[string]string{"roe": "ROE", "div_yield": "股息率", "profit_yoy": "净利润同比", "debt_ratio": "资产负债率"}[r.Type]
		return name + plainOp[r.Op] + " " + num(r.Value) + "%"
	}
	return describeRule(r)
}

func plainGroup(rules []CustomRule, logic string) string {
	parts := make([]string, 0, len(rules))
	for _, r := range rules {
		parts = append(parts, plainRule(r))
	}
	sep := "，且"
	if logic == "or" {
		sep = "，或"
	}
	var b strings.Builder
	for i, p := range parts {
		if i > 0 {
			b.WriteString(sep)
			if p != "" && p[0] >= '0' && p[0] <= '9' {
				b.WriteString(" ")
			}
		}
		b.WriteString(p)
	}
	return b.String()
}

// plainWhen 在条件后接“时”：以数字或 % 结尾时空一格（“温度低于 30 时”），否则直接接（“站上 120 日均线时”）。
func plainWhen(cond string) string {
	if cond == "" {
		return ""
	}
	last := cond[len(cond)-1]
	if last >= '0' && last <= '9' || last == '%' {
		return cond + " 时"
	}
	return cond + "时"
}

// SummarizeCustomSpec 生成条件择时策略的一句白话说明。v6-W7：这是全站唯一的一份（策略库卡片、编辑页、草稿页、
// 绑定对话框都读服务端给的这一句；internal/strategy/registry.RuleSummary 直接调它），前端不再自己拼。
func SummarizeCustomSpec(s CustomSpec) string {
	var b strings.Builder
	name, code := strings.TrimSpace(s.Target.Name), strings.TrimSpace(s.Target.Code)
	switch {
	case name != "" && code != "" && name != code:
		b.WriteString(name + " " + code)
	case code != "":
		b.WriteString(code)
	default:
		b.WriteString("沪深300 000300")
	}
	b.WriteString("：")
	if s.Plugin != "" {
		b.WriteString("由外部插件「" + s.Plugin + "」给出目标仓位。")
		return b.String()
	}
	if len(s.BuyRules) > 0 {
		b.WriteString(plainWhen(plainGroup(s.BuyRules, s.BuyLogic)) + "买入")
	} else {
		b.WriteString("还没有买入条件")
	}
	var exits []string
	if len(s.SellRules) > 0 {
		exits = append(exits, plainWhen(plainGroup(s.SellRules, s.SellLogic))+"卖出")
	}
	pct := func(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) + "%" }
	if s.StopLossPct > 0 {
		exits = append(exits, "亏损 "+pct(s.StopLossPct)+" 止损")
	}
	if s.TakeProfitPct > 0 {
		exits = append(exits, "盈利 "+pct(s.TakeProfitPct)+" 止盈")
	}
	if s.TrailingPct > 0 {
		exits = append(exits, "从持仓最高点回落 "+pct(s.TrailingPct)+" 止盈")
	}
	if len(exits) > 0 {
		b.WriteString("；" + strings.Join(exits, "；"))
	}
	if s.PositionPct > 0 && s.PositionPct < 1 {
		b.WriteString("；最多 " + pct(math.Round(s.PositionPct*1000)/10) + " 仓位")
	}
	if s.BuyStepPct > 0 {
		b.WriteString("；每次加仓 " + pct(math.Round(s.BuyStepPct*1000)/10))
	}
	if s.SellStepPct > 0 && s.SellStepPct < 1 {
		b.WriteString("；每次减仓 " + pct(math.Round(s.SellStepPct*1000)/10))
	}
	if s.AddDropPct > 0 {
		b.WriteString("；加仓须比上次买入价再跌 " + pct(s.AddDropPct))
	}
	if s.CooldownDays > 0 {
		b.WriteString("；两次加减仓至少间隔 " + strconv.Itoa(s.CooldownDays) + " 个交易日")
	}
	b.WriteString("。")
	return b.String()
}

// SummarizeRotationSpec 生成轮动策略的一句白话说明；names 是代码 → 简称（可为空）。v6-W7：全站唯一的一份
// （registry.RotationSummary 直接调它）。
func SummarizeRotationSpec(s RotationSpec, names map[string]string) string {
	label := func(c string) string {
		if n := strings.TrimSpace(names[c]); n != "" && n != c {
			return n + " " + c
		}
		return c
	}
	codes := make([]string, 0, len(s.Universe))
	for _, c := range s.Universe {
		codes = append(codes, label(c))
	}
	freq := map[string]string{"monthly": "每月", "weekly": "每周"}[s.Frequency]
	if s.Frequency == "days" {
		freq = fmt.Sprintf("每 %d 个交易日", max(1, s.Every))
	}
	factor := map[string]string{"roc": "涨幅", "sharpe": "夏普比率", "slope_r2": "趋势强度"}[s.Factor]
	out := fmt.Sprintf("从 %s 里%s持有近 %d 日%s最高的 %d 只", strings.Join(codes, "、"), freq, s.Lookback, factor, s.Top)
	if s.Weighting == "inverse_vol" {
		out += "，按波动倒数加权"
	} else if s.Top > 1 {
		out += "，等权"
	}
	switch s.Filter {
	case "positive":
		out += "；涨幅为负时不持有"
	case "ma":
		out += fmt.Sprintf("；跌破 %d 日均线时不持有", s.FilterMA)
	}
	if s.SafeAsset != "" && (s.Filter == "positive" || s.Filter == "ma") {
		out += "，改持 " + label(s.SafeAsset)
	}
	return out + "。"
}
