package backtest

import (
	"reflect"
	"strings"
	"testing"
)

type fakeDraftResolver map[string]CustomTarget

func (f fakeDraftResolver) ResolveCode(code string) (CustomTarget, bool) {
	t, ok := f[code]
	return t, ok
}

func (f fakeDraftResolver) ResolveName(name string) (CustomTarget, bool) {
	for _, t := range f {
		if t.Name == name {
			return t, true
		}
	}
	return CustomTarget{}, false
}

var testDraftResolver = fakeDraftResolver{
	"510300": {Kind: "fund", Code: "510300", Name: "沪深300ETF"},
	"510500": {Kind: "fund", Code: "510500", Name: "中证500ETF"},
	"159915": {Kind: "fund", Code: "159915", Name: "创业板ETF"},
	"518880": {Kind: "fund", Code: "518880", Name: "黄金ETF"},
	"600519": {Kind: "stock", Code: "600519", Name: "贵州茅台"},
}

// DraftChips 是 AI 建策略页的 6 个句式芯片（方案 4.7，W4b 照抄这份文字）；每一句都必须被规则解析器完整识别。
var testDraftChips = []string{
	"【沪深300】站上【120】日均线买入，跌破卖出",
	"大盘温度低于【30】买入，高于【70】卖出",
	"【20】日均线上穿【60】日均线买入，下穿卖出，止损【8】%",
	"估值分位低于【30】买入，高于【70】卖出",
	"RSI14 低于【30】买入，高于【70】卖出，移动止盈【10】%",
	"从【510300、510500、159915、518880】里每月持有近【60】日涨幅最高的【1】只",
}

func TestDraftChipsParseCompletely(t *testing.T) {
	want := []DraftParse{
		{Kind: "rule", Target: &CustomTarget{Kind: "index", Code: "000300", Name: "沪深300"}, Draft: StrategyDraft{BuyLogic: "and", SellLogic: "or",
			BuyRules: []CustomRule{{Type: "price_ma", Op: "gt", Param1: 120}}, SellRules: []CustomRule{{Type: "price_ma", Op: "lt", Param1: 120}}}},
		{Kind: "rule", Draft: StrategyDraft{BuyLogic: "and", SellLogic: "or",
			BuyRules: []CustomRule{{Type: "thermo", Op: "lt", Value: 30}}, SellRules: []CustomRule{{Type: "thermo", Op: "gt", Value: 70}}}},
		{Kind: "rule", Draft: StrategyDraft{BuyLogic: "and", SellLogic: "or", StopLossPct: 8,
			BuyRules: []CustomRule{{Type: "ma_cross", Op: "cross_up", Param1: 20, Param2: 60}}, SellRules: []CustomRule{{Type: "ma_cross", Op: "cross_down", Param1: 20, Param2: 60}}}},
		{Kind: "rule", Draft: StrategyDraft{BuyLogic: "and", SellLogic: "or",
			BuyRules: []CustomRule{{Type: "valuation", Op: "lt", Value: 30}}, SellRules: []CustomRule{{Type: "valuation", Op: "gt", Value: 70}}}},
		{Kind: "rule", Draft: StrategyDraft{BuyLogic: "and", SellLogic: "or", TrailingPct: 10,
			BuyRules: []CustomRule{{Type: "rsi", Op: "lt", Param1: 14, Value: 30}}, SellRules: []CustomRule{{Type: "rsi", Op: "gt", Param1: 14, Value: 70}}}},
	}
	for i, chip := range testDraftChips {
		got := ParseStrategyText(chip, testDraftResolver)
		if len(got.Ignored) != 0 {
			t.Fatalf("chip %d %q 有没识别的片段：%+v", i, chip, got.Ignored)
		}
		if i == 5 {
			rot := got.Rotation
			if got.Kind != "rotation" || rot == nil || !reflect.DeepEqual(rot.Universe, []string{"510300", "510500", "159915", "518880"}) ||
				rot.Frequency != "monthly" || rot.Lookback != 60 || rot.Factor != "roc" || rot.Top != 1 || len(got.Warnings) != 0 {
				t.Fatalf("rotation chip = %+v %+v", got, rot)
			}
			spec := *rot
			if err := ValidateRotationSpec(&spec); err != nil {
				t.Fatalf("rotation chip invalid: %v", err)
			}
			continue
		}
		if got.Kind != want[i].Kind || !reflect.DeepEqual(got.Draft, want[i].Draft) || !reflect.DeepEqual(got.Target, want[i].Target) {
			t.Fatalf("chip %d %q\n got %+v target=%+v\nwant %+v target=%+v", i, chip, got.Draft, got.Target, want[i].Draft, want[i].Target)
		}
		if err := ValidateStrategyDraft(got.Draft); err != nil {
			t.Fatalf("chip %d invalid: %v", i, err)
		}
		// 去掉方括号、换成全角标点也一样。
		plain := strings.NewReplacer("【", "", "】", "", "，", ",").Replace(chip)
		if again := ParseStrategyText(plain, testDraftResolver); !reflect.DeepEqual(again.Draft, got.Draft) || len(again.Ignored) != 0 {
			t.Fatalf("chip %d without brackets differs: %+v", i, again)
		}
	}
}

