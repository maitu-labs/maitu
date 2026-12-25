package quote

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// fakeClock 是可手动推进的时钟；引擎测试都按时间切片手动调用 step，不依赖真实定时器。
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) now() time.Time  { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *fakeClock) set(t time.Time) { c.mu.Lock(); c.t = t; c.mu.Unlock() }

// fakeSource 按当前“盘面”返回报价；fail 为 true 时返回错误；only 非空时只返回其中的代码。
type fakeSource struct {
	mu      sync.Mutex
	name    string
	stamped bool
	fail    bool
	only    map[Key]bool
	board   map[Key]Quote
	calls   int
	clock   *fakeClock
}

func (s *fakeSource) Name() string  { return s.name }
func (s *fakeSource) Label() string { return s.name + "批量报价" }
func (s *fakeSource) MaxBatch() int { return 80 }
func (s *fakeSource) Stamped() bool { return s.stamped }
func (s *fakeSource) Close()        {}
func (s *fakeSource) Quotes(_ context.Context, _ Lane, keys []Key) (map[Key]Quote, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if s.fail {
		return nil, errors.New(s.name + " 连接失败")
	}
	out := map[Key]Quote{}
	for _, k := range keys {
		if s.only != nil && !s.only[k] {
			continue
		}
		if q, ok := s.board[k]; ok {
			q.Source = s.name
			at := s.clock.now().In(Shanghai)
			q.Date, q.Time = at.Format("2006-01-02"), at.Format("2006-01-02 15:04:05")
			out[k] = q
		}
	}
	if len(out) == 0 {
		return nil, errEmpty
	}
	return out, nil
}

func (s *fakeSource) set(k Key, price, vol float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.board == nil {
		s.board = map[Key]Quote{}
	}
	s.board[k] = Quote{Kind: k.Kind, Code: k.Code, Price: price, PreClose: 100, Open: 100, High: max(price, 100), Low: min(price, 100), Volume: vol, Amount: vol * price}
}

// fakeDetail 是假的分时、逐笔、分钟 K 源。
type fakeDetail struct {
	mu      sync.Mutex
	minute  []RawMinute
	ticks   []RawTick // 当日全部逐笔（升序）
	bars    map[string][]Bar
	fail    bool
	minuteN int
	tickN   int
}

func (d *fakeDetail) Minute(context.Context, Key) ([]RawMinute, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.minuteN++
	if d.fail {
		return nil, errors.New("tdx down")
	}
	return append([]RawMinute(nil), d.minute...), nil
}

func (d *fakeDetail) Ticks(_ context.Context, _ Key, start, count int) ([]RawTick, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.tickN++
	if d.fail {
		return nil, errors.New("tdx down")
	}
	end := len(d.ticks) - start
	if end <= 0 {
		return nil, nil
	}
	from := max(0, end-count)
	return append([]RawTick(nil), d.ticks[from:end]...), nil
}

func (d *fakeDetail) Bars(_ context.Context, _ Key, period string, _ int) ([]Bar, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.bars[period], nil
}

// recorder 收集引擎推送的事件。
type recorder struct {
	mu     sync.Mutex
	events []recorded
}

type recorded struct {
	topic, event string
	data         any
}

func (r *recorder) publish(topic, event string, data any) {
	r.mu.Lock()
	r.events = append(r.events, recorded{topic, event, data})
	r.mu.Unlock()
}

func (r *recorder) take() []recorded {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.events
	r.events = nil
	return out
}

func (r *recorder) quotes(evs []recorded) []Quote {
	var out []Quote
	for _, ev := range evs {
		if q, ok := ev.data.(Quote); ok {
			out = append(out, q)
		}
	}
	return out
}

type harness struct {
	clock   *fakeClock
	tdx     *fakeSource
	tencent *fakeSource
	detail  *fakeDetail
	rec     *recorder
	engine  *Engine
	trading bool
}

func newHarness(t *testing.T, at string) *harness {
	t.Helper()
	h := &harness{clock: &fakeClock{t: sh(at)}, rec: &recorder{}, detail: &fakeDetail{bars: map[string][]Bar{}}, trading: true}
	h.tdx = &fakeSource{name: "tdx", clock: h.clock}
	h.tencent = &fakeSource{name: "tencent", stamped: true, clock: h.clock}
	h.engine = New(Options{
		Sources: []Source{h.tdx, h.tencent}, Detail: h.detail, Now: h.clock.now,
		Trading: func(time.Time) bool { return h.trading },
	})
	h.engine.SetPublisher(h.rec.publish)
	return h
}

var (
	moutai = Key{KindStock, "600519"}
	pingan = Key{KindStock, "000001"}
	shIdx  = Key{KindIndex, "sh000001"}
)

func (h *harness) both(k Key, price, vol float64) {
	h.tdx.set(k, price, vol)
	h.tencent.set(k, price, vol)
}

func (h *harness) pollFocus() time.Duration {
	return h.engine.stepFocus(context.Background())
}

func (h *harness) pollList() time.Duration {
	return h.engine.stepList(context.Background())
}

// 主源连续失败 3 次切到备源（3 秒）；都失败 10 秒；降级 30 秒后试主源，恢复即切回。
func TestEngineFailoverAndRecovery(t *testing.T) {
	h := newHarness(t, "10:00:00")
	h.both(pingan, 10, 1000)
	h.engine.SetInterest([]Key{pingan}, nil)

	if wait := h.pollList(); wait != 3*time.Second {
		t.Fatalf("live list wait %v", wait)
	}
	qs := h.rec.quotes(h.rec.take())
	if len(qs) != 1 || qs[0].Source != "tdx" || qs[0].Feed != "live" || qs[0].RecvAt == 0 || qs[0].Seq == 0 {
		t.Fatalf("live quote: %+v", qs)
	}

	h.tdx.fail = true
	for i := range 3 {
		h.clock.set(h.clock.now().Add(3 * time.Second))
		h.both(pingan, 10+float64(i+1)/100, 1000+float64(i+1)*100)
		h.tdx.fail = true
		h.pollList()
		qs = h.rec.quotes(h.rec.take())
		if len(qs) != 1 || qs[0].Source != "tencent" || qs[0].Feed != "backup" {
			t.Fatalf("round %d: backup quote: %+v", i, qs)
		}
	}
	// 主源降级期内排到后面：备源拿全了就不再请求主源
	tdxCalls := h.tdx.calls
	h.clock.set(h.clock.now().Add(3 * time.Second))
	h.tencent.set(pingan, 10.5, 2000)
	h.pollList()
	h.rec.take()
	if h.tdx.calls != tdxCalls {
		t.Fatalf("down primary should not be asked first: %d -> %d", tdxCalls, h.tdx.calls)
	}

	h.tencent.fail = true
	h.clock.set(h.clock.now().Add(3 * time.Second))
	if wait := h.pollList(); wait != 10*time.Second {
		t.Fatalf("both down wait %v want 10s", wait)
	}
	if st := h.engine.Stats(); st.LastErr == "" || st.Successes == st.Samples {
		t.Fatalf("stats must record failure: %+v", st)
	}

	// 30 秒后主源恢复：重新排到前面
	h.tdx.fail, h.tencent.fail = false, false
	h.clock.set(h.clock.now().Add(31 * time.Second))
	h.both(pingan, 10.6, 2100)
	if wait := h.pollList(); wait != 3*time.Second {
		t.Fatalf("recovered wait %v", wait)
	}
	qs = h.rec.quotes(h.rec.take())
	if len(qs) != 1 || qs[0].Source != "tdx" || qs[0].Feed != "live" {
		t.Fatalf("recovered quote: %+v", qs)
	}
}

