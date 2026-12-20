// Package ai 是投研模型（OpenAI 兼容 /chat/completions）的客户端与运行时配置。
//
// 配置来源（P10-B1）：优先使用数据库 app_config 中的 AI 配置（Web 设置页「AI 投研配置」维护，保存即热生效）；
// 数据库未填写地址与模型时，向下兼容回退旧环境变量 MT_RESEARCH_AI_BASE_URL / MT_RESEARCH_AI_MODEL / MT_RESEARCH_AI_API_KEY。
// 盘后简报、自然语言建策略与新闻 LLM 标签共用同一个 Runtime；不依赖 Web 层，job 与 cmd 可直接引用。
//
// 密钥安全：Runtime 永不在错误、状态或日志中输出密钥；状态只给出是否已设置与脱敏掩码。
// 调用失败返回 *CallError（见 calls.go）：Error() 是白话一句；上游错误只取 JSON 错误体里 message/code/type 的截断摘要
// （去掉密钥与地址），供设置页 ⓘ 与失败日志使用，原始响应正文从不外露。
// 已保存的密钥只会发往保存它时的同一主机（scheme+host），更换地址须重新填写，防止被转发到其他服务。
package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"market-thermometer/internal/config"
)

const (
	envBaseURL = "MT_RESEARCH_AI_BASE_URL"
	envModel   = "MT_RESEARCH_AI_MODEL"
	envAPIKey  = "MT_RESEARCH_AI_API_KEY"

	maxResponse  = 256 << 10
	probeTimeout = 20 * time.Second // 单次请求的空闲超时；整次测试另有总时长上限（web.aiTestBudget）
)

// 配置来源。
const (
	SourceDB   = "db"
	SourceEnv  = "env"
	SourceNone = "none"
)

// ErrNotConfigured 表示未配置或配置了不安全的模型地址。
var ErrNotConfigured = errors.New("请先在「系统设置 → AI 投研配置」中配置模型地址和模型名")

// Settings 是一次调用实际使用的模型参数（已解析来源与密钥）。不得序列化输出。
type Settings struct {
	BaseURL      string
	Model        string
	APIKey       string
	Timeout      time.Duration
	Temperature  float64
	MaxToolSteps int
	DailyLimit   int
	UseProxy     bool
	Proxy        string // 设置页 http_proxy；为空且 UseProxy 时读系统代理环境变量
	Source       string
	Thinking     string         // 设置页思考档位（off / low / medium / high / auto），只用于标了需要推理的用途
	ExtraBody    map[string]any // 设置页附加请求参数（已校验）
}

// Status 是给前端展示的脱敏状态。
type Status struct {
	Source              string `json:"source"` // db | env | none
	EffectiveConfigured bool   `json:"effectiveConfigured"`
	EffectiveBaseURL    string `json:"effectiveBaseUrl,omitempty"`
	EffectiveModel      string `json:"effectiveModel,omitempty"`
	APIKeySet           bool   `json:"apiKeySet"` // 数据库已保存密钥
	APIKeyMask          string `json:"apiKeyMask,omitempty"`
	EnvConfigured       bool   `json:"envConfigured"`
	EnvAPIKeySet        bool   `json:"envApiKeySet"`
	Reason              string `json:"reason,omitempty"`
}

// Runtime 持有热更新的 AI 配置；并发安全。
type Runtime struct {
	mu        sync.RWMutex
	cfg       config.AI
	httpProxy string
	getenv    func(string) string
	transport *http.Transport // 按代理缓存的连接池
	transKey  string
	usage     UsageCounter     // 每日对话配额计数（P10-B2）；nil 时不限
	now       func() time.Time // 测试注入
	backoff   []time.Duration  // 重试等待（测试注入）；nil 用 defaultBackoff
	thinkers  map[string]bool  // 已发现会把输出上限用在思考上的模型（地址+模型 id）
	prefill   map[string]bool  // 已发现对话模板预填 <think>、正文里只有 </think> 的模型（地址+模型 id）
	thinkMemo map[string]int   // 思考参数被拒后退到的级别（地址+模型+档位）
	calls     callLog          // 最近调用记录
}

// NewRuntime 返回使用默认配置（关闭、回退环境变量）的运行时。
func NewRuntime() *Runtime {
	return &Runtime{cfg: config.DefaultAI(), getenv: os.Getenv}
}

