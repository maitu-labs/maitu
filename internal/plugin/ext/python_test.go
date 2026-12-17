package ext

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
)

func TestPythonStrategyExample(t *testing.T) {
	py := requirePython(t)
	dir, _ := filepath.Abs("../../../examples/plugins/py_strategy")
	p, err := Install(Spec{Dir: dir, Command: []string{py, "-I", "main.py"}, Timeout: 10 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer Uninstall(p.Manifest().ID())
	bars := []StrategyBar{{Date: "2026-01-05", Close: 10}, {Date: "2026-01-06", Close: 11}, {Date: "2026-01-07", Close: 9}}
	positions, err := RunStrategy(t.Context(), p.Manifest().Name, bars, map[string]float64{"window": 2})
	if err != nil || len(positions) != 3 || positions[0].Weight != 0 || positions[1].Weight != 1 || positions[2].Weight != 0 {
		t.Fatalf("python targets: %v %v", positions, err)
	}
}

// TestPythonExample 用真实的 Python 运行 examples/plugins/csv_source，验证 SDK 与协议（本机没有 Python 时跳过）。
func TestPythonExample(t *testing.T) {
	py := requirePython(t)
	dir, _ := filepath.Abs("../../../examples/plugins/csv_source")
	p, err := Load(Spec{Dir: dir, Command: []string{py, "-I", "main.py"}, Timeout: 20 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	ms := &metricSource{p: p}
	from, to := time.Date(2026, 11, 21, 0, 0, 0, 0, time.UTC), time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	pts, err := ms.Fetch(context.Background(), "user.csv_demo", from, to)
	if err != nil || len(pts) != 2 || pts[0].Date != "2026-11-23" || pts[1].Value != 1.55 {
		t.Fatalf("fetch: %v %v\nstderr: %v", pts, err, p.Status().Stderr)
	}
	// 配置错误：initialize 失败，错误信息带中文（验证 UTF-8）
	p.SetConfig(map[string]string{"path": "nope.csv"})
	if _, err := ms.Fetch(context.Background(), "user.csv_demo", from, to); err == nil || !strings.Contains(err.Error(), "CSV 文件不存在") {
		t.Fatalf("want init error, got %v", err)
	}
	// 未知方法
	p.SetConfig(nil)
	if err := p.Call(context.Background(), "stocks.bars", map[string]string{}, nil); err == nil || !strings.Contains(err.Error(), "不支持的方法") {
		t.Fatalf("want method error, got %v", err)
	}
}

// TestPythonBaostockExampleV1 用真实的 Python 驱动 examples/plugins/baostock_source（v1 清单，代码不改）：
// 握手成功、stocks.list 映射为“不支持”、参数校验在联网之前完成（不需要安装 baostock，也不发外部请求）。
func TestPythonBaostockExampleV1(t *testing.T) {
	py := requirePython(t)
	dir, _ := filepath.Abs("../../../examples/plugins/baostock_source")
	p, err := Install(Spec{Dir: dir, Command: []string{py, "-I", "main.py"}, Timeout: 20 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer Uninstall(p.Manifest().ID())
	if p.Manifest().Protocol() != 1 {
		t.Fatalf("example manifest is not v1: %d", p.Manifest().Protocol())
	}
	src, err := ds.BuildStock("baostock_source", ds.Env{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := src.ListStocks(t.Context()); !errors.Is(err, ds.ErrNotSupported) {
		t.Fatalf("stocks.list: want ErrNotSupported, got %v\nstderr: %v", err, p.Status().Stderr)
	}
	err = unwrapRPC(p.Call(t.Context(), "stocks.ext", map[string]string{"code": "920001", "from": "2026-08-17"}, nil))
	if code, ok := ErrorCode(err); !ok || code != -32602 || !strings.Contains(err.Error(), "北交所") {
		t.Fatalf("stocks.ext validation: code=%d err=%v", code, err)
	}
	if st := p.Status(); st.Protocol != 1 {
		t.Fatalf("negotiated protocol %d", st.Protocol)
	}
}
