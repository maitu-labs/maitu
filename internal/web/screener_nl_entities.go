package web

import (
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"market-thermometer/internal/screen"
	"market-thermometer/internal/store"
)

// 一句话选股里的上市板块、行业 / 概念与 ST，以及它们是“只要”还是“不要”。
//
// 这几类常混在一句里并列（“不要 ST、创业板和银行”），所以先一起找出来、按并列关系分组，再判断整组要还是不要：
//   - 不要：上市板块换成选其余板块，行业 / 概念写进 exclude，ST 用通达信的“ST板块”；
//   - 说不清要还是不要、或名称没认出来的，都不设条件，列为已忽略并说明，绝不当成“只要”。

type nlEntityKind int

const (
	nlEntMarket nlEntityKind = iota
	nlEntST
	nlEntBoard
	nlEntUnknown // 否定词后面并列着、但没认出来的说法（“不要教培和银行”里的“教培”）
)

type nlEntity struct {
	start, end int
	kind       nlEntityKind
	word       string
}

type nlEntityGroup struct {
	start, end int // 含前后的“不要”“以外”等字
	ents       []nlEntity
	not        bool
	notAll     bool // “……都不要”
	unclear    bool
	marked     bool // 自己带着“只要”“不要”等说法
	afterComma bool // 与前一组只隔一个逗号
	afterOf    bool // 紧跟在前一组后面，中间没有字或只有“的”
}

const (
	nlConn    = `(?:和|与|及|以及|跟|或者?|还有|、)`
	nlNotCore = `(?:没(?:有|开通?)?|不(?:想|需|必|太|怎么|大|再|会|能|得|用|该|应该?|可以?|愿意?|打算|准备|敢)*(?:看好|要|含|包括|包含|看|选|买|考虑|碰|是|在|做|有|喜欢|推荐)|剔除|排除|去掉|去除|除去|除开|除了|过滤掉?|避开|避免|回避|规避|屏蔽|远离|拒绝|无|讨厌|反对|跳过|抛开|撇开|别(?:要|买|选|看|碰|给我|推荐)|除|非)`
	nlNotGlue = `(?:掉|了|买|选|看|碰|含|包括|包含|要|考虑|推荐|给我|在|所有|全部|任何|那些)*`
	// 否定词与后面另一个否定之间的虚词：“不是说不要”“没必要排除”“不用特意剔除”。
	nlNotAux    = `(?:有|是|能|会|必要?|要|想|用|可以?|应该?|该|得|打算|准备|需要?|说|考虑|建议|希望|喜欢|允许|让|去|再|曾|把|将|一定|完全|特意|专门|刻意|全部?|都|敢|了|过|看|买|选|碰|含|包括|包含)*`
	nlNotVerb   = `(?:不要|不看|不选|不买|不碰|不考虑|没有|没|剔除|排除|去掉|去除|除掉|过滤|回避|避开|屏蔽)`
	nlTailFill  = `(?:就|也|都|全部?|一律|一概|统统|通通|可以|先|暂时|坚决|绝对|千万|最好|我|请)*`
	nlChainItem = `(?:\x00+(?:的)?|[^，\x00]{1,24}?)`
	nlRestOK    = `(?:(?:其他|其它|其余|别)的?)?(?:行业|板块|股票|个股)?(?:都|也|全|全部|就)?(?:行|可以|要|好|没问题|没关系)(?:的)?`
)

