package ai

// 思考档位（fix/ai-thinking）。
//
// 现在各家的模型大多有“思考”模式，而且 DeepSeek、百炼等不指定时默认开着：短任务也要先想一大段，
// 又慢又费 token，max_tokens 小时还会把正文挤没（#135）。这里统一处理：
//
//   - 档位：off（默认，明确关闭）/ low / medium / high / auto（不发思考参数，跟随服务商默认）。
//   - 按接口地址的主机名识别服务商，发它认的参数（官方文档出处见 PR 说明）；认不出的主机在 off 时发一组通用关闭参数。
//   - 参数被拒（HTTP 400/422）时逐级退：请求的档位 → 关闭参数 → 不发思考参数；退到能用的那一级后按“地址+模型+档位”记住，
//     之后直接用这一级（进程内记忆，重启后第一次调用会再试一次）。设置页的“附加请求参数”是用户自己写的，从不自动去掉。
//   - 用途：只有显式标了“需要推理”（WithReasoning）的位置跟随设置页档位，其余一律关闭；测试连接按表单上选的档位试（WithThinking）。

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"sort"
	"strings"

	"market-thermometer/internal/config"
)

// 思考档位。
const (
	ThinkOff    = "off"
	ThinkLow    = "low"
	ThinkMedium = "medium"
	ThinkHigh   = "high"
	ThinkAuto   = "auto"
)

// 参数方言。
const (
	dialectDeepSeek       = "deepseek"        // thinking.type + reasoning_effort（low / high / max）
	dialectThinkingType   = "thinking_type"   // 只有 thinking.type（Kimi、智谱、火山方舟）
	dialectEnableThinking = "enable_thinking" // enable_thinking + thinking_budget（百炼、硅基流动）
	dialectOpenAI         = "openai"          // reasoning_effort（none / low / medium / high）
	dialectOpenRouter     = "openrouter"      // reasoning.effort（none / low / medium / high）
	dialectGeneric        = "generic"         // 认不出的服务商
)

// providerHosts 按主机名（不含端口）识别服务商；键是主机名本身或以 . 开头的后缀。
var providerHosts = []struct {
	host, name, dialect string
}{
	{"api.deepseek.com", "DeepSeek", dialectDeepSeek},
	{"dashscope.aliyuncs.com", "阿里云百炼", dialectEnableThinking},
	{"dashscope-intl.aliyuncs.com", "阿里云百炼", dialectEnableThinking},
	{"dashscope-us.aliyuncs.com", "阿里云百炼", dialectEnableThinking},
	{"api.siliconflow.cn", "硅基流动", dialectEnableThinking},
	{"api.siliconflow.com", "硅基流动", dialectEnableThinking},
	{"api.openai.com", "OpenAI", dialectOpenAI},
	{"openrouter.ai", "OpenRouter", dialectOpenRouter},
	{".volces.com", "火山方舟", dialectThinkingType},
	{"api.moonshot.cn", "Kimi", dialectThinkingType},
	{"api.moonshot.ai", "Kimi", dialectThinkingType},
	{"open.bigmodel.cn", "智谱", dialectThinkingType},
	{"api.z.ai", "智谱", dialectThinkingType},
}

// detectProvider 按接口地址的主机名识别服务商，返回显示名与参数方言；认不出时为（"", generic）。
func detectProvider(baseURL string) (name, dialect string) {
	u, err := url.Parse(baseURL)
	if err != nil {
		return "", dialectGeneric
	}
	host := strings.ToLower(u.Hostname())
	for _, p := range providerHosts {
		if host == p.host || (strings.HasPrefix(p.host, ".") && strings.HasSuffix(host, p.host)) {
			return p.name, p.dialect
		}
	}
	return "", dialectGeneric
}

// thinkingBudget 是开启思考时给 max_tokens 额外留的预算，以及百炼 / 硅基流动的 thinking_budget。
func thinkingBudget(level string) int {
	switch level {
	case ThinkLow:
		return 1024
	case ThinkMedium:
		return 4096
	case ThinkHigh:
		return 8192
	}
	return 0
}

