package web

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

const p10TestKey = "sk-p10-secret-key-0000abcd"

// fakeModel 是最小 OpenAI 兼容服务，记录收到的模型名与 Authorization。
func fakeModel(t *testing.T, reply string) (*httptest.Server, *atomic.Value, *atomic.Value) {
	t.Helper()
	var model, auth atomic.Value
	model.Store("")
	auth.Store("")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		model.Store(body.Model)
		auth.Store(r.Header.Get("Authorization"))
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": reply}}}})
	}))
	t.Cleanup(srv.Close)
	return srv, &model, &auth
}

func aiRequest(t *testing.T, h http.Handler, cookie *http.Cookie, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var raw []byte
	switch v := body.(type) {
	case nil:
	case []byte:
		raw = v
	default:
		raw, _ = json.Marshal(v)
	}
	req := httptest.NewRequest(method, "http://localhost"+path, bytes.NewReader(raw))
	req.Header.Set("Origin", "http://localhost")
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return &buf
}

func clearAIEnv(t *testing.T) {
	t.Setenv("MT_RESEARCH_AI_BASE_URL", "")
	t.Setenv("MT_RESEARCH_AI_MODEL", "")
	t.Setenv("MT_RESEARCH_AI_API_KEY", "")
}

func saveAI(t *testing.T, h http.Handler, cookie *http.Cookie, body map[string]any, want int) map[string]any {
	t.Helper()
	rec := aiRequest(t, h, cookie, http.MethodPut, "/api/ai/config", body)
	if rec.Code != want {
		t.Fatalf("PUT /api/ai/config = %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), p10TestKey) {
		t.Fatalf("PUT response leaks the API key: %s", rec.Body.String())
	}
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return out
}

func TestAIConfigNeverReturnsPlaintextKey(t *testing.T) {
	clearAIEnv(t)
	logs := captureLogs(t)
	h, cookie, st := newConfigTestServer(t, func(context.Context) error { return nil })
	out := saveAI(t, h, cookie, map[string]any{"enabled": true, "provider": "deepseek", "baseUrl": "https://api.deepseek.com/v1", "model": "deepseek-chat", "apiKey": p10TestKey}, http.StatusOK)
	status := out["status"].(map[string]any)
	if status["apiKeySet"] != true || status["apiKeyMask"] != "sk-***abcd" || status["source"] != "db" || status["effectiveConfigured"] != true {
		t.Fatalf("status = %+v", status)
	}
	if key, _ := st.LoadAIAPIKey(t.Context()); key != p10TestKey {
		t.Fatal("key was not stored")
	}
	for _, path := range []string{"/api/config", "/api/ai/config", "/api/audit?limit=50"} {
		rec := aiRequest(t, h, cookie, http.MethodGet, path, nil)
		if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), p10TestKey) || strings.Contains(rec.Body.String(), "sk-p10-secret") {
			t.Fatalf("GET %s leaks key or failed: %d %s", path, rec.Code, rec.Body.String())
		}
	}
	var cfgResp struct {
		Config        map[string]any `json:"config"`
		AIStatus      map[string]any `json:"aiStatus"`
		HotReloadKeys []string       `json:"hotReloadKeys"`
	}
	_ = json.Unmarshal(aiRequest(t, h, cookie, http.MethodGet, "/api/config", nil).Body.Bytes(), &cfgResp)
	if _, has := cfgResp.Config["ai"].(map[string]any)["apiKey"]; has || cfgResp.AIStatus["apiKeySet"] != true || !slices.Contains(cfgResp.HotReloadKeys, "ai") {
		t.Fatalf("config.ai must not carry apiKey; aiStatus=%+v hot=%v", cfgResp.AIStatus, cfgResp.HotReloadKeys)
	}
	var flat map[string]any
	_ = json.Unmarshal(aiRequest(t, h, cookie, http.MethodGet, "/api/ai/config", nil).Body.Bytes(), &flat)
	if flat["apiKey"] != "" || flat["apiKeySet"] != true || flat["apiKeyMask"] != "sk-***abcd" || flat["source"] != "db" || flat["effectiveConfigured"] != true {
		t.Fatalf("flat ai config fields = %+v", flat)
	}
	if strings.Contains(logs.String(), p10TestKey) {
		t.Fatal("logs contain the API key")
	}
}

