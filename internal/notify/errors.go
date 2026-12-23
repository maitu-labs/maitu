package notify

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// SendError 是发送失败的原因，带上“值不值得重试”。脱敏（Kind.scrub）会丢掉错误链，所以分类在这里先定下来。
type SendError struct {
	Msg string // 给人看的一句话，不含对方返回的原文
	// Detail 是对方返回的原文或底层错误，页面上放悬停；渠道地址、密钥由 scrubbed.Send 擦掉。
	Detail string
	// Retry 为 true 表示过一会儿再发可能成功：连不上、超时、HTTP 5xx / 408 / 429、平台限流或系统繁忙。
	// 地址错、签名错、关键词不符、参数错等再发也不会成功，为 false。
	Retry bool
	// After 是对方要求的最短等待（Retry-After），没有时为 0。
	After time.Duration
}

func (e *SendError) Error() string { return e.Msg }

// Retryable 判断发送错误能不能重试；没有分类的错误按不能重试算，避免对着错误的配置反复发。
func Retryable(err error) (bool, time.Duration) {
	var se *SendError
	if errors.As(err, &se) {
		return se.Retry, se.After
	}
	var ne net.Error
	if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &ne) {
		return true, 0
	}
	return false, 0
}

// transportError 整理 http.Client 的错误：去掉其中的完整请求地址（钉钉、Telegram 的地址里就是密钥），连接类错误都可重试。
func transportError(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	e := &SendError{Msg: "连不上对方服务器", Detail: err.Error(), Retry: true}
	var ne net.Error
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &ne) && ne.Timeout():
		e.Msg = "连接对方服务器超时"
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		e.Msg = "连接被对方断开"
	}
	return e
}

// statusError 把非 2xx 响应换成人话：“对方服务器出错（HTTP 500）”，响应正文放 Detail。
func statusError(resp *http.Response, body string) error {
	code := resp.StatusCode
	e := &SendError{Detail: strings.TrimSpace(body), Retry: code >= 500 || code == http.StatusTooManyRequests || code == http.StatusRequestTimeout}
	why := knownReason(truncate(e.Detail, detailMax)) // 只看开头，免得在整页 HTML 里撞上关键字。Telegram 用 4xx 加一句说明报业务错误
	switch {
	case code >= 500:
		why = "对方服务器出错"
	case code == http.StatusTooManyRequests:
		why = "发得太频繁，对方限流了"
	case code == http.StatusRequestTimeout:
		why = "对方处理超时"
	case why != "":
	case code == http.StatusUnauthorized, code == http.StatusForbidden:
		why = "对方拒绝了，检查令牌或密钥"
	case code == http.StatusNotFound:
		why = "地址不对，检查 Webhook 或令牌"
	default:
		why = "对方不接受这条消息"
	}
	e.Msg = why + "（HTTP " + strconv.Itoa(code) + "）"
	if sec, err := strconv.Atoi(strings.TrimSpace(resp.Header.Get("Retry-After"))); err == nil && sec > 0 {
		e.After = time.Duration(sec) * time.Second
	}
	return e
}

var (
	busyText   = regexp.MustCompile(`(?i)too (fast|many|frequent)|frequency limit|freq out of limit|rate limit|system busy|系统繁忙|频率|限流`)
	systemBusy = regexp.MustCompile(`(?i)system busy|系统繁忙`)
	// reasonTexts 按对方说明里的关键字认出常见的配置错误；认不出的只说“没有接收”，原文在 Detail 里。
	reasonTexts = []struct {
		re  *regexp.Regexp
		why string
	}{
		{regexp.MustCompile(`(?i)\bsign\b|signature|签名|加签`), "签名不对，检查密钥和服务器时间"},
		{regexp.MustCompile(`(?i)key ?words?|关键词`), "消息里没有机器人要求的关键词"},
		{regexp.MustCompile(`(?i)\bip\b.*(white|not in|not allow)|白名单`), "服务器 IP 不在机器人的白名单里"},
		{regexp.MustCompile(`(?i)chat not found|chat_id`), "找不到接收的会话，检查 Chat ID"},
		{regexp.MustCompile(`(?i)webhook|access.?token|token`), "Webhook 地址无效，检查有没有填错"},
	}
)

func knownReason(text string) string {
	for _, r := range reasonTexts {
		if r.re.MatchString(text) {
			return r.why
		}
	}
	return ""
}

// PlatformError 是平台在 HTTP 200 里返回的业务错误：“飞书：Webhook 地址无效，检查有没有填错（错误 19001）”，原文放 Detail。
// 限流与系统繁忙（按错误码或文字认）可重试，其余不重试。
func PlatformError(platform string, code int, msg string, retryCodes ...int) error {
	e := &SendError{Detail: msg, Retry: busyText.MatchString(msg) || slices.Contains(retryCodes, code)}
	why := knownReason(msg)
	switch {
	case e.Retry && (code == -1 || systemBusy.MatchString(msg)):
		why = "对方系统繁忙"
	case e.Retry:
		why = "发得太频繁，对方限流了"
	case why == "":
		why = "对方没有接收这条消息"
	}
	e.Msg = fmt.Sprintf("%s：%s（错误 %d）", platform, why, code)
	return e
}

var anyURL = regexp.MustCompile(`(?i)https?:\\?/\\?/[^\s"'<>，。）]+`)

// MaskURLs 把原文里的网址整个换掉：对方可能把请求地址原样或转义后（https:\/\/…）写回来，按配置值逐字替换认不全。
func MaskURLs(s string) string { return anyURL.ReplaceAllString(s, "（网址已隐藏）") }

// signValue 认请求签名（钉钉在地址里、飞书在正文里）：每次现算，不在渠道配置里，按配置值擦不到。
var signValue = regexp.MustCompile(`(?i)(\bsign["'\\]*\s*[:=]\s*["'\\]*)[A-Za-z0-9+/=%_\\-]{16,}`)

func maskSign(s string) string { return signValue.ReplaceAllString(s, "${1}***") }
