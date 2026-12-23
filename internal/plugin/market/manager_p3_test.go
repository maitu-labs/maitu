package pmarket

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"debug/elf"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"market-thermometer/internal/plugin"
	"market-thermometer/internal/plugin/ext"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

// ---- 测试夹具 ----

// fakeHost 是一个 HTTPS 假插件源：按路径返回可随时替换的内容，路径不存在时 404。
type fakeHost struct {
	mu    sync.Mutex
	files map[string][]byte
	srv   *httptest.Server
}

func newFakeHost(t *testing.T) *fakeHost {
	t.Helper()
	h := &fakeHost{files: map[string][]byte{}}
	h.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		b, ok := h.files[r.URL.Path]
		h.mu.Unlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(b)
	}))
	t.Cleanup(h.srv.Close)
	return h
}

func (h *fakeHost) put(path string, b []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if b == nil {
		delete(h.files, path)
		return
	}
	h.files[path] = b
}

func (h *fakeHost) url(path string) string { return h.srv.URL + path }

func newP3Manager(t *testing.T, h *fakeHost) (*Manager, *store.Store, string) {
	t.Helper()
	dir := t.TempDir()
	st, err := storetest.Open(t, filepath.Join(dir, "test.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	var client func() *http.Client
	if h != nil {
		client = h.srv.Client
	}
	return NewManager(st, dir, client, nil), st, dir
}

// staticELF 造一个最小的 ELF64 小端可执行文件头：machine 指定架构，interp 为 true 时带 PT_INTERP（动态链接）。
func staticELF(machine elf.Machine, interp bool) []byte {
	var b bytes.Buffer
	ident := [16]byte{0x7f, 'E', 'L', 'F', byte(elf.ELFCLASS64), byte(elf.ELFDATA2LSB), byte(elf.EV_CURRENT)}
	b.Write(ident[:])
	le := binary.LittleEndian
	w := func(v any) { _ = binary.Write(&b, le, v) }
	w(uint16(elf.ET_EXEC))
	w(uint16(machine))
	w(uint32(elf.EV_CURRENT))
	w(uint64(0x400000)) // entry
	w(uint64(64))       // phoff
	w(uint64(0))        // shoff
	w(uint32(0))        // flags
	w(uint16(64))       // ehsize
	w(uint16(56))       // phentsize
	w(uint16(1))        // phnum
	w(uint16(64))       // shentsize
	w(uint16(0))        // shnum
	w(uint16(0))        // shstrndx
	ptype := elf.PT_LOAD
	if interp {
		ptype = elf.PT_INTERP
	}
	w(uint32(ptype))
	w(uint32(elf.PF_R | elf.PF_X))
	w(uint64(0))   // offset
	w(uint64(0))   // vaddr
	w(uint64(0))   // paddr
	w(uint64(120)) // filesz
	w(uint64(120)) // memsz
	w(uint64(0x1000))
	return b.Bytes()
}

func hostELF() []byte {
	m, ok := elfMachine[runtime.GOARCH]
	if !ok {
		m = elf.EM_X86_64
	}
	return staticELF(m, false)
}

func makeZip(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, b := range files {
		f, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write(b); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// pluginZip 打一个插件包：plugin.json（入口 plugin）+ 当前架构的静态 ELF 占位文件（测试里不会真正执行它）。
func pluginZip(t *testing.T, name, version string) []byte {
	t.Helper()
	mf := fmt.Sprintf(`{"name":%q,"kind":"strategy","version":%q,"runtime":"binary","entry":"plugin"}`, name, version)
	return makeZip(t, map[string][]byte{"plugin.json": []byte(mf), "plugin": hostELF()})
}

func sha(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

type p3Version struct {
	Version, MinHost string
	Protocol         int
	Zip              []byte
	SHA              string // 为空时按 Zip 计算
}

// publish 把一组版本写进假源的 registry.json（schema 2），并按需签名。
func publish(t *testing.T, h *fakeHost, signer *testSigner, serial int64, name string, vers []p3Version) []byte {
	t.Helper()
	type dl struct {
		URL    string `json:"url"`
		SHA256 string `json:"sha256"`
	}
	var vs []map[string]any
	for _, v := range vers {
		path := fmt.Sprintf("/dl/%s_%s.zip", name, v.Version)
		h.put(path, v.Zip)
		sum := v.SHA
		if sum == "" {
			sum = sha(v.Zip)
		}
		vs = append(vs, map[string]any{
			"version": v.Version, "minHostVersion": v.MinHost, "protocolVersion": v.Protocol,
			"downloads": map[string]dl{platformKey(): {URL: h.url(path), SHA256: sum}},
		})
	}
	idx := map[string]any{"schema": 2, "id": "test", "name": "测试源", "serial": serial,
		"plugins": []map[string]any{{"id": "strategy/" + name, "name": name, "kind": "strategy", "label": name, "runtime": "binary", "versions": vs}}}
	raw, err := json.Marshal(idx)
	if err != nil {
		t.Fatal(err)
	}
	h.put("/registry.json", raw)
	if signer != nil {
		h.put("/registry.json.minisig", signer.sign(raw, fmt.Sprintf("serial:%d", serial)))
	} else {
		h.put("/registry.json.minisig", nil)
	}
	return raw
}

func officialRecord(t *testing.T, st *store.Store) store.PluginSourceRecord {
	t.Helper()
	srcs, err := st.ListPluginSources(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range srcs {
		if s.ID == OfficialSourceID {
			return s
		}
	}
	t.Fatal("official source missing")
	return store.PluginSourceRecord{}
}

// ---- 官方源：验签、serial 防回放、未知 schema ----

func TestOfficialSourceRequiresValidSignatureAndMonotonicSerial(t *testing.T) {
	h := newFakeHost(t)
	mgr, st, _ := newP3Manager(t, h)
	pub, signer := testMinisignKey(t)
	mgr.officialURL = h.url("/registry.json")
	mgr.officialKeys = []MinisignPublicKey{pub}
	ctx := t.Context()
	if err := mgr.Init(ctx); err != nil {
		t.Fatal(err)
	}
	if rec := officialRecord(t, st); !rec.Builtin || rec.URL != mgr.officialURL || rec.CachedJSON != "" {
		t.Fatalf("official source not registered offline: %+v", rec)
	}
	if err := mgr.RemoveSource(ctx, OfficialSourceID); err == nil {
		t.Fatal("official source removable")
	}

	good := publish(t, h, &signer, 5, "demo_sig", nil)
	if _, err := mgr.RefreshSource(ctx, OfficialSourceID); err != nil {
		t.Fatal(err)
	}
	if rec := officialRecord(t, st); rec.CachedJSON != string(good) || !rec.Signed || rec.Serial != 5 {
		t.Fatalf("verified index not cached: signed=%v serial=%d", rec.Signed, rec.Serial)
	}

	// 1. 内容被改、签名还是旧的：拒绝，保留上一次的缓存。
	h.put("/registry.json", bytes.Replace(good, []byte(`"serial":5`), []byte(`"serial":6`), 1))
	if _, err := mgr.RefreshSource(ctx, OfficialSourceID); err == nil || !strings.Contains(err.Error(), "拒绝") {
		t.Fatalf("tampered index accepted: %v", err)
	}
	// 2. 没有签名文件：拒绝。
	publish(t, h, nil, 6, "demo_sig", nil)
	if _, err := mgr.RefreshSource(ctx, OfficialSourceID); err == nil || !strings.Contains(err.Error(), "minisig") {
		t.Fatalf("unsigned official index accepted: %v", err)
	}
	// 3. 别的密钥签的：拒绝。
	_, stranger := testMinisignKey(t)
	publish(t, h, &stranger, 6, "demo_sig", nil)
	if _, err := mgr.RefreshSource(ctx, OfficialSourceID); err == nil {
		t.Fatal("index signed by an untrusted key accepted")
	}
	// 4. 正确签名但 serial 回退：拒绝（防降级）。
	publish(t, h, &signer, 4, "demo_sig", nil)
	if _, err := mgr.RefreshSource(ctx, OfficialSourceID); err == nil || !strings.Contains(err.Error(), "serial") {
		t.Fatalf("older serial accepted: %v", err)
	}
	// 5. 未知 schema：拒绝。
	raw := []byte(`{"schema":3,"serial":9,"plugins":[]}`)
	h.put("/registry.json", raw)
	h.put("/registry.json.minisig", signer.sign(raw, "serial:9"))
	if _, err := mgr.RefreshSource(ctx, OfficialSourceID); err == nil || !strings.Contains(err.Error(), "schema") {
		t.Fatalf("unknown schema accepted: %v", err)
	}
	if rec := officialRecord(t, st); rec.CachedJSON != string(good) || rec.Serial != 5 {
		t.Fatalf("rejected refresh overwrote the cache: serial=%d", rec.Serial)
	}
	// 6. serial 相同（重复刷新）可以通过；更新的 serial 推高记录。
	publish(t, h, &signer, 5, "demo_sig", nil)
	if _, err := mgr.RefreshSource(ctx, OfficialSourceID); err != nil {
		t.Fatalf("same serial rejected: %v", err)
	}
	publish(t, h, &signer, 8, "demo_sig", nil)
	if _, err := mgr.RefreshSource(ctx, OfficialSourceID); err != nil || officialRecord(t, st).Serial != 8 {
		t.Fatalf("newer serial: %v serial=%d", err, officialRecord(t, st).Serial)
	}
}

func TestOfficialSourceRejectsWhenNoBuiltinKey(t *testing.T) {
	h := newFakeHost(t)
	mgr, _, _ := newP3Manager(t, h)
	mgr.officialURL = h.url("/registry.json")
	mgr.officialKeys = nil
	if err := mgr.Init(t.Context()); err != nil {
		t.Fatal(err)
	}
	_, signer := testMinisignKey(t)
	publish(t, h, &signer, 1, "demo_nokey", nil)
	if _, err := mgr.RefreshSource(t.Context(), OfficialSourceID); err == nil || !strings.Contains(err.Error(), "公钥") {
		t.Fatalf("official index accepted without built-in keys: %v", err)
	}
}

func TestOfficialSourceURLIsRestored(t *testing.T) {
	mgr, st, _ := newP3Manager(t, nil)
	ctx := t.Context()
	if err := st.SavePluginSource(ctx, store.PluginSourceRecord{ID: OfficialSourceID, Name: "旧官方源", URL: "https://example.invalid/registry.json", Builtin: true, CachedJSON: `{"schema":1}`, Signed: true}); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Init(ctx); err != nil {
		t.Fatal(err)
	}
	rec := officialRecord(t, st)
	if rec.URL != OfficialRegistryURL || rec.CachedJSON != "" || rec.Signed || rec.Name != OfficialSourceName {
		t.Fatalf("official source not restored: %+v", rec)
	}
}

// ---- 第三方源：固定公钥 / 未签名需二次确认 ----

func TestThirdPartySourcePinnedKeyAndUnsignedConfirm(t *testing.T) {
	h := newFakeHost(t)
	mgr, st, _ := newP3Manager(t, h)
	mgr.probe = func(context.Context, store.InstalledPluginRecord) error { return nil }
	mgr.officialURL = "https://official.invalid/registry.json"
	ctx := t.Context()
	if err := mgr.Init(ctx); err != nil {
		t.Fatal(err)
	}
	_, signer := testMinisignKey(t)
	publish(t, h, &signer, 3, "demo_third", []p3Version{{Version: "1.0.0", Zip: pluginZip(t, "demo_third", "1.0.0")}})

	_, other := testMinisignKey(t)
	if _, err := mgr.AddSource(ctx, "错的公钥", h.url("/registry.json"), other.pubLine()); err == nil {
		t.Fatal("source added with a key that did not sign the index")
	}
	if _, err := mgr.AddSource(ctx, "坏公钥", h.url("/registry.json"), "not-a-key"); err == nil {
		t.Fatal("source added with an invalid key")
	}
	src, err := mgr.AddSource(ctx, "固定公钥", h.url("/registry.json"), "untrusted comment: test\n"+signer.pubLine()+"\n")
	if err != nil || !src.Signed || src.Serial != 3 || src.PubKey != signer.pubLine() || src.KeyID == "" {
		t.Fatalf("pinned source: %+v %v", src, err)
	}
	// 同一地址再加一次（不填公钥或换公钥）不能覆盖已固定的公钥。
	for _, pk := range []string{"", other.pubLine()} {
		if _, err := mgr.AddSource(ctx, "重复", h.url("/registry.json"), pk); err == nil || !strings.Contains(err.Error(), "已经添加过") {
			t.Fatalf("re-adding the same source with key %q: %v", pk, err)
		}
	}
	// 刷新时保存的记录不带公钥，也不能冲掉已固定的公钥。
	if err := st.SavePluginSource(ctx, store.PluginSourceRecord{ID: src.ID, Name: src.Name, URL: src.URL}); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.RefreshSource(ctx, src.ID); err != nil {
		t.Fatal(err)
	}
	h.put("/registry.json.minisig", nil)
	if _, err := mgr.RefreshSource(ctx, src.ID); err == nil {
		t.Fatal("pinned source accepted an unsigned index")
	}
	if _, err := mgr.Install(ctx, InstallRequest{SourceID: src.ID, PluginID: "strategy/demo_third"}); err != nil {
		t.Fatalf("pinned source install: %v", err)
	}
	t.Cleanup(func() { ext.Uninstall("strategy/demo_third") })

	// 未签名的第三方源：可以添加，但安装要二次确认。
	h2 := newFakeHost(t)
	publish(t, h2, nil, 0, "demo_unsigned", []p3Version{{Version: "0.1.0", Zip: pluginZip(t, "demo_unsigned", "0.1.0")}})
	mgr.httpClient = h2.srv.Client
	usrc, err := mgr.AddSource(ctx, "未签名", h2.url("/registry.json"), "")
	if err != nil || usrc.Signed {
		t.Fatalf("unsigned source: %+v %v", usrc, err)
	}
	items, _, err := mgr.Catalog(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		switch it.ID {
		case "strategy/demo_unsigned":
			if it.Signature != SigUnsigned {
				t.Fatalf("unsigned item signature = %q", it.Signature)
			}
		case "strategy/demo_third":
			if it.Signature != SigPinned {
				t.Fatalf("pinned item signature = %q", it.Signature)
			}
		}
	}
	if _, err := mgr.Install(ctx, InstallRequest{SourceID: usrc.ID, PluginID: "strategy/demo_unsigned"}); !errors.Is(err, ErrUnsignedNeedsConfirm) {
		t.Fatalf("unsigned install without confirmation: %v", err)
	}
	res, err := mgr.Install(ctx, InstallRequest{SourceID: usrc.ID, PluginID: "strategy/demo_unsigned", AllowUnsigned: true})
	if err != nil || res.Signature != SigUnsigned || res.Record.Version != "0.1.0" {
		t.Fatalf("confirmed unsigned install: %+v %v", res, err)
	}
	t.Cleanup(func() { ext.Uninstall("strategy/demo_unsigned") })
}

// ---- 安装 → 兼容性过滤 → 健康检查失败留在旧版 → 升级 → 回滚 → 卸载 ----

func TestVersionedInstallUpgradeRollback(t *testing.T) {
	h := newFakeHost(t)
	mgr, st, dir := newP3Manager(t, h)
	pub, signer := testMinisignKey(t)
	mgr.officialURL = h.url("/registry.json")
	mgr.officialKeys = []MinisignPublicKey{pub}
	prevHost := plugin.HostVersion()
	plugin.SetHostVersion("v1.5.0")
	t.Cleanup(func() { plugin.SetHostVersion(prevHost) })
	var failVersion string
	var probed []string
	mgr.probe = func(_ context.Context, rec store.InstalledPluginRecord) error {
		probed = append(probed, rec.Version)
		if rec.Version == failVersion {
			return errors.New("模拟自检失败")
		}
		if _, err := os.Stat(rec.Command[0]); err != nil {
			return err
		}
		return nil
	}
	ctx := t.Context()
	if err := mgr.Init(ctx); err != nil {
		t.Fatal(err)
	}
	const name, id = "demo_p3", "strategy/demo_p3"
	t.Cleanup(func() { ext.Uninstall(id) })
	z100, z110 := pluginZip(t, name, "1.0.0"), pluginZip(t, name, "1.1.0")
	publish(t, h, &signer, 1, name, []p3Version{
		{Version: "2.0.0", MinHost: "9.0.0", Zip: pluginZip(t, name, "2.0.0")},
		{Version: "1.2.0", Protocol: 99, Zip: pluginZip(t, name, "1.2.0")},
		{Version: "1.1.0", Zip: z110},
		{Version: "1.0.2", Zip: pluginZip(t, name, "9.9.9")},        // 包内版本与索引不符
		{Version: "1.0.1", Zip: z100, SHA: strings.Repeat("0", 64)}, // SHA 不符
		{Version: "1.0.0", Zip: z100},
	})
	if _, err := mgr.RefreshSource(ctx, OfficialSourceID); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(dir, "plugins", "strategy__demo_p3")

	// 版本不兼容、SHA 不符、包内清单与索引不符：都拒绝。
	for v, want := range map[string]string{"2.0.0": "主程序", "1.2.0": "协议", "1.0.1": "SHA256", "1.0.2": "不一致", "7.7.7": "没有版本"} {
		if _, err := mgr.Install(ctx, InstallRequest{PluginID: id, Version: v}); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("install %s: want %q, got %v", v, want, err)
		}
	}
	if _, ok, _ := st.GetInstalledPlugin(ctx, id); ok {
		t.Fatal("rejected installs left a record")
	}

	// 安装指定版本 1.0.0。
	res, err := mgr.Install(ctx, InstallRequest{PluginID: id, Version: "1.0.0"})
	if err != nil || res.Previous != "" || res.Signature != SigOfficial {
		t.Fatalf("install 1.0.0: %+v %v", res, err)
	}
	if !samePath(res.Record.InstallDir, filepath.Join(root, "1.0.0")) || res.Record.PreviousDir != "" {
		t.Fatalf("1.0.0 dir: %+v", res.Record)
	}
	item := findItem(t, mgr, id)
	if !item.UpdateAvailable || item.LatestVersion != "1.1.0" || item.Signature != SigOfficial || len(item.Versions) != 6 {
		t.Fatalf("catalog after 1.0.0: %+v", item)
	}
	for _, v := range item.Versions {
		if (v.Version == "2.0.0" || v.Version == "1.2.0") && (v.Compatible || v.Reason == "") {
			t.Fatalf("incompatible version shown as installable: %+v", v)
		}
	}

	// 新版本健康检查失败：留在 1.0.0，新目录删掉，插件页显示原因。
	failVersion = "1.1.0"
	if _, err := mgr.Install(ctx, InstallRequest{PluginID: id}); err == nil || !strings.Contains(err.Error(), "健康检查") || !strings.Contains(err.Error(), "1.0.0") {
		t.Fatalf("failed health check: %v", err)
	}
	cur, _, _ := st.GetInstalledPlugin(ctx, id)
	if cur.Version != "1.0.0" || !samePath(cur.InstallDir, filepath.Join(root, "1.0.0")) {
		t.Fatalf("record changed after failed upgrade: %+v", cur)
	}
	if _, err := os.Stat(filepath.Join(root, "1.1.0")); !os.IsNotExist(err) {
		t.Fatalf("failed version dir kept: %v", err)
	}
	if p := ext.Get(id); p == nil || !samePath(p.Status().Dir, filepath.Join(root, "1.0.0")) {
		t.Fatal("running plugin is no longer 1.0.0")
	}
	if item := findItem(t, mgr, id); !strings.Contains(item.LastError, "健康检查") {
		t.Fatalf("last error not shown: %q", item.LastError)
	}

	// 升级到最新的可安装版本 1.1.0（跳过 2.0.0 / 1.2.0）。
	failVersion = ""
	res, err = mgr.Install(ctx, InstallRequest{PluginID: id})
	if err != nil || res.Record.Version != "1.1.0" || res.Previous != "1.0.0" {
		t.Fatalf("upgrade: %+v %v", res, err)
	}
	if !samePath(res.Record.PreviousDir, filepath.Join(root, "1.0.0")) || res.Record.PreviousVersion != "1.0.0" {
		t.Fatalf("previous not recorded: %+v", res.Record)
	}
	if p := ext.Get(id); p == nil || !samePath(p.Status().Dir, filepath.Join(root, "1.1.0")) {
		t.Fatal("not switched to 1.1.0")
	}
	if item := findItem(t, mgr, id); item.UpdateAvailable || item.PreviousVersion != "1.0.0" || item.PreviousNewer || item.LastError != "" {
		t.Fatalf("catalog after upgrade: %+v", item)
	}
	// Z2：切换时健康检查通过过，进程还没跑也算“已就绪”；改了配置就回到“未检查”，等下一次真正用到时再检查。
	if item := findItem(t, mgr, id); item.State != "已就绪" {
		t.Fatalf("state after upgrade: %q", item.State)
	}
	if err := mgr.UpdateConfig(ctx, id, true, map[string]string{}); err != nil {
		t.Fatal(err)
	}
	if item := findItem(t, mgr, id); item.State != "未检查" {
		t.Fatalf("state after config change: %q", item.State)
	}

	// 回滚失败（健康检查不过）：留在 1.1.0。
	failVersion = "1.0.0"
	if _, err := mgr.Rollback(ctx, id); err == nil {
		t.Fatal("rollback ignored a failing health check")
	}
	if cur, _, _ := st.GetInstalledPlugin(ctx, id); cur.Version != "1.1.0" {
		t.Fatalf("failed rollback switched version: %+v", cur)
	}
	// 回滚到 1.0.0，再回滚一次又回到 1.1.0。
	failVersion = ""
	res, err = mgr.Rollback(ctx, id)
	if err != nil || res.Record.Version != "1.0.0" || res.Record.PreviousVersion != "1.1.0" {
		t.Fatalf("rollback: %+v %v", res, err)
	}
	if p := ext.Get(id); p == nil || !samePath(p.Status().Dir, filepath.Join(root, "1.0.0")) {
		t.Fatal("rollback did not switch the process")
	}
	// Z2：回滚后上一个版本比当前新，插件页据此只给“升级”，不再同时给“回滚到更新的版本”。
	if item := findItem(t, mgr, id); !item.UpdateAvailable || item.LatestVersion != "1.1.0" || item.PreviousVersion != "1.1.0" || !item.PreviousNewer {
		t.Fatalf("catalog after rollback: %+v", item)
	}
	if res, err = mgr.Rollback(ctx, id); err != nil || res.Record.Version != "1.1.0" {
		t.Fatalf("roll forward: %+v %v", res, err)
	}

	// 卸载删掉全部版本目录。
	if err := mgr.Uninstall(ctx, id); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatalf("plugin root kept after uninstall: %v", err)
	}
	if _, err := mgr.Rollback(ctx, id); err == nil {
		t.Fatal("rollback after uninstall")
	}
}

func TestBuiltinFirstStillAppliesToInstallAndRollback(t *testing.T) {
	plugin.MustRegister(plugin.Manifest{Name: "p3_builtin", Kind: plugin.KindStrategy, Label: "P3 内置", Description: "测试用"})
	t.Cleanup(func() { plugin.Unregister("strategy/p3_builtin") })
	h := newFakeHost(t)
	mgr, st, dir := newP3Manager(t, h)
	mgr.probe = func(context.Context, store.InstalledPluginRecord) error { return nil }
	_, signer := testMinisignKey(t)
	publish(t, h, &signer, 1, "p3_builtin", []p3Version{{Version: "1.0.0", Zip: pluginZip(t, "p3_builtin", "1.0.0")}})
	ctx := t.Context()
	src, err := mgr.AddSource(ctx, "x", h.url("/registry.json"), signer.pubLine())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.Install(ctx, InstallRequest{SourceID: src.ID, PluginID: "strategy/p3_builtin"}); err == nil || !strings.Contains(err.Error(), "内置") {
		t.Fatalf("installed over a built-in: %v", err)
	}
	prev := filepath.Join(dir, "plugins", "strategy__p3_builtin", "0.9.0")
	if err := st.SaveInstalledPlugin(ctx, store.InstalledPluginRecord{ID: "strategy/p3_builtin", Version: "1.0.0", InstallDir: filepath.Join(dir, "plugins", "strategy__p3_builtin", "1.0.0"), PreviousDir: prev, PreviousVersion: "0.9.0", Runtime: "binary"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.Rollback(ctx, "strategy/p3_builtin"); err == nil || !strings.Contains(err.Error(), "内置") {
		t.Fatalf("rolled back over a built-in: %v", err)
	}
}

func findItem(t *testing.T, mgr *Manager, id string) MarketItem {
	t.Helper()
	items, _, err := mgr.Catalog(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		if it.ID == id {
			return it
		}
	}
	t.Fatalf("item %s not in catalog", id)
	return MarketItem{}
}

// ---- 旧版单版本目录迁移 ----

func TestLegacySingleDirMigratedOnInit(t *testing.T) {
	mgr, st, dir := newP3Manager(t, nil)
	ctx := t.Context()
	const id = "strategy/demo_legacy"
	root, err := filepath.Abs(filepath.Join(dir, "plugins", "strategy__demo_legacy"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "lib"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"plugin.json":  `{"name":"demo_legacy","kind":"strategy","version":"0.3.0","runtime":"binary","entry":"plugin"}`,
		"plugin":       "binary",
		"lib/data.txt": "keep me",
	} {
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(name)), []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.SaveInstalledPlugin(ctx, store.InstalledPluginRecord{ID: id, SourceID: "src-x", Version: "0.3.0", InstallDir: root,
		Runtime: "binary", Command: []string{filepath.Join(root, "plugin")}, Enabled: true}, time.Now()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ext.Uninstall(id) })
	if err := mgr.Init(ctx); err != nil {
		t.Fatal(err)
	}
	rec, _, _ := st.GetInstalledPlugin(ctx, id)
	want := filepath.Join(root, "0.3.0")
	if !samePath(rec.InstallDir, want) || len(rec.Command) != 1 || !samePath(rec.Command[0], filepath.Join(want, "plugin")) {
		t.Fatalf("legacy record not migrated: %+v", rec)
	}
	if b, err := os.ReadFile(filepath.Join(want, "lib", "data.txt")); err != nil || string(b) != "keep me" {
		t.Fatalf("legacy files not moved: %q %v", b, err)
	}
	if p := ext.Get(id); p == nil || !samePath(p.Status().Dir, want) {
		t.Fatal("migrated plugin not mounted from the version dir")
	}
	// 再次启动不会重复迁移。
	if err := mgr.Init(ctx); err != nil {
		t.Fatal(err)
	}
	if rec2, _, _ := st.GetInstalledPlugin(ctx, id); !samePath(rec2.InstallDir, want) {
		t.Fatalf("second init moved the plugin again: %+v", rec2)
	}
}

// ---- 纯函数 ----

func TestCheckStaticELF(t *testing.T) {
	if err := checkStaticELF(bytes.NewReader(staticELF(elf.EM_AARCH64, false)), "arm64"); err != nil {
		t.Fatalf("static arm64: %v", err)
	}
	if err := checkStaticELF(bytes.NewReader(staticELF(elf.EM_X86_64, false)), "amd64"); err != nil {
		t.Fatalf("static amd64: %v", err)
	}
	if err := checkStaticELF(bytes.NewReader(staticELF(elf.EM_AARCH64, true)), "arm64"); err == nil || !strings.Contains(err.Error(), "静态") {
		t.Fatalf("dynamic binary accepted: %v", err)
	}
	if err := checkStaticELF(bytes.NewReader(staticELF(elf.EM_X86_64, false)), "arm64"); err == nil || !strings.Contains(err.Error(), "架构") {
		t.Fatalf("wrong arch accepted: %v", err)
	}
	if err := checkStaticELF(bytes.NewReader([]byte("#!/bin/sh\necho hi\n")), "amd64"); err == nil {
		t.Fatal("shell script accepted")
	}
}

func TestVersionDirNameAndPrune(t *testing.T) {
	for in, want := range map[string]string{"1.2.3": "1.2.3", "v0.1.0-rc.1+build": "v0.1.0-rc.1+build"} {
		if got := versionDirName(in); got != want {
			t.Fatalf("versionDirName(%q) = %q", in, got)
		}
	}
	for _, bad := range []string{"../x", "..", ".hidden", "a/b", `a\b`, "", strings.Repeat("9", 80)} {
		if got := versionDirName(bad); !strings.HasPrefix(got, "v-") || strings.ContainsAny(got, `/\`) {
			t.Fatalf("versionDirName(%q) = %q", bad, got)
		}
	}
	root := t.TempDir()
	now := time.Now()
	for i, v := range []string{"1.0.0", "1.1.0", "1.2.0", "1.3.0", "1.4.0"} {
		p := filepath.Join(root, v)
		if err := os.Mkdir(p, 0o755); err != nil {
			t.Fatal(err)
		}
		mt := now.Add(time.Duration(i) * time.Minute)
		_ = os.Chtimes(p, mt, mt)
	}
	// 当前 1.4.0、回滚目标 1.0.0（最旧），另外只留最新的 1 个（1.3.0）。
	pruneVersions(root, filepath.Join(root, "1.4.0"), filepath.Join(root, "1.0.0"))
	var left []string
	entries, _ := os.ReadDir(root)
	for _, e := range entries {
		left = append(left, e.Name())
	}
	if strings.Join(left, ",") != "1.0.0,1.3.0,1.4.0" {
		t.Fatalf("pruned to %v", left)
	}
	if d := newVersionDir(root, "1.4.0", filepath.Join(root, "1.4.0")); samePath(d, filepath.Join(root, "1.4.0")) || !strings.HasPrefix(filepath.Base(d), "1.4.0-r") {
		t.Fatalf("newVersionDir reused the current dir: %s", d)
	}
}

func TestCompareVersionsAndRegistryNormalization(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want int
	}{{"1.10.0", "1.9.0", 1}, {"v1.0.0", "1.0.0", 0}, {"1.0.0-rc.1", "1.0.0", -1}, {"1.0.0-rc.2", "1.0.0-rc.10", -1}, {"1.0.0", "registry", 1}} {
		if got := compareVersions(c.a, c.b); got != c.want {
			t.Fatalf("compareVersions(%s,%s) = %d", c.a, c.b, got)
		}
	}
	idx, err := parseRegistry([]byte(`{"schema":1,"plugins":[{"name":"a","kind":"strategy","version":"0.2.0","protocolVersion":1,"downloads":{"linux/arm64":{"url":"https://x/a.zip","sha256":"00"}}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	vs := idx.Plugins[0].AllVersions()
	if len(vs) != 1 || vs[0].Version != "0.2.0" || vs[0].ProtocolVersion != 1 || vs[0].Downloads["linux/arm64"].URL == "" {
		t.Fatalf("schema 1 normalization: %+v", vs)
	}
	idx, err = parseRegistry([]byte(`{"schema":2,"serial":3,"plugins":[{"name":"a","kind":"strategy","protocolVersion":2,"versions":[{"version":"0.9.0"},{"version":"0.10.0","protocolVersion":1}]}]}`))
	if err != nil || idx.Serial != 3 {
		t.Fatal(err)
	}
	vs = idx.Plugins[0].AllVersions()
	if vs[0].Version != "0.10.0" || vs[0].ProtocolVersion != 1 || vs[1].ProtocolVersion != 2 {
		t.Fatalf("schema 2 normalization: %+v", vs)
	}
	if _, err := parseRegistry([]byte(`{"schema":3}`)); err == nil {
		t.Fatal("schema 3 accepted")
	}
}

// ---- 真实健康检查：把测试二进制当插件进程启动 ----

// TestHelperP3Plugin 不是真正的测试：probeHealth 把测试二进制当作插件进程启动（GO_P3_HELPER=1），
// 按 initialize 下发的配置 health 决定 health.check 的回应。
func TestHelperP3Plugin(t *testing.T) {
	if os.Getenv("GO_P3_HELPER") != "1" {
		t.Skip("helper process")
	}
	in := bufio.NewScanner(os.Stdin)
	mode := ""
	for in.Scan() {
		var req struct {
			ID     int64           `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		_ = json.Unmarshal(in.Bytes(), &req)
		resp := map[string]any{"jsonrpc": "2.0", "id": req.ID}
		switch req.Method {
		case "initialize":
			var p struct {
				Config map[string]string `json:"config"`
			}
			_ = json.Unmarshal(req.Params, &p)
			mode = p.Config["health"]
			if mode == "initfail" {
				resp["error"] = map[string]any{"code": -32000, "message": "初始化失败：缺少依赖"}
			} else {
				resp["result"] = map[string]any{}
			}
		case "health.check":
			switch mode {
			case "crash":
				os.Exit(3)
			case "missing":
				resp["error"] = map[string]any{"code": -32601, "message": "method not found"}
			case "notconfigured":
				resp["error"] = map[string]any{"code": -32001, "message": "未配置"}
			case "internal":
				resp["error"] = map[string]any{"code": -32603, "message": "插件内部错误"}
			case "upstream":
				resp["error"] = map[string]any{"code": -32003, "message": "上游不可用"}
			default:
				resp["result"] = map[string]any{"status": mode, "message": "自检：" + mode}
			}
		case "shutdown":
			resp["result"] = map[string]any{}
		default:
			resp["error"] = map[string]any{"code": -32601, "message": "unknown"}
		}
		b, _ := json.Marshal(resp)
		fmt.Println(string(b))
		if req.Method == "shutdown" {
			os.Exit(0)
		}
	}
	os.Exit(0)
}

func TestProbeHealthRunsPluginProcess(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "plugin.json"), []byte(`{"name":"probe_p3","kind":"strategy","version":"1"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	spec := ext.Spec{Dir: dir, Command: []string{os.Args[0], "-test.run=^TestHelperP3Plugin$"}, Timeout: 10 * time.Second, Env: []string{"GO_P3_HELPER=1"}}
	// 任何业务错误码都说明进程已经起来并完成握手，算通过；initialize 失败、崩溃、自报 down 不通过。
	for mode, pass := range map[string]bool{"ok": true, "degraded": true, "not_configured": true, "missing": true, "notconfigured": true, "upstream": true, "internal": true, "down": false, "crash": false, "initfail": false} {
		err := probeHealth(t.Context(), spec, map[string]string{"health": mode})
		if (err == nil) != pass {
			t.Fatalf("mode %s: pass=%v err=%v", mode, pass, err)
		}
	}
	bad := spec
	bad.Command = []string{filepath.Join(dir, "does-not-exist")}
	if err := probeHealth(t.Context(), bad, nil); err == nil {
		t.Fatal("probe passed for a missing executable")
	}
}

func TestTrustedCommentMustMatchIndex(t *testing.T) {
	idx := RegistryIndex{Serial: 7}
	for comment, ok := range map[string]bool{
		"schema:2 id:official serial:7 updatedAt:2026-12-17T08:00:00Z file:registry.json": true,
		"serial:7":                             true,
		"timestamp:1 file:registry.json":       true,
		"任意说明":                                 true,
		"schema:2 serial:6 file:registry.json": false,
		"serial:7 file:plugin.zip":             false,
	} {
		if err := checkTrustedComment(comment, idx); (err == nil) != ok {
			t.Fatalf("%q: ok=%v err=%v", comment, ok, err)
		}
	}
	// 端到端：签名注释里的 serial 与索引不符时刷新被拒绝。
	h := newFakeHost(t)
	mgr, _, _ := newP3Manager(t, h)
	pub, signer := testMinisignKey(t)
	mgr.officialURL = h.url("/registry.json")
	mgr.officialKeys = []MinisignPublicKey{pub}
	if err := mgr.Init(t.Context()); err != nil {
		t.Fatal(err)
	}
	raw := publish(t, h, &signer, 4, "demo_tc", nil)
	h.put("/registry.json.minisig", signer.sign(raw, "schema:2 id:official serial:5 file:registry.json"))
	if _, err := mgr.RefreshSource(t.Context(), OfficialSourceID); err == nil || !strings.Contains(err.Error(), "serial") {
		t.Fatalf("mismatched trusted comment accepted: %v", err)
	}
}
