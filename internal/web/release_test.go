package web

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"market-thermometer/internal/config"
	"market-thermometer/internal/plugin"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

func TestReleaseComparisonAndExpiry(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "mt.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Now()
	srv := &Server{store: st, now: func() time.Time { return now }}
	for _, tc := range []struct{ current, tag, want string }{
		{"v1.0.9", "v1.0.10", "v1.0.10"},
		{"v1.1.0-rc.2", "v1.1.0", "v1.1.0"},
		{"v1.1.0-rc.2", "v1.0.9", ""},
		{"v1.0.0", "v1.1.0-rc.1", ""},
		{"v1.0.1", "v1.0.1", ""},
		{"v1.0.1", "v1.0.2/other", ""},
		{"v1.0.1", "", ""},
	} {
		start := now.Add(24 * time.Hour)
		current, _ := plugin.ParseVersion(tc.current)
		calls := 0
		fetch := func() string { calls++; return tc.tag }
		for _, offset := range []time.Duration{0, 24*time.Hour - time.Second, 24 * time.Hour} {
			now = start.Add(offset)
			if got := srv.releaseUpdate(t.Context(), current, fetch); got != tc.want {
				t.Errorf("%s → %s: got %q, want %q", tc.current, tc.tag, got, tc.want)
			}
		}
		if calls != 2 {
			t.Errorf("fetch called %d times", calls)
		}
	}
}

func TestReleaseCacheAcrossRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mt.db")
	now := time.Now()
	check := func(version, want string, fetch func() string) {
		t.Helper()
		st, err := storetest.Open(t, path, store.Open)
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		srv := &Server{store: st, now: func() time.Time { return now }}
		current, _ := plugin.ParseVersion(version)
		if got := srv.releaseUpdate(t.Context(), current, fetch); got != want {
			t.Errorf("%s got %q, want %q", version, got, want)
		}
	}
	noFetch := func() string {
		t.Fatal("重启后 24 小时内重复查询")
		return ""
	}
	check("v1.0.2", "", func() string { return "v1.0.2" })
	now = now.Add(time.Hour)
	check("v1.0.2-rc.1", "v1.0.2", noFetch)
	check("v1.0.3", "", noFetch)
	now = now.Add(23 * time.Hour)
	check("v1.0.0", "", func() string { return "" })
	now = now.Add(23 * time.Hour)
	check("v1.0.0", "", noFetch)
}

type releaseTransport func(*http.Request) (*http.Response, error)

func (f releaseTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestReleaseRequest(t *testing.T) {
	for _, tc := range []struct{ body, want string }{
		{`{"tag_name":"v1.2.3"}`, "v1.2.3"},
		{`{"tag_name":"v1.2.3","prerelease":true}`, ""},
		{`{"tag_name":"v1.2.3","draft":true}`, ""},
		{"offline", ""},
		{"invalid", ""},
	} {
		client := &http.Client{Transport: releaseTransport(func(r *http.Request) (*http.Response, error) {
			if r.URL.String() != "https://api.github.com/repos/maitu-labs/maitu/releases/latest" || r.Method != "GET" ||
				r.Body != nil || len(r.Header) != 1 || r.UserAgent() != "ReleaseChecker" {
				t.Fatal("unexpected release request")
			}
			if tc.body == "offline" {
				return nil, errors.New("offline")
			}
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
		})}
		if got := fetchRelease(t.Context(), client); got != tc.want {
			t.Errorf("got %q, want %q", got, tc.want)
		}
	}
}

func TestReleaseEndpoint(t *testing.T) {
	var calls atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodConnect || r.Host != "api.github.com:443" {
			t.Error("unexpected proxy request")
		}
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer proxy.Close()
	srv, h, st := newTestServerWithStore(t)
	defer srv.Close()
	cfg := config.Default()
	cfg.HTTPProxy = proxy.URL
	save := func(disabled bool) {
		cfg.DisableUpdateCheck = disabled
		if err := st.SaveAppConfig(t.Context(), cfg, "db", time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	save(false)
	const path = "/api/version/check"
	if w := do(h, "POST", path, "", nil, "http://localhost"); w.Code != 401 {
		t.Fatalf("anonymous check: %d", w.Code)
	}
	cookies := testAdminCookies(t, h)
	check := func() {
		w := do(h, "POST", path, "", cookies, "http://localhost")
		if w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"update":""}` {
			t.Fatalf("silent check: %d %s", w.Code, w.Body)
		}
	}
	for _, build := range []string{"dev", "main-abcdef0", "nightly-20261225-abcdef0", "sha-abcdef0"} {
		srv.opt.Version = build
		check()
	}
	srv.opt.Version = "v1.0.0"
	do(h, "GET", "/api/version", "", cookies, "")
	save(true)
	check()
	if calls.Load() != 0 {
		t.Fatal("unexpected network request")
	}
	save(false)
	check()
	check()
	if calls.Load() != 1 {
		t.Fatalf("proxy calls = %d", calls.Load())
	}
}
