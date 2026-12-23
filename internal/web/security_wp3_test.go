package web

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"market-thermometer/internal/config"
	pmarket "market-thermometer/internal/plugin/market"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

const wp3SetupToken = "fixture-setup-token"

func wp3Store(t *testing.T) *store.Store {
	t.Helper()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "wp3.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func wp3Request(h http.Handler, method, path, body, remote string, headers map[string]string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://localhost"+path, strings.NewReader(body))
	r.RemoteAddr = remote
	for k, v := range headers {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestSetupRequiresToken(t *testing.T) {
	st := wp3Store(t)
	tokenFile := filepath.Join(t.TempDir(), "setup-token")
	if err := os.WriteFile(tokenFile, []byte(wp3SetupToken+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := New(Options{SetupToken: wp3SetupToken, SetupTokenFile: tokenFile, SetupAllowLoopback: true}, st, nil, nil).Handler()
	const remote = "203.0.113.9:5555"
	for _, body := range []string{
		`{"password":"initial-fixture"}`,
		`{"password":"initial-fixture","setupToken":"wrong-token"}`,
	} {
		if w := wp3Request(h, http.MethodPost, "/api/auth/setup", body, remote, nil); w.Code != http.StatusForbidden {
			t.Fatalf("setup without valid token = %d %s", w.Code, w.Body)
		}
	}
	var status map[string]bool
	_ = json.Unmarshal(wp3Request(h, http.MethodGet, "/api/auth/status", "", remote, nil).Body.Bytes(), &status)
	if status["initialized"] || !status["setupTokenRequired"] {
		t.Fatalf("status = %+v", status)
	}
	w := wp3Request(h, http.MethodPost, "/api/auth/setup", `{"password":"initial-fixture","setupToken":"`+wp3SetupToken+`"}`, remote, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("setup with token = %d %s", w.Code, w.Body)
	}
	if _, err := os.Stat(tokenFile); !os.IsNotExist(err) {
		t.Fatalf("setup-token file should be removed after setup, stat err=%v", err)
	}
}

func TestSetupWithoutServerTokenFailsClosed(t *testing.T) {
	h := New(Options{}, wp3Store(t), nil, nil).Handler()
	if w := wp3Request(h, http.MethodPost, "/api/auth/setup", `{"password":"initial-fixture","setupToken":""}`, "203.0.113.9:5555", nil); w.Code != http.StatusForbidden {
		t.Fatalf("setup with no server token = %d", w.Code)
	}
}

func TestSetupLoopbackBypassOnlyForDirectLoopback(t *testing.T) {
	cases := []struct {
		name    string
		opt     Options
		remote  string
		headers map[string]string
		want    int
	}{
		{"direct loopback", Options{SetupAllowLoopback: true}, "127.0.0.1:4000", nil, http.StatusOK},
		{"ipv6 loopback", Options{SetupAllowLoopback: true}, "[::1]:4000", nil, http.StatusOK},
		{"bypass disabled", Options{}, "127.0.0.1:4000", nil, http.StatusForbidden},
		{"same-host proxy (XFF)", Options{SetupAllowLoopback: true}, "127.0.0.1:4000", map[string]string{"X-Forwarded-For": "198.51.100.7"}, http.StatusForbidden},
		{"same-host proxy (X-Real-IP)", Options{SetupAllowLoopback: true}, "127.0.0.1:4000", map[string]string{"X-Real-IP": "127.0.0.1"}, http.StatusForbidden},
		{"trust-proxy on", Options{SetupAllowLoopback: true, TrustProxy: true}, "127.0.0.1:4000", nil, http.StatusForbidden},
		{"remote", Options{SetupAllowLoopback: true}, "198.51.100.7:4000", nil, http.StatusForbidden},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := New(tc.opt, wp3Store(t), nil, nil).Handler()
			if w := wp3Request(h, http.MethodPost, "/api/auth/setup", `{"password":"initial-fixture"}`, tc.remote, tc.headers); w.Code != tc.want {
				t.Fatalf("setup = %d, want %d (%s)", w.Code, tc.want, w.Body)
			}
		})
	}
}

func TestSetupRejectsOverlongPassword(t *testing.T) {
	h := New(Options{SetupToken: wp3SetupToken}, wp3Store(t), nil, nil).Handler()
	long := strings.Repeat("口", 25) // 75 字节
	w := wp3Request(h, http.MethodPost, "/api/auth/setup", `{"password":"`+long+`","setupToken":"`+wp3SetupToken+`"}`, "203.0.113.9:5555", nil)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "72") {
		t.Fatalf("overlong setup = %d %s", w.Code, w.Body)
	}
}