// fallbackRuntime 供 nil *Runtime 调用时使用（只读环境变量），避免未注入运行时的调用方空指针。
var fallbackRuntime = NewRuntime()

func (r *Runtime) self() *Runtime {
	if r == nil {
		return fallbackRuntime
	}
	return r
}

// Apply 热更新配置（保存设置或热重载时调用）。httpProxy 为系统设置中的出站代理。
func (r *Runtime) Apply(cfg config.AI, httpProxy string) {
	if err := cfg.Normalize(); err != nil {
		cfg = config.DefaultAI() // 非法配置不会通过保存校验；这里兜底为关闭，避免使用半截配置
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cfg = cfg
	r.httpProxy = strings.TrimSpace(httpProxy)
}

// Config 返回当前生效的（含密钥的）配置副本，仅供服务端合并保存使用。
func (r *Runtime) Config() config.AI {
	r = r.self()
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.cfg
}

type envSettings struct{ base, model, key string }

func (r *Runtime) env() (envSettings, bool) {
	get := r.getenv
	if get == nil {
		get = os.Getenv
	}
	e := envSettings{
		base:  strings.TrimRight(strings.TrimSpace(get(envBaseURL)), "/"),
		model: strings.TrimSpace(get(envModel)),
		key:   strings.TrimSpace(get(envAPIKey)),
	}
	if e.base == "" || e.model == "" || config.ValidateAIBaseURL(e.base) != nil {
		return e, false
	}
	return e, true
}

// Resolve 返回当前生效的调用参数：数据库已填写地址与模型且开启时用数据库，
// 数据库地址与模型均未填写时回退环境变量；数据库已填写但关闭时视为关闭。
func (r *Runtime) Resolve() (Settings, Status) {
	r = r.self()
	r.mu.RLock()
	cfg, proxy := r.cfg, r.httpProxy
	r.mu.RUnlock()
	env, envOK := r.env()
	st := Status{Source: SourceNone, APIKeySet: cfg.APIKey != "", APIKeyMask: MaskKey(cfg.APIKey), EnvConfigured: envOK, EnvAPIKeySet: env.key != ""}
	s := Settings{
		Timeout: time.Duration(cfg.TimeoutSec) * time.Second, Temperature: cfg.Temperature,
		MaxToolSteps: cfg.MaxToolSteps, DailyLimit: cfg.DailyLimit, UseProxy: cfg.UseProxy, Proxy: proxy, Source: SourceNone,
		Thinking: cfg.Thinking,
	}
	if s.Thinking == "" {
		s.Thinking = ThinkOff
	}
	if extra, err := config.ParseAIExtraBody(cfg.ExtraBody); err == nil {
		s.ExtraBody = extra
	}
	dbFilled := cfg.BaseURL != "" && cfg.Model != ""
	switch {
	case dbFilled && cfg.Enabled:
		s.BaseURL, s.Model, s.APIKey, s.Source = cfg.BaseURL, cfg.Model, cfg.APIKey, SourceDB
		if s.APIKey == "" && envOK && SameHost(env.base, cfg.BaseURL) {
			s.APIKey = env.key
		}
	case dbFilled:
		st.Reason = "AI 投研已在设置页关闭"
		return s, st
	case envOK:
		s.BaseURL, s.Model, s.APIKey, s.Source = env.base, env.model, env.key, SourceEnv
	default:
		st.Reason = "未配置模型地址与模型名"
		return s, st
	}
	st.Source, st.EffectiveConfigured, st.EffectiveBaseURL, st.EffectiveModel = s.Source, true, s.BaseURL, s.Model
	return s, st
}

// Status 返回脱敏状态。
func (r *Runtime) Status() Status {
	r = r.self()
	_, st := r.Resolve()
	return st
}

// Configured 报告是否有可用的模型配置。
func (r *Runtime) Configured() bool {
	r = r.self()
	return r.Status().EffectiveConfigured
}

// LeaksKey 报告文本是否包含已配置的任一密钥（模型输出写库或返回前的兜底检查）。
func (r *Runtime) LeaksKey(text string) bool {
	r = r.self()
	r.mu.RLock()
	dbKey := r.cfg.APIKey
	r.mu.RUnlock()
	env, _ := r.env()
	for _, key := range []string{dbKey, env.key} {
		if key != "" && strings.Contains(text, key) {
			return true
		}
	}
	return false
}

// MaskKey 生成脱敏掩码（如 sk-***1234）；短密钥只显示 ***。空串返回空串。
func MaskKey(key string) string {
	switch n := len(key); {
	case n == 0:
		return ""
	case n >= 16:
		return key[:3] + "***" + key[n-4:]
	case n >= 8:
		return "***" + key[n-2:]
	default:
		return "***"
	}
}

// IsMasked 报告提交的密钥是否只是掩码（含 ***），掩码永不作为新密钥保存。
func IsMasked(key string) bool { return strings.Contains(key, "***") }

// SameHost 比较两个地址的 scheme 与 host:port（不区分大小写）。
func SameHost(a, b string) bool {
	ua, errA := url.Parse(a)
	ub, errB := url.Parse(b)
	if errA != nil || errB != nil || ua.Host == "" {
		return false
	}
	return strings.EqualFold(ua.Scheme, ub.Scheme) && strings.EqualFold(ua.Host, ub.Host)
}

// MergeKey 计算保存时的密钥：显式清空 → 空；提交了非掩码新值 → 新值；否则保留原密钥。
// 原密钥只在地址主机未变时保留；地址主机改变而未填写新密钥时返回错误，防止旧密钥被发往新主机。
func MergeKey(prev config.AI, nextBaseURL, submitted string, clear bool) (string, error) {
	submitted = strings.TrimSpace(submitted)
	switch {
	case clear:
		return "", nil
	case submitted != "" && !IsMasked(submitted):
		return submitted, nil
	case prev.APIKey == "":
		return "", nil
	case nextBaseURL != "" && !SameHost(prev.BaseURL, nextBaseURL):
		return "", errors.New("更换模型服务地址时请重新填写 API Key（或点击「清空」后保存），已保存的密钥不会发往新地址")
	default:
		return prev.APIKey, nil
	}
}

// ProbeRequest 是「测试连接」的临时表单；字段为空时取已保存配置。
type ProbeRequest struct {
	BaseURL  string `json:"baseUrl"`
	Model    string `json:"model"`
	APIKey   string `json:"apiKey"`
	UseProxy *bool  `json:"useProxy"`
	// Thinking 是表单上选的思考档位：测试连接按它试，确认参数真的生效。
	Thinking *string `json:"thinking"`
	// ExtraBody 是表单上的附加请求参数（JSON 对象文本）。
	ExtraBody *string `json:"extraBody"`
}

// ProbeSettings 用临时表单合并当前配置得到测试参数。表单未填密钥时，
// 仅当地址与已保存（或环境变量）地址同主机才复用对应密钥。
func (r *Runtime) ProbeSettings(req ProbeRequest) (Settings, error) {
	r = r.self()
	current, _ := r.Resolve()
	r.mu.RLock()
	cfg := r.cfg
	r.mu.RUnlock()
	base := strings.TrimRight(strings.TrimSpace(req.BaseURL), "/")
	model := strings.TrimSpace(req.Model)
	s := current
	if base == "" && model == "" {
		if current.Source == SourceNone {
			return Settings{}, ErrNotConfigured
		}
	} else {
		if base == "" || model == "" {
			return Settings{}, errors.New("请同时填写模型地址与模型名")
		}
		if err := config.ValidateAIBaseURL(base); err != nil {
			return Settings{}, err
		}
		s.BaseURL, s.Model, s.APIKey, s.Source = base, model, "", "form"
		env, _ := r.env()
		switch {
		case cfg.APIKey != "" && SameHost(base, cfg.BaseURL):
			s.APIKey = cfg.APIKey
		case env.key != "" && env.base != "" && SameHost(base, env.base):
			s.APIKey = env.key
		}
	}
	if key := strings.TrimSpace(req.APIKey); key != "" && !IsMasked(key) {
		s.APIKey = key
	}
	if req.UseProxy != nil {
		s.UseProxy = *req.UseProxy
	}
	if req.Thinking != nil {
		level := strings.ToLower(strings.TrimSpace(*req.Thinking))
		if level == "" {
			level = ThinkOff
		}
		if !slices.Contains(config.AIThinkingLevels, level) {
			return Settings{}, errors.New("思考档位只能是 关闭 / 低 / 中 / 高 / 跟随服务商默认")
		}
		s.Thinking = level
	}
	if req.ExtraBody != nil {
		extra, err := config.ParseAIExtraBody(*req.ExtraBody)
		if err != nil {
			return Settings{}, err
		}
		s.ExtraBody = extra
	}
	if s.Timeout <= 0 || s.Timeout > probeTimeout {
		s.Timeout = probeTimeout
	}
	return s, nil
}

// ProbeResult 是连通性测试结果；Error、Upstream 与 ReplyPreview 均已脱敏。
type ProbeResult struct {
	OK           bool   `json:"ok"`
	LatencyMs    int64  `json:"latencyMs"`
	Model        string `json:"model"`
	ReplyPreview string `json:"replyPreview,omitempty"`
	Error        string `json:"error,omitempty"`    // 白话一句
	Kind         string `json:"kind,omitempty"`     // 失败类型（Kind* 常量）
	Status       int    `json:"status,omitempty"`   // 上游 HTTP 状态码
	Upstream     string `json:"upstream,omitempty"` // 上游错误摘要
	Attempts     int    `json:"attempts"`           // 实际请求次数（>1 表示重试过）
	Note         string `json:"note,omitempty"`     // 成功但值得一提的情况（重试过、思考占满上限等）
	ThinkingInfo
}

// probeMaxTokens 是测试连接的输出上限。推理模型（如默认开启思考的模型）会把思考过程计入 max_tokens，
// 上限太小（早先是 16）时正文常常还没开始就被截断，表现为“时好时坏”。
const probeMaxTokens = 512

// Probe 发送一次最小化 chat/completions 请求。鉴权、模型 id 与响应格式都正常、只是正文被长度上限截断时也算连上了。
func (r *Runtime) Probe(ctx context.Context, s Settings) ProbeResult {
	r = r.self()
	if _, ok := ctx.Value(purposeKey{}).(string); !ok {
		ctx = WithPurpose(ctx, "测试连接")
	}
	if _, ok := ctx.Value(thinkingKey{}).(string); !ok {
		ctx = WithThinking(ctx, s.Thinking) // 测试连接按表单上选的档位试，才能确认参数生效
	}
	st := &callStats{began: time.Now()}
	out, err := r.complete(ctx, s, []Message{{Role: "user", Content: "连通性测试：请只回复 OK"}}, probeMaxTokens, st)
	if ce := AsCallError(err); ce != nil && ce.Kind == KindTruncated {
		err, st.note = nil, "连上了，但模型把输出上限都用在了思考上，没有给出正文"
	}
	err = r.finish(ctx, s, st, err)
	res := ProbeResult{LatencyMs: time.Since(st.began).Milliseconds(), Model: s.Model, Attempts: st.attempts, Note: st.note, ThinkingInfo: st.thinkingInfo()}
	if err != nil {
		ce := AsCallError(err)
		res.Error, res.Kind, res.Status, res.Upstream = ce.Message, ce.Kind, ce.Status, ce.Upstream
		return res
	}
	content := ""
	if len(out.Choices) > 0 {
		content = out.Choices[0].Message.Content
	}
	preview := []rune(strings.TrimSpace(content))
	if len(preview) > 80 {
		preview = preview[:80]
	}
	res.OK, res.ReplyPreview = true, scrubKey(string(preview), s.APIKey)
	return res
}

func scrubKey(text, key string) string {
	if key == "" {
		return text
	}
	return strings.ReplaceAll(text, key, "***")
}

// Message 是一条 OpenAI 兼容聊天消息。
type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
	// ReasoningContent 是思考模式下模型返回的思考内容。带 tools 的多步对话里必须原样回传
	// （DeepSeek 等服务不回传会报 HTTP 400），只在模型返回过时才非空。
	ReasoningContent string     `json:"reasoning_content,omitempty"`
	ToolCalls        []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID       string     `json:"tool_call_id,omitempty"`
	Name             string     `json:"name,omitempty"`
	// Replayed 标记这条消息来自会话历史（之前的轮次）。历史助手消息的思考内容按服务商规则决定回不回传
	// （见 replayHistoryReasoning），本轮工具步骤里的思考内容照旧原样回传。
	Replayed bool `json:"-"`
	// emptyReasoning：要回传历史思考、但这条历史消息没有存下思考内容（升级前的会话、当时没开思考）时，
	// 明确发 reasoning_content: ""，而不是省略这个字段。
	emptyReasoning bool
}

