package web

import (
	"math"
	"net/http"
	"strings"
	"testing"

	"market-thermometer/internal/ai/facts"
	"market-thermometer/internal/ai/insight"
	"market-thermometer/internal/backtest"
	"market-thermometer/internal/engine"
)

// stratSampleTrack：仓位建议、一个选股方案回测跑赢；择时、另一个选股方案回测跑输；资讯上线满 30 次到期且跑输，其余还在积累。
func stratSampleTrack() trackOverviewResponse {
	row := func(label, verdict string, excess *float64, of string, annual bool) trackOverviewRow {
		r := trackOverviewRow{Label: label, Backtest: trackOverviewBacktest{Verdict: verdict}, Live: trackOverviewLive{MinSamples: 30, Verdict: "collecting"}}
		if excess != nil {
			r.Backtest = trackOverviewBacktest{Available: true, AvgExcess: excess, Baseline: of, Annual: annual, Verdict: verdict, From: "2014-01-02", To: "2026-12-10"}
		}
		return r
	}
	pos := row("仓位建议", btWin, f64(0.019), "买入持有", true)
	pos.Live.Recorded = 7
	timing := row("择时信号", btLose, f64(-0.022), "随机买入", false)
	low := row("估值在自己 5 年低位", btWin, f64(0.031), "沪深300", true)
	low.Backtest.Approx = true
	low.Live.Recorded = 6
	big := row("大盘价值", btLose, f64(-0.012), "沪深300", true)
	news := row("重要资讯", btNone, nil, "", false)
	news.Live = trackOverviewLive{Recorded: 260, Matured: 240, MinSamples: 30, Verdict: "lose", AvgExcess: f64(-0.004), ExcessOf: "20 日平均超额"}
	alert := row("价格告警", btNone, nil, "", false)
	return trackOverviewResponse{Horizon: 20, MinSamples: 30, LiveSince: "2026-12-10", FirstDue: "2027-01-08",
		Rows: []trackOverviewRow{pos, timing, low, big, news, alert}}
}

// 规则版自己的数字必须能通过引用核对器（与 AI 版同一把尺子）。
func stratAssertCitesClean(t *testing.T, text string, p *facts.Pack) {
	t.Helper()
	res := facts.Cite(text, p, facts.Options{})
	if res.Voided || len(res.Removed) > 0 {
		t.Fatalf("rule text fails citation check: %+v\n%s", res.Removed, text)
	}
}

func TestTrackOverviewRuleTemplate(t *testing.T) {
	p := trackOverviewFacts(stratSampleTrack(), "2026-12-11")
	text := trackOverviewRule(p)
	for _, want := range []string{
		"结论：6 类信号[F1]里回测跑赢 2 类[F2]、回测跑输 2 类[F3]、没有回测 2 类[F4]。",
		"- 回测跑赢的：「估值在自己 5 年低位」（年化，对沪深300，近似回测 +3.1 个百分点[",
		"「仓位建议」（年化，对买入持有 +1.9 个百分点[",
		"- 回测跑输的：「择时信号」（对随机买入 −2.2 个百分点[",
		"「大盘价值」（年化，对沪深300 −1.2 个百分点[",
		"满 30 次到期[F6]才给结论，目前攒够的有 1 类[F5]：「重要资讯」跑输（平均 −0.4 个百分点[",
		"还在积累的里面记录最多的是「仓位建议」，已记录 7 次[",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("rule text missing %q:\n%s", want, text)
		}
	}
	// 回测跑赢按超额从大到小、跑输按差得最多的排在前面。
	if strings.Index(text, "「估值在自己 5 年低位」") > strings.Index(text, "「仓位建议」（") ||
		strings.Index(text, "「择时信号」（") > strings.Index(text, "「大盘价值」（") {
		t.Fatalf("rows not sorted by excess:\n%s", text)
	}
	// 方案 4.6、6.4：不再提合成分档。
	for _, gone := range []string{"值得信", "待观察", "不建议参考", "分档"} {
		if strings.Contains(text, gone) {
			t.Fatalf("rule text still mentions %q:\n%s", gone, text)
		}
	}
	for _, f := range p.Facts {
		if strings.Contains(f.Label+f.Text, "分档") {
			t.Fatalf("fact pack still carries tiers: %+v", f)
		}
	}
	stratAssertCitesClean(t, text, p)
}

func TestTrackOverviewRuleUpdating(t *testing.T) {
	data := stratSampleTrack()
	data.Rows[2].Backtest.Updating = true
	data.Rows[3].Backtest.Updating = true
	p := trackOverviewFacts(data, "2026-12-11")
	text := trackOverviewRule(p)
	stratAssertCitesClean(t, text, p)
	if !strings.Contains(text, "回测正在更新 2 类") || !strings.Contains(text, "回测跑赢 1 类") || !strings.Contains(text, "回测跑输 1 类") ||
		strings.Contains(text, "大盘价值") || strings.Contains(text, "近似回测") {
		t.Fatal(text)
	}
	data.Rows[3].Backtest.Updating = false
	done := trackOverviewFacts(data, "2026-12-11")
	if done.Hash() == p.Hash() || !strings.Contains(trackOverviewRule(done), "大盘价值") {
		t.Fatal("算好后事实包和规则解读未刷新")
	}
}

