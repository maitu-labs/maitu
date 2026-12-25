package quote

import (
	"testing"
	"time"
)

// 同一主题距上次写出满 250ms 立即写；窗口内再来的合并，到期写出最新值。不同主题互不等待。
func TestCoalescerPerTopicThrottle(t *testing.T) {
	var c Coalescer
	t0 := sh("10:00:00")
	c.Add(Outgoing{Topic: "quote:stock:600519", Event: EventQuote, Data: Quote{Price: 1}}, t0)
	if out := c.Drain(t0); len(out) != 1 {
		t.Fatalf("leading edge must write immediately: %d", len(out))
	}
	c.Add(Outgoing{Topic: "quote:stock:000001", Event: EventQuote, Data: Quote{Price: 10}}, t0)
	if out := c.Drain(t0); len(out) != 1 {
		t.Fatal("another topic must not wait for the first one")
	}
	t1 := t0.Add(100 * time.Millisecond)
	c.Add(Outgoing{Topic: "quote:stock:600519", Event: EventQuote, Data: Quote{Price: 2}}, t1)
	c.Add(Outgoing{Topic: "quote:stock:600519", Event: EventQuote, Data: Quote{Price: 3}}, t1)
	if out := c.Drain(t1); len(out) != 0 {
		t.Fatalf("within window must wait: %d", len(out))
	}
	if w := c.Wait(t1); w != 150*time.Millisecond {
		t.Fatalf("wait %v", w)
	}
	out := c.Drain(t0.Add(250 * time.Millisecond))
	if len(out) != 1 || out[0].Data.(Quote).Price != 3 {
		t.Fatalf("merged to latest: %+v", out)
	}
	if c.Wait(t1) != -1 {
		t.Fatal("nothing pending")
	}
}

func TestMergeEventKeepsRolloverTicksAndMinutes(t *testing.T) {
	closed := &Bar{T: 60, C: 9}
	merged := mergeEvent(BarEvent{Bar: Bar{T: 120, C: 10}, Closed: closed}, BarEvent{Bar: Bar{T: 120, C: 11}}).(BarEvent)
	if merged.Closed == nil || merged.Closed.C != 9 || merged.Bar.C != 11 {
		t.Fatalf("rollover lost: %+v", merged)
	}
	ticks := mergeEvent(TickEvent{Last: 2, Ticks: []Tick{{ID: 1}, {ID: 2}}}, TickEvent{Last: 3, Gap: true, Ticks: []Tick{{ID: 3}}}).(TickEvent)
	if len(ticks.Ticks) != 3 || ticks.Last != 3 || !ticks.Gap {
		t.Fatalf("ticks must append: %+v", ticks)
	}
	minute := mergeEvent(MinuteEvent{Seq: 1, Points: []MinutePoint{{I: 5, Price: 1}}}, MinuteEvent{Seq: 2, Points: []MinutePoint{{I: 5, Price: 2}, {I: 6, Price: 3}}}).(MinuteEvent)
	if len(minute.Points) != 2 || minute.Points[0].Price != 2 || minute.Seq != 2 {
		t.Fatalf("minute merge: %+v", minute)
	}
	full := mergeEvent(MinuteEvent{Points: []MinutePoint{{I: 1}}}, MinuteEvent{Full: true, Points: []MinutePoint{{I: 0}, {I: 1}, {I: 2}}}).(MinuteEvent)
	if !full.Full || len(full.Points) != 3 {
		t.Fatalf("full replaces: %+v", full)
	}
}

// 增量模式：第一笔全量带 full:true；之后只带变化的字段与 kind/code/seq/recvAt/feed。
func TestDeltaStateEncode(t *testing.T) {
	var d DeltaState
	q := Quote{Kind: "stock", Code: "600519", Name: "贵州茅台", Price: 1500, PreClose: 1490, Volume: 100, Seq: 1, RecvAt: 1000, Feed: "live",
		Bids: []Level{{Price: 1499.9, Vol: 3}}}
	first := d.Encode("quote:stock:600519", q)
	if first["full"] != true || first["name"] != "贵州茅台" || first["price"] != 1500.0 {
		t.Fatalf("first must be full: %v", first)
	}
	q.Price, q.Seq, q.RecvAt = 1501, 2, 4000
	next := d.Encode("quote:stock:600519", q)
	if _, ok := next["name"]; ok {
		t.Fatalf("unchanged name must not be sent: %v", next)
	}
	if _, ok := next["bids"]; ok {
		t.Fatalf("unchanged book must not be sent: %v", next)
	}
	if next["price"] != 1501.0 || next["seq"] != 2.0 || next["code"] != "600519" || next["recvAt"] != 4000.0 || next["full"] != nil {
		t.Fatalf("delta: %v", next)
	}
	q.Bids = nil
	if d := d.Encode("quote:stock:600519", q); d["bids"] == nil {
		t.Fatalf("cleared book must be sent as empty list: %v", d)
	}
}

