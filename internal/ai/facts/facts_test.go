package facts

import (
	"strings"
	"testing"
)

func testPack() *Pack {
	p := NewPack("market_brief", "cn")
	p.Add("沪深成交额", 1.712e12, UnitYuan, "2026-12-11 15:00", "通达信全市场扫描")   // F1
	p.Add("上证指数涨跌幅", 2.09, UnitPct, "2026-12-11 15:00", "腾讯行情")          // F2
	p.Add("成交额较上一交易日同时变化", -3.3, UnitPP, "2026-12-11 15:00", "通达信全市场扫描") // F3
	p.Add("上涨家数", 3120, UnitCount, "2026-12-11 15:00", "通达信全市场扫描")       // F4
	p.Add("电子行业成交额", 461, UnitYiYuan, "2026-12-11 15:00", "通达信行业板块")     // F5
	p.AddText("领涨行业", "电子", "2026-12-11 15:00", "通达信行业板块")               // F6
	p.Add("创业板指涨跌幅", -1.25, UnitPct, "2026-12-11 15:00", "腾讯行情")         // F7
	return p
}

func TestCiteSentenceRules(t *testing.T) {
	pack := testPack()
	cases := []struct {
		name   string
		text   string
		kept   bool
		reason string
	}{
		{"万亿换算", "沪深成交额 1.71 万亿元[F1]。", true, ""},
		{"万亿无元", "沪深两市成交 1.71万亿[F1]。", true, ""},
		{"显式正号", "上证指数 +2.09%[F2]。", true, ""},
		{"四舍五入一位", "上证指数涨 2.1%[F2]。", true, ""},
		{"超出精度", "上证指数涨 2.2%[F2]。", false, ReasonMismatch},
		{"全角符号", "上证指数＋2.09％[F2]。", true, ""},
		{"百分点与负号", "成交额较上一交易日同时 −3.3 个百分点[F3]。", true, ""},
		{"百分点可写成百分号", "成交额较上一交易日同时减少 3.3%[F3]。", true, ""},
		{"下跌写绝对值", "创业板指下跌 1.25%[F7]。", true, ""},
		{"符号写反", "创业板指 +1.25%[F7]。", false, ReasonMismatch},
		{"千分位家数", "上涨 3,120 家[F4]。", true, ""},
		{"亿换算", "电子行业成交 461 亿[F5]。", true, ""},
		{"亿元换万亿元", "电子行业成交 0.0461 万亿元[F5]。", true, ""},
		{"万亿精度不够", "沪深成交额 1.8 万亿元[F1]。", false, ReasonMismatch},
		{"单位不兼容", "上涨 3,120 亿元[F4]。", false, ReasonMismatch},
		{"没有引用", "上涨 3120 家。", false, ReasonNoCite},
		{"名称日期期限不核对", "2026-12-11 14:32，沪深300 与中证A500 同步走强，仍在 MA200 上方，近 20 日表现平稳。", true, ""},
		{"代码不核对", "贵州茅台（600519）上涨 2.09%[F2]。", true, ""},
		{"引用不存在", "上证指数 +2.09%[F99]。", false, ReasonBadCite},
		{"文本事实不带数字", "领涨行业为电子[F6]。", true, ""},
		{"文本事实配数字", "电子上涨 3.1%[F6]。", false, ReasonTextCiteNo},
		{"多个引用", "上证指数 +2.09%、创业板指 −1.25%[F2、F7]。", true, ""},
		{"句号后的引用", "上证指数 +2.09%。[F2]", true, ""},
		{"禁用买入股数", "建议买入 100 股贵州茅台。", false, ReasonForbidden},
		{"禁用目标价", "目标价看到 2000 元。", false, ReasonForbidden},
		{"禁用保证收益", "这个策略保证收益。", false, ReasonForbidden},
		{"禁用买卖指令", "可以逢低加仓电子行业[F6]。", false, ReasonForbidden},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			res := Cite(c.text, pack, Options{})
			if res.Sentences != 1 {
				t.Fatalf("sentences = %d (%+v)", res.Sentences, res)
			}
			if c.kept {
				if len(res.Removed) != 0 || res.Voided || res.Text == "" {
					t.Fatalf("want kept, got %+v", res)
				}
				return
			}
			if len(res.Removed) != 1 || res.Removed[0].Reason != c.reason || !res.Voided {
				t.Fatalf("want removed (%s), got %+v", c.reason, res)
			}
		})
	}
}

func TestCiteDeletesSentencesKeepsStructureAndCollectsCites(t *testing.T) {
	text := "结论：上涨 3,120 家[F4]，沪深成交额 1.71 万亿元[F1]。\n" +
		"- 上证指数 +2.09%[F2]；创业板指 −1.25%[F7]。\n" +
		"- 领涨行业为电子[F6]；电子行业成交 500 亿元[F5]。\n" +
		"- 市场情绪偏暖。"
	res := Cite(text, testPack(), Options{})
	if res.Sentences != 6 || len(res.Removed) != 1 || res.Removed[0].Reason != ReasonMismatch || res.Voided {
		t.Fatalf("result = %+v", res)
	}
	want := "结论：上涨 3,120 家[F4]，沪深成交额 1.71 万亿元[F1]。\n" +
		"- 上证指数 +2.09%[F2]；创业板指 −1.25%[F7]。\n" +
		"- 领涨行业为电子[F6]；\n" +
		"- 市场情绪偏暖。"
	if res.Text != want {
		t.Fatalf("text = %q", res.Text)
	}
	if strings.Join(res.Cites, ",") != "F4,F1,F2,F7,F6" {
		t.Fatalf("cites = %v", res.Cites)
	}
}