var (
	nlMarketRe = regexp.MustCompile(`(?:沪深|a股)?(主板|创业板|科创板|北交所)`)
	nlSTRe     = regexp.MustCompile(`\*?st(?:板块|股票|个股|股)?`)
	// 紧跟在板块名后面、说明它是指数名而不是上市板块（“创业板指”“科创板 50”）；“科创板 50 亿以上”不算。
	nlIndexTailRe = regexp.MustCompile(`^(?:(指数?|综指|综合指数?|etf)|(50|100|200)(?:$|[^0-9.亿万元块倍%个只日天]))`)
	nlIndexMoreRe = regexp.MustCompile(`^(?:指数?|etf)?(?:的)?(?:成分股?|成份股?)?`)

	nlStockTailRe = regexp.MustCompile(`^(?:的)?(?:股票|个股|股|交易权限|权限)?`)
	nlJoinRe      = regexp.MustCompile(`^(?:的)?(?:股票|个股|股)?` + nlConn + `(?:沪深|a股)?$`)
	nlCommaRe     = regexp.MustCompile(`^(?:的)?(?:股票|个股|股)?，(?:沪深|a股)?$`)
	nlOnlyHeadRe  = regexp.MustCompile(`(?:只|仅|就)(?:要|看|选|买|在)?$`)
	nlNotHeadRe   = regexp.MustCompile(nlNotCore + nlNotGlue + `$`)
	nlNotStartRe  = regexp.MustCompile(`^` + nlNotCore + nlNotGlue)
	// 否定词与这个名称之间还并列着别的说法：“不要教培和银行”。
	// 已经按别的条件处理掉的说法（\x00）也算一项：“不要小盘股和银行”。
	nlNotChainRe = regexp.MustCompile(nlNotCore + nlNotGlue + `(` + nlChainItem + `(?:` + nlConn + nlChainItem + `)*?)` + nlConn + `$`)
	// 名称后面还并列着别的说法：“不要银行和教培”。
	nlMoreItemRe = regexp.MustCompile(`^` + nlConn + `([^，、\x00]{1,12})`)
	nlSplitRe    = regexp.MustCompile(nlConn)
	nlNotTailRe  = regexp.MustCompile(`^(?:的)?(?:股票|个股|股)?(` + nlTailFill + `)(?:(?:以外|之外|除外)(?:的)?|(?:不要|不看|不选|不买|不碰|不考虑|别要|别选|别买|剔除|排除|去掉|除掉|外)(?:掉|了|吧)*(，|的|\x00|$))`)
	// “银行不要排除”“银行不是不要”：名称后面否定叠否定。
	nlDoubleTailRe = regexp.MustCompile(`^(?:的)?(?:股票|个股|股)?` + nlTailFill + `(?:不|没|别|未|勿)` + nlNotAux + nlNotVerb + `(?:掉|了|吧)*`)
	// 紧挨在否定词前面的另一个（或几个）否定。
	nlOuterNotRe = regexp.MustCompile(`(?:(?:不|没|非|别|未|勿|莫|无|除)` + nlNotAux + `|` + nlNotCore + nlNotGlue + `)+$`)
	// “不要非银行股”：意思确定，就是只要银行。
	nlOnlyOuterRe = regexp.MustCompile(`^(?:不(?:想|需)?(?:要|买|看|选|考虑|碰)|别(?:要|买|选|看|碰)|剔除|排除|去掉|去除|过滤掉?)$`)
	// “能不能不要银行”“有没有不含银行的”：前半句只是在问，不算否定。
	nlAskRe      = regexp.MustCompile(`(?:能不能|可不可以|能否|可否|有没有)$`)
	nlDoubleRe   = regexp.MustCompile(`(?:不|没|非|别|未|勿|莫|无)` + nlNotAux + nlNotCore)
	nlConnTailRe = regexp.MustCompile(nlConn + `$`)
	// “银行要不要都行”“银行可有可无”“有没有银行都行”：两边都可以，不设条件。
	nlEitherWayRe    = regexp.MustCompile(`^(?:的)?(?:股票|个股|股)?(?:(?:要不要|买不买|选不选|看不看|有没有|有无)(?:(?:都|也)?(?:行|可以|无所谓|没关系|随便)|，|、|\x00|$)|(?:就|也|都)?(?:可以|可)没有|可有可无|(?:都|也)?(?:无所谓|随便))`)
	nlEitherWayEndRe = regexp.MustCompile(`^(?:的)?(?:股票|个股|股)?(?:都|也)(?:行|可以|无所谓|没关系|随便)`)
	nlMayRe          = regexp.MustCompile(`(?:可以|可|允许)$`)
	// “别把银行排除”：外层的否定隔着“把”。
	nlOuterBaRe = regexp.MustCompile(`(?:不|没|别|未|勿|莫|无)` + nlNotAux + `$`)
	// “非要银行不可”：是一定要。
	nlMustTailRe = regexp.MustCompile(`^(?:的)?(?:股票|个股|股)?不可`)
	// “除了银行（以外）都行”。
	nlRestTailRe = regexp.MustCompile(`^(?:以外|之外|外)?(?:的)?，?` + nlRestOK)
	// “除了银行还要地产”：银行也要。
	nlAlsoTailRe = regexp.MustCompile(`^(?:以外|之外|外)?(?:的)?，?(?:还|也)(?:要|想|看|选|买|可以|有|包括|喜欢)`)
	// “不是银行就是地产”：两个都行。
	nlEitherTailRe = regexp.MustCompile(`^(?:的)?，?(?:就是|就要|也是)`)
	// “不限主板”“不只创业板”“不介意银行”：不是只要，也不是不要。
	nlUnclearHeadRe = regexp.MustCompile(`不(?:是)?(?:限|止|只|仅|光|局限|一定|介意|在意|在乎|排斥|抗拒)(?:于|在|是|要|看|买|选|有)*$`)
	// “不要自选里的银行”“不要强周期的煤炭”：说不清是不要这个行业，还是要这个行业里别的股票。“不要太贵的银行股”是要银行。
	nlUnclearOfRe = regexp.MustCompile(`(?:不(?:想|需|必)?(?:要|看|选|买|考虑)|别(?:要|买|选|看|碰))` + nlNotGlue + `(?:\x00+(?:里面?|中)?的?|([^，\x00]{1,12})的)$`)
	nlItemTailRe  = regexp.MustCompile(`(?:的)?(?:以外|之外|除外|外)?(?:的)?(?:` + nlRestOK + `)?$`)
	nlNotItemRe   = regexp.MustCompile(nlNotCore + nlNotGlue + `([^，\x00]{2,30})`)
)

