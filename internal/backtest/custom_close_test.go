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
