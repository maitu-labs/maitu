package web

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"market-thermometer/internal/ai/facts"
	"market-thermometer/internal/store"
)

func TestParseTermExampleSubject(t *testing.T) {
	term, code, err := parseTermExampleSubject(" peTTM:600519 ")
	if err != nil || term != "peTTM" || code != "600519" {
		t.Fatalf("got %q %q %v", term, code, err)
	}
	for _, bad := range []string{"", "peTTM", "sharpe:600519", "peTTM:60051", "peTTM:999999", "peTTM:600519:x", "../x:600519"} {
		if _, _, err := parseTermExampleSubject(bad); err == nil {
			t.Fatalf("%q 应被拒绝", bad)
		}
	}
}

func TestTermExampleFillUnits(t *testing.T) {
	row := &store.ScreenerRow{Code: "600519", Name: "贵州茅台", Date: "2026-12-10", Close: 1500,
		PETTM: f64(25.31), PEPct5Y: f64(12.5), IndustryPEPct: f64(40), DivYieldTTM: f64(3.2), DistMA200: f64(-0.0512), TotalMV: f64(18800), Amount: f64(512345.6)}
	q := &LiveQuote{Name: "贵州茅台", Price: 1510, PreClose: 1500, ChangePct: 0.006667, Amount: 5.1e9, Time: "2026-12-11 10:00:00", Source: "腾讯"}
	p := facts.NewPack("term_example", "peTTM:600519")
	want := map[string]bool{termExPE: true, termExPEPct: true, termExPEInd: true, termExDistMA200: true, termExChange: true, termExAmount: true, termExTotalMV: true}
	termExampleFill(p, "贵州茅台", "600519", q, row, "2026-12-10", want)
	get := func(label string) facts.Fact {
		for _, f := range p.Facts {
			if f.Label == label {
				return f
			}
		}
		t.Fatalf("缺少事实 %s：%+v", label, p.Facts)
		return facts.Fact{}
	}
	if f := get(termExPE); f.Value != 25.31 || f.Unit != facts.UnitMultiple {
		t.Fatalf("PE %+v", f)
	}
	if f := get(termExDistMA200); f.Value != -5.12 || f.Unit != facts.UnitPct {
		t.Fatalf("MA200 偏离应换算成百分数：%+v", f)
	}
	if f := get(termExChange); f.Value != 0.67 || f.Unit != facts.UnitPct {
		t.Fatalf("涨跌幅应换算成百分数：%+v", f)
	}
	if f := get(termExAmount); f.Value != 5.1e9 || f.Unit != facts.UnitYuan {
		t.Fatalf("成交额优先用实时报价（元）：%+v", f)
	}
	if f := get(termExTotalMV); f.Value != 18800 || f.Unit != facts.UnitYiYuan {
		t.Fatalf("总市值单位为亿元：%+v", f)
	}
	for _, f := range p.Facts {
		if f.Label == termExDiv || f.Label == termExPrice {
			t.Fatalf("没要的字段不该进事实包：%+v", f)
		}
	}
}

func TestTermExampleRuleTemplate(t *testing.T) {
	p := facts.NewPack("term_example", "peTTM:600519")
	p.Note("要解释的术语：市盈率 PE(TTM)")
	p.AddText(termExName, "贵州茅台（600519）", "", "")
	p.Add(termExPE, 25.31, facts.UnitMultiple, "", "")
	p.Add(termExPEPct, 12.5, facts.UnitPct, "", "")
	p.Add(termExPEInd, 40, facts.UnitPct, "", "")
	got := termExampleRule(p)
	for _, want := range []string{"结论：以 贵州茅台（600519）为例", "25.31 倍[F2]", "12.5%[F3]", "比过去大多数时候都便宜", "40%[F4]"} {
		if !strings.Contains(got, want) {
			t.Fatalf("规则版缺少 %q：\n%s", want, got)
		}
	}
	for _, banned := range []string{"买入", "卖出", "目标价"} {
		if strings.Contains(got, banned) {
			t.Fatalf("规则版不应出现 %q：\n%s", banned, got)
		}
	}

	// 没有数据时如实写“暂无数据”，不编数字。
	empty := facts.NewPack("term_example", "dividendYield:600000")
	empty.AddText(termExName, "浦发银行（600000）", "", "")
	if got := termExampleRule(empty); !strings.Contains(got, "股息率 暂无数据") {
		t.Fatalf("缺数据时应写暂无数据：%s", got)
	}

	ma := facts.NewPack("term_example", "movingAverage:000001")
	ma.AddText(termExName, "平安银行（000001）", "", "")
	ma.Add(termExDistMA200, -5.12, facts.UnitPct, "", "")
	if got := termExampleRule(ma); !strings.Contains(got, "200 日均线下方 5.12%[F2]") {
		t.Fatalf("均线位置：%s", got)
	}
}

// 每个支持举例的术语都要有规则分支（不落到 default 的“这个术语暂无数据”）。
func TestTermExampleRuleCoversEveryTerm(t *testing.T) {
	for term := range termExampleTerms {
		p := facts.NewPack("term_example", term+":600519")
		p.AddText(termExName, "测试（600519）", "", "")
		got := termExampleRule(p)
		if !strings.Contains(got, "暂无数据") || strings.Contains(got, "这个术语") {
			t.Fatalf("%s 缺少规则分支：%s", term, got)
		}
	}
}

// 前端每个页面都要有可读名称：AI 提示词里不出现 perp、temperature-lab 这类原始键（P5 遗留）。
func TestAIPageNamesCoverFrontendPages(t *testing.T) {
	raw, err := os.ReadFile("../../web/src/navigationModel.ts")
	if err != nil {
		t.Skip("找不到前端页面表：", err)
	}
	re := regexp.MustCompile(`\{\s*path:\s*'([a-z][a-z0-9-]*)',\s*route:`)
	pages := re.FindAllStringSubmatch(string(raw), -1)
	if len(pages) < 15 {
		t.Fatalf("前端页面表解析失败，只找到 %d 个页面", len(pages))
	}
	for _, m := range pages {
		if aiPageNames[m[1]] == "" {
			t.Errorf("页面 %s 没有可读名称（internal/web/ai_chat.go aiPageNames）", m[1])
		}
	}
	got := aiChatContext{Page: "crypto", Symbol: "BTCUSDT"}.sanitized().describe()
	if !strings.Contains(got, "加密行情（含永续与资金费率）") || strings.Contains(got, "所在页面：crypto") {
		t.Fatalf("加密页上下文应写可读页面名：%s", got)
	}
	if got := (aiChatContext{Page: "not-a-page"}).describe(); got != "" {
		t.Fatalf("未登记的页面不应把原始键写进提示词：%s", got)
	}
}
