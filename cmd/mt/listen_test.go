package main

import (
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"market-thermometer/internal/config"
	"market-thermometer/internal/store"
)

func TestOpenListenerExplainsBusyPort(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	addr := busy.Addr().String()
	ln, err := openListener(addr)
	if err == nil {
		ln.Close()
		t.Fatal("端口已被占用，应报错")
	}
	for _, want := range []string{"端口被占用", addr, "mt serve -listen 127.0.0.1:"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("提示里缺少 %q：%v", want, err)
		}
	}
	if strings.Contains(err.Error(), "bind") {
		t.Errorf("不要把英文原因甩给用户：%v", err)
	}
	for in, want := range map[string]string{"127.0.0.1:8080": "127.0.0.1:8090", "0.0.0.0:65530": "127.0.0.1:8090", "bad": "127.0.0.1:8090", "[::1]:8080": "[::1]:8090"} {
		if got := otherPort(in); got != want {
			t.Errorf("otherPort(%q)=%q，应为 %q", in, got, want)
		}
	}
}

// 转换期间网页能打开、写明在等什么；健康检查仍算没就绪；停掉后端口让出来。
func TestConvertingPage(t *testing.T) {
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := free.Addr().String()
	free.Close()
	t.Cleanup(func() { store.OnConvertProgress = nil })
	stop, err := serveConverting(addr)
	if err != nil {
		t.Fatal(err)
	}
	get := func(path string) (int, string) {
		t.Helper()
		res, err := http.Get("http://" + addr + path)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	if code, body := get("/"); code != http.StatusServiceUnavailable || !strings.Contains(body, "正在转换行情库，请等待") {
		t.Errorf("首页：%d %s", code, body)
	}
	if code, body := get("/healthz"); code != http.StatusServiceUnavailable || !strings.Contains(body, `"ok":false`) {
		t.Errorf("健康检查：%d %s", code, body)
	}
	store.OnConvertProgress(store.ConvertProgress{Library: "行情库", Percent: 45, Elapsed: 100 * time.Second, Remaining: 125 * time.Second})
	if _, body := get("/healthz"); !strings.Contains(body, `"progress":"行情库已完成 45%，已用 2 分钟，大约还要 3 分钟"`) {
		t.Errorf("应带上进度和剩余时间：%s", body)
	}
	stop()
	ln, err := openListener(addr)
	if err != nil {
		t.Fatalf("停掉后应让出端口：%v", err)
	}
	ln.Close()
}

func TestStartupListen(t *testing.T) {
	t.Setenv("MT_LISTEN", "")
	db := filepath.Join(t.TempDir(), "mt.db")
	if got := startupListen("", nil, db); got != config.Default().Listen {
		t.Errorf("没有库：%q", got)
	}
	st, err := store.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Listen = "127.0.0.1:9001"
	if err := st.SaveAppConfig(t.Context(), cfg, "db", time.Now()); err != nil {
		t.Fatal(err)
	}
	st.Close()
	if got := startupListen("", nil, db); got != "127.0.0.1:9001" {
		t.Errorf("库里的设置：%q", got)
	}
	t.Setenv("MT_LISTEN", "0.0.0.0:8080")
	if got := startupListen("", nil, db); got != "0.0.0.0:8080" {
		t.Errorf("环境变量优先于库：%q", got)
	}
	if got := startupListen("127.0.0.1:1", nil, db); got != "127.0.0.1:1" {
		t.Errorf("命令行最优先：%q", got)
	}
}
