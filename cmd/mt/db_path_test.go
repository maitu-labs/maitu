package main

import (
	"flag"
	"os"
	"path/filepath"
	"testing"
)

// 文档中的非默认主库路径。只检查 setup 打开的库，不启动服务。
func TestSetupDBPathPrecedence(t *testing.T) {
	for _, tc := range []struct {
		name, yaml, flagPath, want string
	}{
		{"env", "", "", "env/mt.db"},
		{"yaml", "db_path: file/mt.db", "", "file/mt.db"},
		{"normalized", "{}", "", "data/mt.db"},
		{"flag", "db_path: file/mt.db", "explicit/mt.db", "explicit/mt.db"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			t.Setenv("MT_DB", "env/mt.db")
			t.Setenv("MT_TICK_DB", "")
			var args []string
			if tc.yaml != "" {
				if err := os.WriteFile("settings.yaml", []byte(tc.yaml), 0600); err != nil {
					t.Fatal(err)
				}
				args = append(args, "-c", "settings.yaml")
			}
			if tc.flagPath != "" {
				args = append(args, "-db", tc.flagPath)
			}
			a, err := setup(flag.NewFlagSet("test", flag.ContinueOnError), args)
			if err != nil {
				t.Fatal(err)
			}
			defer a.store.Close()
			defer a.shutdownBackground()
			got, _ := a.store.Paths()
			if filepath.Clean(got) != filepath.Clean(tc.want) {
				t.Fatalf("打开 %q，应为 %q", got, tc.want)
			}
		})
	}
}
