package pmarket

import (
	"context"
	"crypto/sha256"
	"debug/elf"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"market-thermometer/internal/plugin"
	"market-thermometer/internal/plugin/ext"
	"market-thermometer/internal/store"
)

// 版本化安装目录：data/plugins/<id>/<version>/。installed_plugin 记当前版本与上一个版本（回滚目标），
// 除这两个之外最多再留 1 个旧版本目录，即最多保留 2 个旧版本。

const keepExtraVersions = 1

// pluginRoot 是某个插件全部版本的根目录。
func (m *Manager) pluginRoot(id string) (string, error) {
	return filepath.Abs(filepath.Join(m.baseDir, safeDirName(id)))
}

// versionDirName 把版本号变成安全的目录名：只允许字母、数字和 . _ + -，其余情况用哈希代替，杜绝 ../ 越界。
func versionDirName(version string) string {
	v := strings.TrimSpace(version)
	ok := v != "" && len(v) <= 64 && v != "." && v != ".." && !strings.HasPrefix(v, ".")
	for _, c := range v {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '+' || c == '-') {
			ok = false
			break
		}
	}
	if ok {
		return v
	}
	h := sha256.Sum256([]byte(version))
	return "v-" + hex.EncodeToString(h[:6])
}

func samePath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	aa, e1 := filepath.Abs(a)
	bb, e2 := filepath.Abs(b)
	return e1 == nil && e2 == nil && filepath.Clean(aa) == filepath.Clean(bb)
}

// newVersionDir 为即将安装的版本选一个目录：同名目录若正被当前版本或回滚目标占用，就加时间后缀，绝不覆盖它们。
func newVersionDir(root, version string, inUse ...string) string {
	base := filepath.Join(root, versionDirName(version))
	dir := base
	for i := 0; ; i++ {
		busy := false
		for _, u := range inUse {
			if samePath(dir, u) {
				busy = true
			}
		}
		if !busy {
			return dir
		}
		dir = fmt.Sprintf("%s-r%s%d", base, time.Now().Format("20060102150405"), i)
	}
}

// pruneVersions 删除既不是当前版本、也不是回滚目标的旧版本目录，只保留最近的 keepExtraVersions 个。
func pruneVersions(root string, keep ...string) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	type cand struct {
		path string
		mod  time.Time
	}
	var cands []cand
	for _, de := range entries {
		if !de.IsDir() {
			continue
		}
		p := filepath.Join(root, de.Name())
		skip := false
		for _, k := range keep {
			if samePath(p, k) {
				skip = true
			}
		}
		if skip {
			continue
		}
		info, err := de.Info()
		if err != nil {
			continue
		}
		cands = append(cands, cand{p, info.ModTime()})
	}
	sort.Slice(cands, func(i, j int) bool { return cands[i].mod.After(cands[j].mod) })
	for i, c := range cands {
		if i >= keepExtraVersions {
			_ = os.RemoveAll(c.path)
		}
	}
}