// 主源缺的代码（截断或查无）交给备源补；返回不到一半记为失败。
func TestEnginePartialFilledByBackup(t *testing.T) {
	h := newHarness(t, "10:00:00")
	h.both(pingan, 10, 1000)
	h.both(moutai, 1500, 500)
	h.tdx.only = map[Key]bool{pingan: true}
	h.engine.SetInterest([]Key{pingan, moutai}, nil)
	h.pollList()
	got := map[Key]string{}
	for _, q := range h.rec.quotes(h.rec.take()) {
		got[q.Key()] = q.Source
	}
	if got[pingan] != "tdx" || got[moutai] != "tencent" {
		t.Fatalf("partial merge: %v", got)
	}
}

// 行情没变就不推（去重）；超过保活间隔补推一次；五档变化也算变化。
func TestEngineDedupe(t *testing.T) {
	h := newHarness(t, "10:00:00")
	h.both(pingan, 10, 1000)
	h.engine.SetInterest([]Key{pingan}, nil)
	h.pollList()
	h.rec.take()
	h.clock.set(h.clock.now().Add(time.Second))
	h.pollList()
	if evs := h.rec.take(); len(evs) != 0 {
		t.Fatalf("unchanged snapshot must not publish: %+v", evs)
	}
	h.tdx.mu.Lock()
	q := h.tdx.board[pingan]
	q.Bids = []Level{{Price: 9.99, Vol: 10}}
	h.tdx.board[pingan] = q
	h.tdx.mu.Unlock()
	h.clock.set(h.clock.now().Add(time.Second))
	h.pollList()
	if evs := h.rec.take(); len(evs) != 1 {
		t.Fatalf("order book change must publish: %d", len(evs))
	}
	h.clock.set(h.clock.now().Add(2 * time.Second))
	h.pollList()
	if evs := h.rec.take(); len(evs) != 0 {
		t.Fatalf("no keepalive within 3s: %d", len(evs))
	}
	h.clock.set(h.clock.now().Add(time.Second))
	h.pollList()
	if evs := h.rec.take(); len(evs) != 1 {
		t.Fatalf("keepalive after 3s: %d", len(evs))
	}
}

// 焦点证券每轮都确认一次（行情没变也按焦点频率补推，只带新的收到时间），看盘页“N 秒前”不超过焦点间隔；
// 列表证券仍按 3 秒保活。
func TestEngineFocusKeepAliveFollowsFocusCadence(t *testing.T) {
	h := newHarness(t, "10:00:00")
	h.both(moutai, 1500, 1000)
	h.both(pingan, 10, 1000)
	h.engine.SetInterest([]Key{pingan}, []Key{moutai})
	h.pollFocus()
	h.pollList()
	h.rec.take()
	var lastRecv int64
	for i := range 3 {
		h.clock.set(h.clock.now().Add(1500 * time.Millisecond))
		h.pollFocus()
		h.pollList()
		evs := h.rec.take()
		var focusQ *Quote
		listPushed := false
		for _, ev := range evs {
			if ev.event == EventMinute || ev.event == EventBar {
				t.Fatalf("round %d: keepalive must not drive synthesis: %+v", i, ev)
			}
			if q, ok := ev.data.(Quote); ok {
				switch q.Code {
				case moutai.Code:
					focusQ = &q
				case pingan.Code:
					listPushed = true
				}
			}
		}
		if focusQ == nil {
			t.Fatalf("round %d: the focus quote must be re-confirmed every 1.5s even when unchanged", i)
		}
		if focusQ.RecvAt <= lastRecv {
			t.Fatalf("round %d: keepalive must carry a newer recvAt: %d <= %d", i, focusQ.RecvAt, lastRecv)
		}
		lastRecv = focusQ.RecvAt
		// 列表证券仍按 3 秒保活：只在第 2 轮（距上次 3 秒）补推
		if listPushed != (i == 1) {
			t.Fatalf("round %d: list keepalive stays at 3s, pushed=%t", i, listPushed)
		}
	}
}

// 非交易时段：只取首帧，优先带交易所时间的源；失败按 1、3、10 秒退避，成功后不再请求。
func TestEngineClosedFirstFrameBackoff(t *testing.T) {
	h := newHarness(t, "20:00:00")
	h.trading = false
	h.both(pingan, 10, 1000)
	h.tdx.fail, h.tencent.fail = true, true
	h.engine.SetInterest([]Key{pingan}, nil)
	waits := []time.Duration{}
	for range 4 {
		waits = append(waits, h.pollList())
		h.clock.set(h.clock.now().Add(waits[len(waits)-1]))
	}
	want := []time.Duration{time.Second, 3 * time.Second, 10 * time.Second, 10 * time.Second}
	for i := range want {
		if waits[i] != want[i] {
			t.Fatalf("backoff %v want %v", waits, want)
		}
	}
	h.tdx.fail, h.tencent.fail = false, false
	h.clock.set(h.clock.now().Add(downFor)) // 两个源均连续失败三次，须等冷却结束
	h.pollList()
	qs := h.rec.quotes(h.rec.take())
	if len(qs) != 1 || qs[0].Source != "tencent" || qs[0].Feed != "closed" || qs[0].Trading {
		t.Fatalf("closed first frame should come from stamped source: %+v", qs)
	}
	calls := h.tdx.calls + h.tencent.calls
	if wait := h.pollList(); wait != idleWait || h.tdx.calls+h.tencent.calls != calls {
		t.Fatalf("after first frame no more requests: wait %v calls %d->%d", wait, calls, h.tdx.calls+h.tencent.calls)
	}
}

