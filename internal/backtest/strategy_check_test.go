package backtest

import (
	"context"
	"math"
	"strings"
	"testing"
	"time"
)

// 阈值第一次定，改动要同时改这里，避免无意中放松或收紧。
func TestCheckThresholdConstantsLocked(t *testing.T) {
	got := []float64{CheckTradesPass, CheckTradesOOSPass, CheckTradesCaution, CheckRebalancesPass, CheckRebalancesCaution, CheckOOSDrawdownImprove,
		CheckPerturbPct, CheckPerturbMaxGroups, CheckPerturbPassShare, CheckPerturbCautionShare, CheckPerturbMaxCAGRDrop, CheckPerturbSmallGroups, CheckCostMultiplier,
		CheckCostFloorBps, CheckExposureMin, CheckExposureMax, CheckExposureBuyAndHold, CheckStopLossVolMultiple, CheckAttemptsHint}
	want := []float64{10, 3, 6, 24, 12, 0.3, 0.2, 24, 0.8, 0.6, 0.03, 5, 2, 10, 0.05, 0.95, 0.99, 2, 5}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("threshold %d = %v, want %v", i, got[i], want[i])
		}
	}
	if CheckDefaultSplit != "2021-01-01" {
		t.Fatalf("split = %s", CheckDefaultSplit)
	}
	for _, id := range []string{checkItemTrades, checkItemOOS, checkItemPerturb, checkItemCost, checkItemSanity} {
		if CheckThresholds[id] == "" || checkLabels[id] == "" {
			t.Fatalf("missing threshold text for %s", id)
		}
	}
}