// nlLeadRe 是否定词前面的虚词：“也不要…”“但是别选…”。
var nlLeadRe = regexp.MustCompile(`^(?:但是?|不过|也|还|并且|而且|更|最好|就是|请|我|想|再)+`)

// nlSTBoard 是通达信的 ST 概念板块。
const nlSTBoard = "ST板块"

type nlPolarity int

const (
	nlPolarityNone    nlPolarity = iota // 看着像、其实不是否定：“特别看…”“有没有主板的”
	nlPolarityNot                       // 不要
	nlPolarityOnly                      // 只要：“不要非银行股”
	nlPolarityUnclear                   // 否定叠否定或是在问：“不排除银行”“不能没有银行”“是不是银行”，不猜
)

// nlJudge 判断名称前面的否定词 word 真正的意思；before 是它前面的文字。start 是整个说法（含外层否定）在 before+word 里的起点。
func nlJudge(before, word string) (pol nlPolarity, start int) {
	if strings.HasPrefix(word, "别") && strings.HasSuffix(before, "特") || (strings.HasPrefix(word, "没") || strings.HasPrefix(word, "无")) && strings.HasSuffix(before, "有") {
		return nlPolarityNone, len(before)
	}
	if may := nlMayRe.FindString(before); may != "" && strings.HasPrefix(word, "没") { // “可以没有银行”
		return nlPolarityUnclear, len(before) - len(may)
	}
	before = strings.TrimSuffix(before, nlAskRe.FindString(before))
	if r := []rune(word); len(r) > 1 && r[0] == '不' && strings.HasSuffix(before, string(r[1])) { // “是不是”“要不要”
		return nlPolarityUnclear, len(before) - len(string(r[1]))
	}
	if strings.HasPrefix(word, "非") && nlConnTailRe.MatchString(before) && nlNotChainRe.MatchString(before) { // “不要小盘股和非银行股”
		return nlPolarityUnclear, len(before)
	}
	for from := 0; from < len(before); {
		m := nlOuterNotRe.FindStringIndex(before[from:])
		if m == nil {
			break
		}
		at := from + m[0]
		if strings.HasPrefix(before[at:], "别") && strings.HasSuffix(before[:at], "特") { // “特别排除银行”
			from = at + len("别")
			continue
		}
		if word == "非" && nlOnlyOuterRe.MatchString(before[at:]) {
			return nlPolarityOnly, at
		}
		return nlPolarityUnclear, at
	}
	return nlPolarityNot, len(before)
}

