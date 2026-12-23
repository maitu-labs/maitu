package web

import (
	"encoding/json"
	"strings"
	"testing"

	"market-thermometer/internal/store"
)

// nlExcludeBoards 用真实板块表里的名称与层级（通达信）。
func nlExcludeBoards() []store.BoardWithCount {
	b := func(code, name, kind string, n int) store.BoardWithCount {
		return store.BoardWithCount{Board: store.Board{Code: code, Name: name, Kind: kind}, Members: n}
	}
	return []store.BoardWithCount{
		b("881385", "银行", nlBoardIndustryL1, 42), b("881386", "全国性银行", store.BoardIndustry, 15), b("881389", "地方性银行", store.BoardIndustry, 27),
		b("881393", "非银金融", nlBoardIndustryL1, 78), b("881394", "证券", store.BoardIndustry, 48), b("881395", "保险", store.BoardIndustry, 5),
		b("881396", "多元金融", store.BoardIndustry, 25),
		b("881417", "房地产", nlBoardIndustryL1, 92), b("881418", "房地产开发", store.BoardIndustry, 83),
		b("881130", "酿酒", store.BoardIndustry, 36), b("881135", "白酒", nlBoardIndustryL3, 20), b("880901", "白酒概念", store.BoardConcept, 30),
		b("881230", "医药医疗", nlBoardIndustryL1, 514), b("881231", "化学制药", store.BoardIndustry, 136), b("881252", "医药商业", store.BoardIndustry, 37),
		b("881256", "中药", store.BoardIndustry, 68), b("881326", "消费电子", store.BoardIndustry, 100), b("881428", "教育培训", store.BoardIndustry, 17),
		b("881104", "非金属材料", store.BoardIndustry, 18),
		b("881208", "综合电商", nlBoardIndustryL3, 5), b("881209", "跨境电商", nlBoardIndustryL3, 8), b("881210", "电商服务", nlBoardIndustryL3, 9),
		b("880516", "ST板块", store.BoardConcept, 180), b("880951", "含H股", store.BoardConcept, 160), b("880952", "新能源车", store.BoardConcept, 400),
	}
}

const (
	xBank, xEstate, xBroker, xLiquor, xST = "881385", "881417", "881394", "881135", "880516"
)

func TestNLRulesExcludeIndustries(t *testing.T) {
	boards := nlExcludeBoards()
	noChiNext := "main,star,bse"
	for text, want := range map[string]map[string]string{
		// 常见说法
		"不要银行":       {"exclude": xBank},
		"排除地产和白酒":    {"exclude": xEstate + "," + xLiquor},
		"除了券商都行":     {"exclude": xBroker},
		"除了券商以外的":    {"exclude": xBroker},
		"除券商外都可以":    {"exclude": xBroker},
		"剔除银行股":      {"exclude": xBank},
		"别选银行":       {"exclude": xBank},
		"非银行股":       {"exclude": xBank},
		"银行不要":       {"exclude": xBank},
		"银行和地产都不要":   {"exclude": xBank + "," + xEstate},
		"银行，地产都不要":   {"exclude": xBank + "," + xEstate},
		"银行股除外":      {"exclude": xBank},
		"不要银行、地产、白酒": {"exclude": xBank + "," + xEstate + "," + xLiquor},
		"不要买银行类股票":   {"exclude": xBank},
		"不考虑房地产行业":   {"exclude": xEstate},
		"不看好医药":      {"exclude": "881230"},
		"不要金融股":      {"exclude": xBank + ",881393"},
		"不要电商":       {"exclude": "881208,881209,881210"},
		"不要教培":       {"exclude": "881428"},
		"不含H股":       {"exclude": "880951"},
		"排除非金属材料":    {"exclude": "881104"},
		"不要银行不要地产":   {"exclude": xBank + "," + xEstate},
		"不要非银行金融":    {"exclude": "881393"},
		"别给我推荐白酒":    {"exclude": xLiquor},
		"把银行去掉":      {"exclude": xBank},
		// 与 ST、上市板块混在一句
		"不要ST":         {"exclude": xST},
		"不要ST和银行":      {"exclude": xST + "," + xBank},
		"不要创业板和银行":     {"market": noChiNext, "exclude": xBank},
		"不要银行和创业板":     {"market": noChiNext, "exclude": xBank},
		"不要ST、创业板、地产":  {"market": noChiNext, "exclude": xST + "," + xEstate},
		"剔除ST的银行股":     {"exclude": xST, "board": xBank},
		"不要银行的主板股票":    {"market": "main", "exclude": xBank},
		"主板，不要ST，不要银行": {"market": "main", "exclude": xST + "," + xBank},
		"4元左右、00开头，不要银行和ST，不要创业板": {"priceMin": "3.5", "priceMax": "4.5", "prefix": "00", "market": noChiNext, "exclude": xBank + "," + xST},
		// 只要与排除同时出现
		"只要医药，不要中药":          {"board": "881230", "exclude": "881256"},
		"要银行，不要地产":           {"board": xBank, "exclude": xEstate},
		"市值100亿以上的银行股，不要创业板": {"mvMin": "100", "board": xBank, "market": noChiNext},
		// 看着像排除、其实是要
		"银行股":      {"board": xBank},
		"特别看银行股":   {"board": xBank},
		"有没有银行股":   {"board": xBank},
		"除了银行还要地产": {"board": xBank}, // 两个都要；一次只能按一个板块筛，另一个会说明
		"不亏损的银行股":  {"peMin": "0", "board": xBank},
		"非银金融":     {"board": "881393"},
		"没怎么跌的银行股": {"ret20Min": "-5", "board": xBank},
	} {
		res, left := nlParseRules(text, boards)
		delete(res.Filters, "kind")
		if len(res.Filters) != len(want) {
			t.Errorf("%q: filters=%v, want %v", text, res.Filters, want)
			continue
		}
		for k, v := range want {
			if res.Filters[k] != v {
				t.Errorf("%q: %s=%q, want %q", text, k, res.Filters[k], v)
			}
		}
		if len(left) != 0 {
			t.Errorf("%q: leftover %q", text, left)
		}
		if !nlFiltersValid(res.Filters) {
			t.Errorf("%q: filters fail validation: %v", text, res.Filters)
		}
	}
	res, _ := nlParseRules("不要金融股", boards)
	if n := res.Notes["exclude"]; !strings.Contains(n, "去掉银行、非银金融") {
		t.Errorf("note must name what is removed: %q", n)
	}
	if u := nlUnderstood(res); !strings.Contains(u, "不含银行、非银金融") || strings.Contains(u, "板块：") {
		t.Errorf("understood %q", u)
	}
}

