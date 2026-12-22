package web

import (
	"context"
	"runtime"
	"sync"
	"time"
)

const (
	loginSlowCheckHold = 500 * time.Millisecond // 放慢期间每次校验至少占用名额多久
	gateMaxWaiting     = 64                     // 同时等着的请求上限
	gateMaxWait        = 15 * time.Second       // 一次请求最长等多久；要小于前端的 30 秒超时
	gateBusyRetry      = 2 * time.Second        // 没轮到时建议多久后再来
	gatePlaceTTL       = 30 * time.Second       // 没轮到的来源多久不再来，排队位置就作废
	gateRepeatDelay    = 5 * time.Minute        // 刚校验失败过的来源再来时，排在晚这么久才到的新来源的位置
	gateMaxTurns       = 10000                  // 最多记住多少个来源的排队位置
)

// loginSlots 是平时登录校验的并发上限：最多占一半的核，且不超过 2 个。
func loginSlots() int { return max(1, min(2, runtime.GOMAXPROCS(0)/2)) }

// passwordGate 限制 bcrypt 校验的并发与速度，并在等待的来源之间公平轮转。
//
// 按来源排队，而不是按请求：每个来源一次只轮到一个请求，轮到之后回到队尾，所以一个来源发再多请求也只占一份。
// 等候区满时，发得最多的来源或排得最靠后的来源让位；没轮到的来源保留位置（gatePlaceTTL 内再来就接着排），
// 因此有 K 个来源排在前面时，新来源最多等 K 轮，不会被先到的人一直挡住。
type passwordGate struct {
	// pace 返回当前的名额数，以及每次校验至少占用名额多久（0 表示算完就放）。
	pace       func() (slots int, hold time.Duration)
	maxWaiting int
	maxWait    time.Duration

	mu        sync.Mutex
	running   int
	waiting   int
	turns     map[string]*gateTurn // 记住位置的全部来源
	live      map[string]*gateTurn // 其中有请求正在等的
	nextSweep time.Time
}

type gateTurn struct {
	key     string
	order   time.Time   // 排队位置，越早越先轮到
	seen    time.Time   // 最近一次来的时间
	failed  time.Time   // 最近一次校验失败的时间
	waiters []chan bool // true = 轮到，false = 让位；都带 1 个缓冲，持锁发送不会阻塞
}

func newPasswordGate(pace func() (int, time.Duration)) *passwordGate {
	return &passwordGate{pace: pace, maxWaiting: gateMaxWaiting, maxWait: gateMaxWait,
		turns: map[string]*gateTurn{}, live: map[string]*gateTurn{}}
}

// steadyPace 是不受全站放慢影响的固定名额。
func steadyPace(slots int) func() (int, time.Duration) {
	return func() (int, time.Duration) { return slots, 0 }
}

// Acquire 按来源排队取得一个校验名额。轮到时返回 done，校验完必须调用一次；
// 没轮到（要让位、等太久、请求已断开）时返回 nil。
func (g *passwordGate) Acquire(ctx context.Context, key string) (done func(failed bool)) {
	w := make(chan bool, 1)
	g.mu.Lock()
	t := g.join(key, w, time.Now())
	if t == nil {
		g.mu.Unlock()
		return nil
	}
	g.dispatch(time.Now())
	g.mu.Unlock()

	timer := time.NewTimer(g.maxWait)
	defer timer.Stop()
	granted := false
	select {
	case granted = <-w:
	case <-timer.C:
		granted = g.leave(t, w)
	case <-ctx.Done():
		granted = g.leave(t, w)
	}
	if !granted {
		return nil
	}
	if ctx.Err() != nil { // 轮到的同时请求断开：名额没用上，马上让给下一个
		g.free()
		return nil
	}
	start := time.Now()
	return func(failed bool) {
		g.mu.Lock()
		if failed {
			g.turn(key).failed = time.Now()
		}
		_, hold := g.pace()
		g.mu.Unlock()
		// 占满最短时间再放，但不让请求本身等。
		if left := hold - time.Since(start); left > 0 {
			time.AfterFunc(left, g.free)
		} else {
			g.free()
		}
	}
}