func TestCheckGrades(t *testing.T) {
	cases := []struct {
		name   string
		status string
		detail string
		want   string
		has    string
	}{}
	add := func(name string, got [2]string, want, has string) {
		cases = append(cases, struct {
			name   string
			status string
			detail string
			want   string
			has    string
		}{name, got[0], got[1], want, has})
	}
	// 谨慎和未通过必须带一句话原因（卡片显示），通过时不带。
	g := func(status, detail, reason string) [2]string {
		if (status == CheckStatusPass) != (reason == "") {
			t.Errorf("status %s reason %q (detail %q)", status, reason, detail)
		}
		return [2]string{status, detail}
	}
	// ① 交易次数
	add("trades pass", g(gradeTrades(12, 4, false)), CheckStatusPass, "12 轮")
	add("trades caution", g(gradeTrades(8, 2, false)), CheckStatusCaution, "偏少")
	add("trades fail few", g(gradeTrades(5, 2, false)), CheckStatusFail, "样本太少，胜率没有意义")
	add("trades fail no oos", g(gradeTrades(15, 0, false)), CheckStatusFail, "样本太少")
	add("trades rotation pass", g(gradeTrades(30, 10, true)), CheckStatusPass, "30 次")
	add("trades rotation fail", g(gradeTrades(8, 3, true)), CheckStatusFail, "样本太少")
	// ② 样本外
	add("oos pass", g(gradeOOS(&CustomMetrics{Days: 500, CAGR: .08, BenchCAGR: .05, MaxDD: -.2, BenchMaxDD: -.3})), CheckStatusPass, "多 3.0 个百分点")
	add("oos caution", g(gradeOOS(&CustomMetrics{Days: 500, CAGR: .03, BenchCAGR: .05, MaxDD: -.1, BenchMaxDD: -.3})), CheckStatusCaution, "少赚但更稳")
	add("oos fail", g(gradeOOS(&CustomMetrics{Days: 500, CAGR: .03, BenchCAGR: .05, MaxDD: -.25, BenchMaxDD: -.3})), CheckStatusFail, "没有明显改善")
	add("oos missing", g(gradeOOS(nil)), CheckStatusFail, "没有行情")
	// ③ 参数扰动（原参数跑赢或少赚但更稳时看“没掉到跑输档”的比例）
	add("perturb pass", g(gradePerturb(tierWin, 20, 24, .02)), CheckStatusPass, "24 组里 20 组没有掉到跑输档")
	add("perturb caution", g(gradePerturb(tierSteady, 16, 24, .01)), CheckStatusCaution, "")
	add("perturb fail share", g(gradePerturb(tierWin, 10, 24, .01)), CheckStatusFail, "换个相邻参数就不行了")
	add("perturb fail drop", g(gradePerturb(tierWin, 24, 24, .05)), CheckStatusFail, "换个相邻参数就不行了")
	// 组数少于 5：全守住通过、1 组掉档谨慎、2 组以上未通过；3 个百分点照旧。
	add("perturb small pass", g(gradePerturb(tierWin, 2, 2, .02)), CheckStatusPass, "2 组里 2 组")
	// 组数少于 5：有掉档但最差一组低不超过 3 个百分点只记谨慎（200 日均线这类只有一个参数的策略），超过才未通过。
	add("perturb small caution", g(gradePerturb(tierSteady, 3, 4, .01)), CheckStatusCaution, "4 组里 1 组不再跑赢基准")
	add("perturb small all dropped caution", g(gradePerturb(tierWin, 0, 2, .02)), CheckStatusCaution, "2 组里 2 组不再跑赢基准，最差一组年化低 2.0 个百分点")
	add("perturb small fail drop", g(gradePerturb(tierWin, 1, 2, .04)), CheckStatusFail, "换个相邻参数就不行了")
	// 原参数本身跑输：只看最差降幅。
	add("perturb base loses caution", g(gradePerturb(tierLose, 0, 10, .02)), CheckStatusCaution, "原参数没有跑赢基准，见成本加倍一项")
	add("perturb base loses fail", g(gradePerturb(tierLose, 10, 10, .031)), CheckStatusFail, "原参数没有跑赢基准")
	add("perturb none", g(gradePerturb(tierWin, 0, 0, 0)), CheckStatusCaution, "没有可以扰动")
	// ④ 成本加倍（三档：跑赢 / 少赚但更稳 / 跑输）
	win := CustomMetrics{CAGR: .06, BenchCAGR: .05, MaxDD: -.3, BenchMaxDD: -.3}
	winThin := CustomMetrics{CAGR: .051, BenchCAGR: .05, MaxDD: -.3, BenchMaxDD: -.3}
	steady := CustomMetrics{CAGR: .03, BenchCAGR: .05, MaxDD: -.15, BenchMaxDD: -.3}
	steadyLow := CustomMetrics{CAGR: .025, BenchCAGR: .05, MaxDD: -.16, BenchMaxDD: -.3}
	lose := CustomMetrics{CAGR: .03, BenchCAGR: .05, MaxDD: -.25, BenchMaxDD: -.3}
	negative := CustomMetrics{CAGR: -.01, BenchCAGR: .05, MaxDD: -.05, BenchMaxDD: -.3}
	add("cost pass", g(gradeCost(win, winThin, false)), CheckStatusPass, "成本翻倍后年化比基准多 0.1")
	add("cost pass capped", g(gradeCost(win, winThin, true)), CheckStatusCaution, "没能真正翻倍")
	add("cost caution win to steady", g(gradeCost(win, steady, false)), CheckStatusCaution, "不再跑赢")
	add("cost caution win to lose", g(gradeCost(win, lose, false)), CheckStatusCaution, "不再跑赢")
	add("cost caution steady held", g(gradeCost(steady, steadyLow, false)), CheckStatusCaution, "少赚但更稳")
	add("cost fail steady to lose", g(gradeCost(steady, negative, false)), CheckStatusFail, "掉到跑输")
	add("cost fail lose", g(gradeCost(lose, lose, false)), CheckStatusFail, "原成本下全区间就跑输")
	// ⑤ 常识
	add("sanity pass", g(gradeSanity(sanityFacts{Exposure: .5, Triggered: true, StopLossPct: 8, StopLossNeed: 1.6})), CheckStatusPass, "")
	add("sanity caution tight stop", g(gradeSanity(sanityFacts{Exposure: .5, Triggered: true, StopLossPct: 1, StopLossNeed: 1.6})), CheckStatusCaution, "容易被正常波动打掉")
	add("sanity caution exposure", g(gradeSanity(sanityFacts{Exposure: .97, Triggered: true})), CheckStatusCaution, "不在 5%–95% 之间")
	add("sanity fail never", g(gradeSanity(sanityFacts{Exposure: 0, Triggered: false})), CheckStatusFail, "从未触发")
	add("sanity fail buy hold", g(gradeSanity(sanityFacts{Exposure: .995, Triggered: true})), CheckStatusFail, "等于买入持有")
	for _, tc := range cases {
		if tc.status != tc.want || !strings.Contains(tc.detail, tc.has) {
			t.Errorf("%s: %s %q, want %s containing %q", tc.name, tc.status, tc.detail, tc.want, tc.has)
		}
	}
	// 三档边界：年化为负或为 0 的不算“少赚但更稳”，回撤要比基准小三成以上。
	for _, tc := range []struct {
		m    CustomMetrics
		want string
	}{
		{CustomMetrics{CAGR: .05, BenchCAGR: .05}, tierWin},
		{CustomMetrics{CAGR: .01, BenchCAGR: .05, MaxDD: -.2, BenchMaxDD: -.3}, tierSteady},
		{CustomMetrics{CAGR: .01, BenchCAGR: .05, MaxDD: -.22, BenchMaxDD: -.3}, tierLose},
		{CustomMetrics{CAGR: -.01, BenchCAGR: .05, MaxDD: -.05, BenchMaxDD: -.3}, tierLose},
		{CustomMetrics{CAGR: 0, BenchCAGR: .05, MaxDD: -.05, BenchMaxDD: -.3}, tierLose},
	} {
		if got := fullTier(tc.m); got != tc.want {
			t.Errorf("tier %+v = %s, want %s", tc.m, got, tc.want)
		}
	}
	// 总评的一句话原因：先取未通过项，再取谨慎项。
	head := checkHeadline([]CheckItem{{Label: "参数扰动", Status: CheckStatusCaution, Reason: "相邻参数有 2 组不再跑赢基准"}, {Label: "交易次数", Status: CheckStatusFail, Reason: "只有 3 轮买卖，样本太少"}})
	if head != "交易次数：只有 3 轮买卖，样本太少" || checkHeadline([]CheckItem{{Status: CheckStatusPass}}) != "" {
		t.Fatalf("headline = %q", head)
	}
	if s := overallStatus([]CheckItem{{Status: CheckStatusPass}, {Status: CheckStatusCaution}}); s != CheckStatusCaution {
		t.Fatalf("overall caution = %s", s)
	}
	if s := overallStatus([]CheckItem{{Status: CheckStatusCaution}, {Status: CheckStatusFail}}); s != CheckStatusFail {
		t.Fatalf("overall fail = %s", s)
	}
	if s := overallStatus([]CheckItem{{Status: CheckStatusPass}, {Status: CheckStatusPass}}); s != CheckStatusPass {
		t.Fatalf("overall pass = %s", s)
	}
	hints := checkHints(CheckOptions{Attempt: 6, AIOrigin: true, AIDataTo: "2026-12-18"})
	if len(hints) != 2 || !strings.Contains(hints[0].Text, "第 6 版") || !strings.Contains(hints[1].Text, "2026-12-18") {
		t.Fatalf("hints = %+v", hints)
	}
	if len(checkHints(CheckOptions{Attempt: 5})) != 0 {
		t.Fatal("5 versions should not hint yet")
	}
}

