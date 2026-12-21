package web

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"market-thermometer/internal/ai/facts"
	"market-thermometer/internal/ai/insight"
	"market-thermometer/internal/datasource/tdx"
	"market-thermometer/internal/job"
	"market-thermometer/internal/store"
)

// cloudBriefModel：银行（指数 −1%）、电子（成分估算，平）、电力设备（成分估算 +5%）三个一级行业。
func cloudBriefModel() cloudModel {
	return buildCloudModel(cloudModelInput{
		Stocks: map[string]job.HomeStock{
			"601398": {Market: tdx.MarketSH, Price: 7.7, PreClose: 7, High: 7.7, Low: 7, Amount: 10e8, TotalMV: 2.7e12, FloatMV: 2e12},
			"600036": {Market: tdx.MarketSH, Price: 39, PreClose: 40, High: 40, Low: 38.8, Amount: 20e8, TotalMV: 1e12, FloatMV: 0.8e12},
			"688981": {Market: tdx.MarketSH, Price: 100, PreClose: 100, High: 101, Low: 99, Amount: 25e8, TotalMV: 8e11, FloatMV: 2e11},
			"300750": {Market: tdx.MarketSZ, Price: 210, PreClose: 200, High: 212, Low: 199, Amount: 40e8, TotalMV: 9e11, FloatMV: 8e11},
		},
		Primary: map[string]store.Board{
			"601398": {Code: "881386", Name: "全国性银行"}, "600036": {Code: "881386", Name: "全国性银行"},
			"688981": {Code: "881319", Name: "半导体"}, "300750": {Code: "881262", Name: "电池"},
		},
		Parent:  map[string]string{"881386": "881385", "881319": "881318", "881262": "881260"},
		L1Names: map[string]string{"881385": "银行", "881318": "电子", "881260": "电力设备"},
		L2Pct:   map[string]float64{"881386": 0.01},
		L1Pct:   map[string]float64{"881385": -0.01},
		Size:    "mv",
	})
}