func wp3PasswordServer(t *testing.T, opt Options) (http.Handler, *store.Store) {
	t.Helper()
	st := wp3Store(t)
	hash, _ := bcrypt.GenerateFromPassword([]byte("correct-horse"), bcrypt.MinCost)
	opt.PasswordHash = string(hash)
	return New(opt, st, nil, nil).Handler(), st
}

func TestConcurrentLoginLocksOut(t *testing.T) {
	h, _ := wp3PasswordServer(t, Options{})
	const n = 20
	const remote = "203.0.113.20:7000"
	codes := make(chan int, n)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for range n {
		wg.Go(func() {
			<-start
			codes <- wp3Request(h, http.MethodPost, "/api/auth/login", `{"password":"wrong-password"}`, remote, nil).Code
		})
	}
	close(start)
	wg.Wait()
	close(codes)
	wrong, limited := 0, 0
	for code := range codes {
		switch code {
		case http.StatusUnauthorized:
			wrong++
		case http.StatusTooManyRequests:
			limited++
		default:
			t.Errorf("unexpected status %d", code)
		}
	}
	if wrong > loginMaxFails || wrong+limited != n {
		t.Fatalf("bcrypt attempts = %d (max %d), limited = %d", wrong, loginMaxFails, limited)
	}
	if w := wp3Request(h, http.MethodPost, "/api/auth/login", `{"password":"correct-horse"}`, remote, nil); w.Code != http.StatusTooManyRequests {
		t.Fatalf("correct password after lockout = %d, want 429", w.Code)
	}
}

func TestSuccessfulLoginReleasesReservation(t *testing.T) {
	h, _ := wp3PasswordServer(t, Options{})
	for range loginMaxFails * 3 {
		if w := wp3Request(h, http.MethodPost, "/api/auth/login", `{"password":"correct-horse"}`, "203.0.113.21:7000", nil); w.Code != http.StatusOK {
			t.Fatalf("successful logins must not accumulate failures: %d", w.Code)
		}
	}
}

func TestSpoofedXRealIPIgnored(t *testing.T) {
	cases := []struct {
		name   string
		opt    Options
		remote string
	}{
		{"trust-proxy off", Options{}, "203.0.113.30:7000"},
		{"untrusted proxy address", Options{TrustProxy: true}, "203.0.113.30:7000"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, _ := wp3PasswordServer(t, tc.opt)
			for i := range loginMaxFails {
				spoof := map[string]string{"X-Real-IP": "198.51.100." + string(rune('1'+i))}
				if w := wp3Request(h, http.MethodPost, "/api/auth/login", `{"password":"wrong-password"}`, tc.remote, spoof); w.Code != http.StatusUnauthorized {
					t.Fatalf("attempt %d = %d", i, w.Code)
				}
			}
			w := wp3Request(h, http.MethodPost, "/api/auth/login", `{"password":"wrong-password"}`, tc.remote, map[string]string{"X-Real-IP": "198.51.100.99"})
			if w.Code != http.StatusTooManyRequests {
				t.Fatalf("rotating X-Real-IP bypassed the limiter: %d", w.Code)
			}
		})
	}
}

func TestTrustedProxyXRealIPHonored(t *testing.T) {
	h, _ := wp3PasswordServer(t, Options{TrustProxy: true})
	const proxy = "127.0.0.1:9000"
	for range loginMaxFails {
		wp3Request(h, http.MethodPost, "/api/auth/login", `{"password":"wrong-password"}`, proxy, map[string]string{"X-Real-IP": "198.51.100.1"})
	}
	if w := wp3Request(h, http.MethodPost, "/api/auth/login", `{"password":"wrong-password"}`, proxy, map[string]string{"X-Real-IP": "198.51.100.1"}); w.Code != http.StatusTooManyRequests {
		t.Fatalf("forwarded client should be locked: %d", w.Code)
	}
	if w := wp3Request(h, http.MethodPost, "/api/auth/login", `{"password":"correct-horse"}`, proxy, map[string]string{"X-Real-IP": "198.51.100.2"}); w.Code != http.StatusOK {
		t.Fatalf("another forwarded client should not share the lock: %d", w.Code)
	}
}

func TestParseTrustedProxies(t *testing.T) {
	got, err := ParseTrustedProxies(" 10.0.0.0/8, 192.168.1.10 ,::1/128")
	if err != nil || len(got) != 3 || got[1].Bits() != 32 {
		t.Fatalf("parse = %v %v", got, err)
	}
	if _, err := ParseTrustedProxies("not-a-cidr"); err == nil {
		t.Fatal("invalid entry accepted")
	}
}