func thinkingOn(level string) bool {
	return level == ThinkLow || level == ThinkMedium || level == ThinkHigh
}

// thinkingParams 返回某方言在某档位下要合并进请求体的参数；auto 返回 nil。
func thinkingParams(dialect, level string) map[string]any {
	if level == ThinkAuto || level == "" {
		return nil
	}
	off := level == ThinkOff
	switch dialect {
	case dialectDeepSeek:
		if off {
			return map[string]any{"thinking": map[string]any{"type": "disabled"}}
		}
		effort := map[string]string{ThinkLow: "low", ThinkMedium: "high", ThinkHigh: "max"}[level]
		return map[string]any{"thinking": map[string]any{"type": "enabled"}, "reasoning_effort": effort}
	case dialectThinkingType:
		if off {
			return map[string]any{"thinking": map[string]any{"type": "disabled"}}
		}
		return map[string]any{"thinking": map[string]any{"type": "enabled"}}
	case dialectEnableThinking:
		if off {
			return map[string]any{"enable_thinking": false}
		}
		return map[string]any{"enable_thinking": true, "thinking_budget": thinkingBudget(level)}
	case dialectOpenAI:
		if off {
			return map[string]any{"reasoning_effort": "none"}
		}
		return map[string]any{"reasoning_effort": level}
	case dialectOpenRouter:
		if off {
			return map[string]any{"reasoning": map[string]any{"effort": "none"}}
		}
		return map[string]any{"reasoning": map[string]any{"effort": level}}
	default:
		if off {
			// 通用关闭组合：DeepSeek / Kimi / 智谱 / 方舟式、百炼 / 硅基流动式，以及 vLLM、SGLang 部署的 Qwen3 等模板开关。
			// 不夹带 reasoning_effort：有服务商在它和 thinking.disabled 同时出现时报 400。
			return map[string]any{
				"thinking":             map[string]any{"type": "disabled"},
				"enable_thinking":      false,
				"chat_template_kwargs": map[string]any{"enable_thinking": false},
			}
		}
		return map[string]any{"reasoning_effort": level}
	}
}

// describeParams 把参数压成一行给人看，例如 “thinking.type=disabled，reasoning_effort=low”。
func describeParams(params map[string]any) string {
	if len(params) == 0 {
		return ""
	}
	var parts []string
	var walk func(prefix string, v any)
	walk = func(prefix string, v any) {
		if m, ok := v.(map[string]any); ok {
			for k, sub := range m {
				walk(prefix+"."+k, sub)
			}
			return
		}
		parts = append(parts, fmt.Sprintf("%s=%v", prefix, v))
	}
	for k, v := range params {
		walk(k, v)
	}
	sort.Strings(parts)
	return strings.Join(parts, "，")
}

// ---- 用途 → 档位 ----

type thinkingKey struct{}
type reasoningKey struct{}

// WithThinking 指定这次调用的思考档位，优先于用途规则（测试连接用表单上选的档位）。
func WithThinking(ctx context.Context, level string) context.Context {
	return context.WithValue(ctx, thinkingKey{}, level)
}

// WithReasoning 标记这次调用需要推理：跟随设置页的思考档位。没标的用途一律关闭思考。
func WithReasoning(ctx context.Context) context.Context {
	return context.WithValue(ctx, reasoningKey{}, true)
}

// callLevel 决定这次调用实际请求的档位。
func callLevel(ctx context.Context, s Settings) string {
	if level, ok := ctx.Value(thinkingKey{}).(string); ok && level != "" {
		return level
	}
	if on, _ := ctx.Value(reasoningKey{}).(bool); on && s.Thinking != "" {
		return s.Thinking
	}
	return ThinkOff
}

// ---- 一次调用的思考计划 ----