func TestDraftParserExtensions(t *testing.T) {
	cases := []struct {
		text   string
		target string
		buy    []CustomRule
		sell   []CustomRule
		stop   float64
	}{
		// 同一段里“买入…卖出…”拆开。
		{"温度低于30买入高于70卖出", "", []CustomRule{{Type: "thermo", Op: "lt", Value: 30}}, []CustomRule{{Type: "thermo", Op: "gt", Value: 70}}, 0},
		{"沪深300站上120日线买入跌破卖出", "000300", []CustomRule{{Type: "price_ma", Op: "gt", Param1: 120}}, []CustomRule{{Type: "price_ma", Op: "lt", Param1: 120}}, 0},
		// 代码、证券简称。
		{"510300 站上 MA60 买入，跌破卖出，止损 8%", "510300", []CustomRule{{Type: "price_ma", Op: "gt", Param1: 60}}, []CustomRule{{Type: "price_ma", Op: "lt", Param1: 60}}, 8},
		{"贵州茅台站上200日均线买入，跌破卖出", "600519", []CustomRule{{Type: "price_ma", Op: "gt", Param1: 200}}, []CustomRule{{Type: "price_ma", Op: "lt", Param1: 200}}, 0},
		// 审计例句：两段买入条件、卖出沿用均线。
		{"温度低于 30 买入，20 日线上穿 60 日线买入，跌破 60 日线卖出，止损 8%", "",
			[]CustomRule{{Type: "thermo", Op: "lt", Value: 30}, {Type: "ma_cross", Op: "cross_up", Param1: 20, Param2: 60}}, []CustomRule{{Type: "price_ma", Op: "lt", Param1: 60}}, 8},
		// 条件在前、动作在后的一段（没写动作的条件并入下一个动作）。
		{"大盘温度低于30，估值分位低于20时买入，止损8%", "", []CustomRule{{Type: "thermo", Op: "lt", Value: 30}, {Type: "valuation", Op: "lt", Value: 20}}, nil, 8},
		// 8% 止损的后置写法、30 以下的后置写法。
		{"温度30以下买入，8%止损", "", []CustomRule{{Type: "thermo", Op: "lt", Value: 30}}, nil, 8},
		// 中证500ETF 不能被当成中证500 指数。
		{"中证500ETF站上20日均线买入，跌破卖出", "510500", []CustomRule{{Type: "price_ma", Op: "gt", Param1: 20}}, []CustomRule{{Type: "price_ma", Op: "lt", Param1: 20}}, 0},
	}
	for _, tc := range cases {
		got := ParseStrategyText(tc.text, testDraftResolver)
		if len(got.Ignored) != 0 {
			t.Fatalf("%q ignored %+v", tc.text, got.Ignored)
		}
		target := ""
		if got.Target != nil {
			target = got.Target.Code
		}
		if target != tc.target || !reflect.DeepEqual(got.Draft.BuyRules, tc.buy) || !equalRules(got.Draft.SellRules, tc.sell) || got.Draft.StopLossPct != tc.stop {
			t.Fatalf("%q\n got target=%s buy=%+v sell=%+v stop=%v", tc.text, target, got.Draft.BuyRules, got.Draft.SellRules, got.Draft.StopLossPct)
		}
	}
}