// MarshalJSON 在 emptyReasoning 时明确写出空的 reasoning_content。
func (m Message) MarshalJSON() ([]byte, error) {
	type plain Message
	if m.emptyReasoning && m.ReasoningContent == "" {
		return json.Marshal(struct {
			plain
			ReasoningContent string `json:"reasoning_content"`
		}{plain: plain(m)})
	}
	return json.Marshal(plain(m))
}

// ToolCall 是模型返回的一次函数调用。
type ToolCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function ToolFunction `json:"function"`
}

// ToolFunction 是函数调用的名称与 JSON 参数串。
type ToolFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// Complete 以 system=instruction、user=input 调用投研模型，返回去掉 Markdown 代码围栏的文本。
// 错误为 *CallError：Error() 是不含地址、密钥或上游正文的一句白话，可直接返回给前端。
func (r *Runtime) Complete(ctx context.Context, instruction, input string) (string, error) {
	r = r.self()
	s, _ := r.Resolve()
	if s.Source == SourceNone {
		return "", ErrNotConfigured
	}
	st := &callStats{began: time.Now()}
	out, err := r.complete(ctx, s, []Message{{Role: "system", Content: instruction}, {Role: "user", Content: input}}, 0, st)
	if err = r.finish(ctx, s, st, err); err != nil {
		return "", err
	}
	return StripCodeFence(out.Choices[0].Message.Content), nil
}

