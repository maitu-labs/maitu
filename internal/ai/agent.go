package ai

// P10-B2：多轮 Tool Calling 编排引擎（OpenAI 兼容 tools / tool_calls）。
//
//   - 优先 SSE 流式（stream: true），服务端不支持流式而返回普通 JSON 时自动兼容；
//   - 工具步数上限 MaxToolSteps（默认 8），达上限后追加一次不带 tools 的收敛请求，绝不死循环；
//   - 单次模型请求按「无数据空闲」超时，整轮对话另有总超时；ctx 取消立即中断；
//   - 工具报错不会中断对话：错误作为该工具结果回传给模型，由模型降级回答；
//   - 每日对话配额经 UsageCounter 持久化计数（每次 RunAgent 计 1 次，工具步不重复计数）。

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"
)

// ToolSpec 是暴露给模型的函数定义（parameters 为 JSON Schema）。
type ToolSpec struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}

// ToolExecutor 由 internal/ai/tools 的只读注册表实现。
type ToolExecutor interface {
	Specs() []ToolSpec
	Call(ctx context.Context, name string, args json.RawMessage) (string, error)
}

// UsageCounter 持久化每日用量；ok=false 表示已达上限且本次未计数。
type UsageCounter interface {
	ConsumeAIUsage(ctx context.Context, day, kind string, limit int) (used int, ok bool, err error)
}

// SetUsage 注入每日配额计数器（通常是 *store.Store）。
func (r *Runtime) SetUsage(u UsageCounter) {
	r.mu.Lock()
	r.usage = u
	r.mu.Unlock()
}

// 流式事件类型。
const (
	EventToolStart  = "tool_start"
	EventToolResult = "tool_result"
	EventDelta      = "delta"
	EventDone       = "done"
	EventError      = "error"
)