func equalRules(a, b []CustomRule) bool {
	if len(a) == 0 && len(b) == 0 {
		return true
	}
	return reflect.DeepEqual(a, b)
}

func TestDraftParserReportsUnknownParts(t *testing.T) {
	got := ParseStrategyText("ROE大于10且神秘指标上涨买入，止损8%", testDraftResolver)
	if len(got.Draft.BuyRules) != 1 || got.Draft.BuyRules[0].Type != "roe" || got.Draft.StopLossPct != 8 {
		t.Fatalf("recognized part lost: %+v", got.Draft)
	}
	if len(got.Ignored) != 1 || !strings.Contains(got.Ignored[0].Text, "神秘指标上涨") {
		t.Fatalf("ignored = %+v", got.Ignored)
	}
	if _, err := ParseStrategyDraft("ROE大于10且神秘指标上涨买入，止损8%"); err == nil || !strings.Contains(err.Error(), "无法完整识别条件") {
		t.Fatalf("legacy strict parse err = %v", err)
	}
	none := ParseStrategyText("帮我找一个能赚钱的策略", testDraftResolver)
	if none.Recognized() || len(none.Ignored) != 1 {
		t.Fatalf("unparseable = %+v", none)
	}
	// 本地没有的代码不当标的。
	unknown := ParseStrategyText("123456 站上 20 日均线买入，跌破卖出", testDraftResolver)
	if unknown.Target != nil || len(unknown.Ignored) != 1 || unknown.Ignored[0].Reason != draftReasonCode {
		t.Fatalf("unknown code = %+v", unknown)
	}
	// 有认不出的主语时，省略写法不能套成上一条规则：整段算没识别。
	for _, text := range []string{"RSI低于30买入，MACD柱高于0卖出", "沪深300站上120日均线买入，跌破3000点卖出", "站上60日均线买入，跌破前低卖出"} {
		got := ParseStrategyText(text, testDraftResolver)
		if len(got.Draft.SellRules) != 0 || len(got.Ignored) != 1 || len(got.Draft.BuyRules) != 1 {
			t.Fatalf("%q should not inherit: sell=%+v ignored=%+v", text, got.Draft.SellRules, got.Ignored)
		}
	}
	// 大写后字节长度会变的字符（ı → I）不能让标的识别越界。
	if got := ParseStrategyText("ıı沪深300站上120日均线买入，跌破卖出", testDraftResolver); got.Target == nil || got.Target.Code != "000300" {
		t.Fatalf("unicode upper = %+v", got.Target)
	}
	// 没说买入还是卖出。
	if _, err := ParseStrategyDraft("温度低于30"); err == nil || !strings.Contains(err.Error(), "买入或卖出") {
		t.Fatalf("no side err = %v", err)
	}
}

func TestDraftRotationVariants(t *testing.T) {
	got := ParseStrategyText("在 510300、中证500ETF 和 159915 中轮动，每 20 个交易日持有近 120 日夏普最高的前 2 只", testDraftResolver)
	rot := got.Rotation
	if got.Kind != "rotation" || rot == nil || !reflect.DeepEqual(rot.Universe, []string{"510300", "510500", "159915"}) {
		t.Fatalf("rotation = %+v %+v", got, rot)
	}
	if rot.Frequency != "days" || rot.Every != 20 || rot.Lookback != 120 || rot.Factor != "sharpe" || rot.Top != 2 {
		t.Fatalf("rotation fields = %+v", rot)
	}
	edit := ParseRotationEdit("改成每周调仓，回看改成 20 日")
	if len(edit.Ignored) != 0 || edit.Rotation.Frequency != "weekly" || edit.Rotation.Lookback != 20 || !edit.Touched["frequency"] || edit.Touched["top"] {
		t.Fatalf("rotation edit = %+v %+v", edit, edit.Rotation)
	}
}