func TestLoginTrimsSpaceAndRejectsOverlong(t *testing.T) {
	h, _ := wp3PasswordServer(t, Options{})
	if w := wp3Request(h, http.MethodPost, "/api/auth/login", `{"password":"  correct-horse \n"}`, "203.0.113.40:7000", nil); w.Code != http.StatusOK {
		t.Fatalf("login with surrounding spaces = %d", w.Code)
	}
	long := strings.Repeat("a", maxPasswordBytes+1)
	if w := wp3Request(h, http.MethodPost, "/api/auth/login", `{"password":"`+long+`"}`, "203.0.113.40:7000", nil); w.Code != http.StatusBadRequest {
		t.Fatalf("overlong login = %d, want 400", w.Code)
	}
}

func TestAddPluginSourceRequiresPassword(t *testing.T) {
	st := wp3Store(t)
	hash, _ := bcrypt.GenerateFromPassword([]byte("correct-horse"), bcrypt.MinCost)
	mgr := pmarket.NewManager(st, t.TempDir(), func() *http.Client { return &http.Client{Timeout: time.Second} }, func() string { return "" })
	h := New(Options{PasswordHash: string(hash), PluginManager: mgr}, st, nil, nil).Handler()
	ck := testAdminCookies(t, h)
	if w := do(h, http.MethodPost, "/api/plugins/sources", `{"name":"x","url":"https://example.invalid/registry.json"}`, ck, "http://localhost"); w.Code != http.StatusBadRequest {
		t.Fatalf("add source without password = %d %s", w.Code, w.Body)
	}
	if w := do(h, http.MethodPost, "/api/plugins/sources", `{"name":"x","url":"https://example.invalid/registry.json","password":"wrong-password"}`, ck, "http://localhost"); w.Code != http.StatusForbidden {
		t.Fatalf("add source with wrong password = %d %s", w.Code, w.Body)
	}
}