// 焦点证券按焦点频率轮询；超过上限的焦点只做列表快照。
func TestEngineFocusCadenceAndCap(t *testing.T) {
	h := newHarness(t, "10:00:00")
	keys := []Key{{KindStock, "600000"}, {KindStock, "600001"}, {KindStock, "600002"}, {KindStock, "600003"}, {KindStock, "600004"}}
	for _, k := range keys {
		h.both(k, 10, 100)
	}
	h.engine.SetInterest(nil, keys)
	focus, list := h.engine.snapshotInterest()
	if len(focus) != 4 || len(list) != 1 {
		t.Fatalf("focus cap: focus %v list %v", focus, list)
	}
	if wait := h.pollFocus(); wait != 1500*time.Millisecond {
		t.Fatalf("focus wait %v", wait)
	}
	h.tdx.fail = true
	for range 3 {
		h.clock.set(h.clock.now().Add(1500 * time.Millisecond))
		h.pollFocus()
	}
	if wait := h.pollFocus(); wait != 3*time.Second {
		t.Fatalf("focus on backup should slow to 3s, got %v", wait)
	}
}

// 时间切片：换根、午休、收盘。分时按分钟累计量，当前 K 换根时带上一根的最终值。
func TestEngineSynthesisTimeSlices(t *testing.T) {
	h := newHarness(t, "10:00:01")
	h.engine.SetInterest(nil, []Key{moutai})
	step := func(at string, price, vol float64) []recorded {
		h.clock.set(sh(at))
		h.both(moutai, price, vol)
		h.pollFocus()
		return h.rec.take()
	}
	bar := func(evs []recorded, period string) (BarEvent, bool) {
		for _, ev := range evs {
			if b, ok := ev.data.(BarEvent); ok && b.Period == period {
				return b, true
			}
		}
		return BarEvent{}, false
	}
	step("10:00:01", 1500, 10000)
	evs := step("10:00:31", 1502, 10300)
	b, ok := bar(evs, "1m")
	if !ok || b.Bar.Label != "2026-12-11 10:01" || b.Bar.O != 1500 || b.Bar.H != 1502 || b.Bar.C != 1502 || b.Bar.V != 300 || b.Closed != nil {
		t.Fatalf("1m bar in progress: %+v", b)
	}
	evs = step("10:01:02", 1499, 10500)
	b, _ = bar(evs, "1m")
	if b.Closed == nil || b.Closed.Label != "2026-12-11 10:01" || b.Closed.C != 1502 || b.Bar.Label != "2026-12-11 10:02" || b.Bar.V != 200 {
		t.Fatalf("1m rollover: %+v closed %+v", b, b.Closed)
	}
	if b5, _ := bar(evs, "5m"); b5.Closed != nil || b5.Bar.Label != "2026-12-11 10:05" || b5.Bar.V != 500 {
		t.Fatalf("5m bar must not roll: %+v", b5)
	}
	var minute MinuteEvent
	for _, ev := range evs {
		if m, ok := ev.data.(MinuteEvent); ok {
			minute = m
		}
	}
	if len(minute.Points) != 1 || minute.Points[0].Label != "10:02" || minute.Points[0].Vol != 200 || minute.Full {
		t.Fatalf("minute increment: %+v", minute)
	}

	// 午休：11:30 之后的快照归入 11:30 那根，不产生午休的 K
	step("11:29:58", 1510, 20000)
	evs = step("11:30:03", 1511, 20100)
	if b, _ := bar(evs, "1m"); b.Bar.Label != "2026-12-11 11:30" || b.Closed != nil {
		t.Fatalf("11:30 print must fold into 11:30 bar: %+v", b)
	}
	if b60, _ := bar(evs, "60m"); b60.Bar.Label != "2026-12-11 11:30" {
		t.Fatalf("60m morning bar: %+v", b60)
	}
	h.trading = false // 午休不在交易时段：不轮询，不合成
	step("12:00:00", 1511, 20100)
	h.trading = true
	evs = step("13:00:04", 1512, 20300)
	if b, _ := bar(evs, "1m"); b.Bar.Label != "2026-12-11 13:01" || b.Closed == nil || b.Closed.Label != "2026-12-11 11:30" {
		t.Fatalf("afternoon first bar: %+v closed %+v", b, b.Closed)
	}
	if b60, _ := bar(evs, "60m"); b60.Bar.Label != "2026-12-11 14:00" || b60.Closed == nil || b60.Closed.Label != "2026-12-11 11:30" {
		t.Fatalf("60m afternoon bar: %+v", b60)
	}

	// 收盘：15:00:03 的收盘集合竞价并入 15:00
	step("14:59:58", 1520, 30000)
	evs = step("15:00:03", 1521, 31000)
	if b, _ := bar(evs, "1m"); b.Bar.Label != "2026-12-11 15:00" || b.Bar.C != 1521 || b.Closed != nil {
		t.Fatalf("closing auction folds into 15:00: %+v", b)
	}
	if d, _ := bar(evs, "1d"); d.Bar.Label != "2026-12-11" || d.Bar.C != 1521 || d.Bar.V != 31000 {
		t.Fatalf("daily bar: %+v", d)
	}

	// 15:05 之后：重新取一帧带交易所时间的快照，标“已收盘”（午休时取过的首帧不能挡住收盘这一帧）
	h.trading = false
	h.clock.set(sh("15:06:00"))
	h.pollFocus()
	qs := h.rec.quotes(h.rec.take())
	if len(qs) != 1 || qs[0].Feed != "closed" || qs[0].Source != "tencent" || qs[0].Trading {
		t.Fatalf("closing frame: %+v", qs)
	}
}

// 换源时两边累计量差 1 手：负增量按 0 处理，不出现负量或巨量。
func TestEngineVolumeRebaseOnSourceSwitch(t *testing.T) {
	h := newHarness(t, "10:00:01")
	h.engine.SetInterest(nil, []Key{moutai})
	h.both(moutai, 1500, 10000)
	h.pollFocus()
	h.tdx.fail = true
	h.tencent.set(moutai, 1501, 9900) // 腾讯少 1 手
	h.clock.set(sh("10:00:04"))
	h.pollFocus()
	evs := h.rec.take()
	for _, ev := range evs {
		if b, ok := ev.data.(BarEvent); ok && b.Period == "1m" && b.Bar.V < 0 {
			t.Fatalf("negative volume: %+v", b)
		}
	}
}

