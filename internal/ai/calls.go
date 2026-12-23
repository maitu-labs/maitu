package ai

// 模型调用的失败分类、有限次退避重试、最近调用记录与结构化失败日志（fix/ai-connection）。
//
//   - 每次模型调用失败都返回 *CallError：Error() 是一句白话（可直接给前端），Kind/Status/Upstream/Attempts/LatencyMs
//     供页面 ⓘ 展示；Upstream 只取上游 JSON 错误里的 message/code/type 摘要，截断并去掉密钥，从不带原始响应正文。
//   - 暂时性错误（连接重置等网络错误、5xx、限流 429）按退避重试，最多 maxAttempts 次；超时、鉴权、模型不存在、余额不足、
//     空回复等不重试（重试只会多计费或多等）。
//   - 每次调用（含成功）记进内存环形缓冲，设置页展示最近 10 次；失败另打一行 key=value 日志，不含密钥与请求内容。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// 失败类型（前端按此给出白话标题）。
const (
	KindNetwork     = "network"     // 网络连不上
	KindTimeout     = "timeout"     // 超时
	KindAuth        = "auth"        // 密钥无效
	KindModel       = "model"       // 模型 id 不存在
	KindAddress     = "address"     // 接口地址不对（404）
	KindRateLimit   = "rate_limit"  // 服务商限流
	KindBalance     = "balance"     // 余额不足
	KindQuota       = "quota"       // 本地每日配额用完
	KindBadRequest  = "bad_request" // 服务商拒绝请求（其他 4xx）
	KindServer      = "server"      // 服务商内部错误（5xx）
	KindFormat      = "format"      // 响应格式不对
	KindEmpty       = "empty"       // 空回复
	KindTruncated   = "truncated"   // 输出被长度上限截断
	KindInterrupted = "interrupted" // 响应中途断开
	KindCanceled    = "canceled"    // 调用方取消
	KindConfig      = "config"      // 未配置
	KindOther       = "other"
)

const (
	maxAttempts      = 3
	maxRetryAfter    = 8 * time.Second
	upstreamMaxRunes = 160
	callLogSize      = 20
	// reasoningAllowance 是推理模型的思考预算：max_tokens 会把思考过程也算进去，
	// 发现模型在思考并把上限用光时，下一次（含本次的一次补发）按「原上限 + 思考预算」请求。
	reasoningAllowance = 2048
)

// defaultBackoff 是第 n 次重试前的等待（n 从 1 起）；Retry-After 更长时以它为准（封顶 maxRetryAfter）。
var defaultBackoff = []time.Duration{500 * time.Millisecond, 1500 * time.Millisecond}

// CallError 是一次模型调用的失败。Error() 只返回白话一句，不含地址、密钥或上游正文。
type CallError struct {
	Kind      string
	Message   string
	Status    int    // 上游 HTTP 状态码；没拿到响应时为 0
	Upstream  string // 上游错误摘要（已截断、去密钥）或网络错误摘要
	Attempts  int    // 实际发出的请求次数（含重试）
	LatencyMs int64
	Finish    string // finish_reason（拿到响应时）
	Reasoning bool   // 响应里带了思考内容（reasoning_content）
	cause     error  // 供 errors.Is：errTimeout、ErrDailyLimit、context.Canceled 等
}

func (e *CallError) Error() string { return e.Message }
func (e *CallError) Unwrap() error { return e.cause }

// AsCallError 取出调用失败详情；不是模型调用错误时返回 nil。
func AsCallError(err error) *CallError {
	var ce *CallError
	if errors.As(err, &ce) {
		return ce
	}
	return nil
}

func newCallError(kind, msg string, status int, cause error) *CallError {
	return &CallError{Kind: kind, Message: msg, Status: status, cause: cause}
}

// upstreamError 是 OpenAI 兼容服务常见的错误体：{"error":{"message","code","type"}}、{"error":"..."} 或 {"message":"..."}。
type upstreamError struct {
	Message string
	Code    string
	Type    string
}

func (u upstreamError) text() string {
	return strings.ToLower(u.Message + " " + u.Code + " " + u.Type)
}

// summary 拼出给页面 ⓘ 看的摘要（截断、去密钥由调用方负责）。
func (u upstreamError) summary() string {
	parts := make([]string, 0, 2)
	if u.Code != "" {
		parts = append(parts, u.Code)
	} else if u.Type != "" {
		parts = append(parts, u.Type)
	}
	if u.Message != "" {
		parts = append(parts, u.Message)
	}
	return strings.Join(parts, "：")
}

