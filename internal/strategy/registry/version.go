package registry

import (
	"fmt"
	"strconv"
	"strings"

	"market-thermometer/internal/backtest"
)

// 策略 key 的前缀（与 store.StrategyKey* 相同）。
const (
	KeyPrefixCustom = "cs:"
	KeyPrefixMF     = "mf:"
	KeyPrefixThermo = "thermo:"
)

// ParsedKey 是拆开的策略 key。
type ParsedKey struct {
	Prefix string // builtin: | cs: | mf: | thermo:
	ID     int64  // cs / mf
	Slug   string // builtin 的 slug、thermo 的 sid
}

// ParseKey 校验并拆开 key："builtin:<slug>" | "cs:<id>" | "mf:<id>" | "thermo:<sid>"。
func ParseKey(key string) (ParsedKey, error) {
	for _, prefix := range []string{KeyPrefixBuiltin, KeyPrefixCustom, KeyPrefixMF, KeyPrefixThermo} {
		rest, ok := strings.CutPrefix(key, prefix)
		if !ok {
			continue
		}
		switch prefix {
		case KeyPrefixCustom, KeyPrefixMF:
			id, err := strconv.ParseInt(rest, 10, 64)
			if err != nil || id <= 0 || strconv.FormatInt(id, 10) != rest {
				return ParsedKey{}, fmt.Errorf("无效的策略标识：%s", key)
			}
			return ParsedKey{Prefix: prefix, ID: id}, nil
		default:
			if rest == "" || len(rest) > 40 || strings.IndexFunc(rest, func(r rune) bool {
				return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-')
			}) >= 0 {
				return ParsedKey{}, fmt.Errorf("无效的策略标识：%s", key)
			}
			return ParsedKey{Prefix: prefix, Slug: rest}, nil
		}
	}
	return ParsedKey{}, fmt.Errorf("无效的策略标识：%s", key)
}

// RuleUsesThermo 报告规则里是否引用了大盘温度或估值分位（这两种规则读的是首页在用的那套温度计参数）。
func RuleUsesThermo(s backtest.CustomSpec) bool {
	if s.Rotation != nil || s.Plugin != "" {
		return false
	}
	for _, group := range [][]backtest.CustomRule{s.BuyRules, s.SellRules} {
		for _, r := range group {
			if r.Type == "thermo" || r.Type == "valuation" {
				return true
			}
		}
	}
	return false
}

// Uses 返回策略的 uses：温度计策略本身、以及规则里引用大盘温度 / 估值分位的条件择时为 ["thermo"]，其余为空数组。
func Uses(kind string, custom *backtest.CustomSpec) []string {
	if kind == KindThermo || (kind == KindRule && custom != nil && RuleUsesThermo(*custom)) {
		return []string{UsesThermo}
	}
	return []string{}
}

// SpecVersion 拼出信封里的 specVersion：spec 的哈希前 12 位；用到大盘温度的非温度计策略再拼上首页在用参数的版本，
// 形如 "3f2a…9c-1b7e…44"。换了首页在用的参数，这类策略的回测会跟着变，卡片摘要缓存因此失效。
// strategy_version 与 custom_strategy.spec_version 里存的是不带后缀的纯 spec 哈希（没人保存就不会多出版本）。
func SpecVersion(kind, specHash string, uses []string, homeVersion string) string {
	if kind == KindThermo || homeVersion == "" {
		return specHash
	}
	for _, u := range uses {
		if u == UsesThermo {
			return specHash + "-" + homeVersion
		}
	}
	return specHash
}

// SpecHashOf 从信封的 specVersion 取回纯 spec 哈希（去掉首页参数后缀）。
func SpecHashOf(specVersion string) string {
	hash, _, _ := strings.Cut(specVersion, "-")
	return hash
}
