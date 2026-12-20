package ai

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"
)

// Completion 是一次带用量的补全结果（v4 P2：AI 解读按 kind 记 token 与估算费用）。
type Completion struct {
	Text      string
	Model     string
	TokensIn  int
	TokensOut int
	// Estimated：服务商没有返回 usage，token 数按字数估算。
	Estimated bool
}

// CompleteUsage 以 system / user 两条消息调用投研模型，返回去掉代码围栏的文本与 token 用量。
// maxTokens ≤0 时不限制输出长度（推理模型会在需要时自动加上思考预算）。错误为 *CallError，Error() 不含地址、密钥或上游响应正文。
func (r *Runtime) CompleteUsage(ctx context.Context, system, user string, maxTokens int) (Completion, error) {
	r = r.self()
	s, _ := r.Resolve()
	if s.Source == SourceNone {
		return Completion{}, ErrNotConfigured
	}
	st := &callStats{began: time.Now()}
	out, err := r.complete(ctx, s, []Message{{Role: "system", Content: system}, {Role: "user", Content: user}}, maxTokens, st)
	if err = r.finish(ctx, s, st, err); err != nil {
		return Completion{}, err
	}
	text := out.Choices[0].Message.Content
	res := Completion{Text: StripCodeFence(strings.TrimSpace(text)), Model: s.Model}
	if out.Usage != nil && (out.Usage.PromptTokens > 0 || out.Usage.CompletionTokens > 0) {
		res.TokensIn, res.TokensOut = out.Usage.PromptTokens, out.Usage.CompletionTokens
	} else {
		res.TokensIn, res.TokensOut, res.Estimated = EstimateTokens(system)+EstimateTokens(user), EstimateTokens(text), true
	}
	return res, nil
}

// EstimateTokens 粗估文本的 token 数（中文约每字 1 个、英文约每 4 字符 1 个，取偏保守的折中）。
func EstimateTokens(text string) int {
	if text == "" {
		return 0
	}
	ascii := 0
	for i := 0; i < len(text); i++ {
		if text[i] < utf8.RuneSelf {
			ascii++
		}
	}
	other := utf8.RuneCountInString(text) - ascii
	return max(1, other+(ascii+3)/4)
}