// migrateLegacyDir 把旧版“单版本目录”（install_dir 就是 data/plugins/<id> 本身）挪到 data/plugins/<id>/<version>/。
// 在 Init 挂载之前调用，此时插件进程都还没启动。失败时尽量恢复原状并返回错误，调用方继续按旧目录挂载（兼容读取）。
func (m *Manager) migrateLegacyDir(ctx context.Context, rec store.InstalledPluginRecord) (store.InstalledPluginRecord, error) {
	root, err := m.pluginRoot(rec.ID)
	if err != nil || !samePath(rec.InstallDir, root) {
		return rec, err
	}
	target := filepath.Join(root, versionDirName(rec.Version))
	tmp := root + ".migrating"
	_, err = os.Stat(filepath.Join(root, "plugin.json"))
	moved := err == nil
	if moved {
		if err = os.Rename(root, tmp); err != nil {
			return rec, fmt.Errorf("迁移旧插件目录失败：%w", err)
		}
		if err = os.Mkdir(root, 0755); err == nil {
			err = os.Rename(tmp, target)
		}
		if err != nil {
			_ = os.Remove(root)
			return rec, errors.Join(err, os.Rename(tmp, root))
		}
	} else if !os.IsNotExist(err) {
		return rec, err
	} else if _, err = os.Stat(filepath.Join(target, "plugin.json")); os.IsNotExist(err) {
		return rec, nil // 没有清单，也没有上次迁移留下的同版本目录。
	}
	mf, err := readManifest(target)
	if err == nil && (mf.ID() != rec.ID || mf.Version != rec.Version) {
		err = errors.New("迁移目录的插件名称或版本与安装记录不符")
	}
	next := rec
	next.InstallDir = target
	if err == nil {
		next.Command, err = resolveCommand(target, rec.Runtime, mf.Entry)
	}
	if err == nil {
		err = m.store.SaveInstalledPlugin(ctx, next, time.Now())
	}
	if err != nil {
		if moved {
			// 只撤销本次移动，绝不递归删除可能仍含插件文件的目录。
			if restoreErr := os.Rename(target, tmp); restoreErr != nil {
				return rec, errors.Join(err, restoreErr)
			}
			if restoreErr := os.Remove(root); restoreErr != nil {
				return rec, errors.Join(err, restoreErr, os.Rename(tmp, target))
			}
			if restoreErr := os.Rename(tmp, root); restoreErr != nil {
				return rec, errors.Join(err, restoreErr)
			}
		}
		return rec, fmt.Errorf("迁移旧插件目录失败：%w", err)
	}
	rec = next
	log.Printf("pmarket: 已把插件 %s 迁移到按版本存放的目录 %s", rec.ID, target)
	return rec, nil
}

func readManifest(dir string) (plugin.Manifest, error) {
	var mf plugin.Manifest
	b, err := os.ReadFile(filepath.Join(dir, "plugin.json"))
	if err != nil {
		return mf, fmt.Errorf("插件包缺少 plugin.json: %w", err)
	}
	if err := json.Unmarshal(b, &mf); err != nil {
		return mf, fmt.Errorf("plugin.json 格式错误: %w", err)
	}
	if err := mf.Validate(); err != nil {
		return mf, err
	}
	return mf, nil
}

// ---- 切换前的健康检查 ----

const probeTimeout = 30 * time.Second

// healthResult 是 health.check 的返回（协议 v2，见方案附录 A）。
type healthResult struct {
	Status  string `json:"status"`
	Message string `json:"message"`
}

// probeHealth 用一个不挂到任何注册表的临时进程启动插件并调用一次 health.check，结束后关掉它。
// 判定：进程能启动并完成 initialize 即基本合格——health.check 返回 ok / degraded / not_configured，
// 或返回任何 JSON-RPC 业务错误（v1 插件没有 health.check，第三方插件回的“方法不存在”错误码也不统一），都算通过；
// 起不来、initialize 失败、超时、崩溃或自报 down 算不通过。P1 合入后可对声明 protocolVersion 2 的插件收紧。
func probeHealth(ctx context.Context, spec ext.Spec, cfg map[string]string) error {
	_, err := probeHealthReport(ctx, spec, cfg)
	return err
}

// probeHealthReport 同 probeHealth，另外返回插件自报的状态（用于记住“需要先填设置”）。
func probeHealthReport(ctx context.Context, spec ext.Spec, cfg map[string]string) (healthResult, error) {
	p, err := ext.Load(spec)
	if err != nil {
		return healthResult{}, err
	}
	defer p.Close()
	p.SetConfig(cfg)
	cctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	var res healthResult
	err = p.Call(cctx, "health.check", nil, &res)
	if code, ok := ext.ErrorCode(err); ok && p.Status().Running {
		// 业务错误不会结束进程；initialize 失败时宿主会先停掉进程，所以“仍在运行”说明握手已经成功。
		if code == ext.CodeNotConfigured {
			return healthResult{Status: "not_configured"}, nil
		}
		return healthResult{}, nil
	}
	if err != nil {
		return healthResult{}, err
	}
	switch strings.ToLower(strings.TrimSpace(res.Status)) {
	case "down":
		msg := strings.TrimSpace(res.Message)
		if msg == "" {
			msg = "插件自报状态为 down"
		}
		return res, fmt.Errorf("插件自检不通过：%s", truncateRunes(msg, 200))
	default:
		return res, nil
	}
}

