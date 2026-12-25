package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	"market-thermometer/internal/mcpserver"
)

// WP-13：mt mcp -remote <url> [-token-file <path>]。
// 远程模式只把 stdio 收到的 JSON-RPC 消息逐条 POST 到远端 /api/mcp，并把响应写回 stdout：
// 不调用 setup()、不打开任何数据库文件、不创建 data 目录。令牌来自 -token-file 或环境变量 MT_MCP_TOKEN，
// 不接受命令行明文（避免出现在进程列表与 shell 历史里）。

const (
	mcpTokenEnv         = "MT_MCP_TOKEN"
	mcpBridgeParallel   = 2 // 与服务端每令牌并发上限一致，避免自己触发 429
	mcpBridgeMaxLine    = 4 << 20
	mcpBridgeMaxBody    = 16 << 20
	mcpBridgeErrCode    = -32000
	mcpBridgeDefaultTTL = 5 * time.Minute // 需大于回测工具超时（120s）+ 信号量排队（60s）
)

// remoteMCPRequested 判断参数中是否带 -remote（决定是否走远程桥接、跳过 setup）。
func remoteMCPRequested(args []string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		name := strings.TrimLeft(a, "-")
		if strings.HasPrefix(a, "-") && (name == "remote" || strings.HasPrefix(name, "remote=")) {
			return true
		}
	}
	return false
}

func runMCPRemote(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
	fs := flag.NewFlagSet("mcp -remote", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	remote := fs.String("remote", "", "远端 /api/mcp 地址：必须是 https，或目标为本机回环地址的 http（如 SSH 隧道）")
	tokenFile := fs.String("token-file", "", "令牌文件路径（只含令牌一行）；留空时读取环境变量 "+mcpTokenEnv)
	timeout := fs.Duration("timeout", mcpBridgeDefaultTTL, "单个请求的超时")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("mt mcp -remote 不接受多余参数：%v", fs.Args())
	}
	target, err := validateRemoteMCPURL(*remote)
	if err != nil {
		return err
	}
	token, err := loadMCPToken(*tokenFile)
	if err != nil {
		return err
	}
	b := &mcpBridge{target: target, token: token, timeout: *timeout, client: newMCPBridgeClient()}
	log.Printf("mt mcp 远程模式：转发到 %s（stdio，Ctrl+C 或关闭输入退出）", target)
	err = b.serve(ctx, in, out)
	log.Printf("mt mcp 远程模式已退出")
	if errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}

// validateRemoteMCPURL 只允许 https，或者 http 但主机必须是回环地址；拒绝带用户名口令的 URL。
func validateRemoteMCPURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("请用 -remote 指定远端地址，例如 https://mt.example.com/api/mcp")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.Opaque != "" {
		return "", fmt.Errorf("无效的远端地址 %q", raw)
	}
	if u.User != nil {
		return "", errors.New("远端地址不能包含用户名或口令，令牌请用 -token-file 或 " + mcpTokenEnv)
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
	case "http":
		if !loopbackHost(u.Hostname()) {
			return "", fmt.Errorf("http 只允许回环地址（localhost / 127.0.0.1 / ::1），远程主机请用 https 或 SSH 隧道：%s", u.Host)
		}
	default:
		return "", fmt.Errorf("远端地址只支持 https（或回环 http）：%q", raw)
	}
	u.Fragment = ""
	return u.String(), nil
}

func loopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// loadMCPToken 读取令牌：优先 -token-file（容忍 UTF-8 BOM 与 CRLF），否则读环境变量。
func loadMCPToken(path string) (string, error) {
	var token string
	if path = strings.TrimSpace(path); path != "" {
		b, err := os.ReadFile(path)
		if err != nil {
			return "", fmt.Errorf("读取令牌文件失败：%w", err)
		}
		warnLoosePermissions(path)
		token = string(bytes.TrimPrefix(b, []byte("\xef\xbb\xbf")))
	} else {
		token = os.Getenv(mcpTokenEnv)
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return "", errors.New("缺少令牌：请用 -token-file 指定令牌文件，或设置环境变量 " + mcpTokenEnv)
	}
	if strings.ContainsFunc(token, func(r rune) bool { return r <= ' ' || r == 0x7f }) {
		return "", errors.New("令牌格式无效（含空白或控制字符），令牌文件里只放令牌本身一行")
	}
	return token, nil
}

