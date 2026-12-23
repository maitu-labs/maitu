package web

import (
	"math"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"market-thermometer/internal/store"
)

// 一句话选股里的价格与代码开头。

const (
	nlAbout     = `(?:左右|上下|附近)`
	nlPriceWord = `(最新价|收盘价|股价|现价|价格|价位)?(?:在|大约|大概|约)*`
	// 方向词；前面的“不要、别”把方向反过来（“不要超过 10 元”是上限）。
	// 只收能放在数字前面的说法：“20 倍以下 10 元以下”里的第一个“以下”管的是 20 倍。
	nlPriceCmp = `(?:(不要|别|不能|不可以?|不得|不想)?(大于等于|大于|高于|超过|超出|不低于|不少于|不小于|至少|起码|多于|>=|≥|>|小于等于|小于|低于|不超过|不高于|不大于|不到|至多|最多|少于|<=|≤|<))?(?:在|大约|大概|约)*`
)

var (
	// “4 元左右”；前面带方向词（“低于 4 元左右”）时只设一边。
	nlAboutPriceRe = regexp.MustCompile(nlPriceWord + nlPriceCmp + `(\d+(?:\.\d+)?)(?:元|块)钱?` + nlAbout + `(` + nlGE + `|` + nlLE + `)?`)
	// “3.5–4.5 元”“3 元到 5 元左右”。
	nlPriceRangeRe = regexp.MustCompile(nlPriceWord + `(\d+(?:\.\d+)?)(?:元|块)?钱?(?:到|至|-|~)(\d+(?:\.\d+)?)(?:元|块)钱?(?:之间|区间|` + nlAbout + `)*`)
	// “5 元以下”“不超过 10 块”；没有方向词的“5 元”不猜。
	nlPriceBoundRe = regexp.MustCompile(nlPriceWord + nlPriceCmp + `(\d+(?:\.\d+)?)(?:元|块)钱?(` + nlGE + `|` + nlLE + `)?`)
	// 前面说的是别的金额（“成交额要 5000 元以下”），或者后面才说是什么（“0.5 元以上的每股收益”）。
	nlMoneyLeadRe = regexp.MustCompile(`(?:` + nlMoneyWord + `)(?:额|率|价格?|金额?|总额|规模)*(?:每天|每日|至少|必须|最好|需要|要|在|是|为|得|应|达到|有)*$`)
	nlMoneyTailRe = regexp.MustCompile(`^(?:的|以上|以下)*(?:` + nlMoneyWord + `|涨|跌|振幅|波动)`)
	nlMoveLeadRe  = regexp.MustCompile(`(?:涨|跌)(?:了|的|去|掉|价|幅|出|过)*$|(?:高|低|差|贵|便宜)(?:了|出|过)$`)
	// “5 元以下成交额大于 1 亿”：后面的金额自成一句，不是在说前面的 5 元。
	nlMoneyOwnRe = regexp.MustCompile(`^(?:` + nlMoneyWord + `|涨|跌|振幅|波动)(?:额|率|幅|跌幅)*(?:在|要|是)?(?:` + nlGE + `|` + nlLE + `|\d)`)
	// 没写“股价”时，约数前面只能是句首或这些词，免得把“某某价 4 元左右”当成股价。
	nlAboutLeadRe = regexp.MustCompile(`(?:股票|个股|股|的|找出?|选出?|筛选?出?|买|要|看|是|主板|创业板|科创板|北交所|开头|打头|几只|一些|一下|和|且|并|以上|以下|以内|现在|目前|etf|lof|基金)$`)
	nlSegmentRe   = regexp.MustCompile(`[^，\x00]*$`)
	nlPrefixRe    = regexp.MustCompile(`(?:股票)?(?:代码)?(?:以|是)?(\d{1,6})(?:开头|打头)`)
)

const nlMoneyWord = `成交|市值|收益|盈利|利润|营收|收入|分红|派息|派现|股息|股利|红利|每股|净资产|现金|负债|资金|融资|目标|发行|行权|成本|转股|增发|定增|回购|均价|溢价|eps|佣金|手续费|本金|仓位|金额|营业`

