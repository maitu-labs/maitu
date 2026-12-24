package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"market-thermometer/internal/store"
)

// openListener 占住监听端口。cmdServe 在取数、生成初始化令牌之前调用，端口被占时立刻退出，原因不会淹没在取数日志里。
func openListener(addr string) (net.Listener, error) {
	ln, err := net.Listen("tcp", addr)
	switch {
	case err == nil:
		return ln, nil
	case addrInUse(err):
		return nil, fmt.Errorf("端口被占用：%s 已经有别的程序在用，这次没有启动。换一个端口再启动，例如：mt serve -listen %s；或者先关掉占用它的程序", addr, otherPort(addr))
	case errors.Is(err, syscall.EACCES):
		return nil, fmt.Errorf("没有权限监听 %s（1024 以下的端口一般要管理员权限）。换一个端口再启动，例如：mt serve -listen 127.0.0.1:8080", addr)
	}
	return nil, fmt.Errorf("监听 %s 失败，请检查 -listen 或 MT_LISTEN 写的地址：%w", addr, err)
}

func addrInUse(err error) bool {
	const wsaeAddrInUse = syscall.Errno(10048) // Windows 的错误号，和 syscall.EADDRINUSE 不是同一个值
	return errors.Is(err, syscall.EADDRINUSE) || runtime.GOOS == "windows" && errors.Is(err, wsaeAddrInUse)
}

// otherPort 给出同一地址上的另一个端口，写进提示里的示例命令。
func otherPort(addr string) string {
	host, port, err := net.SplitHostPort(addr)
	n, perr := strconv.Atoi(port)
	if err != nil || perr != nil || n <= 0 || n+10 > 65535 {
		return "127.0.0.1:8090"
	}
	return net.JoinHostPort(host, strconv.Itoa(n+10))
}

// 分析库转换要几分钟，磁盘慢的机器更久，这段时间正式的服务还没起来。先用这个页面占住端口，免得浏览器只显示“无法连接”，
// 让人以为坏了去重启或换回普通版。所有地址都回 503，健康检查照旧算没就绪。页面每 5 秒从 /healthz 取一次进度。
const convertingPage = `<!doctype html>
<html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>正在转换行情库 · 脉图投研</title>
<style>body{margin:0;min-height:100vh;display:flex;align-items:center;justify-content:center;background:#0b0f17;color:#e5e9f0;font:16px/1.7 system-ui,sans-serif}
main{max-width:34rem;padding:2rem}h1{font-size:1.25rem}p{color:#a9b4c4}code{color:#e5e9f0}</style></head>
<body><main><h1>正在转换行情库，请等待</h1>
<p>第一次用 DuckDB 版启动，要先把原来的行情数据转换过来。数据多时要几分钟到几十分钟，看机器和磁盘，完成后本页会自动打开。</p>
<p id="progress" role="status">正在准备…</p>
<p>转换期间不要重启，也不要换回普通版。原来的数据已经留了备份。</p>
<p>想看进度，查看程序日志；Docker 部署运行 <code>docker logs -f maitu</code>。</p>
</main><script>
setInterval(function () {
  poll()
}, 5000)
function poll() {
  fetch('/healthz', { cache: 'no-store' }).then(function (r) {
    if (r.ok) { location.reload(); return }
    return r.json().then(function (v) { if (v.progress) document.getElementById('progress').textContent = v.progress })
  }).catch(function () {})
}
poll()
</script></body></html>`

// convertingStatus 记着最近一次的转换进度，等待页来问时给出。
type convertingStatus struct {
	mu   sync.Mutex
	text string
}

func (s *convertingStatus) update(p store.ConvertProgress) {
	text := fmt.Sprintf("%s已完成 %d%%，已用 %s", p.Library, p.Percent, store.FormatConvertDuration(p.Elapsed))
	if p.Remaining > 0 {
		text += "，大约还要 " + store.FormatConvertDuration(p.Remaining)
	}
	s.mu.Lock()
	s.text = text
	s.mu.Unlock()
}

func (s *convertingStatus) current() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.text
}

func (s *convertingStatus) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Retry-After", "10")
	body := convertingPage
	if r.URL.Path == "/healthz" || strings.HasPrefix(r.URL.Path, "/api/") {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		raw, _ := json.Marshal(map[string]any{"ok": false, "status": "converting", "error": "正在转换行情库，请等待", "progress": s.current()})
		body = string(raw)
	} else {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
	}
	w.WriteHeader(http.StatusServiceUnavailable)
	_, _ = io.WriteString(w, body)
}

// serveConverting 在 addr 上提供“正在转换”页面，返回的函数停掉它并让出端口。
func serveConverting(addr string) (stop func(), err error) {
	ln, err := openListener(addr)
	if err != nil {
		return nil, err
	}
	status := &convertingStatus{}
	store.OnConvertProgress = status.update
	srv := &http.Server{Handler: status, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	return func() { _ = srv.Close() }, nil
}
