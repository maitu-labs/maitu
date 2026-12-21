package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// fastRuntime 返回指向 url 的运行时，重试等待缩到 1 毫秒。
func fastRuntime(t *testing.T, url string) *Runtime {
	t.Helper()
	setEnv(t, "", "", "")
	rt := NewRuntime()
	rt.Apply(dbAI(url+"/v1", "m", fixtureKey, true), "")
	rt.backoff = []time.Duration{time.Millisecond, time.Millisecond}
	return rt
}

func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf syncBuffer
	prev, flags := log.Writer(), log.Flags()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(prev); log.SetFlags(flags) })
	return &buf.Buffer
}

type syncBuffer struct {
	mu sync.Mutex
	bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.Buffer.Write(p)
}

func writeErrorJSON(w http.ResponseWriter, code int, message, errCode string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"message": message, "code": errCode, "type": "invalid_request_error"}})
}

func TestClassifyStatusDistinguishesCauses(t *testing.T) {
	for _, tc := range []struct {
		code       int
		msg, ecode string
		kind       string
		retry      bool
	}{
		{401, "Authentication Fails, Your api key is invalid", "invalid_api_key", KindAuth, false},
		{403, "forbidden", "", KindAuth, false},
		{402, "Insufficient Balance", "", KindBalance, false},
		{429, "You exceeded your current quota", "insufficient_quota", KindBalance, false},
		{429, "Rate limit reached", "rate_limit_exceeded", KindRateLimit, true},
		{400, "Model Not Exist", "", KindModel, false},
		{404, "The model `x` does not exist", "model_not_found", KindModel, false},
		{404, "page not found", "", KindAddress, false},
		{400, "messages: reasoning_content must be passed back", "", KindBadRequest, false},
		{500, "internal", "", KindServer, true},
		{503, "Service Unavailable", "", KindServer, true},
	} {
		ce := classifyStatus(tc.code, upstreamError{Message: tc.msg, Code: tc.ecode})
		if ce.Kind != tc.kind || ce.Status != tc.code || retryableStatus(tc.code, ce) != tc.retry || !strings.Contains(ce.Message, "HTTP") {
			t.Errorf("%d %q: kind=%s retry=%v msg=%q", tc.code, tc.msg, ce.Kind, retryableStatus(tc.code, ce), ce.Message)
		}
	}
}

func TestRetriesTransientErrorsThenSucceeds(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch n.Add(1) {
		case 1:
			writeErrorJSON(w, http.StatusServiceUnavailable, "overloaded", "")
		case 2:
			// 断连：不回任何响应直接关闭连接（模拟连接被重置）。
			conn, _, _ := w.(http.Hijacker).Hijack()
			_ = conn.Close()
		default:
			jsonMessage(w, "fine")
		}
	}))
	defer srv.Close()
	rt := fastRuntime(t, srv.URL)
	out, err := rt.Complete(WithPurpose(t.Context(), "单测"), "s", "i")
	if err != nil || out != "fine" || n.Load() != 3 {
		t.Fatalf("out=%q err=%v requests=%d", out, err, n.Load())
	}
	calls := rt.RecentCalls(10)
	if len(calls) != 1 || !calls[0].OK || calls[0].Attempts != 3 || calls[0].Purpose != "单测" {
		t.Fatalf("calls = %+v", calls)
	}
}

func TestNetworkSummaryDoesNotRepeatTheOperation(t *testing.T) {
	err := &url.Error{Op: "Post", URL: "http://model.invalid/v1/chat/completions", Err: &net.OpError{Op: "read", Net: "tcp", Err: os.NewSyscallError("read", syscall.ECONNRESET)}}
	if got := networkSummary(err); strings.Count(got, "read") != 1 || strings.Contains(got, "model.invalid") {
		t.Fatalf("summary = %q", got)
	}
	dial := &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}
	if got := networkSummary(dial); !strings.HasPrefix(got, "dial：connect") {
		t.Fatalf("summary = %q", got)
	}
}

func TestRetryGivesUpAndReportsAttempts(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		w.Header().Set("Retry-After", "0")
		writeErrorJSON(w, http.StatusTooManyRequests, "Rate limit reached for "+fixtureKey, "rate_limit_exceeded")
	}))
	defer srv.Close()
	rt := fastRuntime(t, srv.URL)
	logs := captureLog(t)
	_, err := rt.Complete(t.Context(), "s", "i")
	ce := AsCallError(err)
	if ce == nil || ce.Kind != KindRateLimit || ce.Status != 429 || ce.Attempts != maxAttempts || int(n.Load()) != maxAttempts {
		t.Fatalf("err=%+v requests=%d", ce, n.Load())
	}
	if !strings.Contains(ce.Upstream, "rate_limit_exceeded") || strings.Contains(ce.Upstream, fixtureKey) || strings.Contains(err.Error(), "Rate limit reached") {
		t.Fatalf("upstream summary = %q, message = %q", ce.Upstream, err.Error())
	}
	out := logs.String()
	if !strings.Contains(out, "ai call failed") || !strings.Contains(out, "kind=rate_limit") || !strings.Contains(out, "attempts=3") || strings.Contains(out, fixtureKey) {
		t.Fatalf("log = %s", out)
	}
	if got := rt.RecentCalls(10); len(got) != 1 || got[0].OK || got[0].Kind != KindRateLimit || got[0].Status != 429 {
		t.Fatalf("calls = %+v", got)
	}
}

