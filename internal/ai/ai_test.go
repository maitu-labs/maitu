package ai

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"market-thermometer/internal/config"
)

const fixtureKey = "sk-fixture-abcdefgh1234"

func setEnv(t *testing.T, base, model, key string) {
	t.Helper()
	t.Setenv(envBaseURL, base)
	t.Setenv(envModel, model)
	t.Setenv(envAPIKey, key)
}

func dbAI(base, model, key string, enabled bool) config.AI {
	cfg := config.DefaultAI()
	cfg.BaseURL, cfg.Model, cfg.APIKey, cfg.Enabled = base, model, key, enabled
	return cfg
}

func TestEnvFallbackRejectsMissingOrUnsafeEndpoints(t *testing.T) {
	for _, tc := range []struct {
		base, model string
		want        bool
	}{
		{"https://api.example.com/v1", "m", true},
		{"http://127.0.0.1:8000/v1/", "m", true},
		{"", "m", false},
		{"https://api.example.com/v1", " ", false},
		{"ftp://api.example.com/v1", "m", false},
		{"https://user:pass@api.example.com/v1", "m", false},
		{"api.example.com/v1", "m", false},
	} {
		setEnv(t, tc.base, tc.model, "")
		rt := NewRuntime()
		if got := rt.Configured(); got != tc.want {
			t.Errorf("Configured(%q,%q)=%v want %v", tc.base, tc.model, got, tc.want)
		}
		if tc.want && rt.Status().Source != SourceEnv {
			t.Errorf("source = %q", rt.Status().Source)
		}
	}
	setEnv(t, "", "", "")
	if _, err := NewRuntime().Complete(t.Context(), "sys", "in"); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("unconfigured Complete: %v", err)
	}
}

func TestResolvePrefersDatabaseAndFallsBackToEnv(t *testing.T) {
	setEnv(t, "https://env.example.com/v1", "env-model", "sk-env-key-000000001111")
	rt := NewRuntime()
	if s, st := rt.Resolve(); s.Source != SourceEnv || s.Model != "env-model" || st.APIKeySet || !st.EnvAPIKeySet {
		t.Fatalf("default runtime should fall back to env: %+v %+v", s.Source, st)
	}
	rt.Apply(dbAI("https://db.example.com/v1", "db-model", fixtureKey, true), "")
	s, st := rt.Resolve()
	if s.Source != SourceDB || s.Model != "db-model" || s.APIKey != fixtureKey || !st.APIKeySet || st.APIKeyMask != "sk-***1234" {
		t.Fatalf("db config not preferred: source=%s model=%s status=%+v", s.Source, s.Model, st)
	}
	if s.Timeout.Seconds() != 60 || s.MaxToolSteps != 8 || s.DailyLimit != 100 || s.Temperature != 0.2 {
		t.Fatalf("defaults not applied: %+v", s.Timeout)
	}
	// 数据库填写了地址但关闭：视为关闭，不再回退环境变量。
	rt.Apply(dbAI("https://db.example.com/v1", "db-model", fixtureKey, false), "")
	if _, st := rt.Resolve(); st.Source != SourceNone || st.EffectiveConfigured || st.Reason == "" {
		t.Fatalf("disabled db config should be off: %+v", st)
	}
	// 数据库未填写地址/模型（即使 enabled）：回退环境变量。
	rt.Apply(dbAI("", "", "", true), "")
	if s, _ := rt.Resolve(); s.Source != SourceEnv || s.APIKey != "sk-env-key-000000001111" {
		t.Fatalf("empty db fields should fall back to env: %s", s.Source)
	}
	// 数据库无密钥：环境变量密钥只在同主机时复用。
	rt.Apply(dbAI("https://other.example.com/v1", "db-model", "", true), "")
	if s, _ := rt.Resolve(); s.APIKey != "" {
		t.Fatal("env key must not be sent to a different db host")
	}
	rt.Apply(dbAI("https://ENV.example.com/v2", "db-model", "", true), "")
	if s, _ := rt.Resolve(); s.APIKey != "sk-env-key-000000001111" {
		t.Fatal("env key should be reused for the same host")
	}
}

