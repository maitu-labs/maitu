package quote

import (
	"math"
	"testing"
	"time"

	"github.com/bensema/gotdx/proto"
)

func histDay() time.Time { return time.Date(2026, 11, 20, 0, 0, 0, 0, Shanghai) }

func TestHistoryMinutePointsStock(t *testing.T) {
	k, _ := ParseKey(KindStock, "600519")
	raw := make([]proto.HistoryMinuteTimeData, 240)
	for i := range raw {
		raw[i] = proto.HistoryMinuteTimeData{Price: 1450 + float64(i)/10, Avg: 1460, Vol: 100}
	}
	pts, suspended := HistoryMinutePoints(k, histDay(), raw)
	if suspended || len(pts) != 240 {
		t.Fatalf("n=%d suspended=%v", len(pts), suspended)
	}
	if pts[0].Label != "09:31" || pts[119].Label != "11:30" || pts[120].Label != "13:01" || pts[239].Label != "15:00" {
		t.Fatalf("labels: %s %s %s %s", pts[0].Label, pts[119].Label, pts[120].Label, pts[239].Label)
	}
	if want := time.Date(2026, 11, 20, 9, 31, 0, 0, Shanghai).Unix(); pts[0].T != want {
		t.Fatalf("t=%d want %d", pts[0].T, want)
	}
	// 个股量是手，换成股；均价保留
	if pts[0].Vol != 10000 || pts[0].Avg != 1460 || pts[0].I != 0 || pts[239].I != 239 {
		t.Fatalf("point: %+v", pts[0])
	}
}

func TestHistoryMinutePointsIndexAmountAndNoAvg(t *testing.T) {
	k, _ := ParseKey(KindIndex, "sh000001")
	raw := []proto.HistoryMinuteTimeData{{Price: 3532.08, Avg: 3420.8, Vol: 292738}}
	pts, _ := HistoryMinutePoints(k, histDay(), raw)
	// 指数的“量”是成交额（万元）→ 元；“均价”不是均价 → 0
	if pts[0].Avg != 0 || pts[0].Vol != 292738*1e4 || pts[0].Price != 3532.08 {
		t.Fatalf("index point: %+v", pts[0])
	}
}

func TestHistoryMinutePointsFundUnits(t *testing.T) {
	// LOF 161725：gotdx 分时按两位小数解（放大 10 倍），换回真实的三位小数价
	k, _ := ParseKey(KindFund, "161725")
	pts, _ := HistoryMinutePoints(k, histDay(), []proto.HistoryMinuteTimeData{{Price: 6.11, Avg: 6.105, Vol: 3}})
	if math.Abs(pts[0].Price-0.611) > 1e-9 || math.Abs(pts[0].Avg-0.6105) > 1e-9 || pts[0].Vol != 300 {
		t.Fatalf("LOF: %+v", pts[0])
	}
	// ETF 510300：gotdx 已按三位小数解，不再换算
	k, _ = ParseKey(KindFund, "510300")
	pts, _ = HistoryMinutePoints(k, histDay(), []proto.HistoryMinuteTimeData{{Price: 4.018, Avg: 4.0013, Vol: 5}})
	if pts[0].Price != 4.018 || pts[0].Avg != 4.0013 {
		t.Fatalf("ETF: %+v", pts[0])
	}
}

func TestHistoryMinutePointsSuspended(t *testing.T) {
	// 停牌日：通达信给 240 个前收价的平点、量全 0（600150 2024-09-05 实测）
	k, _ := ParseKey(KindStock, "600150")
	raw := make([]proto.HistoryMinuteTimeData, 240)
	for i := range raw {
		raw[i] = proto.HistoryMinuteTimeData{Price: 34.9, Avg: 34.9}
	}
	if _, suspended := HistoryMinutePoints(k, histDay(), raw); !suspended {
		t.Fatal("all-zero volume day must be reported as suspended")
	}
	raw[100].Vol = 1
	if _, suspended := HistoryMinutePoints(k, histDay(), raw); suspended {
		t.Fatal("a day with any trade is not suspended")
	}
	if pts, suspended := HistoryMinutePoints(k, histDay(), nil); suspended || len(pts) != 0 {
		t.Fatal("empty reply is no data, not suspended")
	}
}