// 关键回归：前端拉取 GET /api/config 后只改新闻源/代理并整份 PUT，库内真实密钥绝不能被清空或写成掩码。
func TestFullConfigPutKeepsStoredAIKey(t *testing.T) {
	clearAIEnv(t)
	h, cookie, st := newConfigTestServer(t, func(context.Context) error { return nil })
	saveAI(t, h, cookie, map[string]any{"enabled": true, "provider": "deepseek", "baseUrl": "https://api.deepseek.com/v1", "model": "deepseek-chat", "apiKey": p10TestKey}, http.StatusOK)
	assertKey := func(step, want string) {
		t.Helper()
		if key, _ := st.LoadAIAPIKey(t.Context()); key != want {
			t.Fatalf("%s: stored key changed (set=%v)", step, key != "")
		}
	}
	roundTrip := func(step string, mutate func(cfg map[string]any)) {
		t.Helper()
		var resp struct {
			Config map[string]any `json:"config"`
		}
		_ = json.Unmarshal(aiRequest(t, h, cookie, http.MethodGet, "/api/config", nil).Body.Bytes(), &resp)
		mutate(resp.Config)
		rec := aiRequest(t, h, cookie, http.MethodPut, "/api/config", resp.Config)
		if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), p10TestKey) {
			t.Fatalf("%s: PUT = %d %s", step, rec.Code, rec.Body.String())
		}
	}
	roundTrip("news sources", func(cfg map[string]any) {
		cfg["news"].(map[string]any)["sources"] = []string{"sina_724"}
		cfg["httpProxy"] = "http://127.0.0.1:7890"
	})
	assertKey("news sources", p10TestKey)
	roundTrip("empty key", func(cfg map[string]any) { cfg["ai"].(map[string]any)["apiKey"] = "" })
	assertKey("empty key", p10TestKey)
	roundTrip("mask", func(cfg map[string]any) { cfg["ai"].(map[string]any)["apiKey"] = "sk-***abcd" })
	assertKey("mask", p10TestKey)
	roundTrip("old client without ai", func(cfg map[string]any) { delete(cfg, "ai") })
	assertKey("old client without ai", p10TestKey)
	stored, _, _, _, _ := st.LoadAppConfig(t.Context())
	if stored.AI.Model != "deepseek-chat" || !stored.AI.Enabled || len(stored.News.Sources) != 1 {
		t.Fatalf("ai settings lost on save without ai section: %+v", stored.AI.Model)
	}
	// 重置系统配置也不清除 AI 配置与密钥。
	if rec := aiRequest(t, h, cookie, http.MethodPost, "/api/config/reset", nil); rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), p10TestKey) {
		t.Fatalf("reset = %d %s", rec.Code, rec.Body.String())
	}
	assertKey("reset", p10TestKey)
	// 换主机而不填新密钥：拒绝，原密钥保留。
	rec := aiRequest(t, h, cookie, http.MethodPut, "/api/ai/config", map[string]any{"enabled": true, "baseUrl": "https://evil.example.com/v1", "model": "x"})
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "重新填写") {
		t.Fatalf("host change without key = %d %s", rec.Code, rec.Body.String())
	}
	var full struct {
		Config map[string]any `json:"config"`
	}
	_ = json.Unmarshal(aiRequest(t, h, cookie, http.MethodGet, "/api/config", nil).Body.Bytes(), &full)
	full.Config["ai"].(map[string]any)["baseUrl"] = "https://evil.example.com/v1"
	if rec := aiRequest(t, h, cookie, http.MethodPut, "/api/config", full.Config); rec.Code != http.StatusBadRequest {
		t.Fatalf("host change via full put = %d", rec.Code)
	}
	assertKey("host change rejected", p10TestKey)
	// 显式清空才清空。
	roundTrip("clear", func(cfg map[string]any) { cfg["ai"].(map[string]any)["clearApiKey"] = true })
	assertKey("clear", "")
}

