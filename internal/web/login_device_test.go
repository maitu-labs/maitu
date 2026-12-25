package web

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func deviceOf(w *httptest.ResponseRecorder) *http.Cookie {
	for _, c := range w.Result().Cookies() {
		if c.Name == deviceCookie {
			return c
		}
	}
	return nil
}

func deviceLogin(h http.Handler, ip, body, device string) *httptest.ResponseRecorder {
	return wp3Request(h, http.MethodPost, "/api/auth/login", body, ip+":7000", map[string]string{"Cookie": deviceCookie + "=" + device})
}

func TestDeviceCookieAttributes(t *testing.T) {
	_, h, _, _ := limitServer(t, Options{})
	if c := deviceOf(loginFrom(h, "203.0.113.1", wrongLogin)); c != nil {
		t.Fatal("a failed login got a device marker")
	}
	first := deviceOf(loginFrom(h, "203.0.113.2", rightLogin))
	if first == nil || !first.HttpOnly || !first.Secure || first.SameSite != http.SameSiteStrictMode || first.Path != "/api/auth/login" || first.MaxAge <= 0 || len(first.Value) != 64 {
		t.Fatalf("device cookie = %+v", first)
	}
	if again := deviceOf(deviceLogin(h, "203.0.113.2", rightLogin, first.Value)); again == nil || again.Value != first.Value {
		t.Fatalf("a valid marker was replaced: %+v", again)
	}
	forged := strings.Repeat("ab", 32)
	if c := deviceOf(deviceLogin(h, "203.0.113.2", rightLogin, forged)); c == nil || c.Value == forged {
		t.Fatalf("a forged marker was adopted: %+v", c)
	}
	// 局域网明文访问存不下 Secure Cookie，不发。
	r := httptest.NewRequest(http.MethodPost, "http://192.168.1.5/api/auth/login", strings.NewReader(rightLogin))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusOK || deviceOf(w) != nil {
		t.Fatalf("plain HTTP login = %d, device %+v", w.Code, deviceOf(w))
	}
}

// 公共名额被攻击者占满时：登录成功过的设备照常登录；没有、伪造、过期、已作废的标识都只能去公共名额排队。
func TestOnlyValidDeviceSkipsPublicQueue(t *testing.T) {
	s, h, st, tick := limitServer(t, Options{})
	login := loginFrom(h, "203.0.113.10", rightLogin)
	device := deviceOf(login).Value
	release := occupyLoginGate(t, s)
	defer release()
	expect := func(what, marker string, want int) {
		t.Helper()
		w := deviceLogin(h, "203.0.113.11", rightLogin, marker)
		if w.Code != want {
			t.Fatalf("%s = %d %s, want %d", what, w.Code, w.Body, want)
		}
		if want == http.StatusTooManyRequests && parseWait(t, w).Reason != "busy" {
			t.Fatalf("%s: %s", what, w.Body)
		}
	}
	expect("no marker", "", http.StatusTooManyRequests)
	expect("forged marker", strings.Repeat("cd", 32), http.StatusTooManyRequests)
	expect("malformed marker", strings.Repeat("z", 64), http.StatusTooManyRequests)
	expect("known device", device, http.StatusOK)
	// 标识不能代替口令。
	if w := deviceLogin(h, "203.0.113.12", wrongLogin, device); w.Code != http.StatusUnauthorized {
		t.Fatalf("wrong password on a known device = %d", w.Code)
	}
	tick(deviceTTL + time.Hour)
	expect("expired marker", device, http.StatusTooManyRequests)

	if err := st.AddLoginDevice(t.Context(), device+"x", s.now(), deviceTTL, deviceMax); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteAllSessions(t.Context()); err != nil {
		t.Fatal(err)
	}
	expect("revoked marker", device, http.StatusTooManyRequests)
}

// 标识被盗用时：换地址也只有每分钟 loginMaxFails 次，累计 deviceMaxFails 次后作废。
func TestStolenDeviceMarkerIsLimited(t *testing.T) {
	_, h, st, tick := limitServer(t, Options{})
	device := deviceOf(loginFrom(h, "203.0.113.20", rightLogin)).Value
	checked := 0
	for i := range 60 {
		if deviceLogin(h, fmt.Sprintf("198.51.100.%d", i+1), wrongLogin, device).Code == http.StatusUnauthorized {
			checked++
		}
	}
	if checked != loginMaxFails {
		t.Fatalf("stolen marker got %d checks in one minute", checked)
	}
	for minute := range deviceMaxFails / loginMaxFails {
		tick(loginWindow)
		if minute == deviceMaxFails/loginMaxFails-1 {
			break
		}
		for i := range loginMaxFails {
			deviceLogin(h, fmt.Sprintf("198.51.%d.%d", 101+minute, i+1), wrongLogin, device)
		}
	}
	if ok, err := st.LoginDeviceValid(t.Context(), device, time.Now()); err != nil || ok {
		t.Fatalf("marker still valid after %d failures: %v", deviceMaxFails, err)
	}
}

// 带着标识也逃不过单个来源的限制。
func TestDeviceMarkerKeepsSourceLimit(t *testing.T) {
	_, h, _, _ := limitServer(t, Options{})
	device := deviceOf(loginFrom(h, "203.0.113.30", rightLogin)).Value
	for range loginMaxFails {
		loginFrom(h, "203.0.113.31", wrongLogin)
	}
	if w := deviceLogin(h, "203.0.113.31", rightLogin, device); w.Code != http.StatusTooManyRequests {
		t.Fatalf("marker bypassed the source limit: %d", w.Code)
	}
}

