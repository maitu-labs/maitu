package pmarket

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/plugin/ext"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

// 协议 v2 的新类型（market_source）能从插件源安装：按索引条目安装时只校验 ID，不要求条目里带 protocolVersion。
func TestMarketInstallsV2MarketSource(t *testing.T) {
	dir := t.TempDir()
	st, err := storetest.Open(t, filepath.Join(dir, "test.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	mgr := NewManager(st, dir, nil, nil)
	mgr.probe = func(context.Context, store.InstalledPluginRecord) error { return nil } // python 入口只是占位，不真正启动
	ctx := t.Context()
	fixture := filepath.Join(dir, "fixture")
	if err := os.Mkdir(fixture, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"registry.json": `{"schema":1,"plugins":[{"name":"us_local","kind":"market_source","version":"0.1.0","runtime":"python"}]}`,
		"plugin.json":   `{"name":"us_local","kind":"market_source","version":"0.1.0","protocolVersion":2,"markets":["US"],"runtime":"python"}`,
		"main.py":       `# mount is lazy`,
	} {
		if err := os.WriteFile(filepath.Join(fixture, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	src, err := mgr.AddLocalSource(ctx, "local", fixture)
	if err != nil {
		t.Fatal(err)
	}
	const id = "market_source/us_local"
	if _, err := mgr.Install(ctx, InstallRequest{SourceID: src.ID, PluginID: id, AllowUnsigned: true}); err != nil {
		t.Fatalf("install v2 market_source: %v", err)
	}
	defer ext.Uninstall(id)
	if _, err := ds.BuildMarket("us_local", ds.Env{}); err != nil {
		t.Fatalf("market source not mounted: %v", err)
	}
	if err := mgr.Uninstall(ctx, id); err != nil {
		t.Fatal(err)
	}
	if _, err := ds.BuildMarket("us_local", ds.Env{}); err == nil {
		t.Fatal("market source still mounted after uninstall")
	}
}
