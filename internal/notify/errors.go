package notify

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// SendError 是发送失败的原因，带上“值不值得重试”。脱敏（Kind.scrub）会丢掉错误链，所以分类在这里先定下来。
type SendError struct {
	Msg string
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
	msg := "请求失败：" + err.Error()
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		msg = "请求超时"
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		msg = "连接被对方断开"
	}
	return &SendError{Msg: msg, Retry: true}
}

func statusError(resp *http.Response, body string) error {
	code := resp.StatusCode
	e := &SendError{Msg: "HTTP " + strconv.Itoa(code), Retry: code >= 500 || code == http.StatusTooManyRequests || code == http.StatusRequestTimeout}
	if body = strings.TrimSpace(body); body != "" {
		e.Msg += "：" + body
	}
	if sec, err := strconv.Atoi(strings.TrimSpace(resp.Header.Get("Retry-After"))); err == nil && sec > 0 {
		e.After = time.Duration(sec) * time.Second
	}
	return e
}

var busyText = regexp.MustCompile(`(?i)too (fast|many|frequent)|frequency limit|freq out of limit|rate limit|system busy|系统繁忙|频率|限流`)

// PlatformError 是平台在 HTTP 200 里返回的业务错误；限流与系统繁忙（按错误码或文字认）可重试，其余不重试。
func PlatformError(platform string, code int, msg string, retryCodes ...int) error {
	e := &SendError{Msg: platform + "返回错误 " + strconv.Itoa(code) + "：" + msg, Retry: busyText.MatchString(msg)}
	for _, c := range retryCodes {
		if c == code {
			e.Retry = true
		}
	}
	return e
}
