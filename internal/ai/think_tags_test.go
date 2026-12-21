package ai

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSplitThink(t *testing.T) {
	for _, tc := range []struct{ in, visible, thought string }{
		{"普通回答", "普通回答", ""},
		{"<think>先想想\n</think>\n\n结论：偏高。", "结论：偏高。", "先想想"},
		{"<think>思考被截断", "", "思考被截断"},
		// 模板预填了 <think>：正文里只有结尾标签，后面紧跟换行或就是结尾。
		{"模板预填的思考\n</think>\n\n回答", "回答", "模板预填的思考"},
		{"只有思考</think>", "", "只有思考"},
		// 只剥开头的思考块：正文里正常提到标签的不动。
		{"<think>a</think>甲<think>b</think>乙", "甲<think>b</think>乙", "a"},
		{"前言<think>中间</think>后文", "前言<think>中间</think>后文", ""},
		{"`<think>` 和 `</think>` 是 Qwen3 的思考标签。", "`<think>` 和 `</think>` 是 Qwen3 的思考标签。", ""},
		{"结束标签是 </think> 吗？是的。", "结束标签是 </think> 吗？是的。", ""},
		{"用 `</think>`\n结束思考块", "用 `</think>`\n结束思考块", ""},
	} {
		visible, thought := SplitThink(tc.in)
		if visible != tc.visible || strings.ReplaceAll(thought, "\n", "") != strings.ReplaceAll(tc.thought, "\n", "") {
			t.Errorf("SplitThink(%q) = %q, %q; want %q, %q", tc.in, visible, thought, tc.visible, tc.thought)
		}
	}
}

// 把 text 按每种分块大小切开喂给过滤器，拼出推给用户的正文：标签被拆在任意位置都要认得出。
func filterAll(t *testing.T, text string, implicit bool) []string {
	t.Helper()
	var outs []string
	runes := []rune(text)
	for size := 1; size <= len(runes); size++ {
		f := newThinkFilter(implicit)
		var b strings.Builder
		for i := 0; i < len(runes); i += size {
			b.WriteString(f.push(string(runes[i:min(i+size, len(runes))])))
		}
		b.WriteString(f.flush())
		outs = append(outs, b.String())
	}
	return outs
}

func TestThinkFilterAcrossChunkBoundaries(t *testing.T) {
	for _, tc := range []struct {
		in       string
		implicit bool
		want     string
	}{
		{"<think>先想想</think>\n\n结论：偏高。", false, "结论：偏高。"},
		// 正文中间提到标签：原样放行。
		{"前言<think>中间</think>后文", false, "前言<think>中间</think>后文"},
		{"\n\n<think>开头的空白也认</think>答案", false, "答案"},
		{"  <thi", false, "  <thi"},
		{"没有标签，a<b 也照常显示 <thi", false, "没有标签，a<b 也照常显示 <thi"},
		{"<think>思考被截断", false, ""},
		// 没有记忆时孤立的 </think> 照发，由前端隐藏它之前的内容，最终正文由 SplitThink 剥干净。
		{"思考\n</think>\n答案", false, "思考\n</think>\n答案"},
		// 记住了模板预填 <think> 的模型：思考整段压住不发。
		{"模板预填的思考</think>\n答案", true, "答案"},
		// 这次没思考（没有 </think>）：压着的正文在流结束时一次发出。
		{"直接回答", true, "直接回答"},
	} {
		for i, got := range filterAll(t, tc.in, tc.implicit) {
			if got != tc.want {
				t.Fatalf("%q implicit=%v chunk=%d: got %q, want %q", tc.in, tc.implicit, i+1, got, tc.want)
			}
		}
	}
}

func contentChunk(text string) string {
	b, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"content": text}}}})
	return string(b)
}

// 流式：<think> 块被拆在多个分块里，增量与最终正文都不含思考；思考内容进结果的 Reasoning。
func TestRunAgentStreamHidesThinkTags(t *testing.T) {
	m := &scriptedModel{respond: func(n int, body map[string]any, w http.ResponseWriter, r *http.Request) {
		sse(w, contentChunk("<thi"), contentChunk("nk>内部推"), contentChunk("理</th"), contentChunk("ink>\n\n结论"), contentChunk("：偏高"))
	}}
	srv := m.server(t)
	rt := agentRuntime(t, srv.URL, nil)
	var deltas []string
	res, err := rt.RunAgent(t.Context(), AgentRequest{Messages: []Message{{Role: "user", Content: "q"}}, OnEvent: func(e Event) {
		if e.Type == EventDelta || e.Type == EventDone {
			deltas = append(deltas, e.Text)
		}
	}})
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(deltas, "|")
	if res.Text != "结论：偏高" || res.Reasoning != "内部推理" || strings.Contains(joined, "推理") || strings.Contains(joined, "think") {
		t.Fatalf("text %q reasoning %q events %q", res.Text, res.Reasoning, joined)
	}
}