// 分时校准：用通达信分时替换合成值，当前 K 的量按分钟量重算；焦点开始于这根中途时用分钟 K 补开高低。
func TestEngineCalibrationAndSeed(t *testing.T) {
	h := newHarness(t, "09:33:20")
	h.detail.minute = []RawMinute{{Price: 1500, Avg: 1500, Lots: 100}, {Price: 1501, Avg: 1500.5, Lots: 50}, {Price: 1503, Avg: 1501, Lots: 20}, {Price: 1504, Avg: 1501.5, Lots: 5}}
	h.detail.bars["5m"] = []Bar{{T: sh("09:35:00").Unix(), O: 1499, H: 1506, L: 1498, C: 1504, V: 17500}}
	h.engine.SetInterest(nil, []Key{moutai})
	h.both(moutai, 1504, 17500)
	h.pollFocus()
	h.rec.take()
	h.engine.detailOne(context.Background(), moutai) // 校准 + 首次逐笔
	evs := h.rec.take()
	var full MinuteEvent
	for _, ev := range evs {
		if m, ok := ev.data.(MinuteEvent); ok && m.Full {
			full = m
		}
	}
	if len(full.Points) != 4 || full.Points[0].Label != "09:31" || full.Points[3].Vol != 500 || full.Synthetic {
		t.Fatalf("calibrated minute: %+v", full)
	}
	h.engine.detailOne(context.Background(), moutai) // 第二次：补当前 K 的开高低
	var seeded BarEvent
	for _, ev := range h.rec.take() {
		if b, ok := ev.data.(BarEvent); ok && b.Period == "5m" {
			seeded = b
		}
	}
	if seeded.Bar.O != 1499 || seeded.Bar.H != 1506 || seeded.Bar.L != 1498 {
		t.Fatalf("5m bar should be seeded from TDX kline: %+v", seeded)
	}
	snap, ok := h.engine.MinuteSnapshot(moutai)
	if !ok || len(snap.Points) != 4 || snap.PreClose != 100 {
		t.Fatalf("REST minute snapshot: %+v", snap)
	}

	// 校准失败：保留合成值并标“合成”，按 1 秒退避重试
	h.detail.fail = true
	h.clock.set(h.clock.now().Add(61 * time.Second))
	if wait := h.engine.detailOne(context.Background(), moutai); wait != time.Second {
		t.Fatalf("detail retry wait %v", wait)
	}
}

// 逐笔：首次加载当日；之后按末尾对齐取增量；新增超过一页时翻页补齐；断线后按 since 补齐。
func TestEngineTicksIncrementalAndSince(t *testing.T) {
	h := newHarness(t, "10:00:00")
	for i := range 150 {
		h.detail.ticks = append(h.detail.ticks, RawTick{Time: "09:3" + string(rune('0'+i%10)), Price: 1500 + float64(i), Lots: i + 1, Num: 1, Side: "buy"})
	}
	h.engine.SetInterest(nil, []Key{moutai})
	h.both(moutai, 1500, 1000)
	h.pollFocus()
	h.engine.detailOne(context.Background(), moutai)
	first := lastTickEvent(h.rec.take())
	if len(first.Ticks) != 150 || first.Last != 150 {
		t.Fatalf("first load: %d last %d", len(first.Ticks), first.Last)
	}

	add := func(n int) {
		for i := range n {
			h.detail.ticks = append(h.detail.ticks, RawTick{Time: "10:00", Price: 2000 + float64(len(h.detail.ticks)), Lots: i + 1, Num: 2, Side: "sell"})
		}
	}
	add(2)
	h.clock.set(h.clock.now().Add(3 * time.Second))
	h.engine.detailOne(context.Background(), moutai)
	inc := lastTickEvent(h.rec.take())
	if len(inc.Ticks) != 2 || inc.Ticks[0].ID != 151 || inc.Last != 152 || inc.Gap {
		t.Fatalf("increment: %+v", inc)
	}

	add(300) // 3 秒内新增超过一页（100 条）：再取 500 条对齐
	h.clock.set(h.clock.now().Add(3 * time.Second))
	h.engine.detailOne(context.Background(), moutai)
	catch := lastTickEvent(h.rec.take())
	if len(catch.Ticks) != 300 || catch.Gap || catch.Last != 452 {
		t.Fatalf("catch-up: %d gap %v last %d", len(catch.Ticks), catch.Gap, catch.Last)
	}

	// 断线补齐：客户端最后收到 151，按 since 取回其后的全部
	ticks, last, truncated, ok := h.engine.TicksSince(moutai, 151, 1000)
	if !ok || len(ticks) != 301 || ticks[0].ID != 152 || last != 452 || truncated {
		t.Fatalf("since replay: %d first %d last %d truncated %v", len(ticks), ticks[0].ID, last, truncated)
	}
	if _, _, truncated, _ := h.engine.TicksSince(moutai, 0, 10); !truncated {
		t.Fatal("limit must mark truncated")
	}

	add(600) // 新增超过 500 条：翻页后仍对不齐，整页追加并标缺口（H4 P1-2 不改变这条）
	h.clock.set(h.clock.now().Add(3 * time.Second))
	h.engine.detailOne(context.Background(), moutai)
	if over := lastTickEvent(h.rec.take()); len(over.Ticks) != 500 || !over.Gap {
		t.Fatalf("overflow: %d gap %v", len(over.Ticks), over.Gap)
	}
}

