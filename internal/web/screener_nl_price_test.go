package web

import (
	"maps"
	"slices"
	"strings"
	"testing"
)

// 没写“股价”也认得出价格；别的金额不能当成股价。
func TestNLRulesBarePrice(t *testing.T) {
	boards := nlExcludeBoards()
	between := func(lo, hi string) map[string]string { return map[string]string{"priceMin": lo, "priceMax": hi} }
	under := func(v string) map[string]string { return map[string]string{"priceMax": v} }
	over := func(v string) map[string]string { return map[string]string{"priceMin": v} }
	with := func(m map[string]string, kv ...string) map[string]string {
		for i := 0; i < len(kv); i += 2 {
			m[kv[i]] = kv[i+1]
		}
		return m
	}
	for text, want := range map[string]map[string]string{
		"3.5–4.5 元":       between("3.5", "4.5"),
		"3.5到4.5元":        between("3.5", "4.5"),
		"3.5元至4.5元之间的股票":  between("3.5", "4.5"),
		"3到5块":            between("3", "5"),
		"3到5元左右":          between("3", "5"),
		"4 元左右":           between("3.5", "4.5"),
		"5 元以下":           under("5"),
		"5块钱以内的股票":        under("5"),
		"不超过 10 块":        under("10"),
		"不要超过10元":         under("10"),
		"别低于3元":           over("3"),
		"10元以上":           over("10"),
		"股价不超过10块":        under("10"),
		"股价不要超过10元":       under("10"),
		"股价在3到5元":         between("3", "5"),
		"找几只5元以下的主板股票":    with(under("5"), "market", "main"),
		"5元以下的银行股":        with(under("5"), "board", xBank),
		"银行股5元以下":         with(under("5"), "board", xBank),
		"白酒100元以上":        with(over("100"), "board", xLiquor),
		"没怎么跌的5元以下股票":     with(under("5"), "ret20Min", "-5"),
		"高股息的5元以下股票":      with(under("5"), "divYieldMin", "3"),
		"市值100亿元以下，5元以下":  with(under("5"), "mvMax", "100"),
		"成交额3到5亿元，股价3到5元": with(between("3", "5"), "amtMin", "30000", "amtMax", "50000"),
		"3.5–4.5 元、00 开头的主板，不要银行和地产": with(between("3.5", "4.5"), "prefix", "00", "market", "main", "exclude", xBank+","+xEstate),
		"00开头主板3.5-4.5元":             with(between("3.5", "4.5"), "prefix", "00", "market", "main"),
		"4元左右，00开头的主板，不要银行和地产":       with(between("3.5", "4.5"), "prefix", "00", "market", "main", "exclude", xBank+","+xEstate),

		"大于3元小于5元":      between("3", "5"),
		"高于3元，低于5元":     between("3", "5"),
		"3元以上5元以下":      between("3", "5"),
		"市盈率20倍以下10元以下": with(under("10"), "peMax", "20"),
		"5元以下成交额大于1亿":   with(under("5"), "amtMin", "10000"),
		"便宜的5元以下股票":     with(under("5"), "pePctMax", "30"),
		"五元以下":          under("5"),
		"市值50到200亿":     {"mvMin": "50", "mvMax": "200"},
		"市值5000到1万亿":    {"mvMin": "5000", "mvMax": "10000"},
		"成交额5000万到2亿":   {"amtMin": "5000", "amtMax": "20000"},

		// 不是股价
		"每天成交要5000元以下":  {},
		"最近跌到5元以下的":     {},
		"从3元涨到5元":       {},
		"贵了2元以上":        {},
		"每手500元以下":      {},
		"每股净资产5元以上":     {},
		"营收10元以上":       {},
		"成交额 3 到 5 亿元":  {"amtMin": "30000", "amtMax": "50000"},
		"成交额5000元以上":    {"amtMin": "0.5"},
		"每天成交要5000元以上":  {},
		"每股收益 0.5 元以上":  {},
		"0.5元以上的每股收益":   {},
		"每股收益在0.5到1元之间": {},
		"市值 100 亿元以下":   {"mvMax": "100"},
		"100亿元以下市值":     {"mvMax": "100"},
		"分红 1 元":        {},
		"分红1元以上":        {},
		"3到5元的分红":       {},
		"涨了 2 元":        {},
		"涨了2元以上":        {},
		"跌了1到2元":        {},
		"2元以上的涨幅":       {},
		"目标价20元以上":      {},
		"净利润要5元以上":      {},
		"5元":            {}, // 没有方向，不猜
		"股价低于200日均线":    {"aboveMa200": "0"},
		"不要5元以下的":       {}, // 排除数值条件：列为已忽略
		"不排除5元以下":       {},
		"不要4元左右的":       {},
	} {
		res, left := nlParseRules(text, boards)
		delete(res.Filters, "kind")
		if !maps.Equal(res.Filters, want) {
			t.Errorf("%q: filters=%v, want %v (leftover %q, ignored %+v)", text, res.Filters, want, left, res.Ignored)
		}
		if len(want) == 0 && len(left)+len(res.Ignored) == 0 {
			t.Errorf("%q: silently dropped", text)
		}
		if priced := want["priceMin"] + want["priceMax"]; priced != "" && len(left) != 0 {
			t.Errorf("%q: leftover %q", text, left)
		}
	}
}

