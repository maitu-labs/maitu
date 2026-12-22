package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"market-thermometer/internal/store"
)

const (
	rightLogin = `{"password":"correct-horse"}`
	wrongLogin = `{"password":"wrong-password"}`
)

// limitServer 返回可注入时钟的服务；tick 推进时间。
func limitServer(t *testing.T, opt Options) (s *Server, h http.Handler, st *store.Store, tick func(time.Duration)) {
	t.Helper()
	hash, err := bcrypt.GenerateFromPassword([]byte("correct-horse"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	opt.PasswordHash = string(hash)
	st = wp3Store(t)
	s = New(opt, st, nil, nil)
	s.loginHold = time.Millisecond
	var offset atomic.Int64
	base := time.Now()
	s.now = func() time.Time { return base.Add(time.Duration(offset.Load())) }
	t.Cleanup(s.closeLoginAudit)
	return s, s.Handler(), st, func(d time.Duration) { offset.Add(int64(d)) }
}

func loginFrom(h http.Handler, ip, body string) *httptest.ResponseRecorder {
	remote := ip + ":7000"
	if strings.Contains(ip, ":") {
		remote = "[" + ip + "]:7000"
	}
	return wp3Request(h, http.MethodPost, "/api/auth/login", body, remote, nil)
}

type waitBody struct {
	Error         string `json:"error"`
	Reason        string `json:"reason"`
	RetryAfterSec int    `json:"retryAfterSec"`
}

func parseWait(t *testing.T, w *httptest.ResponseRecorder) waitBody {
	t.Helper()
	var b waitBody
	if err := json.Unmarshal(w.Body.Bytes(), &b); err != nil {
		t.Fatalf("%v: %s", err, w.Body)
	}
	return b
}

// attack 让 sources 个不同来源各输错 loginMaxFails 次，返回真正校验过口令的次数。
func attack(h http.Handler, sources int) (checked int) {
	for i := range sources {
		for range loginMaxFails {
			if loginFrom(h, fmt.Sprintf("198.51.100.%d", i+1), wrongLogin).Code == http.StatusUnauthorized {
				checked++
			}
		}
	}
	return checked
}

// 审计发现的场景：多来源持续失败时，主人在新来源上用正确口令仍能立即登录，旧会话不受影响。
func TestMultiSourceAttackDoesNotLockOutAdmin(t *testing.T) {
	s, h, _, tick := limitServer(t, Options{})
	session := loginFrom(h, "203.0.113.50", rightLogin).Result().Cookies()
	for round := range 8 {
		if checked := attack(h, 40); checked < loginSlowThreshold && round == 0 {
			t.Fatalf("attack only reached %d checks", checked)
		}
		if !s.now().Before(s.limiter.slowUntil) {
			t.Fatal("attack did not slow the site down")
		}
		if w := loginFrom(h, fmt.Sprintf("203.0.113.%d", 100+round), rightLogin); w.Code != http.StatusOK {
			t.Fatalf("round %d: correct password from a new source = %d %s", round, w.Code, w.Body)
		}
		if w := do(h, http.MethodGet, "/api/auth/me", "", session, ""); w.Code != http.StatusOK {
			t.Fatalf("round %d: existing session = %d", round, w.Code)
		}
		tick(20 * time.Second)
	}
}

// 放慢期间：输错一次要隔 loginSlowGap 再试，时间到了正确口令可用；放慢会自动结束。
func TestSlowModeSpacesOutRetries(t *testing.T) {
	_, h, _, tick := limitServer(t, Options{})
	attack(h, 10)
	const ip = "203.0.113.60"
	w := loginFrom(h, ip, wrongLogin)
	b := parseWait(t, w)
	if w.Code != http.StatusUnauthorized || b.Reason != "slow" || b.RetryAfterSec != 30 || !strings.Contains(b.Error, "口令错误") || !strings.Contains(b.Error, "30 秒后再试") {
		t.Fatalf("wrong password in slow mode = %d %+v", w.Code, b)
	}
	tick(10 * time.Second)
	w = loginFrom(h, ip, rightLogin)
	b = parseWait(t, w)
	if w.Code != http.StatusTooManyRequests || b.Reason != "slow" || b.RetryAfterSec != 20 || w.Header().Get("Retry-After") != "20" || !strings.Contains(b.Error, "已放慢登录") {
		t.Fatalf("retry too early = %d %+v", w.Code, b)
	}
	tick(20 * time.Second)
	if w := loginFrom(h, ip, rightLogin); w.Code != http.StatusOK {
		t.Fatalf("retry after the gap = %d %s", w.Code, w.Body)
	}
	tick(loginSlowHold + time.Second)
	for i := range 2 {
		if b := parseWait(t, loginFrom(h, ip, wrongLogin)); b.Error != "口令错误" || b.Reason != "" {
			t.Fatalf("attempt %d after slow mode ended = %+v", i, b)
		}
	}
}

func TestSingleSourceBruteForceStillLimited(t *testing.T) {
	_, h, _, tick := limitServer(t, Options{})
	checked := 0
	for range 120 { // 4 分钟，每 2 秒一次
		switch w := loginFrom(h, "198.51.100.7", wrongLogin); w.Code {
		case http.StatusUnauthorized:
			checked++
		case http.StatusTooManyRequests:
			if b := parseWait(t, w); b.Reason != "source" || b.RetryAfterSec < 1 || !strings.Contains(b.Error, "已输错 5 次") {
				t.Fatalf("lock message = %+v", b)
			}
		default:
			t.Fatalf("status %d", w.Code)
		}
		tick(2 * time.Second)
	}
	if checked > 4*loginMaxFails {
		t.Fatalf("one source got %d password checks in 4 minutes", checked)
	}
}

func TestIPv6SourcesAreGrouped(t *testing.T) {
	_, h, _, _ := limitServer(t, Options{})
	for i := range loginMaxFails { // 同一 /64 内轮换地址
		if w := loginFrom(h, fmt.Sprintf("2001:db8:1:1::%x", i+1), wrongLogin); w.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d = %d", i, w.Code)
		}
	}
	if b := parseWait(t, loginFrom(h, "2001:db8:1:1:ffff::9", rightLogin)); b.Reason != "source" {
		t.Fatalf("rotating inside a /64 bypassed the limit: %+v", b)
	}
	// 同一 /48 内轮换 /64：总数封顶，另一个 /48 不受影响。
	checked := 0
	for i := range 200 {
		if loginFrom(h, fmt.Sprintf("2001:db8:2:%x::1", i), wrongLogin).Code == http.StatusUnauthorized {
			checked++
		}
	}
	if checked != loginMaxNetFails {
		t.Fatalf("one /48 got %d checks, want %d", checked, loginMaxNetFails)
	}
	if w := loginFrom(h, "2001:db8:3::1", rightLogin); w.Code != http.StatusOK {
		t.Fatalf("another /48 = %d %s", w.Code, w.Body)
	}
}

func TestLoginSourceNormalization(t *testing.T) {
	for in, want := range map[string]string{
		"203.0.113.5":        "203.0.113.5",
		"::ffff:203.0.113.5": "203.0.113.5",
		"::1":                "::1",
		"fe80::1%eth0":       "fe80::/64",
		"2001:db8:a:b:c::1":  "2001:db8:a:b::/64",
		"not-an-ip":          "not-an-ip",
	} {
		if got := newLoginSource(in, false).key; got != want {
			t.Errorf("%s → %s, want %s", in, got, want)
		}
	}
}

// 指定只认 X-Real-IP 后，经可信代理透传的伪造 Cf-Connecting-IP 无效；反过来也一样。
func TestPinnedClientIPHeaderIgnoresTheOther(t *testing.T) {
	for _, tc := range []struct{ pinned, spoofed string }{{"X-Real-IP", "Cf-Connecting-IP"}, {"Cf-Connecting-IP", "X-Real-IP"}} {
		t.Run(tc.pinned, func(t *testing.T) {
			_, h, _, _ := limitServer(t, Options{TrustProxy: true, TrustedProxies: tunnelProxies, ClientIPHeader: tc.pinned})
			for i := range loginMaxFails + 1 {
				w := wp3Request(h, http.MethodPost, "/api/auth/login", wrongLogin, tunnelGateway,
					map[string]string{tc.pinned: "198.51.100.1", tc.spoofed: fmt.Sprintf("203.0.113.%d", i+1)})
				if want := map[bool]int{true: http.StatusUnauthorized, false: http.StatusTooManyRequests}[i < loginMaxFails]; w.Code != want {
					t.Fatalf("attempt %d = %d, want %d", i, w.Code, want)
				}
			}
			// 只带伪造的那个头：退回代理地址，同样不能靠轮换绕过。
			for i := range loginMaxFails + 1 {
				w := wp3Request(h, http.MethodPost, "/api/auth/login", wrongLogin, tunnelGateway,
					map[string]string{tc.spoofed: fmt.Sprintf("203.0.113.%d", 100+i)})
				if (w.Code == http.StatusTooManyRequests) != (i == loginMaxFails) {
					t.Fatalf("spoof-only attempt %d = %d", i, w.Code)
				}
			}
		})
	}
}

func TestDuplicatedClientIPHeaderIgnored(t *testing.T) {
	s := tunnelServer(t, Options{TrustProxy: true, TrustedProxies: tunnelProxies})
	r := httptest.NewRequest(http.MethodGet, "http://localhost/", nil)
	r.RemoteAddr = tunnelGateway
	r.Header.Add("X-Real-IP", "198.51.100.1")
	r.Header.Add("X-Real-IP", "198.51.100.2")
	if c := s.clientAddr(r); c.ip != "10.89.0.1" {
		t.Fatalf("ambiguous header trusted: %+v", c)
	}
}

// 同时进行的口令校验不超过名额；排队的请求都能轮到。
func TestPasswordChecksAreBounded(t *testing.T) {
	s, h, _, _ := limitServer(t, Options{})
	var running, peak atomic.Int32
	s.checkPassword = func(_, pw []byte) error {
		n := running.Add(1)
		defer running.Add(-1)
		for p := peak.Load(); n > p && !peak.CompareAndSwap(p, n); p = peak.Load() {
		}
		time.Sleep(time.Millisecond)
		if string(pw) == "correct-horse" {
			return nil
		}
		return errors.New("mismatch")
	}
	var wg sync.WaitGroup
	for i := range 40 {
		wg.Go(func() {
			if w := loginFrom(h, fmt.Sprintf("198.51.100.%d", i+1), wrongLogin); w.Code != http.StatusUnauthorized {
				t.Errorf("source %d = %d %s", i, w.Code, w.Body)
			}
		})
	}
	wg.Wait()
	if p := int(peak.Load()); p > loginSlots() {
		t.Fatalf("%d concurrent checks, limit %d", p, loginSlots())
	}
}

// occupyLoginGate 占住唯一的公共名额，并把排队时间缩到极短；返回释放函数。
func occupyLoginGate(t *testing.T, s *Server) (release func()) {
	t.Helper()
	s.loginGate = newPasswordGate(steadyPace(1))
	s.loginGate.maxWait = time.Millisecond
	done := s.loginGate.Acquire(context.Background(), "attacker")
	if done == nil {
		t.Fatal("empty gate refused")
	}
	return func() { done(false) }
}

// 登录名额被占满时：新登录得到“太忙”且不算输错；已登录后的二次确认走单独名额，照常可用。
func TestBusyLoginGateDoesNotCountOrBlockReauth(t *testing.T) {
	s, h, _, _ := limitServer(t, Options{})
	session := loginFrom(h, "203.0.113.70", rightLogin).Result().Cookies()
	release := occupyLoginGate(t, s)
	for i := range loginMaxFails * 2 {
		w := loginFrom(h, "203.0.113.71", rightLogin)
		if b := parseWait(t, w); w.Code != http.StatusTooManyRequests || b.Reason != "busy" || !strings.Contains(b.Error, "不算输错") {
			t.Fatalf("attempt %d with a full gate = %d %+v", i, w.Code, b)
		}
	}
	w := do(h, http.MethodPost, "/api/auth/password", `{"oldPassword":"wrong-guess","newPassword":"replacement-fixture"}`, session, "")
	if w.Code != http.StatusForbidden {
		t.Fatalf("reauth while logins are busy = %d %s", w.Code, w.Body)
	}
	release()
	if w := loginFrom(h, "203.0.113.71", rightLogin); w.Code != http.StatusOK {
		t.Fatalf("busy attempts were counted as failures: %d %s", w.Code, w.Body)
	}
	if len(s.limiter.fails) != 1 || s.limiter.site.count != 0 { // 只剩二次确认那一条
		t.Fatalf("leftover records: %v site=%d", s.limiter.fails, s.limiter.site.count)
	}
}

// 同一来源的登录失败不影响已登录会话的二次确认。
func TestLoginLockDoesNotBlockSignedInReauth(t *testing.T) {
	_, h, _, _ := limitServer(t, Options{})
	session := testAdminCookies(t, h) // do() 与 testAdminCookies 用同一个来源
	for range loginMaxFails + 1 {
		do(h, http.MethodPost, "/api/auth/login", wrongLogin, nil, "")
	}
	if w := do(h, http.MethodPost, "/api/auth/login", rightLogin, nil, ""); w.Code != http.StatusTooManyRequests {
		t.Fatalf("source should be locked: %d", w.Code)
	}
	if w := do(h, http.MethodPost, "/api/auth/password", `{"oldPassword":"correct-horse","newPassword":"replacement-fixture"}`, session, ""); w.Code != http.StatusOK {
		t.Fatalf("signed-in reauth = %d %s", w.Code, w.Body)
	}
}

// 会话被盗用时，换来源地址绕不过二次确认的限制。
func TestReauthLimitFollowsSession(t *testing.T) {
	_, h, _, _ := limitServer(t, Options{})
	cookie := loginFrom(h, "203.0.113.90", rightLogin).Result().Cookies()[0]
	for i := range loginMaxFails + 1 {
		w := wp3Request(h, http.MethodPost, "/api/auth/password", `{"oldPassword":"wrong-guess","newPassword":"replacement-fixture"}`,
			fmt.Sprintf("198.51.100.%d:7000", i+1), map[string]string{"Cookie": cookie.Name + "=" + cookie.Value})
		if (w.Code == http.StatusTooManyRequests) != (i == loginMaxFails) {
			t.Fatalf("attempt %d = %d %s", i, w.Code, w.Body)
		}
	}
}

// 只有确认的失败才会让全站放慢：没排到名额或口令正确的预记不算。
func TestSlowModeStartsOnlyOnConfirmedFailure(t *testing.T) {
	l, now := newLoginLimiter(), time.Unix(1000, 0)
	reserve := func(i int) loginTicket {
		ticket, reason, _ := l.Reserve(newLoginSource(fmt.Sprintf("198.51.100.%d", i), false), now)
		if reason != limitNone {
			t.Fatalf("source %d refused: %s", i, reason)
		}
		return ticket
	}
	for i := range loginSlowThreshold - 1 {
		if l.Fail(reserve(i), now) {
			t.Fatalf("slowed down after %d failures", i+1)
		}
	}
	l.Refund(reserve(100))
	l.Release(reserve(101))
	if now.Before(l.slowUntil) {
		t.Fatal("unconfirmed attempts slowed the site down")
	}
	if !l.Fail(reserve(102), now) || !now.Before(l.slowUntil) {
		t.Fatal("threshold failure did not start slow mode")
	}
	if l.Fail(reserve(103), now) {
		t.Fatal("slow mode reported as started twice")
	}
}

func TestRefundKeepsEarlierFailures(t *testing.T) {
	l, now := newLoginLimiter(), time.Unix(1000, 0)
	src := newLoginSource("2001:db8::1", false)
	for range loginMaxFails - 1 {
		l.Reserve(src, now)
	}
	ticket, _, _ := l.Reserve(src, now.Add(time.Second))
	l.Refund(ticket)
	if a := l.fails[src.key]; a.count != loginMaxFails-1 || !a.last.Equal(now) || l.networks[src.network].count != a.count || l.site.count != a.count {
		t.Fatalf("after refund: %+v net=%+v site=%+v", a, l.networks[src.network], l.site)
	}
	// 窗口翻篇后才撤销的预记不影响新窗口。
	later := now.Add(loginWindow * 2)
	l.Reserve(src, later)
	l.Refund(ticket)
	if l.fails[src.key].count != 1 || l.site.count != 1 {
		t.Fatalf("stale refund touched the new window: %+v site=%+v", l.fails[src.key], l.site)
	}
}

// 操作记录：失败按汇总写，次数正确、行数有界，不含口令。
func TestLoginFailuresAreAudited(t *testing.T) {
	_, h, st, tick := limitServer(t, Options{})
	session := loginFrom(h, "203.0.113.80", rightLogin).Result().Cookies()
	const rounds, sources = 5, 40
	checked := 0
	for range rounds {
		checked += attack(h, sources)
		tick(time.Minute)
	}
	rows, err := st.RecentAudits(t.Context(), "auth.login_failed", 100)
	if err != nil || len(rows) != 1 { // 开始放慢时立即写的那一条；其余还在攒
		t.Fatalf("rows during the attack = %d %v", len(rows), err)
	}
	if rows[0].Actor != "system" || rows[0].Detail["slowed"] != true || rows[0].Detail["failures"] != float64(loginSlowThreshold) {
		t.Fatalf("first row = %+v", rows[0])
	}
	w := do(h, http.MethodGet, "/api/audit?action=auth", "", session, "")
	if strings.Contains(w.Body.String(), "wrong-password") {
		t.Fatal("audit leaked the attempted password")
	}
	if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil || len(rows) != 2 {
		t.Fatalf("rows after opening the audit page = %d %v", len(rows), err)
	}
	failures, total := 0, 0
	for _, r := range rows {
		failures += int(r.Detail["failures"].(float64))
		total += int(r.Detail["failures"].(float64) + r.Detail["blocked"].(float64))
	}
	if failures != checked || total != rounds*sources*loginMaxFails || rows[0].Detail["sources"] != float64(sources) || rows[0].Detail["slowed"] != true {
		t.Fatalf("failures %d (want %d), total %d, latest %+v", failures, checked, total, rows[0].Detail)
	}
}