func TestPermanentErrorsAreNotRetried(t *testing.T) {
	for name, handler := range map[string]http.HandlerFunc{
		KindAuth:    func(w http.ResponseWriter, r *http.Request) { writeErrorJSON(w, 401, "invalid key", "") },
		KindBalance: func(w http.ResponseWriter, r *http.Request) { writeErrorJSON(w, 402, "Insufficient Balance", "") },
		KindModel:   func(w http.ResponseWriter, r *http.Request) { writeErrorJSON(w, 400, "Model Not Exist", "") },
		KindFormat:  func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("<html>gateway</html>")) },
		KindEmpty:   func(w http.ResponseWriter, r *http.Request) { jsonMessage(w, "") },
	} {
		var n atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { n.Add(1); handler(w, r) }))
		rt := fastRuntime(t, srv.URL)
		_, err := rt.Complete(t.Context(), "s", "i")
		srv.Close()
		if ce := AsCallError(err); ce == nil || ce.Kind != name || n.Load() != 1 {
			t.Errorf("%s: err=%+v requests=%d", name, ce, n.Load())
		}
	}
}

func TestTimeoutIsClassifiedAndNotRetried(t *testing.T) {
	var n atomic.Int32
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		_, _ = io.Copy(io.Discard, r.Body) // 读完请求体，服务端才能感知客户端断开
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer srv.Close()
	defer close(release) // 先于 srv.Close 执行：无论如何放行处理函数，Close 不会卡住
	rt := fastRuntime(t, srv.URL)
	res := rt.Probe(t.Context(), Settings{BaseURL: srv.URL, Model: "m", Timeout: 100 * time.Millisecond})
	if res.OK || res.Kind != KindTimeout || res.Attempts != 1 || n.Load() != 1 || !strings.Contains(res.Error, "超时") {
		t.Fatalf("probe = %+v requests=%d", res, n.Load())
	}
	if ce := timeoutError(time.Second); !errors.Is(ce, errTimeout) {
		t.Fatal("timeout error must wrap errTimeout")
	}
}

// 推理模型：max_tokens 计入思考过程，上限太小时正文为空、finish_reason=length。
func reasoningServer(t *testing.T, need int, seen *[]float64, mu *sync.Mutex) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		maxTokens, _ := body["max_tokens"].(float64)
		mu.Lock()
		*seen = append(*seen, maxTokens)
		mu.Unlock()
		msg := map[string]any{"role": "assistant", "content": "OK", "reasoning_content": "用户要我回复 OK。"}
		finish := "stop"
		if maxTokens > 0 && int(maxTokens) < need {
			msg["content"], finish = "", "length"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": msg, "finish_reason": finish}}})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestProbeBoostsBudgetForReasoningModels(t *testing.T) {
	var seen []float64
	var mu sync.Mutex
	srv := reasoningServer(t, probeMaxTokens+1, &seen, &mu)
	rt := fastRuntime(t, srv.URL)
	s := Settings{BaseURL: srv.URL, Model: "thinker", Timeout: time.Second}
	res := rt.Probe(t.Context(), s)
	if !res.OK || res.ReplyPreview != "OK" || res.Attempts != 2 || res.Note == "" {
		t.Fatalf("first probe = %+v", res)
	}
	// 记住了这个模型会思考：之后直接用加大的上限，一次成功。
	res = rt.Probe(t.Context(), s)
	if !res.OK || res.Attempts != 1 {
		t.Fatalf("second probe = %+v", res)
	}
	want := []float64{probeMaxTokens, probeMaxTokens + reasoningAllowance, probeMaxTokens + reasoningAllowance}
	if len(seen) != 3 || seen[0] != want[0] || seen[1] != want[1] || seen[2] != want[2] {
		t.Fatalf("max_tokens sequence = %v", seen)
	}
	// CompleteUsage 同理：其他 AI 位置（建策略、选股、解读）不再因思考占满上限而时好时坏。
	rt.Apply(dbAI(srv.URL, "thinker", fixtureKey, true), "")
	if comp, err := rt.CompleteUsage(t.Context(), "s", "u", 500); err != nil || comp.Text != "OK" {
		t.Fatalf("CompleteUsage = %+v err=%v", comp, err)
	}
}