// H4 P1-2：09:25 集合竞价撮合后数据源只回撮合那 1 行（比对齐用的 3 条还少）。
// 以前对不齐就整页追加，同一笔撮合每次拉取都重复一行（ID 38、39、40…都是它）并标缺口；
// 现在页首与缓冲末尾对上即算对齐，没有新增就不追加；开盘后第一笔连续竞价只追加那一笔、不标缺口。
func TestEngineTicksShortPageNoDuplicate(t *testing.T) {
	h := newHarness(t, "09:24:00")
	for i := range 37 {
		h.detail.ticks = append(h.detail.ticks, RawTick{Time: "09:2" + string(rune('0'+i%4)), Price: 1500 + float64(i), Lots: i + 1, Num: 1, Side: "buy"})
	}
	h.engine.SetInterest(nil, []Key{moutai})
	h.both(moutai, 1500, 1000)
	h.pollFocus()
	h.engine.detailOne(context.Background(), moutai)
	if first := lastTickEvent(h.rec.take()); len(first.Ticks) != 37 {
		t.Fatalf("first load: %d", len(first.Ticks))
	}

	auction := RawTick{Time: "09:25", Price: 1520, Lots: 92, Num: 30, Side: ""}
	h.detail.mu.Lock()
	h.detail.ticks = []RawTick{auction}
	h.detail.mu.Unlock()
	h.clock.set(sh("09:25:03"))
	h.engine.detailOne(context.Background(), moutai)
	// 缓冲里是撮合前的 37 笔、数据源只回撮合 1 行：对不上，整页追加；数据源已回当天全部（少于请求条数），不标缺口。
	if ev := lastTickEvent(h.rec.take()); len(ev.Ticks) != 1 || ev.Ticks[0].ID != 38 || ev.Ticks[0].Lots != 92 || ev.Gap {
		t.Fatalf("auction match: %+v", ev)
	}
	for i := range 5 { // 09:25–09:30 每次拉取都只回同一行：不能再追加
		h.clock.set(h.clock.now().Add(3 * time.Second))
		h.engine.detailOne(context.Background(), moutai)
		if ev := lastTickEvent(h.rec.take()); len(ev.Ticks) != 0 {
			t.Fatalf("pull %d duplicated the auction tick: %+v", i, ev)
		}
	}
	if _, last, _, _ := h.engine.TicksSince(moutai, 0, 1000); last != 38 {
		t.Fatalf("last id %d, want 38", last)
	}

	open := RawTick{Time: "09:30", Price: 1521, Lots: 5, Num: 2, Side: "buy"}
	h.detail.mu.Lock()
	h.detail.ticks = []RawTick{auction, open}
	h.detail.mu.Unlock()
	h.clock.set(sh("09:30:03"))
	h.engine.detailOne(context.Background(), moutai)
	if ev := lastTickEvent(h.rec.take()); len(ev.Ticks) != 1 || ev.Ticks[0].ID != 39 || ev.Ticks[0].Time != "09:30" || ev.Gap {
		t.Fatalf("first continuous tick: %+v", ev)
	}
}

// H4b P1-2 跟进：开盘后新页第一次长到 3 条及以上、数据源已丢掉缓冲里较早的几笔时，
// 完整 3 条窗口对不上；当天全量页（少于请求条数）允许缓冲末尾 m 条等于新页开头 m 条算对齐，只追加真正的新笔。
func TestEngineTicksCompletePagePrefixAlign(t *testing.T) {
	tk := func(tm string, price float64, lots int) RawTick {
		return RawTick{Time: tm, Price: price, Lots: lots, Num: 1, Side: "buy"}
	}
	cases := []struct {
		name   string
		before []RawTick // 首次加载时数据源返回的（缓冲）
		after  []RawTick // 之后数据源返回的当天全量
		want   []RawTick // 应新增的
	}{
		{
			name:   "缓冲尾 [撮合前一笔, 撮合, 开盘第一笔]",
			before: []RawTick{tk("09:24", 1499, 3), tk("09:24", 1500, 4), tk("09:25", 1520, 92), tk("09:30", 1521, 5)},
			after:  []RawTick{tk("09:25", 1520, 92), tk("09:30", 1521, 5), tk("09:30", 1522, 6)},
			want:   []RawTick{tk("09:30", 1522, 6)},
		},
		{
			name:   "缓冲尾 [试撮, 试撮, 撮合]",
			before: []RawTick{tk("09:20", 1510, 1), tk("09:22", 1515, 2), tk("09:25", 1520, 92)},
			after:  []RawTick{tk("09:25", 1520, 92), tk("09:30", 1521, 5), tk("09:30", 1522, 6), tk("09:30", 1519, 7)},
			want:   []RawTick{tk("09:30", 1521, 5), tk("09:30", 1522, 6), tk("09:30", 1519, 7)},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t, "09:29:00")
			h.detail.ticks = c.before
			h.engine.SetInterest(nil, []Key{moutai})
			h.both(moutai, 1500, 1000)
			h.pollFocus()
			h.engine.detailOne(context.Background(), moutai)
			if first := lastTickEvent(h.rec.take()); len(first.Ticks) != len(c.before) {
				t.Fatalf("first load: %d", len(first.Ticks))
			}
			h.detail.mu.Lock()
			h.detail.ticks = c.after
			h.detail.mu.Unlock()
			h.clock.set(sh("09:30:03"))
			h.engine.detailOne(context.Background(), moutai)
			ev := lastTickEvent(h.rec.take())
			if len(ev.Ticks) != len(c.want) || ev.Gap {
				t.Fatalf("added %+v, want %d ticks without gap", ev, len(c.want))
			}
			for i, w := range c.want {
				got := ev.Ticks[i]
				if got.ID != uint64(len(c.before)+1+i) || got.Time != w.Time || got.Price != w.Price || got.Lots != w.Lots {
					t.Fatalf("tick %d: %+v, want %+v id %d", i, got, w, len(c.before)+1+i)
				}
			}
			h.clock.set(sh("09:30:06")) // 再拉一次：没有新增
			h.engine.detailOne(context.Background(), moutai)
			if again := lastTickEvent(h.rec.take()); len(again.Ticks) != 0 {
				t.Fatalf("duplicated on next pull: %+v", again)
			}
			if _, last, _, _ := h.engine.TicksSince(moutai, 0, 1000); last != uint64(len(c.before)+len(c.want)) {
				t.Fatalf("last id %d", last)
			}
		})
	}
}

// 满页（不是当天全部）不走页首截断对齐：页首恰好等于缓冲最后一笔也算对不齐，交给翻页。
func TestMergeTicksPrefixRuleOnlyForCompletePage(t *testing.T) {
	s := newSeries(moutai, "2026-12-22")
	s.appendGap([]RawTick{{Time: "10:00", Price: 1, Lots: 1}, {Time: "10:00", Price: 2, Lots: 2}, {Time: "10:00", Price: 3, Lots: 3}})
	page := []RawTick{{Time: "10:00", Price: 3, Lots: 3}}
	for i := range 99 {
		page = append(page, RawTick{Time: "10:01", Price: 100 + float64(i), Lots: 1})
	}
	if added, ok := s.mergeTicks(page, false); ok || len(added) != 0 {
		t.Fatalf("full page must not prefix-align: ok=%v added=%d", ok, len(added))
	}
	if added, ok := s.mergeTicks(page, true); !ok || len(added) != 99 || added[0].ID != 4 {
		t.Fatalf("complete page prefix-aligns: ok=%v added=%d", ok, len(added))
	}
	// 完整窗口优先：页里同时有完整 3 条窗口时按它对齐
	s2 := newSeries(moutai, "2026-12-22")
	s2.appendGap([]RawTick{{Price: 1}, {Price: 2}, {Price: 3}})
	added, ok := s2.mergeTicks([]RawTick{{Price: 3}, {Price: 9}, {Price: 1}, {Price: 2}, {Price: 3}, {Price: 4}}, true)
	if !ok || len(added) != 1 || added[0].Price != 4 {
		t.Fatalf("full window first: ok=%v %+v", ok, added)
	}
}

