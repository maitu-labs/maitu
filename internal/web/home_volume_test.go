package web

import (
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/indicator/readbar"
	"market-thermometer/internal/store"
)

// testIsOpen 按周末与内置节假日判断交易日（与 store.IsTradingDay 的兜底口径一致）。
func testIsOpen(date string) bool {
	t, _ := time.Parse(time.DateOnly, date)
	return t.Weekday() != time.Saturday && t.Weekday() != time.Sunday && !store.IsBuiltInClosure(date)
}

func shAt(t *testing.T, s string) time.Time {
	t.Helper()
	v, err := time.ParseInLocation("2006-01-02 15:04", s, ds.Shanghai)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestVolumeModeAtFollowsTradingCalendar(t *testing.T) {
	cases := []struct {
		name, now string
		intraday  bool
		frac      float64
		closed    string
	}{
		{"周六上午看周五全天", "2026-12-19 10:39", false, 0, "2026-12-18"},
		{"周六 11:02 还是周五", "2026-12-19 11:02", false, 0, "2026-12-18"},
		{"周日晚上", "2026-12-20 21:00", false, 0, "2026-12-18"},
		{"国庆节看节前最后一个交易日", "2026-10-02 10:30", false, 0, "2026-09-30"},
		{"周一盘前看上周五", "2026-12-21 08:50", false, 0, "2026-12-18"},
		{"集合竞价仍看上一交易日", "2026-12-21 09:20", false, 0, "2026-12-18"},
		{"开盘 15 分钟内仍看上一交易日", "2026-12-21 09:40", false, 0, "2026-12-18"},
		{"盘中按已交易时间折算", "2026-12-21 10:30", true, 60.0 / 240, "2026-12-18"},
		{"午休停在半天", "2026-12-21 12:10", true, 0.5, "2026-12-18"},
		{"午休结束前一分钟", "2026-12-21 12:59", true, 0.5, "2026-12-18"},
		{"下午", "2026-12-21 14:00", true, 180.0 / 240, "2026-12-18"},
		{"收盘竞价与盘后固定价格交易期间仍按盘中（比例为 1）", "2026-12-21 15:10", true, 1, "2026-12-18"},
		{"15:30 定稿后看今天全天", "2026-12-21 15:30", false, 0, "2026-12-21"},
		{"晚上看今天全天", "2026-12-21 22:00", false, 0, "2026-12-21"},
	}
	for _, c := range cases {
		m := volumeModeAt(shAt(t, c.now), testIsOpen)
		if m.Intraday != c.intraday || math.Abs(m.Frac-c.frac) > 1e-9 || m.Closed != c.closed {
			t.Errorf("%s（%s）：%+v，想要 intraday=%v frac=%v closed=%s", c.name, c.now, m, c.intraday, c.frac, c.closed)
		}
	}
}

// volumeDays 造 25 个交易日：每天成交量 1e6，最后一天（2026-12-18 周五）为 last。
func volumeDays(last float64) []readbar.RawDay {
	var days []readbar.RawDay
	d := time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC)
	for len(days) < 25 {
		if d.Weekday() != time.Saturday && d.Weekday() != time.Sunday {
			days = append(days, readbar.RawDay{Date: d.Format(time.DateOnly), Open: 10, High: 10.2, Low: 9.9, Close: 10, Volume: 1e6, Mult: 1})
		}
		d = d.AddDate(0, 0, 1)
	}
	days[len(days)-1].Volume = last
	return days
}

func TestClosedVolumeRatioMatchesReadbarAndIgnoresClock(t *testing.T) {
	days := volumeDays(2.4e6)
	if days[len(days)-1].Date != "2026-12-18" {
		t.Fatalf("样本最后一天：%s", days[len(days)-1].Date)
	}
	b := mydayBase{kind: store.SecStock, days: days}
	// K 线读盘的算法：同一输入的最后一根 RelVol。
	_, digits, limitOn := readbarLimits(store.SecStock, "603191", "")
	pts := readbar.Series(readbar.AdjustWith(days, limitOn, digits), readbar.Options{})
	want := *pts[len(pts)-1].Candle.RelVol
	if math.Abs(want-2.4e6/((19e6+2.4e6)/20)) > 1e-9 {
		t.Fatalf("读盘量比：%v", want)
	}
	q := LiveQuote{Date: "2026-12-18", Amount: 2.4e7, Volume: 2.4e6, Price: 10}
	var texts []string
	for _, now := range []string{"2026-12-19 10:39", "2026-12-19 10:42", "2026-12-19 11:02", "2026-12-20 20:00", "2026-12-21 09:00"} {
		r, ratio, ok := b.volume("603191", volumeModeAt(shAt(t, now), testIsOpen), q)
		if !ok || math.Abs(ratio-want) > 1e-9 {
			t.Fatalf("%s：倍数 %v，想要与 K 线读盘一致的 %v", now, ratio, want)
		}
		if len(r) != 1 || !strings.Contains(r[0].Detail, "12-18 全天") {
			t.Fatalf("%s：%+v", now, r)
		}
		texts = append(texts, r[0].Text)
	}
	for _, s := range texts {
		if s != texts[0] {
			t.Fatalf("休市时段倍数随时钟变化：%v", texts)
		}
	}
	// 本地日线还没同步到周五（周五收盘后）：用当天报价补上这一根，结果与同步后相同。
	partial := mydayBase{kind: store.SecStock, days: days[:len(days)-1]}
	if _, ratio, ok := partial.volume("603191", volumeModeAt(shAt(t, "2026-12-18 15:40"), testIsOpen), q); !ok || math.Abs(ratio-want) > 1e-9 {
		t.Fatalf("用收盘后报价补当天：%v %v", ratio, ok)
	}
	// 报价日期对不上（比如还停在前一天）时不编数。
	if _, _, ok := partial.volume("603191", volumeModeAt(shAt(t, "2026-12-18 15:40"), testIsOpen), LiveQuote{Date: "2026-12-17", Volume: 2e6, Price: 10}); ok {
		t.Fatal("报价日期不是要判断的那天时不应算倍数")
	}
	// 茅台情形：全天只有 0.85 倍，休市日不能因为“按已交易时间折算”被放大成 3 倍。
	calm := mydayBase{kind: store.SecStock, days: volumeDays(0.85e6)}
	if r, ratio, ok := calm.volume("600519", volumeModeAt(shAt(t, "2026-12-19 10:39"), testIsOpen), LiveQuote{Date: "2026-12-18", Volume: 0.85e6, Price: 10}); !ok || len(r) != 0 || ratio > 1 {
		t.Fatalf("没放量的不该标“有情况”：%v %+v", ratio, r)
	}
}