func TestAIConfigSaveHotReloadsRuntimeAndNewsTags(t *testing.T) {
	clearAIEnv(t)
	srv, model, auth := fakeModel(t, `{"buyLogic":"and","buyRules":[{"type":"rsi","op":"lt","param1":14,"value":30}],"sellLogic":"and","sellRules":[],"stopLossPct":0.1}`)
	var reloads atomic.Int32
	h, cookie, st := newConfigTestServer(t, func(context.Context) error { reloads.Add(1); return nil })
	draft := func() int {
		rec := aiRequest(t, h, cookie, http.MethodPost, "/api/ai/strategy-draft", map[string]any{"text": "RSI 低于 30 买入", "model": true})
		if rec.Code != http.StatusOK {
			t.Logf("draft: %d %s", rec.Code, rec.Body.String())
		}
		return rec.Code
	}
	if code := draft(); code != http.StatusBadRequest {
		t.Fatalf("unconfigured draft = %d", code)
	}
	out := saveAI(t, h, cookie, map[string]any{"enabled": true, "provider": "custom", "baseUrl": srv.URL + "/v1", "model": "model-a", "apiKey": p10TestKey, "newsLlmTags": true}, http.StatusOK)
	if out["newsLlmTags"] != true || reloads.Load() == 0 {
		t.Fatalf("save did not reload or persist news tags: %+v reloads=%d", out, reloads.Load())
	}
	if code := draft(); code != http.StatusOK || model.Load() != "model-a" || auth.Load() != "Bearer "+p10TestKey {
		t.Fatalf("hot config not used: code=%d model=%v", code, model.Load())
	}
	saveAI(t, h, cookie, map[string]any{"enabled": true, "provider": "custom", "baseUrl": srv.URL + "/v1", "model": "model-b"}, http.StatusOK)
	if code := draft(); code != http.StatusOK || model.Load() != "model-b" || auth.Load() != "Bearer "+p10TestKey {
		t.Fatalf("second save should hot apply and keep key: code=%d model=%v", code, model.Load())
	}
	stored, _, _, _, _ := st.LoadAppConfig(t.Context())
	if !stored.News.LLMTags || stored.AI.Model != "model-b" {
		t.Fatalf("stored = %+v", stored.AI)
	}
	// 非法参数被拒绝。
	for _, bad := range []map[string]any{
		{"baseUrl": "ftp://x"}, {"baseUrl": "https://u:p@x.example.com"}, {"temperature": 3}, {"maxToolSteps": 99}, {"provider": "not a provider!"}, {"unknownField": 1},
	} {
		saveAI(t, h, cookie, bad, http.StatusBadRequest)
	}
}

func TestAIConfigEnvFallbackStatus(t *testing.T) {
	t.Setenv("MT_RESEARCH_AI_BASE_URL", "https://env.example.com/v1")
	t.Setenv("MT_RESEARCH_AI_MODEL", "env-model")
	t.Setenv("MT_RESEARCH_AI_API_KEY", p10TestKey)
	h, cookie, _ := newConfigTestServer(t, nil)
	rec := aiRequest(t, h, cookie, http.MethodGet, "/api/ai/config", nil)
	var out struct {
		Status map[string]any `json:"status"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if out.Status["source"] != "env" || out.Status["envApiKeySet"] != true || out.Status["apiKeySet"] != false || strings.Contains(rec.Body.String(), p10TestKey) {
		t.Fatalf("env fallback status = %s", rec.Body.String())
	}
}

func TestAITestProbesAndRateLimits(t *testing.T) {
	clearAIEnv(t)
	logs := captureLogs(t)
	srv, model, auth := fakeModel(t, "OK")
	h, cookie, _ := newConfigTestServer(t, nil)
	if rec := aiRequest(t, h, cookie, http.MethodPost, "/api/ai/test", map[string]any{}); rec.Code != http.StatusBadRequest {
		t.Fatalf("unconfigured test = %d %s", rec.Code, rec.Body.String())
	}
	saveAI(t, h, cookie, map[string]any{"enabled": true, "baseUrl": srv.URL + "/v1", "model": "saved-model", "apiKey": p10TestKey}, http.StatusOK)
	probe := func(body map[string]any) (int, map[string]any) {
		rec := aiRequest(t, h, cookie, http.MethodPost, "/api/ai/test", body)
		if strings.Contains(rec.Body.String(), p10TestKey) {
			t.Fatalf("test response leaks key: %s", rec.Body.String())
		}
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}
	code, out := probe(map[string]any{})
	if code != http.StatusOK || out["ok"] != true || out["model"] != "saved-model" || out["replyPreview"] != "OK" || auth.Load() != "Bearer "+p10TestKey {
		t.Fatalf("saved-config probe = %d %+v", code, out)
	}
	// 临时表单（未保存）：同主机复用已存密钥，表单模型生效。
	code, out = probe(map[string]any{"baseUrl": srv.URL + "/v1", "model": "form-model", "apiKey": "sk-***abcd"})
	if code != http.StatusOK || out["ok"] != true || model.Load() != "form-model" || auth.Load() != "Bearer "+p10TestKey {
		t.Fatalf("form probe = %d %+v", code, out)
	}
	// 其他主机：不带已存密钥。
	other, _, otherAuth := fakeModel(t, "OK")
	if code, _ = probe(map[string]any{"baseUrl": strings.Replace(other.URL, "127.0.0.1", "localhost", 1) + "/v1", "model": "m"}); code != http.StatusOK || otherAuth.Load() != "" {
		t.Fatalf("stored key sent to another host: %v", otherAuth.Load())
	}
	limited := false
	for range aiTestMax + 1 {
		if code, out = probe(map[string]any{}); code == http.StatusTooManyRequests {
			limited = true
			break
		}
	}
	// 本机限频要和模型服务的失败区分开：单独的 kind，页面不会显示成“连不上”。
	if !limited || out["kind"] != "local_rate" || !strings.Contains(fmt.Sprint(out["error"]), "本机限频") {
		t.Fatalf("ai test is not rate limited distinctly: %+v", out)
	}
	// 最近调用记录：新的在前，用途是“测试连接”，不含密钥与地址。
	rec := aiRequest(t, h, cookie, http.MethodGet, "/api/ai/calls", nil)
	var calls struct {
		Calls []map[string]any `json:"calls"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &calls); err != nil || rec.Code != http.StatusOK || len(calls.Calls) == 0 || len(calls.Calls) > 10 {
		t.Fatalf("recent calls = %d %s", rec.Code, rec.Body.String())
	}
	if first := calls.Calls[0]; first["purpose"] != "测试连接" || first["ok"] != true || first["attempts"] != float64(1) {
		t.Fatalf("recent call = %+v", first)
	}
	if strings.Contains(rec.Body.String(), p10TestKey) || strings.Contains(rec.Body.String(), srv.URL) {
		t.Fatalf("recent calls leak: %s", rec.Body.String())
	}
	if strings.Contains(logs.String(), p10TestKey) {
		t.Fatal("logs contain the API key")
	}
}