func TestProbeTruncatedButConnectedIsOK(t *testing.T) {
	var seen []float64
	var mu sync.Mutex
	srv := reasoningServer(t, 1<<20, &seen, &mu) // 怎么加都不够
	rt := fastRuntime(t, srv.URL)
	res := rt.Probe(t.Context(), Settings{BaseURL: srv.URL, Model: "thinker", Timeout: time.Second})
	if !res.OK || res.Attempts != 2 || !strings.Contains(res.Note, "思考") || len(seen) != 2 {
		t.Fatalf("probe = %+v seen=%v", res, seen)
	}
	// 普通调用则如实报“被截断”，不是笼统的“未返回有效内容”。
	_, err := rt.CompleteUsage(t.Context(), "s", "u", 100)
	if ce := AsCallError(err); ce == nil || ce.Kind != KindTruncated || ce.Finish != "length" || !ce.Reasoning {
		t.Fatalf("err = %+v", ce)
	}
}

func TestRecentCallsNewestFirstAndCapped(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { jsonMessage(w, "ok") }))
	defer srv.Close()
	rt := fastRuntime(t, srv.URL)
	for i := range callLogSize + 5 {
		purpose := "p"
		if i == callLogSize+4 {
			purpose = "last"
		}
		if _, err := rt.Complete(WithPurpose(t.Context(), purpose), "s", "i"); err != nil {
			t.Fatal(err)
		}
	}
	calls := rt.RecentCalls(10)
	if len(calls) != 10 || calls[0].Purpose != "last" || len(rt.RecentCalls(100)) != callLogSize {
		t.Fatalf("calls = %d first=%+v", len(calls), calls[0])
	}
	if b, _ := json.Marshal(calls); strings.Contains(string(b), fixtureKey) || strings.Contains(string(b), srv.URL) {
		t.Fatalf("records leak: %s", b)
	}
}

func TestAgentPassesReasoningContentBack(t *testing.T) {
	model := &scriptedModel{respond: func(n int, body map[string]any, w http.ResponseWriter, r *http.Request) {
		if n == 1 {
			_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{
				"role": "assistant", "content": "", "reasoning_content": "先查 echo", "tool_calls": []ToolCall{echoCall("c1", `{"text":"a"}`)},
			}, "finish_reason": "tool_calls"}}})
			return
		}
		jsonMessage(w, "完成")
	}}
	srv := model.server(t)
	rt := agentRuntime(t, srv.URL, nil)
	res, err := rt.RunAgent(t.Context(), AgentRequest{Messages: []Message{{Role: "user", Content: "q"}}, Tools: &fakeTools{}, NoStream: true})
	if err != nil || res.Text != "完成" {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	msgs := model.request(1)["messages"].([]any)
	if m := msgs[1].(map[string]any); m["role"] != "assistant" || m["reasoning_content"] != "先查 echo" {
		t.Fatalf("assistant message must carry reasoning_content back: %+v", m)
	}
	if _, ok := msgs[0].(map[string]any)["reasoning_content"]; ok {
		t.Fatal("user message must not carry reasoning_content")
	}
}

func TestStreamErrorChunkIsClassified(t *testing.T) {
	model := &scriptedModel{respond: func(n int, body map[string]any, w http.ResponseWriter, r *http.Request) {
		sse(w, `{"error":{"message":"Insufficient Balance","code":"insufficient_balance"}}`)
	}}
	srv := model.server(t)
	rt := agentRuntime(t, srv.URL, nil)
	_, err := rt.RunAgent(context.Background(), AgentRequest{Messages: []Message{{Role: "user", Content: "q"}}})
	if ce := AsCallError(err); ce == nil || ce.Kind != KindBalance || !strings.Contains(ce.Upstream, "insufficient_balance") {
		t.Fatalf("err = %+v", ce)
	}
}

func TestFailureBriefForFallbackNotes(t *testing.T) {
	if got := FailureBrief(errors.New("plain")); got != "" {
		t.Fatalf("non-call error brief = %q", got)
	}
	ce := classifyStatus(503, upstreamError{})
	ce.Attempts = 3
	if got := FailureBrief(ce); got != "服务商出错，HTTP 503，已重试 2 次" {
		t.Fatalf("brief = %q", got)
	}
	if got := FailureBrief(timeoutError(time.Second)); got != "超时" {
		t.Fatalf("timeout brief = %q", got)
	}
	for kind := range kindTitle {
		if FailureBrief(newCallError(kind, "x", 0, nil)) == "" {
			t.Fatalf("kind %s has no title", kind)
		}
	}
}
