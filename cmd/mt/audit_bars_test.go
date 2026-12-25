package main

import (
	"os"
	"path/filepath"
	"testing"

	"market-thermometer/internal/store"
)

func TestBarAuditRejectsBeforeOpening(t *testing.T) {
	for _, args := range [][]string{{"-all", "-apply"}, {"-apply", "600000"}, {"-all"}, {"600'00"}} {
		root := filepath.Join(t.TempDir(), "absent")
		opts := []string{"-db", filepath.Join(root, "mt.db"), "-from", "2025-01-01", "-to", "2025-01-02"}
		if err := cmdAuditBars(append(opts, args...)); err == nil {
			t.Errorf("unexpected success %v", args)
		}
		if _, err := os.Stat(root); !os.IsNotExist(err) {
			t.Errorf("校验或预览创建了目录 %v", args)
		}
	}
}

func TestBarAuditPreviewLeavesFilesAlone(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "mt.db")
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	_, _, tick := st.AllPaths()
	st.Close()
	if err := os.Remove(tick); err != nil {
		t.Fatal(err)
	}
	if err := cmdAuditBars([]string{"-db", path, "-from", "2025-01-01", "-to", "2025-01-02", "-all"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(tick); !os.IsNotExist(err) {
		t.Fatal("预览重新创建了盘口库")
	}
}
