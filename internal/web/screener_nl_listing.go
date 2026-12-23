package web

import (
	"math"
	"regexp"
	"slices"
	"strings"

	"market-thermometer/internal/screen"
)

// 一句话选股里的约数价格、代码开头与上市板块。

const nlAbout = `(?:左右|上下|附近)`

var (
	// “4 元左右”；前面带方向词（“低于 4 元左右”）时只设一边。
	nlAboutPriceRe = regexp.MustCompile(`(最新价|收盘价|股价|现价|价格|价位)?(?:在|大约|大概|约)*(` + nlGE + `|` + nlLE + `)?(?:在|大约|大概|约)*(\d+(?:\.\d+)?)(?:元|块)钱?` + nlAbout + `(` + nlGE + `|` + nlLE + `)?`)
	// 没写“股价”时，约数前面只能是句首或这些词，免得把“某某价 4 元左右”当成股价。
	nlAboutLeadRe = regexp.MustCompile(`(?:股票|个股|股|的|找出?|选出?|筛选?出?|买|要|看|是|主板|创业板|科创板|北交所|开头|打头|几只|一些|一下|和|且|并)$`)
	nlSegmentRe   = regexp.MustCompile(`[^，\x00]*$`)
	nlPrefixRe    = regexp.MustCompile(`(?:股票)?(?:代码)?(?:以|是)?(\d{1,6})(?:开头|打头)`)

	nlMarketRe = regexp.MustCompile(`(?:沪深|a股)?(主板|创业板|科创板|北交所)`)
	// 紧跟在板块名后面、说明它是指数名而不是上市板块（“创业板指”“科创板 50”）；“科创板 50 亿以上”不算。
	nlIndexTailRe = regexp.MustCompile(`^(?:(指数?|综指|综合指数?|etf)|(50|100|200)(?:$|[^0-9.亿万元块倍%个只日天]))`)
	nlIndexMoreRe = regexp.MustCompile(`^(?:指数?|etf)?(?:的)?(?:成分股?|成份股?)?`)
	nlStockTailRe = regexp.MustCompile(`^(?:的)?(?:股票|个股|股|交易权限|权限)?`)
	nlJoinRe      = regexp.MustCompile(`^(?:的)?(?:股票|个股|股)?(?:和|与|及|以及|跟|或者?|还有)(?:沪深|a股)?$`)
	nlCommaRe     = regexp.MustCompile(`^(?:的)?(?:股票|个股|股)?，(?:沪深|a股)?$`)
	nlOnlyHeadRe  = regexp.MustCompile(`(?:只|仅|就)(?:要|看|选|买|在)?$`)
	// 板块名前后的否定说法。
	nlNotHeadRe = regexp.MustCompile(`(?:没(?:有|开通?)?|不(?:想|需|必|太|怎么)?(?:看好|要|含|包括|包含|看|选|买|考虑|碰|是|在|做|喜欢)|剔除|排除|去掉|去除|除去|除开|除了|过滤掉?|避开|别(?:要|买|选|看|碰)|除|非)(?:掉|了|买|选|看|碰|含|包括|包含|要|考虑|在|所有|全部|任何|那些)*$`)
	nlNotTailRe = regexp.MustCompile(`^(?:的)?(?:股票|个股|股)?(都|全部?|一律)?(?:(?:以外|之外|除外)(?:的)?|(?:不要|不看|不选|不买|不考虑|剔除|排除|去掉|外)(?:掉|了)?(，|的|\x00|$))`)
	// “不限主板”“不只创业板”：不是只要，也不是不要。
	nlUnclearHeadRe = regexp.MustCompile(`不(?:是)?(?:限|止|只|仅|光|局限)(?:于|在|是|要|看)*$`)
)

