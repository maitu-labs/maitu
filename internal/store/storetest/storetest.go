// Package storetest 给测试快速开一个全新的三库存储。
//
// 从零建库要跑完整套建表和几十步迁移，在 -race 下约 1 秒；重新打开一个已经迁移好的库只要约 0.1 秒。
// 所以每个测试进程只真正建一次空库，之后每个测试复制这份文件再打开。
//
// 要测建库、迁移、版本号或文件格式本身的测试不要用这里，直接调 store.Open。
package storetest

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// 模板库的文件名前缀；派生文件名是“前缀-market.duckdb”“前缀-tick.duckdb”。
const templateBase = "template"

var template struct {
	once  sync.Once
	files map[string][]byte // 相对前缀的后缀 → 内容，如 ".db"、"-market.duckdb"
	err   error
}

// Open 在 path 打开一个全新的库：结果与 open(path) 相同，只是先放好已迁移的空库文件。open 传 store.Open。
//
// 本包不直接引用 store，否则 store 包内部的测试用不了它（import 环）。
// path 或它的分析库已经存在时什么都不复制，直接打开，所以同一路径关掉再开仍是原来的数据。
func Open[S io.Closer](t testing.TB, path string, open func(string) (S, error)) (S, error) {
	t.Helper()
	template.once.Do(func() { template.files, template.err = build(open) })
	if template.err != nil {
		var none S
		return none, fmt.Errorf("建模板库: %w", template.err)
	}
	if err := seed(path); err != nil {
		var none S
		return none, fmt.Errorf("复制模板库: %w", err)
	}
	return open(path)
}

// build 真正建一次空库，读进内存后删掉。临时目录不用 t.TempDir：模板要活得比第一个测试久。
func build[S io.Closer](open func(string) (S, error)) (files map[string][]byte, err error) {
	dir, err := os.MkdirTemp("", "mt-storetest-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	st, err := open(filepath.Join(dir, templateBase+".db"))
	if err != nil {
		return nil, err
	}
	if err := st.Close(); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	files = map[string][]byte{}
	for _, e := range entries {
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, err
		}
		files[strings.TrimPrefix(e.Name(), templateBase)] = b
	}
	// 多出 WAL 说明关库时没有落盘完，少了说明派生文件名变了：两种情况都不能当模板。
	if len(files) != 3 || files[".db"] == nil || files["-market.duckdb"] == nil || files["-tick.duckdb"] == nil {
		return nil, fmt.Errorf("建好的空库应恰好是三个文件，实际 %d 个：%v", len(entries), entries)
	}
	return files, nil
}

// seed 把模板写到 path 及其派生的分析库路径（命名规则同 store.AnalyticalPaths）。
func seed(path string) error {
	dir := filepath.Dir(path)
	base := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	prefix := base + "-"
	if base == "mt" {
		prefix = ""
	}
	targets := map[string]string{
		path: ".db",
		filepath.Join(dir, prefix+"market.duckdb"): "-market.duckdb",
		filepath.Join(dir, prefix+"tick.duckdb"):   "-tick.duckdb",
	}
	for target := range targets {
		if _, err := os.Stat(target); err == nil {
			return nil
		} else if !os.IsNotExist(err) {
			return err
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for target, suffix := range targets {
		if err := os.WriteFile(target, template.files[suffix], 0o644); err != nil {
			return err
		}
	}
	return nil
}
