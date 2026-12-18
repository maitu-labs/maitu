package pmarket

import (
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"sort"
	"strings"

	"market-thermometer/internal/plugin"
	"market-thermometer/internal/store"
)

// RegistryVersion 是 registry.json v2 里某个插件的一个可安装版本（schema 1 的平铺字段会归一成只有一个版本）。
type RegistryVersion struct {
	Version         string                  `json:"version"`
	MinHostVersion  string                  `json:"minHostVersion,omitempty"`
	ProtocolVersion int                     `json:"protocolVersion,omitempty"`
	ReleasedAt      string                  `json:"releasedAt,omitempty"`
	Downloads       map[string]DownloadSpec `json:"downloads,omitempty"`
}

// AllVersions 返回插件全部版本，按版本号从新到旧排序。
// schema 1 只有平铺的 version + downloads，视为一个版本；版本级 protocolVersion 缺省时沿用插件级取值。
func (e *RegistryEntry) AllVersions() []RegistryVersion {
	var out []RegistryVersion
	if len(e.Versions) > 0 {
		out = append(out, e.Versions...)
	} else {
		out = []RegistryVersion{{Version: e.Version, MinHostVersion: e.MinHostVersion, ProtocolVersion: e.ProtocolVersion, Downloads: e.Downloads}}
	}
	for i := range out {
		if out[i].ProtocolVersion == 0 {
			out[i].ProtocolVersion = e.ProtocolVersion
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return compareVersions(out[i].Version, out[j].Version) > 0 })
	return out
}

// 已知的索引格式版本：1 为现有平铺格式（缺省按 1 处理），2 为带 versions 与 serial 的新格式。
const maxRegistrySchema = 2

func parseRegistry(raw []byte) (RegistryIndex, error) {
	var idx RegistryIndex
	if err := json.Unmarshal(raw, &idx); err != nil {
		return RegistryIndex{}, fmt.Errorf("registry.json 解析失败: %w", err)
	}
	if idx.Schema < 0 || idx.Schema > maxRegistrySchema {
		return RegistryIndex{}, fmt.Errorf("registry.json 的 schema %d 本主程序不认识，请先升级主程序", idx.Schema)
	}
	return idx, nil
}

// Signature 状态：插件页按它显示徽标，安装未签名插件需要二次确认。
const (
	SigOfficial = "official" // 官方源，用内置公钥验签
	SigPinned   = "pinned"   // 第三方源，用添加时固定的公钥验签
	SigUnsigned = "unsigned" // 第三方源，未签名
	SigLocal    = "local"    // 本机目录（CLI 登记或 config.yaml），未签名
)

// ErrUnsignedNeedsConfirm 表示要安装的插件来自未签名的源，需要管理员二次确认。
var ErrUnsignedNeedsConfirm = errors.New("该插件来自未签名的插件源，无法确认没有被篡改；确认要安装请勾选“仍要安装未签名插件”")

func (m *Manager) isOfficial(src store.PluginSourceRecord) bool {
	return src.ID == OfficialSourceID && src.Builtin
}

// trustKeys 返回该源验签用的公钥；返回 nil 表示该源不要求签名。官方源永远要求签名。
func (m *Manager) trustKeys(src store.PluginSourceRecord) ([]MinisignPublicKey, bool, error) {
	if m.isOfficial(src) {
		return m.officialKeys, true, nil
	}
	if strings.TrimSpace(src.PubKey) == "" {
		return nil, false, nil
	}
	k, err := ParseMinisignPublicKey(src.PubKey)
	if err != nil {
		return nil, true, fmt.Errorf("插件源固定的公钥无效：%w", err)
	}
	return []MinisignPublicKey{k}, true, nil
}

func (m *Manager) signatureState(src store.PluginSourceRecord) string {
	switch {
	case m.isOfficial(src):
		return SigOfficial
	case isLocalDir(src.URL):
		return SigLocal
	case strings.TrimSpace(src.PubKey) != "" && src.Signed:
		return SigPinned
	}
	return SigUnsigned
}

// verifyRegistry 校验刚拉到的索引：要求签名的源必须验签通过、serial 不回退。
// 返回解析后的索引与是否经过验签。任何一步失败都不应覆盖已缓存的索引。
func (m *Manager) verifyRegistry(src store.PluginSourceRecord, raw, sig []byte, sigErr error) (RegistryIndex, bool, error) {
	keys, required, err := m.trustKeys(src)
	if err != nil {
		return RegistryIndex{}, false, err
	}
	signed := false
	var trusted string
	if required {
		if len(keys) == 0 {
			return RegistryIndex{}, false, errors.New("主程序没有内置官方公钥，无法验证官方插件源")
		}
		if sigErr != nil || len(sig) == 0 {
			return RegistryIndex{}, false, errors.New("该插件源要求签名，但没有取到 registry.json.minisig，已拒绝并保留上一次的索引")
		}
		if _, trusted, err = VerifyMinisign(keys, raw, sig); err != nil {
			return RegistryIndex{}, false, fmt.Errorf("插件源索引%s，已拒绝并保留上一次的索引", strings.TrimPrefix(err.Error(), "签名"))
		}
		signed = true
	}
	idx, err := parseRegistry(raw)
	if err != nil {
		return RegistryIndex{}, false, err
	}
	if signed {
		if err := checkTrustedComment(trusted, idx); err != nil {
			return RegistryIndex{}, false, err
		}
	}
	if signed && idx.Serial < src.Serial {
		return RegistryIndex{}, false, fmt.Errorf("插件源索引的 serial %d 比上次见过的 %d 更旧，疑似有人用旧索引做降级，已拒绝", idx.Serial, src.Serial)
	}
	return idx, signed, nil
}