// thinkPlan 是一次调用的思考参数阶梯：steps[0] 是请求的档位，被拒时依次退到关闭参数、不发参数。
type thinkPlan struct {
	level    string // 请求的档位
	provider string // 识别出的服务商（认不出为空）
	dialect  string
	steps    []thinkStep
	step     int // 当前用到第几级
	start    int // 开始时的级别（来自记忆）
	memoKey  string
	noMemo   bool // 这次退级不记住（被拒原因与参数本身无关）
	// forceReplay：服务商用 400 明确要求回传思考内容（报错里提到 reasoning_content），这次调用改为回传历史思考。
	forceReplay bool
}

type thinkStep struct {
	level  string // 这一级实际对应的档位（off / auto 或请求的档位）
	params map[string]any
}

func (r *Runtime) planThinking(ctx context.Context, s Settings) *thinkPlan {
	level := callLevel(ctx, s)
	name, dialect := detectProvider(s.BaseURL)
	p := &thinkPlan{level: level, provider: name, dialect: dialect, memoKey: s.BaseURL + "\x00" + s.Model + "\x00" + level}
	if params := thinkingParams(dialect, level); params != nil {
		p.steps = append(p.steps, thinkStep{level: level, params: params})
	}
	if thinkingOn(level) {
		// 开启被拒（例如百炼开源模型的非流式调用不许开思考）时先退到明确关闭。
		p.steps = append(p.steps, thinkStep{level: ThinkOff, params: thinkingParams(dialect, ThinkOff)})
	}
	p.steps = append(p.steps, thinkStep{level: ThinkAuto})
	r.mu.RLock()
	p.start = r.thinkMemo[p.memoKey]
	r.mu.RUnlock()
	if p.start >= len(p.steps) {
		p.start = len(p.steps) - 1
	}
	p.step = p.start
	return p
}

func (p *thinkPlan) current() thinkStep { return p.steps[p.step] }

// canStepDown 报告参数被拒后还能不能再退一级（最后一级“不发参数”退无可退）。
func (p *thinkPlan) canStepDown() bool { return p.step < len(p.steps)-1 }

// sentLevel 是这次实际发出参数对应的档位：off / low / … ；auto 表示没发思考参数。
func (p *thinkPlan) sentLevel() string { return p.current().level }

