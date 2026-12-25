// Package pmarket 实现插件市场（Registry）与插件生命周期管理：
// 支持拉取官方插件源与任意符合 Registry v1 标准的第三方 Git 仓库 / HTTPS 插件源，
// 并统一完成插件的浏览、安装、Go/Python/原生二进制构建挂载、配置更新、在线升级与卸载。
package pmarket

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"market-thermometer/internal/plugin"
	"market-thermometer/internal/plugin/ext"
	"market-thermometer/internal/store"
)

// RegistryIndex 是插件源仓库根目录下的 registry.json 标准结构。
type RegistryIndex struct {
	Schema      int             `json:"schema"`
	ID          string          `json:"id"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	UpdatedAt   string          `json:"updatedAt"`
	Serial      int64           `json:"serial,omitempty"` // v2：每次发布递增，宿主拒绝更旧的索引（防回放）
	Plugins     []RegistryEntry `json:"plugins"`
}

type DownloadSpec struct {
	URL    string `json:"url"`
	SHA256 string `json:"sha256,omitempty"`
}

type RegistryEntry struct {
	ID          string                  `json:"id"` // kind/name
	Name        string                  `json:"name"`
	Kind        plugin.Kind             `json:"kind"`
	Version     string                  `json:"version"`
	Label       string                  `json:"label"`
	Author      string                  `json:"author,omitempty"`
	Category    string                  `json:"category,omitempty"`
	UIModule    string                  `json:"uiModule,omitempty"`
	Icon        string                  `json:"icon,omitempty"`
	Tags        []string                `json:"tags,omitempty"`
	Recommended bool                    `json:"recommended,omitempty"`
	Runtime     string                  `json:"runtime"` // go | python | binary
	Path        string                  `json:"path,omitempty"`
	Description string                  `json:"description,omitempty"`
	Downloads   map[string]DownloadSpec `json:"downloads,omitempty"` // "windows/amd64" -> spec（schema 1）
	// MinHostVersion / ProtocolVersion：schema 1 平铺写法；schema 2 写在 versions 里（版本级缺省沿用插件级）。
	MinHostVersion  string            `json:"minHostVersion,omitempty"`
	ProtocolVersion int               `json:"protocolVersion,omitempty"`
	Versions        []RegistryVersion `json:"versions,omitempty"` // schema 2：最近若干个版本，供升级与回滚
}

// VersionOption 是插件页“安装指定版本”下拉里的一项。
type VersionOption struct {
	Version    string `json:"version"`
	ReleasedAt string `json:"releasedAt,omitempty"`
	Compatible bool   `json:"compatible"`
	Reason     string `json:"reason,omitempty"` // 装不了的白话原因
}

func (e *RegistryEntry) NormalizedID() string {
	if e.ID != "" && strings.Contains(e.ID, "/") {
		return e.ID
	}
	return string(e.Kind) + "/" + e.Name
}

// MarketItem 是返回给前端插件市场与已安装列表的聚合视图项。
type MarketItem struct {
	ID              string             `json:"id"`
	Name            string             `json:"name"`
	Kind            plugin.Kind        `json:"kind"`
	KindLabel       string             `json:"kindLabel"`
	Label           string             `json:"label"`
	Description     string             `json:"description"`
	Author          string             `json:"author,omitempty"`
	Category        string             `json:"category,omitempty"`
	UIModule        string             `json:"uiModule,omitempty"`
	Icon            string             `json:"icon,omitempty"`
	Tags            []string           `json:"tags,omitempty"`
	Recommended     bool               `json:"recommended,omitempty"`
	Runtime         string             `json:"runtime"`
	SourceID        string             `json:"sourceId"`
	SourceName      string             `json:"sourceName"`
	Installed       bool               `json:"installed"`
	Version         string             `json:"version"`
	LatestVersion   string             `json:"latestVersion,omitempty"`
	UpdateAvailable bool               `json:"updateAvailable"`
	Enabled         bool               `json:"enabled"`
	State           string             `json:"state"`
	Editable        bool               `json:"editable"`
	Testable        bool               `json:"testable"`
	Uninstallable   bool               `json:"uninstallable"`
	Metrics         []plugin.MetricDef `json:"metrics,omitempty"`
	Capabilities    []string           `json:"capabilities,omitempty"`
	Config          []plugin.Field     `json:"config,omitempty"`
	Values          map[string]string  `json:"values,omitempty"`
	Process         *ext.Status        `json:"process,omitempty"`
	// P3：来源签名状态（official / pinned / unsigned / local）、可回滚的上一个版本、可安装版本列表与最近一次安装失败原因。
	Signature       string `json:"signature,omitempty"`
	PreviousVersion string `json:"previousVersion,omitempty"`
	// PreviousNewer：上一个版本比当前版本新（刚回滚过）。这时插件页优先给“升级”，没有可升级版本时才写“切回”。
	PreviousNewer bool            `json:"previousNewer,omitempty"`
	Versions      []VersionOption `json:"versions,omitempty"`
	Incompatible  string          `json:"incompatible,omitempty"` // 没有任何可安装版本时的原因
	LastError     string          `json:"lastError,omitempty"`
	// Setup：插件还不能工作、要先填设置时的白话说明（必填项为空，或插件报告未配置）；为空表示不需要。
	Setup string `json:"setup,omitempty"`
}

type Manager struct {
	mu         sync.Mutex
	store      *store.Store
	baseDir    string // 默认 data/plugins
	cacheDir   string // 默认 data/plugin-cache
	httpClient func() *http.Client
	proxyAddr  func() string
	onReload   func(ctx context.Context) error

	officialURL  string              // 官方源索引地址（测试可替换）
	officialKeys []MinisignPublicKey // 官方源信任公钥（测试可替换）
	// probe 在切换到新版本之前启动插件做一次健康检查；测试可替换。
	probe func(ctx context.Context, rec store.InstalledPluginRecord) error

	errMu   sync.Mutex
	lastErr map[string]string // 插件 ID → 最近一次安装 / 升级 / 回滚失败的原因（只在内存里）
	// setup：安装 / 升级时健康检查报告 not_configured 的说明（插件 ID → 说明，只在内存里）。
	// 装好后插件按需懒启动，进程还没跑过时插件中心靠它提示“填写设置后启用”，而不是显示“已就绪”。
	setup map[string]string
	// checked：安装 / 升级 / 回滚时的健康检查通过过（插件 ID，只在内存里；改配置或卸载时清掉）。
	// 进程还没跑过时，靠它区分“已就绪”和“未检查”。
	checked map[string]bool
}

func NewManager(st *store.Store, dataDir string, httpFn func() *http.Client, proxyFn func() string) *Manager {
	if dataDir == "" || dataDir == "." || dataDir == ":memory:" {
		dataDir = "data"
	}
	m := &Manager{
		store:        st,
		baseDir:      filepath.Join(dataDir, "plugins"),
		cacheDir:     filepath.Join(dataDir, "plugin-cache"),
		httpClient:   httpFn,
		proxyAddr:    proxyFn,
		officialURL:  OfficialRegistryURL,
		officialKeys: OfficialPublicKeys(),
		lastErr:      map[string]string{},
		setup:        map[string]string{},
		checked:      map[string]bool{},
	}
	m.probe = func(ctx context.Context, rec store.InstalledPluginRecord) error {
		spec, cfg := m.processSpec(rec)
		res, err := probeHealthReport(ctx, spec, cfg)
		if err == nil {
			var fields []plugin.Field
			if mf, merr := readManifest(rec.InstallDir); merr == nil {
				fields = mf.Config
			}
			m.setSetupHint(rec.ID, notConfiguredHint(res, fields, rec.Config))
		}
		return err
	}
	return m
}

func (m *Manager) setLastErr(id string, err error) {
	err = m.ScrubErr(context.Background(), id, err) // 会显示在插件页：抹掉配置里的密钥值
	m.errMu.Lock()
	defer m.errMu.Unlock()
	if err == nil {
		delete(m.lastErr, id)
	} else {
		m.lastErr[id] = err.Error()
	}
}

func (m *Manager) getLastErr(id string) string {
	m.errMu.Lock()
	defer m.errMu.Unlock()
	return m.lastErr[id]
}

func (m *Manager) setSetupHint(id, hint string) {
	m.errMu.Lock()
	defer m.errMu.Unlock()
	if hint == "" {
		delete(m.setup, id)
	} else {
		m.setup[id] = hint
	}
}

func (m *Manager) setChecked(id string, ok bool) {
	m.errMu.Lock()
	defer m.errMu.Unlock()
	if ok {
		m.checked[id] = true
	} else {
		delete(m.checked, id)
	}
}

func (m *Manager) isChecked(id string) bool {
	m.errMu.Lock()
	defer m.errMu.Unlock()
	return m.checked[id]
}

func (m *Manager) getSetupHint(id string) string {
	m.errMu.Lock()
	defer m.errMu.Unlock()
	return m.setup[id]
}

func (m *Manager) SetReloadHook(fn func(ctx context.Context) error) {
	m.onReload = fn
}

// Init 挂载已经安装的插件。插件源和新安装由管理员显式配置。
func (m *Manager) Init(ctx context.Context) error {
	if err := os.MkdirAll(m.baseDir, 0o755); err != nil {
		return err
	}
	if err := os.MkdirAll(m.cacheDir, 0o755); err != nil {
		return err
	}
	if err := m.ensureOfficialSource(ctx); err != nil {
		return err
	}
	installed, err := m.store.ListInstalledPlugins(ctx)
	if err != nil {
		return err
	}
	for _, rec := range installed {
		// RN5：同名插件是内置源时按「内置优先」跳过，打印说明性日志而非挂载失败。
		kind, name, _ := strings.Cut(rec.ID, "/")
		if mf, ok := plugin.Get(plugin.Kind(kind), name); ok && mf.Builtin {
			log.Printf("pmarket: 内置源优先，跳过外部插件 %s", rec.ID)
			continue
		}
		// P3：旧版单版本目录迁到按版本存放；失败时按旧目录继续挂载（兼容读取）。
		if migrated, merr := m.migrateLegacyDir(ctx, rec); merr != nil {
			log.Printf("pmarket: 插件 %s 仍按旧目录挂载：%v", rec.ID, merr)
		} else {
			rec = migrated
		}
		if err := m.mountInstalled(rec); err != nil {
			log.Printf("pmarket: 挂载已安装插件 %s 失败: %v", rec.ID, err)
		}
	}
	return nil
}

// ensureOfficialSource 登记内置官方源（不可删除）。只登记、不联网：索引在管理员点“检查更新”时才拉取。
// 地址与内置值不一致时（旧版本留下的记录）改回内置地址，并清空旧缓存。
func (m *Manager) ensureOfficialSource(ctx context.Context) error {
	srcs, err := m.store.ListPluginSources(ctx)
	if err != nil {
		return err
	}
	for _, s := range srcs {
		if s.ID != OfficialSourceID {
			continue
		}
		if s.URL == m.officialURL && s.Builtin {
			return nil
		}
		if err := m.store.ResetPluginSourceCache(ctx, s.ID); err != nil {
			return err
		}
		break
	}
	return m.store.SavePluginSource(ctx, store.PluginSourceRecord{ID: OfficialSourceID, Name: OfficialSourceName, URL: m.officialURL, Builtin: true})
}

func isLocalDir(u string) bool {
	if strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://") || strings.HasPrefix(u, "git@") {
		return false
	}
	st, err := os.Stat(u)
	return err == nil && st.IsDir()
}

func validateHTTPS(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		return nil, errors.New("插件源与下载地址须使用 HTTPS，且不得包含登录凭据")
	}
	return u, nil
}

// AddSource 新增一个 HTTPS Git 仓库或 HTTPS 插件索引。pubkey 可选：填了就固定下来，之后该源的索引必须由它签名。
func (m *Manager) AddSource(ctx context.Context, name, rawURL, pubkey string) (store.PluginSourceRecord, error) {
	rawURL = strings.TrimSpace(rawURL)
	if _, err := validateHTTPS(rawURL); err != nil {
		return store.PluginSourceRecord{}, err
	}
	if rawURL == m.officialURL {
		return store.PluginSourceRecord{}, errors.New("官方插件源已内置，不用再添加")
	}
	// 同一地址再加一次会覆盖已有记录：不填公钥就绕过了已固定的公钥，填别的公钥就换掉了它。一律要求先移除。
	srcs, err := m.store.ListPluginSources(ctx)
	if err != nil {
		return store.PluginSourceRecord{}, err
	}
	for _, s := range srcs {
		if s.ID == sourceIDFor(rawURL) || s.URL == rawURL {
			return store.PluginSourceRecord{}, errors.New("该插件源已经添加过；要更换公钥请先移除再添加")
		}
	}
	pin := ""
	if strings.TrimSpace(pubkey) != "" {
		k, err := ParseMinisignPublicKey(pubkey)
		if err != nil {
			return store.PluginSourceRecord{}, fmt.Errorf("公钥无效：%w", err)
		}
		pin = encodeMinisignPublicKey(k)
	}
	return m.addSource(ctx, name, rawURL, pin)
}

// AddLocalSource 供 CLI 登记由管理员明确指定的本地插件目录。
func (m *Manager) AddLocalSource(ctx context.Context, name, dir string) (store.PluginSourceRecord, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" || !isLocalDir(dir) {
		return store.PluginSourceRecord{}, errors.New("本地插件源须为存在的目录")
	}
	path, err := filepath.Abs(dir)
	if err != nil {
		return store.PluginSourceRecord{}, err
	}
	return m.addSource(ctx, name, path, "")
}

func sourceIDFor(rawURL string) string {
	h := sha256.Sum256([]byte(rawURL))
	return "src-" + hex.EncodeToString(h[:4])
}

func (m *Manager) addSource(ctx context.Context, name, rawURL, pubkey string) (store.PluginSourceRecord, error) {
	id := sourceIDFor(rawURL)
	rec := store.PluginSourceRecord{
		ID:      id,
		Name:    strings.TrimSpace(name),
		URL:     rawURL,
		Builtin: false,
		PubKey:  pubkey,
	}
	idx, rawBytes, signed, err := m.fetchRegistry(ctx, rec)
	if err != nil {
		return rec, fmt.Errorf("无法读取插件源索引 registry.json：%w", err)
	}
	if rec.Name == "" {
		rec.Name = idx.Name
	}
	if rec.Name == "" {
		rec.Name = id
	}
	rec.CachedJSON = string(rawBytes)
	rec.Signed = signed
	if signed {
		rec.Serial = idx.Serial
	}
	rec.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	if err := m.store.SavePluginSource(ctx, rec); err != nil {
		return rec, err
	}
	m.decorateSource(&rec)
	return rec, nil
}

// decorateSource 补上只用于展示的字段（公钥 keyID）。
func (m *Manager) decorateSource(s *store.PluginSourceRecord) {
	switch {
	case m.isOfficial(*s):
		if len(m.officialKeys) > 0 {
			ids := make([]string, 0, len(m.officialKeys))
			for _, k := range m.officialKeys {
				ids = append(ids, k.KeyIDHex())
			}
			s.KeyID = strings.Join(ids, ", ")
		}
	case s.PubKey != "":
		if k, err := ParseMinisignPublicKey(s.PubKey); err == nil {
			s.KeyID = k.KeyIDHex()
		}
	}
}

func (m *Manager) RemoveSource(ctx context.Context, id string) error {
	if id == OfficialSourceID {
		return errors.New("官方插件源不可删除")
	}
	_ = os.RemoveAll(filepath.Join(m.cacheDir, "sources", safeDirName(id)))
	return m.store.DeletePluginSource(ctx, id)
}

func (m *Manager) RefreshAllSources(ctx context.Context) error {
	srcs, err := m.store.ListPluginSources(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, s := range srcs {
		if _, rerr := m.RefreshSource(ctx, s.ID); rerr != nil {
			errs = append(errs, fmt.Errorf("%s: %w", s.Name, rerr))
		}
	}
	return errors.Join(errs...)
}

func (m *Manager) RefreshSource(ctx context.Context, id string) (RegistryIndex, error) {
	srcs, err := m.store.ListPluginSources(ctx)
	if err != nil {
		return RegistryIndex{}, err
	}
	var target *store.PluginSourceRecord
	for i := range srcs {
		if srcs[i].ID == id {
			target = &srcs[i]
			break
		}
	}
	if target == nil {
		return RegistryIndex{}, fmt.Errorf("插件源 %q 不存在", id)
	}
	idx, rawBytes, signed, err := m.fetchRegistry(ctx, *target)
	if err != nil {
		return RegistryIndex{}, err
	}
	before := *target
	target.CachedJSON = string(rawBytes)
	target.Signed = signed
	if signed {
		target.Serial = idx.Serial
	}
	target.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	if target.Name == "" && idx.Name != "" {
		target.Name = idx.Name
	}
	return idx, m.store.RefreshPluginSource(ctx, before, *target)
}

// fetchRegistry 拉取 registry.json 与同目录的 registry.json.minisig，并按该源的信任设置验签、检查 serial。
// 返回的 raw 就是验过签的那份字节，调用方原样写进缓存。
func (m *Manager) fetchRegistry(ctx context.Context, src store.PluginSourceRecord) (RegistryIndex, []byte, bool, error) {
	var raw, sig []byte
	var err, sigErr error
	u := strings.TrimSpace(src.URL)

	if isLocalDir(u) {
		raw, err = os.ReadFile(filepath.Join(u, "registry.json"))
		sig, sigErr = os.ReadFile(filepath.Join(u, "registry.json.minisig"))
	} else {
		parsed, parseErr := validateHTTPS(u)
		if parseErr != nil {
			return RegistryIndex{}, nil, false, parseErr
		}
		if strings.HasSuffix(strings.ToLower(parsed.Path), "/registry.json") {
			raw, err = m.httpGet(ctx, u)
			if err == nil {
				if _, required, _ := m.trustKeys(src); required {
					sig, sigErr = m.httpGet(ctx, u+".minisig")
				}
			}
		} else {
			repoDir, gerr := m.syncGitRepo(ctx, src.ID, u)
			if gerr != nil {
				return RegistryIndex{}, nil, false, gerr
			}
			raw, err = os.ReadFile(filepath.Join(repoDir, "registry.json"))
			sig, sigErr = os.ReadFile(filepath.Join(repoDir, "registry.json.minisig"))
		}
	}
	if err != nil {
		return RegistryIndex{}, nil, false, err
	}
	idx, signed, err := m.verifyRegistry(src, raw, sig, sigErr)
	if err != nil {
		return RegistryIndex{}, nil, false, err
	}
	return idx, raw, signed, nil
}

func (m *Manager) syncGitRepo(ctx context.Context, sourceID, repoURL string) (string, error) {
	if _, err := validateHTTPS(repoURL); err != nil {
		return "", err
	}
	dest := filepath.Join(m.cacheDir, "sources", safeDirName(sourceID))
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return "", err
	}
	gitBin, err := exec.LookPath("git")
	if err != nil {
		return "", errors.New("未找到本机 git 命令，无法拉取 Git 插件仓库")
	}
	env := os.Environ()
	if m.proxyAddr != nil {
		if p := m.proxyAddr(); p != "" {
			env = append(env, "HTTPS_PROXY="+p, "HTTP_PROXY="+p)
		}
	}
	gitOpts := []string{"-c", "protocol.allow=never", "-c", "protocol.https.allow=always", "-c", "http.followRedirects=false"}
	if _, serr := os.Stat(filepath.Join(dest, ".git")); serr == nil {
		cmd := exec.CommandContext(ctx, gitBin, append(gitOpts, "-C", dest, "pull", "--ff-only")...)
		cmd.Env = env
		if out, err := cmd.CombinedOutput(); err != nil {
			log.Printf("pmarket: git pull %s 警告: %v (%s)", repoURL, err, strings.TrimSpace(string(out)))
		}
		return dest, nil
	}
	_ = os.RemoveAll(dest)
	cmd := exec.CommandContext(ctx, gitBin, append(gitOpts, "clone", "--depth", "1", "--", repoURL, dest)...)
	cmd.Env = env
	if out, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("git clone 失败: %s", strings.TrimSpace(string(out)))
	}
	return dest, nil
}

func (m *Manager) httpGet(ctx context.Context, targetURL string) ([]byte, error) {
	if _, err := validateHTTPS(targetURL); err != nil {
		return nil, err
	}
	var c *http.Client
	if m.httpClient != nil {
		c = m.httpClient()
	}
	if c == nil {
		c = &http.Client{Timeout: 60 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, err
	}
	client := *c
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if _, err := validateHTTPS(req.URL.String()); err != nil {
			return err
		}
		if c.CheckRedirect != nil {
			return c.CheckRedirect(req, via)
		}
		if len(via) >= 10 {
			return errors.New("HTTPS 重定向次数过多")
		}
		return nil
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	if resp.ContentLength > maxDownloadBytes {
		return nil, fmt.Errorf("下载内容超过 %d MiB", maxDownloadBytes>>20)
	}
	return readLimited(resp.Body, maxDownloadBytes, "下载")
}

const (
	maxDownloadBytes    = 64 << 20
	maxExtractFileBytes = 64 << 20
)

func readLimited(r io.Reader, limit int64, stage string) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(r, limit+1))
	if int64(len(raw)) > limit {
		return nil, fmt.Errorf("%s内容超过 %d MiB", stage, limit>>20)
	}
	return raw, err
}

// InstallRequest 描述一次安装 / 升级 / 安装指定版本。
type InstallRequest struct {
	SourceID      string // 为空时在全部插件源里找
	PluginID      string // kind/name
	Version       string // 为空时安装最新的可安装版本
	AllowUnsigned bool   // 来源未签名时须由管理员二次确认
}

// InstallResult 是安装结果：Previous 为切换前的版本（全新安装时为空）。
type InstallResult struct {
	Record    store.InstalledPluginRecord
	Previous  string
	Signature string
}

// Install 从指定插件源安装或在线升级一个插件，并在成功后热重载运行时。
// 新版本装到独立的版本目录，健康检查通过后才切换；不通过就留在当前版本。不做自动升级。
func (m *Manager) Install(ctx context.Context, req InstallRequest) (InstallResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	srcs, err := m.store.ListPluginSources(ctx)
	if err != nil {
		return InstallResult{}, err
	}
	var chosenSrc *store.PluginSourceRecord
	var chosenEntry *RegistryEntry
	for i := range srcs {
		s := &srcs[i]
		if req.SourceID != "" && s.ID != req.SourceID {
			continue
		}
		if s.CachedJSON == "" {
			_, _ = m.RefreshSource(ctx, s.ID)
			refreshed, _ := m.store.ListPluginSources(ctx)
			for k := range refreshed {
				if refreshed[k].ID == s.ID {
					*s = refreshed[k]
				}
			}
		}
		var idx RegistryIndex
		if json.Unmarshal([]byte(s.CachedJSON), &idx) != nil {
			continue
		}
		for j := range idx.Plugins {
			if idx.Plugins[j].NormalizedID() == req.PluginID {
				chosenSrc = s
				chosenEntry = &idx.Plugins[j]
				break
			}
		}
		if chosenEntry != nil {
			break
		}
	}
	if chosenSrc == nil || chosenEntry == nil {
		return InstallResult{}, fmt.Errorf("在插件源中未找到插件 %q", req.PluginID)
	}
	sigState := m.signatureState(*chosenSrc)
	if (sigState == SigUnsigned || sigState == SigLocal) && !req.AllowUnsigned {
		return InstallResult{Signature: sigState}, ErrUnsignedNeedsConfirm
	}
	ver, err := m.pickVersion(*chosenEntry, req.Version, isLocalDir(chosenSrc.URL))
	if err != nil {
		m.setLastErr(req.PluginID, err)
		return InstallResult{Signature: sigState}, err
	}
	res, err := m.installInternal(ctx, *chosenSrc, *chosenEntry, ver, true)
	res.Signature = sigState
	m.setLastErr(req.PluginID, err)
	return res, err
}

func (m *Manager) installInternal(ctx context.Context, src store.PluginSourceRecord, entry RegistryEntry, ver RegistryVersion, triggerReload bool) (InstallResult, error) {
	id := entry.NormalizedID()
	kind, name, _ := strings.Cut(id, "/")
	if err := plugin.ValidateID(plugin.Kind(kind), name); err != nil {
		return InstallResult{}, fmt.Errorf("插件 ID 不合法：%w", err)
	}
	if builtin, ok := plugin.Get(plugin.Kind(kind), name); ok && builtin.Builtin {
		return InstallResult{}, fmt.Errorf("插件 %s 与内置插件重名", id)
	}
	existing, hasExisting, err := m.store.GetInstalledPlugin(ctx, id)
	if err != nil {
		return InstallResult{}, err
	}
	local := isLocalDir(src.URL)
	if !local {
		if _, err := validateHTTPS(src.URL); err != nil {
			return InstallResult{}, err
		}
	}
	root, err := m.pluginRoot(id)
	if err != nil {
		return InstallResult{}, err
	}
	if hasExisting && samePath(existing.InstallDir, root) {
		// 旧版单版本目录启动时没能迁移（例如 Windows 下文件被占用）：先停进程再迁一次，迁不动就不升级，免得新旧文件混在一起。
		if p := ext.Get(id); p != nil {
			p.Close()
		}
		migrated, merr := m.migrateLegacyDir(ctx, existing)
		if merr != nil || samePath(migrated.InstallDir, root) {
			return InstallResult{}, fmt.Errorf("旧插件目录无法迁移到按版本存放的布局，已取消升级：%v", merr)
		}
		existing = migrated
		_ = m.mountInstalled(existing)
	}

	stageDir := root + ".staging"
	_ = os.RemoveAll(stageDir)
	if err := os.MkdirAll(stageDir, 0o755); err != nil {
		return InstallResult{}, err
	}
	defer os.RemoveAll(stageDir)

	if dl, hasDL := ver.Downloads[platformKey()]; hasDL && dl.URL != "" {
		// 1. 优先使用预编译二进制压缩包（SHA256 来自验过签的索引）
		if err := m.downloadAndExtract(ctx, dl, stageDir); err != nil {
			return InstallResult{}, err
		}
	} else {
		if !local {
			return InstallResult{}, errors.New("远程插件必须提供当前平台的 HTTPS 安装包和 SHA256 校验和")
		}
		// 2. 从 CLI 登记的本地目录复制插件源码并构建。
		repoRoot := src.URL
		subPath := filepath.FromSlash(strings.TrimPrefix(entry.Path, "/"))
		srcPluginDir := filepath.Join(repoRoot, subPath)
		if !isSubPath(repoRoot, srcPluginDir) {
			return InstallResult{}, errors.New("插件源路径不合法（越界访问）")
		}
		if err := copyDir(srcPluginDir, stageDir); err != nil {
			return InstallResult{}, fmt.Errorf("复制插件文件失败: %w", err)
		}
		if entry.Runtime == "go" {
			binName := "plugin"
			if runtime.GOOS == "windows" {
				binName = "plugin.exe"
			}
			outBin := filepath.Join(stageDir, binName)
			if err := buildGoPlugin(ctx, repoRoot, srcPluginDir, outBin); err != nil {
				return InstallResult{}, err
			}
			// 编译完成后移除安装目录中的 .go 源码文件，避免在主仓根目录执行 go vet/test ./... 时误扫描无 go.mod 的插件运行目录
			if entries, rerr := os.ReadDir(stageDir); rerr == nil {
				for _, de := range entries {
					if !de.IsDir() && strings.HasSuffix(de.Name(), ".go") {
						_ = os.Remove(filepath.Join(stageDir, de.Name()))
					}
				}
			}
		}
	}

	// 读取并校验清单 plugin.json：ID、类型、版本都要与索引一致。
	mf, err := readManifest(stageDir)
	if err != nil {
		return InstallResult{}, err
	}
	if mf.ID() != id {
		return InstallResult{}, fmt.Errorf("插件清单 ID %q 与索引 %q 不一致", mf.ID(), id)
	}
	if entry.Kind != "" && mf.Kind != entry.Kind {
		return InstallResult{}, fmt.Errorf("插件清单类型 %q 与索引 %q 不一致", mf.Kind, entry.Kind)
	}
	if !local && ver.Version != "" && mf.Version != ver.Version {
		return InstallResult{}, fmt.Errorf("插件包版本 %s 与索引 %s 不一致，已拒绝安装", mf.Version, ver.Version)
	}
	// 清单自己声明的协议版本与 minHostVersion 也要满足（索引可能没写或写错），不满足就不动当前版本。
	if err := mf.CheckHost(); err != nil {
		return InstallResult{}, err
	}
	rt := entry.Runtime
	if rt == "" {
		rt = mf.Runtime
	}
	stageCmd, err := resolveCommand(stageDir, rt, mf.Entry)
	if err != nil {
		return InstallResult{}, err
	}
	if rt != "python" {
		// 入口必须可执行：不依赖 zip 里的权限位或文件名猜测。
		_ = os.Chmod(stageCmd[0], 0o755)
		if !local && runtime.GOOS == "linux" {
			if err := checkStaticELFFile(stageCmd[0], runtime.GOARCH); err != nil {
				return InstallResult{}, err
			}
		}
	}

	// 落到独立的版本目录（不动当前版本和回滚目标）。
	if err := os.MkdirAll(root, 0o755); err != nil {
		return InstallResult{}, err
	}
	versionDir := newVersionDir(root, mf.Version, existing.InstallDir, existing.PreviousDir)
	_ = os.RemoveAll(versionDir)
	if err := os.Rename(stageDir, versionDir); err != nil {
		return InstallResult{}, fmt.Errorf("落盘插件目录失败: %w", err)
	}
	cmdArgs, err := resolveCommand(versionDir, rt, mf.Entry)
	if err != nil {
		_ = os.RemoveAll(versionDir)
		return InstallResult{}, err
	}

	rec := store.InstalledPluginRecord{
		ID:          mf.ID(),
		SourceID:    src.ID,
		Version:     mf.Version,
		InstallDir:  versionDir,
		Runtime:     rt,
		Command:     cmdArgs,
		Enabled:     true,
		Config:      map[string]string{},
		InstalledAt: existing.InstalledAt,
	}
	res := InstallResult{}
	if hasExisting {
		rec.Enabled = existing.Enabled
		rec.Config = existing.Config
		rec.PreviousVersion = existing.Version
		rec.PreviousDir = existing.InstallDir
		res.Previous = existing.Version
	}
	if err := m.switchTo(ctx, rec); err != nil {
		_ = os.RemoveAll(versionDir)
		if hasExisting {
			return res, fmt.Errorf("新版本 %s 没有通过检查，仍使用 %s：%w", mf.Version, existing.Version, err)
		}
		return res, fmt.Errorf("插件 %s 没有通过检查，未安装：%w", mf.Version, err)
	}
	res.Record = rec
	pruneVersions(root, rec.InstallDir, rec.PreviousDir)
	// 若插件声明了侧边栏 UI 模块（如 crypto / predict）且当前处于启用状态，自动点亮对应侧栏模块
	if mf.UIModule != "" && rec.Enabled {
		_ = m.store.SaveUIModules(ctx, map[string]bool{mf.UIModule: true})
	}
	if triggerReload && m.onReload != nil {
		_ = m.onReload(ctx)
	}
	return res, nil
}

// switchTo 先做健康检查，再校验挂载条件、写库，最后替换运行中的版本。
func (m *Manager) switchTo(ctx context.Context, rec store.InstalledPluginRecord) error {
	if m.probe != nil {
		if err := m.probe(ctx, rec); err != nil {
			return fmt.Errorf("健康检查未通过：%w", err)
		}
	}
	spec, cfg := m.processSpec(rec)
	_, err := ext.InstallAfterCheck(spec, func(proc *ext.Process) error {
		proc.SetConfig(cfg)
		proc.SetEnabled(rec.Enabled)
		return m.store.SaveInstalledPlugin(ctx, rec, time.Now())
	})
	if err != nil {
		return err
	}
	m.setChecked(rec.ID, m.probe != nil)
	return nil
}

// Rollback 回滚到上一个版本（上一个版本变成新的回滚目标）。同样先做健康检查再切换。
func (m *Manager) Rollback(ctx context.Context, pluginID string) (InstallResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	res, err := m.rollback(ctx, pluginID)
	res.Signature = m.installedSignature(ctx, pluginID)
	m.setLastErr(pluginID, err)
	return res, err
}

// installedSignature 返回已安装插件来源的签名状态（回滚审计用）。
func (m *Manager) installedSignature(ctx context.Context, pluginID string) string {
	rec, ok, err := m.store.GetInstalledPlugin(ctx, pluginID)
	if err != nil || !ok {
		return ""
	}
	srcs, _ := m.store.ListPluginSources(ctx)
	for _, s := range srcs {
		if s.ID == rec.SourceID {
			return m.signatureState(s)
		}
	}
	return SigLocal
}

func (m *Manager) rollback(ctx context.Context, pluginID string) (InstallResult, error) {
	cur, exists, err := m.store.GetInstalledPlugin(ctx, pluginID)
	if err != nil {
		return InstallResult{}, err
	}
	if !exists {
		return InstallResult{}, fmt.Errorf("插件 %q 尚未安装", pluginID)
	}
	kind, name, _ := strings.Cut(pluginID, "/")
	if builtin, ok := plugin.Get(plugin.Kind(kind), name); ok && builtin.Builtin {
		return InstallResult{}, fmt.Errorf("插件 %s 与内置插件重名", pluginID)
	}
	root, err := m.pluginRoot(pluginID)
	if err != nil {
		return InstallResult{}, err
	}
	if cur.PreviousDir == "" || !isSubPath(root, cur.PreviousDir) || samePath(cur.PreviousDir, root) {
		return InstallResult{}, errors.New("没有可回滚的上一个版本")
	}
	if _, err := os.Stat(cur.PreviousDir); err != nil {
		return InstallResult{}, fmt.Errorf("上一个版本 %s 的目录已不存在，无法回滚", cur.PreviousVersion)
	}
	mf, err := readManifest(cur.PreviousDir)
	if err != nil {
		return InstallResult{}, err
	}
	if mf.ID() != pluginID {
		return InstallResult{}, fmt.Errorf("上一个版本的清单 ID %q 与 %q 不一致", mf.ID(), pluginID)
	}
	if err := mf.CheckHost(); err != nil {
		return InstallResult{}, err
	}
	cmd, err := resolveCommand(cur.PreviousDir, cur.Runtime, mf.Entry)
	if err != nil {
		return InstallResult{}, err
	}
	next := cur
	next.Version = mf.Version
	next.InstallDir = cur.PreviousDir
	next.Command = cmd
	next.PreviousVersion = cur.Version
	next.PreviousDir = cur.InstallDir
	if err := m.switchTo(ctx, next); err != nil {
		return InstallResult{Previous: cur.Version}, fmt.Errorf("回滚到 %s 没有通过检查，仍使用 %s：%w", mf.Version, cur.Version, err)
	}
	if m.onReload != nil {
		_ = m.onReload(ctx)
	}
	return InstallResult{Record: next, Previous: cur.Version}, nil
}

// processSpec 返回已安装插件的进程配置与下发配置（挂载与健康检查共用）。
func (m *Manager) processSpec(rec store.InstalledPluginRecord) (ext.Spec, map[string]string) {
	var env []string
	cfg := map[string]string{}
	for k, v := range rec.Config {
		cfg[k] = v
	}
	delete(cfg, "_http_proxy")
	if m.proxyAddr != nil && rec.ID != "dataset_source/ths-finance" {
		if p := m.proxyAddr(); p != "" {
			if rec.ID != "market_source/us-market" {
				env = append(env, "MT_HTTP_PROXY="+p)
			}
			cfg["_http_proxy"] = p
		}
	}
	return ext.Spec{
		ExpectedID: rec.ID,
		Dir:        rec.InstallDir,
		Command:    rec.Command,
		Timeout:    60 * time.Second,
		Env:        env,
	}, cfg
}

func (m *Manager) mountInstalled(rec store.InstalledPluginRecord) error {
	spec, cfg := m.processSpec(rec)
	proc, err := ext.InstallOrReplace(spec)
	if err != nil {
		return err
	}
	proc.SetConfig(cfg)
	proc.SetEnabled(rec.Enabled)
	return nil
}

// Uninstall 彻底卸载插件：停止进程、注销能力、删除本地目录（含全部旧版本）与数据库记录，并触发运行时热重载。
func (m *Manager) Uninstall(ctx context.Context, pluginID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	rec, exists, err := m.store.GetInstalledPlugin(ctx, pluginID)
	if err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("插件 %q 尚未安装", pluginID)
	}
	if err := m.store.DeleteInstalledPlugin(ctx, pluginID); err != nil {
		return err
	}
	ext.Uninstall(pluginID)
	if root, rerr := m.pluginRoot(pluginID); rerr == nil && isSubPath(m.baseDir, root) && !samePath(root, m.baseDir) {
		_ = os.RemoveAll(root)
	}
	if rec.InstallDir != "" && isSubPath(m.baseDir, rec.InstallDir) && !samePath(rec.InstallDir, m.baseDir) {
		_ = os.RemoveAll(rec.InstallDir)
	}
	m.setLastErr(pluginID, nil)
	m.setSetupHint(pluginID, "")
	m.setChecked(pluginID, false)
	if m.onReload != nil {
		_ = m.onReload(ctx)
	}
	return nil
}

// UpdateConfig 修改已安装插件的启停状态与配置字段，实时重启该插件子进程并热更新宿主路由。
func (m *Manager) UpdateConfig(ctx context.Context, pluginID string, enabled bool, submitted map[string]string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	rec, exists, err := m.store.GetInstalledPlugin(ctx, pluginID)
	if err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("插件 %q 尚未安装", pluginID)
	}
	proc := ext.Get(pluginID)
	if proc == nil {
		return fmt.Errorf("插件 %q 未挂载", pluginID)
	}
	mf := proc.Manifest()
	merged := plugin.Merge(mf.Config, rec.Config, submitted)
	if enabled {
		if err := plugin.ValidateConfig(mf.Config, merged); err != nil {
			return err
		}
	}
	rec.Enabled = enabled
	rec.Config = merged
	if err := m.store.SaveInstalledPlugin(ctx, rec, time.Now()); err != nil {
		return err
	}
	m.setSetupHint(pluginID, "") // 改了配置：下次握手由插件重新报告是否已配置
	m.setChecked(pluginID, false)

	_, runCfg := m.processSpec(rec)
	proc.SetConfig(runCfg)
	proc.SetEnabled(enabled)

	if mf.UIModule != "" && enabled {
		_ = m.store.SaveUIModules(ctx, map[string]bool{mf.UIModule: true})
	}
	if m.onReload != nil {
		_ = m.onReload(ctx)
	}
	return nil
}

// Catalog 汇总全部「已安装插件 + 各插件源可安装插件」，供前端插件中心一站式展示。
func (m *Manager) Catalog(ctx context.Context) ([]MarketItem, []store.PluginSourceRecord, error) {
	srcs, err := m.store.ListPluginSources(ctx)
	if err != nil {
		return nil, nil, err
	}
	installed, err := m.store.ListInstalledPlugins(ctx)
	if err != nil {
		return nil, nil, err
	}
	chs, _ := m.store.NotifyChannels(ctx)

	instMap := map[string]store.InstalledPluginRecord{}
	for _, r := range installed {
		instMap[r.ID] = r
	}
	type regRef struct {
		src   store.PluginSourceRecord
		entry RegistryEntry
	}
	srcByID := map[string]store.PluginSourceRecord{}
	regMap := map[string]regRef{}
	regBySrc := map[string]regRef{} // 源 ID + "\x00" + 插件 ID
	for i := range srcs {
		m.decorateSource(&srcs[i])
		s := srcs[i]
		srcByID[s.ID] = s
		if s.CachedJSON == "" {
			continue
		}
		idx, err := parseRegistry([]byte(s.CachedJSON))
		if err != nil {
			continue
		}
		for _, e := range idx.Plugins {
			id := e.NormalizedID()
			ref := regRef{src: s, entry: e}
			regBySrc[s.ID+"\x00"+id] = ref
			if _, exists := regMap[id]; !exists || m.isOfficial(s) {
				regMap[id] = ref
			}
		}
	}

	seen := map[string]bool{}
	var out []MarketItem

	// 1. 已安装插件（包括外部插件源安装的或本地挂载的）
	for _, mf := range plugin.All() {
		id := mf.ID()
		rec, isManaged := instMap[id]
		if mf.Builtin {
			seen[id] = true
			if isManaged {
				out = append(out, MarketItem{
					ID: id, Name: mf.Name, Kind: mf.Kind, KindLabel: plugin.KindLabel[mf.Kind], Label: mf.Label,
					SourceID: rec.SourceID, SourceName: srcByID[rec.SourceID].Name, Runtime: rec.Runtime,
					Installed: true, Version: rec.Version, State: "与内置插件重名，未挂载", Uninstallable: true,
				})
			}
			continue
		}
		seen[id] = true
		reg, inReg := regBySrc[rec.SourceID+"\x00"+id]
		if !inReg {
			reg, inReg = regMap[id]
		}

		item := MarketItem{
			ID:            id,
			Name:          mf.Name,
			Kind:          mf.Kind,
			KindLabel:     plugin.KindLabel[mf.Kind],
			Label:         mf.Label,
			Description:   mf.Description,
			Author:        mf.Author,
			Category:      mf.Category,
			UIModule:      mf.UIModule,
			Icon:          mf.Icon,
			Tags:          mf.Tags,
			Recommended:   mf.Recommended,
			Runtime:       orStr(rec.Runtime, mf.Runtime, "binary"),
			SourceID:      orStr(rec.SourceID, reg.src.ID, "local"),
			SourceName:    orStr(srcByID[rec.SourceID].Name, reg.src.Name, "本地目录"),
			Installed:     true,
			Version:       mf.Version,
			Editable:      isManaged,
			Uninstallable: isManaged,
			Metrics:       mf.Metrics,
			Capabilities:  mf.Capabilities,
			Config:        mf.Config,
			Values:        map[string]string{},
			Signature:     SigLocal,
		}
		if isManaged {
			if s, ok := srcByID[rec.SourceID]; ok {
				item.Signature = m.signatureState(s)
			}
			item.PreviousVersion = rec.PreviousVersion
			item.PreviousNewer = previousNewer(rec.PreviousVersion, mf.Version)
			item.LastError = m.getLastErr(id)
		}
		if inReg {
			// 只在“可安装版本里最新的那个”比当前版本新时提示升级；不自动升级。
			opts, latest, _ := m.versionOptions(reg.entry, isLocalDir(reg.src.URL))
			item.Versions = opts
			item.LatestVersion = latest
			item.UpdateAvailable = isManaged && latest != "" && compareVersions(latest, mf.Version) > 0
			if item.Category == "" {
				item.Category = reg.entry.Category
			}
			if item.Icon == "" {
				item.Icon = reg.entry.Icon
			}
			if len(item.Tags) == 0 {
				item.Tags = reg.entry.Tags
			}
		}
		if p := ext.Get(id); p != nil {
			st := p.Status()
			item.Process = &st
			item.Enabled = !st.Disabled
			item.Values = plugin.Mask(mf.Config, rec.Config)
			item.State = ProcessState(st, m.isChecked(id))
			// 需要先填设置（例如同花顺没填 Key）：不显示“运行中 / 已就绪”，卡片上写清缺什么、去哪里填。
			if hint := setupHint(mf.Kind, mf.Config, rec.Config, st, m.getSetupHint(id)); hint != "" && !st.Disabled {
				item.State = "待填写设置"
				item.Setup = hint
			}
			if mf.Kind == plugin.KindNotifier {
				cnt := 0
				for _, c := range chs {
					if c.Kind == mf.Name {
						cnt++
					}
				}
				if item.Enabled {
					item.State = fmt.Sprintf("已启用（%d 个机器人）", cnt)
				}
			}
		}
		item.Testable = item.Enabled && (mf.Kind == plugin.KindMetric || mf.Kind == plugin.KindStock || mf.Kind == plugin.KindFund || mf.Kind == plugin.KindCrypto || mf.Kind == plugin.KindPrediction)
		out = append(out, item)
	}

	// 2. 有安装记录但没有挂载成功的插件（例如清单损坏）：照样列出来，方便回滚或卸载。
	for id, rec := range instMap {
		if seen[id] {
			continue
		}
		seen[id] = true
		kind, name, _ := strings.Cut(id, "/")
		item := MarketItem{
			ID: id, Name: name, Kind: plugin.Kind(kind), KindLabel: plugin.KindLabel[plugin.Kind(kind)], Label: name,
			Runtime: orStr(rec.Runtime, "binary"), SourceID: rec.SourceID, SourceName: srcByID[rec.SourceID].Name,
			Installed: true, Version: rec.Version, State: "未挂载", Uninstallable: true, Values: map[string]string{},
			Signature: SigLocal, PreviousVersion: rec.PreviousVersion, LastError: m.getLastErr(id),
			PreviousNewer: previousNewer(rec.PreviousVersion, rec.Version),
		}
		if s, ok := srcByID[rec.SourceID]; ok {
			item.Signature = m.signatureState(s)
		}
		if reg, ok := regMap[id]; ok {
			item.Label = orStr(reg.entry.Label, name)
			item.Description = reg.entry.Description
		}
		out = append(out, item)
	}

	// 3. 插件源中尚未安装的可用插件
	for id, rg := range regMap {
		if seen[id] {
			continue
		}
		e := rg.entry
		opts, latest, reason := m.versionOptions(e, isLocalDir(rg.src.URL))
		out = append(out, MarketItem{
			ID:            id,
			Name:          e.Name,
			Kind:          e.Kind,
			KindLabel:     plugin.KindLabel[e.Kind],
			Label:         orStr(e.Label, e.Name),
			Description:   e.Description,
			Author:        e.Author,
			Category:      e.Category,
			UIModule:      e.UIModule,
			Icon:          e.Icon,
			Tags:          e.Tags,
			Recommended:   e.Recommended,
			Runtime:       orStr(e.Runtime, "binary"),
			SourceID:      rg.src.ID,
			SourceName:    rg.src.Name,
			Installed:     false,
			Version:       orStr(latest, firstVersion(opts), e.Version),
			LatestVersion: latest,
			State:         "未安装",
			Values:        map[string]string{},
			Signature:     m.signatureState(rg.src),
			Versions:      opts,
			Incompatible:  reason,
			LastError:     m.getLastErr(id),
		})
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].Installed != out[j].Installed {
			return out[i].Installed
		}
		if out[i].Recommended != out[j].Recommended {
			return out[i].Recommended
		}
		return out[i].ID < out[j].ID
	})
	return out, srcs, nil
}

// ---- 工具函数 ----

func orStr(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func safeDirName(id string) string {
	r := strings.NewReplacer("/", "__", "\\", "__", "..", "_", ":", "_")
	return r.Replace(id)
}

func isSubPath(root, target string) bool {
	absRoot, e1 := filepath.Abs(root)
	absTarget, e2 := filepath.Abs(target)
	if e1 != nil || e2 != nil {
		return false
	}
	rel, err := filepath.Rel(absRoot, absTarget)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func buildGoPlugin(ctx context.Context, repoRoot, pluginDir, outBin string) error {
	goBin, err := exec.LookPath("go")
	if err != nil {
		return errors.New("未找到 Go 编译工具链，请使用提供预编译包的插件源或安装 Go")
	}
	workDir := repoRoot
	buildTarget := "."
	if _, err := os.Stat(filepath.Join(pluginDir, "go.mod")); err == nil {
		workDir = pluginDir
	} else {
		rel, rerr := filepath.Rel(repoRoot, pluginDir)
		if rerr != nil {
			return rerr
		}
		buildTarget = "./" + filepath.ToSlash(rel)
	}
	cmd := exec.CommandContext(ctx, goBin, "build", "-trimpath", "-ldflags=-s -w", "-o", outBin, buildTarget)
	cmd.Dir = workDir
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("编译插件失败: %s", strings.TrimSpace(string(out)))
	}
	return nil
}

func resolveCommand(installDir, rt, entry string) ([]string, error) {
	switch rt {
	case "python":
		if entry == "" {
			entry = "main.py"
		}
		entryPath := filepath.Join(installDir, filepath.FromSlash(entry))
		if !isSubPath(installDir, entryPath) {
			return nil, errors.New("Python 插件入口路径越界")
		}
		py, err := exec.LookPath("python")
		if err != nil {
			if py, err = exec.LookPath("python3"); err != nil {
				py = "python"
			}
		}
		return []string{py, "-I", entry}, nil
	default: // go | binary
		bin := "plugin"
		if runtime.GOOS == "windows" {
			bin = "plugin.exe"
		}
		if entry != "" {
			bin = filepath.FromSlash(entry)
		}
		full := filepath.Join(installDir, bin)
		if !isSubPath(installDir, full) {
			return nil, errors.New("可执行插件入口路径越界")
		}
		if _, err := os.Stat(full); err != nil {
			return nil, fmt.Errorf("未找到插件可执行文件 %s", bin)
		}
		return []string{full}, nil
	}
}

func (m *Manager) downloadAndExtract(ctx context.Context, dl DownloadSpec, destDir string) error {
	expected, err := hex.DecodeString(strings.TrimSpace(dl.SHA256))
	if err != nil || len(expected) != sha256.Size {
		return errors.New("插件安装包必须提供有效的 SHA256 校验和")
	}
	raw, err := m.httpGet(ctx, dl.URL)
	if err != nil {
		return fmt.Errorf("下载插件包失败: %w", err)
	}
	sum := sha256.Sum256(raw)
	if !bytes.Equal(sum[:], expected) {
		return errors.New("插件安装包 SHA256 校验和不匹配，已拒绝安装")
	}
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return fmt.Errorf("解压插件 zip 失败: %w", err)
	}
	for _, f := range zr.File {
		target := filepath.Join(destDir, filepath.FromSlash(f.Name))
		if !isSubPath(destDir, target) {
			return errors.New("插件压缩包包含非法路径")
		}
		if f.FileInfo().IsDir() {
			_ = os.MkdirAll(target, 0o755)
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		if f.UncompressedSize64 > maxExtractFileBytes {
			return fmt.Errorf("解压单个文件超过 %d MiB", maxExtractFileBytes>>20)
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		data, rerr := readLimited(rc, maxExtractFileBytes, "解压单个文件")
		rc.Close()
		if rerr != nil {
			return rerr
		}
		mode := fs.FileMode(0o644)
		if strings.HasSuffix(target, ".exe") || !strings.Contains(filepath.Base(target), ".") {
			mode = 0o755
		}
		if err := os.WriteFile(target, data, mode); err != nil {
			return err
		}
	}
	return nil
}

func copyDir(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			if d.Name() == "__pycache__" || d.Name() == ".git" {
				return filepath.SkipDir
			}
			return os.MkdirAll(target, 0o755)
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, b, 0o644)
	})
}
