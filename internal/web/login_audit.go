package web

import (
	"context"
	"log"
	"sync"
	"time"
)

// loginAuditEvery 是失败汇总写入操作记录的最短间隔。操作记录只追加，不能每次失败写一行，否则外人能刷库、
// 也会把其他记录挤出“最近 100 条”。
const loginAuditEvery = 30 * time.Minute

// loginAuditMaxSources 是一条汇总里最多分别计数的来源数。
const loginAuditMaxSources = 2000

// loginAudit 汇总口令校验失败，写成一条 auth.login_failed 操作记录：
// 全站开始放慢时立即写、之后每 loginAuditEvery 写一次、管理员打开操作记录时与关停时补写。
type loginAudit struct {
	mu        sync.Mutex
	timer     *time.Timer
	closed    bool
	lastWrite time.Time
	tally     loginTally
}

type loginTally struct {
	since    time.Time
	failures int            // 登录口令错误
	reauth   int            // 已登录后的二次确认口令错误
	blocked  int            // 被限制拦下，没有校验口令
	busy     int            // 没排到校验名额
	slowed   bool           // 期间全站放慢过
	sources  map[string]int // 来源 → 失败与被拦次数
}

type loginEvent int

const (
	loginFailed loginEvent = iota
	reauthFailed
	loginBlocked
	loginBusy
)

func (s *Server) noteLogin(ev loginEvent, source string, now time.Time) {
	slow := s.limiter.Slow(now)
	a := &s.loginAudit
	a.mu.Lock()
	defer a.mu.Unlock()
	t := &a.tally
	t.slowed = t.slowed || slow // 放慢跨越多条汇总时，每一条都要写明
	if t.sources == nil {
		t.since, t.sources = now, map[string]int{}
	}
	switch ev {
	case loginFailed:
		t.failures++
	case reauthFailed:
		t.reauth++
	case loginBlocked:
		t.blocked++
	case loginBusy:
		t.busy++
	}
	if _, seen := t.sources[source]; seen || len(t.sources) < loginAuditMaxSources {
		t.sources[source]++
	}
	if a.timer == nil && !a.closed {
		a.timer = time.AfterFunc(loginAuditEvery, func() {
			s.doBackground(s.flushLoginAudit)
		})
	}
}

// noteLoginSlowed 记下全站开始放慢；距上次写入足够久时立即写一条，让主人尽快看到。
func (s *Server) noteLoginSlowed(ctx context.Context, now time.Time) {
	log.Printf("登录失败次数过多，已放慢登录：同一来源两次尝试至少间隔 %d 秒", int(loginSlowGap.Seconds()))
	a := &s.loginAudit
	a.mu.Lock()
	due := a.lastWrite.IsZero() || now.Sub(a.lastWrite) >= loginAuditEvery
	a.mu.Unlock()
	if due {
		s.flushLoginAudit(ctx)
	}
}

// flushLoginAudit 把累计的失败写成一条操作记录；没有失败时什么也不做。
func (s *Server) flushLoginAudit(ctx context.Context) {
	a := &s.loginAudit
	a.mu.Lock()
	t := a.tally
	a.tally = loginTally{}
	if a.timer != nil {
		a.timer.Stop()
		a.timer = nil
	}
	if t.sources != nil {
		a.lastWrite = s.now()
	}
	a.mu.Unlock()
	if t.sources == nil {
		return
	}
	top, topCount := "", 0
	for src, n := range t.sources {
		if n > topCount || n == topCount && src < top {
			top, topCount = src, n
		}
	}
	_ = s.store.AddAudit(context.WithoutCancel(ctx), "system", "auth.login_failed", "login", map[string]any{
		"failures": t.failures, "reauthFailures": t.reauth, "blocked": t.blocked, "busy": t.busy,
		"sources": len(t.sources), "topSource": top, "topCount": topCount,
		"slowed": t.slowed, "since": t.since.UTC().Format(time.RFC3339),
	}, s.now())
}

// closeLoginAudit 在关停时补写最后一段汇总，并不再启动定时器。
func (s *Server) closeLoginAudit() {
	s.loginAudit.mu.Lock()
	s.loginAudit.closed = true
	s.loginAudit.mu.Unlock()
	s.flushLoginAudit(context.Background())
}
