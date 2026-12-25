package quote

import (
	"context"
	"testing"
	"time"
)

// 模拟无交易所时间的通达信请求：发出在撮合前，返回时按收到时间补日期。
type auctionSource struct {
	*fakeSource
	requests int
}

func (a *auctionSource) Quotes(ctx context.Context, lane Lane, keys []Key) (map[Key]Quote, error) {
	a.requests++
	if a.requests == 1 {
		a.clock.set(sh("09:25:01"))
		a.set(moutai, 99, 10000)
	} else {
		a.set(moutai, 100, 100)
	}
	return a.fakeSource.Quotes(ctx, lane, keys)
}

func TestMinuteVolumeTimeline(t *testing.T) {
	// 每行依次为北京时间、事件、输入累计股数、手算分时合计、手算当前 1 分钟 K 股量（-1 表示未建 K）。
	// 指数的分时合计用元，假设每股 100 元。校准只给成交额（万元），不能同时建立股量基线。
	type step struct {
		at, event         string
		input, total, bar float64
	}
	for _, tc := range []struct {
		name  string
		key   Key
		steps []step
	}{
		{"整夜开着，周五到周一", moutai, []step{
			{"14:59:59", "快照", 10000, 0, 0},
			{"09:15:00", "下周", 10000, 0, -1},
			{"09:25:01", "快照", 100, 0, 0},
			{"09:30:01", "快照", 200, 100, 100}, // 200 - 100
			{"09:30:02", "校准", 200, 200, 200}, // 补齐未知首笔 100
		}},
		{"盘中启动，首笔增量未知", moutai, []step{
			{"10:00:01", "快照", 10000, 0, 0},
			{"10:00:02", "快照", 10100, 100, 100},
			{"10:00:03", "校准", 10100, 10100, 10100},
		}},
		{"集合竞价，虚量不计", moutai, []step{
			{"09:15:00", "快照", 10000, 0, -1},
			{"09:24:59", "快照", 12000, 0, -1},
			{"09:25:00", "快照", 500, 0, 0},
			{"09:30:00", "快照", 700, 200, 200}, // 700 - 500
			{"09:30:01", "校准", 700, 700, 700},
		}},
		{"午休后续算", moutai, []step{
			{"11:29:59", "快照", 20100, 0, 0},
			{"12:58:00", "快照", 20100, 0, 0},
			{"13:00:04", "快照", 20300, 200, 200}, // 13:01 柱 20300 - 20100
		}},
		{"换源再切回", moutai, []step{
			{"10:00:00", "快照", 10000, 0, 0},
			{"10:00:03", "慢源", 9000, 0, 0},
			{"10:00:06", "快照", 10100, 100, 100}, // 10100 - 10000
		}},
		{"乱序一，撮合前在途请求", moutai, []step{
			{"09:24:59", "跨界", 10000, 0, 0}, // 弃掉昨量，重取 100 为首笔
			{"09:30:01", "快照", 200, 100, 100},
		}},
		{"乱序二，校准先于快照", moutai, []step{
			{"10:00:01", "校准", 10000, 10000, -1},
			{"10:00:02", "快照", 10100, 10100, 10100}, // 100 手 + 100 股
			{"10:00:03", "快照", 10200, 10200, 10200},
		}},
		{"乱序三，同分钟旧校准晚到", moutai, []step{
			{"10:00:01", "快照", 10000, 0, 0},
			{"10:00:02", "快照", 10200, 200, 200},
			{"10:00:03", "校准", 10100, 10200, 10200}, // 10100 + 已收到的 100
			{"10:00:04", "快照", 10300, 10300, 10300},
		}},
		{"跨分钟校准高于前一快照", moutai, []step{
			{"09:30:58", "快照", 10000, 0, 0},
			{"09:31:01", "快照", 10300, 300, 300},
			{"09:31:02", "上分钟校准", 10100, 10300, 200}, // 10300 - 10100
			{"09:31:03", "快照", 10400, 10400, 300},    // 10400 - 10100
		}},
		{"迟到校准不重算下一分钟", moutai, []step{
			{"09:30:01", "快照", 10000, 0, 0},
			{"09:30:55", "快照", 10200, 200, 200},
			{"09:31:01", "快照", 10300, 300, 100},
			{"09:31:02", "上分钟校准", 10100, 10300, 100}, // 末分钟补差 100，另保留下一分钟 100
			{"09:31:04", "快照", 10400, 10400, 200},
		}},
		{"校准领先快照", moutai, []step{
			{"09:30:01", "快照", 10000, 0, 0},
			{"09:30:02", "校准", 10100, 10100, 10100},
			{"09:30:03", "快照", 10200, 10200, 10200}, // 只加 100
		}},
		{"指数额先到，股量仍未知", shIdx, []step{
			{"09:30:00", "校准", 10000, 1000000, -1},
			{"09:30:01", "快照", 10100, 1010000, 0},
			{"09:30:02", "快照", 10200, 1020000, 100},
			{"09:30:03", "校准", 10100, 1020000, 100},
			{"09:30:04", "快照", 10300, 1030000, 200},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, tc.steps[0].at)
			a := &auctionSource{fakeSource: h.tdx}
			h.engine = New(Options{Sources: []Source{a}, Detail: h.detail, Now: h.clock.now, Trading: func(time.Time) bool { return true }})
			k := tc.key
			h.engine.SetInterest(nil, []Key{k})
			days := 0
			for _, st := range tc.steps {
				if st.event == "下周" {
					days = 3
				}
				at := sh(st.at).AddDate(0, 0, days)
				h.clock.set(at)
				switch st.event {
				case "跨界":
					h.pollFocus()
					if q, ok := h.engine.Latest(k); !ok || q.Volume != 100 || a.requests != 2 {
						t.Errorf("昨量 %.0f 应丢弃并重取首笔 100，实际 %.0f，请求 %d 次", st.input, q.Volume, a.requests)
					}
				case "校准", "上分钟校准":
					if st.event == "上分钟校准" {
						at = at.Add(-time.Minute)
					}
					// 为便于手算，假设此前分钟均无成交，全部量在当前分钟。
					raw := make([]RawMinute, MinuteIndex(at)+1)
					raw[len(raw)-1] = RawMinute{Price: 100, Lots: int(st.input / 100)}
					h.engine.series[k].calibrate(raw, at)
				default:
					src := "tdx"
					if st.event == "慢源" {
						src = "tencent"
					}
					q := Quote{Price: 100, Volume: st.input, Amount: st.input * 100, Date: tradingDate(at), Source: src}
					h.engine.ingest(map[Key]Quote{k: q}, true, time.Second)
				}
				s := h.engine.series[k]
				var total float64
				for _, p := range s.minuteEvent(true, nil).Points {
					total += p.Vol
				}
				bar := -1.0
				if b := s.bars["1m"]; b != nil {
					bar = b.V
					if b.T != BarEnd(h.clock.now(), "1m").Unix() {
						t.Errorf("%s K 线落在错误的分钟 %s", st.at, b.Label)
					}
				}
				if total != st.total || bar != st.bar || s.date != tradingDate(at) {
					t.Errorf("%s %s %.0f，分时 %.0f 要 %.0f，1m %.0f 要 %.0f，日期 %s", st.at, st.event, st.input, total, st.total, bar, st.bar, s.date)
				}
			}
		})
	}
}

