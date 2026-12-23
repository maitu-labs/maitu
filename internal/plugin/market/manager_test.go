package pmarket

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"market-thermometer/internal/plugin"
	"market-thermometer/internal/plugin/ext"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

func TestMarketRejectsInsecureSourcesAndUnsignedDownloads(t *testing.T) {
	dir := t.TempDir()
	st, err := storetest.Open(t, filepath.Join(dir, "test.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"schema":1}`))
	}))
	defer plain.Close()
	var archive bytes.Buffer
	if err := zip.NewWriter(&archive).Close(); err != nil {
		t.Fatal(err)
	}
	secure := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(archive.Bytes())
	}))
	defer secure.Close()
	mgr := NewManager(st, dir, secure.Client, nil)
	if _, err := mgr.AddSource(t.Context(), "test", plain.URL+"/registry.json", ""); err == nil {
		t.Error("accepted a registry without HTTPS")
	}
	if err := mgr.downloadAndExtract(t.Context(), DownloadSpec{URL: secure.URL}, dir); err == nil {
		t.Error("accepted an archive without SHA256")
	}
}

func TestMarketRejectsMismatchedManifestBeforeInstall(t *testing.T) {
	dir := t.TempDir()
	st, err := storetest.Open(t, filepath.Join(dir, "test.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	fixture := filepath.Join(dir, "fixture")
	if err := os.Mkdir(fixture, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fixture, "plugin.json"), []byte(`{"name":"actual","kind":"strategy","version":"1","entry":"unused"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	mgr := NewManager(st, dir, nil, nil)
	_, err = mgr.installInternal(t.Context(), store.PluginSourceRecord{URL: fixture}, RegistryEntry{ID: "strategy/expected", Runtime: "binary"}, RegistryVersion{}, false)
	if err == nil || !strings.Contains(err.Error(), "ID") {
		t.Fatalf("expected manifest ID rejection, got %v", err)
	}
}

func TestMarketLifecycleWithLocalSource(t *testing.T) {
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
		"registry.json": `{"schema":1,"plugins":[{"name":"demo_local","kind":"strategy","version":"1","recommended":true,"runtime":"python"}]}`,
		"plugin.json":   `{"name":"demo_local","kind":"strategy","version":"1","runtime":"python"}`,
		"main.py":       `# mount is lazy`,
	} {
		if err := os.WriteFile(filepath.Join(fixture, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// 很旧的备份里可能还有最早的默认源地址：Init 要把它改写成现在的官方源。
	if err := st.SavePluginSource(ctx, store.PluginSourceRecord{ID: "official", URL: "https://github.com/market-thermometer/market-thermometer-plugins.git", Builtin: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.AddSource(ctx, "local", fixture, ""); err == nil {
		t.Fatal("web source accepted a local directory")
	}
	src, err := mgr.AddLocalSource(ctx, "local", fixture)
	if err != nil {
		t.Fatal(err)
	}
	if err := mgr.Init(ctx); err != nil {
		t.Fatal(err)
	}
	items, srcs, err := mgr.Catalog(ctx)
	if err != nil || len(srcs) != 2 || srcs[0].ID != OfficialSourceID || !srcs[0].Builtin || srcs[0].URL != OfficialRegistryURL || srcs[1].ID != src.ID || len(items) != 1 || items[0].Installed {
		t.Fatalf("expected the built-in official source, the manually added source and its uninstalled plugin: %+v %+v %v", srcs, items, err)
	}
	const id = "strategy/demo_local"
	if _, err := mgr.Install(ctx, InstallRequest{SourceID: src.ID, PluginID: id}); !errors.Is(err, ErrUnsignedNeedsConfirm) {
		t.Fatalf("unsigned local source installed without confirmation: %v", err)
	}
	res, err := mgr.Install(ctx, InstallRequest{SourceID: src.ID, PluginID: id, AllowUnsigned: true})
	rec := res.Record
	if err != nil || !rec.Enabled || rec.Version != "1" {
		t.Fatalf("install: %+v %v", rec, err)
	}
	defer ext.Uninstall(id)
	if p := ext.Get(id); p == nil || p.Status().Disabled {
		t.Fatal("plugin not mounted")
	}
	if err := mgr.UpdateConfig(ctx, id, false, nil); err != nil {
		t.Fatal(err)
	}
	if p := ext.Get(id); p == nil || !p.Status().Disabled {
		t.Fatal("plugin not disabled")
	}
	if err := mgr.Uninstall(ctx, id); err != nil {
		t.Fatal(err)
	}
	if _, ok := plugin.Get(plugin.KindStrategy, "demo_local"); ok {
		t.Fatal("plugin still registered")
	}
}

// RN5：外部插件与内置源同名时，Init 跳过并打印说明性日志，不按挂载失败处理。
func TestMarketInitSkipsBuiltinShadowedPlugin(t *testing.T) {
	dir := t.TempDir()
	st, err := storetest.Open(t, filepath.Join(dir, "test.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	plugin.MustRegister(plugin.Manifest{Name: "rn5_builtin", Kind: plugin.KindCrypto, Label: "RN5 测试内置源",
		Description: "测试用内置源", Capabilities: []string{"klines"}})
	t.Cleanup(func() { plugin.Unregister("crypto_source/rn5_builtin") })
	rec := store.InstalledPluginRecord{ID: "crypto_source/rn5_builtin", Version: "1", InstallDir: filepath.Join(dir, "missing"),
		Runtime: "process", Command: []string{"plugin.exe"}, Enabled: true}
	if err := st.SaveInstalledPlugin(t.Context(), rec, time.Now()); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	mgr := NewManager(st, dir, func() *http.Client { return http.DefaultClient }, nil)
	if err := mgr.Init(t.Context()); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	if !strings.Contains(out, "内置源优先，跳过外部插件 crypto_source/rn5_builtin") {
		t.Fatalf("应打印说明性日志：%s", out)
	}
	if strings.Contains(out, "挂载已安装插件 crypto_source/rn5_builtin 失败") {
		t.Fatalf("内置同名不应按挂载失败处理：%s", out)
	}
}