// chatChoice / chatResponse 是非流式 chat/completions 响应里用到的字段。
type chatChoice struct {
	Message struct {
		Content          string     `json:"content"`
		ReasoningContent string     `json:"reasoning_content"`
		Reasoning        string     `json:"reasoning"`
		ToolCalls        []ToolCall `json:"tool_calls"`
	} `json:"message"`
	FinishReason string `json:"finish_reason"`
}

type chatResponse struct {
	Model   string       `json:"model"`
	Choices []chatChoice `json:"choices"`
	Usage   *struct {
		PromptTokens            int  `json:"prompt_tokens"`
		CompletionTokens        int  `json:"completion_tokens"`
		ReasoningTokens         *int `json:"reasoning_tokens"` // 少数服务商直接放在 usage 下
		CompletionTokensDetails *struct {
			ReasoningTokens *int `json:"reasoning_tokens"`
		} `json:"completion_tokens_details"`
	} `json:"usage"`
	Error json.RawMessage `json:"error"`
}

// complete 发送非流式补全，返回至少有一条非空正文的响应。maxTokens>0 时设置输出上限：
// 推理模型把上限全用在思考上、正文为空被截断时，记住该模型并按「上限 + 思考预算」补发一次（之后的调用直接用加大的上限）。
func (r *Runtime) complete(ctx context.Context, s Settings, messages []Message, maxTokens int, st *callStats) (chatResponse, error) {
	if st.plan == nil {
		st.plan = r.planThinking(ctx, s)
	}
	if maxTokens > 0 && thinkingOn(st.plan.sentLevel()) {
		maxTokens += thinkingBudget(st.plan.sentLevel()) // 开了思考：max_tokens 把思考也算进去，先留足预算
	}
	boosted := false
	if maxTokens > 0 && r.reasoningModel(s) {
		maxTokens, boosted = maxTokens+reasoningAllowance, true
	}
	for {
		body := map[string]any{"model": s.Model, "messages": messages, "temperature": s.Temperature}
		if maxTokens > 0 {
			body["max_tokens"] = maxTokens
		}
		c, err := r.post(ctx, s, body, st)
		if err != nil {
			return chatResponse{}, err
		}
		out, err := decodeChat(ctx, c, st)
		c.close()
		if err != nil {
			return out, err
		}
		ch := out.Choices[0]
		if strings.TrimSpace(ch.Message.Content) != "" {
			return out, nil
		}
		ce := emptyReplyError(ch.FinishReason, st.reasoning)
		if ce.Kind == KindTruncated && maxTokens > 0 && !boosted {
			r.markReasoning(s)
			maxTokens, boosted = maxTokens+reasoningAllowance, true
			st.note = "模型思考时用光了输出上限，已自动加大上限补发 1 次"
			log.Printf("ai call retry purpose=%q reason=truncated attempt=%d finish=%q reasoning=%t host=%q model=%q max_tokens=%d",
				purposeOf(ctx), st.attempts, ch.FinishReason, st.reasoning, hostOf(s.BaseURL), s.Model, maxTokens)
			continue
		}
		return out, ce
	}
}

