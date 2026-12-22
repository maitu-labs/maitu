package web

import (
	"context"
	"fmt"
	"testing"
	"testing/synctest"
	"time"
)

// gateState 加锁读取排队器的内部计数。
func gateState(g *passwordGate) (live, waiting, running, turns int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.live), g.waiting, g.running, len(g.turns)
}

func slowPace() (int, time.Duration) { return 1, loginSlowCheckHold }

// hammer 让 key 这个来源一直发登录请求（每次都输错），没轮到就隔 gateBusyRetry 再来；grants 收到每次轮到的来源。
func hammer(ctx context.Context, g *passwordGate, key string, grants chan<- string) {
	for ctx.Err() == nil {
		if done := g.Acquire(ctx, key); done != nil {
			grants <- key
			done(true)
			continue
		}
		time.Sleep(gateBusyRetry)
	}
}

// 新来源在攻击中途到达，返回它轮到之前别人轮到了几次、等了多久。
func newcomerWait(t *testing.T, sources, requestsEach int) (turns int, waited time.Duration) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		g := newPasswordGate(slowPace)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		grants := make(chan string, 1<<16)
		for i := range sources {
			for range requestsEach {
				go hammer(ctx, g, fmt.Sprintf("attacker-%d", i), grants)
			}
		}
		time.Sleep(20 * time.Second)
		before, start := len(grants), time.Now()
		for {
			if done := g.Acquire(ctx, "owner"); done != nil {
				turns, waited = len(grants)-before, time.Since(start)
				done(false)
				break
			}
			time.Sleep(gateBusyRetry)
		}
		cancel()
		time.Sleep(2 * gateBusyRetry) // 等攻击协程睡醒退出
	})
	return turns, waited
}

// 新设备在有限时间内轮到：最多等“排在前面的来源数”那么多轮，与每个来源发多少请求无关。
func TestGateServesNewcomerWithinOneRound(t *testing.T) {
	const slack = 6 // 没轮到、隔几秒再来的空档里别人用掉的名额
	for _, tc := range []struct{ sources, each int }{{3, 100}, {40, 1}, {40, 10}, {300, 1}} {
		t.Run(fmt.Sprintf("%dx%d", tc.sources, tc.each), func(t *testing.T) {
			turns, waited := newcomerWait(t, tc.sources, tc.each)
			t.Logf("等了 %d 轮、%v", turns, waited)
			if turns > tc.sources+slack {
				t.Fatalf("newcomer waited %d turns behind %d sources", turns, tc.sources)
			}
			if limit := time.Duration(tc.sources+slack) * loginSlowCheckHold; waited > limit {
				t.Fatalf("newcomer waited %v, want at most %v", waited, limit)
			}
		})
	}
}

// 放慢时的总速度与来源数、请求数无关：每次至少占名额半秒，且只有 1 个名额。
func TestGateCapsSiteWideRate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := newPasswordGate(slowPace)
		ctx, cancel := context.WithCancel(t.Context())
		grants := make(chan string, 1<<16)
		for i := range 500 {
			go hammer(ctx, g, fmt.Sprintf("attacker-%d", i), grants)
		}
		const span = time.Minute
		time.Sleep(span)
		if n, limit := len(grants), int(span/loginSlowCheckHold)+1; n > limit || n < limit-5 {
			t.Fatalf("%d checks in %v, want about %d", n, span, limit)
		}
		cancel()
		time.Sleep(2 * gateBusyRetry) // 等攻击协程睡醒退出
	})
}

// 进入放慢后，已经在算的几次算完之前不再放新的，之后只剩 1 个名额。
func TestGateShrinksWhenSlowing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		slow := false
		g := newPasswordGate(func() (int, time.Duration) {
			if slow {
				return slowPace()
			}
			return 2, 0
		})
		a, b := g.Acquire(t.Context(), "a"), g.Acquire(t.Context(), "b")
		if a == nil || b == nil {
			t.Fatal("two slots expected")
		}
		slow = true
		start, waited := time.Now(), make(chan time.Duration, 1)
		go func() {
			done := g.Acquire(t.Context(), "c")
			waited <- time.Since(start)
			done(false)
		}()
		synctest.Wait()
		a(false)
		b(false)
		if d := <-waited; d != loginSlowCheckHold {
			t.Fatalf("third check started after %v", d)
		}
	})
}

// 等候区满时：排得更靠后的来源让位；让位和等太久的都保留位置，再来时接着排。
func TestGateKeepsPlaceAcrossRetries(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := newPasswordGate(steadyPace(1))
		g.maxWaiting, g.maxWait = 1, 5*time.Second
		hold := g.Acquire(t.Context(), "holder")
		if g.Acquire(t.Context(), "first") != nil { // 等太久
			t.Fatal("slot was not held")
		}
		order := make(chan string, 2)
		wait := func(key string) {
			for {
				if done := g.Acquire(t.Context(), key); done != nil {
					order <- key
					done(false)
					return
				}
				time.Sleep(time.Second)
			}
		}
		go wait("second")
		synctest.Wait()
		go wait("first") // 位置比 second 早，挤掉它
		synctest.Wait()
		hold(false)
		if a, b := <-order, <-order; a != "first" || b != "second" {
			t.Fatalf("served %s then %s", a, b)
		}
		time.Sleep(gatePlaceTTL + time.Second)
		if live, waiting, running, _ := gateState(g); live != 0 || waiting != 0 || running != 0 {
			t.Fatalf("leaked state: %d live, %d waiting, %d running", live, waiting, running)
		}
		g.Acquire(t.Context(), "later")(false)
		if _, _, _, turns := gateState(g); turns != 1 {
			t.Fatalf("%d stale turns kept", turns)
		}
	})
}

// 请求断开时：等着的直接退出；恰好轮到的把名额交还，不会漏掉。
func TestGateReturnsSlotOnCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := newPasswordGate(slowPace)
		canceled, cancel := context.WithCancel(t.Context())
		cancel()
		for range 200 {
			if g.Acquire(canceled, "gone") != nil {
				t.Fatal("a canceled request got a slot")
			}
		}
		start := time.Now()
		done := g.Acquire(t.Context(), "next")
		if _, waiting, running, _ := gateState(g); done == nil || time.Since(start) != 0 || running != 1 || waiting != 0 {
			t.Fatalf("slot leaked: running=%d waiting=%d", running, waiting)
		}
		done(false)
	})
}
