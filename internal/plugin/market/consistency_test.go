package pmarket

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"market-thermometer/internal/plugin/ext"
	"market-thermometer/internal/store"
)

func fixtureRecord(t *testing.T, dir string) store.InstalledPluginRecord {
	t.Helper()
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{"plugin.json": `{"name":"demo_save","kind":"strategy","version":"1","runtime":"binary","entry":"plugin"}`, "plugin": "fixture"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0755); err != nil {
			t.Fatal(err)
		}
	}
	return store.InstalledPluginRecord{ID: "strategy/demo_save", InstallDir: dir, Version: "1", Runtime: "binary", Command: []string{filepath.Join(dir, "plugin")}, Enabled: true}
}

func TestInstallSaveFailure(t *testing.T) {
	m, _, _ := newP3Manager(t, nil)
	m.probe = nil
	rec := fixtureRecord(t, t.TempDir())
	t.Cleanup(func() { ext.Uninstall(rec.ID) })
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := m.switchTo(ctx, rec); err == nil || ext.Get(rec.ID) != nil {
		t.Error("failed first install leaked a process")
	}
	local := fixtureRecord(t, t.TempDir())
	if err := m.mountInstalled(local); err != nil {
		t.Fatal(err)
	}
	old := ext.Get(rec.ID)
	if err := m.switchTo(ctx, rec); err == nil || ext.Get(rec.ID) != old {
		t.Error("lost local mount")
	}
}

func TestUninstallDeleteFailure(t *testing.T) {
	m, st, _ := newP3Manager(t, nil)
	root, _ := m.pluginRoot("strategy/demo_save")
	rec := fixtureRecord(t, root)
	ctx := t.Context()
	if err := st.SaveInstalledPlugin(ctx, rec, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := m.mountInstalled(rec); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ext.Uninstall(rec.ID) })
	path, _ := st.Paths()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(`CREATE TRIGGER fail_delete BEFORE DELETE ON installed_plugin BEGIN SELECT RAISE(ABORT,'stop'); END`); err != nil {
		t.Fatal(err)
	}
	if err = m.Uninstall(ctx, rec.ID); err == nil {
		t.Fatal("expected delete error")
	}
	if _, err = os.Stat(rec.Command[0]); err != nil || ext.Get(rec.ID) == nil {
		t.Fatal("lost installed plugin")
	}
}

func TestLegacyMigrationRecovery(t *testing.T) {
	m, st, _ := newP3Manager(t, nil)
	root, _ := m.pluginRoot("strategy/demo_save")
	rec := fixtureRecord(t, root)
	if err := st.SaveInstalledPlugin(t.Context(), rec, time.Now()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := m.migrateLegacyDir(ctx, rec); err == nil {
		t.Fatal("expected save error")
	}
	if _, err := os.Stat(rec.Command[0]); err != nil {
		t.Error("old command lost")
	}
	// 模拟旧版已移动目录但未写库。
	target := filepath.Join(root, "1")
	fixtureRecord(t, target)
	if err := os.Remove(filepath.Join(root, "plugin.json")); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if _, err := m.migrateLegacyDir(t.Context(), rec); err != nil {
		t.Fatal(err)
	}
	got, ok, err := st.GetInstalledPlugin(t.Context(), rec.ID)
	if err != nil || !ok || got.InstallDir != target || got.Command[0] != filepath.Join(target, "plugin") {
		t.Fatal("moved directory not recovered")
	}
}

type fixtureTransport func(*http.Request) (*http.Response, error)

func (f fixtureTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func fixtureResponse(body io.Reader) *http.Response {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(body)}
}

func TestRefreshDeletedSource(t *testing.T) {
	m, st, _ := newP3Manager(t, nil)
	ctx := t.Context()
	src := store.PluginSourceRecord{ID: "demo", URL: "https://localhost/registry.json"}
	if err := st.SavePluginSource(ctx, src); err != nil {
		t.Fatal(err)
	}
	m.httpClient = func() *http.Client {
		return &http.Client{Transport: fixtureTransport(func(*http.Request) (*http.Response, error) {
			if err := m.RemoveSource(ctx, src.ID); err != nil {
				return nil, err
			}
			return fixtureResponse(strings.NewReader(`{"schema":1}`)), nil
		})}
	}
	_, err := m.RefreshSource(ctx, src.ID)
	rows, readErr := st.ListPluginSources(ctx)
	if err == nil || readErr != nil || len(rows) != 0 {
		t.Fatalf("deleted source restored: %d", len(rows))
	}
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) { clear(p); return len(p), nil }

func TestPluginSizeLimits(t *testing.T) {
	m, _, _ := newP3Manager(t, nil)
	const url = "https://localhost/test.zip"
	const size = 64<<20 + 1
	var body io.Reader = io.LimitReader(zeros{}, size)
	m.httpClient = func() *http.Client {
		return &http.Client{Transport: fixtureTransport(func(*http.Request) (*http.Response, error) { return fixtureResponse(body), nil })}
	}
	if _, err := m.httpGet(t.Context(), url); err == nil || !strings.Contains(err.Error(), "下载") {
		t.Error("download was truncated")
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create("extra.dat")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = io.CopyN(w, zeros{}, size); err != nil {
		t.Fatal(err)
	}
	if err = zw.Close(); err != nil {
		t.Fatal(err)
	}
	body = bytes.NewReader(buf.Bytes())
	dir := t.TempDir()
	if err = m.downloadAndExtract(t.Context(), DownloadSpec{URL: url, SHA256: sha(buf.Bytes())}, dir); err == nil || !strings.Contains(err.Error(), "解压") {
		t.Error("extracted partial file")
	}
	if _, err = os.Stat(filepath.Join(dir, "extra.dat")); !os.IsNotExist(err) {
		t.Error("truncated file left behind")
	}
}

func TestDomesticPluginNoProxy(t *testing.T) {
	m, _, _ := newP3Manager(t, nil)
	m.proxyAddr = func() string { return "http://localhost" }
	spec, cfg := m.processSpec(store.InstalledPluginRecord{ID: "dataset_source/ths-finance"})
	if len(spec.Env) > 0 || cfg["_http_proxy"] != "" {
		t.Fatal("proxy given to domestic plugin")
	}
}

func TestUSPluginProxyReload(t *testing.T) {
	m, _, _ := newP3Manager(t, nil)
	m.proxyAddr = func() string { return "http://localhost" }
	rec := fixtureRecord(t, t.TempDir())
	rec.ID = "market_source/us-market"
	rec.Config = map[string]string{"provider": "fixture"}
	if err := os.WriteFile(filepath.Join(rec.InstallDir, "plugin.json"), []byte(`{"name":"us-market","kind":"market_source","version":"1","protocolVersion":2,"markets":["US"],"runtime":"binary"}`), 0644); err != nil {
		t.Fatal(err)
	}
	if err := m.mountInstalled(rec); err != nil {
		t.Fatal(err)
	}
	defer ext.Uninstall(rec.ID)
	p := ext.Get(rec.ID)
	if p.Config()["_http_proxy"] != m.proxyAddr() {
		t.Fatal("initial proxy missing")
	}
	for _, proxy := range []string{"http://localhost:1234", ""} {
		p.SetHTTPProxy(proxy)
		if cfg := p.Config(); cfg["_http_proxy"] != proxy || cfg["provider"] != "fixture" {
			t.Fatal("incorrect proxy update")
		}
	}
}