// negatedAt 报告 pos 处的说法前面是不是否定（“不要小盘股”“不要银行和小盘股”）；word 是紧挨着的否定词，中间隔着别的说法时为空。
func (p *nlParser) negatedAt(pos int) (word string, not bool) {
	head := p.text[:pos]
	if m := nlNotHeadRe.FindStringIndex(head); m != nil {
		if pol, start := nlJudge(head[:m[0]], head[m[0]:]); pol != nlPolarityNone {
			return head[start:], true
		}
	}
	m := nlNotChainRe.FindStringIndex(head)
	if m == nil {
		return "", false
	}
	pol, _ := nlJudge(head[:m[0]], head[m[0]:])
	return "", pol != nlPolarityNone
}

// restoreLists 把规范化时与逗号合并的顿号还原：并列（“银行、地产”）与断句（“不要银行，地产”）要分开看。
func (p *nlParser) restoreLists() {
	list := nlNormalizeText(p.res.Text, true)
	if len(list) != len(p.text) {
		return
	}
	b := []byte(p.text)
	for i := 0; i+3 <= len(b); i++ {
		if list[i:i+3] == "、" && string(b[i:i+3]) == "，" {
			copy(b[i:], "、")
		}
	}
	p.text = string(b)
}

func (p *nlParser) plainBoards() []store.Board {
	out := make([]store.Board, len(p.boards))
	for i, b := range p.boards {
		out[i] = b.Board
	}
	return out
}

// findEntities 找出全部上市板块、ST 与行业 / 概念的说法，重叠时取靠前、较长的。
func (p *nlParser) findEntities() []nlEntity {
	var all []nlEntity
	for _, loc := range nlMarketRe.FindAllStringSubmatchIndex(p.text, -1) {
		if m := nlIndexTailRe.FindStringSubmatchIndex(p.text[loc[1]:]); m != nil {
			end := loc[1] + max(m[3], m[5])
			end += len(nlIndexMoreRe.FindString(p.text[end:]))
			p.ignored = append(p.ignored, nlIgnored{Text: p.text[loc[0]:end], Reason: "这是指数，选股页不能按指数成分筛，已忽略"})
			p.consume(loc[0], end)
			continue
		}
		all = append(all, nlEntity{loc[0], loc[1], nlEntMarket, p.text[loc[2]:loc[3]]})
	}
	letter := func(i int) bool { return i >= 0 && i < len(p.text) && p.text[i] >= 'a' && p.text[i] <= 'z' }
	for _, loc := range nlSTRe.FindAllStringIndex(p.text, -1) {
		if !letter(loc[0]-1) && !letter(loc[1]) {
			all = append(all, nlEntity{loc[0], loc[1], nlEntST, "ST"})
		}
	}
	words := map[string]bool{}
	for _, b := range p.boards {
		if n := strings.ToLower(b.Name); utf8.RuneCountInString(n) >= 2 {
			words[n] = true
		}
	}
	if len(p.boards) > 0 {
		for _, a := range store.BoardAliases {
			for _, w := range a.Words {
				words[w] = true
			}
		}
		for w := range store.BoardGroups {
			words[w] = true
		}
	}
	for w := range words {
		if !strings.Contains(p.text, w) {
			continue
		}
		for _, loc := range regexp.MustCompile(regexp.QuoteMeta(w)+nlIndustrySuffix).FindAllStringIndex(p.text, -1) {
			if w == "非银" && strings.HasPrefix(p.text[loc[0]:], "非银行") { // “非银行股”是不要银行
				continue
			}
			all = append(all, nlEntity{loc[0], loc[1], nlEntBoard, w})
		}
	}
	sort.Slice(all, func(i, j int) bool {
		a, b := all[i], all[j]
		if a.start != b.start {
			return a.start < b.start
		}
		if a.end != b.end {
			return a.end > b.end
		}
		if a.kind != b.kind {
			return a.kind < b.kind
		}
		return len(a.word) > len(b.word)
	})
	out, last := all[:0], 0
	for _, e := range all {
		if e.start >= last && !strings.ContainsRune(p.text[e.start:e.end], 0) {
			out, last = append(out, e), e.end
		}
	}
	return out
}