func (r *Runtime) rememberThinking(p *thinkPlan) {
	if p.step == p.start || p.noMemo {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.thinkMemo == nil {
		r.thinkMemo = map[string]int{}
	}
	r.thinkMemo[p.memoKey] = p.step
}

// applyBody 把思考参数与设置页的附加参数合并进请求体（附加参数最后合并，可覆盖思考参数，但不能覆盖关键字段）。
// 识别为 Kimi 时去掉 temperature：K2.x 的思考 / 非思考模式各自固定温度，传别的值会报错。
func applyBody(body map[string]any, p *thinkPlan, extra map[string]any) map[string]any {
	out := make(map[string]any, len(body)+len(extra)+3)
	for k, v := range body {
		out[k] = v
	}
	if p != nil {
		for k, v := range p.current().params {
			out[k] = v
		}
		if p.provider == "Kimi" {
			delete(out, "temperature")
		}
	}
	for k, v := range extra {
		if !reservedKey(k) {
			out[k] = v
		}
	}
	return out
}

func reservedKey(k string) bool { return slices.Contains(config.AIReservedBodyKeys, k) }

// ---- 会话历史里的思考内容 ----
//
// 多轮对话（副驾会话）里，之前轮次助手消息的思考内容要不要回传，各家规定不同（出处见 PR 说明）：
//   - DeepSeek：请求带 tools 时，之前所有轮次的 reasoning_content 都必须回传，缺了报 400（副驾每轮都带 tools）；
//     不带 tools 时回传了也会被忽略。
//   - Kimi：思考模型保留历史思考（Preserved Thinking），建议完整回传历史 reasoning_content。
//   - 智谱：交错思考 + 工具时必须保留思考内容；保留式思考要求原样回传。
//   - 阿里云百炼：preserve_thinking 打开时读取历史 reasoning_content，没打开时传了不报错。
//   - OpenAI：Chat Completions 不返回思考内容，无从回传；OpenRouter 用自己的 reasoning 字段，不要求回传。
//   - 认不出的地址（自部署、代理）：默认不回传；服务商用 400 点名要 reasoning_content 时补上再发一次。
// 实际发出的档位是关闭时一律不回传（思考没开，模型用不上）。

// ReasoningOwner 标识产生一段思考的服务与模型（接口主机/模型 id）。会话里存下的思考只回传给同一个服务的同一个模型：
// 换了模型或服务商后，旧模型的思考按“没有存下思考”处理。
func ReasoningOwner(s Settings) string {
	if s.Model == "" {
		return ""
	}
	return strings.ToLower(hostOf(s.BaseURL)) + "/" + s.Model
}

// replaysHistoryReasoning 报告某方言是否按规则回传历史思考内容。
func replaysHistoryReasoning(dialect string) bool {
	switch dialect {
	case dialectDeepSeek, dialectThinkingType, dialectEnableThinking:
		return true
	}
	return false
}

// replayHistory 报告这一次发出的请求要不要带上历史思考内容。
func (p *thinkPlan) replayHistory() bool {
	if p == nil || p.sentLevel() == ThinkOff {
		return false
	}
	return p.forceReplay || replaysHistoryReasoning(p.dialect)
}

// canForceReplay：按规则这次没回传历史思考、而请求里确实有会话历史助手消息时，可以补上再发一次。
func (p *thinkPlan) canForceReplay(body map[string]any) bool {
	if p == nil || p.forceReplay || p.replayHistory() || p.sentLevel() == ThinkOff {
		return false
	}
	msgs, _ := body["messages"].([]Message)
	return slices.ContainsFunc(msgs, func(m Message) bool { return m.Replayed && m.Role == "assistant" })
}

// replayHistoryReasoning 按这次请求的思考计划处理会话历史里的助手消息：要回传时保留思考内容
// （没有存下的明确发空串），不回传时去掉。不改调用方的切片。
func replayHistoryReasoning(body map[string]any, p *thinkPlan) map[string]any {
	msgs, ok := body["messages"].([]Message)
	if !ok || !slices.ContainsFunc(msgs, func(m Message) bool { return m.Replayed }) {
		return body
	}
	replay := p.replayHistory()
	out := make([]Message, len(msgs))
	for i, m := range msgs {
		if m.Replayed && m.Role == "assistant" {
			if replay {
				m.emptyReasoning = true
			} else {
				m.ReasoningContent = ""
			}
		}
		out[i] = m
	}
	cp := make(map[string]any, len(body))
	for k, v := range body {
		cp[k] = v
	}
	cp["messages"] = out
	return cp
}

// ThinkingInfo 是一次调用的思考档位与实际效果（记进“最近调用”与测试连接结果）。
type ThinkingInfo struct {
	Thinking         string `json:"thinking,omitempty"`         // 请求的档位
	ThinkingSent     string `json:"thinkingSent,omitempty"`     // 实际发出的参数对应的档位；auto 表示没发思考参数
	ThinkingParams   string `json:"thinkingParams,omitempty"`   // 实际发出的思考参数
	ThinkingFallback bool   `json:"thinkingFallback,omitempty"` // 服务商不接受请求的参数，退过级
	Provider         string `json:"provider,omitempty"`         // 按接口地址识别出的服务商；认不出为空
	Reasoning        bool   `json:"reasoning,omitempty"`        // 回复里带了思考内容
	ReasoningTokens  *int   `json:"reasoningTokens,omitempty"`  // 服务商报告的思考 token 数（没报告时为空）
}

// ThinkingLabel 是档位的中文名。
func ThinkingLabel(level string) string {
	switch level {
	case ThinkOff:
		return "关闭"
	case ThinkLow:
		return "低"
	case ThinkMedium:
		return "中"
	case ThinkHigh:
		return "高"
	case ThinkAuto:
		return "跟随服务商默认"
	}
	return level
}