func TestMinuteDayTrust(t *testing.T) {
	for _, tc := range []struct {
		at      string
		n, want int
		history bool
	}{
		{"09:20:00", 240, 0, false},
		{"09:20:00", 1, 0, false},
		{"09:25:01", 240, 0, false},
		{"09:25:01", 1, 1, false},
		{"10:00:02", 31, 31, false},
		{"10:00:02", 32, 0, false},
		{"12:01:00", 121, 0, false},
		{"13:00:01", 121, 121, false},
		{"15:01:00", 240, 240, false},
		{"09:02:00", 240, 240, true},
	} {
		h := newHarness(t, tc.at)
		h.trading = InSession(h.clock.now())
		h.engine.SetInterest(nil, []Key{moutai})
		wantDate := tradingDate(h.clock.now())
		if tc.history {
			wantDate = "2026-12-10"
		}
		h.engine.ingest(map[Key]Quote{moutai: {Date: wantDate, Source: "tencent", Price: 100}}, h.trading, time.Second)
		h.detail.minute = make([]RawMinute, tc.n)
		for i := range h.detail.minute {
			h.detail.minute[i] = RawMinute{Price: 100, Lots: 1}
		}
		once, err := h.engine.MinuteOnce(t.Context(), moutai)
		h.engine.detailOne(t.Context(), moutai)
		focus, _ := h.engine.MinuteSnapshot(moutai)
		s := h.engine.series[moutai]
		if err != nil || len(once.Points) != tc.want || len(focus.Points) != tc.want || once.Date != wantDate || focus.Date != wantDate || (tc.want == 0 && (s.shares.end[sessionMinutes] != 0 || s.calibrated)) {
			t.Errorf("%s %d 点应取 %s 的 %d 点，REST %s/%d，焦点 %s/%d，基线 %v，错误 %v", tc.at, tc.n, wantDate, tc.want, once.Date, len(once.Points), focus.Date, len(focus.Points), s.shares.end[sessionMinutes], err)
		}
	}
}