// parseUpstreamError 只解析 JSON 错误体里的固定字段；不是 JSON 时返回空（HTML 等原始正文一律不外露）。
func parseUpstreamError(raw []byte) upstreamError {
	var probe map[string]json.RawMessage
	if json.Unmarshal(raw, &probe) != nil {
		return upstreamError{}
	}
	str := func(m json.RawMessage) string {
		var s string
		if json.Unmarshal(m, &s) == nil {
			return s
		}
		var n json.Number
		if json.Unmarshal(m, &n) == nil {
			return n.String()
		}
		return ""
	}
	if e, ok := probe["error"]; ok {
		var obj map[string]json.RawMessage
		if json.Unmarshal(e, &obj) == nil {
			return upstreamError{Message: str(obj["message"]), Code: str(obj["code"]), Type: str(obj["type"])}
		}
		return upstreamError{Message: str(e)}
	}
	return upstreamError{Message: str(probe["message"]), Code: str(probe["code"])}
}

func containsAny(text string, words ...string) bool {
	for _, w := range words {
		if strings.Contains(text, w) {
			return true
		}
	}
	return false
}

func mentionsBalance(text string) bool {
	return containsAny(text, "insufficient_quota", "insufficient balance", "insufficient_balance", "balance", "billing", "credit", "arrear", "余额", "欠费", "额度不足")
}

func mentionsMissingModel(text string) bool {
	return strings.Contains(text, "model") && containsAny(text, "not exist", "does not exist", "not found", "not_found", "invalid model", "unknown model", "no such model", "unsupported model", "model_not_found") ||
		containsAny(text, "模型不存在", "模型不可用")
}

// classifyStatus 把非 200 响应归类成白话一句。
func classifyStatus(code int, up upstreamError) *CallError {
	text := up.text()
	switch {
	case code == http.StatusPaymentRequired || (code == http.StatusTooManyRequests || code == http.StatusForbidden) && mentionsBalance(text):
		return newCallError(KindBalance, fmt.Sprintf("服务商账户余额或额度不足（HTTP %d），请到服务商充值或换密钥", code), code, nil)
	case code == http.StatusUnauthorized || code == http.StatusForbidden:
		return newCallError(KindAuth, fmt.Sprintf("密钥无效或没有权限（HTTP %d），请检查 API Key", code), code, nil)
	case code == http.StatusTooManyRequests:
		return newCallError(KindRateLimit, fmt.Sprintf("被服务商限流（HTTP %d），请稍后再试", code), code, nil)
	case mentionsMissingModel(text) && code >= 400 && code < 500:
		return newCallError(KindModel, fmt.Sprintf("模型 id 不存在或没有权限使用（HTTP %d），请核对模型 id", code), code, nil)
	case code == http.StatusNotFound:
		return newCallError(KindAddress, fmt.Sprintf("接口地址不对（HTTP %d），请核对接口地址（很多服务以 /v1 结尾）与模型 id", code), code, nil)
	case code == http.StatusRequestTimeout || code == http.StatusGatewayTimeout:
		return newCallError(KindServer, fmt.Sprintf("模型服务处理超时（HTTP %d），请稍后再试", code), code, nil)
	case code >= 500:
		return newCallError(KindServer, fmt.Sprintf("模型服务暂时出错（HTTP %d），请稍后再试", code), code, nil)
	case code >= 400:
		return newCallError(KindBadRequest, fmt.Sprintf("服务商拒绝了这次请求（HTTP %d），详情见上游错误", code), code, nil)
	default:
		return newCallError(KindOther, fmt.Sprintf("模型服务返回 HTTP %d", code), code, nil)
	}
}

// retryableStatus：限流（非余额不足）与 5xx 是暂时性的。
func retryableStatus(code int, ce *CallError) bool {
	if ce.Kind == KindBalance {
		return false
	}
	switch code {
	case http.StatusTooManyRequests, http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout, 529:
		return true
	}
	return false
}

// retryAfter 解析 Retry-After（秒数或 HTTP 日期）。
func retryAfter(h http.Header, now time.Time) time.Duration {
	v := strings.TrimSpace(h.Get("Retry-After"))
	if v == "" {
		return 0
	}
	if n, err := strconv.Atoi(v); err == nil && n > 0 {
		return time.Duration(n) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil && t.After(now) {
		return t.Sub(now)
	}
	return 0
}

// networkSummary 取网络错误最内层的原因（不带请求地址与路径），例如 "connection reset by peer"。
func networkSummary(err error) string {
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return "域名解析失败：" + dnsErr.Err
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) && opErr.Err != nil {
		// 内层常是 os.SyscallError（"read: connection reset by peer"），已带操作名，不再重复。
		msg := opErr.Err.Error()
		if !strings.HasPrefix(msg, opErr.Op) {
			msg = opErr.Op + "：" + msg
		}
		return msg
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) && urlErr.Err != nil {
		return urlErr.Err.Error()
	}
	return err.Error()
}

