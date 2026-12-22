package web

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"market-thermometer/internal/ai/tools"
	"market-thermometer/internal/mcpserver"
	"market-thermometer/internal/store"
)

// WP-13 远程只读 MCP：POST /api/mcp（Streamable HTTP 的最小实现：单个 JSON-RPC 请求对应单个 JSON 响应）。
//
//   - 只认 Authorization: Bearer <token>，忽略会话 Cookie；令牌只存 SHA-256 哈希，每次请求查库（吊销立即生效）。
//   - 带跨站 Origin / Sec-Fetch-Site: cross-site 的请求返回 403；不输出任何 CORS 头；不支持 batch；GET（SSE）返回 405。
//   - 每个令牌最多 mcpMaxConcurrent 个并发请求、每分钟 mcpCallsPerMinute 次 tools/call，超出返回 429。
//   - 两个回测试算工具另有全局信号量（大小 1），排队超时返回 isError 结果。
//   - 每次 tools/call 写审计日志（action=mcp.call），只记录令牌、工具名、结果与耗时，不记录任何参数。
const (
	mcpTokenPrefix     = "mt_"
	mcpMaxConcurrent   = 2
	mcpCallsPerMinute  = 30
	mcpRateWindow      = time.Minute
	mcpTouchInterval   = time.Minute
	mcpMaxActiveTokens = 20
	mcpMaxNameRunes    = 40
	mcpDefaultDays     = 90
	mcpMaxDays         = 3650
	mcpServerName      = "maitu"
	mcpServerVersion   = "remote"
)

// mcpHeavyWait 是重型工具排队等待全局信号量的上限（变量便于测试缩短）。
var mcpHeavyWait = 60 * time.Second

// mcpHeavyTools 是共享全局信号量（大小 1）的重型回测工具。
var mcpHeavyTools = map[string]bool{"run_custom_backtest_preview": true, "run_multifactor_preview": true}

// mcpRemote 是 /api/mcp 的运行时状态（零值可用，首次请求时初始化）。
type mcpRemote struct {
	once    sync.Once
	handler *mcpserver.Handler
	heavy   chan struct{}

	mu     sync.Mutex
	tokens map[int64]*mcpTokenState
}

type mcpTokenState struct {
	inflight int
	calls    []time.Time // 最近一个窗口内的 tools/call 时间
	touched  time.Time   // 上次写 last_used_at 的时间
}

func (s *Server) mcpInit() *mcpRemote {
	m := &s.mcp
	m.once.Do(func() {
		m.handler = mcpserver.NewHandler(s.AIToolRegistry(), mcpServerName, mcpServerVersion)
		m.heavy = make(chan struct{}, 1)
		m.tokens = map[int64]*mcpTokenState{}
	})
	return m
}

// acquire 占用一个并发名额；toolCall 时同时检查每分钟调用数。失败返回建议的重试秒数。
func (m *mcpRemote) acquire(id int64, toolCall bool, now time.Time) (ok bool, retryAfter int, reason string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.tokens[id]
	if st == nil {
		st = &mcpTokenState{}
		m.tokens[id] = st
	}
	if st.inflight >= mcpMaxConcurrent {
		return false, 1, "并发请求过多（每个令牌最多 " + strconv.Itoa(mcpMaxConcurrent) + " 个）"
	}
	if toolCall {
		cutoff := now.Add(-mcpRateWindow)
		st.calls = slices.DeleteFunc(st.calls, func(t time.Time) bool { return !t.After(cutoff) })
		if len(st.calls) >= mcpCallsPerMinute {
			wait := st.calls[0].Add(mcpRateWindow).Sub(now)
			return false, int(wait.Seconds()) + 1, "调用过于频繁（每个令牌每分钟最多 " + strconv.Itoa(mcpCallsPerMinute) + " 次工具调用）"
		}
		st.calls = append(st.calls, now)
	}
	st.inflight++
	return true, 0, ""
}

func (m *mcpRemote) release(id int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if st := m.tokens[id]; st != nil && st.inflight > 0 {
		st.inflight--
	}
}

// shouldTouch 节流 last_used_at 写入：每个令牌每 mcpTouchInterval 最多写一次。
func (m *mcpRemote) shouldTouch(id int64, now time.Time) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.tokens[id]
	if st == nil || now.Sub(st.touched) < mcpTouchInterval {
		return false
	}
	st.touched = now
	return true
}

func (s *Server) registerMCPRoutes(api *http.ServeMux) {
	api.HandleFunc("POST /api/mcp", s.mcpEndpoint)
	api.HandleFunc("GET /api/mcp", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Allow", http.MethodPost)
		writeErr(w, http.StatusMethodNotAllowed, "本服务只支持 POST 单次 JSON-RPC 请求，不提供 SSE 流")
	})
	api.HandleFunc("GET /api/mcp/tokens", s.auth(s.mcpTokenList))
	api.HandleFunc("POST /api/mcp/tokens", s.auth(s.mcpTokenIssue))
	api.HandleFunc("DELETE /api/mcp/tokens/{id}", s.auth(s.mcpTokenRevoke))
}