func lastTickEvent(evs []recorded) TickEvent {
	var out TickEvent
	for _, ev := range evs {
		if t, ok := ev.data.(TickEvent); ok {
			out = t
		}
	}
	return out
}

// 名称：个股查名称表，指数用内置名称；查不到时 1 分钟后再查。
func TestEngineNames(t *testing.T) {
	h := newHarness(t, "10:00:00")
	calls := make(chan []Key, 4)
	h.engine.SetNames(func(_ context.Context, keys []Key) map[Key]string {
		calls <- keys
		return map[Key]string{moutai: "贵州茅台"}
	})
	h.both(moutai, 1500, 1000)
	h.both(shIdx, 3300, 1e9)
	h.engine.SetInterest([]Key{moutai, shIdx}, nil)
	select {
	case keys := <-calls:
		if len(keys) != 1 || keys[0] != moutai {
			t.Fatalf("index must not be resolved via store: %v", keys)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("names not resolved")
	}
	h.engine.wg.Wait()
	h.pollList()
	names := map[Key]string{}
	for _, q := range h.rec.quotes(h.rec.take()) {
		names[q.Key()] = q.Name
	}
	if names[moutai] != "贵州茅台" || names[shIdx] != "上证指数" {
		t.Fatalf("names: %v", names)
	}
	h.engine.Close()
}

func TestConfigNormalizedClamps(t *testing.T) {
	c := Config{FocusEvery: 100 * time.Millisecond, ListEvery: time.Hour, MaxFocus: 99, TickEvery: time.Millisecond}.Normalized()
	if c.FocusEvery != time.Second || c.ListEvery != 30*time.Second || c.MaxFocus != 8 || c.TickEvery != 2*time.Second || c.CalibrateEvery != time.Minute {
		t.Fatalf("clamped: %+v", c)
	}
	if d := (Config{}).Normalized(); d != DefaultConfig() {
		t.Fatalf("defaults: %+v", d)
	}
}

// 收盘集合竞价：14:57–15:00 价格停在最后成交价、量不变，15:00 那根先被建出来但没有成交；
// 15:00:05 集合竞价成交到来时，这根的开高低应从成交价重新算（与通达信分钟 K 一致）。
func TestEngineClosingAuctionBar(t *testing.T) {
	h := newHarness(t, "14:56:50")
	h.engine.SetInterest(nil, []Key{moutai})
	step := func(at string, price, vol float64) BarEvent {
		h.clock.set(sh(at))
		h.both(moutai, price, vol)
		for _, src := range []*fakeSource{h.tdx, h.tencent} { // 集合竞价期间虚拟撮合的挂单在变：快照内容变了，但没有成交
			src.mu.Lock()
			q := src.board[moutai]
			q.Bids = []Level{{Price: price, Vol: int64(sh(at).Second())}}
			src.board[moutai] = q
			src.mu.Unlock()
		}
		h.pollFocus()
		var out BarEvent
		for _, ev := range h.rec.take() {
			if b, ok := ev.data.(BarEvent); ok && b.Period == "1m" {
				out = b
			}
		}
		return out
	}
	step("14:56:50", 1541.0, 4820000)
	step("14:56:58", 1541.5, 4821000)
	b := step("14:59:05", 1541.5, 4821000) // 挂单变了、没有成交：建出 15:00 那根，量为 0
	if b.Bar.Label != "2026-12-11 15:00" || b.Bar.V != 0 || b.Bar.O != 1541.5 {
		t.Fatalf("auction snapshot creates an empty 15:00 bar: %+v", b)
	}
	b = step("15:00:05", 1542, 4968400)
	if b.Bar.Label != "2026-12-11 15:00" || b.Bar.O != 1542 || b.Bar.L != 1542 || b.Bar.C != 1542 || b.Bar.V != 147400 {
		t.Fatalf("closing auction bar: %+v", b)
	}
}

// 首页持有：Hold 的证券并入列表快照；Quotes 先读缓存、缺的立即取一次；持有到期后移出，不再轮询。
func TestEngineHoldAndQuotes(t *testing.T) {
	h := newHarness(t, "10:00:00")
	h.both(shIdx, 3300, 1e9)
	h.both(pingan, 10, 1000)
	h.engine.SetInterest([]Key{pingan}, nil)
	h.engine.Hold([]Key{shIdx}, time.Minute)
	if _, list := h.engine.snapshotInterest(); len(list) != 2 {
		t.Fatalf("held key must join the list batch: %v", list)
	}
	got, err := h.engine.Quotes(context.Background(), []Key{shIdx}, 6*time.Second)
	if err != nil || got[shIdx].Price != 3300 || got[shIdx].Name != "上证指数" {
		t.Fatalf("cold quotes: %+v %v", got, err)
	}
	calls := h.tdx.calls
	if got, _ := h.engine.Quotes(context.Background(), []Key{shIdx}, 6*time.Second); got[shIdx].Price != 3300 || h.tdx.calls != calls {
		t.Fatalf("fresh quote must come from cache: calls %d -> %d", calls, h.tdx.calls)
	}
	h.clock.set(h.clock.now().Add(61 * time.Second))
	if _, list := h.engine.snapshotInterest(); len(list) != 1 || list[0] != pingan {
		t.Fatalf("expired hold must leave the batch: %v", list)
	}
	if _, err := h.engine.Quotes(context.Background(), []Key{{KindStock, "600999"}}, time.Second); err == nil {
		t.Fatal("nothing returned must be an error")
	}
}

func TestListRotationAndLaneWait(t *testing.T) {
	for _, trading := range []bool{true, false} {
		h := newHarness(t, "10:00:00")
		h.trading = trading
		h.engine.cfg.MaxList = 1
		h.engine.SetInterest([]Key{moutai, pingan}, []Key{shIdx})
		for _, k := range []Key{moutai, pingan, shIdx} {
			h.both(k, 10, 100)
		}
		if !trading && h.pollFocus() != idleWait {
			t.Error("focus waiting for list")
		}
		if wait := h.pollList(); wait < h.engine.cfg.ListEvery {
			t.Errorf("fast wake %v", wait)
		}
		h.clock.set(h.clock.now().Add(h.engine.cfg.ListEvery))
		h.pollList()
		if h.engine.last[moutai].Price == 0 || h.engine.last[pingan].Price == 0 {
			t.Errorf("starvation trading=%v", trading)
		}
		if h.tdx.calls+h.tencent.calls > 3 {
			t.Error("extra requests")
		}
	}
}

func TestHealthStaleSamples(t *testing.T) {
	now := time.Now()
	for _, slow := range []bool{true, false} {
		h := &sourceHealth{}
		for i := range 5 {
			if slow {
				h.record(now, 2*time.Second, nil)
			} else if i%2 == 0 {
				h.record(now, 0, errEmpty)
			} else {
				h.record(now, time.Millisecond, nil)
			}
		}
		if h.usable(now) || !h.usable(now.Add(downFor)) {
			t.Errorf("no recovery slow=%v", slow)
		}
		h.record(now.Add(downFor), time.Millisecond, nil)
		if !h.usable(now.Add(downFor)) {
			t.Error("expired samples still demote source")
		}
	}
}

func TestTDXQueuedCancellation(t *testing.T) {
	s := NewTDXSource([]string{"fake"})
	started, release := make(chan struct{}), make(chan struct{})
	calls := 0
	s.dial = func(_ string, _ time.Duration) (tdxClient, error) {
		calls++
		if calls == 1 {
			close(started)
			<-release
		}
		return nil, errEmpty
	}
	go func() { _, _ = s.Minute(t.Context(), moutai) }()
	<-started
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { _, err := s.Minute(ctx, pingan); done <- err }()
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("err=%v", err)
		}
	case <-time.After(time.Second):
		t.Error("blocked behind outstanding request")
	}
	close(release)
	s.Close()
	if _, err := s.Minute(t.Context(), pingan); err == nil {
		t.Error("accepted after close")
	}
	if calls != 1 {
		t.Errorf("dialed %d times", calls)
	}
}