func TestPerturbationsBounded(t *testing.T) {
	spec := CustomSpec{BuyLogic: "and", SellLogic: "or",
		BuyRules:    []CustomRule{{Type: "ma_cross", Op: "cross_up", Param1: 20, Param2: 60}, {Type: "thermo", Op: "lt", Value: 30}},
		SellRules:   []CustomRule{{Type: "ma_cross", Op: "cross_down", Param1: 20, Param2: 60}},
		StopLossPct: 8}
	vs := customPerturbations(spec)
	// 买卖共用的 MA20、MA60 各算一个参数 + 温度阈值 + 止损 = 4 个参数 × 2。
	if len(vs) != 8 {
		t.Fatalf("variants = %d", len(vs))
	}
	if vs[0].BuyRules[0].Param1 != 16 || vs[0].SellRules[0].Param1 != 16 || vs[1].BuyRules[0].Param1 != 24 || vs[1].SellRules[0].Param1 != 24 ||
		vs[2].BuyRules[0].Param2 != 48 || vs[2].SellRules[0].Param2 != 48 || math.Abs(vs[4].BuyRules[1].Value-24) > 1e-9 || math.Abs(vs[6].StopLossPct-6.4) > 1e-9 ||
		spec.BuyRules[0].Param1 != 20 || spec.SellRules[0].Param1 != 20 {
		t.Fatalf("variants wrong or base mutated: %+v %+v", vs[0], spec)
	}
	// 有固定范围的阈值扰动后夹回范围：RSI 90 上浮两成是 108，夹到 100；RSI 100 只剩下浮一组。
	rsi := CustomSpec{BuyLogic: "and", SellLogic: "or", BuyRules: []CustomRule{{Type: "rsi", Op: "gt", Param1: 14, Value: 90}}, SellRules: []CustomRule{{Type: "rsi", Op: "gt", Param1: 14, Value: 100}}}
	rv := customPerturbations(rsi)
	var got []float64
	for _, v := range rv[2:] { // 前两组是共用的 RSI 周期 14
		got = append(got, v.BuyRules[0].Value+v.SellRules[0].Value)
	}
	if len(rv) != 5 || math.Abs(got[0]-(72+100)) > 1e-9 || math.Abs(got[1]-(100+100)) > 1e-9 || math.Abs(got[2]-(90+80)) > 1e-9 {
		t.Fatalf("clamped variants = %d %v", len(rv), got)
	}
	// 买卖阈值不同（温度低于 30 买、高于 70 卖）时各算一个参数。
	thermo := CustomSpec{BuyLogic: "and", SellLogic: "or", BuyRules: []CustomRule{{Type: "thermo", Op: "lt", Value: 30}}, SellRules: []CustomRule{{Type: "thermo", Op: "gt", Value: 70}}}
	if n := len(customPerturbations(thermo)); n != 4 {
		t.Fatalf("thermo variants = %d", n)
	}
	if got := perturbValues(3, true); len(got) != 2 || got[0] != 2 || got[1] != 4 {
		t.Fatalf("small int = %v", got)
	}
	if got := perturbValues(1, true); len(got) != 1 || got[0] != 2 {
		t.Fatalf("period 1 = %v", got)
	}
	many := CustomSpec{BuyLogic: "and", SellLogic: "or"}
	for i := range 12 {
		many.BuyRules = append(many.BuyRules, CustomRule{Type: "ma_cross", Op: "gt", Param1: 10 + i, Param2: 30 + i})
	}
	if n := len(customPerturbations(many)); n != CheckPerturbMaxGroups {
		t.Fatalf("cap = %d", n)
	}
	rot := RotationSpec{Universe: []string{"510300", "159915"}, Lookback: 20, Factor: "roc", Frequency: "monthly", Top: 1, Weighting: "equal", Filter: "none"}
	// 回看 16/24；持有数 2（0 不合法）→ 3 组。
	if n := len(rotationPerturbations(rot)); n != 3 {
		t.Fatalf("rotation variants = %d", n)
	}
}

