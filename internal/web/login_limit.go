package web

import (
	"net/netip"
	"strings"
	"sync"
	"time"
)

// 登录失败的限制分三层，任何一层都不会因为“别处有人在试口令”而拒绝一个新来源的第一次尝试：
//
//   - 单个来源（IPv6 按 /64 归并）：每个窗口最多 loginMaxFails 次失败，超出后等到窗口结束。
//   - 单个 IPv6 /48：每个窗口最多 loginMaxNetFails 次失败。/48 很容易免费拿到，里面有 65536 个 /64，只按 /64 限制等于没限。
//   - 全站：失败多时只放慢（同一来源两次尝试至少间隔 loginSlowGap），不锁定。
//
// 全站试口令的总速度与 bcrypt 的开销由 passwordGate 限制：放慢期间每秒最多约 2 次，来源之间公平轮转。
// 登录成功过的设备（见 login_device.go）排队走优先名额，但单个来源与 /48 的限制照旧。
const (
	loginMaxFails      = 5
	loginMaxNetFails   = 30
	loginWindow        = time.Minute
	loginSlowThreshold = 30              // 全站每个窗口失败达到这么多次就开始放慢
	loginSlowHold      = 5 * time.Minute // 最后一次达到阈值之后继续放慢多久
	loginSlowGap       = 30 * time.Second
)

// limitReason 说明一次尝试为什么要等，原样返回给前端（reason 字段）。
type limitReason string

const (
	limitNone    limitReason = ""
	limitSource  limitReason = "source"  // 这个来源（或这台设备）输错太多次
	limitNetwork limitReason = "network" // 所在 IPv6 /48 输错太多次
	limitSlow    limitReason = "slow"    // 全站失败多，已放慢
	limitBusy    limitReason = "busy"    // 正在校验的请求太多，没有轮到（不计失败）
)

type failedAttempts struct {
	count int
	until time.Time // 窗口结束时间
	last  time.Time // 最近一次尝试
}

func (a failedAttempts) record(now time.Time) failedAttempts {
	if !now.Before(a.until) {
		a = failedAttempts{until: now.Add(loginWindow)}
	}
	a.count++
	a.last = now
	return a
}

// loginSource 是限制所用的来源：key 归并后的来源；network 仅 IPv6 有值；
// exempt 为 true 时（回环直连、已登录后的二次确认）不计入全站失败，也不受全站放慢影响；
// known 为 true 时（登录成功过的设备）计入全站失败，但不要求两次尝试隔开 loginSlowGap。
type loginSource struct {
	key     string
	network string
	exempt  bool
	known   bool
}

// newLoginSource 归一来源地址：IPv4 映射的 IPv6 还原成 IPv4，去掉 zone，IPv6 按 /64 归并。
func newLoginSource(ip string, exempt bool) loginSource {
	src := loginSource{key: ip, exempt: exempt}
	addr, err := netip.ParseAddr(strings.Trim(ip, "[]"))
	if err != nil {
		return src
	}
	addr = addr.Unmap().WithZone("")
	src.key = addr.String()
	if addr.Is4() || addr.IsLoopback() {
		return src
	}
	src.key = netip.PrefixFrom(addr, 64).Masked().String()
	src.network = netip.PrefixFrom(addr, 48).Masked().String()
	return src
}

// loginTicket 是 Reserve 预记的一次失败，凭它撤销；窗口已经翻篇时撤销不影响新窗口。
type loginTicket struct {
	src       loginSource
	srcUntil  time.Time
	netUntil  time.Time
	siteUntil time.Time
	prevLast  time.Time
}

// loginLimiter 限制来源与全站的失败次数，按窗口清理过期来源。
// 记录数受 passwordGate 约束：没轮到校验的尝试会撤销预记，留下的都真正算过一次 bcrypt。
type loginLimiter struct {
	mu        sync.Mutex
	fails     map[string]failedAttempts
	networks  map[string]failedAttempts
	site      failedAttempts
	slowUntil time.Time
	nextSweep time.Time
}

func newLoginLimiter() *loginLimiter {
	return &loginLimiter{fails: map[string]failedAttempts{}, networks: map[string]failedAttempts{}}
}