// 两边都可以的说法不设条件，也不当成只要或排除。
func TestNLRulesEitherWay(t *testing.T) {
	boards := nlExcludeBoards()
	for _, text := range []string{"银行要不要都行", "可以没有银行", "银行可以没有", "银行股可有可无", "银行无所谓", "有没有银行都行", "创业板要不要都行", "可以没有创业板", "可以没有ST", "银行和地产要不要都可以"} {
		res, _ := nlParseRules(text, boards)
		if len(res.Filters) != 1 || !slices.ContainsFunc(res.Ignored, func(ig nlIgnored) bool { return strings.Contains(ig.Reason, "没看清") }) {
			t.Errorf("%q: %v %+v", text, res.Filters, res.Ignored)
		}
	}
	for text, want := range map[string]map[string]string{
		"有没有银行股": {"board": xBank}, "银行可以不要": {"exclude": xBank}, "没有银行股的": {"exclude": xBank}, "银行要不要都行，不要地产": {"exclude": xEstate},
	} {
		res, _ := nlParseRules(text, boards)
		delete(res.Filters, "kind")
		if !maps.Equal(res.Filters, want) {
			t.Errorf("%q: %v, want %v", text, res.Filters, want)
		}
	}
}

// PR #219 评审实测过的句子：结论不能变坏。
func TestNLReviewSentences(t *testing.T) {
	const coal = "881001"
	boards := append(nlExcludeBoards(), nlTestBoards(false)[4], nlTestBoards(false)[6])
	boards[len(boards)-1].Code, boards[len(boards)-1].Name, boards[len(boards)-1].Kind = coal, "煤炭", nlBoardIndustryL1
	bank, estate, med := map[string]string{"exclude": xBank}, map[string]string{"exclude": xEstate}, "881230"
	for text, want := range map[string]map[string]string{
		"不要银行": bank, "非银行股": bank, "银行除外": bank, "剔除银行、地产、白酒": {"exclude": xBank + "," + xEstate + "," + xLiquor}, "不看好地产": estate,
		"排除地产和白酒": {"exclude": xEstate + "," + xLiquor}, "银行和地产都不要": {"exclude": xBank + "," + xEstate}, "不碰地产，回避煤炭": {"exclude": xEstate + "," + coal},
		"除了券商都行": {"exclude": xBroker}, "除了银行以外都行": bank, "除了银行和地产，其他都要": {"exclude": xBank + "," + xEstate},
		"只要医药，不要中药": {"board": med, "exclude": "881256"}, "医药股，剔除中药": {"board": med, "exclude": "881256"},
		"要银行不要地产": {"board": xBank, "exclude": xEstate}, "银行不要，地产要": {"board": xEstate, "exclude": xBank},
		"不要ST、创业板和银行": {"market": "main,star,bse", "exclude": xST + "," + xBank}, "剔除ST的银行股": {"board": xBank, "exclude": xST}, "不要银行的主板股": {"market": "main", "exclude": xBank},
		"不要金融股": {"exclude": xBank + ",881393"}, "非银": {"board": "881393"}, "非银金融": {"board": "881393"},
		"有没有银行股": {"board": xBank}, "特别看好银行": {"board": xBank}, "别的不要只要银行": {"board": xBank}, "银行股不要太贵": {"board": xBank}, "不要太贵的银行股": {"board": xBank},
		"不要银行，地产": bank, "不要创业板的银行股": {"market": "main,star,bse"}, "非银行不买": {}, "不限银行": {}, "不只银行": {}, "不要自选里的银行": {}, "不要高负债的地产": {},
		"不是银行就是地产": {"board": xEstate}, "不要教培和银行": {"exclude": "881428," + xBank}, "不要银行和教培": {"exclude": xBank + ",881428"},
		"不要新能源": {}, "不要消费": {}, "不要酒": {}, "金融股": {}, "除了银行还要地产": {"board": xBank},
		"不排除银行": {}, "不能没有银行": {}, "不是不要银行": {}, "没有不要银行": {}, "不要非银行股": {"board": xBank}, "不要主板以外的": {},
	} {
		res, left := nlParseRules(text, boards)
		delete(res.Filters, "kind")

		if !maps.Equal(res.Filters, want) {
			t.Errorf("%q: %v, want %v", text, res.Filters, want)
		}
		if len(want) == 0 && len(left)+len(res.Ignored) == 0 {
			t.Errorf("%q: silently dropped", text)
		}
	}
}