// checkSeries 是一段带趋势的正弦行情（约 11 年工作日），均线交叉策略会交易几十轮。
func checkSeries() []CustomSeriesPoint {
	var pts []CustomSeriesPoint
	d := time.Date(2014, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; d.Year() < 2025; d = d.AddDate(0, 0, 1) {
		if d.Weekday() == time.Saturday || d.Weekday() == time.Sunday {
			continue
		}
		c := 100 * math.Exp(.0002*float64(i)) * (1 + .12*math.Sin(2*math.Pi*float64(i)/90))
		pts = append(pts, CustomSeriesPoint{Date: d.Format(time.DateOnly), Open: c, Close: c, High: c, Low: c, RawClose: c, Mult: 1,
			ThermoTS: math.NaN(), ThermoV: math.NaN(), PE: math.NaN(), PB: math.NaN(), BenchmarkClose: c})
		i++
	}
	return pts
}

func TestCheckCustomEndToEnd(t *testing.T) {
	pts := checkSeries()
	spec := CustomSpec{Target: CustomTarget{Kind: "index", Code: "000300"}, BuyLogic: "and", SellLogic: "or", From: "2014-01-01", CostBps: 5, ExecLag: 1,
		BuyRules: []CustomRule{{Type: "ma_cross", Op: "cross_up", Param1: 10, Param2: 30}}, SellRules: []CustomRule{{Type: "ma_cross", Op: "cross_down", Param1: 10, Param2: 30}}}
	if err := ValidateCustomSpec(&spec); err != nil {
		t.Fatal(err)
	}
	res, err := CheckCustom(context.Background(), pts, spec, CheckOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 5 || res.Backtest == nil || res.Backtest.Split != CheckDefaultSplit || res.Runs != 1+4+1 {
		t.Fatalf("result = %+v", res)
	}
	ids := []string{checkItemTrades, checkItemOOS, checkItemPerturb, checkItemCost, checkItemSanity}
	for i, it := range res.Items {
		if it.ID != ids[i] || it.Threshold == "" || it.Detail == "" || (it.Status != CheckStatusPass && it.Status != CheckStatusCaution && it.Status != CheckStatusFail) {
			t.Fatalf("item %d = %+v", i, it)
		}
	}
	if res.Items[0].Status != CheckStatusPass || res.Backtest.Trades < CheckTradesPass || res.Backtest.OOSTrades < CheckTradesOOSPass {
		t.Fatalf("trades item = %+v backtest = %+v", res.Items[0], res.Backtest)
	}
	if res.Items[4].Status != CheckStatusPass {
		t.Fatalf("sanity = %+v", res.Items[4])
	}

	// 买入条件从未触发（没有温度数据）：交易次数与常识都未通过，总评未通过。
	never := spec
	never.BuyRules = []CustomRule{{Type: "thermo", Op: "lt", Value: 30}}
	never.SellRules = []CustomRule{{Type: "thermo", Op: "gt", Value: 70}}
	res, err = CheckCustom(context.Background(), pts, never, CheckOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != CheckStatusFail || res.Items[0].Status != CheckStatusFail || res.Items[4].Status != CheckStatusFail || !strings.Contains(res.Items[0].Detail, "胜率没有意义") {
		t.Fatalf("never triggered = %+v", res.Items)
	}
	if res.Headline != "交易次数：只有 0 轮买卖，样本太少，胜率没有意义" || res.Items[4].Reason != "买入条件从未触发" {
		t.Fatalf("never triggered headline = %q, sanity reason = %q", res.Headline, res.Items[4].Reason)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := CheckCustom(ctx, pts, spec, CheckOptions{}); err == nil {
		t.Fatal("cancelled check should fail")
	}
	if _, err := CheckCustom(context.Background(), pts, CustomSpec{Plugin: "x"}, CheckOptions{}); err == nil {
		t.Fatal("plugin spec should be rejected")
	}
}

func TestCheckRotationEndToEnd(t *testing.T) {
	a := checkSeries()
	b := make([]CustomSeriesPoint, len(a))
	for i, p := range a {
		c := 100 * (1 + .1*math.Cos(2*math.Pi*float64(i)/120))
		p.Close, p.Open, p.High, p.Low, p.RawClose = c, c, c, c, c
		b[i] = p
	}
	spec := RotationSpec{Universe: []string{"510300", "159915"}, Lookback: 20, Factor: "roc", Frequency: "monthly", Top: 1, Weighting: "equal", Filter: "none", CostBps: 5, From: "2014-01-01"}
	res, err := CheckRotation(context.Background(), map[string][]CustomSeriesPoint{"510300": a, "159915": b}, spec, CheckOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 5 || res.Backtest.Unit != "次" || res.Items[0].Unit != "次" || res.Runs != 1+3+1 {
		t.Fatalf("rotation check = %+v", res)
	}
	if res.Backtest.Trades < CheckRebalancesPass || res.Items[0].Status != CheckStatusPass {
		t.Fatalf("rotation trades = %+v %+v", res.Items[0], res.Backtest)
	}
}
