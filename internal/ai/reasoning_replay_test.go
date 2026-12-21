package ai

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// v6 尾项：副驾开思考时同一会话第二问起不再退到关闭——会话历史里的思考内容按服务商规则回传。

// deepSeekRule 按 DeepSeek 官方文档的规则检查请求：开了思考且带 tools 时，每条助手消息都必须带 reasoning_content。
func deepSeekRule(body map[string]any) bool {
	th, _ := body["thinking"].(map[string]any)
	if th["type"] != "enabled" || body["tools"] == nil {
		return true
	}
	for _, m := range body["messages"].([]any) {
		msg := m.(map[string]any)
		if _, ok := msg["reasoning_content"]; msg["role"] == "assistant" && !ok {
			return false
		}
	}
	return true
}

// replayStub 是带思考内容的回放桩：按 rule 检查请求，不合规回 DeepSeek 的 400 原文；合规回一段思考加正文。
func replayStub(rule func(map[string]any) bool) *proxyModel {
	return &proxyModel{reply: func(n int, body map[string]any, w http.ResponseWriter) {
		if rule != nil && !rule(body) {
			writeErrorJSON(w, http.StatusBadRequest, "The reasoning_content in the thinking mode must be passed back to the API.", "invalid_request_error")
			return
		}
		okWithUsage(w, "本轮思考", 12)
	}}
}

// sessionHistory 是副驾从会话里读出的历史：第一轮存下了思考，第二轮是升级前（或当时没开思考）的回答，没有思考。
func sessionHistory() []Message {
	return []Message{
		{Role: "system", Content: "sys"},
		{Role: "user", Content: "q1", Replayed: true},
		{Role: "assistant", Content: "a1", ReasoningContent: "第一轮思考", Replayed: true},
		{Role: "user", Content: "q2", Replayed: true},
		{Role: "assistant", Content: "a2", Replayed: true},
		{Role: "user", Content: "q3"},
	}
}

func assistantReasoning(t *testing.T, body map[string]any) []any {
	t.Helper()
	var out []any
	for _, m := range body["messages"].([]any) {
		msg := m.(map[string]any)
		if msg["role"] != "assistant" {
			continue
		}
		v, ok := msg["reasoning_content"]
		if !ok {
			v = "<absent>"
		}
		out = append(out, v)
	}
	return out
}

func TestHistoryReasoningReplayedPerProviderRule(t *testing.T) {
	for _, tc := range []struct {
		name, base, level string
		want              []any
	}{
		// DeepSeek：带 tools 时必须回传；没存下思考的那一轮明确发空串。
		{"deepseek", "http://api.deepseek.com/v1", ThinkLow, []any{"第一轮思考", ""}},
		{"deepseek-auto", "http://api.deepseek.com/v1", ThinkAuto, []any{"第一轮思考", ""}},
		{"kimi", "http://api.moonshot.cn/v1", ThinkHigh, []any{"第一轮思考", ""}},
		{"bailian", "http://dashscope.aliyuncs.com/compatible-mode/v1", ThinkMedium, []any{"第一轮思考", ""}},
		// 思考关着：不回传。
		{"deepseek-off", "http://api.deepseek.com/v1", ThinkOff, []any{"<absent>", "<absent>"}},
		// OpenAI 不返回也不收思考内容；认不出的地址默认不回传。
		{"openai", "http://api.openai.com/v1", ThinkLow, []any{"<absent>", "<absent>"}},
		{"generic", "http://llm.internal.example/v1", ThinkLow, []any{"<absent>", "<absent>"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pm := replayStub(nil)
			srv := pm.start(t)
			setEnv(t, "", "", "")
			rt := NewRuntime()
			cfg := dbAI(tc.base, "m", fixtureKey, true)
			cfg.Thinking, cfg.UseProxy = tc.level, true
			rt.Apply(cfg, srv.URL)
			ctx := WithReasoning(WithPurpose(t.Context(), "AI 副驾"))
			res, err := rt.RunAgent(ctx, AgentRequest{Messages: sessionHistory(), Tools: &fakeTools{}, NoStream: true})
			if err != nil {
				t.Fatal(err)
			}
			got := assistantReasoning(t, pm.body(0))
			if len(got) != len(tc.want) || got[0] != tc.want[0] || got[1] != tc.want[1] {
				t.Fatalf("assistant reasoning_content = %v, want %v", got, tc.want)
			}
			if res.Reasoning != "本轮思考" || res.Text != "OK" {
				t.Fatalf("result reasoning %q text %q", res.Reasoning, res.Text)
			}
			if last := res.Messages[len(res.Messages)-1]; last.ReasoningContent != "本轮思考" {
				t.Fatalf("final assistant message should carry its reasoning: %+v", last)
			}
		})
	}
}