func TestTrackOverviewRuleNoBacktestNoLive(t *testing.T) {
	data := stratSampleTrack()
	for i := range data.Rows {
		data.Rows[i].Backtest = trackOverviewBacktest{Verdict: btNone, Note: "历史数据补齐后计算"}
		data.Rows[i].Live = trackOverviewLive{MinSamples: 30, Verdict: "collecting"}
	}
	p := trackOverviewFacts(data, "2026-12-11")
	text := trackOverviewRule(p)
	for _, want := range []string{"没有回测 6 类", "暂时没有回测可看", "目前还没有一类攒够", "只有回测可看"} {
		if !strings.Contains(text, want) {
			t.Fatalf("rule text missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "记录最多") {
		t.Fatalf("nothing recorded yet:\n%s", text)
	}
	stratAssertCitesClean(t, text, p)
}

func TestTrackOverviewFactsEmpty(t *testing.T) {
	p := trackOverviewFacts(trackOverviewResponse{Horizon: 20}, "2026-12-11")
	if !p.Empty || p.Reason == "" {
		t.Fatalf("empty pack = %+v", p)
	}
}

// stratSampleThermo：三年、三个策略；分层持仓先半仓、再满仓、最后两成仓。
func stratSampleThermo() backtest.Result {
	var dates []string
	for _, y := range []string{"2021", "2022", "2023"} {
		for i := 0; i < 240; i++ {
			dates = append(dates, y+"-"+stratDayPad(1+i/20)+"-"+stratDayPad(1+i%20))
		}
	}
	n := len(dates)
	posL := make([]float64, n)
	posV := make([]float64, n)
	ones := make([]float64, n)
	for i := range n {
		switch {
		case i < 200:
			posL[i] = 0.5
		case i < 300:
			posL[i] = 1
		default:
			posL[i] = 0.2
		}
		posV[i], ones[i] = 0.6, 1
	}
	hold := make([]float64, n)
	layered := make([]float64, n)
	valuation := make([]float64, n)
	hold[0], layered[0], valuation[0] = 1, 1, 1
	for i := 1; i < n; i++ {
		r := 0.001 // 2021 年涨
		if i >= 240 && i < 480 {
			r = -0.0012 // 2022 年跌
		} else if i >= 480 {
			r = 0.0006
		}
		lagged := posL[max(0, i-2)] // 下一交易日收盘成交：第 i 天的涨跌由第 i−2 天收盘后的目标仓位承担
		hold[i] = hold[i-1] * (1 + r)
		layered[i] = layered[i-1] * (1 + lagged*r)
		valuation[i] = valuation[i-1] * (1 + 0.6*r)
	}
	mk := func(name, label string, eq, pos []float64, cagr, maxDD float64) backtest.Strategy {
		return backtest.Strategy{Name: name, Label: label, Equity: eq, Position: pos, FilledTargets: pos, CAGR: cagr, MaxDD: maxDD, TotalRet: eq[n-1] - 1, Exposure: 0.42}
	}
	return backtest.Result{
		Config: backtest.Config{ExecLag: 1}, From: dates[0], To: dates[n-1], Days: n, Dates: dates,
		Strategies: []backtest.Strategy{
			mk("layered", "估值底仓 + 温度计加减仓", layered, posL, 0.036, -0.238),
			mk("valuation", "估值档持仓（便宜买、昂贵卖）", valuation, posV, 0.062, -0.18),
			mk("hold", "买入持有", hold, ones, 0.05, -0.30),
		},
	}
}

func TestBacktestBreakdownsUseHoldAsBenchmark(t *testing.T) {
	res := stratSampleThermo()
	br := backtestBreakdowns(res)
	b := br["layered"]
	if b.BenchName != btDefaultBenchName || len(b.Years) != 3 || b.Years[0].Bench == nil || b.Rebalances != 3 {
		t.Fatalf("layered breakdown = %+v", b)
	}
	if hold := br["hold"]; hold.Rebalances != 1 || hold.Worst != nil {
		t.Fatalf("hold breakdown = %+v", hold)
	}
	res.Benchmark, res.BenchmarkName = res.Strategies[2].Equity, "沪深300全收益指数"
	if b := backtestBreakdowns(res)["layered"]; b.BenchName != "沪深300全收益指数" {
		t.Fatalf("total-return benchmark not used: %+v", b.BenchName)
	}
}

func TestBacktestExplainRuleTemplate(t *testing.T) {
	res := stratSampleThermo()
	p := backtestExplainFacts(res, backtestBreakdowns(res), "layered")
	if p.Empty {
		t.Fatalf("pack empty: %s", p.Reason)
	}
	text := backtestExplainRule(p)
	for _, want := range []string{
		"结论：「分层持仓」 2021 年至 2023 年，年化 +3.60%[",
		"比「纯估值档」少 2.6 个百分点[",
		"最大回撤 −23.80%[",
		"- 按年看：最好的是 2021 年",
		"最差的是 2022 年",
		"- 贡献最大的调仓：",
		"- 拖累最大的一次：",
		"- 平均仓位 42%[",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("rule text missing %q:\n%s", want, text)
		}
	}
	stratAssertCitesClean(t, text, p)

	// 买入持有没有对照、只建仓一次。
	hold := backtestExplainRule(backtestExplainFacts(res, backtestBreakdowns(res), "hold"))
	if strings.Contains(hold, "比「") || !strings.Contains(hold, "结论：「买入持有」") {
		t.Fatalf("hold rule = %s", hold)
	}
	if p := backtestExplainFacts(res, backtestBreakdowns(res), "ma200"); !p.Empty {
		t.Fatal("strategy missing from result must give an empty pack")
	}
}

func TestStrategyInsightEndpoints(t *testing.T) {
	h, _ := newTestServerStore(t)
	ck := testAdminCookies(t, h)
	// 空库：战绩表有行（全部待观察），没配模型时直接给规则摘要。
	in := decodeInsight(t, h, ck, http.MethodGet, "/api/ai/insight?kind=track_overview&subject=20", "")
	if in.Empty || in.Mode != insight.ModeRule || in.Fallback != insight.FallbackNotConfigured || !strings.Contains(in.Headline, "类信号") {
		t.Fatalf("track insight = %+v", in)
	}
	if len(in.Facts) == 0 || len(in.Cites) == 0 {
		t.Fatalf("track insight should carry cited facts: %+v", in)
	}
	// 空库：温度计回测没有数据，如实说明，不拼规则句。
	in = decodeInsight(t, h, ck, http.MethodGet, "/api/ai/insight?kind=backtest_explain&subject=layered", "")
	if !in.Empty || in.Reason == "" {
		t.Fatalf("backtest insight on empty store = %+v", in)
	}
	for _, bad := range []string{"/api/ai/insight?kind=track_overview&subject=7", "/api/ai/insight?kind=backtest_explain&subject=nope"} {
		if w := do(h, http.MethodGet, bad, "", ck, ""); w.Code != http.StatusBadRequest {
			t.Fatalf("%s: HTTP %d", bad, w.Code)
		}
	}
}

func stratDayPad(n int) string {
	return string(rune('0'+n/10)) + string(rune('0'+n%10))
}

func TestBreakdownUsesExecutionTargets(t *testing.T) {
	days := []engine.Day{{Date: "2026-01-05", Close: 100, Tier: engine.TierCheap}, {Date: "2026-01-06", Close: 100}, {Date: "2026-01-07", Close: 125}, {Date: "2026-01-08", Close: 125}}
	res := backtest.Run(days, nil, backtest.Config{ExecLag: 1, CashYield: "none", Position: engine.PositionParams{BaseCheap: .5, BaseFair: .5}})
	for name, want := range map[string]float64{"valuation": .25, "layered": .125} {
		b := backtestBreakdowns(res)[name]
		if b.Rebalances != 1 || len(b.Top) != 1 || b.Top[0].Date != days[1].Date || math.Abs(b.Top[0].Ret-want) > 1e-9 {
			t.Errorf("%s: %+v", name, b)
		}
	}
}

func TestTrackOverviewStrategyComparableFacts(t *testing.T) {
	n := 15
	lv := trackOverviewLive{Recorded: 37, Matured: 30, HitN: 30, Hits: 21, ExcessN: &n, MinSamples: 30, Verdict: "collecting"}
	for _, verdict := range []string{"collecting", "tie", "lose"} {
		lv.Verdict = verdict
		if verdict != "collecting" {
			n = 30
			lv.AvgExcess = f64(0)
			if verdict == "lose" {
				lv.AvgExcess = f64(-.01)
			}
		}
		p := trackOverviewFacts(trackOverviewResponse{Horizon: 20, MinSamples: 30, Rows: []trackOverviewRow{
			{Kind: "strategy", Label: "均线", Group: "strategy", Live: lv},
		}}, "2026-12-26")
		text := trackOverviewRule(p)
		stratAssertCitesClean(t, text, p)
		want := map[string]string{"collecting": "可比 15 次", "tie": "「均线」持平", "lose": "「均线」跑输"}[verdict]
		if !strings.Contains(text, want) || strings.Contains(text, "「均线」跑赢") {
			t.Fatal(text)
		}
	}
}