// emptyReplyError 区分「被输出上限截断」「被内容过滤」与普通空回复。
func emptyReplyError(finish string, reasoning bool) *CallError {
	var ce *CallError
	switch finish {
	case "length":
		ce = newCallError(KindTruncated, "模型回复被输出长度上限截断，没有给出正文（推理模型的思考过程也计入上限）", http.StatusOK, nil)
	case "content_filter":
		ce = newCallError(KindEmpty, "模型回复被服务商的内容过滤拦下，没有给出正文", http.StatusOK, nil)
	default:
		ce = newCallError(KindEmpty, "模型返回了空回复", http.StatusOK, nil)
	}
	ce.Finish, ce.Reasoning = finish, reasoning
	return ce
}

// decodeChat 解析非流式响应，区分超时、中途断开、格式不对与 200 里夹带的错误体。
func decodeChat(ctx context.Context, c *modelCall, st *callStats) (chatResponse, error) {
	var out chatResponse
	if err := json.NewDecoder(io.LimitReader(c.body, maxResponse)).Decode(&out); err != nil {
		if c.timedOut() || ctx.Err() != nil {
			return out, c.readErr(ctx, err)
		}
		var netErr net.Error
		if errors.Is(err, io.ErrUnexpectedEOF) || errors.As(err, &netErr) {
			ce := newCallError(KindInterrupted, "模型响应中途断开，请重试", http.StatusOK, nil)
			ce.Upstream = networkSummary(err)
			return out, ce
		}
		return out, newCallError(KindFormat, "模型返回的内容不是 OpenAI 兼容的 JSON，请核对接口地址", http.StatusOK, nil)
	}
	if len(out.Error) > 0 && string(out.Error) != "null" {
		return out, bodyError(out.Error)
	}
	if len(out.Choices) == 0 {
		return out, newCallError(KindFormat, "模型的响应里没有 choices，不是标准的 OpenAI 兼容格式", http.StatusOK, nil)
	}
	ch := out.Choices[0]
	st.finish = ch.FinishReason
	st.reasoning = st.reasoning || ch.Message.ReasoningContent != "" || ch.Message.Reasoning != "" || hasThinkTag(ch.Message.Content)
	// 正文里夹带的思考块不给用户看；剥下来的思考在服务商没有单独返回思考内容时顶上。
	if visible, thought := SplitThink(ch.Message.Content); visible != ch.Message.Content {
		out.Choices[0].Message.Content = visible
		if ch.Message.ReasoningContent == "" && ch.Message.Reasoning == "" {
			out.Choices[0].Message.ReasoningContent = thought
		}
	}
	if u := out.Usage; u != nil {
		switch {
		case u.CompletionTokensDetails != nil && u.CompletionTokensDetails.ReasoningTokens != nil:
			st.reasoningTokens = u.CompletionTokensDetails.ReasoningTokens
		case u.ReasoningTokens != nil:
			st.reasoningTokens = u.ReasoningTokens
		}
	}
	return out, nil
}