type recoveringSource struct {
	*fakeSource
	requests atomic.Int32
	delay    time.Duration
}

func (s *recoveringSource) MaxBatch() int { return 1 }
func (s *recoveringSource) Quotes(ctx context.Context, l Lane, keys []Key) (map[Key]Quote, error) {
	s.requests.Add(1)
	time.Sleep(s.delay)
	return s.fakeSource.Quotes(ctx, l, keys)
}

func TestRecoveryOneProbeAcrossLanes(t *testing.T) {
	for _, slow := range []bool{true, false} {
		synctest.Test(t, func(t *testing.T) {
			h := newHarness(t, "10:00:00")
			h.both(pingan, 10, 100)
			h.both(moutai, 10, 100)
			h.tdx.fail = !slow
			src := &recoveringSource{fakeSource: h.tdx, delay: 2 * time.Second}
			e := h.engine
			e.sel = newSelector([]Source{src, h.tencent})
			for range 5 {
				e.sel.health["tdx"].record(h.clock.now(), 2*time.Second, nil)
			}
			h.clock.set(h.clock.now().Add(downFor))
			fetch := func(l Lane) { e.fetch(t.Context(), l, []Key{pingan, moutai}, false, nil) }
			done := make(chan struct{})
			go func() { fetch(LaneList); close(done) }()
			synctest.Wait()
			fetch(LaneFocus)
			<-done
			h.clock.set(h.clock.now().Add(downFor - time.Second))
			fetch(LaneList)
			if got := src.requests.Load(); got != 1 {
				t.Errorf("slow=%v: got %d requests during recovery", slow, got)
			}
			h.clock.set(h.clock.now().Add(time.Second))
			src.delay = 0
			h.tdx.fail = false
			fetch(LaneList)
			if got := src.requests.Load(); got != 3 {
				t.Errorf("healthy probe should resume remaining batch, total=%d", got)
			}
		})
	}
}

type reusableTDX struct{ tdxClient }

func (*reusableTDX) Disconnect() error { return nil }

func TestTDXShortBudgetDoesNotStick(t *testing.T) {
	s := NewTDXSource([]string{"fake"})
	defer s.Close()
	var timeouts []time.Duration
	s.dial = func(_ string, timeout time.Duration) (tdxClient, error) {
		timeouts = append(timeouts, timeout)
		return &reusableTDX{}, nil
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	for _, call := range []context.Context{ctx, t.Context()} {
		if err := s.do(call, LaneList, func(tdxClient) error { return nil }); err != nil {
			t.Fatal(err)
		}
	}
	if len(timeouts) != 1 || timeouts[0] != s.timeout {
		t.Errorf("reused client initialized with %v", timeouts)
	}
}

type slowListSource struct{ *fakeSource }

func (s *slowListSource) Quotes(ctx context.Context, lane Lane, keys []Key) (map[Key]Quote, error) {
	time.Sleep(2 * time.Second)
	return s.fakeSource.Quotes(ctx, lane, keys)
}

func TestSlowSingleSourceRotatesAllowedBatches(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t, "10:00:00")
		e := h.engine
		e.sel = newSelector([]Source{&slowListSource{h.tdx}})
		keys := make([]Key, 160)
		for i := range keys {
			keys[i] = Key{KindStock, fmt.Sprintf("%06d", i+1)}
		}
		e.SetInterest(keys, nil)
		for range 5 {
			e.sel.health["tdx"].record(h.clock.now(), 2*time.Second, nil)
		}
		for round := 1; round <= 4; round++ {
			for _, k := range keys {
				h.tdx.set(k, 100+float64(round), 100)
			}
			h.clock.set(h.clock.now().Add(downFor - time.Second))
			h.pollList()
			if h.tdx.calls != round-1 {
				t.Fatalf("冷却未到就探测，轮次 %d 请求 %d", round, h.tdx.calls)
			}
			h.clock.set(h.clock.now().Add(time.Second))
			if wait := h.pollList(); wait < e.cfg.ListEvery {
				t.Fatalf("轮询间隔缩短 %v", wait)
			}
			if h.tdx.calls != round {
				t.Fatalf("每次恢复只应探测一批，轮次 %d 请求 %d", round, h.tdx.calls)
			}
			if round%2 == 0 {
				for _, k := range keys {
					if got := e.last[k].Price; got < 100+float64(round-1) {
						t.Fatalf("轮次 %d，%v 未轮到，价格 %v", round, k, got)
					}
				}
			}
		}
	})
}