func TestCompleteSendsChatRequestAndStripsFence(t *testing.T) {
	setEnv(t, "", "", "")
	var got struct {
		Model       string              `json:"model"`
		Messages    []map[string]string `json:"messages"`
		Temperature float64             `json:"temperature"`
	}
	var auth, path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth, path = r.Header.Get("Authorization"), r.URL.Path
		_ = json.NewDecoder(r.Body).Decode(&got)
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": "```json\n{\"ok\":true}\n```"}}}})
	}))
	defer srv.Close()
	rt := NewRuntime()
	cfg := dbAI(srv.URL+"/v1/", "fixture-model", fixtureKey, true)
	cfg.Temperature = 0.7
	rt.Apply(cfg, "")
	out, err := rt.Complete(t.Context(), "system text", "user text")
	if err != nil {
		t.Fatal(err)
	}
	if out != `{"ok":true}` {
		t.Fatalf("content = %q", out)
	}
	if path != "/v1/chat/completions" || auth != "Bearer "+fixtureKey || got.Model != "fixture-model" || len(got.Messages) != 2 || got.Temperature != 0.7 ||
		got.Messages[0]["role"] != "system" || got.Messages[0]["content"] != "system text" || got.Messages[1]["content"] != "user text" {
		t.Fatalf("request path=%q body=%+v", path, got)
	}
	// 热更新：改模型后下一次调用立即生效。
	cfg.Model = "hot-model"
	rt.Apply(cfg, "")
	if _, err := rt.Complete(t.Context(), "s", "i"); err != nil || got.Model != "hot-model" {
		t.Fatalf("hot reload not applied: model=%s err=%v", got.Model, err)
	}
}

func TestCompleteErrorsDoNotLeakUpstream(t *testing.T) {
	setEnv(t, "", "", "")
	redirected := false
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { redirected = true }))
	defer target.Close()
	for name, handler := range map[string]http.HandlerFunc{
		"status": func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "secret upstream detail "+fixtureKey, http.StatusBadGateway)
		},
		"unauthorized": func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "invalid key "+fixtureKey, http.StatusUnauthorized)
		},
		"empty": func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(`{"choices":[]}`)) },
		"redirect": func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, target.URL, http.StatusFound)
		},
	} {
		srv := httptest.NewServer(handler)
		rt := NewRuntime()
		rt.backoff = []time.Duration{time.Millisecond, time.Millisecond}
		rt.Apply(dbAI(srv.URL, "m", fixtureKey, true), "")
		_, err := rt.Complete(t.Context(), "s", "i")
		srv.Close()
		if err == nil || strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), srv.URL) || strings.Contains(err.Error(), fixtureKey) {
			t.Errorf("%s: err=%v", name, err)
		}
		// 上游摘要只取 JSON 错误体字段：纯文本 / HTML 正文一律不外露。
		if ce := AsCallError(err); ce == nil || strings.Contains(ce.Upstream, "secret") || strings.Contains(ce.Upstream, fixtureKey) {
			t.Errorf("%s: upstream=%+v", name, ce)
		}
	}
	if redirected {
		t.Fatal("redirect was followed with the API key")
	}
}