// platformKey 是当前平台在 downloads 里的键，例如 linux/arm64。
func platformKey() string { return runtime.GOOS + "/" + runtime.GOARCH }

// checkCompat 返回该版本装不了的白话原因；能装时返回空串。
func (m *Manager) checkCompat(v RegistryVersion, local bool) string {
	if v.ProtocolVersion > plugin.MaxProtocol {
		return fmt.Sprintf("需要插件协议 v%d，当前主程序只支持到 v%d，请先升级主程序", v.ProtocolVersion, plugin.MaxProtocol)
	}
	if host := plugin.HostVersion(); !plugin.HostSatisfies(host, v.MinHostVersion) {
		return fmt.Sprintf("需要先把主程序升级到 %s 或更新版本（当前 %s）", strings.TrimPrefix(v.MinHostVersion, "v"), host)
	}
	if !local {
		if dl, ok := v.Downloads[platformKey()]; !ok || dl.URL == "" {
			return fmt.Sprintf("没有当前平台（%s）的安装包", platformKey())
		}
	}
	return ""
}

// pickVersion 选出要安装的版本：want 为空时取最新的可安装版本，否则精确匹配 want。
func (m *Manager) pickVersion(e RegistryEntry, want string, local bool) (RegistryVersion, error) {
	vers := e.AllVersions()
	want = strings.TrimSpace(want)
	var firstReason string
	for _, v := range vers {
		if want != "" && v.Version != want {
			continue
		}
		reason := m.checkCompat(v, local)
		if reason == "" {
			return v, nil
		}
		if want != "" {
			return RegistryVersion{}, fmt.Errorf("版本 %s 装不了：%s", v.Version, reason)
		}
		if firstReason == "" {
			firstReason = reason
		}
	}
	if want != "" {
		return RegistryVersion{}, fmt.Errorf("插件源里没有版本 %s", want)
	}
	if firstReason != "" {
		return RegistryVersion{}, fmt.Errorf("没有可安装的版本：%s", firstReason)
	}
	return RegistryVersion{}, errors.New("插件源里没有这个插件的任何版本")
}

// versionOptions 列出插件全部版本及能否安装；latest 是最新的可安装版本，reason 是一个都装不了时的原因。
func (m *Manager) versionOptions(e RegistryEntry, local bool) (opts []VersionOption, latest, reason string) {
	for _, v := range e.AllVersions() {
		r := m.checkCompat(v, local)
		opts = append(opts, VersionOption{Version: v.Version, ReleasedAt: v.ReleasedAt, Compatible: r == "", Reason: r})
		if r == "" && latest == "" {
			latest = v.Version
		}
		if r != "" && reason == "" {
			reason = r
		}
	}
	if latest != "" {
		reason = ""
	}
	return opts, latest, reason
}

func firstVersion(opts []VersionOption) string {
	if len(opts) > 0 {
		return opts[0].Version
	}
	return ""
}

// checkTrustedComment 核对签名里的 trusted comment（受全局签名保护）与索引是否一致。
// 官方插件仓库的格式为 `schema:2 id:official serial:N updatedAt:<RFC3339> file:registry.json`；
// 出现 serial 时必须等于索引里的 serial，出现 file 时必须是 registry.json（防止拿同一把钥匙签的其他文件冒充索引）。
// 没写这些键的第三方签名照常放行。
func checkTrustedComment(comment string, idx RegistryIndex) error {
	for _, tok := range strings.Fields(comment) {
		k, v, ok := strings.Cut(tok, ":")
		if !ok {
			continue
		}
		switch k {
		case "serial":
			if v != fmt.Sprint(idx.Serial) {
				return fmt.Errorf("签名里的 serial %s 与索引里的 %d 不一致，已拒绝", v, idx.Serial)
			}
		case "file":
			if v != "registry.json" {
				return fmt.Errorf("签名针对的文件是 %s，不是 registry.json，已拒绝", v)
			}
		}
	}
	return nil
}

// previousNewer 判断回滚目标是否比当前版本新（刚回滚过时如此）。
func previousNewer(previous, current string) bool {
	return previous != "" && compareVersions(previous, current) > 0
}

// compareVersions 比较两个插件版本号：都是语义化版本时按语义化规则（plugin.ParseVersion），
// 只有一边是语义化版本时它更大，都不是时按字符串比较。
func compareVersions(a, b string) int {
	va, okA := plugin.ParseVersion(a)
	vb, okB := plugin.ParseVersion(b)
	switch {
	case okA && okB:
		return va.Compare(vb)
	case okA:
		return 1
	case okB:
		return -1
	}
	return strings.Compare(a, b)
}