func warnLoosePermissions(path string) {
	if runtime.GOOS == "windows" {
		return
	}
	if st, err := os.Stat(path); err == nil && st.Mode().Perm()&0o077 != 0 {
		log.Printf("警告：令牌文件 %s 的权限为 %v，建议 chmod 600", path, st.Mode().Perm())
	}
}

func newMCPBridgeClient() *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	return &http.Client{
		Transport: tr,
		// 不跟随重定向：3xx 原样返回并按错误处理，避免令牌被带到其他地址。
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

type mcpBridge struct {
	target  string
	token   string
	timeout time.Duration
	client  *http.Client

	writeMu sync.Mutex
	out     io.Writer

	mu        sync.Mutex
	inflight  map[string]context.CancelFunc
	sessionID string
}

type bridgeMessage struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

func (b *mcpBridge) serve(ctx context.Context, in io.Reader, out io.Writer) error {
	b.out = out
	b.inflight = map[string]context.CancelFunc{}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	sem := make(chan struct{}, mcpBridgeParallel)
	var wg sync.WaitGroup
	defer wg.Wait()

	lines := make(chan []byte)
	readErr := make(chan error, 1)
	go func() {
		sc := bufio.NewScanner(in)
		sc.Buffer(make([]byte, 64<<10), mcpBridgeMaxLine)
		for sc.Scan() {
			line := bytes.TrimSpace(sc.Bytes())
			if len(line) == 0 {
				continue
			}
			select {
			case lines <- append([]byte(nil), line...):
			case <-ctx.Done():
				return
			}
		}
		readErr <- sc.Err()
	}()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-readErr:
			wg.Wait()
			return err
		case line := <-lines:
			var msg bridgeMessage
			_ = json.Unmarshal(line, &msg) // 解析失败时照样转发，由服务端返回标准错误
			isRequest := len(msg.ID) > 0 && string(msg.ID) != "null"
			if !isRequest && msg.Method == "notifications/cancelled" {
				b.cancelInflight(msg.Params)
				continue
			}
			callCtx, callCancel := context.WithTimeout(ctx, b.timeout)
			key := string(msg.ID)
			if isRequest {
				b.mu.Lock()
				b.inflight[key] = callCancel
				b.mu.Unlock()
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer func() {
					if isRequest {
						b.mu.Lock()
						delete(b.inflight, key)
						b.mu.Unlock()
					}
					callCancel()
				}()
				select {
				case sem <- struct{}{}:
					defer func() { <-sem }()
				case <-callCtx.Done():
					if isRequest && errors.Is(callCtx.Err(), context.DeadlineExceeded) {
						b.write(mcpserver.ErrorResponse(msg.ID, mcpBridgeErrCode, "远程 MCP 请求排队超时"))
					}
					return
				}
				b.forward(callCtx, line, msg.ID, isRequest)
			}()
		}
	}
}

func (b *mcpBridge) cancelInflight(params json.RawMessage) {
	var p struct {
		RequestID json.RawMessage `json:"requestId"`
	}
	if json.Unmarshal(params, &p) != nil {
		return
	}
	b.mu.Lock()
	cancel := b.inflight[string(p.RequestID)]
	b.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// forward 发送一条消息；凡是带 id 的请求都保证恰好写回一帧（成功响应或合成的 JSON-RPC 错误），
// 除非被 notifications/cancelled 取消（按规范不再回复）。
func (b *mcpBridge) forward(ctx context.Context, line []byte, id json.RawMessage, isRequest bool) {
	fail := func(msg string) {
		if isRequest && ctx.Err() != context.Canceled {
			b.write(mcpserver.ErrorResponse(id, mcpBridgeErrCode, msg))
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.target, bytes.NewReader(line))
	if err != nil {
		fail("远程 MCP 请求构造失败")
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer "+b.token)
	req.Header.Set("User-Agent", "mt-mcp-bridge/"+version)
	b.mu.Lock()
	if b.sessionID != "" {
		req.Header.Set("Mcp-Session-Id", b.sessionID)
	}
	b.mu.Unlock()
	resp, err := b.client.Do(req)
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			fail("远程 MCP 请求超时")
		} else {
			fail("远程 MCP 请求失败：" + redactURLError(err))
		}
		return
	}
	defer resp.Body.Close()
	if sid := strings.TrimSpace(resp.Header.Get("Mcp-Session-Id")); sid != "" {
		b.mu.Lock()
		b.sessionID = sid
		b.mu.Unlock()
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, mcpBridgeMaxBody+1))
	if err != nil {
		fail("读取远程 MCP 响应失败")
		return
	}
	if len(body) > mcpBridgeMaxBody {
		fail("远程 MCP 响应过大")
		return
	}
	switch {
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		fail(fmt.Sprintf("远程 MCP 返回重定向 HTTP %d（已拒绝跟随，请检查 -remote 地址）", resp.StatusCode))
		return
	case resp.StatusCode == http.StatusAccepted || resp.StatusCode == http.StatusNoContent:
		if isRequest {
			fail(fmt.Sprintf("远程 MCP 对请求返回 HTTP %d 且无响应", resp.StatusCode))
		}
		return
	}
	frames := extractFrames(resp.Header.Get("Content-Type"), body)
	if resp.StatusCode == http.StatusOK && len(frames) > 0 {
		for _, f := range frames {
			b.writeRaw(f)
		}
		return
	}
	// 非 200：服务端给了 JSON-RPC 错误（如 400 Invalid Request）就原样转交，否则按 HTTP 状态合成错误。
	if len(frames) > 0 && isRPCFrame(frames[0]) {
		for _, f := range frames {
			b.writeRaw(f)
		}
		return
	}
	fail(httpErrorText(resp, body))
}