// bodyError 处理 HTTP 200 却在正文（或流式分块）里返回 error 的情况：按错误文本归类。
func bodyError(raw json.RawMessage) *CallError {
	wrapped, _ := json.Marshal(map[string]json.RawMessage{"error": raw})
	up := parseUpstreamError(wrapped)
	text := up.text()
	var ce *CallError
	switch {
	case mentionsBalance(text):
		ce = newCallError(KindBalance, "服务商账户余额或额度不足，请到服务商充值或换密钥", http.StatusOK, nil)
	case mentionsMissingModel(text):
		ce = newCallError(KindModel, "模型 id 不存在或没有权限使用，请核对模型 id", http.StatusOK, nil)
	case containsAny(text, "api key", "api_key", "unauthorized", "authentication", "invalid key"):
		ce = newCallError(KindAuth, "密钥无效或没有权限，请检查 API Key", http.StatusOK, nil)
	case containsAny(text, "rate limit", "rate_limit", "too many requests"):
		ce = newCallError(KindRateLimit, "被服务商限流，请稍后再试", http.StatusOK, nil)
	default:
		ce = newCallError(KindBadRequest, "模型服务返回了错误，详情见上游错误", http.StatusOK, nil)
	}
	ce.Upstream = up.summary()
	return ce
}

var errTimeout = errors.New("投研模型请求超时")

func timeoutError(timeout time.Duration) *CallError {
	return newCallError(KindTimeout, fmt.Sprintf("模型服务响应超时（%d 秒内没有收到数据），可在高级设置里调大超时", int(timeout.Seconds())), 0, errTimeout)
}

