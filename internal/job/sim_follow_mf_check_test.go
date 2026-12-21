package job

import (
	"strings"
	"testing"

	"market-thermometer/internal/strategy/registry"
)

// v7-W5b：多因子“unsupported 不拦自动模拟”改成按体检结果拦，口径和规则策略一致；温度计照旧不拦。
func TestAutoSimBlockMultiFactorFollowsCheck(t *testing.T) {
	mf := func(check string) StrategyDef {
		return StrategyDef{Key: "mf:1", Kind: registry.KindMultiFactor, Source: registry.SourceUser, Check: check}
	}
	if r := AutoSimBlock(mf(CheckPass)); r != "" {
		t.Fatalf("通过应放行：%q", r)
	}
	if r := AutoSimBlock(mf(CheckCaution)); r != "" {
		t.Fatalf("谨慎应放行：%q", r)
	}
	if r := AutoSimBlock(mf(CheckFail)); !strings.Contains(r, "体检未通过") {
		t.Fatalf("未通过应拦：%q", r)
	}
	if r := AutoSimBlock(mf(CheckNone)); !strings.Contains(r, "还没有体检结果") {
		t.Fatalf("未体检应拦：%q", r)
	}
	if r := AutoSimBlock(StrategyDef{Kind: registry.KindThermo, Source: registry.SourceUser, Check: CheckUnsupported}); r != "" {
		t.Fatalf("温度计照旧不拦：%q", r)
	}
}