func TestBackupMetaRequiresPasswordAndRedactsSecrets(t *testing.T) {
	h, st := wp3PasswordServer(t, Options{})
	ctx := t.Context()
	const aiKey = "sk-wp3-fixture-aikey-0123456789"
	const hook = "https://hooks.example.invalid/wp3-fixture-webhook"
	cfg := config.Default()
	cfg.AI.APIKey = aiKey
	cfg.HTTPProxy = "http://fixture-user:fixture-pass@localhost:7890"
	const optToken, cfgPluginKey, installedToken, pluginCfgSecret = "wp3-opt-token-fixture", "wp3-cfg-plugin-key-fixture", "wp3-installed-token-fixture", "wp3-plugin-cfg-secret-fixture"
	cfg.Stocks.Options["fixture"] = map[string]any{"apiToken": optToken, "interval_ms": 400}
	cfg.Plugins = []config.Plugin{{Dir: "/safe/plugin", Command: []string{"python", "main.py"}, Config: map[string]string{"api_key": cfgPluginKey, "region": "cn"}}}
	if err := st.SaveAppConfigWithAIKey(ctx, cfg, "db", time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SaveNotifyChannel(ctx, store.NotifyChannel{Kind: "webhook", Name: "wp3", Config: map[string]string{"url": hook}, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveInstalledPlugin(ctx, store.InstalledPluginRecord{ID: "stock/wp3", SourceID: "src", Version: "1.0.0", InstallDir: t.TempDir(), Runtime: "python", Command: []string{"python", "main.py"}, Enabled: true, Config: map[string]string{"token": installedToken, "region": "cn"}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := st.SavePluginConfig(ctx, "stock/wp3cfg", store.PluginConfig{Enabled: true, Config: map[string]string{"secret": pluginCfgSecret}}); err != nil {
		t.Fatal(err)
	}
	ck := testAdminCookies(t, h)
	if w := do(h, http.MethodGet, "/api/storage/backup-meta", "", ck, ""); w.Code == http.StatusOK || bytes.HasPrefix(w.Body.Bytes(), []byte("SQLite format")) {
		t.Fatalf("GET backup must not download the database: %d", w.Code)
	}
	if w := do(h, http.MethodPost, "/api/storage/backup-meta", `{}`, ck, "http://localhost"); w.Code != http.StatusBadRequest {
		t.Fatalf("backup without password = %d", w.Code)
	}
	if w := do(h, http.MethodPost, "/api/storage/backup-meta", `{"password":"wrong-password"}`, ck, "http://localhost"); w.Code != http.StatusForbidden {
		t.Fatalf("backup with wrong password = %d", w.Code)
	}

	inspect := func(body []byte) (aiRows, channels int) {
		t.Helper()
		path := filepath.Join(t.TempDir(), "backup.db")
		if err := os.WriteFile(path, body, 0o600); err != nil {
			t.Fatal(err)
		}
		db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path)+"?mode=ro")
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if err := db.QueryRow(`SELECT COUNT(*) FROM app_config WHERE key='ai_secret'`).Scan(&aiRows); err != nil {
			t.Fatal(err)
		}
		if err := db.QueryRow(`SELECT COUNT(*) FROM notify_channel`).Scan(&channels); err != nil {
			t.Fatal(err)
		}
		return aiRows, channels
	}

	w := do(h, http.MethodPost, "/api/storage/backup-meta", `{"password":"correct-horse"}`, ck, "http://localhost")
	if w.Code != http.StatusOK {
		t.Fatalf("redacted backup = %d %s", w.Code, w.Body)
	}
	body := w.Body.Bytes()
	pluginSecrets := []string{optToken, cfgPluginKey, installedToken, pluginCfgSecret}
	for _, secret := range append([]string{aiKey, hook, "fixture-pass"}, pluginSecrets...) {
		if bytes.Contains(body, []byte(secret)) {
			t.Fatalf("redacted backup still contains %q", secret)
		}
	}
	if ai, ch := inspect(body); ai != 0 || ch != 0 {
		t.Fatalf("redacted backup rows: ai_secret=%d notify_channel=%d", ai, ch)
	}

	w = do(h, http.MethodPost, "/api/storage/backup-meta", `{"password":"correct-horse","includeSecrets":true}`, ck, "http://localhost")
	if w.Code != http.StatusOK {
		t.Fatalf("full backup = %d %s", w.Code, w.Body)
	}
	if ai, ch := inspect(w.Body.Bytes()); ai != 1 || ch != 1 {
		t.Fatalf("full backup rows: ai_secret=%d notify_channel=%d", ai, ch)
	}
	for _, secret := range pluginSecrets {
		if !bytes.Contains(w.Body.Bytes(), []byte(secret)) {
			t.Fatalf("full backup should keep plugin secret %q", secret)
		}
	}
	if key, _ := st.LoadAIAPIKey(ctx); key != aiKey {
		t.Fatal("live database must keep the AI key after a redacted backup")
	}
}

func TestConfigGetMasksSecretsAndRoundTripKeepsThem(t *testing.T) {
	h, st := wp3PasswordServer(t, Options{})
	ck := testAdminCookies(t, h)
	const proxy = "http://fixture-user:fixture-pass@localhost:7890"
	put := `{"httpProxy":"` + proxy + `","stocks":{"options":{"fixture":{"apiToken":"fixture-token-value","interval_ms":400}}}}`
	if w := do(h, http.MethodPut, "/api/config", put, ck, "http://localhost"); w.Code != http.StatusOK || strings.Contains(w.Body.String(), "fixture-pass") || strings.Contains(w.Body.String(), "fixture-token-value") {
		t.Fatalf("save config = %d %s", w.Code, w.Body)
	}
	w := do(h, http.MethodGet, "/api/config", "", ck, "")
	if w.Code != http.StatusOK {
		t.Fatalf("get config = %d", w.Code)
	}
	for _, leaked := range []string{"fixture-pass", "fixture-user", "fixture-token-value"} {
		if strings.Contains(w.Body.String(), leaked) {
			t.Fatalf("GET /api/config leaks %q", leaked)
		}
	}
	var resp struct {
		Config map[string]any `json:"config"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if got, _ := resp.Config["httpProxy"].(string); !strings.HasPrefix(got, "http://"+config.SecretMask+"@localhost:7890") {
		t.Fatalf("masked proxy = %q", got)
	}
	body, _ := json.Marshal(resp.Config)
	if w := do(h, http.MethodPut, "/api/config", string(body), ck, "http://localhost"); w.Code != http.StatusOK {
		t.Fatalf("round trip = %d %s", w.Code, w.Body)
	}
	stored, _, _, _, err := st.LoadAppConfig(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if stored.HTTPProxy != proxy {
		t.Fatalf("round trip changed proxy to %q", stored.HTTPProxy)
	}
	if got := stored.Stocks.Options["fixture"]["apiToken"]; got != "fixture-token-value" {
		t.Fatalf("round trip changed option secret to %v", got)
	}
}