// modelCall 是一次进行中的模型请求。body 每读到数据就重置空闲计时器：
// Settings.Timeout 是「无数据空闲超时」，流式长回答只要持续输出就不会被截断。
type modelCall struct {
	resp     *http.Response
	body     io.Reader
	timeout  time.Duration
	timedOut func() bool
	close    func()
}

type watchedBody struct {
	r     io.Reader
	touch func()
}

func (w watchedBody) Read(p []byte) (int, error) {
	n, err := w.r.Read(p)
	if n > 0 {
		w.touch()
	}
	return n, err
}

// readErr 把读取响应体时的错误转换为不含上游细节的提示。
func (c *modelCall) readErr(ctx context.Context, err error) error {
	switch {
	case c.timedOut():
		return timeoutError(c.timeout)
	case ctx.Err() != nil:
		return ctx.Err()
	case err != nil:
		ce := newCallError(KindInterrupted, "模型响应中途断开，请重试", http.StatusOK, nil)
		ce.Upstream = networkSummary(err)
		return ce
	default:
		return nil
	}
}

// post 发送 chat/completions 请求并检查状态码；成功时调用方负责 close。
// 暂时性错误（网络错误、5xx、非余额不足的 429）按退避重试，总请求数不超过 maxAttempts；超时不重试。
func (r *Runtime) post(ctx context.Context, s Settings, body map[string]any, st *callStats) (*modelCall, error) {
	if st.plan == nil {
		st.plan = r.planThinking(ctx, s)
	}
	timeout := s.Timeout
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	r.mu.RLock()
	backoff := r.backoff
	r.mu.RUnlock()
	if backoff == nil {
		backoff = defaultBackoff
	}
	for attempt := 1; ; {
		payload, err := json.Marshal(applyBody(replayHistoryReasoning(body, st.plan), st.plan, s.ExtraBody))
		if err != nil {
			return nil, newCallError(KindOther, "投研模型请求构造失败", 0, err)
		}
		st.attempts++
		c, ce, wait := r.attempt(ctx, s, payload, timeout)
		if ce == nil {
			st.status = http.StatusOK
			r.rememberThinking(st.plan)
			return c, nil
		}
		st.status = ce.Status
		// “思考内容必须回传”：按规则没有回传历史思考的服务商（认不出的自部署 / 代理地址）其实要求回传，
		// 补上历史思考内容再发一次，不退思考档位。
		if (ce.Status == http.StatusBadRequest || ce.Status == http.StatusUnprocessableEntity) && ce.Kind == KindBadRequest &&
			strings.Contains(strings.ToLower(ce.Upstream), "reasoning_content") && st.plan.canForceReplay(body) {
			st.plan.forceReplay = true
			log.Printf("ai call retry purpose=%q reason=reasoning_replay_required status=%d host=%q model=%q",
				purposeOf(ctx), ce.Status, hostOf(s.BaseURL), s.Model)
			continue
		}
		// 思考参数被拒（400/422，且不是模型不存在、鉴权、余额这类明显无关的原因）：退一级再发（开启 → 关闭 → 不发），
		// 不算暂时性重试的次数。
		if (ce.Status == http.StatusBadRequest || ce.Status == http.StatusUnprocessableEntity) && ce.Kind == KindBadRequest &&
			st.plan.canStepDown() && st.plan.current().params != nil {
			from := describeParams(st.plan.current().params)
			st.plan.step++
			st.thinkStepped = true
			// “思考内容必须回传”这类 400 是对话历史的问题（历史里有一轮没存下思考内容，服务商又不接受空的），
			// 不是服务商不认参数：这一次退级让对话能继续，但不记住，免得之后所有推理用途都被悄悄关掉思考。
			if strings.Contains(strings.ToLower(ce.Upstream), "reasoning_content") {
				st.plan.noMemo = true
			}
			log.Printf("ai call retry purpose=%q reason=thinking_params_rejected status=%d from=%q to=%q host=%q model=%q upstream=%q",
				purposeOf(ctx), ce.Status, from, describeParams(st.plan.current().params), hostOf(s.BaseURL), s.Model, clipUpstream(ce.Upstream, s))
			continue
		}
		if wait < 0 || attempt >= maxAttempts {
			return nil, ce
		}
		if i := attempt - 1; i < len(backoff) {
			wait = max(wait, backoff[i])
		}
		wait = min(wait, maxRetryAfter)
		if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) < wait+time.Second {
			return nil, ce // 剩余时间不够再试一次
		}
		log.Printf("ai call retry purpose=%q kind=%s status=%d attempt=%d wait_ms=%d host=%q model=%q upstream=%q",
			purposeOf(ctx), ce.Kind, ce.Status, attempt, wait.Milliseconds(), hostOf(s.BaseURL), s.Model, clipUpstream(ce.Upstream, s))
		if !sleepCtx(ctx, wait) {
			return nil, ctx.Err()
		}
		attempt++
	}
}