func TestMinuteRestDay(t *testing.T) {
	friday := sh("15:00:00")
	for _, q := range []Quote{
		{Date: "2026-12-11", Source: "tencent", PreClose: 9},
		{Date: "2026-12-12", Source: "tdx"},
		{},
	} {
		h := newHarness(t, "10:00:00")
		h.clock.set(friday.AddDate(0, 0, 1))
		h.engine.trading = InSession
		if q.Date != "" {
			h.engine.last[moutai] = q
		}
		h.detail.minute = []RawMinute{{Price: 10, Lots: 1}}
		got, err := h.engine.MinuteOnce(t.Context(), moutai)
		if err != nil || got.Date != "2026-12-11" || len(got.Points) != 1 || got.Points[0].T != sh("09:31:00").Unix() {
			t.Fatalf("source %s: got %+v, err %v", q.Source, got, err)
		}
	}
}

func TestTickGeneration(t *testing.T) {
	h := newHarness(t, "10:00:00")
	h.engine.SetInterest(nil, []Key{moutai})
	h.detail.ticks = []RawTick{{Time: "09:31", Price: 10, Lots: 1}}
	h.engine.detailOne(t.Context(), moutai)
	first := lastTickEvent(h.rec.take())
	ticks, _, ok := h.engine.TickSnapshot(moutai, 0, 20)
	if !ok || first.Generation == "" || ticks.Generation != first.Generation || ticks.Date != "2026-12-11" {
		t.Fatalf("first event: %+v, snapshot: %+v", first, ticks)
	}
	h.clock.set(sh("10:00:00").AddDate(0, 0, 3))
	h.engine.detailOne(t.Context(), moutai)
	next := lastTickEvent(h.rec.take())
	if next.Generation == first.Generation || next.Date != "2026-12-14" || next.Last != 1 {
		t.Fatalf("next session: %+v", next)
	}
}

func TestMinuteRestDayPreOpenPlaceholder(t *testing.T) {
	h := newHarness(t, "09:02:00")
	h.engine.trading = InSession
	h.detail.minute = []RawMinute{{Price: 10}}
	got, err := h.engine.MinuteOnce(t.Context(), moutai)
	if err != nil || len(got.Points) != 0 {
		t.Fatalf("pre-open placeholder: %+v %v", got, err)
	}
}

type switchTicks struct {
	DetailSource
	change func()
}

func (d switchTicks) Ticks(ctx context.Context, k Key, start, count int) ([]RawTick, error) {
	d.change()
	return d.DetailSource.Ticks(ctx, k, start, count)
}

func TestTickGenerationChangesDuringPull(t *testing.T) {
	h := newHarness(t, "10:00:00")
	h.engine.SetInterest(nil, []Key{moutai})
	h.detail.ticks = []RawTick{{Time: "09:31", Price: 10, Lots: 1}}
	h.engine.detail = switchTicks{h.detail, func() {
		h.engine.SetInterest(nil, nil)
		h.engine.SetInterest(nil, []Key{moutai})
	}}
	h.engine.detailOne(t.Context(), moutai)
	if ev, _, ok := h.engine.TickSnapshot(moutai, 0, 20); ok {
		t.Fatalf("old tick entered new session: %+v", ev)
	}
}

func TestKeepAliveDoesNotRewindVolume(t *testing.T) {
	h := newHarness(t, "10:00:01")
	h.engine.SetInterest(nil, []Key{moutai})
	h.both(moutai, 100, 10000)
	h.pollFocus()
	h.rec.take()
	h.tdx.fail = true
	h.tencent.set(moutai, 99, 9000)
	h.clock.set(sh("10:00:04"))
	h.pollFocus()
	if qs := h.rec.quotes(h.rec.take()); len(qs) != 1 || qs[0].Volume != 10000 || qs[0].Price != 100 {
		t.Errorf("保活不应发布落后快照: %+v", qs)
	}
	h.tdx.fail = false
	h.tdx.set(moutai, 101, 10100)
	h.clock.set(sh("10:00:07"))
	h.pollFocus()
	if b, ok := h.engine.CurrentBar(moutai, "1m"); !ok || b.Bar.V != 100 {
		t.Fatalf("回切只增加 100 股: %+v", b)
	}
}

func TestSeriesVolumeHighWater(t *testing.T) {
	for _, key := range []Key{moutai, shIdx} {
		s := newSeries(key, "2026-12-11")
		for _, v := range []float64{10000, 9000, 10100} {
			s.apply(Quote{Kind: key.Kind, Volume: v, Amount: v * 10, Price: 10}, sh("10:00:01"))
		}
		want := 100.0
		if key.Kind == KindIndex {
			want = 1000
		}
		if got := s.minutePoint(len(s.points) - 1).Vol; got != want {
			t.Errorf("%v 分时增量 %v, want %v", key, got, want)
		}
	}
}

func TestPreAuctionAndPreviousDayVolume(t *testing.T) {
	for _, tc := range []struct{ at, date string }{
		{"09:15:00", "2026-12-10"},
		{"09:20:00", ""},
		{"09:24:59", "2026-12-11"},
		{"09:25:01", "2026-12-10"},
	} {
		h := newHarness(t, tc.at)
		h.engine.SetInterest(nil, []Key{moutai})
		h.engine.ingest(map[Key]Quote{moutai: {Price: 99, Volume: 10000, Amount: 990000, Date: tc.date, Source: "tencent"}}, true, time.Second)
		for i, at := range []string{"09:30:01", "09:30:04"} {
			h.clock.set(sh(at))
			h.both(moutai, 100, float64((i+1)*100))
			h.pollFocus()
		}
		b, ok := h.engine.CurrentBar(moutai, "1m")
		if !ok || b.Bar.V != 100 {
			t.Errorf("%+v 今日两笔间应增加 100 股: %+v", tc, b)
		}
	}
}

func TestCalibrationCannotImportYesterdayVolume(t *testing.T) {
	h := newHarness(t, "09:16:00")
	h.engine.SetInterest(nil, []Key{moutai})
	h.detail.minute = []RawMinute{{Price: 99, Lots: 100}}
	h.engine.detailOne(t.Context(), moutai)
	h.clock.set(sh("09:30:01"))
	h.both(moutai, 100, 100)
	h.pollFocus()
	s := h.engine.series[moutai]
	// 前一交易日发起的分时校准，比今天的第一笔快照晚到。
	s.calibrate(h.detail.minute, h.clock.now().AddDate(0, 0, -1))
	h.clock.set(sh("09:30:04"))
	h.both(moutai, 101, 200)
	h.pollFocus()
	if s.shares.end[sessionMinutes] != 200 || s.minutePoint(0).Vol != 100 || s.bars["1m"].V != 100 {
		t.Fatalf("昨量污染今日高水位或分时: %v %v %+v", s.shares.end[sessionMinutes], s.points[0], s.bars["1m"])
	}
}
