package quote

import (
	"testing"
	"time"
)

func TestStampedSamplesSharePoll(t *testing.T) {
	h := newHarness(t, "10:00:00")
	defer h.engine.Close()
	h.both(pingan, 10, 1000)
	h.both(moutai, 101, 2000)
	q := h.tencent.board[pingan]
	q.ExchangeTime = true
	h.tencent.board[pingan] = q
	keys := []Key{pingan}
	h.engine.SetInterest([]Key{pingan, moutai}, nil)
	h.pollList()
	if got := h.engine.StampedSamples(keys); len(got) != 0 {
		t.Fatal("接收时间不充当交易所时间", got)
	}
	h.clock.set(h.clock.now().Add(3 * time.Second))
	h.pollList()
	if got := h.engine.StampedSamples(keys); got[pingan].Price != 10 {
		t.Fatal("同价被推送去重时仍要采样", got)
	}
	h.clock.set(h.clock.now().Add(3 * time.Second))
	h.pollList()
	h.clock.set(h.clock.now().Add(time.Minute))
	h.pollList()
	if h.tdx.calls != 3 || h.tencent.calls != 1 {
		t.Fatalf("四轮各一批，停止续期后恢复原顺序，tdx=%d tencent=%d", h.tdx.calls, h.tencent.calls)
	}
	h.engine.SetInterest(nil, nil)
	if got := h.engine.StampedSamples(keys); len(got) != 0 {
		t.Fatal("移除持有后不可复用", got)
	}
}
