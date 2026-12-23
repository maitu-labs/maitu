package notify

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPostJSONClassifiesErrors(t *testing.T) {
	for _, tc := range []struct {
		status int
		header string
		retry  bool
		after  time.Duration
	}{
		{500, "", true, 0}, {503, "7", true, 7 * time.Second}, {429, "30", true, 30 * time.Second}, {408, "", true, 0},
		{400, "", false, 0}, {401, "", false, 0}, {404, "", false, 0},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if tc.header != "" {
				w.Header().Set("Retry-After", tc.header)
			}
			w.WriteHeader(tc.status)
		}))
		err := PostJSON(context.Background(), srv.Client(), srv.URL, map[string]string{}, nil)
		srv.Close()
		if retry, after := Retryable(err); err == nil || retry != tc.retry || after != tc.after {
			t.Errorf("%d: err=%v retry=%v after=%v", tc.status, err, retry, after)
		}
	}
	// 连不上、超时可重试，错误里不带完整地址
	release := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	defer slow.Close()
	defer close(release)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	for name, err := range map[string]error{
		"timeout": PostJSON(ctx, slow.Client(), slow.URL+"/bot123:TOKEN/send?sign=abc", nil, nil),
		"refused": PostJSON(context.Background(), http.DefaultClient, "http://127.0.0.1:1/bot123:TOKEN/send?sign=abc", nil, nil),
	} {
		if retry, _ := Retryable(err); err == nil || !retry || strings.Contains(err.Error(), "TOKEN") || strings.Contains(err.Error(), "sign=") {
			t.Errorf("%s: %v retry=%v", name, err, retry)
		}
	}
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("<html>")) }))
	defer bad.Close()
	var out struct{}
	if err := PostJSON(context.Background(), bad.Client(), bad.URL, nil, &out); err == nil {
		t.Error("html accepted")
	} else if retry, _ := Retryable(err); retry { // 对方已回 200，可能已经收下，不重发
		t.Errorf("ambiguous 200 should not retry: %v", err)
	}
}

func TestPlatformErrorAndScrubKeepClass(t *testing.T) {
	cfg := map[string]string{"webhook": "https://x.com/send?access_token=abcdef123456", "secret": "SECxyz"}
	for _, tc := range []struct {
		err   error
		retry bool
	}{
		{PlatformError("飞书", 11232, "frequency limited", 11232), true},
		{PlatformError("飞书", 19001, "token abcdef123456 invalid", 11232), false},
		{PlatformError("钉钉", 310000, "sign not match", -1, 130101), false},
		{PlatformError("企业微信", -1, "x", -1, 45009), true},
		{PlatformError("某平台", 777, "send too fast"), true},
	} {
		err := scrubbed{failing{tc.err}, testKind, cfg}.Send(context.Background(), Message{})
		if retry, _ := Retryable(err); retry != tc.retry {
			t.Errorf("%v: retry=%v", err, retry)
		}
		if strings.Contains(err.Error(), "abcdef123456") {
			t.Errorf("leaked: %v", err)
		}
	}
}

func TestMessageLink(t *testing.T) {
	m := Message{Title: "盯盘告警", Lines: []string{"苹果 AAPL"}, Link: Link{Text: "打开苹果", URL: "https://mt.example.com/#/us?code=AAPL"}}
	if got := m.Markdown(); got != "**盯盘告警**\n\n苹果 AAPL\n\n[打开苹果](https://mt.example.com/#/us?code=AAPL)" {
		t.Fatalf("markdown: %q", got)
	}
	if got := m.Text(); got != "盯盘告警\n苹果 AAPL\n打开苹果：https://mt.example.com/#/us?code=AAPL" {
		t.Fatalf("text: %q", got)
	}
}

// 给人看的一句话不带对方原文；原文在 Detail 里，渠道地址、密钥和任何网址都擦掉。
func TestReasonsAreHumanAndDetailIsMasked(t *testing.T) {
	const hook = "https://x.com/send?access_token=abcdef123456"
	cfg := map[string]string{"webhook": hook, "secret": "SECxyz"}
	reply := func(status int, body string) error {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		}))
		defer srv.Close()
		return PostJSON(context.Background(), srv.Client(), srv.URL, nil, nil)
	}
	for _, tc := range []struct {
		name       string
		err        error
		msg        string
		detailHas  string
		detailHide []string
	}{
		{"5xx", reply(500, `{"trace":"boom","url":"`+hook+`"}`), "对方服务器出错（HTTP 500）", "boom", []string{"abcdef123456", "x.com"}},
		{"5xx 转义地址", reply(502, `{"url":"https:\/\/x.com\/send?access_token=abcdef123456&sign=SECxyz"}`), "对方服务器出错（HTTP 502）", "已隐藏", []string{"abcdef123456", "x.com", "SECxyz"}},
		{"5xx 空内容", reply(503, ""), "对方服务器出错（HTTP 503）", "", nil},
		{"限流", reply(429, "slow down"), "发得太频繁，对方限流了（HTTP 429）", "slow down", nil},
		{"404", reply(404, "Not Found"), "地址不对，检查 Webhook 或令牌（HTTP 404）", "Not Found", nil},
		{"Telegram 找不到会话", reply(400, `{"ok":false,"description":"Bad Request: chat not found"}`), "找不到接收的会话，检查 Chat ID（HTTP 400）", "chat not found", nil},
		{"飞书地址失效", PlatformError("飞书", 19001, "param invalid: incoming webhook access token invalid", 11232), "飞书：Webhook 地址无效，检查有没有填错（错误 19001）", "incoming webhook", nil},
		{"钉钉签名", PlatformError("钉钉", 310000, "sign not match", -1, 130101), "钉钉：签名不对，检查密钥和服务器时间（错误 310000）", "sign not match", nil},
		{"飞书关键词", PlatformError("飞书", 19024, "Key Words Not Found", 11232), "飞书：消息里没有机器人要求的关键词（错误 19024）", "Key Words", nil},
		{"企业微信繁忙", PlatformError("企业微信", -1, "system busy", -1, 45009), "企业微信：对方系统繁忙（错误 -1）", "system busy", nil},
		{"认不出的", PlatformError("飞书", 12345, "whatever", 11232), "飞书：对方没有接收这条消息（错误 12345）", "whatever", nil},
	} {
		err := scrubbed{failing{tc.err}, testKind, cfg}.Send(context.Background(), Message{})
		var se *SendError
		if !errors.As(err, &se) || se.Msg != tc.msg {
			t.Errorf("%s: %+v, want %q", tc.name, err, tc.msg)
			continue
		}
		if !strings.Contains(se.Detail, tc.detailHas) || (tc.detailHas == "" && se.Detail != "") {
			t.Errorf("%s: detail %q", tc.name, se.Detail)
		}
		for _, hide := range tc.detailHide {
			if strings.Contains(se.Detail, hide) || strings.Contains(se.Msg, hide) {
				t.Errorf("%s leaks %q: %+v", tc.name, hide, se)
			}
		}
	}
}
