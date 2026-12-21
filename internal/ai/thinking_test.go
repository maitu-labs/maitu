package ai

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestDetectProviderByHostname(t *testing.T) {
	for base, want := range map[string]string{
		"https://api.deepseek.com":                          dialectDeepSeek,
		"https://api.deepseek.com/v1":                       dialectDeepSeek,
		"http://api.deepseek.com:18931/v1":                  dialectDeepSeek, // 端口不影响识别（评审实例用 --add-host 指到回放桩）
		"https://dashscope.aliyuncs.com/compatible-mode/v1": dialectEnableThinking,
		"https://api.siliconflow.cn/v1":                     dialectEnableThinking,
		"https://api.openai.com/v1":                         dialectOpenAI,
		"https://openrouter.ai/api/v1":                      dialectOpenRouter,
		"https://ark.cn-beijing.volces.com/api/v3":          dialectThinkingType,
		"https://api.moonshot.cn/v1":                        dialectThinkingType,
		"https://open.bigmodel.cn/api/paas/v4":              dialectThinkingType,
		"https://api.z.ai/api/paas/v4":                      dialectThinkingType,
		"http://127.0.0.1:11434/v1":                         dialectGeneric,
		"https://deepseek.example.com/v1":                   dialectGeneric, // 只认主机名，不按子串猜
		"https://evil-volces.com/v1":                        dialectGeneric,
	} {
		if _, got := detectProvider(base); got != want {
			t.Errorf("%s: dialect=%s want %s", base, got, want)
		}
	}
}

func TestThinkingParamsPerDialect(t *testing.T) {
	m := func(s string) map[string]any {
		var out map[string]any
		_ = json.Unmarshal([]byte(s), &out)
		return out
	}
	for _, tc := range []struct {
		dialect, level, want string
	}{
		{dialectDeepSeek, ThinkOff, `{"thinking":{"type":"disabled"}}`},
		{dialectDeepSeek, ThinkLow, `{"thinking":{"type":"enabled"},"reasoning_effort":"low"}`},
		{dialectDeepSeek, ThinkMedium, `{"thinking":{"type":"enabled"},"reasoning_effort":"high"}`},
		{dialectDeepSeek, ThinkHigh, `{"thinking":{"type":"enabled"},"reasoning_effort":"max"}`},
		{dialectThinkingType, ThinkOff, `{"thinking":{"type":"disabled"}}`},
		{dialectThinkingType, ThinkHigh, `{"thinking":{"type":"enabled"}}`},
		{dialectEnableThinking, ThinkOff, `{"enable_thinking":false}`},
		{dialectEnableThinking, ThinkMedium, `{"enable_thinking":true,"thinking_budget":4096}`},
		{dialectOpenAI, ThinkOff, `{"reasoning_effort":"none"}`},
		{dialectOpenAI, ThinkLow, `{"reasoning_effort":"low"}`},
		{dialectOpenRouter, ThinkOff, `{"reasoning":{"effort":"none"}}`},
		{dialectOpenRouter, ThinkHigh, `{"reasoning":{"effort":"high"}}`},
		{dialectGeneric, ThinkOff, `{"thinking":{"type":"disabled"},"enable_thinking":false,"chat_template_kwargs":{"enable_thinking":false}}`},
		{dialectGeneric, ThinkLow, `{"reasoning_effort":"low"}`},
	} {
		got, _ := json.Marshal(thinkingParams(tc.dialect, tc.level))
		if !reflect.DeepEqual(m(string(got)), m(tc.want)) {
			t.Errorf("%s/%s = %s want %s", tc.dialect, tc.level, got, tc.want)
		}
	}
	for _, d := range []string{dialectDeepSeek, dialectEnableThinking, dialectGeneric} {
		if thinkingParams(d, ThinkAuto) != nil {
			t.Errorf("%s/auto must send nothing", d)
		}
	}
	if got := describeParams(thinkingParams(dialectDeepSeek, ThinkLow)); got != "reasoning_effort=low，thinking.type=enabled" {
		t.Errorf("describe = %q", got)
	}
}