// barePrice 判断 [start, end) 这段没写“股价”的金额是不是在说股价：看它前后的话。
func (p *nlParser) barePrice(start, end int) bool {
	lead := nlSegmentRe.FindString(p.text[:start])
	tail := p.text[end:]
	if (nlMoneyTailRe.MatchString(tail) && !nlMoneyOwnRe.MatchString(tail)) || nlMoneyLeadRe.MatchString(lead) {
		return false
	}
	if nlMoveLeadRe.MatchString(lead) && !strings.ContainsAny(lead, "没不") { // “涨了 2 元以上”；“没怎么跌的 5 元以下”是股价
		return false
	}
	if lead == "" || nlAboutLeadRe.MatchString(lead) || nlFiller.MatchString(lead) {
		return true
	}
	for _, b := range p.boards { // “白酒 100 元以下”
		if n := strings.ToLower(b.Name); utf8.RuneCountInString(n) >= 2 && strings.HasSuffix(lead, n) {
			return true
		}
	}
	return slices.ContainsFunc(store.BoardAliases, func(a store.BoardAlias) bool {
		return slices.ContainsFunc(a.Words, func(w string) bool { return strings.HasSuffix(lead, w) })
	})
}

// priceCmp 是方向词的方向：1 下限，-1 上限；not 是前面的“不要、别”。
func priceCmp(not, before, after string) int {
	cmp := nlCmp(before)
	if not != "" {
		cmp = -cmp
	}
	if cmp == 0 {
		cmp = nlCmp(after)
	}
	return cmp
}

// parsePrice 识别“3.5–4.5 元”“5 元以下”“不超过 10 块”，写不写“股价”都行。
func (p *nlParser) parsePrice() {
	for _, re := range []*regexp.Regexp{nlPriceRangeRe, nlPriceBoundRe} {
		for from := 0; ; {
			loc := re.FindStringSubmatchIndex(p.text[from:])
			if loc == nil {
				break
			}
			for i := range loc {
				if loc[i] >= 0 {
					loc[i] += from
				}
			}
			// “大于 3 元小于 5 元”：后面的“小于”管的是 5 元。
			if re == nlPriceBoundRe && loc[6] >= 0 && loc[10] >= 0 && loc[11] < len(p.text) && p.text[loc[11]] >= '0' && p.text[loc[11]] <= '9' {
				loc[1], loc[10], loc[11] = loc[10], -1, -1
			}
			from = loc[1]
			g := func(i int) string {
				if loc[2*i] < 0 {
					return ""
				}
				return p.text[loc[2*i]:loc[2*i+1]]
			}
			phrase := p.text[loc[0]:loc[1]]
			if strings.ContainsRune(phrase, 0) || (g(1) == "" && !p.barePrice(loc[0], loc[1])) {
				continue
			}
			if re == nlPriceRangeRe {
				lo, ok1 := nlParseFloat(g(2))
				hi, ok2 := nlParseFloat(g(3))
				if !ok1 || !ok2 || p.ignoreNegated(loc[0], loc[1]) {
					continue
				}
				p.set("priceMin", nlFormat(min(lo, hi)), "rule", phrase)
				p.set("priceMax", nlFormat(max(lo, hi)), "rule", phrase)
			} else {
				v, ok := nlParseFloat(g(4))
				cmp := priceCmp(g(2), g(3), g(5))
				if !ok || cmp == 0 || p.ignoreNegated(loc[0], loc[1]) {
					continue
				}
				p.set(map[int]string{1: "priceMin", -1: "priceMax"}[cmp], nlFormat(v), "rule", phrase)
			}
			p.consume(loc[0], loc[1])
		}
	}
}

func (p *nlParser) parseListing() {
	p.parseAboutPrice()
	p.parsePrice()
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
		if g(1) == "" && !p.barePrice(loc[0], loc[1]) {
			continue
		}
		v, ok := nlParseFloat(g(4))
		if !ok || v <= 0 || p.ignoreNegated(loc[0], loc[1]) {
			continue
		}
		phrase := p.text[loc[0]:loc[1]]
		cmp := priceCmp(g(2), g(3), g(5))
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