func TestDraftSummaries(t *testing.T) {
	spec := CustomSpec{Target: CustomTarget{Kind: "index", Code: "000300", Name: "沪深300"}, BuyLogic: "and", SellLogic: "or",
		BuyRules: []CustomRule{{Type: "price_ma", Op: "gt", Param1: 120}}, SellRules: []CustomRule{{Type: "price_ma", Op: "lt", Param1: 120}}, StopLossPct: 8}
	if got := SummarizeCustomSpec(spec); got != "沪深300 000300：收盘价站上 120 日均线时买入；收盘价跌破 120 日均线时卖出；亏损 8% 止损。" {
		t.Fatalf("summary = %s", got)
	}
	thermo := CustomSpec{Target: CustomTarget{Kind: "index", Code: "000300", Name: "沪深300"}, BuyLogic: "and", SellLogic: "or",
		BuyRules: []CustomRule{{Type: "thermo", Op: "lt", Value: 30}, {Type: "ma_cross", Op: "cross_up", Param1: 20, Param2: 60}}, TrailingPct: 10}
	if got := SummarizeCustomSpec(thermo); got != "沪深300 000300：大盘温度低于 30，且 20 日均线上穿 60 日均线时买入；从持仓最高点回落 10% 止盈。" {
		t.Fatalf("thermo summary = %s", got)
	}
	// 周期写 0 时按引擎实际用的默认周期说明。
	zero := CustomSpec{BuyRules: []CustomRule{{Type: "price_ma", Op: "gt"}, {Type: "rsi", Op: "lt", Value: 30}}, SellRules: []CustomRule{{Type: "ma_cross", Op: "cross_down"}}}
	if got := SummarizeCustomSpec(zero); got != "沪深300 000300：收盘价站上 200 日均线，且RSI14 低于 30 时买入；20 日均线下穿 60 日均线时卖出。" {
		t.Fatalf("zero period summary = %s", got)
	}
	if got := SummarizeCustomSpec(CustomSpec{StopLossPct: 8}); got != "沪深300 000300：还没有买入条件；亏损 8% 止损。" {
		t.Fatalf("empty summary = %s", got)
	}
	rot := RotationSpec{Universe: []string{"510300", "159915"}, Lookback: 60, Factor: "roc", Frequency: "monthly", Top: 1, Weighting: "equal", Filter: "none"}
	if got := SummarizeRotationSpec(rot, map[string]string{"510300": "沪深300ETF"}); got != "从 沪深300ETF 510300、159915 里每月持有近 60 日涨幅最高的 1 只。" {
		t.Fatalf("rotation summary = %s", got)
	}
}

func TestDrawdownMagnitudeMatchesExecution(t *testing.T) {
	cache := newIndicatorCache([]CustomSeriesPoint{{Close: 100}, {Close: 95, High: 100}, {Close: 80}})
	for op, want := range map[string]string{"lte": "≥", "lt": ">", "gte": "≤", "gt": "<", "cross_up": "下穿", "cross_down": "上穿"} {
		for _, value := range []float64{12.25, -12.25} {
			r := CustomRule{Type: "drawdown", Op: op, Param1: 2, Value: value}
			text := "距2日高点回撤 " + want + " 12.25%"
			if describeRule(r) != text || plainRule(r) != text {
				t.Errorf("%s %v: %q / %q, want %q", op, value, describeRule(r), plainRule(r), text)
			}
			if op == "lte" {
				hit, reason := evalGroup(cache, []CustomRule{r}, "and", 2)
				if evalRule(cache, r, 1) || !hit || reason != text {
					t.Errorf("5%% 应跳过，20%% 应命中：%v %q", hit, reason)
				}
			}
		}
	}
}