// defaultSetupHint 是插件报告“未配置”但没写说明时的提示。
const defaultSetupHint = "插件还没有配置好：点“配置”填写必填项后启用"

// notConfiguredHint：安装时健康检查报告 not_configured 时的说明（抹掉密钥配置值并截断），其余状态返回空串。
func notConfiguredHint(res healthResult, fields []plugin.Field, cfg map[string]string) string {
	if !strings.EqualFold(strings.TrimSpace(res.Status), "not_configured") {
		return ""
	}
	msg := strings.TrimSpace(res.Message)
	for _, f := range fields {
		if v := cfg[f.Key]; f.Secret && v != "" {
			msg = strings.ReplaceAll(msg, v, plugin.MaskPrefix)
		}
	}
	if msg == "" {
		return defaultSetupHint
	}
	return truncateRunes(msg, 200)
}

// setupHint 决定插件中心是否提示“填写设置后启用”：插件报告的未配置说明优先；其次是清单里的必填项还空着；
// 进程还没跑过（没有健康检查结果）时用安装时记住的说明。推送渠道插件的必填项填在每个机器人上，不在插件记录里，不判。
func setupHint(kind plugin.Kind, fields []plugin.Field, cfg map[string]string, st ext.Status, remembered string) string {
	if kind == plugin.KindNotifier {
		return ""
	}
	if st.NotConfigured != "" {
		return st.NotConfigured
	}
	if h := st.Health; h != nil && strings.EqualFold(h.Status, "not_configured") {
		if msg := strings.TrimSpace(h.Message); msg != "" {
			return msg
		}
		return defaultSetupHint
	}
	var missing []string
	for _, f := range fields {
		if f.Required && strings.TrimSpace(cfg[f.Key]) == "" {
			missing = append(missing, "「"+f.Label+"」")
		}
	}
	if len(missing) > 0 {
		return "点“配置”填写" + strings.Join(missing, "、") + "后启用"
	}
	if st.Health == nil {
		return remembered
	}
	return ""
}

// ProcessState 是插件卡片上的运行状态。插件按需懒启动：重启或改配置之后还没跑过、
// 也没有通过安装时的健康检查（checked）时，写“未检查”，不能说“已就绪”。
// “运行异常”只看 LastError：宿主只在插件自身出错（超时、崩溃、协议错误）时记它，调用方取消不记，插件之后正常应答即清空。
func ProcessState(st ext.Status, checked bool) string {
	switch {
	case st.Disabled:
		return "已停用"
	case st.LastError != "":
		return "运行异常"
	case st.Running:
		return "运行中"
	case st.Protocol == 0 && st.Health == nil && !checked:
		return "未检查"
	default:
		return "已就绪"
	}
}

func truncateRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// ---- Linux 下校验插件是静态链接的 ELF ----

var elfMachine = map[string]elf.Machine{
	"amd64": elf.EM_X86_64,
	"arm64": elf.EM_AARCH64,
	"386":   elf.EM_386,
	"arm":   elf.EM_ARM,
}

// checkStaticELF 校验插件可执行文件是当前架构、静态链接的 ELF 程序：官方镜像是 distroless，没有动态链接器和系统库。
func checkStaticELF(r io.ReaderAt, goarch string) error {
	f, err := elf.NewFile(r)
	if err != nil {
		return errors.New("插件可执行文件不是 Linux ELF 程序")
	}
	defer f.Close()
	if want, ok := elfMachine[goarch]; ok && f.Machine != want {
		return fmt.Errorf("插件可执行文件的架构是 %s，与本机 %s 不符", f.Machine, goarch)
	}
	for _, p := range f.Progs {
		if p.Type == elf.PT_INTERP {
			return errors.New("插件是动态链接的程序，官方镜像里跑不了，请用 CGO_ENABLED=0 静态编译")
		}
	}
	if libs, _ := f.ImportedLibraries(); len(libs) > 0 {
		return fmt.Errorf("插件依赖动态库 %s，官方镜像里跑不了，请用 CGO_ENABLED=0 静态编译", strings.Join(libs, ", "))
	}
	return nil
}

func checkStaticELFFile(path, goarch string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return checkStaticELF(f, goarch)
}
