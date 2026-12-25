package backtest

import "testing"

func TestCloseIntentSeparateFromFills(t *testing.T) {
	pts := []CustomSeriesPoint{
		{Date: "2025-12-31", Close: 10, PE: 3},
		{Date: "2026-01-05", Close: 10, PE: 1},
		{Date: "2026-01-06", Close: 11, PE: 1},
		{Date: "2026-01-07", Close: 10, PE: 3},
	}
	spec := CustomSpec{Target: CustomTarget{Kind: "stock", Code: "600000"}, PositionPct: 1, ExecLag: 1, BuyRules: []CustomRule{{Type: "pe", Op: "lt", Value: 2}}}
	for i, side := range []string{"buy", "", ""} {
		result := RunCustom(pts[:i+2], spec)
		weight, mark := result.CloseIntent()
		if weight != 1 || mark.Side != side || len(result.Marks) != i/2 || result.Days != i+2 {
			t.Fatalf("day=%d target=%v mark=%+v fills=%v", i, weight, mark, result.Marks)
		}
	}
	// 仍然封板，买入条件已失效，不能虚构成交或向历史添加作废标记。
	pts[2].PE = 3
	blocked := RunCustom(pts[:3], spec)
	if weight, mark := blocked.CloseIntent(); weight != 0 || mark.Side != "" || len(blocked.Marks) != 0 {
		t.Fatalf("blocked=%+v", blocked)
	}
	plugin := RunTargetPositions(pts[:2], []TargetPosition{{Weight: 0}, {Weight: .6}}, spec)
	if weight, mark := plugin.CloseIntent(); weight != .6 || mark.Side != "buy" || len(plugin.Marks) != 0 {
		t.Fatalf("plugin=%+v", plugin)
	}
}

func TestCloseIntentAccumulatesWholeLotWithExecutionLag(t *testing.T) {
	// 次日成交：第一笔减半不足一手，最后收盘不应提前告警。第二笔减半累计清仓。
	spec := CustomSpec{Target: CustomTarget{Kind: "fund", Code: "510300"}, InitialCash: 400, PositionPct: 1, ExecLag: 1, SellStepPct: .5,
		BuyRules: []CustomRule{{Type: "pe", Op: "lt", Value: 2}}, SellRules: []CustomRule{{Type: "pe", Op: "gt", Value: 2}}}
	pts := rawSeries(4, 4, 4, 3.6, 3.6)
	for i, pe := range []float64{2, 1, 3, 3, 2} {
		pts[i].PE = pe
	}
	for i, tc := range []struct {
		weight float64
		side   string
		fills  int
	}{{1, "buy", 0}, {1, "", 1}, {0, "sell", 1}, {0, "", 2}} {
		res := RunCustom(pts[:i+2], spec)
		weight, mark := res.CloseIntent()
		if weight != tc.weight || mark.Side != tc.side || len(res.Marks) != tc.fills {
			t.Errorf("第 %d 日目标 %v 信号 %q 成交 %+v", i+2, weight, mark.Side, res.Marks)
		}
	}
}