// groupEntities 把并列的说法分成组，并判断每组是要、不要，还是说不清。
func (p *nlParser) groupEntities(ents []nlEntity) []nlEntityGroup {
	var groups []nlEntityGroup
	for _, e := range ents {
		if n := len(groups); n > 0 {
			g := &groups[n-1]
			prev := g.ents[len(g.ents)-1]
			between := p.text[prev.end:e.start]
			if nlJoinRe.MatchString(between) || (between == "" && prev.kind == e.kind) {
				g.ents, g.end = append(g.ents, e), e.end
				continue
			}
			groups = append(groups, nlEntityGroup{start: e.start, end: e.end, ents: []nlEntity{e},
				afterComma: nlCommaRe.MatchString(between), afterOf: between == "" || between == "的"})
			continue
		}
		groups = append(groups, nlEntityGroup{start: e.start, end: e.end, ents: []nlEntity{e}})
	}
	prevEnd := 0
	for i := range groups {
		g := &groups[i]
		first, last := g.ents[0].start, g.end
		next := len(p.text)
		if i+1 < len(groups) {
			next = groups[i+1].ents[0].start
		}
		head, tail := p.text[prevEnd:first], p.text[last:]
		headNot, headWord, only := false, "", false
		// judge 按 nlJudge 的结论记到这一组；不是否定时返回 false，继续看别的说法。
		judge := func(at, wordEnd int) bool {
			pol, start := nlJudge(head[:at], head[at:wordEnd])
			if pol == nlPolarityNone {
				return false
			}
			headNot, headWord, g.start = true, head[at:wordEnd], prevEnd+start
			g.unclear, only = pol == nlPolarityUnclear, pol == nlPolarityOnly
			// “不要创业板和非银行股”：前一组的“不要”管不管得到这里说不清。
			if i > 0 && groups[i-1].not && strings.HasPrefix(headWord, "非") && nlSplitRe.FindString(head[:at]) == head[:at] && at > 0 {
				g.unclear = true
			}
			return true
		}
		notHead, notChain := nlNotHeadRe.FindStringIndex(head), nlNotChainRe.FindStringSubmatchIndex(head)
		if m := nlUnclearHeadRe.FindStringIndex(head); m != nil {
			g.unclear, g.marked, g.start = true, true, prevEnd+m[0]
		} else if notHead != nil && judge(notHead[0], len(head)) {
			// 已记下
		} else if strings.HasSuffix(head, "不") && strings.HasPrefix(g.ents[0].word, "含") { // “不含H股”，板块名就叫“含H股”
			headNot, headWord, g.start = true, "不", first-len("不")
		} else if m := notChain; m != nil && judge(m[0], m[2]) {
			at := prevEnd + m[2]
			items := head[m[2]:m[3]]
			g.unclear = g.unclear || nlNotStartRe.MatchString(items) // “不是不要教培和银行”
			for _, item := range nlSplitRe.Split(items, -1) {
				if g.unclear {
					break
				}
				if item != "" && !strings.ContainsRune(item, 0) {
					g.ents = append(g.ents, nlEntity{at, at + len(item), nlEntUnknown, item})
				}
			}
		} else if m := nlUnclearOfRe.FindStringSubmatch(head); m != nil && g.ents[0].kind == nlEntBoard && !strings.ContainsAny(m[1], "太很过亏") {
			g.unclear, g.marked = true, true
		} else if m := nlOnlyHeadRe.FindStringIndex(head); m != nil {
			g.marked, g.start = true, prevEnd+m[0]
		}
		g.not, g.marked = headNot, g.marked || headNot
		g.end = last + len(nlStockTailRe.FindString(tail))
		except := strings.HasPrefix(headWord, "除")
		double := nlDoubleTailRe.FindString(tail)
		ba := ""
		if strings.HasSuffix(head, "把") || strings.HasSuffix(head, "将") {
			ba = nlOuterBaRe.FindString(head)
		}
		either := nlEitherWayRe.FindString(tail)
		if either == "" && (strings.HasSuffix(head, "有没有") || strings.HasSuffix(head, "有无")) {
			either = nlEitherWayEndRe.FindString(tail)
		}
		switch {
		case either != "":
			g.unclear, g.marked, g.end = true, true, last+len(strings.TrimRight(either, "，、\x00"))
		case strings.HasPrefix(headWord, "非") && nlMustTailRe.MatchString(tail):
			g.unclear, g.end = true, last+len(nlMustTailRe.FindString(tail))
		case ba != "" && nlNotTailRe.MatchString(tail):
			g.unclear, g.marked, g.start, g.end = true, true, first-len(ba), last+len(strings.TrimRight(nlNotTailRe.FindString(tail), "，、\x00"))
		case double != "":
			g.unclear, g.marked, g.end = true, true, last+len(double)
		case except && nlAlsoTailRe.MatchString(tail):
			g.not, g.end = false, last+len(nlAlsoTailRe.FindString(tail))
		case (strings.HasPrefix(headWord, "不是") || strings.HasPrefix(headWord, "非")) && nlEitherTailRe.MatchString(tail):
			g.unclear = true
		case except && nlRestTailRe.MatchString(tail):
			g.end = last + len(nlRestTailRe.FindString(tail))
		default:
			if m := nlNotTailRe.FindStringSubmatchIndex(tail); m != nil {
				end := m[1]
				if m[4] >= 0 {
					end = m[4] // 后面的逗号不算在内
				}
				if headNot && !(strings.Contains(tail[:end], "外") && except) {
					g.unclear = true // “不要主板以外的”“非银行不买”：双重否定
				}
				g.not, g.marked, g.notAll, g.end = true, true, strings.ContainsAny(tail[m[2]:m[3]], "都全律概统通"), last+end
			}
		}
		if only && !g.unclear {
			if g.not = false; len(g.ents) > 1 { // “不要非银行和地产”：说不清地产
				g.unclear = true
			}
		}
		// “不要银行和教培”：后面并列着没认出来的说法，一起算不要。
		for g.not && !g.unclear {
			m := nlMoreItemRe.FindStringSubmatchIndex(p.text[g.end:])
			if m == nil || g.end+m[1] > next {
				break
			}
			item := p.text[g.end+m[2] : g.end+m[3]]
			if cut := nlSplitRe.FindStringIndex(item); cut != nil {
				item = item[:cut[0]]
			}
			full := item
			item = strings.TrimSuffix(item, nlItemTailRe.FindString(item))
			if item == "" || strings.HasPrefix(item, "要") || strings.HasPrefix(item, "只") || strings.Contains(item, "不") {
				break
			}
			at := g.end + m[2]
			g.ents = append(g.ents, nlEntity{at, at + len(item), nlEntUnknown, item})
			g.end = at + len(full)
		}
		prevEnd = g.end
	}
	// “创业板，科创板都不要”：前一个也算；只隔逗号、一个说了不要另一个没说的，说不清另一个是要还是不要。
	for i := 1; i < len(groups); i++ {
		a, b := &groups[i-1], &groups[i]
		if a.unclear && b.afterComma && !b.marked { // “不是不要银行，地产”
			b.unclear = true
		}
		if a.not == b.not || a.unclear || b.unclear || (!b.afterComma && !b.afterOf) {
			continue
		}
		onlyST := func(g *nlEntityGroup) bool {
			return !slices.ContainsFunc(g.ents, func(e nlEntity) bool { return e.kind != nlEntST })
		}
		switch {
		case b.afterOf: // “不要创业板的银行股”：说不清银行股本身要不要；“剔除 ST 的银行股”“不要银行的主板股”是清楚的
			if a.not && !b.marked && a.ents[0].kind == nlEntMarket && b.ents[0].kind == nlEntBoard {
				b.unclear = true
			}
		case b.notAll && !a.marked:
			a.not = true
		case a.not && !b.marked && !onlyST(a):
			b.unclear = true
		case b.not && !a.marked && !onlyST(b):
			a.unclear = true
		}
	}
	return groups
}

