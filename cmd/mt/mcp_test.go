package main

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// P10-B3：mt mcp 端到端——临时库启动、stdio 握手、列工具、调用只读工具、EOF 退出；
// 期间进程 stdout 不得出现任何非协议输出（日志全部走 stderr）。
func TestRunMCPOverStdioKeepsStdoutClean(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "mcp.db")
	realStdout := os.Stdout
	stray, strayW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = strayW
	t.Cleanup(func() { os.Stdout = realStdout })
	strayOut := make(chan string, 1)
	go func() {
		b, _ := io.ReadAll(stray)
		strayOut <- string(b)
	}()

	requests := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"search_research_notes","arguments":{"keyword":"白酒"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"get_stock_profile","arguments":{"code":"12"}}}`,
	}, "\n") + "\n"
	var out strings.Builder
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := runMCP(ctx, []string{"-db", db}, strings.NewReader(requests), &out); err != nil {
		t.Fatal(err)
	}
	strayW.Close()
	os.Stdout = realStdout
	if s := <-strayOut; s != "" {
		t.Fatalf("stdout polluted by non-protocol output: %q", s)
	}
	sc := bufio.NewScanner(strings.NewReader(out.String()))
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	byID := map[string]map[string]any{}
	for sc.Scan() {
		var frame map[string]any
		if err := json.Unmarshal(sc.Bytes(), &frame); err != nil || frame["jsonrpc"] != "2.0" {
			t.Fatalf("bad frame %q", sc.Text())
		}
		id, _ := json.Marshal(frame["id"])
		byID[string(id)] = frame
	}
	if len(byID) != 4 {
		t.Fatalf("want 4 responses, got %d: %s", len(byID), out.String())
	}
	tools := byID["2"]["result"].(map[string]any)["tools"].([]any)
	if len(tools) != 19 { // v3 的 11 个 + v4 P2 的 5 个 + v7 的美股、加密 3 个
		t.Fatalf("tools/list = %d", len(tools))
	}
	call := byID["3"]["result"].(map[string]any)
	if call["isError"] != false || !strings.Contains(call["content"].([]any)[0].(map[string]any)["text"].(string), `"count":0`) {
		t.Fatalf("tools/call = %+v", call)
	}
	if e := byID["4"]["error"].(map[string]any); e["code"].(float64) != -32602 {
		t.Fatalf("invalid args = %+v", e)
	}
}