// 模板预填 <think> 的模型：第一次只能事后剥（最终正文干净），记住后从第二次起流式增量里也不出现思考。
func TestRunAgentRemembersPrefilledThink(t *testing.T) {
	m := &scriptedModel{respond: func(n int, body map[string]any, w http.ResponseWriter, r *http.Request) {
		sse(w, contentChunk("模板里"), contentChunk("的思考</think>"), contentChunk("\n答案"))
	}}
	srv := m.server(t)
	rt := agentRuntime(t, srv.URL, nil)
	run := func() (AgentResult, string) {
		var deltas []string
		res, err := rt.RunAgent(t.Context(), AgentRequest{Messages: []Message{{Role: "user", Content: "q"}}, OnEvent: func(e Event) {
			if e.Type == EventDelta {
				deltas = append(deltas, e.Text)
			}
		}})
		if err != nil {
			t.Fatal(err)
		}
		return res, strings.Join(deltas, "")
	}
	res, first := run()
	if res.Text != "答案" || res.Reasoning != "模板里的思考" || !strings.Contains(first, "</think>") {
		t.Fatalf("first: text %q reasoning %q deltas %q", res.Text, res.Reasoning, first)
	}
	res, second := run()
	if res.Text != "答案" || second != "答案" {
		t.Fatalf("second: text %q deltas %q", res.Text, second)
	}
}

// 非流式（Complete 与工作流用的 JSON 输出）同样剥掉思考块。
func TestCompleteStripsThinkTags(t *testing.T) {
	setEnv(t, "", "", "")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{
			"content": "<think>先核对一下字段</think>\n```json\n{\"ok\":true}\n```"}}}})
	}))
	defer srv.Close()
	rt := NewRuntime()
	rt.Apply(dbAI(srv.URL+"/v1", "m", fixtureKey, true), "")
	out, err := rt.Complete(t.Context(), "sys", "user")
	if err != nil || out != `{"ok":true}` {
		t.Fatalf("out %q err %v", out, err)
	}
	calls := rt.RecentCalls(1)
	if len(calls) != 1 || !calls[0].Reasoning {
		t.Fatalf("think tags should still count as reasoning: %+v", calls)
	}
}

// 思考写在正文里的服务：带工具的下一步照原样回传它自己的正文（含 <think>），不改成 reasoning_content。
func TestToolStepKeepsThinkTaggedContentRaw(t *testing.T) {
	m := &scriptedModel{respond: func(n int, body map[string]any, w http.ResponseWriter, r *http.Request) {
		if n == 1 {
			jsonMessage(w, "<think>先查一下</think>", echoCall("c1", `{"q":1}`))
			return
		}
		jsonMessage(w, "<think>查到了</think>结论")
	}}
	srv := m.server(t)
	rt := agentRuntime(t, srv.URL, nil)
	res, err := rt.RunAgent(t.Context(), AgentRequest{Messages: []Message{{Role: "user", Content: "q"}}, Tools: &fakeTools{}, NoStream: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != "结论" || res.Reasoning != "查到了" {
		t.Fatalf("text %q reasoning %q", res.Text, res.Reasoning)
	}
	var step map[string]any
	for _, raw := range m.request(1)["messages"].([]any) {
		if msg := raw.(map[string]any); msg["role"] == "assistant" {
			step = msg
		}
	}
	if step["content"] != "<think>先查一下</think>" || step["reasoning_content"] != nil {
		t.Fatalf("tool step message = %+v", step)
	}
}

// 记住“模板预填 <think>”之后，某次整段流都没有 </think>（这次没思考）：清掉记忆，下一次正常边收边发。
func TestPrefilledThinkMemoryClearsWhenModelSkipsThinking(t *testing.T) {
	replies := [][]string{{"思考</think>", "\n答案"}, {"直接", "回答"}, {"第三", "次"}}
	m := &scriptedModel{respond: func(n int, body map[string]any, w http.ResponseWriter, r *http.Request) {
		chunks := make([]string, 0, 2)
		for _, c := range replies[n-1] {
			chunks = append(chunks, contentChunk(c))
		}
		sse(w, chunks...)
	}}
	srv := m.server(t)
	rt := agentRuntime(t, srv.URL, nil)
	var deltas [][]string
	for range replies {
		var got []string
		if _, err := rt.RunAgent(t.Context(), AgentRequest{Messages: []Message{{Role: "user", Content: "q"}}, OnEvent: func(e Event) {
			if e.Type == EventDelta {
				got = append(got, e.Text)
			}
		}}); err != nil {
			t.Fatal(err)
		}
		deltas = append(deltas, got)
	}
	// 第二次按记忆压住、结束时一次发出；第三次记忆已清，按分块发出。
	if strings.Join(deltas[1], "|") != "直接回答" || strings.Join(deltas[2], "|") != "第三|次" {
		t.Fatalf("deltas %q", deltas)
	}
}