// parseEntities 把各组写进条件。
func (p *nlParser) parseEntities() {
	p.restoreLists()
	groups := p.groupEntities(p.findEntities())
	var marketOnly, marketNot, marketPhrases []string
	marketUnclear := false
	type span struct{ start, end int }
	var done []span
	for _, g := range groups {
		phrase := p.text[g.start:g.end]
		hasMarket, unresolved := false, false
		for _, e := range g.ents {
			switch {
			case e.kind == nlEntMarket:
				hasMarket = true
				marketUnclear = marketUnclear || g.unclear
				if g.not {
					marketNot = append(marketNot, e.word)
				} else {
					marketOnly = append(marketOnly, e.word)
				}
			case g.unclear:
				p.ignored = append(p.ignored, nlIgnored{Text: phrase, Reason: nlUnclearReason(strings.ReplaceAll(p.text[e.start:e.end], "st", "ST"))})
			case e.kind == nlEntST && !g.not:
				p.ignored = append(p.ignored, nlIgnored{Text: p.text[e.start:e.end], Reason: "选股页暂不支持只看 ST，已忽略"})
			case e.kind == nlEntST:
				if !p.exclude(nlSTBoard, phrase, "rule") {
					p.ignored = append(p.ignored, nlIgnored{Text: phrase, Reason: "本地没有 ST 板块数据，没有按 ST 过滤（多因子回测里可以剔除 ST），已忽略"})
				}
			case g.not:
				if !p.exclude(e.word, phrase, "rule") {
					p.ignored = append(p.ignored, nlIgnored{Text: e.word, Reason: p.excludeMiss(e.word)})
				}
			default:
				unresolved = !p.include(e, p.text[e.start:e.end]) || unresolved
			}
		}
		if hasMarket {
			marketPhrases = append(marketPhrases, phrase)
		}
		if !unresolved {
			done = append(done, span{g.start, g.end})
		}
	}
	for _, s := range done {
		p.consume(s.start, s.end)
	}
	p.applyMarkets(marketOnly, marketNot, marketPhrases, marketUnclear)
	p.parseExcludedNames()
}