// 第二问起按 DeepSeek 规则回放：一次请求就成功，思考档位不退。
func TestDeepSeekSecondQuestionKeepsThinking(t *testing.T) {
	pm := replayStub(deepSeekRule)
	srv := pm.start(t)
	setEnv(t, "", "", "")
	rt := NewRuntime()
	cfg := dbAI("http://api.deepseek.com/v1", "m", fixtureKey, true)
	cfg.Thinking, cfg.UseProxy = ThinkLow, true
	rt.Apply(cfg, srv.URL)
	ctx := WithReasoning(WithPurpose(t.Context(), "AI 副驾"))
	if _, err := rt.RunAgent(ctx, AgentRequest{Messages: sessionHistory(), Tools: &fakeTools{}, NoStream: true}); err != nil {
		t.Fatal(err)
	}
	if n := pm.count(); n != 1 {
		t.Fatalf("want 1 request without step-down, got %d", n)
	}
	if th := pm.body(0)["thinking"].(map[string]any); th["type"] != "enabled" {
		t.Fatalf("thinking = %v", th)
	}
	calls := rt.RecentCalls(10)
	if len(calls) != 1 || calls[0].ThinkingFallback || calls[0].ThinkingSent != ThinkLow {
		t.Fatalf("call record = %+v", calls)
	}
}

// 认不出的地址（例如自建代理转发到 DeepSeek）用 400 点名要 reasoning_content：补上历史思考再发一次，不退思考档位。
func TestUnknownHostReplaysWhenProviderDemands(t *testing.T) {
	pm := replayStub(func(body map[string]any) bool {
		if body["tools"] == nil {
			return true
		}
		for _, m := range body["messages"].([]any) {
			msg := m.(map[string]any)
			if _, ok := msg["reasoning_content"]; msg["role"] == "assistant" && !ok {
				return false
			}
		}
		return true
	})
	srv := pm.start(t)
	setEnv(t, "", "", "")
	rt := NewRuntime()
	cfg := dbAI("http://llm.internal.example/v1", "m", fixtureKey, true)
	cfg.Thinking, cfg.UseProxy = ThinkLow, true
	rt.Apply(cfg, srv.URL)
	ctx := WithReasoning(WithPurpose(t.Context(), "AI 副驾"))
	if _, err := rt.RunAgent(ctx, AgentRequest{Messages: sessionHistory(), Tools: &fakeTools{}, NoStream: true}); err != nil {
		t.Fatal(err)
	}
	if n := pm.count(); n != 2 {
		t.Fatalf("want one replay retry, got %d requests", n)
	}
	second := pm.body(1)
	if second["reasoning_effort"] != "low" {
		t.Fatalf("thinking level must not step down: %v", second)
	}
	if got := assistantReasoning(t, second); got[0] != "第一轮思考" || got[1] != "" {
		t.Fatalf("retry reasoning = %v", got)
	}
}

// 流式回答：思考内容（reasoning_content 或 reasoning 字段）收进结果，不进正文增量。
func TestRunAgentStreamKeepsReasoningOutOfDeltas(t *testing.T) {
	chunk := func(field, text string) string {
		b, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{field: text}}}})
		return string(b)
	}
	for _, field := range []string{"reasoning_content", "reasoning"} {
		m := &scriptedModel{respond: func(n int, body map[string]any, w http.ResponseWriter, r *http.Request) {
			sse(w, chunk(field, "先想"), chunk(field, "一下"), chunk("content", "答案"))
		}}
		srv := m.server(t)
		rt := agentRuntime(t, srv.URL, nil)
		var deltas []string
		res, err := rt.RunAgent(t.Context(), AgentRequest{Messages: []Message{{Role: "user", Content: "q"}}, OnEvent: func(e Event) {
			if e.Type == EventDelta {
				deltas = append(deltas, e.Text)
			}
		}})
		if err != nil {
			t.Fatal(err)
		}
		if res.Reasoning != "先想一下" || res.Text != "答案" || strings.Join(deltas, "") != "答案" {
			t.Fatalf("%s: reasoning %q text %q deltas %v", field, res.Reasoning, res.Text, deltas)
		}
	}
}
