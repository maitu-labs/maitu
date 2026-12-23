package notify

import (
	"context"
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