// include 按“只要”处理一个行业 / 概念；没有对应板块时返回 false（留给后面当没识别的说法）。
func (p *nlParser) include(e nlEntity, phrase string) bool {
	if _, group := store.BoardGroups[e.word]; group { // “金融股”对应几个行业，一次只能按一个筛，不猜
		return false
	}
	targets := []string{e.word}
	for _, a := range store.BoardAliases {
		if slices.Contains(a.Words, e.word) {
			targets = append(slices.Clone(a.Targets), e.word)
			break
		}
	}
	for _, t := range targets {
		if b, alts, ok := p.resolveBoardLower(t); ok {
			p.applyBoard(b, alts, phrase, "rule")
			return true
		}
	}
	return false
}

// exclude 把一个说法加进排除条件；认不出来时返回 false。
func (p *nlParser) exclude(word, phrase, source string) bool {
	hit, _ := store.ResolveExcludeBoards(p.plainBoards(), word)
	if len(hit) == 0 {
		return false
	}
	codes := screen.SplitList(p.res.Filters["exclude"])
	for _, h := range hit {
		if slices.Contains(codes, h.Code) {
			continue
		}
		if len(codes) >= screen.MaxExclude {
			p.ignored = append(p.ignored, nlIgnored{Text: h.Name, Reason: "排除的行业或概念太多，已忽略"})
			continue
		}
		codes = append(codes, h.Code)
		for _, b := range p.boards {
			if b.Code == h.Code {
				p.res.Boards[b.Code] = nlBoard{Code: b.Code, Name: b.Name, Kind: b.Kind, Members: b.Members}
			}
		}
	}
	if old := p.res.Phrases["exclude"]; old != "" && !strings.Contains(old, phrase) {
		phrase = old + "、" + phrase
	} else if old != "" {
		phrase = old
	}
	p.res.Filters["exclude"], p.res.Phrases["exclude"] = strings.Join(codes, ","), phrase
	if p.res.Sources["exclude"] == "" || source == "ai" {
		p.res.Sources["exclude"] = source
	}
	names := make([]string, len(codes))
	for i, c := range codes {
		names[i] = p.res.Boards[c].Name
	}
	p.res.Notes["exclude"] = "“" + phrase + "”按去掉" + strings.Join(names, "、") + "理解"
	return true
}

// phraseNegated：模型给的原话片段在句子里是否定的（“不要教培”），这时不能按“只要”处理。
func (p *nlParser) phraseNegated(phrase string) bool {
	text, n := nlNormalizeText(p.res.Text, true), nlNormalizeText(phrase, true)
	if n == "" {
		return false
	}
	if nlNotStartRe.MatchString(n) {
		return true
	}
	at := strings.Index(text, n)
	if at < 0 {
		return false
	}
	_, not := (&nlParser{text: text}).negatedAt(at)
	return not || nlNotTailRe.MatchString(text[at+len(n):])
}