// crossSite 判断请求是否来自其他站点的浏览器页面。
func crossSite(r *http.Request) bool {
	return !sameOrigin(r) || strings.EqualFold(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")), "cross-site")
}

// bearerToken 只从 Authorization 头读取令牌；不读 Cookie、不读 URL 参数。
func bearerToken(r *http.Request) string {
	scheme, token, ok := strings.Cut(strings.TrimSpace(r.Header.Get("Authorization")), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return ""
	}
	return strings.TrimSpace(token)
}

func mcpUnauthorized(w http.ResponseWriter, msg string) {
	w.Header().Set("WWW-Authenticate", `Bearer realm="mt-mcp"`)
	writeErr(w, http.StatusUnauthorized, msg)
}

// mcpAuthenticate 校验 Bearer 令牌：不存在、已吊销、已过期返回 401，缺少 mcp:read 作用域返回 403。
func (s *Server) mcpAuthenticate(w http.ResponseWriter, r *http.Request) (store.APIToken, bool) {
	raw := bearerToken(r)
	if raw == "" {
		mcpUnauthorized(w, "缺少 Authorization: Bearer 令牌")
		return store.APIToken{}, false
	}
	tok, err := s.store.LookupAPIToken(r.Context(), raw)
	if errors.Is(err, store.ErrAPITokenNotFound) {
		mcpUnauthorized(w, "令牌无效")
		return store.APIToken{}, false
	}
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return store.APIToken{}, false
	}
	if tok.Revoked || tok.Expired(s.now()) {
		mcpUnauthorized(w, "令牌已吊销或已过期")
		return store.APIToken{}, false
	}
	if !tok.HasScope(store.ScopeMCPRead) {
		writeErr(w, http.StatusForbidden, "令牌没有 "+store.ScopeMCPRead+" 作用域")
		return store.APIToken{}, false
	}
	return tok, true
}

func writeRPC(w http.ResponseWriter, code int, resp *mcpserver.Response) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(resp); err != nil {
		log.Printf("mcp: encode: %v", err)
	}
}

// mcpEndpoint POST /api/mcp。
func (s *Server) mcpEndpoint(w http.ResponseWriter, r *http.Request) {
	if crossSite(r) {
		writeErr(w, http.StatusForbidden, "origin mismatch")
		return
	}
	tok, ok := s.mcpAuthenticate(w, r)
	if !ok {
		return
	}
	if v := strings.TrimSpace(r.Header.Get("MCP-Protocol-Version")); v != "" && !slices.Contains(mcpserver.SupportedProtocolVersions, v) {
		writeRPC(w, http.StatusBadRequest, mcpserver.ErrorResponse(nil, mcpserver.CodeInvalidRequest, "Unsupported MCP-Protocol-Version: "+v))
		return
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeRPC(w, http.StatusRequestEntityTooLarge, mcpserver.ErrorResponse(nil, mcpserver.CodeInvalidRequest, "请求体过大或读取失败"))
		return
	}
	req, errResp, valid := mcpserver.Parse(body)
	if !valid {
		if errResp == nil {
			errResp = mcpserver.ErrorResponse(nil, mcpserver.CodeInvalidRequest, "Invalid Request")
		}
		writeRPC(w, http.StatusBadRequest, errResp)
		return
	}
	if req.IsNotification() {
		w.WriteHeader(http.StatusAccepted) // 无状态：notifications/initialized、cancelled 等直接确认
		return
	}
	m := s.mcpInit()
	now := s.now()
	toolCall := req.Method == "tools/call"
	allowed, retry, reason := m.acquire(tok.ID, toolCall, now)
	if !allowed {
		w.Header().Set("Retry-After", strconv.Itoa(retry))
		writeErr(w, http.StatusTooManyRequests, reason)
		return
	}
	defer m.release(tok.ID)
	if m.shouldTouch(tok.ID, now) {
		if err := s.store.TouchAPIToken(r.Context(), tok.ID, now); err != nil {
			log.Printf("mcp: 更新令牌使用时间失败：%v", err)
		}
	}
	if !toolCall {
		if resp := m.handler.Handle(r.Context(), req); resp != nil {
			writeRPC(w, http.StatusOK, resp)
		}
		return
	}

	tool := req.ToolName()
	auditTarget := "(unknown)" // 只记录已注册的工具名，避免把客户端任意字符串写进审计
	if slices.ContainsFunc(s.AIToolRegistry().Infos(), func(i tools.Info) bool { return i.Name == tool }) {
		auditTarget = tool
	}
	started := time.Now()
	var resp *mcpserver.Response
	if mcpHeavyTools[tool] {
		resp = s.mcpCallHeavy(r, req, m)
	} else {
		resp = m.handler.Handle(r.Context(), req)
	}
	outcome := "ok"
	switch {
	case resp == nil:
		outcome = "cancelled"
	case resp.Error != nil:
		outcome = "rpc_error"
	case mcpIsError(resp):
		outcome = "tool_error"
	}
	// 审计写失败不影响主流程；客户端断开后仍要落库，故去掉取消。
	_ = s.store.AddAudit(context.WithoutCancel(r.Context()), "mcp", "mcp.call", auditTarget, map[string]any{
		"tokenId":    tok.ID,
		"tokenName":  tok.Name,
		"outcome":    outcome,
		"durationMs": time.Since(started).Milliseconds(),
	}, s.now())
	if resp != nil {
		writeRPC(w, http.StatusOK, resp)
	}
}

