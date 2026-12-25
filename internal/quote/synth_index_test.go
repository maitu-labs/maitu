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
	if got := s.minutePoint(0).Vol; got != 25000*1e4 {
		t.Fatalf("calibrated index point = amount in yuan: %v", got)
	}
	if b := s.bars["1m"]; b.V != 3e7 {
		t.Fatalf("calibration must not overwrite the index bar volume with amounts: %v", b.V)
	}

	stock := Key{KindStock, "600519"}
	s = newSeries(stock, "2026-12-21")
	// 与下面 31 分钟 × 700 股的校准总量一致，避免把单位测试变成迟到校准。
	s.apply(Quote{Kind: KindStock, Price: 1500, PreClose: 1490, Volume: 21400, Amount: 21400 * 1500}, at)
	res = s.apply(Quote{Kind: KindStock, Price: 1501, PreClose: 1490, Volume: 21400 + 300, Amount: 21400*1500 + 450300}, at.Add(3*time.Second))
	if len(res.points) != 1 || res.points[0].Vol != 300 {
		t.Fatalf("stock point keeps the share delta: %+v", res.points)
	}
	for i := range raw {
		raw[i] = RawMinute{Price: 1500, Avg: 1500, Lots: 7}
	}
	s.calibrate(raw, at.Add(5*time.Second))
	if s.minutePoint(0).Vol != 700 || s.bars["1m"].V != 700 {
		t.Fatalf("stock calibration: point %v bar %v", s.minutePoint(0).Vol, s.bars["1m"].V)
	}
}

// 换源时累计成交额对不齐：成交额增量明显超出“成交量增量 × 累计均价”时按后者估，指数分时不出现突高的成交额柱。
func TestIndexAmountJumpOnSourceSwitchIsCapped(t *testing.T) {
	at := time.Date(2026, 12, 21, 10, 0, 10, 0, Shanghai)
	s := newSeries(Key{KindIndex, "sh000001"}, "2026-12-21")
	s.apply(Quote{Kind: KindIndex, Source: "tdx", Price: 3600, Volume: 1e10, Amount: 1.2e11}, at)
	// 另一个源的累计成交额多出 50 亿，但成交量只多 100 万股（按均价 12 元约 1200 万元）
	res := s.apply(Quote{Kind: KindIndex, Source: "tencent", Price: 3601, Volume: 1e10 + 1e6, Amount: 1.2e11 + 5e9}, at.Add(3*time.Second))
	if len(res.points) != 1 || res.points[0].Vol < 1.1e7 || res.points[0].Vol > 1.3e7 {
		t.Fatalf("amount jump must be estimated from volume × average: %+v", res.points)
	}
	// 校准累计只增加 1200 万元，不能把原始源多报的 49.88 亿元补回当前分钟。
	raw := make([]RawMinute, 31)
	raw[29] = RawMinute{Price: 3600, Lots: 12000000}
	raw[30] = RawMinute{Price: 3601, Lots: 1200}
	s.calibrate(raw, at.Add(4*time.Second))
	if got := s.minuteEvent(true, nil).Points; len(got) != 2 || got[1].Vol != 1.2e7 {
		t.Fatalf("校准后不应出现跳变: %v", got)
	}
	// 之后正常增量照常累计（基线已跟上新源）
	res = s.apply(Quote{Kind: KindIndex, Source: "tencent", Price: 3602, Volume: 1e10 + 2e6, Amount: 1.2e11 + 5e9 + 1.25e7}, at.Add(6*time.Second))
	if got := res.points[0].Vol; got != 1.2e7+1.25e7 {
		t.Fatalf("normal delta after the switch: %v", got)
	}
}

// 主实例 2026-12-23 09:02（盘前）：茅台分时图在今天 09:31 有一个昨收价的点（量 0），看上去像今天已经涨了 1.94%。
func TestCalibrateSkipsPreOpenPlaceholder(t *testing.T) {
	k := Key{KindStock, "600519"}
	at := func(hh, mm int) time.Time { return time.Date(2026, 12, 23, hh, mm, 0, 0, Shanghai) }
	placeholder := []RawMinute{{Price: 1530, Avg: 1530}}
	for _, c := range []struct {
		name string
		at   time.Time
		raw  []RawMinute
		want int
	}{
		{"盘前占位", at(9, 2), placeholder, 0},
		{"集合竞价占位", at(9, 20), placeholder, 0},
		{"9:24 占位", at(9, 24), placeholder, 0},
		{"9:25 撮合后", at(9, 25), placeholder, 1},
		{"按上一交易日日期校准", time.Date(2026, 12, 22, 0, 0, 0, 0, Shanghai), placeholder, 0},
		{"开盘第一分钟还没成交", at(9, 30), placeholder, 1},
		{"开盘第一分钟有成交", at(9, 30), []RawMinute{{Price: 1531, Avg: 1531, Lots: 20}}, 1},
		{"收盘后整天", at(16, 0), make([]RawMinute, 240), 240},
	} {
		s := newSeries(k, tradingDate(c.at))
		s.calibrate(c.raw, c.at)
		if len(s.points) != c.want || !s.calibrated {
			t.Errorf("%s：%d 个点，应为 %d（calibrated=%v）", c.name, len(s.points), c.want, s.calibrated)
		}
	}
}