// attempt 发出一次请求。wait<0 表示不可重试；wait>=0 表示可重试，且至少等这么久（来自 Retry-After）。
func (r *Runtime) attempt(ctx context.Context, s Settings, payload []byte, timeout time.Duration) (*modelCall, *CallError, time.Duration) {
	ctx, cancel := context.WithCancel(ctx)
	var fired atomic.Bool
	timer := time.AfterFunc(timeout, func() { fired.Store(true); cancel() })
	stop := func() { timer.Stop(); cancel() }
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, s.BaseURL+"/chat/completions", bytes.NewReader(payload))
	if err != nil {
		stop()
		return nil, newCallError(KindAddress, "接口地址无效，请核对接口地址", 0, nil), -1
	}
	request.Header.Set("Content-Type", "application/json")
	if s.APIKey != "" {
		request.Header.Set("Authorization", "Bearer "+s.APIKey)
	}
	response, err := r.client(s).Do(request)
	if err != nil {
		stop()
		var netErr net.Error
		switch {
		case fired.Load() || errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout()):
			return nil, timeoutError(timeout), -1
		case errors.Is(err, context.Canceled):
			return nil, newCallError(KindCanceled, "调用已取消", 0, context.Canceled), -1
		default:
			ce := newCallError(KindNetwork, "连不上模型服务（网络不通、域名解析失败、连接被拒绝或被重置）", 0, nil)
			ce.Upstream = networkSummary(err)
			return nil, ce, 0
		}
	}
	c := &modelCall{resp: response, timeout: timeout, timedOut: fired.Load, close: func() { response.Body.Close(); stop() }}
	c.body = watchedBody{r: response.Body, touch: func() { timer.Reset(timeout) }}
	if response.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(io.LimitReader(response.Body, 64<<10))
		c.close()
		up := parseUpstreamError(raw)
		ce := classifyStatus(response.StatusCode, up)
		ce.Upstream = up.summary()
		if retryableStatus(response.StatusCode, ce) {
			return nil, ce, retryAfter(response.Header, time.Now())
		}
		return nil, ce, -1
	}
	return c, nil, 0
}

// client 返回按代理设置复用连接池的 HTTP 客户端。不跟随重定向：避免把 Authorization 带到别的主机。
func (r *Runtime) client(s Settings) *http.Client {
	noRedirect := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	// 代理语义：开启 → 设置页 http_proxy（未填则系统代理环境变量）；关闭 → 直连。
	// 仅环境变量来源（旧部署）保持原有行为：读系统代理环境变量。
	var proxy func(*http.Request) (*url.URL, error)
	key := "direct"
	switch {
	case s.UseProxy && s.Proxy != "":
		if u, err := url.Parse(s.Proxy); err == nil && u.Host != "" {
			proxy, key = http.ProxyURL(u), "proxy:"+s.Proxy
		} else {
			proxy, key = http.ProxyFromEnvironment, "env"
		}
	case s.UseProxy || s.Source == SourceEnv:
		proxy, key = http.ProxyFromEnvironment, "env"
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.transport == nil || r.transKey != key {
		if r.transport != nil {
			r.transport.CloseIdleConnections()
		}
		base := http.DefaultTransport.(*http.Transport).Clone()
		base.Proxy = proxy
		r.transport, r.transKey = base, key
	}
	return &http.Client{Transport: r.transport, CheckRedirect: noRedirect}
}

var codeFence = regexp.MustCompile("(?s)^```[a-zA-Z0-9_-]*\r?\n(.*)\r?\n```$")

// StripCodeFence 去掉模型常包在整段输出外的 ``` 代码围栏。
func StripCodeFence(text string) string {
	text = strings.TrimSpace(text)
	if match := codeFence.FindStringSubmatch(text); match != nil {
		return strings.TrimSpace(match[1])
	}
	return text
}
