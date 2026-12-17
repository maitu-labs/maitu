package plugin

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
)

// 主程序版本与插件 minHostVersion 的比较。
//
// 发布版的版本号是语义化版本（v1.2.3、v1.2.3-rc.1）；其余构建（dev、main-<sha>、nightly-<日期>-<sha>、sha-<sha>）
// 都是从 main 构建的开发版，视为“最新版”，满足任何 minHostVersion。

// Version 是解析后的语义化版本。
type Version struct {
	Major, Minor, Patch int
	Pre                 string // 预发布标识，如 rc.1；为空表示正式版
}

var semverRE = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)(?:-([0-9A-Za-z.-]+))?$`)

// ParseVersion 解析语义化版本（可带前缀 v）；不是语义化版本时 ok 为 false。
func ParseVersion(s string) (Version, bool) {
	m := semverRE.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return Version{}, false
	}
	var v Version
	var err error
	if v.Major, err = strconv.Atoi(m[1]); err != nil {
		return Version{}, false
	}
	if v.Minor, err = strconv.Atoi(m[2]); err != nil {
		return Version{}, false
	}
	if v.Patch, err = strconv.Atoi(m[3]); err != nil {
		return Version{}, false
	}
	v.Pre = m[4]
	return v, true
}

func (v Version) String() string {
	s := fmt.Sprintf("%d.%d.%d", v.Major, v.Minor, v.Patch)
	if v.Pre != "" {
		s += "-" + v.Pre
	}
	return s
}

// Compare 返回 -1 / 0 / 1。预发布版低于同号正式版；预发布标识按语义化版本规则逐段比较。
func (v Version) Compare(o Version) int {
	for _, d := range []int{v.Major - o.Major, v.Minor - o.Minor, v.Patch - o.Patch} {
		if d != 0 {
			return sign(d)
		}
	}
	switch {
	case v.Pre == o.Pre:
		return 0
	case v.Pre == "":
		return 1
	case o.Pre == "":
		return -1
	}
	a, b := strings.Split(v.Pre, "."), strings.Split(o.Pre, ".")
	for i := 0; i < len(a) && i < len(b); i++ {
		if c := comparePreIdent(a[i], b[i]); c != 0 {
			return c
		}
	}
	return sign(len(a) - len(b))
}

func comparePreIdent(a, b string) int {
	na, errA := strconv.Atoi(a)
	nb, errB := strconv.Atoi(b)
	switch {
	case errA == nil && errB == nil:
		return sign(na - nb)
	case errA == nil:
		return -1 // 数字标识低于字母标识
	case errB == nil:
		return 1
	}
	return strings.Compare(a, b)
}

func sign(d int) int {
	switch {
	case d < 0:
		return -1
	case d > 0:
		return 1
	}
	return 0
}

var (
	hostMu      sync.RWMutex
	hostVersion = "dev"
)

// SetHostVersion 由 cmd/mt 在启动时设置为编译时注入的 main.version。
func SetHostVersion(v string) {
	hostMu.Lock()
	defer hostMu.Unlock()
	if v = strings.TrimSpace(v); v == "" {
		v = "dev"
	}
	hostVersion = v
}

// HostVersion 返回当前主程序版本字符串（发给 v2 插件的 initialize.hostVersion）。
func HostVersion() string {
	hostMu.RLock()
	defer hostMu.RUnlock()
	return hostVersion
}

// IsDevVersion 判断主程序是否为开发版（版本号不是语义化版本）：开发版视为最新版。
func IsDevVersion(v string) bool {
	_, ok := ParseVersion(v)
	return !ok
}

// HostSatisfies 判断版本为 host 的主程序是否满足 minHostVersion（min 为空或主程序是开发版时总是满足）。
// min 不是合法的语义化版本时返回 false（清单校验会先拦下）。
func HostSatisfies(host, min string) bool {
	if strings.TrimSpace(min) == "" {
		return true
	}
	want, ok := ParseVersion(min)
	if !ok {
		return false
	}
	have, ok := ParseVersion(host)
	if !ok {
		return true
	}
	return have.Compare(want) >= 0
}

// CheckHost 校验清单与当前主程序是否兼容：协议版本不超过本主程序支持的最高版本，主程序版本不低于 minHostVersion。
// 返回的错误是给主人看的白话原因。
func (m Manifest) CheckHost() error {
	return m.CheckHostVersion(HostVersion())
}

// CheckHostVersion 同 CheckHost，主程序版本由调用方给出（便于测试与插件市场按版本过滤）。
func (m Manifest) CheckHostVersion(host string) error {
	if m.Protocol() > MaxProtocol {
		return fmt.Errorf("插件 %s 使用协议 v%d，当前主程序最高支持 v%d，请先升级主程序", m.Name, m.Protocol(), MaxProtocol)
	}
	if !HostSatisfies(host, m.MinHostVersion) {
		return fmt.Errorf("插件 %s 需要主程序 %s 或更高版本（当前 %s），请先升级主程序", m.Name, strings.TrimPrefix(m.MinHostVersion, "v"), host)
	}
	return nil
}