func TestCallLevelFollowsPurpose(t *testing.T) {
	s := Settings{Thinking: ThinkHigh}
	ctx := context.Background()
	if got := callLevel(ctx, s); got != ThinkOff {
		t.Fatalf("unmarked purposes must stay off, got %s", got)
	}
	if got := callLevel(WithReasoning(ctx), s); got != ThinkHigh {
		t.Fatalf("reasoning purposes follow the setting, got %s", got)
	}
	if got := callLevel(WithThinking(WithReasoning(ctx), ThinkLow), s); got != ThinkLow {
		t.Fatalf("explicit level wins, got %s", got)
	}
}

// proxyModel 冒充 HTTP 代理：请求按真实服务商主机名发出（识别服务商），落到这里由测试检查请求体。
type proxyModel struct {
	mu     sync.Mutex
	bodies []map[string]any
	hosts  []string
	reply  func(n int, body map[string]any, w http.ResponseWriter)
}

func (p *proxyModel) start(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		p.mu.Lock()
		p.bodies = append(p.bodies, body)
		p.hosts = append(p.hosts, r.URL.Host)
		n := len(p.bodies)
		p.mu.Unlock()
		p.reply(n, body, w)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func (p *proxyModel) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.bodies)
}

func (p *proxyModel) body(i int) map[string]any {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.bodies[i]
}

func okWithUsage(w http.ResponseWriter, reasoning string, reasoningTokens int) {
	msg := map[string]any{"role": "assistant", "content": "OK"}
	if reasoning != "" {
		msg["reasoning_content"] = reasoning
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"choices": []any{map[string]any{"message": msg, "finish_reason": "stop"}},
		"usage":   map[string]any{"prompt_tokens": 10, "completion_tokens": 1 + reasoningTokens, "completion_tokens_details": map[string]any{"reasoning_tokens": reasoningTokens}},
	})
}

func viaProxy(t *testing.T, base string, srv *httptest.Server, level string) (*Runtime, Settings) {
	t.Helper()
	rt := fastRuntime(t, srv.URL)
	return rt, Settings{BaseURL: base, Model: "m", Timeout: time.Second, UseProxy: true, Proxy: srv.URL, Thinking: level, Temperature: 0.2}
}

func TestProbeSendsProviderParamsAndReportsThinking(t *testing.T) {
	pm := &proxyModel{reply: func(n int, body map[string]any, w http.ResponseWriter) {
		thinking, _ := body["thinking"].(map[string]any)
		if thinking["type"] == "disabled" {
			okWithUsage(w, "", 0)
			return
		}
		okWithUsage(w, "想一想", 42)
	}}
	srv := pm.start(t)
	rt, s := viaProxy(t, "http://api.deepseek.com/v1", srv, ThinkOff)
	res := rt.Probe(t.Context(), s)
	if !res.OK || res.Provider != "DeepSeek" || res.Thinking != ThinkOff || res.ThinkingSent != ThinkOff || res.ThinkingParams != "thinking.type=disabled" ||
		res.ReasoningTokens == nil || *res.ReasoningTokens != 0 || res.Reasoning {
		t.Fatalf("off probe = %+v", res)
	}
	if _, ok := pm.body(0)["enable_thinking"]; ok {
		t.Fatal("DeepSeek must get only its own params")
	}
	s.Thinking = ThinkLow
	res = rt.Probe(t.Context(), s)
	if !res.OK || res.ThinkingSent != ThinkLow || !res.Reasoning || res.ReasoningTokens == nil || *res.ReasoningTokens != 42 {
		t.Fatalf("low probe = %+v", res)
	}
	if b := pm.body(1); b["reasoning_effort"] != "low" || b["max_tokens"] != float64(probeMaxTokens+thinkingBudget(ThinkLow)) {
		t.Fatalf("low body = %+v", b)
	}
	calls := rt.RecentCalls(2)
	if calls[0].Thinking != ThinkLow || !calls[0].Reasoning || calls[1].ThinkingParams != "thinking.type=disabled" {
		t.Fatalf("recent calls = %+v", calls)
	}
}

