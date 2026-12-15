package web

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"market-thermometer/internal/ai/facts"
	"market-thermometer/internal/ai/insight"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/indicator/readbar"
)

func factorsOf(scores ...int) []readbar.Factor {
	names := []string{"趋势", "动量", "力度", "量能", "大周期"}
	out := make([]readbar.Factor, len(scores))
	for i, s := range scores {
		out[i] = readbar.Factor{Key: names[i], Name: names[i], Score: s, Max: 20, Reasons: []string{"测试"}}
	}
	return out
}

// planFixture 造一份读盘结果：分数、行情状态、是否当天上穿可调。
func planFixture(total int, complete, setup bool, regime string, f ...int) *stockReadbar {
	r := &readbar.Reading{Point: readbar.Point{
		Candle: readbar.Candle{Date: "2026-12-11", Close: 10, Direction: "bull"},
		Regime: regime, Setup: setup,
		Score: readbar.Score{Total: total, Complete: complete, Factors: factorsOf(f...)},
	}}
	return &stockReadbar{Code: "600519", AsOf: "2026-12-11", Reading: r, Risk: readbar.BuildRisk(10, 0.4, 0.1, 2, readbar.RiskSettings{})}
}

func TestDecidePlan(t *testing.T) {
	setup := planFixture(80, true, true, readbar.RegimeTrendUp, 20, 20, 20, 12, 8)
	if d := decidePlan(setup, scoreStatusPending); d.Decision != planWait || d.Label != "观望" || d.Blocks[0] != "score_unverified" || d.Confidence != 80 {
		t.Fatalf("评分未验证时最多观望：%+v", d)
	}
	if d := decidePlan(setup, scoreStatusFailed); d.Decision != planWait || d.Blocks[0] != "score_failed" || !strings.Contains(d.Missing[0], "未通过回测") {
		t.Fatalf("评分未通过：%+v", d)
	}
	// 评分未通过时不再把“没到阈值 / 不是当天上穿”写成待触发条件。
	if d := decidePlan(planFixture(55, true, false, readbar.RegimeRange, 20, 15, 10, 0, 10), scoreStatusFailed); len(d.Blocks) != 1 || d.Blocks[0] != "score_failed" {
		t.Fatalf("未通过时只写未通过：%+v", d)
	}
	// 高波动等放弃条件照常。
	if d := decidePlan(planFixture(85, true, true, readbar.RegimeHighVol, 20, 20, 20, 15, 10), scoreStatusFailed); d.Decision != planSkip {
		t.Fatalf("未通过 + 高波动仍是放弃：%+v", d)
	}
	if d := decidePlan(setup, scoreStatusPassed); d.Decision != planLong || d.Label != "可买" || len(d.Blocks) != 0 {
		t.Fatalf("达标且当天上穿应为可买：%+v", d)
	}
	// 有因子低于 12 分：置信度最高 80；全部对齐时可以超过 80。
	aligned := planFixture(90, true, true, readbar.RegimeRange, 20, 20, 20, 14, 16)
	if d := decidePlan(aligned, scoreStatusPassed); d.Confidence != 90 {
		t.Fatalf("全部对齐的置信度 = %d", d.Confidence)
	}
	if d := decidePlan(planFixture(90, true, true, readbar.RegimeRange, 20, 20, 20, 20, 10), scoreStatusPassed); d.Confidence != 80 {
		t.Fatalf("有弱项时置信度应封顶 80：%d", d.Confidence)
	}
	if d := decidePlan(planFixture(75, true, false, readbar.RegimeRange, 20, 20, 20, 5, 10), scoreStatusPassed); d.Decision != planWait || d.Blocks[0] != "not_fresh_cross" {
		t.Fatalf("不是当天上穿：%+v", d)
	}
	if d := decidePlan(planFixture(55, true, false, readbar.RegimeRange, 20, 15, 10, 0, 10), scoreStatusPassed); d.Blocks[0] != "below_threshold" {
		t.Fatalf("没到阈值：%+v", d)
	}
	if d := decidePlan(planFixture(66, false, false, readbar.RegimeRange, 20, 20, 10, 6, 10), scoreStatusPassed); d.Blocks[0] != "score_incomplete" || d.Confidence != 40 {
		t.Fatalf("评分不完整：%+v", d)
	}
	if d := decidePlan(planFixture(85, true, true, readbar.RegimeHighVol, 20, 20, 20, 15, 10), scoreStatusPassed); d.Decision != planSkip || d.Label != "放弃" || d.Blocks[0] != "high_vol" {
		t.Fatalf("高波动应放弃：%+v", d)
	}
	if d := decidePlan(planFixture(40, true, false, readbar.RegimeTrendDown, 0, 10, 10, 10, 10), scoreStatusPassed); d.Decision != planSkip || d.Blocks[0] != "trend_down" {
		t.Fatalf("下降趋势应放弃：%+v", d)
	}
	board := planFixture(80, true, true, readbar.RegimeTrendUp, 20, 20, 20, 0, 20)
	board.Reading.Candle.LimitUp, board.Reading.Candle.OneWord = true, true
	if d := decidePlan(board, scoreStatusPassed); d.Decision != planSkip || d.Blocks[0] != "limit_up_board" {
		t.Fatalf("一字涨停应放弃：%+v", d)
	}
	if d := decidePlan(nil, scoreStatusPassed); d.Decision != planWait || d.Blocks[0] != "no_data" {
		t.Fatalf("没有数据：%+v", d)
	}
}

