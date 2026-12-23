package notify_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"unicode/utf8"

	"market-thermometer/internal/notify"
	_ "market-thermometer/internal/notify/dingtalk"
	_ "market-thermometer/internal/notify/feishu"
	_ "market-thermometer/internal/notify/telegram"
	_ "market-thermometer/internal/notify/wecom"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// signOf 取这次请求里现算的签名：钉钉在地址参数里，飞书在正文里，其余渠道没有。
func signOf(r *http.Request, body []byte) string {
	if s := r.URL.Query().Get("sign"); s != "" {
		return s
	}
	var b struct {
		Sign string `json:"sign"`
	}
	_ = json.Unmarshal(body, &b)
	return b.Sign
}

// 对方把密钥、签名写回响应里，又正好跨在截断处：先截断再脱敏会留下前半段。四种渠道的密钥长度不同，
// 让它从截断处前后每一个位置开始都试一遍，两条出错路径（非 2xx、200 但看不懂）都走。
func TestSecretsAcrossTruncationAreMasked(t *testing.T) {
	// 假密钥用重复片段拼出真实长度，不写看起来随机的长串
	hook, key, access, token := strings.Repeat("h1k2", 9), strings.Repeat("w3x4", 9), strings.Repeat("d5e6", 16), "123456789:"+strings.Repeat("t7u", 12)
	feishuSecret, dingSecret := strings.Repeat("f8g", 7), "SEC"+strings.Repeat("s9r0", 16)
	const keep = 6 // 残留到这么长就算泄露
	for _, tc := range []struct {
		kind    string
		cfg     map[string]string
		secrets []string
		signed  bool
	}{
		{"feishu", map[string]string{"webhook": "https://open.feishu.cn/open-apis/bot/v2/hook/" + hook, "secret": feishuSecret}, []string{hook, feishuSecret}, true},
		{"wecom", map[string]string{"webhook": "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=" + key}, []string{key}, false},
		{"dingtalk", map[string]string{"webhook": "https://oapi.dingtalk.com/robot/send?access_token=" + access, "secret": dingSecret}, []string{access, dingSecret}, true},
		{"telegram", map[string]string{"token": token, "chat_id": "42"}, []string{token}, false},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			targets := len(tc.secrets)
			if tc.signed {
				targets++
			}
			for which := range targets {
				for _, status := range []int{500, 200} {
					for start := 200 - 100; start <= 201; start++ {
						leaked := ""
						client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
							body, _ := io.ReadAll(r.Body)
							prefix := ""
							if which < len(tc.secrets) {
								leaked = tc.secrets[which]
							} else if leaked, prefix = signOf(r, body), "sign="; leaked == "" {
								t.Fatal("request is not signed")
							}
							text := strings.Repeat("-", start-len(prefix)) + prefix + leaked + " 后面还有很长的内容" + strings.Repeat("。", 300)
							return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(text)), Request: r}, nil
						})}
						n, err := notify.Build(tc.kind, tc.cfg, notify.Env{HTTP: client, Proxy: client})
						if err != nil {
							t.Fatal(err)
						}
						var se *notify.SendError
						if err := n.Send(context.Background(), notify.Message{Title: "t"}); !errors.As(err, &se) {
							t.Fatalf("want SendError, got %v", err)
						}
						if got := se.Msg + se.Detail; strings.Contains(got, leaked[:keep]) || strings.Contains(got, leaked[len(leaked)-keep:]) {
							t.Fatalf("第 %d 个密钥从第 %d 字开始（HTTP %d）时有残留：%q", which, start, status, se.Detail)
						}
						if l := utf8.RuneCountInString(se.Detail); l > 201 || l < 100 {
							t.Fatalf("detail length %d", l)
						}
					}
				}
			}
		})
	}
}