func TestMaskAndMergeKeepStoredKey(t *testing.T) {
	for key, want := range map[string]string{"": "", "abc": "***", "abcdefgh12": "***12", fixtureKey: "sk-***1234"} {
		if got := MaskKey(key); got != want {
			t.Errorf("MaskKey(%q)=%q want %q", key, got, want)
		}
	}
	prev := dbAI("https://api.deepseek.com/v1", "deepseek-chat", fixtureKey, true)
	cases := []struct {
		name, base, submitted string
		clear                 bool
		want                  string
		wantErr               bool
	}{
		{"empty keeps", prev.BaseURL, "", false, fixtureKey, false},
		{"mask keeps", prev.BaseURL, MaskKey(fixtureKey), false, fixtureKey, false},
		{"any mask keeps", prev.BaseURL, "sk-***9999", false, fixtureKey, false},
		{"new replaces", prev.BaseURL, " sk-new-key ", false, "sk-new-key", false},
		{"clear wins", prev.BaseURL, "sk-new-key", true, "", false},
		{"path change same host keeps", "https://API.deepseek.com/beta", "", false, fixtureKey, false},
		{"host change refuses", "https://evil.example.com/v1", "", false, "", true},
		{"host change with new key", "https://other.example.com/v1", "sk-other", false, "sk-other", false},
		{"blank base keeps dormant key", "", "", false, fixtureKey, false},
	}
	for _, tc := range cases {
		got, err := MergeKey(prev, tc.base, tc.submitted, tc.clear)
		if (err != nil) != tc.wantErr || got != tc.want {
			t.Errorf("%s: got %q err=%v", tc.name, got, err)
		}
		if err != nil && strings.Contains(err.Error(), fixtureKey) {
			t.Errorf("%s: error leaks key", tc.name)
		}
	}
	unsaved := dbAI("", "", fixtureKey, false)
	if _, err := MergeKey(unsaved, "https://new.example.com/v1", "", false); err == nil {
		t.Fatal("a key saved without base URL must not be attached to a new host")
	}
}

func TestProbeSettingsReuseKeyOnlyForSameHost(t *testing.T) {
	setEnv(t, "https://env.example.com/v1", "env-model", "sk-env-key-000000001111")
	rt := NewRuntime()
	rt.Apply(dbAI("https://db.example.com/v1", "db-model", fixtureKey, true), "")
	s, err := rt.ProbeSettings(ProbeRequest{})
	if err != nil || s.APIKey != fixtureKey || s.Model != "db-model" {
		t.Fatalf("empty form should use saved config: %v", err)
	}
	s, _ = rt.ProbeSettings(ProbeRequest{BaseURL: "https://db.example.com/v2", Model: "x"})
	if s.APIKey != fixtureKey {
		t.Fatal("same host should reuse saved key")
	}
	s, _ = rt.ProbeSettings(ProbeRequest{BaseURL: "https://env.example.com/v1", Model: "x"})
	if s.APIKey != "sk-env-key-000000001111" {
		t.Fatal("env host should reuse env key")
	}
	s, _ = rt.ProbeSettings(ProbeRequest{BaseURL: "https://evil.example.com/v1", Model: "x", APIKey: MaskKey(fixtureKey)})
	if s.APIKey != "" {
		t.Fatal("stored key must not go to another host, even when the mask is submitted")
	}
	s, _ = rt.ProbeSettings(ProbeRequest{BaseURL: "https://evil.example.com/v1", Model: "x", APIKey: "sk-typed"})
	if s.APIKey != "sk-typed" || s.Timeout > probeTimeout {
		t.Fatalf("typed key should be used: timeout=%v", s.Timeout)
	}
	if _, err := rt.ProbeSettings(ProbeRequest{BaseURL: "ftp://x", Model: "m"}); err == nil {
		t.Fatal("unsafe url accepted")
	}
	if _, err := rt.ProbeSettings(ProbeRequest{BaseURL: "https://x.example.com/v1"}); err == nil {
		t.Fatal("missing model accepted")
	}
}