// Event 是编排过程中的分步事件（供 SSE 推给前端或写入轨迹）。
type Event struct {
	Type      string `json:"type"`
	Step      int    `json:"step,omitempty"`
	CallID    string `json:"callId,omitempty"`
	Tool      string `json:"tool,omitempty"`
	Args      string `json:"args,omitempty"`
	OK        bool   `json:"ok,omitempty"`
	Error     string `json:"error,omitempty"`
	Text      string `json:"text,omitempty"`
	Bytes     int    `json:"bytes,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
}

// ToolTrace 记录一次工具调用（结果已由工具层裁剪与清洗）。
type ToolTrace struct {
	Step       int    `json:"step"`
	CallID     string `json:"callId"`
	Tool       string `json:"tool"`
	Args       string `json:"args"`
	OK         bool   `json:"ok"`
	Error      string `json:"error,omitempty"`
	Result     string `json:"result,omitempty"`
	DurationMs int64  `json:"durationMs"`
}

// AgentRequest 是一轮对话请求。Messages 通常为 system + 历史 + 本轮 user。
type AgentRequest struct {
	Messages []Message
	Tools    ToolExecutor
	OnEvent  func(Event)
	NoStream bool // 强制非流式（默认优先流式）
}

// AgentResult 是一轮对话结果。Messages 含本轮新增的 assistant / tool 消息。
type AgentResult struct {
	Text string `json:"text"`
	// Reasoning 是最后一步（给出正文的那一步）的思考内容：存进会话历史供后续轮次回传，不给用户看。
	Reasoning string      `json:"-"`
	Messages  []Message   `json:"messages"`
	Trace     []ToolTrace `json:"trace"`
	Steps     int         `json:"steps"`
	Truncated bool        `json:"truncated"`
}

const (
	maxCallsPerStep = 6
	maxToolArgs     = 8 << 10
	maxStream       = 4 << 20
	maxTotalTimeout = 15 * time.Minute
	stepLimitNudge  = "已达到本轮工具调用上限，请不要再调用任何工具，直接基于以上已获取的数据给出最终回答，并说明哪些信息未能查询。"
)

var cst = time.FixedZone("CST", 8*3600)

// ErrDailyLimit 表示今日对话配额已用完。
var ErrDailyLimit = errors.New("今日 AI 对话次数已达上限")

// RunAgent 执行一轮带工具的对话。错误同时以 error 事件发出；错误文本不含地址、密钥与上游正文。
func (r *Runtime) RunAgent(ctx context.Context, req AgentRequest) (AgentResult, error) {
	r = r.self()
	emit := req.OnEvent
	if emit == nil {
		emit = func(Event) {}
	}
	var res AgentResult
	fail := func(err error) (AgentResult, error) {
		emit(Event{Type: EventError, Error: err.Error()})
		return res, err
	}
	s, _ := r.Resolve()
	if s.Source == SourceNone {
		return fail(ErrNotConfigured)
	}
	if err := r.consumeQuota(ctx, s.DailyLimit); err != nil {
		return fail(r.finish(ctx, s, &callStats{began: time.Now()}, err))
	}
	maxSteps := max(s.MaxToolSteps, 1)
	total := min(time.Duration(maxSteps+2)*max(s.Timeout, time.Second), maxTotalTimeout)
	ctx, cancel := context.WithTimeout(ctx, total)
	defer cancel()

	var specs []ToolSpec
	if req.Tools != nil {
		specs = req.Tools.Specs()
	}
	msgs := append([]Message(nil), req.Messages...)
	base := len(msgs)
	for step := 1; ; step++ {
		withTools := len(specs) > 0 && step <= maxSteps
		turn, err := r.chatTurn(ctx, s, msgs, specs, withTools, !req.NoStream, func(text string) {
			emit(Event{Type: EventDelta, Step: step, Text: text})
		})
		if err != nil {
			if ctx.Err() != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
				err = newCallError(KindTimeout, "AI 对话总耗时超限，已中止", 0, errTimeout)
			}
			return fail(err)
		}
		res.Steps = step
		if !withTools || len(turn.ToolCalls) == 0 {
			text := strings.TrimSpace(turn.Content)
			if text == "" {
				return fail(newCallError(KindEmpty, "模型返回了空回复", 0, nil))
			}
			if r.LeaksKey(text) {
				return fail(errors.New("投研模型输出异常，已拦截"))
			}
			res.Text, res.Reasoning = text, turn.Reasoning
			if res.Reasoning == "" {
				res.Reasoning = turn.TagThought // 存进会话历史；回不回传由服务商规则决定
			}
			msgs = append(msgs, Message{Role: "assistant", Content: text, ReasoningContent: res.Reasoning})
			res.Messages = msgs[base:]
			emit(Event{Type: EventDone, Step: step, Text: text, Truncated: res.Truncated})
			return res, nil
		}
		for i := range turn.ToolCalls {
			if turn.ToolCalls[i].ID == "" {
				turn.ToolCalls[i].ID = fmt.Sprintf("call_%d_%d", step, i)
			}
			turn.ToolCalls[i].Type = "function"
		}
		// 思考模式的服务要求带 tools 的后续请求原样回传本轮思考内容，否则返回 HTTP 400。
		call := Message{Role: "assistant", Content: turn.Content, ReasoningContent: turn.Reasoning, ToolCalls: turn.ToolCalls}
		if turn.Reasoning == "" && turn.TagThought != "" {
			call.Content = turn.Raw // 思考写在正文里的服务：原样回传，和它自己输出的一样
		}
		msgs = append(msgs, call)
		for i, call := range turn.ToolCalls {
			trace := r.runTool(ctx, req.Tools, step, i, call, emit)
			if err := ctx.Err(); err != nil {
				return fail(err)
			}
			res.Trace = append(res.Trace, trace)
			content := trace.Result
			if !trace.OK {
				b, _ := json.Marshal(map[string]string{"error": trace.Error})
				content = string(b)
			}
			msgs = append(msgs, Message{Role: "tool", ToolCallID: call.ID, Content: content})
		}
		if step >= maxSteps {
			res.Truncated = true
			msgs = append(msgs, Message{Role: "user", Content: stepLimitNudge})
		}
	}
}

func (r *Runtime) runTool(ctx context.Context, tools ToolExecutor, step, index int, call ToolCall, emit func(Event)) ToolTrace {
	args := strings.TrimSpace(call.Function.Arguments)
	if args == "" {
		args = "{}"
	}
	trace := ToolTrace{Step: step, CallID: call.ID, Tool: call.Function.Name, Args: clipRunes(args, 500)}
	emit(Event{Type: EventToolStart, Step: step, CallID: call.ID, Tool: trace.Tool, Args: trace.Args})
	began := time.Now()
	switch {
	case index >= maxCallsPerStep:
		trace.Error = fmt.Sprintf("单步最多调用 %d 个工具，本次已跳过", maxCallsPerStep)
	case len(args) > maxToolArgs:
		trace.Error = "工具参数过长"
	case !json.Valid([]byte(args)):
		trace.Error = "工具参数不是合法 JSON"
	default:
		out, err := tools.Call(ctx, call.Function.Name, json.RawMessage(args))
		if err != nil {
			trace.Error = err.Error()
		} else {
			trace.OK, trace.Result = true, out
		}
	}
	trace.DurationMs = time.Since(began).Milliseconds()
	emit(Event{Type: EventToolResult, Step: step, CallID: call.ID, Tool: trace.Tool, OK: trace.OK, Error: trace.Error, Bytes: len(trace.Result)})
	return trace
}

func (r *Runtime) consumeQuota(ctx context.Context, limit int) error {
	r.mu.RLock()
	usage, now := r.usage, r.now
	r.mu.RUnlock()
	if usage == nil {
		return nil
	}
	if now == nil {
		now = time.Now
	}
	if limit <= 0 {
		limit = 100
	}
	_, ok, err := usage.ConsumeAIUsage(ctx, now().In(cst).Format(time.DateOnly), "chat", limit)
	if err != nil {
		return errors.New("AI 用量计数失败，请稍后再试")
	}
	if !ok {
		return fmt.Errorf("%w（%d 次），可在「系统设置 → AI 投研配置」调整每日配额，或明天再试", ErrDailyLimit, limit)
	}
	return nil
}

type turnResult struct {
	Content   string
	Reasoning string // 思考内容（reasoning_content），带工具的下一步须回传
	ToolCalls []ToolCall
	// 正文里夹带的 <think> 思考块：Content 已剥掉，Raw 是原始正文，TagThought 是剥下来的思考。
	// 这类服务没有单独的思考字段，带工具的下一步照原样回传 Raw，不改成 reasoning_content。
	Raw        string
	TagThought string
}

// chatTurn 发送一次模型请求；stream 时优先解析 SSE，服务端返回普通 JSON 时兼容。每一步记一次调用。
func (r *Runtime) chatTurn(ctx context.Context, s Settings, msgs []Message, specs []ToolSpec, withTools, stream bool, onDelta func(string)) (turnResult, error) {
	st := &callStats{began: time.Now()}
	turn, err := r.chatTurnOnce(ctx, s, msgs, specs, withTools, stream, onDelta, st)
	if err == nil && strings.TrimSpace(turn.Content) == "" && len(turn.ToolCalls) == 0 {
		err = emptyReplyError(st.finish, st.reasoning)
	}
	if err = r.finish(ctx, s, st, err); err != nil {
		return turnResult{}, err
	}
	return turn, nil
}

func (r *Runtime) chatTurnOnce(ctx context.Context, s Settings, msgs []Message, specs []ToolSpec, withTools, stream bool, onDelta func(string), st *callStats) (turnResult, error) {
	body := map[string]any{"model": s.Model, "messages": msgs, "temperature": s.Temperature}
	if withTools {
		defs := make([]map[string]any, 0, len(specs))
		for _, spec := range specs {
			defs = append(defs, map[string]any{"type": "function", "function": spec})
		}
		body["tools"], body["tool_choice"] = defs, "auto"
	}
	if stream {
		body["stream"] = true
	}
	c, err := r.post(ctx, s, body, st)
	if err != nil {
		return turnResult{}, err
	}
	defer c.close()
	if stream && strings.Contains(strings.ToLower(c.resp.Header.Get("Content-Type")), "text/event-stream") {
		filter := newThinkFilter(r.prefillsThink(s))
		turn, err := parseStream(ctx, c, onDelta, st, filter)
		_, _, orphan := splitThink(turn.Raw)
		switch {
		case err == nil && orphan:
			r.markPrefill(s)
		case filter.implicitMiss:
			r.unmarkPrefill(s) // 这次没思考：不再默认压住流开头，免得之后每次都等到结束才一次发出
		}
		return turn, err
	}
	out, err := decodeChat(ctx, c, st)
	if err != nil {
		return turnResult{}, err
	}
	msg := out.Choices[0].Message
	if msg.Content != "" {
		onDelta(msg.Content)
	}
	reasoning := msg.ReasoningContent
	if reasoning == "" {
		reasoning = msg.Reasoning
	}
	return turnResult{Content: msg.Content, Reasoning: reasoning, ToolCalls: msg.ToolCalls, Raw: msg.raw, TagThought: msg.tagThought}, nil
}

// parseStream 解析 OpenAI SSE：累积 delta.content，并按 index 拼接 delta.tool_calls 的分片参数。
// 正文增量先过 think 过滤器（正文里夹带的思考块不推给用户），最终正文按 SplitThink 剥干净。
func parseStream(ctx context.Context, c *modelCall, onDelta func(string), st *callStats, think *thinkFilter) (turnResult, error) {
	scanner := bufio.NewScanner(io.LimitReader(c.body, maxStream))
	scanner.Buffer(make([]byte, 64<<10), 1<<20)
	var content, reasoning strings.Builder
	calls := map[int]*ToolCall{}
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "[DONE]" {
			break
		}
		var chunk struct {
			Error   json.RawMessage `json:"error"`
			Choices []struct {
				FinishReason string `json:"finish_reason"`
				Delta        struct {
					Content          string `json:"content"`
					ReasoningContent string `json:"reasoning_content"`
					Reasoning        string `json:"reasoning"`
					ToolCalls        []struct {
						Index    int          `json:"index"`
						ID       string       `json:"id"`
						Function ToolFunction `json:"function"`
					} `json:"tool_calls"`
				} `json:"delta"`
			} `json:"choices"`
		}
		if json.Unmarshal([]byte(data), &chunk) != nil {
			continue
		}
		if len(chunk.Error) > 0 && string(chunk.Error) != "null" {
			return turnResult{}, bodyError(chunk.Error)
		}
		if len(chunk.Choices) == 0 {
			continue
		}
		if f := chunk.Choices[0].FinishReason; f != "" {
			st.finish = f
		}
		delta := chunk.Choices[0].Delta
		if delta.ReasoningContent != "" || delta.Reasoning != "" {
			st.reasoning = true
			// 大多数服务商用 reasoning_content；OpenRouter、部分 vLLM 版本用 reasoning（两个都给时内容相同，只取一个）。
			if delta.ReasoningContent != "" {
				reasoning.WriteString(delta.ReasoningContent)
			} else {
				reasoning.WriteString(delta.Reasoning)
			}
		}
		if delta.Content != "" {
			content.WriteString(delta.Content)
			if text := think.push(delta.Content); text != "" {
				onDelta(text)
			}
		}
		for _, part := range delta.ToolCalls {
			call := calls[part.Index]
			if call == nil {
				call = &ToolCall{Type: "function"}
				calls[part.Index] = call
			}
			if part.ID != "" {
				call.ID = part.ID
			}
			if part.Function.Name != "" {
				call.Function.Name = part.Function.Name
			}
			call.Function.Arguments += part.Function.Arguments
		}
	}
	if err := scanner.Err(); err != nil {
		return turnResult{}, c.readErr(ctx, err)
	}
	if err := c.readErr(ctx, nil); err != nil {
		return turnResult{}, err
	}
	if text := think.flush(); text != "" {
		onDelta(text)
	}
	indexes := make([]int, 0, len(calls))
	for i := range calls {
		indexes = append(indexes, i)
	}
	sort.Ints(indexes)
	visible, thought := SplitThink(content.String())
	if thought != "" {
		st.reasoning = true
	}
	out := turnResult{Content: visible, Reasoning: reasoning.String(), Raw: content.String(), TagThought: thought}
	for _, i := range indexes {
		if calls[i].Function.Name != "" {
			out.ToolCalls = append(out.ToolCalls, *calls[i])
		}
	}
	return out, nil
}

func clipRunes(text string, n int) string {
	runes := []rune(text)
	if len(runes) <= n {
		return text
	}
	return string(runes[:n]) + "…"
}