func TestCiteVoidsWhenTooManySentencesRemovedOrHeadlineLost(t *testing.T) {
	pack := testPack()
	// 3 句删 2 句：超过 1/3 作废。
	res := Cite("上证指数 +2.09%[F2]。上涨 9999 家[F4]。成交 9 万亿元[F1]。", pack, Options{})
	if !res.Voided || len(res.Removed) != 2 {
		t.Fatalf("want voided, got %+v", res)
	}
	// 4 句删 1 句：不作废。
	res = Cite("上证指数 +2.09%[F2]。上涨 3,120 家[F4]。成交 9 万亿元[F1]。领涨行业为电子[F6]。", pack, Options{})
	if res.Voided || len(res.Removed) != 1 {
		t.Fatalf("want kept, got %+v", res)
	}
	// 阈值可调：放宽到 0.6 后 3 句删 1 句不作废。
	res = Cite("上证指数 +2.09%[F2]。上涨 3,120 家[F4]。成交 9 万亿元[F1]。", pack, Options{VoidRatio: 0.6})
	if res.Voided {
		t.Fatalf("custom ratio ignored: %+v", res)
	}
	// 结论行整行被删：作废。
	res = Cite("结论：成交 9 万亿元[F1]。\n- 上证指数 +2.09%[F2]。\n- 上涨 3,120 家[F4]。\n- 领涨行业为电子[F6]。", pack, Options{})
	if !res.Voided {
		t.Fatalf("headline lost but not voided: %+v", res)
	}
	if res := Cite("", pack, Options{}); !res.Voided {
		t.Fatalf("empty text must be voided")
	}
}

func TestDisplayRoundTripsThroughCite(t *testing.T) {
	pack := testPack()
	for _, f := range pack.Facts {
		sentence := f.Label + " " + f.Display() + "[" + f.ID + "]。"
		if !f.Numeric() {
			sentence = f.Label + "为" + f.Display() + "[" + f.ID + "]。"
		}
		res := Cite(sentence, pack, Options{})
		if res.Voided || len(res.Removed) != 0 {
			t.Errorf("%s: %q → %+v", f.ID, sentence, res)
		}
	}
}

func TestFormatting(t *testing.T) {
	cases := map[string]string{
		Money(1.712e12):   "1.71 万亿元",
		Money(4.61e10):    "461 亿元",
		Money(3.2e9):      "32 亿元",
		Money(5e6):        "500 万元",
		Money(-4.61e10):   "−461 亿元",
		Pct(2.09):         "+2.09%",
		Pct(-3.3):         "−3.30%",
		Pct(0.001):        "0.00%",
		Count(3120):       "3,120",
		Count(1234567):    "1,234,567",
		Count(12):         "12",
		Signed(-0.004, 2): "0.00",
	}
	for got, want := range cases {
		if got != want {
			t.Errorf("got %q want %q", got, want)
		}
	}
}

func TestPackHashIgnoresAsOfButNotValues(t *testing.T) {
	a := NewPack("k", "s")
	a.Add("上涨家数", 3120, UnitCount, "15:00", "x")
	b := NewPack("k", "s")
	b.Add("上涨家数", 3120, UnitCount, "15:01", "y")
	c := NewPack("k", "s")
	c.Add("上涨家数", 3121, UnitCount, "15:00", "x")
	if a.Hash() != b.Hash() || a.Hash() == c.Hash() || len(a.Hash()) != 16 {
		t.Fatalf("hash a=%s b=%s c=%s", a.Hash(), b.Hash(), c.Hash())
	}
	if id := a.Add("坏值", 0, UnitPct, "", ""); id != "F2" {
		t.Fatalf("id = %s", id)
	}
	sub := testPack().Subset([]string{"F7", "F2"})
	if len(sub) != 2 || sub[0].ID != "F2" || sub[1].ID != "F7" {
		t.Fatalf("subset = %+v", sub)
	}
}

func TestForbiddenDoesNotFlagNeutralWording(t *testing.T) {
	for _, ok := range []string{"本解读不构成投资建议。", "资金流向电子行业。", "买入持有基线跑输估值策略。"} {
		if Forbidden(ok) {
			t.Errorf("false positive: %s", ok)
		}
	}
}

// 美股价格（美元）：按数值核对，不参与人民币金额换算；写错的数字照样删掉。
func TestCiteUSDPrices(t *testing.T) {
	p := NewPack("readbar", "NVDA")
	id := p.Add("K 线｜收盘价", 187.5, UnitUSD, "2026-12-16", "test")
	low := p.Add("K 线｜最近摆动低点", 0.5123, UnitUSD, "2026-12-01", "test")
	ok := "收盘 187.5 美元[" + id + "]，摆动低点 0.5123 美元[" + low + "]。"
	if res := Cite(ok, p, Options{}); res.Voided || len(res.Removed) != 0 {
		t.Fatalf("USD prices should pass: %+v", res.Removed)
	}
	bad := "收盘 187.5 美元[" + id + "]。收盘 190 美元[" + id + "]。"
	if res := Cite(bad, p, Options{}); len(res.Removed) != 1 {
		t.Fatalf("wrong USD price should be removed: %+v", res)
	}
	if got := (Fact{Value: 187.5, Unit: UnitUSD}).Display(); got != "187.5 美元" {
		t.Fatalf("display = %q", got)
	}
}
