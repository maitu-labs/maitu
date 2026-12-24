//go:build !windows

package store

import (
	"os"
	"path/filepath"
	"testing"
)

func filePerm(t *testing.T, path string) os.FileMode {
	t.Helper()
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return st.Mode().Perm()
}

// 新建的 mt.db 和它的 -wal、-shm 只有属主能读写；放宽过的旧库重新打开时收紧，数据还在。
func TestMetaFileIsOwnerOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data", "mt.db")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetSetting(t.Context(), "mode.test", "kept"); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{path, path + "-wal", path + "-shm"} {
		if got := filePerm(t, p); got != 0o600 {
			t.Fatalf("%s: %o, want 600", filepath.Base(p), got)
		}
	}
	// 直接留下旧版本的样子（没有正常关闭）：主文件和 -wal、-shm 都是 0644。
	for _, p := range []string{path, path + "-wal", path + "-shm"} {
		if err := os.Chmod(p, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	restrictMetaFile(path)
	for _, p := range []string{path, path + "-wal", path + "-shm"} {
		if got := filePerm(t, p); got != 0o600 {
			t.Fatalf("existing %s: %o, want 600", filepath.Base(p), got)
		}
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if st, err = Open(path); err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if got := filePerm(t, path); got != 0o600 {
		t.Fatalf("reopened: %o, want 600", got)
	}
	if v, err := st.Setting(t.Context(), "mode.test"); err != nil || v != "kept" {
		t.Fatalf("data: %q %v", v, err)
	}
}

// 属主自己的权限不动（只读的还是只读）；文件和目录都没有时不报错，留给后面的打开步骤报。
func TestRestrictMetaFileKeepsOwnerBits(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mt.db")
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o444); err != nil {
		t.Fatal(err)
	}
	restrictMetaFile(path)
	if got := filePerm(t, path); got != 0o400 {
		t.Fatalf("got %o, want 400", got)
	}
	restrictMetaFile(filepath.Join(t.TempDir(), "missing", "mt.db"))
	restrictMetaFile(":memory:")
}
