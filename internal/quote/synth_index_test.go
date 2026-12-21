package quote

import (
	"testing"
	"time"
)

// 指数的当日分时：通达信分时的“量”是成交额（万元），快照合成用累计成交额的增量；分时点的量都是成交额（元）。
// 指数分钟 K 的量仍是成交量（快照累计），不被分时点的成交额覆盖。个股不变：分时点是股、分钟 K 用分时校准。
func TestIndexMinuteVolumeIsAmount(t *testing.T) {
	at := time.Date(2026, 12, 21, 10, 0, 10, 0, Shanghai)
	idx := Key{KindIndex, "sh000001"}
	s := newSeries(idx, "2026-12-21")
	s.apply(Quote{Kind: KindIndex, Price: 3600, PreClose: 3590, Volume: 1e10, Amount: 1.2e11}, at)
	res := s.apply(Quote{Kind: KindIndex, Price: 3601, PreClose: 3590, Volume: 1e10 + 3e7, Amount: 1.2e11 + 4e8}, at.Add(3*time.Second))
	if len(res.points) != 1 || res.points[0].Vol != 4e8 {
		t.Fatalf("synthesised index point must carry the amount delta: %+v", res.points)
	}
	if b := s.bars["1m"]; b == nil || b.V != 3e7 {
		t.Fatalf("index 1m bar keeps the share volume: %+v", s.bars["1m"])
	}
	raw := make([]RawMinute, 31)
	for i := range raw {
		raw[i] = RawMinute{Price: 3600, Avg: 3590, Lots: 25000}
	}
	s.calibrate(raw, at.Add(5*time.Second))
	if got := s.points[0].Vol; got != 25000*1e4 {
		t.Fatalf("calibrated index point = amount in yuan: %v", got)
	}
	if b := s.bars["1m"]; b.V != 3e7 {
		t.Fatalf("calibration must not overwrite the index bar volume with amounts: %v", b.V)
	}

	stock := Key{KindStock, "600519"}
	s = newSeries(stock, "2026-12-21")
	s.apply(Quote{Kind: KindStock, Price: 1500, PreClose: 1490, Volume: 1e6, Amount: 1.5e9}, at)
	res = s.apply(Quote{Kind: KindStock, Price: 1501, PreClose: 1490, Volume: 1e6 + 300, Amount: 1.5e9 + 450300}, at.Add(3*time.Second))
	if len(res.points) != 1 || res.points[0].Vol != 300 {
		t.Fatalf("stock point keeps the share delta: %+v", res.points)
	}
	for i := range raw {
		raw[i] = RawMinute{Price: 1500, Avg: 1500, Lots: 7}
	}
	s.calibrate(raw, at.Add(5*time.Second))
	if s.points[0].Vol != 700 || s.bars["1m"].V != 700 {
		t.Fatalf("stock calibration: point %v bar %v", s.points[0].Vol, s.bars["1m"].V)
	}
}