func assertPlanClean(t *testing.T, name, text string, p *facts.Pack) {
	t.Helper()
	res := facts.Cite(text, p, facts.Options{})
	if res.Voided || len(res.Removed) != 0 {
		t.Fatalf("%s plan fails checker: removed=%+v\n%s", name, res.Removed, text)
	}
	if facts.Forbidden(text) {
		t.Fatalf("%s plan has forbidden wording:\n%s", name, text)
	}
}

func TestStockPlanRuleOnRealSeries(t *testing.T) {
	rb := sampleReadbar(breakoutRaw(time.Date(2026, 12, 11, 0, 0, 0, 0, ds.Shanghai)))
	rb.Risk = readbar.BuildRisk(rb.bars[len(rb.bars)-1].Close, *rb.Reading.Ind.ATR, 0.1, 2, readbar.RiskSettings{})
	if rb.Risk == nil {
		t.Fatal("risk map should exist")
	}
	for _, status := range []string{scoreStatusPending, scoreStatusFailed, scoreStatusPassed} {
		p := stockPlanPackFrom(facts.NewPack(stockPlanKind, "600519"), rb, status)
		rule := stockPlanRule(p)
		assertPlanClean(t, status, rule, p)
		head, points := insight.Split(rule)
		if !strings.Contains(head, "置信度") {
			t.Fatalf("headline = %q", head)
		}
		if status != scoreStatusPassed && strings.Contains(head, "可买") {
			t.Fatalf("评分没通过回测时不应出可买：%q", head)
		}
		joined := strings.Join(points, "\n")
		for _, sec := range []string{"价位：", "理由：", "顾虑：", "失效条件：", "可能失败：", "下一步："} {
			if !strings.Contains(joined, sec) {
				t.Fatalf("%s 计划缺 %s：\n%s", status, sec, rule)
			}
		}
		if !strings.Contains(joined, "第一目标") || strings.Contains(rule, "目标价") || strings.Contains(rule, " 股") {
			t.Fatalf("价位措辞不对：\n%s", rule)
		}
		if status == scoreStatusPending && !strings.Contains(rule, "评分尚未经回测验证") {
			t.Fatalf("pending 应写明尚未验证：\n%s", rule)
		}
		if status == scoreStatusFailed && (!strings.Contains(rule, "未通过回测") || strings.Contains(rule, "上穿阈值")) {
			t.Fatalf("failed 应写明未通过、不写等上穿：\n%s", rule)
		}
	}
	// 止损跌破跌停价、目标超出涨停价时写涨跌停提示。
	rb.Risk = readbar.BuildRisk(rb.bars[len(rb.bars)-1].Close, 1.2, 0.1, 2, readbar.RiskSettings{})
	p := stockPlanPackFrom(facts.NewPack(stockPlanKind, "600519"), rb, scoreStatusPending)
	rule := stockPlanRule(p)
	assertPlanClean(t, "limits", rule, p)
	if !strings.Contains(rule, "涨跌停：止损") || !strings.Contains(rule, "跌停价") {
		t.Fatalf("应提示止损超出跌停：\n%s", rule)
	}
}

func TestStockPlanValidate(t *testing.T) {
	p := stockPlanPackFrom(facts.NewPack(stockPlanKind, "600519"), planFixture(80, true, true, readbar.RegimeTrendUp, 20, 20, 20, 12, 8), scoreStatusPending)
	if r := stockPlanValidate(p, "结论：可买（置信度 80 分[F1]）。\n- 理由：趋势 20 分。"); !strings.Contains(r, "更积极") {
		t.Fatalf("AI 升级结论应被拒：%q", r)
	}
	if r := stockPlanValidate(p, "结论：观望（置信度 80 分[F1]）。"); r != "" {
		t.Fatalf("同级结论应通过：%q", r)
	}
	if r := stockPlanValidate(p, "结论：放弃。"); r != "" {
		t.Fatalf("降级结论应通过：%q", r)
	}
	if r := stockPlanValidate(p, "结论：这只股票还行。"); r == "" {
		t.Fatal("没写结论词应被拒")
	}
	// 规则版自身总能过校验。
	if r := stockPlanValidate(p, stockPlanRule(p)); r != "" {
		t.Fatalf("规则版应过校验：%q", r)
	}
}

func TestRiskMapSettingsEndpoints(t *testing.T) {
	h, cookies, _, _ := newChatServer(t, "", nil)
	w := do(h, http.MethodGet, "/api/risk-map/settings", "", cookies, "")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"account":100000`) {
		t.Fatalf("get = %d %s", w.Code, w.Body)
	}
	w = do(h, http.MethodPut, "/api/risk-map/settings", `{"account":200000,"riskPct":0.5,"atrMult":2,"target1R":2,"target2R":4}`, cookies, "http://mt.local")
	var out struct {
		Settings readbar.RiskSettings `json:"settings"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &out) != nil || out.Settings.Account != 200000 || out.Settings.ATRMult != 2 {
		t.Fatalf("put = %d %s", w.Code, w.Body)
	}
	for _, bad := range []string{`{"account":-5}`, `{"target1R":3,"target2R":2}`, `{"leverage":3}`} {
		if w := do(h, http.MethodPut, "/api/risk-map/settings", bad, cookies, "http://mt.local"); w.Code != http.StatusBadRequest {
			t.Fatalf("%s = %d", bad, w.Code)
		}
	}
}