// extractFrames 从 application/json 或 text/event-stream 响应中取出 JSON-RPC 帧（已压成单行）。
func extractFrames(contentType string, body []byte) [][]byte {
	var raws [][]byte
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(contentType)), "text/event-stream") {
		var data []byte
		flush := func() {
			if len(bytes.TrimSpace(data)) > 0 {
				raws = append(raws, data)
			}
			data = nil
		}
		for _, line := range bytes.Split(body, []byte("\n")) {
			line = bytes.TrimRight(line, "\r")
			switch {
			case len(line) == 0:
				flush()
			case bytes.HasPrefix(line, []byte("data:")):
				if len(data) > 0 {
					data = append(data, '\n')
				}
				data = append(data, bytes.TrimPrefix(bytes.TrimPrefix(line, []byte("data:")), []byte(" "))...)
			}
		}
		flush()
	} else if len(bytes.TrimSpace(body)) > 0 {
		raws = [][]byte{body}
	}
	out := make([][]byte, 0, len(raws))
	for _, raw := range raws {
		var buf bytes.Buffer
		if json.Compact(&buf, raw) == nil && isRPCFrame(buf.Bytes()) {
			out = append(out, buf.Bytes())
		}
	}
	return out
}

func isRPCFrame(raw []byte) bool {
	var probe struct {
		JSONRPC string `json:"jsonrpc"`
	}
	return json.Unmarshal(raw, &probe) == nil && probe.JSONRPC == "2.0"
}

func httpErrorText(resp *http.Response, body []byte) string {
	var e struct {
		Error string `json:"error"`
	}
	detail := ""
	if json.Unmarshal(body, &e) == nil && strings.TrimSpace(e.Error) != "" {
		detail = "：" + strings.TrimSpace(e.Error)
	}
	msg := fmt.Sprintf("远程 MCP 返回 HTTP %d%s", resp.StatusCode, detail)
	switch resp.StatusCode {
	case http.StatusUnauthorized:
		msg += "（令牌无效、已吊销或已过期，请在设置页重新签发）"
	case http.StatusTooManyRequests:
		if ra := resp.Header.Get("Retry-After"); ra != "" {
			msg += "（" + ra + " 秒后重试）"
		}
	}
	return msg
}

// redactURLError 去掉 *url.Error 中重复的 URL，只保留底层原因。
func redactURLError(err error) string {
	var ue *url.Error
	if errors.As(err, &ue) && ue.Err != nil {
		return ue.Err.Error()
	}
	return err.Error()
}

func (b *mcpBridge) write(resp *mcpserver.Response) {
	raw, err := json.Marshal(resp)
	if err != nil {
		return
	}
	b.writeRaw(raw)
}

func (b *mcpBridge) writeRaw(frame []byte) {
	b.writeMu.Lock()
	defer b.writeMu.Unlock()
	_, _ = b.out.Write(append(append([]byte(nil), frame...), '\n'))
}
