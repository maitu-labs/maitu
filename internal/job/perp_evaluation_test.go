package job

import (
	"testing"
	"time"

	"market-thermometer/internal/store"
)

func TestPerpFreshness(t *testing.T) {
	now := time.Date(2026, 6, 20, 0, 0, 0, 0, time.UTC)
	h := time.Hour.Milliseconds()
	at := now.UnixMilli()
	// 三天前的密集结算不应推高当前年化。
	var rates []store.FundingRatePoint
	for i := int64(96); i > 72; i-- {
		rates = append(rates, store.FundingRatePoint{T: at - i*h})
	}
	rates = append(rates, store.FundingRatePoint{T: at - 20*h}, store.FundingRatePoint{T: at - 12*h, Rate: 0.0002})
	oi := []DerivativesOI{{T: at - 27*h, OIUSD: 100}, {T: at - 3*h, OIUSD: 112}}
	basis := []DerivativesBasis{{T: at - 27*h}, {T: at - 3*h, BasisPct: 0.002}}
	m, sig, _ := evaluatePerp(rates, oi, basis, "okx", "1H", now)
	if *m.FundingAnnual > 22 || len(sig) != 0 || *m.Signal != 0 {
		t.Fatalf("混入了三天前的年化：%+v", sig)
	}
	rates[len(rates)-1].Rate = 0.0004
	m, sig, _ = evaluatePerp(rates, oi, basis, "okx", "1H", now)
	if *m.Signal != 1 || len(sig) != 1 || sig[0].Status != signalTriggered {
		t.Fatalf("正好 12 小时和 3 小时仍有效：%+v", sig)
	}
	basis[1].T--
	m, sig, _ = evaluatePerp(rates, oi, basis, "okx", "1H", now)
	if *m.Signal != 0 || m.BasisPct != nil || sig[0].Status != signalInsufficient {
		t.Fatalf("过期基差仍亮灯：%+v", sig)
	}
	rates[len(rates)-1].Rate = -0.0003
	m, sig, _ = evaluatePerp(rates, nil, basis, "okx", "1H", now)
	if *m.Signal != -1 || len(sig) != 2 || sig[1].Kind != "freeze" || sig[1].Status != signalTriggered {
		t.Fatalf("冰点不依赖持仓和基差：%+v", sig)
	}
	m, sig, settled := evaluatePerp(rates, nil, basis, "okx", "1H", now.Add(time.Millisecond))
	if m.Signal != nil || settled != nil || len(sig) != 2 || sig[1].Status != signalInsufficient {
		t.Fatalf("过期费率仍亮灯：%+v", sig)
	}
}
