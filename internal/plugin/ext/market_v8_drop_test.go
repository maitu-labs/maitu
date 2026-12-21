package ext

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

// v8-G3：events.upcoming 里不合法的条目被丢掉时打一行日志留痕——同一只还有合法条目（NVDA：只丢日期不对的那条）
// 与整只都被丢（MSFT，记进 failed）都要记；同一插件、方法、代码、原因一小时最多一次；只加日志，不改返回。
func TestMarketV8DroppedItemsAreLogged(t *testing.T) {
	cur := fakeClock(t)
	var mu sync.Mutex
	var lines []string
	old := dropLogf
	dropLogf = func(format string, args ...any) {
		mu.Lock()
		lines = append(lines, fmt.Sprintf(format, args...))
		mu.Unlock()
	}
	t.Cleanup(func() {
		dropLogf = old
		dropMu.Lock()
		clear(dropSeen)
		dropMu.Unlock()
	})
	got := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), lines...)
	}
	_, s := v8Plugin(t, "v8_drop_log", allCaps(), nil)
	ctx := t.Context()

	ev, err := s.Events(ctx, "US", []string{"NVDA", "MSFT", "AAPL"})
	if err != nil {
		t.Fatal(err)
	}
	nvda := 0
	for _, e := range ev.Items {
		if e.Symbol == "NVDA" {
			nvda++
		}
	}
	if nvda != 1 || len(ev.Failed) != 1 || ev.Failed[0].Symbol != "MSFT" {
		t.Fatalf("返回不变：NVDA 留一条、MSFT 记失败：%+v", ev)
	}
	if ev.Dropped["NVDA"] == "" || ev.Dropped["MSFT"] == "" || ev.Dropped["AAPL"] != "" {
		t.Fatalf("丢过条目的代码交给调用方（每日同步写进同步状态）：%v", ev.Dropped)
	}
	logs := got()
	has := func(sym, word string) bool {
		for _, l := range logs {
			if strings.Contains(l, "v8_drop_log") && strings.Contains(l, "events.upcoming") && strings.Contains(l, sym) && strings.Contains(l, word) {
				return true
			}
		}
		return false
	}
	if !has("NVDA", "日期") || !has("MSFT", "") {
		t.Fatalf("丢条目应留痕：%q", logs)
	}
	for _, l := range logs {
		if strings.Contains(l, "AAPL") {
			t.Fatalf("AAPL 只是重复一条（去重，不算不合法），不应记：%q", l)
		}
	}
	n := len(logs)
	if _, err := s.Events(ctx, "US", []string{"NVDA", "MSFT"}); err != nil {
		t.Fatal(err)
	}
	if len(got()) != n {
		t.Fatalf("一小时内同一原因不重复记：%q", got())
	}
	*cur = cur.Add(dropEvery + time.Minute)
	if _, err := s.Events(ctx, "US", []string{"NVDA"}); err != nil {
		t.Fatal(err)
	}
	if len(got()) != n+1 {
		t.Fatalf("过了一小时再记一次：%q", got())
	}
}