func TestCloudBriefFactsAndRule(t *testing.T) {
	m := cloudBriefModel()
	in := cloudBriefInput{Model: m, AsOf: "2026-12-11 15:00", Delta: 5e9, HasDelta: true,
		Shares: []cloudShare{{Code: "881260", Name: "电力设备", Today: 0.42, Avg: 0.2}}, ShareRange: "近 20 个交易日 2026-11-12 至 2026-12-10"}
	p := cloudBriefFacts(in)
	if p.Empty || len(p.Facts) != 15 {
		t.Fatalf("facts = %d %+v", len(p.Facts), p.Facts)
	}
	labels := map[string]facts.Fact{}
	for _, f := range p.Facts {
		labels[f.Label] = f
		if f.Source == "" || f.AsOf == "" {
			t.Fatalf("每条事实要有来源与时间：%+v", f)
		}
	}
	if f := labels[cloudBriefAmount]; f.Value != 95e8 || f.Unit != facts.UnitYuan {
		t.Fatalf("成交额：%+v", f)
	}
	if f := labels[cloudBriefMore]; f.Value != 5e9 {
		t.Fatalf("放量按绝对值存、方向写在标签里：%+v", f)
	}
	if f := labels["电力设备"+cloudBriefGainTag]; f.Value != 5 || f.Unit != facts.UnitPct {
		t.Fatalf("领涨一级行业按百分数存：%+v", f)
	}
	if f := labels["银行"+cloudBriefLoseTag]; f.Value != -1 {
		t.Fatalf("领跌一级行业用板块指数：%+v", f)
	}
	if _, ok := labels["电子"+cloudBriefGainTag]; ok {
		t.Fatal("平盘的行业不算领涨")
	}
	if f := labels["电池"+cloudBriefBusyAmtTag]; f.Value != 40e8 || f.ID != "F8" {
		t.Fatalf("成交额第一的子行业：%+v", f)
	}
	if len(p.Notes) == 0 || !strings.Contains(strings.Join(p.Notes, ""), "估算") {
		t.Fatalf("有估算的行业要说明：%v", p.Notes)
	}

	got := cloudBriefRule(p)
	for _, want := range []string{
		"结论：普涨（上涨 2 家[F1]、平盘 1 家[F2]、下跌 1 家[F3]），成交最集中在电池、全国性银行；电池成交最大（",
		"涨 5.00%[F9]。",
		"- 一级行业：领涨 电力设备 +5.00%[F6]；领跌 银行 −1.00%[F7]。",
		"较上一交易日同一时刻放量 ",
		"- 成交额居前的子行业：电池 ",
		"- 成交占比明显高于近 20 个交易日：电力设备 42.00%[F14]（近 20 个交易日平均 20.00%[F15]）。",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("rule missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "买入") || strings.Contains(got, "卖出") || facts.Forbidden(got) {
		t.Fatalf("只描述，不给买卖建议：%s", got)
	}
	res := facts.Cite(got, p, facts.Options{})
	if res.Voided || len(res.Removed) != 0 || len(res.Cites) != 15 {
		t.Fatalf("规则版必须过核对器、引用全部事实：%+v\n%s", res, got)
	}

	// 盘前：标“上一交易日”，不给较昨日同时；没有放量、没有占比时对应要点不出现。
	pre := cloudBriefFacts(cloudBriefInput{Model: m, AsOf: "2026-12-11 09:10", NoTrades: true, Delta: 5e9, HasDelta: true})
	preText := cloudBriefRule(pre)
	if !strings.HasPrefix(preText, "结论：上一交易日普涨") || strings.Contains(preText, "放量") || strings.Contains(preText, "成交占比") {
		t.Fatalf("盘前：%s", preText)
	}
	if res := facts.Cite(preText, pre, facts.Options{}); res.Voided || len(res.Removed) != 0 {
		t.Fatalf("盘前规则版过核对：%+v", res)
	}
	empty := cloudBriefFacts(cloudBriefInput{Model: cloudModel{}})
	if !empty.Empty || empty.Reason == "" {
		t.Fatalf("没有数据不拼 0：%+v", empty)
	}
}

func TestCloudBriefRuleShrinkAndFlat(t *testing.T) {
	p := facts.NewPack("cloud_brief", "cn")
	p.Add(cloudBriefUp, 1000, facts.UnitCount, "t", "s")
	p.Add(cloudBriefFlat, 100, facts.UnitCount, "t", "s")
	p.Add(cloudBriefDown, 1100, facts.UnitCount, "t", "s")
	p.Add(cloudBriefAmount, 1.72e12, facts.UnitYuan, "t", "s")
	p.Add(cloudBriefLess, 4.61e10, facts.UnitYuan, "t", "s")
	p.Add("半导体"+cloudBriefBusyAmtTag, 3.2e10, facts.UnitYuan, "t", "s")
	p.Add("半导体"+cloudBriefBusyPctTag, 0, facts.UnitPct, "t", "s")
	got := cloudBriefRule(p)
	want := "结论：跌的多（上涨 1,000 家[F1]、平盘 100 家[F2]、下跌 1,100 家[F3]），成交最集中在半导体；半导体成交最大（320 亿元[F6]），基本持平[F7]。\n" +
		"- A 股成交额 1.72 万亿元[F4]，较上一交易日同一时刻缩量 461 亿元[F5]。\n" +
		"- 成交额居前的子行业：半导体 320 亿元[F6]（0.00%[F7]）。"
	if got != want {
		t.Fatalf("rule =\n%s\nwant\n%s", got, want)
	}
	if res := facts.Cite(got, p, facts.Options{}); res.Voided || len(res.Removed) != 0 {
		t.Fatalf("checker: %+v", res)
	}
}

func TestPickCloudShares(t *testing.T) {
	m := cloudBriefModel() // 成交额：银行 30 亿、电子 25 亿、电力设备 40 亿，合计 95 亿
	got := pickCloudShares(m, map[string]float64{"881385": 0.1, "881318": 0.25, "881260": 0.3})
	// 银行 30/95=31.6% ≥ 10%×1.3；电力设备 42.1% ≥ 30%×1.3；电子 26.3% < 25%×1.3。按放大倍数降序。
	if len(got) != 2 || got[0].Code != "881385" || got[1].Code != "881260" {
		t.Fatalf("shares = %+v", got)
	}
	if pickCloudShares(cloudModel{}, map[string]float64{"x": 1}) != nil {
		t.Fatal("没有成交额时不给")
	}
	if got := pickCloudShares(m, map[string]float64{}); len(got) != 0 {
		t.Fatalf("没有近 20 日基数时不给：%+v", got)
	}
}

// 没配模型：云图一句话出规则摘要；扫描前、缺行业分类时写原因而不是拼 0。
func TestCloudBriefInsightEndpoint(t *testing.T) {
	clearAIEnv(t)
	srv, st, h, cookies := newCloudTestServer(t)
	in := decodeInsight(t, h, cookies, http.MethodGet, "/api/ai/insight?kind=cloud_brief&subject=cn", "")
	if !in.Empty || !strings.Contains(in.Reason, "扫描") {
		t.Fatalf("before scan = %+v", in)
	}
	srv.home.market.ScanNow(t.Context())
	in = decodeInsight(t, h, cookies, http.MethodGet, "/api/ai/insight?kind=cloud_brief&subject=cn", "")
	if !in.Empty || !strings.Contains(in.Reason, "缺行业分类") {
		t.Fatalf("no boards = %+v", in)
	}
	seedCloudBoards(t, st, time.Now())
	in = decodeInsight(t, h, cookies, http.MethodGet, "/api/ai/insight?kind=cloud_brief", "")
	if in.Empty || in.Mode != insight.ModeRule || in.Configured || !strings.Contains(in.Headline, "上涨") || len(in.Cites) < 5 {
		t.Fatalf("rule insight = %+v", in)
	}
	pack, err := srv.cloudBriefPack(t.Context(), "cn")
	if err != nil {
		t.Fatal(err)
	}
	if res := facts.Cite(cloudBriefRule(pack), pack, facts.Options{}); res.Voided || len(res.Removed) != 0 {
		t.Fatalf("rule on live pack fails checker: %+v", res)
	}
	if w := do(h, http.MethodGet, "/api/ai/insight?kind=cloud_brief&subject=hk", "", cookies, ""); w.Code != http.StatusBadRequest {
		t.Fatalf("subject=hk: HTTP %d", w.Code)
	}
	usage := getJSON(t, h, cookies, "/api/ai/usage").(map[string]any)
	found := false
	for _, k := range usage["kinds"].([]any) {
		if k.(map[string]any)["kind"] == "cloud_brief" {
			found = k.(map[string]any)["limit"] == float64(InsightLimitCloudBrief)
		}
	}
	if !found {
		t.Fatalf("用量接口列出云图一句话与上限：%v", usage["kinds"])
	}
}

// v7 W1：开盘头 5 分钟（9:30–9:35）云图一句话不带较上一交易日同一时刻的放量缩量，并写明原因；规则版第一句就是结论。
func TestCloudBriefWarmupAndConclusionFirst(t *testing.T) {
	in := cloudBriefInput{Model: cloudBriefModel(), AsOf: "2026-12-21 09:31", Delta: -3.37e10, HasDelta: true, Warmup: true}
	p := cloudBriefFacts(in)
	for _, f := range p.Facts {
		if f.Label == cloudBriefMore || f.Label == cloudBriefLess {
			t.Fatalf("开盘头 5 分钟不比成交额：%+v", f)
		}
	}
	if !slices.Contains(p.Notes, cloudBriefWarmupNote) {
		t.Fatalf("要写明为什么不比：%v", p.Notes)
	}
	text := cloudBriefRule(p)
	if strings.Contains(text, "放量") || strings.Contains(text, "缩量") || !strings.HasPrefix(text, "结论：") {
		t.Fatalf("规则版：\n%s", text)
	}
	if res := facts.Cite(text, p, facts.Options{}); res.Voided || len(res.Removed) != 0 {
		t.Fatalf("checker: %+v", res)
	}
	in.Warmup, in.AsOf = false, "2026-12-21 09:35"
	if p := cloudBriefFacts(in); !slices.ContainsFunc(p.Facts, func(f facts.Fact) bool { return f.Label == cloudBriefLess }) {
		t.Fatal("9:35 起照常比")
	}
	if !amountWarmup(at("2026-12-21", 9, 30)) || amountWarmup(at("2026-12-21", 9, 35)) {
		t.Fatal("窗口是 9:30–9:35")
	}
	// 给模型的说明里要求第一句直接写结论，不以交代时间来源的话开头。
	insightKindsMu.Lock()
	fns := slices.Clone(insightKinds)
	insightKindsMu.Unlock()
	found := false
	for _, fn := range fns {
		if k := fn(&Server{}); k.Name == "cloud_brief" {
			found = strings.HasSuffix(k.Instruction, cloudBriefFirstSentence)
		}
	}
	if !found {
		t.Fatal("云图一句话给模型的说明要带“第一句直接写结论”")
	}
}