func TestKimiGetsNoTemperature(t *testing.T) {
	pm := &proxyModel{reply: func(n int, body map[string]any, w http.ResponseWriter) { okWithUsage(w, "", 0) }}
	srv := pm.start(t)
	rt, s := viaProxy(t, "https://api.moonshot.cn/v1", srv, ThinkOff)
	s.BaseURL = "http://api.moonshot.cn/v1" // 代理测试走明文
	if res := rt.Probe(t.Context(), s); !res.OK || res.Provider != "Kimi" {
		t.Fatalf("probe = %+v", res)
	}
	b := pm.body(0)
	if _, ok := b["temperature"]; ok {
		t.Fatalf("Kimi K2.x fixes temperature per mode; body = %+v", b)
	}
	if th, _ := b["thinking"].(map[string]any); th["type"] != "disabled" {
		t.Fatalf("body = %+v", b)
	}
}

func TestRejectedThinkingParamsStepDownAndAreRemembered(t *testing.T) {
	thinkingKeys := []string{"thinking", "enable_thinking", "chat_template_kwargs", "reasoning_effort", "reasoning", "thinking_budget"}
	pm := &proxyModel{reply: func(n int, body map[string]any, w http.ResponseWriter) {
		for _, k := range thinkingKeys {
			if _, ok := body[k]; ok {
				writeErrorJSON(w, http.StatusBadRequest, "Unrecognized request argument supplied: "+k, "")
				return
			}
		}
		okWithUsage(w, "", 0)
	}}
	srv := pm.start(t)
	rt, s := viaProxy(t, "http://llm.internal.example/v1", srv, ThinkLow)
	res := rt.Probe(t.Context(), s)
	// low（reasoning_effort）被拒 → 通用关闭组合被拒 → 不发参数，成功。
	if !res.OK || res.Attempts != 3 || res.ThinkingSent != ThinkAuto || !res.ThinkingFallback || res.ThinkingParams != "" {
		t.Fatalf("probe = %+v", res)
	}
	if _, ok := pm.body(1)["chat_template_kwargs"]; !ok {
		t.Fatalf("second try must be the generic off combo: %+v", pm.body(1))
	}
	// 记住了：下一次直接不发参数，一次成功。
	res = rt.Probe(t.Context(), s)
	if !res.OK || res.Attempts != 1 || res.ThinkingSent != ThinkAuto || !res.ThinkingFallback {
		t.Fatalf("second probe = %+v", res)
	}
	// 档位不同，记忆分开：关闭档从通用组合开始试。
	s.Thinking = ThinkOff
	if res = rt.Probe(t.Context(), s); !res.OK || res.Attempts != 2 {
		t.Fatalf("off probe = %+v", res)
	}
}

func TestUnrelated400IsNotHiddenByStepDown(t *testing.T) {
	pm := &proxyModel{reply: func(n int, body map[string]any, w http.ResponseWriter) {
		writeErrorJSON(w, http.StatusBadRequest, "messages too long", "context_length_exceeded")
	}}
	srv := pm.start(t)
	rt, s := viaProxy(t, "http://api.deepseek.com/v1", srv, ThinkOff)
	res := rt.Probe(t.Context(), s)
	// 关闭参数 → 不发参数，两次都 400：如实报错，也不记成“服务商不接受关闭参数”。
	if res.OK || res.Kind != KindBadRequest || res.Attempts != 2 {
		t.Fatalf("probe = %+v", res)
	}
	if res = rt.Probe(t.Context(), s); res.Attempts != 2 {
		t.Fatalf("a failed step-down must not be remembered: %+v", res)
	}
}

func TestExtraBodyMergesButCannotOverrideManagedFields(t *testing.T) {
	pm := &proxyModel{reply: func(n int, body map[string]any, w http.ResponseWriter) { okWithUsage(w, "", 0) }}
	srv := pm.start(t)
	rt, s := viaProxy(t, "http://api.deepseek.com/v1", srv, ThinkOff)
	s.ExtraBody = map[string]any{"top_k": 20, "thinking": map[string]any{"type": "enabled"}, "model": "evil", "messages": []any{}, "max_tokens": 1}
	if res := rt.Probe(t.Context(), s); !res.OK {
		t.Fatalf("probe = %+v", res)
	}
	b := pm.body(0)
	th, _ := b["thinking"].(map[string]any)
	if b["top_k"] != float64(20) || th["type"] != "enabled" || b["model"] != "m" || b["max_tokens"] != float64(probeMaxTokens) || len(b["messages"].([]any)) != 1 {
		t.Fatalf("body = %+v", b)
	}
}

