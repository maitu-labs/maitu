package web

import (
	"crypto/tls"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

func TestIsHTTPSOnlyTrustsForwardedProtoBehindProxy(t *testing.T) {
	forwarded := httptest.NewRequest(http.MethodGet, "http://localhost/", nil)
	forwarded.Header.Set("X-Forwarded-Proto", "https")
	if isHTTPS(forwarded, false) {
		t.Fatal("X-Forwarded-Proto was trusted from a non-proxy source")
	}
	if !isHTTPS(forwarded, true) {
		t.Fatal("X-Forwarded-Proto ignored from a trusted proxy")
	}
	direct := httptest.NewRequest(http.MethodGet, "https://localhost/", nil)
	direct.TLS = &tls.ConnectionState{}
	if !isHTTPS(direct, false) {
		t.Fatal("TLS request not treated as HTTPS")
	}
	if isHTTPS(httptest.NewRequest(http.MethodGet, "http://localhost/", nil), true) {
		t.Fatal("plain request without header treated as HTTPS")
	}
}

func newSecurityTestServer(t *testing.T, trustProxy bool) http.Handler {
	t.Helper()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "sec.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	hash, _ := bcrypt.GenerateFromPassword([]byte("correct-horse"), bcrypt.MinCost)
	return New(Options{PasswordHash: string(hash), TrustProxy: trustProxy}, st, nil, nil).Handler()
}

func TestSessionCookieSecureFlagFollowsTrustProxy(t *testing.T) {
	for _, trust := range []bool{false, true} {
		h := newSecurityTestServer(t, trust)
		r := httptest.NewRequest(http.MethodPost, "http://localhost/api/auth/login", strings.NewReader(`{"password":"correct-horse"}`))
		r.RemoteAddr = "127.0.0.1:1234" // 默认可信代理网段内的同机反代
		r.Header.Set("X-Forwarded-Proto", "https")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("login: %d %s", w.Code, w.Body)
		}
		var secure *bool
		for _, c := range w.Result().Cookies() {
			if c.Name == sessionCookie {
				secure = &c.Secure
			}
		}
		if secure == nil || *secure != trust {
			t.Fatalf("trustProxy=%v: session cookie secure=%v", trust, secure)
		}
	}
}

func TestChangePasswordWrongOldPasswordIsRateLimited(t *testing.T) {
	h := newTestServer(t)
	ck := testAdminCookies(t, h)
	for i := range loginMaxFails {
		w := do(h, http.MethodPost, "/api/auth/password", `{"oldPassword":"wrong-guess","newPassword":"replacement-fixture"}`, ck, "")
		if w.Code != http.StatusForbidden {
			t.Fatalf("attempt %d: %d %s", i, w.Code, w.Body)
		}
	}
	w := do(h, http.MethodPost, "/api/auth/password", `{"oldPassword":"correct-horse","newPassword":"replacement-fixture"}`, ck, "")
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
		t.Fatalf("after %d failures: %d %s", loginMaxFails, w.Code, w.Body)
	}
	// 被限流时口令不得被修改：原会话仍然有效。
	if got := do(h, http.MethodGet, "/api/auth/me", "", ck, ""); got.Code != http.StatusOK {
		t.Fatalf("session after blocked change: %d", got.Code)
	}
}

func TestChangePasswordSuccessResetsFailures(t *testing.T) {
	h := newTestServer(t)
	ck := testAdminCookies(t, h)
	for range loginMaxFails - 1 {
		do(h, http.MethodPost, "/api/auth/password", `{"oldPassword":"wrong-guess","newPassword":"replacement-fixture"}`, ck, "")
	}
	w := do(h, http.MethodPost, "/api/auth/password", `{"oldPassword":"correct-horse","newPassword":"replacement-fixture"}`, ck, "")
	if w.Code != http.StatusOK {
		t.Fatalf("change password: %d %s", w.Code, w.Body)
	}
	ck = w.Result().Cookies()
	if w := do(h, http.MethodPost, "/api/auth/password", `{"oldPassword":"wrong-guess","newPassword":"another-fixture"}`, ck, ""); w.Code != http.StatusForbidden {
		t.Fatalf("failure counter not reset: %d %s", w.Code, w.Body)
	}
}

func TestConfigTestProxyRejectsNonHTTPTargets(t *testing.T) {
	h := newTestServer(t)
	ck := testAdminCookies(t, h)
	for _, target := range []string{"file:///etc/passwd", "gopher://127.0.0.1:25/_HELO", "ftp://example.com/", "//example.com", "http://"} {
		body, _ := json.Marshal(map[string]string{"httpProxy": "http://127.0.0.1:9", "targetUrl": target})
		w := do(h, http.MethodPost, "/api/config/test-proxy", string(body), ck, "")
		if w.Code != http.StatusBadRequest {
			t.Errorf("target %q: %d %s", target, w.Code, w.Body)
		}
	}
}

func TestConfigTestProxyClosesIdleConnections(t *testing.T) {
	var opened, closed atomic.Int32
	proxy := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	proxy.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		switch state {
		case http.StateNew:
			opened.Add(1)
		case http.StateClosed, http.StateHijacked:
			closed.Add(1)
		}
	}
	proxy.Start()
	defer proxy.Close()

	h := newTestServer(t)
	ck := testAdminCookies(t, h)
	body, _ := json.Marshal(map[string]string{"httpProxy": proxy.URL, "targetUrl": "http://target.invalid/"})
	w := do(h, http.MethodPost, "/api/config/test-proxy", string(body), ck, "")
	var res struct {
		OK     bool `json:"ok"`
		Status int  `json:"status"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &res) != nil || !res.OK || res.Status != http.StatusNoContent {
		t.Fatalf("test-proxy: %d %s", w.Code, w.Body)
	}
	deadline := time.Now().Add(3 * time.Second)
	for closed.Load() < opened.Load() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if opened.Load() == 0 || closed.Load() < opened.Load() {
		t.Fatalf("proxy connections left open: opened=%d closed=%d", opened.Load(), closed.Load())
	}
}