// 快照与两次校准覆盖同一组分钟，穷举 5! 种到达顺序。股量和指数金额应各自收敛。
func TestMinuteTotalsAllOrders(t *testing.T) {
	for _, tc := range []struct {
		key  Key
		jump bool
	}{{moutai, false}, {shIdx, false}, {shIdx, true}} {
		key := tc.key
		name := key.Code
		if tc.jump {
			name += "/换源异常"
		}
		t.Run(name, func(t *testing.T) {
			snapshot := func(at string, v float64) func(*series) {
				return func(s *series) {
					q := Quote{Kind: key.Kind, Price: 100, Volume: v, Amount: v * 100, Source: "tdx"}
					if tc.jump && v > 10000 {
						q.Source = "tencent"
						q.Amount += 5e9
					}
					s.apply(q, sh(at))
				}
			}
			events := []func(*series){
				snapshot("09:30:58", 10000),
				snapshot("09:31:01", 10300),
				snapshot("09:32:01", 10600),
				func(s *series) { s.calibrate([]RawMinute{{Price: 100, Lots: 101}}, sh("09:30:59")) },
				func(s *series) {
					s.calibrate([]RawMinute{{Price: 100, Lots: 100}, {Price: 100, Lots: 4}}, sh("09:31:59"))
				},
			}
			order := []int{0, 1, 2, 3, 4}
			var visit func(int)
			visit = func(i int) {
				if i < len(order) {
					for j := i; j < len(order); j++ {
						order[i], order[j] = order[j], order[i]
						visit(i + 1)
						order[i], order[j] = order[j], order[i]
					}
					return
				}
				s := newSeries(key, "2026-12-11")
				for _, j := range order {
					events[j](s)
				}
				points := s.minuteEvent(true, nil).Points
				if len(points) != 3 {
					t.Fatalf("%v 分时点 %v", order, points)
				}
				// 累计取大为 10100、10400、10600 股。指数分时每股 100 元，K 线只看快照股量。
				scale, wantK := 1.0, 200.0
				if key.Kind == KindIndex {
					scale, wantK = 100, 300
				}
				var sum float64
				for j, want := range []float64{10100, 300, 200} {
					sum += points[j].Vol
					if points[j].Vol != want*scale {
						t.Fatalf("顺序 %v，第 %d 分钟 %v 应为 %v", order, j+1, points[j].Vol, want*scale)
					}
				}
				if sum != 10600*scale || s.bars["1m"].V != wantK {
					t.Fatalf("顺序 %v，合计 %v，当前 1m 量 %v", order, sum, s.bars["1m"].V)
				}
			}
			visit(0)
		})
	}
}

type minuteReply struct {
	*fakeDetail
	clock   *fakeClock
	receive time.Time
}

func (d minuteReply) Minute(ctx context.Context, k Key) ([]RawMinute, error) {
	d.clock.set(d.receive)
	return d.fakeDetail.Minute(ctx, k)
}

func TestMinuteLimitAtReceipt(t *testing.T) {
	for _, tc := range []struct {
		start       string
		end         time.Time
		count, want int
	}{
		{"10:00:59", sh("10:01:00"), 32, 32},
		{"10:00:59", sh("10:01:00"), 33, 0},
		{"10:00:59", sh("10:01:00").AddDate(0, 0, 3), 31, 0},
	} {
		for _, focus := range []bool{true, false} {
			h := newHarness(t, tc.start)
			h.detail.minute = make([]RawMinute, tc.count)
			for i := range h.detail.minute {
				h.detail.minute[i] = RawMinute{Price: 100, Lots: 1}
			}
			h.engine.detail = minuteReply{h.detail, h.clock, tc.end}
			var ev MinuteEvent
			if focus {
				h.engine.SetInterest(nil, []Key{moutai})
				h.engine.detailOne(t.Context(), moutai)
				ev, _ = h.engine.MinuteSnapshot(moutai)
			} else {
				var err error
				ev, err = h.engine.MinuteOnce(t.Context(), moutai)
				if err != nil {
					t.Fatal(err)
				}
			}
			if len(ev.Points) != tc.want {
				t.Errorf("焦点 %v，收到于 %v，返回 %d 点，采纳 %d 应为 %d", focus, tc.end, tc.count, len(ev.Points), tc.want)
			}
		}
	}
}