// clipUpstream 截断并去掉密钥与模型地址。
func clipUpstream(text string, s Settings) string {
	text = strings.Join(strings.Fields(text), " ")
	if s.APIKey != "" {
		text = strings.ReplaceAll(text, s.APIKey, "***")
	}
	if s.BaseURL != "" {
		text = strings.ReplaceAll(text, s.BaseURL, "<接口地址>")
	}
	return clipRunes(text, upstreamMaxRunes)
}

// ---- 用途（谁发起的这次调用） ----

type purposeKey struct{}

// WithPurpose 给这次调用标上用途（设置页「最近调用」与失败日志里显示），例如「测试连接」「AI 副驾」。
func WithPurpose(ctx context.Context, purpose string) context.Context {
	return context.WithValue(ctx, purposeKey{}, purpose)
}

func purposeOf(ctx context.Context) string {
	if p, ok := ctx.Value(purposeKey{}).(string); ok && p != "" {
		return p
	}
	return "其他"
}

// ---- 最近调用记录 ----

// CallRecord 是一次模型调用的摘要（不含请求与回答内容、地址与密钥）。
type CallRecord struct {
	At        time.Time `json:"at"`
	Purpose   string    `json:"purpose"`
	Model     string    `json:"model,omitempty"`
	OK        bool      `json:"ok"`
	Kind      string    `json:"kind,omitempty"`
	Message   string    `json:"message,omitempty"`
	Status    int       `json:"status,omitempty"`
	Upstream  string    `json:"upstream,omitempty"`
	Attempts  int       `json:"attempts"`
	LatencyMs int64     `json:"latencyMs"`
	Note      string    `json:"note,omitempty"`
	ThinkingInfo
}

type callLog struct {
	mu    sync.Mutex
	items []CallRecord
}

func (l *callLog) add(rec CallRecord) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.items = append(l.items, rec)
	if over := len(l.items) - callLogSize; over > 0 {
		l.items = append([]CallRecord(nil), l.items[over:]...)
	}
}

// RecentCalls 返回最近 n 次模型调用（新的在前）。进程内存记录，重启后清空。
func (r *Runtime) RecentCalls(n int) []CallRecord {
	r = r.self()
	r.calls.mu.Lock()
	defer r.calls.mu.Unlock()
	out := make([]CallRecord, 0, min(n, len(r.calls.items)))
	for i := len(r.calls.items) - 1; i >= 0 && len(out) < n; i-- {
		out = append(out, r.calls.items[i])
	}
	return out
}

func hostOf(base string) string {
	if u, err := url.Parse(base); err == nil {
		return u.Host
	}
	return ""
}

// callStats 汇总一次逻辑调用（含重试与思考预算补发）的过程。
type callStats struct {
	began     time.Time
	attempts  int
	status    int
	finish    string
	reasoning bool
	note      string
	// 思考档位（fix/ai-thinking）
	plan            *thinkPlan
	thinkStepped    bool // 思考参数被拒，退过级
	reasoningTokens *int // 服务商报告的思考 token 数
}

// thinkingInfo 汇总这次调用的思考档位与实际效果。
func (st *callStats) thinkingInfo() ThinkingInfo {
	if st.plan == nil {
		return ThinkingInfo{}
	}
	cur := st.plan.current()
	info := ThinkingInfo{Thinking: st.plan.level, ThinkingSent: cur.level, ThinkingParams: describeParams(cur.params), Provider: st.plan.provider,
		Reasoning: st.reasoning, ReasoningTokens: st.reasoningTokens}
	if st.thinkStepped || st.plan.start > 0 {
		info.ThinkingFallback = true
	}
	return info
}