func TestProbeReportsLatencyAndScrubsKey(t *testing.T) {
	setEnv(t, "", "", "")
	var maxTokens float64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		maxTokens, _ = body["max_tokens"].(float64)
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": "OK " + fixtureKey}}}})
	}))
	defer srv.Close()
	rt := NewRuntime()
	rt.Apply(dbAI(srv.URL+"/v1", "probe-model", fixtureKey, true), "")
	s, err := rt.ProbeSettings(ProbeRequest{})
	if err != nil {
		t.Fatal(err)
	}
	res := rt.Probe(t.Context(), s)
	if !res.OK || res.Model != "probe-model" || strings.Contains(res.ReplyPreview, fixtureKey) || !strings.HasPrefix(res.ReplyPreview, "OK") || maxTokens != probeMaxTokens {
		t.Fatalf("probe = %+v maxTokens=%v", res, maxTokens)
	}
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, fixtureKey, http.StatusUnauthorized)
	}))
	defer bad.Close()
	res = rt.Probe(t.Context(), Settings{BaseURL: bad.URL, Model: "m", APIKey: fixtureKey, Timeout: probeTimeout})
	if res.OK || !strings.Contains(res.Error, "API Key") || strings.Contains(res.Error, fixtureKey) {
		t.Fatalf("failed probe = %+v", res)
	}
}

func TestUseProxyRoutesThroughConfiguredProxy(t *testing.T) {
	setEnv(t, "", "", "")
	var proxied string
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxied = r.URL.String()
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": "via proxy"}}}})
	}))
	defer proxy.Close()
	rt := NewRuntime()
	cfg := dbAI("http://model.invalid/v1", "m", "", true)
	cfg.UseProxy = true
	rt.Apply(cfg, proxy.URL)
	out, err := rt.Complete(t.Context(), "s", "i")
	if err != nil || out != "via proxy" || proxied != "http://model.invalid/v1/chat/completions" {
		t.Fatalf("out=%q err=%v proxied=%q", out, err, proxied)
	}
}

func TestUseProxyOffConnectsDirectly(t *testing.T) {
	setEnv(t, "", "", "")
	var proxied bool
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { proxied = true }))
	defer proxy.Close()
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": "direct"}}}})
	}))
	defer model.Close()
	t.Setenv("HTTP_PROXY", proxy.URL)
	t.Setenv("http_proxy", proxy.URL)
	t.Setenv("NO_PROXY", "")
	t.Setenv("no_proxy", "")
	rt := NewRuntime()
	// 环境代理默认不代理回环地址，所以除了请求结果，还直接检查 transport 的 Proxy 设置。
	rt.Apply(dbAI(model.URL, "m", "", true), proxy.URL)
	if out, err := rt.Complete(t.Context(), "s", "i"); err != nil || out != "direct" || proxied {
		t.Fatalf("out=%q err=%v proxied=%v", out, err, proxied)
	}
	if rt.transport.Proxy != nil {
		t.Fatal("UseProxy=false must not read proxy environment variables")
	}
	s, _ := rt.Resolve()
	s.Source = SourceEnv
	if rt.client(s); rt.transport.Proxy == nil {
		t.Fatal("env-sourced config keeps the legacy environment proxy behaviour")
	}
}

func TestLeaksKey(t *testing.T) {
	setEnv(t, "", "", "sk-env-key-000000001111")
	rt := NewRuntime()
	rt.Apply(dbAI("https://db.example.com/v1", "m", fixtureKey, true), "")
	if !rt.LeaksKey("x"+fixtureKey) || !rt.LeaksKey("sk-env-key-000000001111") || rt.LeaksKey("clean") {
		t.Fatal("LeaksKey mismatch")
	}
}

func TestStripCodeFence(t *testing.T) {
	for in, want := range map[string]string{
		"plain":                       "plain",
		"```\nbody\n```":              "body",
		"  ```markdown\r\nx\r\n```  ": "x",
		"```json\n{}\n``` trailing":   "```json\n{}\n``` trailing",
	} {
		if got := StripCodeFence(in); got != want {
			t.Errorf("StripCodeFence(%q)=%q want %q", in, got, want)
		}
	}
}

func TestNilRuntimeFallsBackToEnv(t *testing.T) {
	setEnv(t, "https://env.example.com/v1", "env-model", "")
	var rt *Runtime
	if !rt.Configured() || rt.Status().Source != SourceEnv || rt.LeaksKey("x") {
		t.Fatal("nil runtime should behave like a default runtime")
	}
}