func TestParseTencentBatch(t *testing.T) {
	fields := func(code, price, vol, stamp string) string {
		f := make([]string, 50)
		for i := range f {
			f[i] = "0"
		}
		f[1], f[2], f[3], f[4], f[5], f[6] = "名称", code, price, "100.00", "99.00", vol
		f[9], f[10], f[19], f[20] = "100.99", "12", "101.01", "7"
		f[30], f[33], f[34], f[35], f[37] = stamp, "102.00", "98.00", price+"/"+vol+"/123456789", "12345"
		return "\"" + joinTilde(f) + "\""
	}
	body := "v_sh600519=" + fields("600519", "101.00", "1000", "20261211100543") + ";\n" +
		"v_sh688981=" + fields("688981", "50.00", "123456", "20261211100543") + ";\n" +
		"v_sh000001=" + fields("000001", "3300.00", "500", "20261211100543") + ";\n" +
		"v_pv_none_match=\"1\";\n"
	lookup := map[string][]Key{"sh600519": {moutai}, "sh688981": {{KindStock, "688981"}}, "sh000001": {shIdx}}
	out := ParseTencentBatch(body, lookup, sh("10:05:44"))
	if len(out) != 3 {
		t.Fatalf("parsed %d", len(out))
	}
	m := out[moutai]
	if m.Volume != 100000 || m.Time != "2026-12-11 10:05:43" || m.Amount != 123456789 || len(m.Bids) != 1 || m.Bids[0].Vol != 12 || m.Change != 1 {
		t.Fatalf("moutai: %+v", m)
	}
	if out[Key{KindStock, "688981"}].Volume != 123456 {
		t.Fatal("科创板腾讯成交量单位是股，不能再乘 100")
	}
	if idx := out[shIdx]; idx.Bids != nil || idx.Asks != nil || idx.Kind != KindIndex {
		t.Fatalf("index must not carry a book: %+v", idx)
	}
}

func joinTilde(f []string) string {
	s := ""
	for i, x := range f {
		if i > 0 {
			s += "~"
		}
		s += x
	}
	return s
}

// v4 P1：连接内退订后 Forget，再订阅时第一笔重新按全量推送。
func TestDeltaStateForget(t *testing.T) {
	var d DeltaState
	d.Forget("quote:stock:600519") // 空状态上调用不出错
	q := Quote{Kind: "stock", Code: "600519", Name: "贵州茅台", Price: 1500, Seq: 1}
	d.Encode("quote:stock:600519", q)
	q.Seq = 2
	if again := d.Encode("quote:stock:600519", q); again["full"] != nil {
		t.Fatalf("second encode must be a delta: %v", again)
	}
	d.Forget("quote:stock:600519")
	q.Seq = 3
	if after := d.Encode("quote:stock:600519", q); after["full"] != true || after["name"] != "贵州茅台" {
		t.Fatalf("after Forget the next encode must be full: %v", after)
	}
}

func TestTencentExchangeClock(t *testing.T) {
	lookup := map[string][]Key{"sh600519": {moutai}}
	for _, stamp := range []string{"", "broken", "20261211099601", "20261210093100"} {
		fields := make([]string, 38)
		fields[3], fields[4], fields[6], fields[30] = "10", "9.50", "500", stamp
		out := ParseTencentBatch("v_sh600519=\""+joinTilde(fields)+"\";", lookup, sh("09:31:00"))
		if stamp != "20261210093100" {
			if _, ok := out[moutai]; ok {
				t.Errorf("bad source time %q was accepted: %+v", stamp, out[moutai])
			}
			continue
		}
		var d DeltaState
		q := out[moutai]
		if q.Time != "2026-12-10 09:31:00" || d.Encode("quote", q)["exchangeTime"] != true {
			t.Errorf("source time not preserved: %+v", q)
		}
		if d.Encode("quote", Quote{Source: "tdx"})["exchangeTime"] != false {
			t.Error("switch to an unstamped source must clear the flag in a delta")
		}
	}
}
