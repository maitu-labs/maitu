package main

import (
	"bytes"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"market-thermometer/internal/store"
)

// 只读命令遇到更新版本的库：mt mcp、mt config show 与 serve 一样拒绝并给同一句话；mt doctor 照常运行并报失败项。
func TestReadOnlyCommandsOnNewerDatabase(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "block") // 目录名含 "lock"：不能被误报成“数据库被占用”
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "mt.db")
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE meta SET value='999' WHERE key='schema_version'`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	refused := func(name string, err error) {
		t.Helper()
		if _, ok := errors.AsType[*store.SchemaTooNewError](err); !ok || strings.Contains(err.Error(), "占用") {
			t.Fatalf("%s: err = %v", name, err)
		}
	}
	var out bytes.Buffer
	refused("mcp", runMCP(t.Context(), []string{"-db", path}, strings.NewReader(""), &out))
	if out.Len() != 0 {
		t.Fatalf("mcp wrote to stdout: %q", out.String())
	}
	refused("config show", cmdConfig([]string{"show", "-db", path}))

	fakeDoctorProbes(t, okProbe("东财 datacenter", "datacenter-web.eastmoney.com"))
	code, err := runDoctor(t.Context(), []string{"-db", path, "-offline"}, &out)
	if err != nil || code != 1 || !strings.Contains(out.String(), "数据结构版本 999") {
		t.Fatalf("doctor: code=%d err=%v\n%s", code, err, out.String())
	}
}
