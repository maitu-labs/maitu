package job

import (
	"context"
	"database/sql"
	"encoding/json"
	"math"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"market-thermometer/internal/backtest"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/datasource/tdx"
	"market-thermometer/internal/engine"
	"market-thermometer/internal/screen"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

func shAt(date, clock string) time.Time {
	t, err := time.ParseInLocation("2006-01-02 15:04", date+" "+clock, ds.Shanghai)
	if err != nil {
		panic(err)
	}
	return t
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

// 交易日历：11-06（周五）与 11-09（周一）之间隔着周末，11-11 假设休市（不在日历里）。
var trackCal = []string{"2026-11-04", "2026-11-05", "2026-11-06", "2026-11-09", "2026-11-10", "2026-11-12", "2026-11-13"}

func benchSeries(px ...float64) trackSeries {
	return trackSeries{dates: trackCal[:len(px)], px: px}
}

func TestEntryIndexIsPointInTime(t *testing.T) {
	cases := []struct {
		emitted time.Time
		want    int
	}{
		{shAt("2026-11-05", "10:30"), 1}, // 盘中发出：当日收盘入场
		{shAt("2026-11-05", "15:00"), 2}, // 收盘后发出：下一交易日收盘
		{shAt("2026-11-05", "17:45"), 2},
		{shAt("2026-11-07", "10:00"), 3}, // 周六：下一交易日
		{shAt("2026-11-11", "10:00"), 5}, // 休市日：跳到下一交易日
		{shAt("2026-11-13", "16:00"), -1},
	}
	for _, c := range cases {
		if got := entryIndex(trackCal, c.emitted); got != c.want {
			t.Errorf("entryIndex(%s) = %d, want %d", c.emitted, got, c.want)
		}
	}
}

func TestAdjustedSeriesHandlesExRights(t *testing.T) {
	// 11-06 十送十：不复权价腰斩，除权乘数 2；复权后价格连续
	s := adjustedSeries([]ds.StockBar{{Date: "2026-11-04", Close: 20, Mult: 1}, {Date: "2026-11-05", Close: 22, Mult: 1}, {Date: "2026-11-06", Close: 11, Mult: 2}, {Date: "2026-11-09", Close: 12.1, Mult: 1}})
	want := []float64{20, 22, 22, 24.2}
	for i, v := range want {
		if !near(s.px[i], v) {
			t.Fatalf("adjusted = %v, want %v", s.px, want)
		}
	}
}

func TestEvaluatePositionSignal(t *testing.T) {
	in := trackInput{cal: trackCal, bench: benchSeries(100, 100, 95, 110, 110, 110, 110)}
	rec := store.SignalRecord{ID: 7, Kind: store.SignalPosition, EmittedAt: shAt("2026-11-05", "17:45"), Payload: json.RawMessage(`{"weight":0.8}`)}
	spec, ok := specOf(rec)
	if !ok {
		t.Fatal("spec")
	}
	got := evaluateSignal(rec, spec, in, []int{1, 5}, nil)
	if len(got) != 1 { // 入场 11-06（下标 2），5 日期限要到下标 7，尚未到期
		t.Fatalf("outcomes = %+v", got)
	}
	o := got[0]
	// 入场 11-06 收盘 95，1 日后 11-09 收盘 110：沪深300 +15.79%，八成仓
	idx := 110.0/95 - 1
	if o.SignalID != 7 || o.Horizon != 1 || o.EntryDate != "2026-11-06" || o.ExitDate != "2026-11-09" || !near(o.Ret, 0.8*idx) {
		t.Fatalf("outcome = %+v", o)
	}
	if o.Excess == nil || !near(*o.Excess, 0.8*idx-idx) || o.Hit == nil || !*o.Hit || o.MaxDD != 0 {
		t.Fatalf("excess/hit/dd = %v %v %v", o.Excess, o.Hit, o.MaxDD)
	}
	// 已评估过的期限不重算
	if again := evaluateSignal(rec, spec, in, []int{1}, map[int]bool{1: true}); len(again) != 0 {
		t.Fatalf("re-evaluated: %+v", again)
	}
	// 中性仓位 50%：不计命中
	neutral := store.SignalRecord{Kind: store.SignalPosition, EmittedAt: shAt("2026-11-05", "17:45"), Payload: json.RawMessage(`{"weight":0.5}`)}
	ns, _ := specOf(neutral)
	if o := evaluateSignal(neutral, ns, in, []int{1}, nil); len(o) != 1 || o[0].Hit != nil {
		t.Fatalf("neutral = %+v", o)
	}
}

func TestEvaluateTimingSignalShortSide(t *testing.T) {
	in := trackInput{cal: trackCal, bench: benchSeries(100, 100, 104, 98, 95, 96, 97)}
	rec := store.SignalRecord{Kind: store.SignalTiming, EmittedAt: shAt("2026-11-05", "18:00"), Payload: json.RawMessage(`{"side":-1}`)}
	spec, _ := specOf(rec)
	got := evaluateSignal(rec, spec, in, []int{2}, nil)
	if len(got) != 1 {
		t.Fatalf("outcomes = %+v", got)
	}
	o := got[0]
	// 入场 104（11-06），2 日后 95（11-10）：顶部信号看跌，命中
	if !near(o.Ret, -(95.0/104-1)) || o.Excess != nil || o.Hit == nil || !*o.Hit || o.MaxDD != 0 {
		t.Fatalf("outcome = %+v", o)
	}
}

func TestEvaluateStockSuspensionDelistAndPending(t *testing.T) {
	bench := benchSeries(100, 100, 100, 100, 100, 110, 110)
	stock := trackSeries{dates: []string{"2026-11-04", "2026-11-05", "2026-11-13"}, px: []float64{10, 10, 12}} // 11-06 起停牌，11-13 复牌
	in := trackInput{cal: trackCal, bench: bench, stocks: map[string]trackSeries{"600001": stock}}
	rec := store.SignalRecord{Kind: store.SignalAlert, Subject: "600001", EmittedAt: shAt("2026-11-05", "10:00")}
	spec, ok := specOf(rec)
	if !ok || spec.directional {
		t.Fatalf("alert spec = %+v", spec)
	}
	got := evaluateSignal(rec, spec, in, []int{1, 4}, nil)
	if len(got) != 2 {
		t.Fatalf("outcomes = %+v", got)
	}
	// 1 日：停牌中，价格沿用 10，收益 0；4 日（11-12）仍停牌、沪深300 +10%
	if got[0].Ret != 0 || got[0].Hit != nil || got[1].Ret != 0 || got[1].Excess == nil || !near(*got[1].Excess, -0.1) {
		t.Fatalf("suspended = %+v / %+v", got[0], got[1])
	}
	// 期末日个股行情还没同步：未到期
	in.stocks["600001"] = trackSeries{dates: []string{"2026-11-04", "2026-11-05"}, px: []float64{10, 10}}
	if o := evaluateSignal(rec, spec, in, []int{4}, nil); len(o) != 0 {
		t.Fatalf("pending evaluated: %+v", o)
	}
	// 退市：按最后价格结算，不剔除
	in.delisted = map[string]bool{"600001": true}
	if o := evaluateSignal(rec, spec, in, []int{4}, nil); len(o) != 1 || o[0].Ret != 0 {
		t.Fatalf("delisted = %+v", o)
	}
}

func TestEvaluateScreenerBasketAndUnusualDirection(t *testing.T) {
	bench := benchSeries(100, 100, 100, 100, 101, 102, 103)
	in := trackInput{cal: trackCal, bench: bench, totalReturn: map[string]float64{trackCal[1]: 100, trackCal[3]: 102}, stocks: map[string]trackSeries{
		"600001": {dates: trackCal, px: []float64{10, 10, 9, 11, 11, 11, 11}},
		"600002": {dates: trackCal, px: []float64{20, 20, 20, 22, 22, 22, 22}},
	}}
	rec := store.SignalRecord{Kind: store.SignalScreener, Subject: "garp", EmittedAt: shAt("2026-11-04", "17:00"),
		Payload: json.RawMessage(`{"codes":["600001","600002","999999","BTC"]}`)}
	spec, _ := specOf(rec)
	if len(spec.codes) != 3 {
		t.Fatalf("codes = %v", spec.codes)
	}
	got := evaluateSignal(rec, spec, in, []int{2}, nil)
	if len(got) != 1 {
		t.Fatalf("outcomes = %+v", got)
	}
	o := got[0]
	// 入场 11-05：等权篮子 11-06 为 (0.9+1)/2=0.95，11-09 为 (1.1+1.1)/2=1.1；999999 没有本地行情不计入
	if !near(o.Ret, 0.1) || !near(*o.Excess, 0.08) || !*o.Hit || !near(o.MaxDD, -0.05) {
		t.Fatalf("basket = %+v", o)
	}
	delete(in.totalReturn, trackCal[3])
	missing := evaluateSignal(rec, spec, in, []int{2}, nil)
	if len(missing) != 1 || !missing[0].MissingTotalReturn || missing[0].Excess != nil {
		t.Fatalf("缺全收益不应回落到价格指数 %+v", missing)
	}
	// 偏空异动：股价上涨即未命中，超额按方向折算
	un := store.SignalRecord{Kind: store.SignalUnusual, Subject: "600002", EmittedAt: shAt("2026-11-05", "10:00"), Payload: json.RawMessage(`{"dir":-1}`)}
	us, _ := specOf(un)
	got = evaluateSignal(un, us, in, []int{2}, nil)
	if len(got) != 1 || !near(got[0].Ret, -0.1) || *got[0].Hit || !near(*got[0].Excess, -0.1) || !near(got[0].MaxDD, -0.1) {
		t.Fatalf("unusual = %+v", got)
	}
}

func openTrackStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "track.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func TestRecordScoreSignalsOnlyLatestDayAndIdempotent(t *testing.T) {
	st := openTrackStore(t)
	ctx := t.Context()
	p := engine.DefaultParams()
	days := []engine.Day{{Date: "2026-11-11", Tier: engine.TierCheap, TS: 30, Close: 3900}, {Date: "2026-11-12", Tier: engine.TierCheap, TS: 31, Close: 3950}}
	events := []engine.Event{{Date: "2026-11-11", Type: engine.EvBuyDip}, {Date: "2026-11-12", Type: engine.EvSellPeak, Close: 3950}, {Date: "2026-11-12", Type: engine.EvTierChange}}
	now := shAt("2026-11-12", "17:40")
	// 仓位 1 条 + 近几个交易日的择时事件 2 条（估值档切换不记）
	if n := RecordScoreSignals(ctx, st, "CN", p, days, events, now); n != 3 {
		t.Fatalf("recorded = %d", n)
	}
	if n := RecordScoreSignals(ctx, st, "CN", p, days, events, now.Add(time.Hour)); n != 0 { // 重复打分
		t.Fatalf("duplicate recorded = %d", n)
	}
	pos, err := st.RecentSignals(ctx, store.SignalPosition, "CN", 5)
	if err != nil || len(pos) != 1 || pos[0].TradeDate != "2026-11-12" || pos[0].ParamsVersion != p.Version() {
		t.Fatalf("position = %+v err=%v", pos, err)
	}
	var payload struct{ Weight, Base, Overlay float64 }
	_ = json.Unmarshal(pos[0].Payload, &payload)
	if !near(payload.Base, p.Position.BaseCheap) || !near(payload.Overlay, -p.Position.Step) || !near(payload.Weight, p.Position.BaseCheap-p.Position.Step) {
		t.Fatalf("payload = %+v", payload)
	}
	timing, _ := st.RecentSignals(ctx, store.SignalTiming, "CN", 5)
	if len(timing) != 2 || !json.Valid(timing[0].Payload) || timing[1].TradeDate != "2026-11-11" {
		t.Fatalf("timing = %+v", timing)
	}
	// 同一天重算后仓位变了（例如补齐数据后顶部信号消失）：追加修正并引用旧记录，统计只算最新一条
	if n := RecordScoreSignals(ctx, st, "CN", p, days, events[:1], now.Add(2*time.Hour)); n != 1 {
		t.Fatalf("correction recorded = %d", n)
	}
	pos, _ = st.RecentSignals(ctx, store.SignalPosition, "CN", 5)
	if len(pos) != 1 || pos[0].Supersedes == 0 {
		t.Fatalf("after correction = %+v", pos)
	}
	_ = json.Unmarshal(pos[0].Payload, &payload)
	if !near(payload.Weight, min(1, p.Position.BaseCheap+p.Position.Step)) {
		t.Fatalf("corrected weight = %v", payload.Weight)
	}
	// 打分结果停在更早的交易日（例如同步失败后补算）：不补记为上线信号
	st2 := openTrackStore(t)
	if n := RecordScoreSignals(ctx, st2, "CN", p, days[:1], events[:1], now); n != 0 {
		t.Fatalf("stale day recorded = %d", n)
	}
	// 估值档未知：不记仓位
	unknown := []engine.Day{{Date: "2026-11-12"}}
	if n := RecordScoreSignals(ctx, st2, "CN", p, unknown, nil, now); n != 0 {
		t.Fatalf("unknown tier recorded = %d", n)
	}
}

func TestEvaluateTrackRecordEndToEnd(t *testing.T) {
	st := openTrackStore(t)
	ctx := context.Background()
	fetched := shAt("2026-11-20", "18:00")
	var pts []ds.Point
	var bars []ds.StockBar
	for i, d := range trackCal {
		pts = append(pts, ds.Point{Date: d, Value: 100 + float64(i)})
		bars = append(bars, ds.StockBar{Date: d, Close: 10 + float64(i), Mult: 1})
	}
	if _, err := st.UpsertPoints(ctx, ds.CNHS300Close, "tencent", pts, fetched); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveStockBars(ctx, "fixture", map[string][]ds.StockBar{"600519": bars}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		raw, _ := json.Marshal(map[string]any{"message": "test"})
		if _, _, err := st.AppendSignal(ctx, store.SignalRecord{Kind: store.SignalAlert, Subject: "600519", EmittedAt: shAt(trackCal[i], "10:00"),
			TradeDate: trackCal[i], DedupKey: "alert:" + trackCal[i], Payload: raw}); err != nil {
			t.Fatal(err)
		}
	}
	n, err := EvaluateTrackRecord(ctx, st, nil, fetched)
	if err != nil {
		t.Fatal(err)
	}
	// 7 个交易日：1 日期限 3 条、5 日期限 2 条（11-04、11-05 入场），20/60 日未到期
	if n != 5 {
		t.Fatalf("evaluated = %d", n)
	}
	if n, err := EvaluateTrackRecord(ctx, st, nil, fetched); err != nil || n != 0 {
		t.Fatalf("second run = %d, %v", n, err)
	}
	live, sufficient, err := LiveTrackRecord(ctx, st, store.SignalAlert, "600519", "", 1)
	if err != nil || sufficient || live.Count != 3 || live.N != 3 || live.AvgRet != nil || live.Since != "2026-11-04" {
		t.Fatalf("live = %+v sufficient=%v err=%v", live, sufficient, err)
	}
}

func TestSignalHooksFilterAndDedup(t *testing.T) {
	st := openTrackStore(t)
	ctx := t.Context()
	now := shAt("2026-11-12", "10:15")
	news := []ds.NewsItem{
		{ID: "n1", ClusterID: "c1", Importance: 2, Codes: []string{"600519", "000858"}},
		{ID: "n2", ClusterID: "c1", Importance: 3, Codes: []string{"600519"}}, // 同簇、重要度上升：不重复记
		{ID: "n3", ClusterID: "c2", Importance: 1, Codes: []string{"600000"}}, // 重要度不足
		{ID: "n4", ClusterID: "c3", Importance: 3},                            // 没有关联证券
	}
	RecordNewsSignals(ctx, st, news, now)
	got, _ := st.RecentSignals(ctx, store.SignalNews, "", 10)
	if len(got) != 2 {
		t.Fatalf("news signals = %+v", got)
	}
	RecordAlertSignal(ctx, st, store.PriceAlertLog{ID: 1, Kind: "crypto", Code: "BTCUSDT"}, now)
	RecordAlertSignal(ctx, st, store.PriceAlertLog{ID: 2, Kind: store.SecStock, Code: "600519", Metric: "price", Value: 1500}, now)
	RecordAlertSignal(ctx, st, store.PriceAlertLog{ID: 2, Kind: store.SecStock, Code: "600519", Metric: "price", Value: 1500}, now)
	RecordCompositeAlertSignal(ctx, st, store.CompositeAlert{Name: "组合", Conditions: []store.AlertCondition{
		{Kind: store.SecStock, Code: "600519"}, {Kind: store.SecStock, Code: "600519"}, {Kind: "perp", Code: "BTC"},
	}}, store.PriceAlertLog{ID: 3, AlertID: -1}, now)
	alerts, _ := st.RecentSignals(ctx, store.SignalAlert, "", 10)
	if len(alerts) != 2 || alerts[0].Subject != "600519" || alerts[0].TradeDate != "2026-11-12" {
		t.Fatalf("alert signals = %+v", alerts)
	}

	calls := 0
	rec := NewUnusualSignalRecorder(st, func(context.Context) map[string]bool { calls++; return map[string]bool{"600519": true} })
	rec.now = func() time.Time { return now }
	items := []UnusualItem{
		{Unusual: tdxUnusual("600519", "10:01:05", 0x10), Text: "大买单", Dir: 1},
		{Unusual: tdxUnusual("600519", "10:01:40", 0x10), Text: "大买单", Dir: 1}, // 同分钟同类型
		{Unusual: tdxUnusual("600000", "10:02:00", 0x10), Dir: 1},              // 不是自选
	}
	rec.Record(ctx, "2026-11-12", items)
	rec.Record(ctx, "2026-11-12", items) // 下一轮采集再次看到同样的条目
	unusual, _ := st.RecentSignals(ctx, store.SignalUnusual, "", 10)
	if len(unusual) != 1 || calls != 1 || !unusual[0].EmittedAt.Equal(shAt("2026-11-12", "10:01").Add(5*time.Second)) {
		t.Fatalf("unusual = %+v calls=%d", unusual, calls)
	}
}

func tdxUnusual(code, clock string, typ uint8) tdx.Unusual {
	return tdx.Unusual{Code: code, Time: clock, Type: typ, Market: tdx.MarketSH}
}

func TestPresetBacktestSpecsValidateAndFreshness(t *testing.T) {
	for _, p := range screen.Presets {
		spec, ok := PresetBacktestSpec(p, "2023-12-01", "2026-12-01")
		if p.Factor == "" {
			if ok {
				t.Fatalf("%s should not be backtested", p.ID)
			}
			continue
		}
		if !ok {
			t.Fatalf("%s spec missing", p.ID)
		}
		if err := spec.Validate(); err != nil {
			t.Fatalf("%s spec invalid: %v", p.ID, err)
		}
	}
	now := shAt("2026-12-10", "18:00")
	recent := now.Add(-24 * time.Hour).UTC().Format(time.RFC3339)
	stale := now.Add(-8 * 24 * time.Hour).UTC().Format(time.RFC3339)
	cases := []struct {
		name   string
		cached *PresetBacktest
		want   bool
	}{
		{"never computed", nil, false},
		{"previous valuation version", &PresetBacktest{From: "2023-12-01", To: "2026-12-09", ComputedAt: recent, Picked: 30, Eligible: 30, Universe: 5000, Version: 6}, false},
		{"fresh success", &PresetBacktest{From: "2023-12-01", To: "2026-12-09", ComputedAt: recent, Picked: 30, Eligible: 30, Universe: 5000, Version: PresetBacktestVersion}, true},
		{"success but data moved on", &PresetBacktest{From: "2023-12-01", To: "2026-11-20", ComputedAt: recent, Universe: 5000, Version: PresetBacktestVersion}, false},
		{"recent failure waits a week", &PresetBacktest{ComputedAt: recent, Warnings: []string{"超时"}, Universe: 5000, Version: PresetBacktestVersion}, true},
		{"old failure retries", &PresetBacktest{ComputedAt: stale, Universe: 5000, Version: PresetBacktestVersion}, false},
		{"bad timestamp", &PresetBacktest{From: "x", To: "2026-12-09", ComputedAt: "bad", Universe: 5000, Version: PresetBacktestVersion}, false},
		{"old summary format recomputes", &PresetBacktest{From: "2023-12-01", To: "2026-12-09", ComputedAt: recent}, false},
		{"computed during backfill recomputes", &PresetBacktest{From: "2023-12-01", To: "2026-12-09", ComputedAt: recent, Universe: 1500, Version: PresetBacktestVersion}, false},
		{"failure during backfill recomputes", &PresetBacktest{ComputedAt: recent, Universe: 1500, Version: PresetBacktestVersion}, false},
		{"small growth keeps cache", &PresetBacktest{From: "2023-12-01", To: "2026-12-09", ComputedAt: recent, Picked: 30, Eligible: 30, Universe: 4700, Version: PresetBacktestVersion}, true},
		{"empty picks retry after a day", &PresetBacktest{From: "2023-12-01", To: "2026-12-09", ComputedAt: recent, Universe: 5000, Version: PresetBacktestVersion}, false},
		{"few eligible periods retry after a day", &PresetBacktest{From: "2023-12-01", To: "2026-12-09", ComputedAt: recent, Picked: 37, Eligible: backtest.MFMinPeriods - 1, Rebalances: 37, Universe: 5000, Version: PresetBacktestVersion}, false},
		{"v2 cache from the backfill recomputes at once", &PresetBacktest{From: "2023-12-01", To: "2026-12-09", ComputedAt: now.Add(-2 * time.Hour).UTC().Format(time.RFC3339), Rebalances: 37, Universe: 5000, Version: 2}, false},
		{"empty picks keep within a day", &PresetBacktest{From: "2023-12-01", To: "2026-12-09", ComputedAt: now.Add(-2 * time.Hour).UTC().Format(time.RFC3339), Universe: 5000, Version: PresetBacktestVersion}, true},
	}
	for _, c := range cases {
		if got := presetBacktestFresh(c.cached, "2026-12-10", 5000, now); got != c.want {
			t.Errorf("%s: fresh = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestPresetBacktestEndsBeforeTarget(t *testing.T) {
	ctx, st := t.Context(), openTrackStore(t)
	now := shAt("2025-01-02", "18:00")
	p, _ := screen.FindPreset("big-value")
	spec, _ := PresetBacktestSpec(p, "2022-01-02", "2025-01-02")
	v, err := st.ScreenerBacktestVersion(ctx)
	if err != nil {
		t.Fatal(err)
	}
	b := PresetBacktest{Preset: p.ID, Spec: &spec, From: spec.From, To: "2024-12-31", Days: 750,
		Picked: 37, Eligible: 37, Universe: 5000, Version: PresetBacktestVersion, DataVersion: v, ComputedAt: now.Format(time.RFC3339)}
	if presetBacktestFresh(&b, spec.To, 5000, now) {
		t.Fatal("行情版本没变也要重算提前结束的回测")
	}
	cached, err := b.checked(ctx, st, v, nil)
	if ok, _ := cached.Usable(); err != nil || ok {
		t.Fatalf("提前结束的回测当成了最新结果 %v", err)
	}
	if last, updating := cached.ForDisplay(); !updating || last.To != "2024-12-31" {
		t.Fatalf("应以实际末日显示上次结果 %+v", last)
	}
}

// 回测从头到尾一只股票都没选出（全市场日线回填期间常见）时，不能当成“年化 0%、跑输沪深300”展示。
func TestPresetBacktestUsable(t *testing.T) {
	p, _ := screen.FindPreset("big-value")
	spec, _ := PresetBacktestSpec(p, "2023-12-01", "2026-12-09")
	old := spec
	old.ExcludeST = true
	cases := []struct {
		name   string
		b      *PresetBacktest
		ok     bool
		reason string
	}{
		{"missing", nil, false, "回测在后台计算中"},
		{"old calendar", &PresetBacktest{Version: 3, From: "2023-12-19", To: "2026-12-18", Picked: 37, Eligible: 37}, false, "规则更新，正在重算"},
		{"old version", &PresetBacktest{From: "2023-12-01", Picked: 30}, false, "规则更新，正在重算"},
		{"failed", &PresetBacktest{Version: PresetBacktestVersion, Warnings: []string{"超时"}}, false, "回测没有算出结果：超时"},
		{"never picked", &PresetBacktest{From: "2023-12-01", To: "2026-12-09", Rebalances: 36, Version: PresetBacktestVersion}, false, "一只股票也没选出"},
		// 每期都选出了股票，但候选不够持股数的 2 倍：排序没有意义，与多因子回测页同一规则判为样本不足
		{"too few eligible periods", &PresetBacktest{From: "2023-12-01", To: "2026-12-09", Rebalances: 37, Picked: 37, Eligible: 5, Version: PresetBacktestVersion}, false, "只有 5 期调仓的候选股达到 20 只"},
		{"too few days", &PresetBacktest{Days: 249, Preset: p.ID, Spec: &spec, From: spec.From, To: spec.To, Picked: 36, Eligible: 36, Version: PresetBacktestVersion}, false, "只有 249 个交易日"},
		{"extra ST filter", &PresetBacktest{Days: 250, Preset: p.ID, Spec: &old, From: "2023-12-01", To: "2026-12-09", Picked: 36, Eligible: 36, Version: PresetBacktestVersion}, false, "口径不同"},
		{"just enough", &PresetBacktest{Days: 250, Preset: p.ID, Spec: &spec, From: "2023-12-01", To: "2026-12-09", Rebalances: 37, Picked: 37, Eligible: backtest.MFMinPeriods, Version: PresetBacktestVersion}, true, ""},
		{"ok", &PresetBacktest{Days: 260, Preset: p.ID, Spec: &spec, From: "2023-12-01", To: "2026-12-09", Rebalances: 36, Picked: 36, Eligible: 36, Version: PresetBacktestVersion}, true, ""},
	}
	for _, c := range cases {
		ok, reason := c.b.Usable()
		if ok != c.ok || !strings.Contains(reason, c.reason) {
			t.Errorf("%s: usable = %v %q", c.name, ok, reason)
		}
	}
	if n := pickedPeriods([]backtest.MFRebalance{{Picks: []backtest.MFPick{{}}}, {}, {Picks: []backtest.MFPick{{}, {}}}}); n != 2 {
		t.Fatalf("pickedPeriods = %d, want 2", n)
	}
}

func TestEvaluateTrackRecordSkipsDeadHead(t *testing.T) {
	st := openTrackStore(t)
	ctx := context.Background()
	fetched := shAt("2026-11-20", "18:00")
	var pts []ds.Point
	for i, d := range trackCal {
		pts = append(pts, ds.Point{Date: d, Value: 100 + float64(i)})
	}
	if _, err := st.UpsertPoints(ctx, ds.CNHS300Close, "tencent", pts, fetched); err != nil {
		t.Fatal(err)
	}
	defer func(n int) { trackEvalBatch = n }(trackEvalBatch)
	trackEvalBatch = 5
	// 头部超过一页的、永远评估不了的资讯信号（本地没有该代码的日线），后面跟一条仓位信号
	for i := 0; i < 8; i++ {
		if _, _, err := st.AppendSignal(ctx, store.SignalRecord{Kind: store.SignalNews, Subject: "600999", EmittedAt: shAt("2026-11-04", "10:00"),
			TradeDate: "2026-11-04", DedupKey: "dead:" + strconv.Itoa(i)}); err != nil {
			t.Fatal(err)
		}
	}
	raw, _ := json.Marshal(map[string]any{"weight": 0.6})
	if _, _, err := st.AppendSignal(ctx, store.SignalRecord{Kind: store.SignalPosition, Subject: "CN", EmittedAt: shAt("2026-11-04", "17:00"),
		TradeDate: "2026-11-04", DedupKey: "pos", Payload: raw}); err != nil {
		t.Fatal(err)
	}
	n, err := EvaluateTrackRecord(ctx, st, nil, fetched)
	if err != nil || n != 2 { // 仓位信号的 1 日、5 日期限
		t.Fatalf("evaluated = %d err=%v", n, err)
	}
}

// v6-W3（方案 7.1）：择时信号上线只算正式底部 / 顶部信号；进入观察区、观察级底部信号另计 observed，不改 signal_log。
func TestLiveTrackRecordTimingCountsFormalSignalsOnly(t *testing.T) {
	st := openTrackStore(t)
	ctx := context.Background()
	for i, ev := range []struct {
		typ     string
		observe bool
	}{{engine.EvArmedBottom, false}, {engine.EvBuyDip, true}, {engine.EvBuyDip, false}} {
		payload, _ := json.Marshal(map[string]any{"type": ev.typ, "side": 1, "observe": ev.observe})
		date := []string{"2026-12-01", "2026-12-02", "2026-12-03"}[i]
		if _, _, err := st.AppendSignal(ctx, store.SignalRecord{Kind: store.SignalTiming, Subject: "CN", EmittedAt: shAt(date, "17:00"), TradeDate: date,
			ParamsVersion: "v1", DedupKey: "timing:" + strconv.Itoa(i), Payload: payload}); err != nil {
			t.Fatal(err)
		}
	}
	live, sufficient, err := LiveTrackRecord(ctx, st, store.SignalTiming, "CN", "v1", 20)
	if err != nil || sufficient {
		t.Fatalf("live = %+v sufficient=%v err=%v", live, sufficient, err)
	}
	if live.Count != 1 || live.Observed != 2 || live.Since != "2026-12-03" || !live.FirstEmitted.Equal(shAt("2026-12-03", "17:00")) || TrackLiveVerdict(live) != TrackLiveCollecting {
		t.Fatalf("timing live = %+v", live)
	}
	// 别的参数版本不计；其他类别不过滤 payload
	if other, _, _ := LiveTrackRecord(ctx, st, store.SignalTiming, "CN", "v2", 20); other.Count != 0 || other.Observed != 0 {
		t.Fatalf("other version = %+v", other)
	}
}

// v6-W3（方案 7.1）：30 条已到期记录才给上线结论；按平均超额的正负给跑赢 / 跑输，没有超额的信号按平均收益。
func TestLiveTrackRecordVerdictAfterThirtyMatured(t *testing.T) {
	st := openTrackStore(t)
	ctx := context.Background()
	var outcomes []store.SignalOutcome
	for i := 0; i < TrackMinSamples; i++ {
		id, _, err := st.AppendSignal(ctx, store.SignalRecord{Kind: store.SignalNews, Subject: "600519", EmittedAt: shAt("2026-10-09", "10:00"),
			TradeDate: "2026-10-09", DedupKey: "news:" + strconv.Itoa(i)})
		if err != nil {
			t.Fatal(err)
		}
		excess := -0.01
		if i%3 == 0 {
			excess = 0.005
		}
		hit := excess > 0
		outcomes = append(outcomes, store.SignalOutcome{SignalID: id, Horizon: 20, EntryDate: "2026-10-09", ExitDate: "2026-11-06", Ret: excess, Excess: &excess, Hit: &hit, MaxDD: -0.02})
	}
	live, sufficient, err := LiveTrackRecord(ctx, st, store.SignalNews, "", "", 20)
	if err != nil || sufficient || live.Count != TrackMinSamples || live.N != 0 || TrackLiveVerdict(live) != TrackLiveCollecting {
		t.Fatalf("before evaluation: %+v %v %v", live, sufficient, err)
	}
	if err := st.SaveSignalOutcomes(ctx, outcomes[:TrackMinSamples-1], time.Now()); err != nil {
		t.Fatal(err)
	}
	if live, sufficient, _ := LiveTrackRecord(ctx, st, store.SignalNews, "", "", 20); sufficient || live.N != 29 || live.AvgExcess != nil ||
		TrackLiveVerdict(live) != TrackLiveCollecting {
		t.Fatalf("29 matured: %+v", live)
	}
	if err := st.SaveSignalOutcomes(ctx, outcomes, time.Now()); err != nil {
		t.Fatal(err)
	}
	live, sufficient, err = LiveTrackRecord(ctx, st, store.SignalNews, "", "", 20)
	if err != nil || !sufficient || live.N != 30 || live.AvgExcess == nil || live.HitRate == nil {
		t.Fatalf("30 matured: %+v %v %v", live, sufficient, err)
	}
	// 10 条 +0.5%、20 条 −1%：平均 −0.5%，命中 1/3
	if !near(*live.AvgExcess, -0.005) || !near(*live.HitRate, 1.0/3) || TrackLiveVerdict(live) != TrackLiveLose {
		t.Fatalf("verdict: %+v %s", live, TrackLiveVerdict(live))
	}
	// 没有超额（择时只有方向化收益）时不拿收益冒充超额：结论 unknown
	up := 0.003
	if v := TrackLiveVerdict(TrackLive{N: 30, AvgRet: &up}); v != TrackLiveUnknown {
		t.Fatalf("return-only verdict = %s", v)
	}
}

// v6-W3（评审第 3 条）：首批到期日和评估侧同一条入场规则——交易日 15:00 前发出的当日入场，15:00 及以后或非交易日的下一交易日入场，
// 再往后数 horizon 个交易日（库里没有的日子按工作日与内置休市日估算）。
func TestTrackCalendarFirstDue(t *testing.T) {
	st := openTrackStore(t)
	cal := NewTrackCalendar(st)
	ctx := context.Background()
	cases := []struct {
		emitted time.Time
		horizon int
		want    string
	}{
		{shAt("2026-12-10", "17:00"), 5, "2026-12-18"},  // 周四收盘后 → 周五入场 → 下周五
		{shAt("2026-12-10", "10:00"), 5, "2026-12-17"},  // 周四盘中 → 当日入场 → 下周四
		{shAt("2026-12-10", "17:00"), 20, "2027-01-11"}, // 跨元旦（2027-01-01 休市）
		{shAt("2026-12-31", "17:00"), 1, "2027-01-05"},  // 元旦和周末都跳过：01-04 入场，01-05 到期
		{shAt("2026-12-12", "10:00"), 1, "2026-12-15"},  // 周六发出 → 周一入场 → 周二
		{time.Time{}, 20, ""},
	}
	for _, c := range cases {
		if got, err := cal.FirstDue(ctx, c.emitted, c.horizon); err != nil || got != c.want {
			t.Errorf("FirstDue(%s, %d) = %q, %v; want %q", c.emitted, c.horizon, got, err, c.want)
		}
	}
	// 和评估侧 entryIndex 一致：入场日之后第 horizon 个交易日
	calDays := []string{"2026-12-10", "2026-12-11", "2026-12-14", "2026-12-15", "2026-12-16", "2026-12-17", "2026-12-18"}
	if e := entryIndex(calDays, shAt("2026-12-10", "17:00")); calDays[e+5] != "2026-12-18" {
		t.Fatalf("entryIndex disagrees: %s", calDays[e+5])
	}
}

// v6-W3（评审第 1 条）：满 30 个到期的择时样本——上线一段只有方向化收益，减去和回测同一个随机买入基线后才给跑赢 / 跑输。
func TestLiveTrackRecordTimingThirtyMaturedAgainstBase(t *testing.T) {
	st := openTrackStore(t)
	ctx := context.Background()
	var outcomes []store.SignalOutcome
	for i := 0; i < TrackMinSamples; i++ {
		payload, _ := json.Marshal(map[string]any{"type": engine.EvBuyDip, "side": 1, "observe": false})
		id, _, err := st.AppendSignal(ctx, store.SignalRecord{Kind: store.SignalTiming, Subject: "CN", EmittedAt: shAt("2026-10-09", "17:00"),
			TradeDate: "2026-10-09", ParamsVersion: "v1", DedupKey: "timing:" + strconv.Itoa(i), Payload: payload})
		if err != nil {
			t.Fatal(err)
		}
		hit := true
		outcomes = append(outcomes, store.SignalOutcome{SignalID: id, Horizon: 20, EntryDate: "2026-10-12", ExitDate: "2026-11-09", Ret: 0.012, Hit: &hit, MaxDD: -0.01})
	}
	if err := st.SaveSignalOutcomes(ctx, outcomes, time.Now()); err != nil {
		t.Fatal(err)
	}
	live, sufficient, err := LiveTrackRecord(ctx, st, store.SignalTiming, "CN", "v1", 20)
	if err != nil || !sufficient || live.N != 30 || live.AvgRet == nil || !near(*live.AvgRet, 0.012) || live.AvgExcess != nil {
		t.Fatalf("timing live = %+v %v %v", live, sufficient, err)
	}
	// 方向化收益为正，但没有基线时不能说“跑赢”
	if v := TrackLiveVerdict(live); v != TrackLiveUnknown {
		t.Fatalf("without base = %s", v)
	}
	if got := TrackLiveAgainst(live, nil); got.AvgExcess != nil {
		t.Fatalf("nil base must not invent excess: %+v", got)
	}
	// 随机买入平均 +1.5%：方向化 +1.2% 其实跑输 0.3 个百分点
	base := 0.015
	lag := TrackLiveAgainst(live, &base)
	if lag.AvgExcess == nil || !near(*lag.AvgExcess, -0.003) || TrackLiveVerdict(lag) != TrackLiveLose {
		t.Fatalf("against +1.5%% = %+v %s", lag, TrackLiveVerdict(lag))
	}
	low := 0.004
	if win := TrackLiveAgainst(live, &low); win.AvgExcess == nil || !near(*win.AvgExcess, 0.008) || TrackLiveVerdict(win) != TrackLiveWin {
		t.Fatalf("against +0.4%% = %+v", win)
	}
	// 已有超额的信号不被改写
	ex := 0.02
	if got := TrackLiveAgainst(TrackLive{N: 30, AvgRet: &ex, AvgExcess: &ex}, &base); *got.AvgExcess != ex {
		t.Fatalf("excess rewritten: %v", *got.AvgExcess)
	}
}

// 一轮没算完：有进展就照常下一轮接着算，原地不动才拉长间隔，恢复进展后回到正常节奏。
func TestPresetBacktestBackoff(t *testing.T) {
	now := shAt("2026-12-10", "02:00")
	tr := &TrackRecorder{}
	for i, step := range []struct {
		done int
		wait time.Duration
	}{{5, 0}, {20, 0}, {20, 30 * time.Minute}, {20, time.Hour}, {0, 2 * time.Hour}, {8, 0}, {8, 30 * time.Minute}} {
		tr.backoff("garp", step.done, now)
		want := time.Time{}
		if step.wait > 0 {
			want = now.Add(step.wait)
		}
		if !tr.retryAt.Equal(want) {
			t.Errorf("第 %d 轮算到 %d 期：下次 %v，应为 %v", i, step.done, tr.retryAt, want)
		}
	}
	for range 20 {
		tr.backoff("garp", 0, now)
	}
	if d := tr.retryAt.Sub(now); d != 24*time.Hour {
		t.Errorf("间隔上限 = %v", d)
	}
}

func TestStrategyOutcomeUsesWeightsAndFullBenchmark(t *testing.T) {
	in := trackInput{cal: trackCal[:3], bench: benchSeries(100, 98, 90), totalReturn: map[string]float64{trackCal[0]: 100, trackCal[2]: 91}, stocks: map[string]trackSeries{
		"510300": benchSeries(100, 90, 110), "510500": benchSeries(100, 100, 80), "159915": benchSeries(100, 101, 100),
	}}
	for _, tt := range []struct {
		payload         string
		ret, excess, dd float64
		estimated       bool
	}{
		{`{"kind":"rotation","weight":1,"codes":["510300","510500"],"targets":[{"code":"510500","weight":0.2},{"code":"510300","weight":0.8}],"pool":["159915"]}`, .04, .04, -.08, false},
		{`{"kind":"rotation","weight":0,"codes":["600000"],"targets":[],"pool":["510500"]}`, 0, .20, 0, false},
		{`{"kind":"multifactor","weight":0.5,"codes":["510300","510500"],"targets":[{"code":"510300","weight":0.4},{"code":"510500","weight":0.1}]}`, .02, .11, -.04, false},
		{`{"kind":"multifactor","weight":1,"codes":["510300","510500"]}`, -.05, .04, -.05, true},
		{`{"kind":"multifactor","weight":0,"codes":["510300"]}`, 0, .09, 0, false},
	} {
		spec, ok := specOf(store.SignalRecord{Kind: store.SignalStrategy, Payload: json.RawMessage(tt.payload)})
		if !ok {
			t.Fatalf("invalid %s", tt.payload)
		}
		o, ok := evaluateHorizon(spec, in, 0, 2)
		if !ok || o.EqualEstimate != tt.estimated || !near(o.Ret, tt.ret) || o.Excess == nil || !near(*o.Excess, tt.excess) || o.Hit == nil || !*o.Hit || !near(o.MaxDD, tt.dd) {
			t.Errorf("%s => %+v", tt.payload, o)
		}
	}
}

func TestStrategyLiveThresholdAndCorrection(t *testing.T) {
	st, ctx, now := openTrackStore(t), t.Context(), time.Now()
	const key = "cs:1"
	add := func(i int, supersedes int64, excess *float64) int64 {
		t.Helper()
		id, _, err := st.AppendSignal(ctx, store.SignalRecord{Kind: store.SignalStrategy, Subject: key, ParamsVersion: "v1",
			EmittedAt: now, TradeDate: "2026-10-09", DedupKey: strconv.Itoa(i), Supersedes: supersedes})
		if err != nil {
			t.Fatal(err)
		}
		hit := true
		if err := st.SaveSignalOutcomes(ctx, []store.SignalOutcome{{SignalID: id, Horizon: 20, Excess: excess, Hit: &hit}}, now); err != nil {
			t.Fatal(err)
		}
		return id
	}
	check := func(n int, verdict string) {
		t.Helper()
		live, err := LiveStrategyRecord(ctx, st, nil, key, "v1", true, 20)
		if err != nil || live.Matured != n || live.HitN != n || live.Hits != n || live.HitRate == nil || *live.HitRate != 1 || live.Verdict != verdict ||
			(live.AvgExcess != nil) != (verdict == TrackLiveWin) {
			t.Fatalf("want %s: %+v %v", verdict, live, err)
		}
	}
	up, zero := .01, 0.
	add(0, 0, nil)
	for i := 1; i < 30; i++ {
		add(i, 0, &up)
	}
	check(30, TrackLiveCollecting)
	last := add(30, 0, &zero)
	check(31, TrackLiveWin)
	add(31, last, nil)
	check(31, TrackLiveCollecting)
}

func TestUnusualSignalSeenOnlyAfterWrite(t *testing.T) {
	st := openTrackStore(t)
	ctx := t.Context()
	const day = "2026-11-12"
	newRecorder := func() *UnusualSignalRecorder {
		return NewUnusualSignalRecorder(st, func(context.Context) map[string]bool { return map[string]bool{"600519": true} })
	}
	items := []UnusualItem{{Unusual: tdxUnusual("600519", "10:01:05", 0x10), Text: "大买单", Dir: 1}}
	rec := newRecorder()
	expired, cancel := context.WithDeadline(ctx, time.Now().Add(-time.Second))
	defer cancel()
	rec.Record(expired, day, items)
	if len(rec.seen) != 0 {
		t.Error("超时没有写入，不应记为已处理")
	}

	path, _ := st.Paths()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec("CREATE TRIGGER fail_unusual BEFORE INSERT ON signal_log BEGIN SELECT RAISE(ABORT, 'write failed'); END"); err != nil {
		t.Fatal(err)
	}
	rec = newRecorder()
	rec.Record(ctx, day, items)
	if len(rec.seen) != 0 {
		t.Error("写入失败，不应记为已处理")
	}
	if _, err = db.Exec("DROP TRIGGER fail_unusual"); err != nil {
		t.Fatal(err)
	}
	rec.Record(ctx, day, items)
	if rows, err := st.RecentSignals(ctx, store.SignalUnusual, "", 10); err != nil || len(rows) != 1 {
		t.Fatalf("下一轮再次收到同一批异动应正常写入，得到 %d 条 %v", len(rows), err)
	}
	restarted := newRecorder()
	restarted.Record(ctx, day, items)
	if len(restarted.seen) != 1 {
		t.Fatal("重启后数据库已有的记录也应在内存去重")
	}
}

func TestCorrectedTrackOutcomes(t *testing.T) {
	st, ctx := openTrackStore(t), t.Context()
	now := shAt("2024-01-08", "18:00")
	days := []string{"2024-01-02", "2024-01-03", "2024-01-04", "2024-01-05"}
	var pts []ds.Point
	var bars []ds.StockBar
	for i, day := range days {
		pts = append(pts, ds.Point{Date: day, Value: 100})
		bars = append(bars, ds.StockBar{Date: day, Close: 10 + float64(i)/10, Mult: 1})
	}
	if _, err := st.UpsertPoints(ctx, ds.CNHS300Close, "tencent", pts, now); err != nil {
		t.Fatal(err)
	}
	bench := func() {
		if _, err := st.UpsertPoints(ctx, ds.CNHS300TRClose, "csindex", pts, now); err != nil {
			t.Fatal(err)
		}
	}
	bench()
	if err := st.SaveStockBars(ctx, "tencent", map[string][]ds.StockBar{"600000": bars, "600001": bars}); err != nil {
		t.Fatal(err)
	}
	for i, code := range []string{"600000", "600001", "600000"} {
		day := days[i/2*2]
		payload, _ := json.Marshal(map[string][]string{"codes": {code}})
		if _, _, err := st.AppendSignal(ctx, store.SignalRecord{Kind: store.SignalScreener, Subject: code + day, EmittedAt: shAt(day, "10:00"), TradeDate: day, DedupKey: code + day, Payload: payload}); err != nil {
			t.Fatal(err)
		}
	}
	check := func(n int, want float64) {
		t.Helper()
		if got, err := EvaluateTrackRecord(ctx, st, nil, now); err != nil || got != n {
			t.Errorf("应仅重算 %d 条，实际 %d %v", n, got, err)
		}
		stats, err := st.SignalStats(ctx, store.SignalScreener, "600000"+days[0], "", 1)
		if err != nil || stats.Count != 1 || stats.AvgExcess == nil || !near(*stats.AvgExcess, want) {
			t.Errorf("超额应为 %.4f，实际 %+v %v", want, stats, err)
		}
	}
	check(3, .01)
	now = now.AddDate(2, 0, 0) // 超过普通追算期
	todo, _, err := st.PendingMultipliers(ctx)
	if err != nil || len(todo) != 2 {
		t.Fatal(todo, err)
	}
	bars[1].Mult = 1.02
	if n, _, err := st.ApplyMultipliers(ctx, todo[0], bars); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	check(1, .0302)
	pts[1].Value = 105
	bench()
	check(2, -.0198)
	bench()
	check(0, -.0198)
	// 普通日线重放也可能带回修订后的乘数。入场日乘数不影响相对收益。
	bars[0].Mult = 1.1
	if err := st.SaveStockBars(ctx, "tdx", map[string][]ds.StockBar{"600000": bars}); err != nil {
		t.Fatal(err)
	}
	check(0, -.0198)
	bars[1].Mult = 1
	if err := st.SaveStockBars(ctx, "tdx", map[string][]ds.StockBar{"600000": bars}); err != nil {
		t.Fatal(err)
	}
	check(1, -.04)
}

func TestCorrectedTrackClose(t *testing.T) {
	st, ctx := openTrackStore(t), t.Context()
	now := shAt("2026-11-20", "18:00")
	var pts []ds.Point
	var bars []ds.StockBar
	for i, d := range trackCal {
		pts = append(pts, ds.Point{Date: d, Value: 100})
		bars = append(bars, ds.StockBar{Date: d, Close: 10 + float64(i)/10, Mult: 1})
	}
	for _, metric := range []ds.MetricID{ds.CNHS300Close, ds.CNHS300TRClose} {
		if _, err := st.UpsertPoints(ctx, metric, "csindex", pts, now); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := st.AppendSignal(ctx, store.SignalRecord{
		Kind: store.SignalScreener, Subject: "test", EmittedAt: shAt(trackCal[0], "10:00"),
		TradeDate: trackCal[0], DedupKey: "test", Payload: json.RawMessage(`{"codes":["600000"]}`),
	}); err != nil {
		t.Fatal(err)
	}
	check := func(src string, n int, want, dd float64) {
		t.Helper()
		if err := st.SaveStockBars(ctx, src, map[string][]ds.StockBar{"600000": bars}); err != nil {
			t.Fatal(err)
		}
		if got, err := EvaluateTrackRecord(ctx, st, nil, now); err != nil || got != n {
			t.Errorf("应算 %d 条，实际 %d %v", n, got, err)
		}
		one, err := st.SignalStats(ctx, store.SignalScreener, "test", "", 1)
		if err != nil || one.AvgExcess == nil {
			t.Fatal("缺少 1 日超额", err)
		}
		if !near(*one.AvgExcess, want) {
			t.Errorf("1 日超额应为 %.4f，实际 %.4f", want, *one.AvgExcess)
		}
		five, err := st.SignalStats(ctx, store.SignalScreener, "test", "", 5)
		if err != nil || five.MaxDD == nil {
			t.Fatal("缺少 5 日最大回撤", err)
		}
		if !near(*five.MaxDD, dd) {
			t.Errorf("5 日最大回撤应为 %.4f，实际 %.4f", dd, *five.MaxDD)
		}
	}
	check("tencent", 2, .01, 0)
	bars[1].Close = 9.9
	check("tdx", 2, -.01, -.01)
	bars[0].Close = 11
	check("tdx", 2, -.1, -.1)
	bars[3].Close = 8.8
	check("tdx", 1, -.1, -.2)
	bars[6].Close = 8
	check("tdx", 0, -.1, -.2)
}

func TestCorrectedSuspendedEntry(t *testing.T) {
	st, ctx := openTrackStore(t), t.Context()
	now := shAt("2026-11-20", "18:00")
	var pts []ds.Point
	for _, day := range trackCal[:4] {
		pts = append(pts, ds.Point{Date: day, Value: 100})
	}
	if _, err := st.UpsertPoints(ctx, ds.CNHS300Close, "tencent", pts, now); err != nil {
		t.Fatal(err)
	}
	for _, day := range trackCal[1:3] {
		if _, _, err := st.AppendSignal(ctx, store.SignalRecord{Kind: store.SignalAlert, Subject: "600000",
			EmittedAt: shAt(day, "10:00"), TradeDate: day, DedupKey: day}); err != nil {
			t.Fatal(err)
		}
	}
	// 第 2 天停牌，入场沿用第 1 天前收。第 3 天起用复牌价，后续信号不受影响。
	bars := []ds.StockBar{{Date: trackCal[0], Close: 10, Mult: 1}, {Date: trackCal[2], Close: 11, Mult: 1}, {Date: trackCal[3], Close: 11, Mult: 1}}
	for i, want := range []float64{.05, 0} {
		bars[0].Close = 10 + float64(i)
		if err := st.SaveStockBars(ctx, "tdx", map[string][]ds.StockBar{"600000": bars}); err != nil {
			t.Fatal(err)
		}
		if n, err := EvaluateTrackRecord(ctx, st, nil, now); err != nil || n != 2-i {
			t.Fatalf("第 %d 轮重算 %d 条 %v", i, n, err)
		}
		stats, err := st.SignalStats(ctx, store.SignalAlert, "600000", "", 1)
		if err != nil || stats.AvgRet == nil || !near(*stats.AvgRet, want) {
			t.Fatalf("第 %d 轮平均收益应为 %.2f %v", i, want, err)
		}
	}
}

func TestLongSuspensionReevaluatedAlone(t *testing.T) {
	st, ctx := openTrackStore(t), t.Context()
	var pts []ds.Point
	var bars []ds.StockBar
	for d := shAt("2025-01-02", "10:00"); len(pts) < 185; d = d.AddDate(0, 0, 1) {
		if d.Weekday() == time.Saturday || d.Weekday() == time.Sunday {
			continue
		}
		i, day := len(pts), d.Format(time.DateOnly)
		pts = append(pts, ds.Point{Date: day, Value: 100})
		if i == 0 || i == 120 {
			if _, _, err := st.AppendSignal(ctx, store.SignalRecord{Kind: store.SignalAlert, Subject: "600000",
				EmittedAt: d, TradeDate: day, DedupKey: day}); err != nil {
				t.Fatal(err)
			}
		}
		if i <= 65 || i > 120 {
			price := 9.0
			if i == 65 {
				price = 10 // 4 月 3 日停牌前收，6 月 19 日入场时沿用
			} else if i > 120 {
				price = 11
			}
			bars = append(bars, ds.StockBar{Date: day, Close: price, Mult: 1})
		}
	}
	now := shAt(pts[184].Date, "18:00")
	if _, err := st.UpsertPoints(ctx, ds.CNHS300Close, "tencent", pts, now); err != nil {
		t.Fatal(err)
	}
	check := func(n int, want float64) {
		t.Helper()
		if got, err := EvaluateTrackRecord(ctx, st, nil, now); err != nil || got != n {
			t.Errorf("应写 %d 条，实际 %d %v", n, got, err)
		}
		for _, h := range TrackHorizons {
			stats, err := st.SignalStats(ctx, store.SignalAlert, "600000", "", h)
			if err != nil || stats.N != 2 || stats.Recomputing != 0 || stats.AvgRet == nil || !near(*stats.AvgRet, want) {
				t.Errorf("%d 日期限应有两条可用战绩，平均收益 %.2f，实际可用 %d 条、待算 %d 条 %v", h, want, stats.N, stats.Recomputing, err)
			}
		}
	}
	if err := st.SaveStockBars(ctx, "tdx", map[string][]ds.StockBar{"600000": bars}); err != nil {
		t.Fatal(err)
	}
	check(8, .05)
	bars[65].Close = 11
	if err := st.SaveStockBars(ctx, "tdx", map[string][]ds.StockBar{"600000": {bars[65]}}); err != nil {
		t.Fatal(err)
	}
	check(4, 0) // 只有后一条信号待算，不能再借助第一条信号读到停牌前收。
	check(0, 0)
	entry := pts[120].Date
	in, err := loadTrackInput(ctx, st, nil, entry, map[string]string{"600000": entry})
	if err != nil {
		t.Fatal(err)
	}
	if dates := in.stocks["600000"].dates; len(dates) != 1+len(pts[121:]) || dates[0] != pts[65].Date {
		t.Fatalf("复牌日线之前应只补停牌前最后一根，实际 %v", dates)
	}
}