func (p *nlParser) parseListing() {
	p.parseAboutPrice()
	var prefixes, phrases []string
	for _, loc := range nlPrefixRe.FindAllStringSubmatchIndex(p.text, -1) {
		if v := p.text[loc[2]:loc[3]]; !slices.Contains(prefixes, v) {
			prefixes = append(prefixes, v)
		}
		phrases = append(phrases, p.text[loc[0]:loc[1]])
		p.consume(loc[0], loc[1])
	}
	if len(prefixes) > 0 {
		p.set("prefix", strings.Join(prefixes, ","), "rule", strings.Join(phrases, "、"))
	}
	p.parseMarkets()
}

// parseAboutPrice 识别约数价格：“4 元左右”按上下各 12.5% 取区间；“低于 4 元左右”只设上限。
func (p *nlParser) parseAboutPrice() {
	for _, loc := range nlAboutPriceRe.FindAllStringSubmatchIndex(p.text, -1) {
		g := func(i int) string {
			if loc[2*i] < 0 {
				return ""
			}
			return p.text[loc[2*i]:loc[2*i+1]]
		}
		lead := nlSegmentRe.FindString(p.text[:loc[0]])
		if g(1) == "" && lead != "" && !nlAboutLeadRe.MatchString(lead) && !nlFiller.MatchString(lead) {
			continue
		}
		v, ok := nlParseFloat(g(3))
		if !ok || v <= 0 {
			continue
		}
		phrase := p.text[loc[0]:loc[1]]
		cmp := nlCmp(g(2))
		if cmp == 0 {
			cmp = nlCmp(g(4))
		}
		switch {
		case cmp < 0:
			if p.set("priceMax", nlFormat(v), "rule", phrase) {
				p.res.Notes["priceMax"] = "“" + phrase + "”按不超过 " + nlFormat(v) + " 元理解"
			}
		case cmp > 0:
			if p.set("priceMin", nlFormat(v), "rule", phrase) {
				p.res.Notes["priceMin"] = "“" + phrase + "”按不低于 " + nlFormat(v) + " 元理解"
			}
		default:
			lo, hi := nlFormat(math.Round(v*87.5)/100), nlFormat(math.Round(v*112.5)/100)
			p.set("priceMin", lo, "rule", phrase)
			p.set("priceMax", hi, "rule", phrase)
			p.res.Notes["priceMin"] = "“" + phrase + "”按 " + lo + "–" + hi + " 元理解"
		}
		p.consume(loc[0], loc[1])
	}
}

// nlMarketGroup 是一句话里连着说的几个上市板块（“科创板和北交所”），同要或同不要。
type nlMarketGroup struct {
	start, end  int // 含前后的“不要”“以外”等字
	first, last int // 第一个与最后一个板块名的位置（起点、终点）
	labels      []string
	not         bool
	notAll      bool // “……都不要”
	unclear     bool
	afterComma  bool // 与前一组只隔一个逗号
}