// 没认出来或说不清的，不设条件、也绝不当成“只要”，并且说明。
func TestNLRulesExcludeReportsWhatWasNotRecognised(t *testing.T) {
	boards := nlExcludeBoards()
	for _, c := range []struct {
		text, exclude, only, word, reason string
	}{
		{"不要银行和元宇宙", xBank, "", "元宇宙", "没识别出"},
		{"不要元宇宙和银行", xBank, "", "元宇宙", "没识别出"},
		{"不要元宇宙、银行", xBank, "", "元宇宙", "没识别出"},
		{"排除电商和元宇宙", "881208,881209,881210", "", "元宇宙", "没识别出"},
		{"不要银行，地产", xBank, "", "地产", "没看清"},
		{"不是银行就是地产", "", xEstate, "银行", "没看清"},
		{"非银行不买", "", "", "银行", "没看清"},
		{"不要创业板的银行股", "", "", "银行股", "没看清"},
		{"不要自选里的银行", "", "", "银行", "没看清"},
		{"不要强周期的银行地产", "", "", "银行", "没看清"},
		{"不要小盘股", "", "", "不要小盘股", "暂不支持排除"},
		{"不要银行和小盘股", xBank, "", "小盘股", "暂不支持排除"},
		{"不要小盘股和银行", xBank, "", "不要小盘股", "暂不支持排除"},
		{"不要小盘股、元宇宙和银行", xBank, "", "元宇宙", "没识别出"},
		{"不要ETF和银行", xBank, "", "", ""},
		{"不要市盈率大于50倍的", "", "", "不要市盈率大于50倍", "暂不支持排除"},
	} {
		res, _ := nlParseRules(c.text, boards)
		if res.Filters["exclude"] != c.exclude || res.Filters["board"]+res.Filters["industry"] != c.only || res.Filters["mvMax"]+res.Filters["peMin"] != "" {
			t.Errorf("%q: filters=%v", c.text, res.Filters)
		}
		found := c.reason == ""
		for _, ig := range res.Ignored {
			found = found || strings.Contains(ig.Text, c.word) && strings.Contains(ig.Reason, c.reason)
		}
		if !found {
			t.Errorf("%q: must explain %q (%s): %+v", c.text, c.word, c.reason, res.Ignored)
		}
	}
	// 整句没认出来：留给模型；没有模型时写明没有排除，并给相近名称。
	for text, want := range map[string]string{"不要元宇宙": "没有排除它", "也不要元宇宙公司": "没有排除它", "但是别选元宇宙": "没有排除它", "金融股": "暂不支持", "不要新能源": "新能源车", "不要消费": "消费电子"} {
		res, left := nlParseRules(text, boards)
		p := &nlParser{res: res, boards: boards}
		if len(left) != 1 || res.Filters["exclude"] != "" || !strings.Contains(p.leftoverReason(left[0]), want) {
			t.Errorf("%q: left=%q filters=%v", text, left, res.Filters)
		}
	}
	// 没有 ST 板块数据时说明没有过滤，不影响其他排除。
	res, _ := nlParseRules("不要ST和银行", nlTestBoards(true))
	if res.Filters["exclude"] != xBank || len(res.Ignored) != 1 || !strings.Contains(res.Ignored[0].Reason, "没有按 ST 过滤") {
		t.Errorf("%v %+v", res.Filters, res.Ignored)
	}
}

// 模型把“不要…”写成只要某行业时，按原话改成排除；认不出的说明。
func TestNLModelCannotTurnExclusionIntoInclusion(t *testing.T) {
	boards := nlExcludeBoards()
	for _, c := range []struct{ out, exclude, reason string }{
		{`{"industry":{"phrase":"不要卖房子的","name":"房地产"}}`, xEstate, ""},
		{`{"conditions":[{"phrase":"卖房子的","key":"industry","value":"房地产"}]}`, xEstate, ""},
		{`{"conditions":[{"phrase":"不要卖房子的","key":"exclude","value":"房地产"}]}`, xEstate, ""},
		{`{"conditions":[{"phrase":"不要卖房子的","key":"exclude","value":"房产中介"}]}`, "", "没识别出"},
	} {
		res, left := nlParseRules("不要卖房子的", boards)
		var out nlModelOut
		if err := json.Unmarshal([]byte(c.out), &out); err != nil {
			t.Fatal(err)
		}
		p := &nlParser{res: res, boards: boards}
		p.applyModel(out, left)
		if res.Filters["exclude"] != c.exclude || res.Filters["industry"]+res.Filters["board"] != "" {
			t.Errorf("%s: filters=%v", c.out, res.Filters)
		}
		if c.reason == "" && len(p.ignored) != 0 || c.reason != "" && (len(p.ignored) != 1 || !strings.Contains(p.ignored[0].Reason, c.reason)) {
			t.Errorf("%s: ignored=%+v", c.out, p.ignored)
		}
	}
}