func TestDevicesRevokedByPasswordChangeAndLogoutAll(t *testing.T) {
	_, h, st, _ := limitServer(t, Options{})
	valid := func(token string) bool {
		ok, err := st.LoginDeviceValid(t.Context(), token, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	phone, laptop := loginFrom(h, "203.0.113.40", rightLogin), loginFrom(h, "203.0.113.41", rightLogin)
	w := do(h, http.MethodPost, "/api/auth/password", `{"oldPassword":"correct-horse","newPassword":"replacement-fixture"}`, laptop.Result().Cookies(), "")
	if w.Code != http.StatusOK || valid(deviceOf(phone).Value) || valid(deviceOf(laptop).Value) {
		t.Fatalf("markers survived the password change (%d)", w.Code)
	}
	current := deviceOf(w)
	if current == nil || !valid(current.Value) {
		t.Fatal("the device that changed the password lost its marker")
	}
	session := w.Result().Cookies()
	if w := do(h, http.MethodPost, "/api/auth/logout-all", "", nil, ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous logout-all = %d", w.Code)
	}
	if w := do(h, http.MethodPost, "/api/auth/logout-all", "", session, ""); w.Code != http.StatusOK || valid(current.Value) {
		t.Fatalf("logout-all = %d, marker valid=%v", w.Code, valid(current.Value))
	}
	if w := do(h, http.MethodGet, "/api/auth/me", "", session, ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("session after logout-all = %d", w.Code)
	}
}

// 校验期间口令被改掉：旧口令不能再换到新会话。
func TestLoginRacingPasswordChangeIsRejected(t *testing.T) {
	s, h, st, _ := limitServer(t, Options{})
	check := s.checkPassword
	s.checkPassword = func(hash, pw []byte) error {
		err := check(hash, pw)
		if e := st.SaveAdminPasswordHash(context.Background(), "changed-meanwhile", time.Now()); e != nil {
			t.Error(e)
		}
		return err
	}
	if w := loginFrom(h, "203.0.113.50", rightLogin); w.Code != http.StatusUnauthorized || len(w.Result().Cookies()) != 0 {
		t.Fatalf("login with the replaced password = %d %s", w.Code, w.Body)
	}
}

// 端到端：大量来源并发试口令时，已知设备立刻登录，新设备重试几次内轮到。
func TestLoginDuringDistributedAttack(t *testing.T) {
	s, h, _, _ := limitServer(t, Options{})
	s.loginHold = 5 * time.Millisecond
	s.loginGate.maxWait = 300 * time.Millisecond
	device := deviceOf(loginFrom(h, "203.0.113.60", rightLogin)).Value
	attack(h, 10) // 进入放慢
	var checks atomic.Int64
	check := s.checkPassword
	// 占住公共校验名额，已知设备必须能在释放前用独立名额登录。
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	s.checkPassword = func(hash, pw []byte) error {
		checks.Add(1)
		if string(pw) == "wrong-password" {
			<-release
		}
		return check(hash, pw)
	}
	ready := make(chan struct{})
	signal := sync.OnceFunc(func() { close(ready) })
	s.loginGate.mu.Lock()
	pace := s.loginGate.pace
	s.loginGate.pace = func() (int, time.Duration) {
		// dispatch 在持有 gate.mu 时调用，已经记下了本次入队。
		if s.loginGate.waiting >= gateMaxWaiting/2 {
			signal()
		}
		return pace()
	}
	s.loginGate.mu.Unlock()
	timeout := func(phase string) {
		t.Helper()
		live, waiting, running, turns := gateState(s.loginGate)
		t.Fatalf("%s timeout: live=%d waiting=%d running=%d turns=%d checks=%d", phase, live, waiting, running, turns, checks.Load())
	}

	ctx, cancel := context.WithCancel(t.Context())
	var wg sync.WaitGroup
	var next atomic.Int64
	for range 150 {
		wg.Go(func() {
			for ctx.Err() == nil { // 每次都换没用过的来源
				n := next.Add(1)
				if loginFrom(h, fmt.Sprintf("198.18.%d.%d", n/256%256, n%256), wrongLogin).Code == http.StatusTooManyRequests {
					time.Sleep(5 * time.Millisecond)
				}
			}
		})
	}
	defer func() { cancel(); unblock(); wg.Wait() }()
	select {
	case <-ready:
	case <-time.After(5 * time.Second):
		timeout("queue")
	}
	before := checks.Load()
	if w := deviceLogin(h, "203.0.113.61", rightLogin, device); w.Code != http.StatusOK {
		t.Fatalf("known device during the attack = %d %s", w.Code, w.Body)
	}
	if n := checks.Load() - before; n > 60 {
		t.Fatalf("known device waited behind %d checks", n)
	}
	before = checks.Load()
	unblock()
	deadline := time.Now().Add(5 * time.Second)
	for try := 1; ; try++ {
		if time.Now().After(deadline) {
			timeout("new device")
		}
		w := loginFrom(h, "203.0.113.62", rightLogin)
		if w.Code == http.StatusOK {
			break
		}
		if n := checks.Load() - before; parseWait(t, w).Reason != "busy" || n > 3*gateMaxWaiting {
			t.Fatalf("new device still waiting after %d checks (try %d): %d %s", n, try, w.Code, w.Body)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