func (l *loginLimiter) sweep(now time.Time) {
	if now.Before(l.nextSweep) {
		return
	}
	for _, m := range []map[string]failedAttempts{l.fails, l.networks} {
		for k, a := range m {
			if !now.Before(a.until) {
				delete(m, k)
			}
		}
	}
	l.nextSweep = now.Add(loginWindow)
}

// Check 返回该来源现在是否要等、等多久、为什么（只读，不计数）。
func (l *loginLimiter) Check(src loginSource, now time.Time) (limitReason, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.checkLocked(src, now)
}

func (l *loginLimiter) checkLocked(src loginSource, now time.Time) (limitReason, time.Duration) {
	reason, left := limitNone, time.Duration(0)
	wait := func(r limitReason, d time.Duration) {
		if d > left {
			reason, left = r, d
		}
	}
	a := l.fails[src.key]
	if a.count >= loginMaxFails {
		wait(limitSource, a.until.Sub(now))
	}
	if src.network != "" {
		if n := l.networks[src.network]; n.count >= loginMaxNetFails {
			wait(limitNetwork, n.until.Sub(now))
		}
	}
	// 只约束窗口内已经失败过的来源：没有失败记录的来源随时可以试一次。
	if !src.exempt && !src.known && now.Before(l.slowUntil) && a.count > 0 && now.Before(a.until) {
		wait(limitSlow, a.last.Add(loginSlowGap).Sub(now))
	}
	return reason, left
}

// Slow 返回全站是否正在放慢。
func (l *loginLimiter) Slow(now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return now.Before(l.slowUntil)
}

// Reserve 在校验口令之前原子地“检查是否要等 + 预记一次失败”，杜绝并发请求同时越过检查。
// 口令正确后调用 Release，错误时调用 Fail；没有真正校验（没排到名额）时调用 Refund。
func (l *loginLimiter) Reserve(src loginSource, now time.Time) (loginTicket, limitReason, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.sweep(now)
	if reason, left := l.checkLocked(src, now); reason != limitNone {
		return loginTicket{}, reason, left
	}
	t := loginTicket{src: src, prevLast: l.fails[src.key].last}
	a := l.fails[src.key].record(now)
	l.fails[src.key], t.srcUntil = a, a.until
	if src.network != "" {
		n := l.networks[src.network].record(now)
		l.networks[src.network], t.netUntil = n, n.until
	}
	if !src.exempt {
		l.site = l.site.record(now)
		t.siteUntil = l.site.until
	}
	return t, limitNone, 0
}

// Fail 确认这次预记是口令错误。全站失败达到阈值时开始（或延长）放慢；返回是否刚刚从正常变为放慢。
// 只在确认失败时判断：口令正确或没排到名额的尝试不会让全站放慢。
func (l *loginLimiter) Fail(t loginTicket, now time.Time) (slowStarted bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if t.src.exempt || l.site.count < loginSlowThreshold {
		return false
	}
	slowStarted = !now.Before(l.slowUntil)
	l.slowUntil = now.Add(loginSlowHold)
	return slowStarted
}

// Release 在口令正确后清空该来源的失败记录，并从网段与全站计数里退回这一次。
func (l *loginLimiter) Release(t loginTicket) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.fails, t.src.key)
	l.giveBackShared(t)
}

// Refund 撤销没有真正校验口令的那次预记，该来源之前的失败记录保留。
func (l *loginLimiter) Refund(t loginTicket) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if a, ok := l.fails[t.src.key]; ok && a.until.Equal(t.srcUntil) {
		if a.count--; a.count <= 0 {
			delete(l.fails, t.src.key)
		} else {
			a.last = t.prevLast
			l.fails[t.src.key] = a
		}
	}
	l.giveBackShared(t)
}

func (l *loginLimiter) giveBackShared(t loginTicket) {
	if n, ok := l.networks[t.src.network]; ok && n.count > 0 && n.until.Equal(t.netUntil) {
		n.count--
		l.networks[t.src.network] = n
	}
	if !t.src.exempt && l.site.count > 0 && l.site.until.Equal(t.siteUntil) {
		l.site.count--
	}
}