// turn 取得来源的记录，没有就新建。
func (g *passwordGate) turn(key string) *gateTurn {
	t := g.turns[key]
	if t == nil {
		t = &gateTurn{key: key}
		g.turns[key] = t
	}
	return t
}

// join 让请求进入等候区；返回 nil 表示现在进不去（位置已经记下，除非记录也满了）。
func (g *passwordGate) join(key string, w chan bool, now time.Time) *gateTurn {
	g.sweep(now)
	if g.turns[key] == nil && len(g.turns) >= gateMaxTurns {
		return nil
	}
	t := g.turn(key)
	if len(t.waiters) == 0 && (t.order.IsZero() || now.Sub(t.seen) > gatePlaceTTL) {
		t.order = now
		if now.Sub(t.failed) < gateRepeatDelay {
			t.order = now.Add(gateRepeatDelay)
		}
	}
	t.seen = now
	if g.waiting >= g.maxWaiting && !g.makeRoom(t) {
		return nil
	}
	t.waiters = append(t.waiters, w)
	g.live[key] = t
	g.waiting++
	return t
}

// makeRoom 在等候区满时为 t 腾一个位置：先让请求最多的来源退一个，否则让排在 t 后面的来源退；都没有就不腾。
func (g *passwordGate) makeRoom(t *gateTurn) bool {
	var most, last *gateTurn
	for _, v := range g.live {
		if most == nil || len(v.waiters) > len(most.waiters) {
			most = v
		}
		if last == nil || v.order.After(last.order) {
			last = v
		}
	}
	victim := most
	if most == nil || len(most.waiters) <= len(t.waiters)+1 {
		if victim = last; last == nil || len(t.waiters) > 0 || !last.order.After(t.order) {
			return false
		}
	}
	w := victim.waiters[len(victim.waiters)-1]
	g.remove(victim, len(victim.waiters)-1)
	w <- false
	return true
}

func (g *passwordGate) remove(t *gateTurn, i int) {
	t.waiters = append(t.waiters[:i], t.waiters[i+1:]...)
	g.waiting--
	if len(t.waiters) == 0 {
		delete(g.live, t.key)
	}
}

// dispatch 把空出来的名额发给排在最前面的来源。
func (g *passwordGate) dispatch(now time.Time) {
	slots, _ := g.pace()
	for g.running < slots && len(g.live) > 0 {
		var next *gateTurn
		for _, t := range g.live {
			if next == nil || t.order.Before(next.order) {
				next = t
			}
		}
		w := next.waiters[0]
		g.remove(next, 0)
		// 轮到之后回到队尾：还有请求在等的排到新来源后面，没有的下次来重新排。
		next.order = time.Time{}
		if len(next.waiters) > 0 {
			next.order = now.Add(gateRepeatDelay)
		}
		g.running++
		w <- true
	}
}

// leave 退出等候；如果已经轮到（或已经让位），以那个结果为准。
func (g *passwordGate) leave(t *gateTurn, w chan bool) (granted bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for i, v := range t.waiters {
		if v == w {
			g.remove(t, i)
			t.seen = time.Now()
			return false
		}
	}
	return <-w
}

func (g *passwordGate) free() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.running--
	g.dispatch(time.Now())
}

// sweep 清掉既没有位置也不用再记失败的来源。
func (g *passwordGate) sweep(now time.Time) {
	if now.Before(g.nextSweep) {
		return
	}
	for k, t := range g.turns {
		if len(t.waiters) == 0 && now.Sub(t.seen) > gatePlaceTTL && now.Sub(t.failed) >= gateRepeatDelay {
			delete(g.turns, k)
		}
	}
	g.nextSweep = now.Add(gatePlaceTTL / 3)
}
