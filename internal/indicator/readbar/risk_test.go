package readbar

import (
	"math"
	"testing"
)

func TestBuildRiskDefaults(t *testing.T) {
	m := BuildRisk(10, 0.4, 0.1, 2, RiskSettings{})
	if m == nil {
		t.Fatal("nil risk map")
	}
	// 止损 10 − 1.5×0.4 = 9.4；R = 0.6；目标 10.9 / 11.8。
	if m.Stop != 9.4 || m.Risk != 0.6 || m.Target1 != 10.9 || m.Target2 != 11.8 {
		t.Fatalf("价位错：%+v", m)
	}
	// 10 万 × 1% ÷ 0.6 = 1666 股 → 1600 股（整手向下取整）。
	if m.Shares != 1600 || m.CappedByCash || math.Abs(m.RiskAmount-960) > 1e-9 || m.PositionValue != 16000 || m.PositionPct != 16 {
		t.Fatalf("仓位错：%+v", m)
	}
	if m.LimitUp != 11 || m.LimitDown != 9 || m.StopBelowLimit || m.Target1AboveLimit || !m.Target2AboveLimit {
		t.Fatalf("涨跌停提示错：%+v", m)
	}
}

func TestBuildRiskCapsAndEdges(t *testing.T) {
	// 风险很小时按风险算的股数买不起：按账户截断。
	m := BuildRisk(100, 0.2, 0.1, 2, RiskSettings{Account: 50000, RiskPct: 2})
	if m.Shares != 500 || !m.CappedByCash {
		t.Fatalf("应按账户截断到 500 股：%+v", m)
	}
	// 风险太大：不够一手。
	m = BuildRisk(1500, 80, 0.1, 2, RiskSettings{Account: 10000, RiskPct: 1})
	if m.Shares != 0 || m.RiskAmount != 0 {
		t.Fatalf("不够一手应为 0：%+v", m)
	}
	// 止损跌破跌停价（ATR 很大）。
	m = BuildRisk(10, 1, 0.1, 2, RiskSettings{})
	if !m.StopBelowLimit || !m.Target1AboveLimit {
		t.Fatalf("应提示止损与目标超出涨跌停：%+v", m)
	}
	// 自定义倍数。
	m = BuildRisk(20, 1, 0.2, 2, RiskSettings{ATRMult: 2, Target1R: 1, Target2R: 2})
	if m.Stop != 18 || m.Target1 != 22 || m.Target2 != 24 || m.StopBelowLimit {
		t.Fatalf("自定义倍数错：%+v", m)
	}
	if BuildRisk(10, math.NaN(), 0.1, 2, RiskSettings{}) != nil || BuildRisk(10, 0, 0.1, 2, RiskSettings{}) != nil || BuildRisk(1, 1, 0.1, 2, RiskSettings{}) != nil {
		t.Fatal("ATR 缺失或止损 ≤ 0 时应返回 nil")
	}
	if m := BuildRisk(10, 0.4, 0, 2, RiskSettings{}); m.LimitUp != 0 || m.StopBelowLimit {
		t.Fatalf("不判断涨跌停时不应提示：%+v", m)
	}
}

func TestRiskSettingsNormalize(t *testing.T) {
	s := RiskSettings{Account: -1, RiskPct: 50, ATRMult: 0.1, Target1R: 3, Target2R: 2}.Normalize()
	if s.Account != 100000 || s.RiskPct != 10 || s.ATRMult != 0.5 || s.Target1R != 3 || s.Target2R != 6 {
		t.Fatalf("normalize = %+v", s)
	}
	if d := (RiskSettings{}).Normalize(); d != DefaultRiskSettings() {
		t.Fatalf("零值应为默认：%+v", d)
	}
}
