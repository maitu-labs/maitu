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
	if d := temperatureDomain(engine.Day{Date: "2026-12-21", T: [4]float64{31, nan, 50, 60}, TS: 40.2}, all); d.Status != job.HealthOK || !strings.Contains(d.Detail, "2026-12-21 温度 40.2°（按降级计算：缺「两融杠杆」") {
		t.Fatalf("缺一维照常出温度：%+v", d)
	}
	if d := temperatureDomain(engine.Day{Date: "2026-12-21", T: [4]float64{31, 70, nan, 13}, TS: 31.1}, [4]float64{1, 1, 0, 1}); d.Status != job.HealthOK || strings.Contains(d.Detail, "缺") {
		t.Fatalf("权重为 0 的维度不算缺：%+v", d)
	}
}

// 收盘后到 18:00 应有日期仍是前一交易日：当天分数已算出（哪怕降级）就写当天日期和“按降级计算”。
func TestTemperatureDayPrefersToday(t *testing.T) {
	nan := math.NaN()
	all := [4]float64{1, 1, 1, 1}
	prev := engine.Day{Date: "2026-12-21", T: [4]float64{30, 40, 50, 60}, TS: 33.9}
	today := engine.Day{Date: "2026-12-22", T: [4]float64{31, 41, nan, 60}, TS: 35.2, Degraded: true}
	day, ok := temperatureDay([]engine.Day{prev, today}, "2026-12-21")
	if d := temperatureDomain(day, all); !ok || d.Latest != "2026-12-22" || d.Expected != "2026-12-22" || !strings.Contains(d.Detail, "2026-12-22 温度 35.2°（按降级计算：缺") {
		t.Fatalf("降级的当天分数：%+v", d)
	}
	today.T[2] = 50
	if d := temperatureDomain(today, all); !strings.Contains(d.Detail, "按降级计算：市盈率用了备用估值") {
		t.Fatalf("备用估值也要注明：%+v", d)
	}
	today.TS = nan
	if day, ok := temperatureDay([]engine.Day{prev, today}, "2026-12-21"); !ok || day.Date != "2026-12-21" {
		t.Fatalf("宽限内当天还没算出时看前一交易日：%+v", day)
	}
	if day, ok := temperatureDay([]engine.Day{today}, "2026-12-22"); !ok || day.Date != "2026-12-22" {
		t.Fatalf("过了宽限仍没算出要报当天：%+v", day)
	}
	if _, ok := temperatureDay(nil, "2026-12-22"); ok {
		t.Fatal("没有分数行时不出这一行")
	}
}