func TestUnmarkedPurposesStayOffEvenWhenSettingIsHigh(t *testing.T) {
	pm := &proxyModel{reply: func(n int, body map[string]any, w http.ResponseWriter) { okWithUsage(w, "", 0) }}
	srv := pm.start(t)
	setEnv(t, "", "", "")
	rt := NewRuntime()
	cfg := dbAI("http://api.deepseek.com/v1", "m", fixtureKey, true)
	cfg.Thinking, cfg.UseProxy = ThinkHigh, true
	rt.Apply(cfg, srv.URL)
	if _, err := rt.CompleteUsage(WithPurpose(t.Context(), "一句话建策略"), "s", "u", 800); err != nil {
		t.Fatal(err)
	}
	if b := pm.body(0); b["max_tokens"] != float64(800) || b["thinking"].(map[string]any)["type"] != "disabled" {
		t.Fatalf("short task body = %+v", b)
	}
	if _, err := rt.CompleteUsage(WithReasoning(WithPurpose(t.Context(), "AI 解读·个股 AI 诊断")), "s", "u", 1500); err != nil {
		t.Fatal(err)
	}
	if b := pm.body(1); b["max_tokens"] != float64(1500+thinkingBudget(ThinkHigh)) || b["reasoning_effort"] != "max" {
		t.Fatalf("reasoning body = %+v", b)
	}
	pm.mu.Lock()
	host := pm.hosts[0]
	pm.mu.Unlock()
	if !strings.Contains(host, "api.deepseek.com") {
		t.Fatalf("host = %s", host)
	}
}

// 历史助手消息不带 reasoning_content（这里没有标成会话历史，不会补空串）时，DeepSeek 会回 400“必须回传”。
// 这一次可以退到关闭让对话继续，但不能记住，否则之后所有推理用途都会被悄悄关掉思考。
// 正常的副驾会话历史按规则回传思考内容，见 reasoning_replay_test.go。
func TestReasoningContentPassbackErrorIsNotRemembered(t *testing.T) {
	pm := &proxyModel{reply: func(n int, body map[string]any, w http.ResponseWriter) {
		th, _ := body["thinking"].(map[string]any)
		if th["type"] == "enabled" {
			for _, m := range body["messages"].([]any) {
				msg := m.(map[string]any)
				if msg["role"] == "assistant" && msg["reasoning_content"] == nil {
					writeErrorJSON(w, http.StatusBadRequest, "The reasoning_content in the thinking mode must be passed back to the API.", "invalid_request_error")
					return
				}
			}
		}
		okWithUsage(w, "", 0)
	}}
	srv := pm.start(t)
	setEnv(t, "", "", "")
	rt := NewRuntime()
	cfg := dbAI("http://api.deepseek.com/v1", "m", fixtureKey, true)
	cfg.Thinking, cfg.UseProxy = ThinkLow, true
	rt.Apply(cfg, srv.URL)
	ctx := WithReasoning(WithPurpose(t.Context(), "AI 副驾"))
	history := []Message{{Role: "user", Content: "q1"}, {Role: "assistant", Content: "a1"}, {Role: "user", Content: "q2"}}
	if _, err := rt.RunAgent(ctx, AgentRequest{Messages: history, Tools: &fakeTools{}, NoStream: true}); err != nil {
		t.Fatal(err)
	}
	if n := pm.count(); n != 2 || pm.body(1)["thinking"].(map[string]any)["type"] != "disabled" {
		t.Fatalf("second question should step down once: %d bodies", n)
	}
	// 新会话的第一个问题：仍按“低”开思考，没有被记成关闭。
	if _, err := rt.RunAgent(ctx, AgentRequest{Messages: []Message{{Role: "user", Content: "fresh"}}, Tools: &fakeTools{}, NoStream: true}); err != nil {
		t.Fatal(err)
	}
	if b := pm.body(2); b["thinking"].(map[string]any)["type"] != "enabled" || b["reasoning_effort"] != "low" {
		t.Fatalf("fresh question body = %+v", b)
	}
}
