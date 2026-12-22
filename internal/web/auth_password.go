package web

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// bcrypt 只处理前 72 字节，超出时 GenerateFromPassword 直接报错；统一在入口拦截并给出明确提示。
const maxPasswordBytes = 72

const passwordTooLongMsg = "口令不能超过 72 字节（约 24 个汉字）"

// normalizePassword 与初始化保持一致：去掉首尾空白；超过 72 字节返回 400。
func normalizePassword(w http.ResponseWriter, raw string) (string, bool) {
	pw := strings.TrimSpace(raw)
	if len(pw) > maxPasswordBytes {
		writeErr(w, http.StatusBadRequest, passwordTooLongMsg)
		return "", false
	}
	return pw, true
}

// newPasswordOK 校验待设置的新口令（初始化 / 修改口令）。
func newPasswordOK(w http.ResponseWriter, raw, tooShortMsg string) (string, bool) {
	pw, ok := normalizePassword(w, raw)
	if !ok {
		return "", false
	}
	if len(pw) < 8 {
		writeErr(w, http.StatusBadRequest, tooShortMsg)
		return "", false
	}
	return pw, true
}

// reauthText 是各口令校验入口的提示语。
type reauthText struct {
	empty       string
	wrong       string
	wrongStatus int
	// signedIn：调用方已通过会话校验（二次确认）。失败单独计数，不受登录失败、全站放慢与登录排队影响。
	signedIn bool
}

var (
	loginText    = reauthText{empty: "请输入管理员口令", wrong: "口令错误", wrongStatus: http.StatusUnauthorized}
	reauthPrompt = reauthText{empty: "请重新输入管理员口令", wrong: "管理员口令错误", wrongStatus: http.StatusForbidden, signedIn: true}
)

// verifyAdminPassword 是登录、修改口令、安装插件、添加插件源、备份元数据库共用的口令校验：
// TrimSpace + 72 字节上限 → 读取哈希 → 原子地检查限制并预记一次失败 → 排队取得校验名额 → bcrypt → 成功则撤销预记。
// 校验失败时已写出响应，调用方直接 return。
func (s *Server) verifyAdminPassword(w http.ResponseWriter, r *http.Request, raw string, text reauthText) bool {
	pw, ok := normalizePassword(w, raw)
	if !ok {
		return false
	}
	if pw == "" {
		writeErr(w, http.StatusBadRequest, text.empty)
		return false
	}
	hash, err := s.passwordHash(r.Context())
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return false
	}
	if hash == "" {
		writeErr(w, http.StatusPreconditionRequired, "尚未初始化管理员口令，请先设置口令")
		return false
	}
	c := s.clientAddr(r)
	src, gate, failed := newLoginSource(c.ip, c.loopback || text.signedIn), s.loginGate, loginFailed
	shown := src.key
	if text.signedIn {
		// 按会话计数而不是按地址：外人没有会话，挡不住主人；会话被盗用时换地址也绕不过限制。
		src.key, src.network = "reauth|"+sessionKey(r), ""
		gate, failed = s.reauthGate, reauthFailed
	}
	ticket, reason, left := s.limiter.Reserve(src, s.now())
	if reason != limitNone {
		s.noteLogin(loginBlocked, shown, s.now())
		writePasswordWait(w, http.StatusTooManyRequests, reason, left, "")
		return false
	}
	if !gate.Acquire(r.Context()) {
		s.limiter.Refund(ticket)
		s.noteLogin(loginBusy, shown, s.now())
		writePasswordWait(w, http.StatusTooManyRequests, limitBusy, passwordBusyRetry, "")
		return false
	}
	matched := func() bool {
		defer gate.Release()
		return s.checkPassword([]byte(hash), []byte(pw)) == nil
	}()
	if matched {
		s.limiter.Release(ticket)
		return true
	}
	slowStarted := s.limiter.Fail(ticket, s.now())
	s.noteLogin(failed, shown, s.now())
	if slowStarted {
		s.noteLoginSlowed(r.Context(), s.now())
	}
	if reason, left := s.limiter.Check(src, s.now()); reason != limitNone {
		writePasswordWait(w, text.wrongStatus, reason, left, text.wrong+"。")
	} else {
		writeErr(w, text.wrongStatus, text.wrong)
	}
	return false
}

// sessionKey 是会话 Cookie 的哈希，用作二次确认的计数键（不在内存里留会话令牌原文）。
func sessionKey(r *http.Request) string {
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256([]byte(c.Value))
	return hex.EncodeToString(sum[:])
}

// writePasswordWait 写出“要等多久、为什么”：error 是给人看的一句话，reason 与 retryAfterSec 供页面倒计时。
func writePasswordWait(w http.ResponseWriter, code int, reason limitReason, left time.Duration, prefix string) {
	sec := max(1, int((left+time.Second-1)/time.Second))
	why := ""
	switch reason {
	case limitSource:
		why = fmt.Sprintf("当前网络地址 1 分钟内已输错 %d 次，请 %d 秒后再试", loginMaxFails, sec)
	case limitNetwork:
		why = fmt.Sprintf("当前网络所在的 IPv6 网段 1 分钟内登录失败过多，请 %d 秒后再试，或换一个网络", sec)
	case limitSlow:
		why = fmt.Sprintf("近期登录失败次数异常多，已放慢登录：输错后要隔 %d 秒才能再试，请 %d 秒后再试", int(loginSlowGap.Seconds()), sec)
	case limitBusy:
		why = fmt.Sprintf("正在处理的登录请求太多，这次没有校验口令，也不算输错，请 %d 秒后再试", sec)
	}
	w.Header().Set("Retry-After", strconv.Itoa(sec))
	writeJSON(w, code, map[string]any{"code": code, "error": prefix + why, "reason": reason, "retryAfterSec": sec})
}

// setupLoopbackBypass 判断本次初始化请求是否可免 setup token：
// 需开启 SetupAllowLoopback、未开启 -trust-proxy，且真实 RemoteAddr 为回环并且没有任何代理转发头。
func (s *Server) setupLoopbackBypass(r *http.Request) bool {
	return s.opt.SetupAllowLoopback && !s.opt.TrustProxy && s.clientAddr(r).loopback
}

// setupTokenOK 校验初始化令牌（常量时间比较）；服务端未生成令牌时一律拒绝（回环放行除外）。
func (s *Server) setupTokenOK(r *http.Request, token string) bool {
	if s.setupLoopbackBypass(r) {
		return true
	}
	want := s.opt.SetupToken
	token = strings.TrimSpace(token)
	return want != "" && token != "" && subtle.ConstantTimeCompare([]byte(token), []byte(want)) == 1
}
