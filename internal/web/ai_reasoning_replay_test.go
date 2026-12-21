package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"market-thermometer/internal/ai"
	"market-thermometer/internal/config"
	"market-thermometer/internal/store"
)

// v6 尾项：副驾开思考时，同一会话的第二问不能退到关闭。回放桩按 DeepSeek 官方规则应答：
// 开了思考且带 tools 时，每条助手消息都必须带 reasoning_content，否则 400。
func TestAIChatReplaysReasoningAcrossTurns(t *testing.T) {
	model := &chatModel{respond: func(n int, w http.ResponseWriter, r *http.Request) {}}
	model.respond = func(n int, w http.ResponseWriter, r *http.Request) {
		body := model.body(n - 1)
		if th, _ := body["thinking"].(map[string]any); th["type"] == "enabled" && body["tools"] != nil {
			for _, m := range body["messages"].([]any) {
				msg := m.(map[string]any)
				if _, ok := msg["reasoning_content"]; msg["role"] == "assistant" && !ok {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusBadRequest)
					fmt.Fprint(w, `{"error":{"message":"The reasoning_content in the thinking mode must be passed back to the API.","type":"invalid_request_error"}}`)
					return
				}
			}
		}
		reason := func(text string) string {
			b, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"reasoning_content": text}}}})
			return string(b)
		}
		sseWrite(w, reason(fmt.Sprintf("秘密思考%d-", n)), reason("续"), deltaChunk(fmt.Sprintf("回答%d", n)))
	}
	srv := model.start(t)
	h, cookies, st, server := newChatServer(t, srv.URL, nil)
	// 按真实服务商主机名发出（识别为 DeepSeek），经代理落到回放桩。
	cfg := config.DefaultAI()
	cfg.Enabled, cfg.BaseURL, cfg.Model, cfg.APIKey = true, "http://api.deepseek.com/v1", "deepseek-flash", p10TestKey
	cfg.Thinking, cfg.UseProxy = ai.ThinkLow, true
	server.ai.Apply(cfg, srv.URL)

	rec := chatPost(t, h, cookies, map[string]any{"message": "第一问"})
	first := parseSSE(t, rec.Body.String())
	done := first[len(first)-1]
	if done.Name != "done" || done.Data["text"] != "回答1" {
		t.Fatalf("first turn = %v %s", eventNames(first), rec.Body)
	}
	sessionID := int64(done.Data["sessionId"].(float64))
	rec2 := chatPost(t, h, cookies, map[string]any{"sessionId": sessionID, "message": "第二问"})
	second := parseSSE(t, rec2.Body.String())
	if d := second[len(second)-1]; d.Name != "done" || d.Data["text"] != "回答2" {
		t.Fatalf("second turn = %v %s", eventNames(second), rec2.Body)
	}
	// 两问各一次请求：第二问没有因为 400 退到关闭。
	if n := model.count(); n != 2 {
		t.Fatalf("want 2 model requests, got %d", n)
	}
	body := model.body(1)
	if th := body["thinking"].(map[string]any); th["type"] != "enabled" || body["reasoning_effort"] != "low" {
		t.Fatalf("second question thinking = %v / %v", th, body["reasoning_effort"])
	}
	var replayed []string
	for _, m := range body["messages"].([]any) {
		if msg := m.(map[string]any); msg["role"] == "assistant" {
			replayed = append(replayed, fmt.Sprint(msg["reasoning_content"]))
		}
	}
	if strings.Join(replayed, "|") != "秘密思考1-续" {
		t.Fatalf("replayed reasoning = %v", replayed)
	}
	msgs, err := st.AIMessages(t.Context(), sessionID, 0)
	if err != nil || len(msgs) != 4 || msgs[1].Reasoning != "秘密思考1-续" || msgs[3].Reasoning != "秘密思考2-续" || msgs[0].Reasoning != "" ||
		msgs[1].ReasoningModel != "api.deepseek.com/deepseek-flash" || msgs[0].ReasoningModel != "" {
		t.Fatalf("stored messages = %+v %v", msgs, err)
	}
	// 思考内容不出现在推给前端的事件、会话详情里。
	detail := do(h, http.MethodGet, fmt.Sprintf("/api/ai/sessions/%d", sessionID), "", cookies, "http://mt.local")
	for name, text := range map[string]string{"first stream": rec.Body.String(), "second stream": rec2.Body.String(), "session detail": detail.Body.String()} {
		if strings.Contains(text, "秘密思考") || strings.Contains(text, "reasoning") {
			t.Fatalf("%s leaks reasoning: %s", name, text)
		}
	}
	if calls := server.ai.RecentCalls(10); len(calls) != 2 || calls[0].ThinkingFallback || calls[0].ThinkingSent != ai.ThinkLow {
		t.Fatalf("call records = %+v", calls)
	}

	// 换了模型后继续同一个会话：旧模型的思考不发给新模型，按“没有存下思考”发空串。
	cfg.Model = "deepseek-pro"
	server.ai.Apply(cfg, srv.URL)
	rec3 := chatPost(t, h, cookies, map[string]any{"sessionId": sessionID, "message": "第三问"})
	if third := parseSSE(t, rec3.Body.String()); third[len(third)-1].Name != "done" {
		t.Fatalf("third turn = %s", rec3.Body)
	}
	var after []string
	for _, m := range model.body(2)["messages"].([]any) {
		if msg := m.(map[string]any); msg["role"] == "assistant" {
			after = append(after, fmt.Sprintf("%q", msg["reasoning_content"]))
		}
	}
	if model.count() != 3 || strings.Join(after, "|") != `""|""` {
		t.Fatalf("after switching model, replayed reasoning = %v (%d requests)", after, model.count())
	}
}

func TestHistoryMessagesReasoningBudgetDropsWholeTurns(t *testing.T) {
	long := strings.Repeat("想", aiChatHistoryReasonRunes/2+1)
	const owner = "api.deepseek.com/deepseek-flash"
	stored := []store.AIMessage{
		{Role: "user", Content: "q1"}, {Role: "assistant", Content: "a1", Reasoning: long, ReasoningModel: owner},
		{Role: "user", Content: "q2"}, {Role: "assistant", Content: "a2", Reasoning: long, ReasoningModel: owner},
		{Role: "user", Content: "q3"}, {Role: "assistant", Content: "a3", Reasoning: "短", ReasoningModel: owner},
	}
	// 换了模型：思考都不带，也就不占思考的总量，三轮都回放。
	if other := historyMessages(stored, "api.moonshot.cn/kimi"); len(other) != 6 || other[1].ReasoningContent != "" || other[5].ReasoningContent != "" {
		t.Fatalf("other model history = %+v", other)
	}
	msgs := historyMessages(stored, owner)
	var got []string
	for _, m := range msgs {
		got = append(got, m.Role+":"+m.Content)
		if !m.Replayed {
			t.Fatalf("history message must be marked replayed: %+v", m)
		}
	}
	// 只放得下最近两轮的思考：第一轮整轮不回放，回放从提问开始。
	if strings.Join(got, ",") != "user:q2,assistant:a2,user:q3,assistant:a3" || msgs[1].ReasoningContent != long || msgs[3].ReasoningContent != "短" {
		t.Fatalf("history = %v", got)
	}
	if r := clipReasoning(strings.Repeat("x", aiReasoningStoreRunes+10)); len([]rune(r)) != aiReasoningStoreRunes {
		t.Fatalf("clip = %d", len([]rune(r)))
	}
}
