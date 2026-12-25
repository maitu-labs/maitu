package web

import (
	"math"
	"strings"
	"testing"
)

func TestMydaySummary(t *testing.T) {
	semi := mydayIndustry{Name: "半导体", Pct: -0.033, OK: true}
	row := mydayRow{Pct: fp(-0.061), Flagged: true, Reasons: []mydayReason{
		{Kind: "move", Text: "大跌 6.1%", Sev: 2},
		{Kind: "unusual", Text: "14:52 大单卖出 等 15 条", Detail: "8.98 元大单卖出（共 15 条盘中异动）", Time: "14:52", Sev: 2},
	}}
	got := mydaySummary(row, semi)
	want := "大跌 6.1%：同行业半导体也跌 3.3%，盘中异动 14:52 大单卖出 等 15 条，没查到今天的相关公告"
	if got != want {
		t.Fatalf("跟随行业：\n%s\n%s", got, want)
	}

	// 行业基本没动：个股自己的走势；有公告时不说“没查到公告”。
	row = mydayRow{Pct: fp(0.072), Flagged: true, Reasons: []mydayReason{
		{Kind: "move", Text: "大涨 7.2%", Sev: 2}, {Kind: "news", Text: "公告：中标 12 亿元项目", Sev: 3},
	}}
	got = mydaySummary(row, mydayIndustry{Name: "建筑装饰", Pct: 0.002, OK: true})
	if got != "大涨 7.2%：同行业建筑装饰基本持平（+0.2%），是个股自己的走势，公告：中标 12 亿元项目" {
		t.Fatalf("个股独立走势：%s", got)
	}

	// 和行业反向。
	row = mydayRow{Pct: fp(-0.052), Flagged: true, Reasons: []mydayReason{{Kind: "move", Text: "大跌 5.2%", Sev: 2}}}
	if got = mydaySummary(row, mydayIndustry{Name: "白酒", Pct: 0.015, OK: true}); !strings.Contains(got, "同行业白酒反而涨 1.5%") {
		t.Fatalf("反向：%s", got)
	}

	// 没有涨跌原因：只报行业涨跌；均线带均线价位；没有行业行情时不编。
	row = mydayRow{Pct: fp(-0.012), Flagged: true, Reasons: []mydayReason{{Kind: "ma", Text: "跌破 20 日线", Detail: "20 日均线 12.34", Sev: 1}}}
	if got = mydaySummary(row, mydayIndustry{Name: "银行", Pct: -0.004, OK: true}); got != "跌破 20 日线（20 日均线 12.34）：所属行业银行 −0.4%" {
		t.Fatalf("均线：%s", got)
	}
	if got = mydaySummary(row, mydayIndustry{}); got != "跌破 20 日线（20 日均线 12.34）" {
		t.Fatalf("没有行业：%s", got)
	}
	if got = mydaySummary(mydayRow{}, mydayIndustry{}); got != "" {
		t.Fatalf("没有原因时为空：%q", got)
	}
	if pctWord(math.Copysign(0, -1)) != "0.0%" || pctWord(0.0123) != "+1.2%" || pctWord(-0.0567) != "−5.7%" {
		t.Fatal("pctWord")
	}
}