// phraseUnclear：模型给的片段所在那一小句里否定叠否定（“不排除卖房子的”），模型怎么说都不设条件。
func (p *nlParser) phraseUnclear(phrase string) bool {
	text, n := nlNormalizeText(p.res.Text, true), nlNormalizeText(phrase, true)
	at := strings.Index(text, n)
	if n == "" || at < 0 {
		return false
	}
	from, to := 0, len(text)
	if i := strings.LastIndex(text[:at], "，"); i >= 0 {
		from = i + len("，")
	}
	if i := strings.Index(text[at:], "，"); i >= 0 {
		to = at + i
	}
	return nlDoubleRe.MatchString(text[from:to])
}

func nlUnclearReason(name string) string {
	return "没看清“" + name + "”是只要还是不要，已忽略；可以写成“只要…”或“不要…”"
}

func (p *nlParser) excludeMiss(word string) string {
	_, near := store.ResolveExcludeBoards(p.plainBoards(), word)
	if len(near) > 0 {
		return "没识别出这是哪个行业或概念，没有排除它；相近的有：" + strings.Join(near, "、")
	}
	return "没识别出这是哪个行业或概念，没有排除它"
}

// parseExcludedNames 处理“不要电商”这类：说法本身不是板块原名，但能认成行业。认不出的留在原文里交给模型或列为没识别。
func (p *nlParser) parseExcludedNames() {
	for from := 0; ; {
		m := nlNotItemRe.FindStringSubmatchIndex(p.text[from:])
		if m == nil {
			return
		}
		start, itemStart, end := from+m[0], from+m[2], from+m[1]
		from = end
		pol, outer := nlJudge(p.text[:start], p.text[start:itemStart])
		if pol == nlPolarityNone {
			continue
		}
		list := p.text[itemStart:end]
		list = strings.TrimSuffix(list, nlItemTailRe.FindString(list))
		phrase := p.text[start:end]
		var hit, miss []string
		for _, item := range nlSplitRe.Split(list, -1) {
			if item == "" {
				continue
			}
			if boards, _ := store.ResolveExcludeBoards(p.plainBoards(), item); len(boards) > 0 {
				hit = append(hit, item)
			} else {
				miss = append(miss, item)
			}
		}
		if len(hit) == 0 {
			continue
		}
		if pol != nlPolarityNot { // “不排除电商”
			p.ignored = append(p.ignored, nlIgnored{Text: p.text[outer:end], Reason: nlUnclearReason(strings.Join(hit, "、"))})
			p.consume(outer, end)
			continue
		}
		for _, item := range hit {
			p.exclude(item, phrase, "rule")
		}
		for _, item := range miss {
			p.ignored = append(p.ignored, nlIgnored{Text: item, Reason: p.excludeMiss(item)})
		}
		p.consume(start, end)
	}
}

// leftoverReason 说明一段没识别的说法；“不要…”开头的明确写没有排除，不只说暂不支持。
func (p *nlParser) leftoverReason(seg string) string {
	seg = nlLeadRe.ReplaceAllString(seg, "")
	if m := nlNotStartRe.FindString(seg); m != "" && len(m) < len(seg) {
		word := seg[len(m):]
		_, near := store.ResolveExcludeBoards(p.plainBoards(), strings.TrimSuffix(word, nlItemTailRe.FindString(word)))
		if len(near) > 0 {
			return "没识别出要排除的是什么，没有排除它；相近的有：" + strings.Join(near, "、")
		}
		return "没识别出要排除的是什么，没有排除它"
	}
	return "暂不支持，已忽略"
}

// applyMarkets 写上市板块条件。“不要创业板”换成选其余板块；说不清、或排除后一个不剩时不设条件。
func (p *nlParser) applyMarkets(only, not, phrases []string, unclear bool) {
	if len(phrases) == 0 {
		return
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
		if len(not) > 0 {
			p.res.Notes["market"] = "“" + phrase + "”按只选" + strings.Join(labels, "、") + "理解"
		}
	}
}