func TestIntradayVolumeIgnoresStaleQuote(t *testing.T) {
	amounts := make([]float64, 20)
	for i := range amounts {
		amounts[i] = 1e8
	}
	b := mydayBase{kind: store.SecStock, amounts: amounts, days: volumeDays(1e6)}
	m := volumeModeAt(shAt(t, "2026-12-21 10:30"), testIsOpen)
	// 报价还是上周五的（数据源没更新）：不能把上周五全天成交额当成今天 1 小时的成交额去折算；
	// v7 W1：交易时段也不退回上一交易日全天的口径（那是上一交易日的放量，不是今天的），直接不报。
	r, ratio, ok := b.volume("600519", m, LiveQuote{Date: "2026-12-18", Amount: 1e8, Volume: 1e6, Price: 10})
	if ok || len(r) != 0 || ratio != 0 {
		t.Fatalf("交易时段的过期报价不报放量：%v %v %+v", ok, ratio, r)
	}
	b.days = volumeDays(3e6)
	if r, _, ok := b.volume("600519", m, LiveQuote{Date: "2026-12-18", Amount: 3e7, Volume: 3e6, Price: 10}); ok || len(r) != 0 {
		t.Fatalf("上周五放量 3 倍也不挂在今天的盘中：%+v", r)
	}
}

func TestRecordVolumePrintFlagsDrift(t *testing.T) {
	s := &Server{}
	local := shAt(t, "2026-12-19 10:39")
	s.recordVolumePrint("2026-12-18", map[string]float64{"603191": 2.4, "600519": 0.85}, local, 0)
	s.recordVolumePrint("2026-12-18", map[string]float64{"603191": 2.4, "600519": 0.851}, local.Add(20*time.Minute), 0)
	if _, n, drifts := s.home.myday.volumePrint(); n != 2 || len(drifts) != 0 {
		t.Fatalf("不变或 2%% 以内不算漂移：%d %+v", n, drifts)
	}
	s.recordVolumePrint("2026-12-18", map[string]float64{"603191": 2.0}, local.Add(40*time.Minute), 0)
	if day, _, drifts := s.home.myday.volumePrint(); day != "2026-12-18" || len(drifts) != 1 || drifts[0].Code != "603191" {
		t.Fatalf("同一交易日倍数变了要记下：%s %+v", day, drifts)
	}
	s.recordVolumePrint("2026-12-21", map[string]float64{"603191": 3}, local.AddDate(0, 0, 3), 0)
	if day, n, drifts := s.home.myday.volumePrint(); day != "2026-12-21" || n != 1 || len(drifts) != 0 {
		t.Fatalf("换了交易日重新记：%s %d %+v", day, n, drifts)
	}
}

func TestClosedVolumeRatioQuoteBarCarriesExRightsMult(t *testing.T) {
	days := volumeDays(2e6)
	// 周五是除权日：10 送 10，参考价 5，收盘 5，成交量按新股本是 2e6。
	synced := slices.Clone(days)
	synced[len(synced)-1].Close, synced[len(synced)-1].Open, synced[len(synced)-1].High, synced[len(synced)-1].Low = 5, 5, 5.1, 4.9
	synced[len(synced)-1].Mult = 2
	want, ok := closedVolumeRatio(store.SecStock, "603191", synced, "2026-12-18", LiveQuote{})
	if !ok {
		t.Fatal("同步后的日线算不出")
	}
	q := LiveQuote{Date: "2026-12-18", Open: 5, High: 5.1, Low: 4.9, Price: 5, PreClose: 5, Volume: 2e6}
	got, ok := closedVolumeRatio(store.SecStock, "603191", days[:len(days)-1], "2026-12-18", q)
	if !ok || math.Abs(got-want) > 1e-9 {
		t.Fatalf("用报价补的除权日这一根应与同步后的日线一致：%v vs %v", got, want)
	}
}