// mcpCallHeavy 在全局信号量（大小 1）内执行回测试算工具；排队超过 mcpHeavyWait 返回 isError 结果。
func (s *Server) mcpCallHeavy(r *http.Request, req mcpserver.Request, m *mcpRemote) *mcpserver.Response {
	timer := time.NewTimer(mcpHeavyWait)
	defer timer.Stop()
	select {
	case m.heavy <- struct{}{}:
		defer func() { <-m.heavy }()
		return m.handler.Handle(r.Context(), req)
	case <-r.Context().Done():
		return nil
	case <-timer.C:
		return &mcpserver.Response{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{
			"content": []map[string]any{{"type": "text", "text": "另一个回测试算正在进行，请稍后重试"}},
			"isError": true,
		}}
	}
}

func mcpIsError(resp *mcpserver.Response) bool {
	m, ok := resp.Result.(map[string]any)
	if !ok {
		return false
	}
	v, _ := m["isError"].(bool)
	return v
}

// mcpTokenList GET /api/mcp/tokens：令牌列表（不含明文与哈希）。
func (s *Server) mcpTokenList(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.ListAPITokens(r.Context())
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tokens": list, "endpoint": "/api/mcp"})
}

// mcpTokenIssue POST /api/mcp/tokens：再次输入管理员口令后签发令牌，明文只在本次响应中返回。
func (s *Server) mcpTokenIssue(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name        string `json:"name"`
		ExpiresDays *int   `json:"expiresDays"`
		Password    string `json:"password"`
	}
	if !decodeJSON(w, r, &req, 0) {
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || utf8.RuneCountInString(name) > mcpMaxNameRunes {
		writeErr(w, http.StatusBadRequest, "名称不能为空且不超过 "+strconv.Itoa(mcpMaxNameRunes)+" 个字符")
		return
	}
	days := mcpDefaultDays
	if req.ExpiresDays != nil {
		days = *req.ExpiresDays
	}
	if days < 0 || days > mcpMaxDays {
		writeErr(w, http.StatusBadRequest, "有效期须在 0（永不过期）到 "+strconv.Itoa(mcpMaxDays)+" 天之间")
		return
	}
	s.authMu.RLock()
	defer s.authMu.RUnlock()
	if !s.verifyAdminPassword(w, r, req.Password, reauthPrompt) {
		return
	}
	now := s.now()
	active, err := s.store.CountActiveAPITokens(r.Context(), now)
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	if active >= mcpMaxActiveTokens {
		writeErr(w, http.StatusConflict, "有效令牌已达上限 "+strconv.Itoa(mcpMaxActiveTokens)+" 个，请先吊销不用的令牌")
		return
	}
	var expires time.Time
	if days > 0 {
		expires = now.Add(time.Duration(days) * 24 * time.Hour)
	}
	plain := mcpTokenPrefix + newToken()
	tok, err := s.store.CreateAPIToken(r.Context(), name, plain, store.ScopeMCPRead, now, expires)
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	s.audit(r.Context(), "mcp.token.issue", name, map[string]any{"id": tok.ID, "scope": tok.Scope, "expiresAt": tok.ExpiresAt})
	writeJSON(w, http.StatusOK, map[string]any{"token": plain, "info": tok})
}

// mcpTokenRevoke DELETE /api/mcp/tokens/{id}：吊销令牌（立即生效）。
func (s *Server) mcpTokenRevoke(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, http.StatusBadRequest, "bad id")
		return
	}
	tok, err := s.store.RevokeAPIToken(r.Context(), id)
	if errors.Is(err, store.ErrAPITokenNotFound) {
		writeErr(w, http.StatusNotFound, "令牌不存在")
		return
	}
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	s.audit(r.Context(), "mcp.token.revoke", tok.Name, map[string]any{"id": tok.ID})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "info": tok})
}
