package web

import (
	"math"
	"regexp"
	"slices"
	"strings"
)

// 一句话选股里的约数价格与代码开头。

const nlAbout = `(?:左右|上下|附近)`

var (
	// “4 元左右”；前面带方向词（“低于 4 元左右”）时只设一边。
	nlAboutPriceRe = regexp.MustCompile(`(最新价|收盘价|股价|现价|价格|价位)?(?:在|大约|大概|约)*(` + nlGE + `|` + nlLE + `)?(?:在|大约|大概|约)*(\d+(?:\.\d+)?)(?:元|块)钱?` + nlAbout + `(` + nlGE + `|` + nlLE + `)?`)
	// 没写“股价”时，约数前面只能是句首或这些词，免得把“某某价 4 元左右”当成股价。
	nlAboutLeadRe = regexp.MustCompile(`(?:股票|个股|股|的|找出?|选出?|筛选?出?|买|要|看|是|主板|创业板|科创板|北交所|开头|打头|几只|一些|一下|和|且|并)$`)
	nlSegmentRe   = regexp.MustCompile(`[^，\x00]*$`)
	nlPrefixRe    = regexp.MustCompile(`(?:股票)?(?:代码)?(?:以|是)?(\d{1,6})(?:开头|打头)`)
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