// finish 收尾一次逻辑调用：统一成 *CallError、记入最近调用、失败打日志。返回值可直接作为调用方的错误。
func (r *Runtime) finish(ctx context.Context, s Settings, st *callStats, err error) error {
	latency := time.Since(st.began).Milliseconds()
	rec := CallRecord{At: st.began, Purpose: purposeOf(ctx), Model: s.Model, Attempts: st.attempts, LatencyMs: latency, Note: st.note, ThinkingInfo: st.thinkingInfo()}
	if err == nil {
		rec.OK, rec.Status = true, st.status
		r.calls.add(rec)
		return nil
	}
	ce := AsCallError(err)
	if ce == nil {
		ce = wrapPlain(err)
	}
	ce.Attempts, ce.LatencyMs = st.attempts, latency
	if ce.Status == 0 {
		ce.Status = st.status
	}
	if ce.Finish == "" {
		ce.Finish = st.finish
	}
	ce.Reasoning = ce.Reasoning || st.reasoning
	ce.Upstream = clipUpstream(ce.Upstream, s)
	rec.Kind, rec.Message, rec.Status, rec.Upstream = ce.Kind, ce.Message, ce.Status, ce.Upstream
	r.calls.add(rec)
	if ce.Kind != KindCanceled {
		log.Printf("ai call failed purpose=%q kind=%s status=%d attempts=%d latency_ms=%d finish=%q reasoning=%t thinking=%q thinking_sent=%q host=%q model=%q upstream=%q",
			rec.Purpose, ce.Kind, ce.Status, ce.Attempts, latency, ce.Finish, ce.Reasoning, rec.Thinking, rec.ThinkingSent, hostOf(s.BaseURL), s.Model, ce.Upstream)
	}
	return ce
}

// wrapPlain 把非 CallError（未配置、配额、取消等）归类。
func wrapPlain(err error) *CallError {
	switch {
	case errors.Is(err, ErrDailyLimit):
		return newCallError(KindQuota, err.Error(), 0, err)
	case errors.Is(err, ErrNotConfigured):
		return newCallError(KindConfig, err.Error(), 0, err)
	case errors.Is(err, context.Canceled):
		return newCallError(KindCanceled, "调用已取消", 0, err)
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, errTimeout):
		return newCallError(KindTimeout, "模型服务响应超时", 0, err)
	default:
		return newCallError(KindOther, err.Error(), 0, err)
	}
}

// sleepCtx 等待 d；ctx 先结束时返回 false。
func sleepCtx(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// ---- 推理模型的思考预算 ----

// prefillsThink 报告这个模型是否出现过孤立的 </think>（对话模板预填了 <think>，正文从思考开始）。进程内记忆。
func (r *Runtime) prefillsThink(s Settings) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.prefill[s.BaseURL+"\x00"+s.Model]
}

func (r *Runtime) markPrefill(s Settings) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.prefill == nil {
		r.prefill = map[string]bool{}
	}
	r.prefill[s.BaseURL+"\x00"+s.Model] = true
}

func (r *Runtime) unmarkPrefill(s Settings) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.prefill, s.BaseURL+"\x00"+s.Model)
}

func (r *Runtime) reasoningModel(s Settings) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.thinkers[s.BaseURL+"\x00"+s.Model]
}

func (r *Runtime) markReasoning(s Settings) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.thinkers == nil {
		r.thinkers = map[string]bool{}
	}
	r.thinkers[s.BaseURL+"\x00"+s.Model] = true
}

// kindTitle 是失败类型的白话短名（与前端 web/src/settings/aiSettings.ts 的 AI_FAIL_TITLE 对应）。
var kindTitle = map[string]string{
	KindNetwork: "网络连不上", KindTimeout: "超时", KindAuth: "密钥无效", KindModel: "模型 id 不存在", KindAddress: "接口地址不对",
	KindRateLimit: "被服务商限流", KindBalance: "余额不足", KindQuota: "本地配额用完", KindBadRequest: "服务商拒绝请求",
	KindServer: "服务商出错", KindFormat: "响应格式不对", KindEmpty: "空回复", KindTruncated: "回复被截断",
	KindInterrupted: "响应中途断开", KindCanceled: "已取消", KindConfig: "未配置", KindOther: "调用失败",
}

// FailureBrief 把模型调用失败压成一个短原因，例如“密钥无效，HTTP 401”“服务商出错，HTTP 503，已重试 2 次”，
// 供规则兜底的说明文字使用（明细在设置页“最近 10 次调用”）。不是模型调用错误时返回空串。
func FailureBrief(err error) string {
	ce := AsCallError(err)
	if ce == nil {
		return ""
	}
	brief := kindTitle[ce.Kind]
	if brief == "" {
		brief = kindTitle[KindOther]
	}
	if ce.Status != 0 && ce.Status != http.StatusOK {
		brief += fmt.Sprintf("，HTTP %d", ce.Status)
	}
	if ce.Attempts > 1 {
		brief += fmt.Sprintf("，已重试 %d 次", ce.Attempts-1)
	}
	return brief
}