func TestAIConfigSavesThinkingAndValidatesExtraBody(t *testing.T) {
	clearAIEnv(t)
	h, cookie, _ := newConfigTestServer(t, nil)
	out := saveAI(t, h, cookie, map[string]any{"enabled": false, "baseUrl": "https://api.example.com/v1", "model": "m", "thinking": "medium", "extraBody": `{"top_k": 20}`}, http.StatusOK)
	cfg, _ := out["config"].(map[string]any)
	if cfg["thinking"] != "medium" || cfg["extraBody"] != `{"top_k": 20}` {
		t.Fatalf("saved = %+v", cfg)
	}
	// 旧请求不带 thinking：按关闭保存。
	out = saveAI(t, h, cookie, map[string]any{"enabled": false, "baseUrl": "https://api.example.com/v1", "model": "m"}, http.StatusOK)
	if cfg, _ = out["config"].(map[string]any); cfg["thinking"] != "off" {
		t.Fatalf("default thinking = %+v", cfg)
	}
	saveAI(t, h, cookie, map[string]any{"baseUrl": "https://api.example.com/v1", "model": "m", "thinking": "max"}, http.StatusBadRequest)
	saveAI(t, h, cookie, map[string]any{"baseUrl": "https://api.example.com/v1", "model": "m", "extraBody": `{"messages": []}`}, http.StatusBadRequest)
	saveAI(t, h, cookie, map[string]any{"baseUrl": "https://api.example.com/v1", "model": "m", "extraBody": `[1]`}, http.StatusBadRequest)
	// 测试连接的表单值同样校验。
	if rec := aiRequest(t, h, cookie, http.MethodPost, "/api/ai/test", map[string]any{"baseUrl": "https://api.example.com/v1", "model": "m", "extraBody": `{"model":"x"}`}); rec.Code != http.StatusBadRequest {
		t.Fatalf("probe with bad extra body = %d", rec.Code)
	}
	if rec := aiRequest(t, h, cookie, http.MethodPost, "/api/ai/test", map[string]any{"baseUrl": "https://api.example.com/v1", "model": "m", "thinking": "max"}); rec.Code != http.StatusBadRequest {
		t.Fatalf("probe with bad level = %d", rec.Code)
	}
}
