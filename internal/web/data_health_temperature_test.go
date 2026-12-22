package web

import (
	"math"
	"strings"
	"testing"

	"market-thermometer/internal/engine"
	"market-thermometer/internal/job"
)

// v7 H3：当日温度没算出（缺两维及以上）要在数据健康报出来，给补数入口；算出来时正常，缺一维时注明。
func TestTemperatureDomain(t *testing.T) {
	nan := math.NaN()
	all := [4]float64{1, 1, 1, 1}
	d := temperatureDomain(engine.Day{Date: "2026-12-21", T: [4]float64{nan, nan, 50, 60}, TS: nan}, all)
	if d.Status != job.HealthPartial || !strings.Contains(d.Detail, "2026-12-21 的温度没算出：缺「交投热度、两融杠杆」维度") {
		t.Fatalf("没算出：%+v", d)
	}
	if d.Fix == nil || d.Fix.Action != "sync.core" || d.Recover == "" {
		t.Fatalf("要有补数入口和自动恢复说明：%+v", d)
	}
	if d := temperatureDomain(engine.Day{Date: "2026-12-21", T: [4]float64{31, nan, 50, 60}, TS: 40.2}, all); d.Status != job.HealthOK || !strings.Contains(d.Detail, "40.2°（缺「两融杠杆」") {
		t.Fatalf("缺一维照常出温度：%+v", d)
	}
	if d := temperatureDomain(engine.Day{Date: "2026-12-21", T: [4]float64{31, 70, nan, 13}, TS: 31.1}, [4]float64{1, 1, 0, 1}); d.Status != job.HealthOK || strings.Contains(d.Detail, "缺") {
		t.Fatalf("权重为 0 的维度不算缺：%+v", d)
	}
}