// parseMarkets 识别上市板块。“不要创业板”换成选其余板块；要与不要说不清、或排除后一个不剩时不设条件，列为已忽略并说明。
func (p *nlParser) parseMarkets() {
	var groups []nlMarketGroup
	for _, loc := range nlMarketRe.FindAllStringSubmatchIndex(p.text, -1) {
		if m := nlIndexTailRe.FindStringSubmatchIndex(p.text[loc[1]:]); m != nil {
			end := loc[1] + max(m[3], m[5])
			end += len(nlIndexMoreRe.FindString(p.text[end:]))
			p.ignored = append(p.ignored, nlIgnored{Text: p.text[loc[0]:end], Reason: "这是指数，选股页不能按指数成分筛，已忽略"})
			p.consume(loc[0], end)
			continue
		}
		label := p.text[loc[2]:loc[3]]
		comma := false
		if n := len(groups); n > 0 {
			prev := &groups[n-1]
			between := p.text[prev.last:loc[2]]
			comma = nlCommaRe.MatchString(between)
			if nlJoinRe.MatchString(between) || (comma && p.listedTogether(prev.labels[len(prev.labels)-1], label)) {
				prev.labels, prev.last, prev.end = append(prev.labels, label), loc[3], loc[1]
				continue
			}
		}
		groups = append(groups, nlMarketGroup{start: loc[0], end: loc[1], first: loc[0], last: loc[3], labels: []string{label}, afterComma: comma})
	}
	if len(groups) == 0 {
		return
	}
	prevEnd := 0
	for i := range groups {
		g := &groups[i]
		head := p.text[prevEnd:g.first]
		headNot := false
		if m := nlUnclearHeadRe.FindStringIndex(head); m != nil {
			g.unclear, g.start = true, prevEnd+m[0]
		} else if m := nlNotHeadRe.FindStringIndex(head); m != nil && !nlNotNegated(head[:m[0]], head[m[0]:]) {
			headNot, g.start = true, prevEnd+m[0]
		} else if m := nlOnlyHeadRe.FindStringIndex(head); m != nil {
			g.start = prevEnd + m[0]
		}
		tail := p.text[g.last:]
		g.not, g.end = headNot, g.last+len(nlStockTailRe.FindString(tail))
		if m := nlNotTailRe.FindStringSubmatchIndex(tail); m != nil {
			end := m[1]
			if m[4] >= 0 {
				end = m[4] // 后面的逗号不算在内
			}
			outside := strings.Contains(tail[:end], "外")
			if headNot && (!outside || !strings.HasPrefix(p.text[g.start:], "除")) {
				g.unclear = true // “不要主板以外的”：双重否定
			}
			g.not, g.notAll, g.end = true, m[2] >= 0, g.last+end
		}
		prevEnd = g.end
	}
	// “创业板，科创板都不要”：前一个也算；只隔逗号、一个说了不要另一个没说的，说不清是要还是不要。
	for i := 1; i < len(groups); i++ {
		a, b := &groups[i-1], &groups[i]
		if !b.afterComma || a.not == b.not || b.start != b.first || a.end != a.last+len(nlStockTailRe.FindString(p.text[a.last:])) {
			continue
		}
		if b.notAll && !a.not {
			a.not = true
		} else {
			a.unclear, b.unclear = true, true
		}
	}

	var only, not, phrases []string
	unclear, hasNot := false, false
	for _, g := range groups {
		phrases = append(phrases, p.text[g.start:g.end])
		unclear, hasNot = unclear || g.unclear, hasNot || g.not
		if g.not {
			not = append(not, g.labels...)
		} else {
			only = append(only, g.labels...)
		}
	}
	for _, g := range groups {
		p.consume(g.start, g.end)
	}
	var keys, labels []string
	for _, m := range screen.Markets {
		if !slices.Contains(not, m.Label) && (len(only) == 0 || slices.Contains(only, m.Label)) {
			keys, labels = append(keys, m.Key), append(labels, m.Label)
		}
	}
	phrase := strings.Join(phrases, "、")
	switch {
	case unclear:
		p.ignored = append(p.ignored, nlIgnored{Text: phrase, Reason: "没看清是要还是不要这些板块，已忽略，可在“上市板块”里选"})
	case len(keys) == 0:
		p.ignored = append(p.ignored, nlIgnored{Text: phrase, Reason: "排除后没有剩下的上市板块，已忽略"})
	default:
		p.set("market", strings.Join(keys, ","), "rule", phrase)
		if hasNot {
			p.res.Notes["market"] = "“" + phrase + "”按只选" + strings.Join(labels, "、") + "理解"
		}
	}
}

// nlNotNegated 排除看着像否定的说法：“特别看…”“有没有主板的”。
func nlNotNegated(before, word string) bool {
	return strings.HasPrefix(word, "别") && strings.HasSuffix(before, "特") || strings.HasPrefix(word, "没") && strings.HasSuffix(before, "有")
}

// listedTogether 报告原话里两个板块是不是用顿号并列（规范化后顿号与逗号分不开）。
func (p *nlParser) listedTogether(a, b string) bool {
	return regexp.MustCompile(a + `[的股票个\s]*、\s*(?:沪深|[aA]股)?\s*` + b).MatchString(p.res.Text)
}
