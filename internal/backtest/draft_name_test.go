package backtest

import (
	"testing"
	"unicode/utf8"
)

// v6.1 P2-2：默认名称是“标的 + 主要条件”的短写法，任何输入都不超过 14 个字。
func TestDraftCustomName(t *testing.T) {
	idx := CustomTarget{Kind: "index", Code: "000300", Name: "沪深300"}
	cases := []struct {
		spec CustomSpec
		want string
	}{
		{CustomSpec{Target: idx, BuyRules: []CustomRule{{Type: "price_ma", Op: "gt", Param1: 120}}}, "沪深300 站上120日线"},
		{CustomSpec{Target: idx, BuyRules: []CustomRule{{Type: "price_ma", Op: "gt"}}}, "沪深300 站上200日线"}, // 周期 0 按引擎默认 200
		{CustomSpec{Target: idx, BuyRules: []CustomRule{{Type: "thermo", Op: "lt", Value: 30}, {Type: "ma_cross", Op: "cross_up", Param1: 5, Param2: 20}}}, "沪深300 温度低于30等"},
		{CustomSpec{Target: idx, BuyRules: []CustomRule{{Type: "ma_cross", Op: "cross_up", Param1: 5, Param2: 20}}}, "沪深300 5/20日线金叉"},
		{CustomSpec{Target: idx, BuyRules: []CustomRule{{Type: "rsi", Op: "lt", Param1: 14, Value: 30}}}, "沪深300 RSI低于30"},
		{CustomSpec{Target: idx}, "沪深300 择时"},
		{CustomSpec{Target: CustomTarget{Kind: "fund", Code: "510300", Name: "沪深300ETF华泰柏瑞"}, BuyRules: []CustomRule{{Type: "valuation", Op: "lt", Value: 30}}}, "沪深300ETF估值低于30"},
		{CustomSpec{Target: CustomTarget{Kind: "stock", Code: "600519"}, BuyRules: []CustomRule{{Type: "pe", Op: "lt", Value: 25}}}, "600519 PE低于25"},
		{CustomSpec{Target: CustomTarget{Kind: "fund", Code: "512890", Name: "红利低波动ETF华泰柏瑞"}, BuyRules: []CustomRule{{Type: "ma_cross", Op: "cross_up", Param1: 120, Param2: 250}, {Type: "thermo", Op: "lt", Value: 30}}}, "红利低波动ETF 均线金叉"},
	}
	for _, c := range cases {
		got := DraftCustomName(c.spec)
		if got != c.want {
			t.Errorf("DraftCustomName(%+v) = %q, want %q", c.spec.BuyRules, got, c.want)
		}
		if n := utf8.RuneCountInString(got); n > DraftNameMax {
			t.Errorf("%q has %d runes", got, n)
		}
	}
	// 再长的名称和条件也压在 14 个字以内。
	long := CustomSpec{Target: CustomTarget{Code: "000000", Name: "一个名字特别特别特别长的指数增强"}, BuyRules: []CustomRule{{Type: "breakout", Op: "gt", Param1: 250}, {Type: "rsi", Op: "lt", Param1: 250, Value: 12.345}}}
	if got := DraftCustomName(long); utf8.RuneCountInString(got) > DraftNameMax {
		t.Fatalf("long name %q", got)
	}
	long.BuyRules = []CustomRule{{Type: "rsi", Op: "lt", Param1: 250, Value: 12.34567891}}
	if got := DraftCustomName(long); utf8.RuneCountInString(got) > DraftNameMax {
		t.Fatalf("long cond %q", got)
	}
}

func TestDraftRotationName(t *testing.T) {
	spec := RotationSpec{Universe: []string{"510300", "510500", "159915", "518880"}, Frequency: "monthly"}
	if got := DraftRotationName(spec, map[string]string{"510300": "沪深300ETF"}); got != "4只ETF月度轮动" {
		t.Fatalf("rotation name = %q", got)
	}
	spec.Frequency, spec.Every = "days", 20
	if got := DraftRotationName(spec, map[string]string{"510300": "贵州茅台"}); got != "4只标的每20日轮动" {
		t.Fatalf("rotation name = %q", got)
	}
}
