package pmarket

import (
	"regexp"
	"strconv"
	"strings"
)

// 语义化版本比较（临时）：P1 合入后改用 internal/plugin/version.go 的 ParseVersion / HostSatisfies，并删除本文件。
// 规则与 P1 一致：主程序版本不是语义化版本（dev、main-<sha>、nightly-*、sha-*）时视为最新版。

type semVersion struct {
	major, minor, patch int
	pre                 string
}

var semverRE = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)(?:-([0-9A-Za-z.-]+))?(?:\+[0-9A-Za-z.-]+)?$`)

func parseSemver(s string) (semVersion, bool) {
	m := semverRE.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return semVersion{}, false
	}
	var v semVersion
	var err error
	if v.major, err = strconv.Atoi(m[1]); err != nil {
		return semVersion{}, false
	}
	if v.minor, err = strconv.Atoi(m[2]); err != nil {
		return semVersion{}, false
	}
	if v.patch, err = strconv.Atoi(m[3]); err != nil {
		return semVersion{}, false
	}
	v.pre = m[4]
	return v, true
}

func cmpInt(a, b int) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

func (v semVersion) compare(o semVersion) int {
	for _, c := range []int{cmpInt(v.major, o.major), cmpInt(v.minor, o.minor), cmpInt(v.patch, o.patch)} {
		if c != 0 {
			return c
		}
	}
	switch {
	case v.pre == o.pre:
		return 0
	case v.pre == "":
		return 1
	case o.pre == "":
		return -1
	}
	a, b := strings.Split(v.pre, "."), strings.Split(o.pre, ".")
	for i := 0; i < len(a) && i < len(b); i++ {
		na, ea := strconv.Atoi(a[i])
		nb, eb := strconv.Atoi(b[i])
		var c int
		switch {
		case ea == nil && eb == nil:
			c = cmpInt(na, nb)
		case ea == nil:
			c = -1
		case eb == nil:
			c = 1
		default:
			c = strings.Compare(a[i], b[i])
		}
		if c != 0 {
			return c
		}
	}
	return cmpInt(len(a), len(b))
}

// compareVersions 比较两个插件版本号：都是语义化版本时按语义化规则，否则语义化版本更大，再退回字符串比较。
func compareVersions(a, b string) int {
	va, okA := parseSemver(a)
	vb, okB := parseSemver(b)
	switch {
	case okA && okB:
		return va.compare(vb)
	case okA:
		return 1
	case okB:
		return -1
	}
	return strings.Compare(a, b)
}

// hostSatisfies 判断主程序版本 host 是否满足 minHostVersion。
func hostSatisfies(host, min string) bool {
	if strings.TrimSpace(min) == "" {
		return true
	}
	want, ok := parseSemver(min)
	if !ok {
		return false
	}
	have, ok := parseSemver(host)
	if !ok {
		return true
	}
	return have.compare(want) >= 0
}
