package web

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"market-thermometer/internal/config"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

func TestLoopbackLoginFailuresDoNotTripGlobalLimiter(t *testing.T) {
	l := newLoginLimiter()
	now := time.Unix(0, 0)
	for i := range loginSlowThreshold * 2 {
		l.Reserve(newLoginSource("127.0.0.1", true), now.Add(time.Duration(i)*loginWindow/loginMaxFails))
	}
	if l.site.count != 0 || !l.slowUntil.IsZero() {
		t.Fatalf("loopback login failures slowed down the whole site: %+v until %v", l.site, l.slowUntil)
	}
}

func TestAuthHostAndFramePolicy(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "auth.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	h := New(Options{Static: fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("app")}}}, st, nil, nil).Handler()
	for _, url := range []string{"http://unconfigured.invalid/api/auth/status", "http://unconfigured.invalid/"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, url, nil))
		if w.Code != http.StatusForbidden {
			t.Errorf("unconfigured host: got %d", w.Code)
		}
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://localhost/", nil))
	if w.Code != http.StatusOK || w.Header().Get("X-Frame-Options") != "DENY" || !strings.Contains(w.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'") {
		t.Fatalf("static response: %d %v", w.Code, w.Header())
	}
}

func TestHostAllowlistAcceptsIPLiteralAndConfiguredHost(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "auth-hosts.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	cfg := config.Default()
	cfg.Listen = "0.0.0.0:8080"
	cfg.AllowedHosts = []string{"example.com"}
	h := New(Options{Config: cfg}, st, nil, nil).Handler()
	for _, host := range []string{"192.168.1.5:8080", "[::1]:8080", "example.com"} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "http://"+host+"/healthz", nil)
		h.ServeHTTP(w, r)
		if w.Code == http.StatusForbidden {
			t.Errorf("host %q was rejected: %s", host, w.Body.String())
		}
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://evil.com/healthz", nil))
	if w.Code != http.StatusForbidden {
		t.Fatalf("unconfigured hostname status = %d", w.Code)
	}
}

func TestChangePasswordRotatesAllSessions(t *testing.T) {
	h := newTestServer(t)
	first, other := testAdminCookies(t, h), testAdminCookies(t, h)
	w := do(h, http.MethodPost, "/api/auth/password", `{"oldPassword":"correct-horse","newPassword":"replacement-fixture"}`, first, "")
	if w.Code != http.StatusOK {
		t.Fatalf("change password: %d %s", w.Code, w.Body)
	}
	for _, cookies := range [][]*http.Cookie{first, other} {
		if got := do(h, http.MethodGet, "/api/auth/me", "", cookies, ""); got.Code != http.StatusUnauthorized {
			t.Errorf("old session returned %d", got.Code)
		}
	}
	if got := do(h, http.MethodGet, "/api/auth/me", "", w.Result().Cookies(), ""); got.Code != http.StatusOK {
		t.Errorf("replacement session returned %d", got.Code)
	}
}

func TestOnlyOneConcurrentSetupSucceeds(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "auth.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	h := New(Options{SetupToken: "fixture-setup-token"}, st, nil, nil).Handler()
	const count = 4
	begin, results := make(chan struct{}), make(chan int, count)
	for range count {
		go func() {
			<-begin
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "http://localhost/api/auth/setup", strings.NewReader(`{"password":"initial-fixture","setupToken":"fixture-setup-token"}`)))
			results <- w.Code
		}()
	}
	close(begin)
	accepted := 0
	for range count {
		switch code := <-results; code {
		case http.StatusOK:
			accepted++
		case http.StatusConflict:
		default:
			t.Errorf("unexpected setup response %d", code)
		}
	}
	if accepted != 1 {
		t.Fatalf("got %d successful setup requests, want one", accepted)
	}
}

func TestHealthzDoesNotExposeDatabaseErrors(t *testing.T) {
	h, st := newTestServerStore(t)
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	w := do(h, http.MethodGet, "/healthz", "", nil, "")
	if w.Code != http.StatusServiceUnavailable || strings.Contains(w.Body.String(), "dbError") || !strings.Contains(w.Body.String(), "degraded") {
		t.Fatalf("healthz: %d %s", w.Code, w.Body)
	}
}

func TestPublicListenRequiresConfirmation(t *testing.T) {
	h := newTestServer(t)
	ck := testAdminCookies(t, h)
	if w := do(h, http.MethodPut, "/api/config", `{"listen":"0.0.0.0:8080"}`, ck, ""); w.Code != http.StatusBadRequest {
		t.Fatalf("public listen without confirmation: %d %s", w.Code, w.Body)
	}
	if w := do(h, http.MethodPut, "/api/config", `{"listen":"0.0.0.0:8080","confirmPublic":true}`, ck, ""); w.Code != http.StatusOK {
		t.Fatalf("public listen with confirmation: %d %s", w.Code, w.Body)
	}
}
