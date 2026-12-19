package web

import (
	"encoding/json"
	"strings"
	"testing"

	"market-thermometer/internal/engine"
	"market-thermometer/internal/strategy/registry"
)

// TestThermoBuiltinCopiesKeepPositionRuleAndBacktest：复制温度计内置策略时副本与原策略逐字段相同。
// 分层内置（position.rule 为空，序列化时不写键）复制后 rule 仍为空，不能从 CalibratedParams 继承成 valuation。
// 副本的参数版本与持仓线和原内置一致，用同一套引擎回测，结果必然相同；温度计信号持仓只作参照，不能复制。
func TestThermoBuiltinCopiesKeepPositionRuleAndBacktest(t *testing.T) {
	srv, h, _ := newTestServerWithStore(t)
	req := strategyRequester(t, h)
	ctx := t.Context()
	for _, builtin := range []string{"builtin:thermo-valuation", "builtin:thermo-layered"} {
		var copied struct {
			Key      string            `json:"key"`
			Strategy registry.Strategy `json:"strategy"`
		}
		if err := json.Unmarshal(req("POST", "/api/strategies/"+builtin+"/copy", "", 201), &copied); err != nil {
			t.Fatal(err)
		}
		src, _, _, err := srv.findStrategy(ctx, builtin)
		if err != nil {
			t.Fatal(err)
		}
		dup, _, _, err := srv.findStrategy(ctx, copied.Key)
		if err != nil {
			t.Fatal(err)
		}
		if dup.params.Position.Rule != src.params.Position.Rule || dup.params.ValuationMode != src.params.ValuationMode {
			t.Fatalf("%s 副本的持仓规则 %q / 估值模式 %q，原策略 %q / %q", builtin, dup.params.Position.Rule, dup.params.ValuationMode, src.params.Position.Rule, src.params.ValuationMode)
		}
		if dup.params.Version() != src.params.Version() || dup.line != src.line || dup.env.Summary != src.env.Summary || dup.env.SpecVersion != src.env.SpecVersion {
			t.Fatalf("%s 副本与原策略不一致：version %s/%s line %s/%s", builtin, dup.params.Version(), src.params.Version(), dup.line, src.line)
		}
		if string(dup.specJSON()) != string(src.specJSON()) {
			t.Fatalf("%s 副本的 spec 与原策略不同：\n%s\n%s", builtin, dup.specJSON(), src.specJSON())
		}
	}
	layered, _ := registry.LookupBuiltin("builtin:thermo-layered")
	if layered.Params.Position.Rule != engine.PositionRuleLayered {
		t.Fatal("分层内置的 rule 应为空")
	}
	req("POST", "/api/strategies/builtin:thermo-signal/copy", "", 403)
}

// TestThermoSpecMissingOmitemptyKeysMeansEmpty：新建 / 修改温度计策略时，完整参数里缺 rule / valuationMode 键表示空值
// （分层 / ERP），只提交个别字段时才沿用合并底。
func TestThermoSpecMissingOmitemptyKeysMeansEmpty(t *testing.T) {
	srv, h, _ := newTestServerWithStore(t)
	req := strategyRequester(t, h)
	ctx := t.Context()
	layeredSpec, _ := json.Marshal(engine.LegacyCalibratedParams())
	if strings.Contains(string(layeredSpec), `"rule"`) || strings.Contains(string(layeredSpec), `"valuationMode"`) {
		t.Fatalf("前提：分层参数序列化时不带 rule / valuationMode 键：%s", layeredSpec)
	}
	rule := func(key string) string {
		t.Helper()
		it, _, _, err := srv.findStrategy(ctx, key)
		if err != nil {
			t.Fatal(err)
		}
		return it.params.Position.Rule
	}
	var created struct {
		Key string `json:"key"`
	}
	if err := json.Unmarshal(req("POST", "/api/strategies", `{"kind":"thermo","name":"完整分层参数","spec":`+string(layeredSpec)+`}`, 201), &created); err != nil {
		t.Fatal(err)
	}
	if got := rule(created.Key); got != engine.PositionRuleLayered {
		t.Fatalf("完整参数缺 rule 键应为分层，得到 %q", got)
	}
	var partial struct {
		Key string `json:"key"`
	}
	if err := json.Unmarshal(req("POST", "/api/strategies", `{"kind":"thermo","name":"只改便宜线","spec":{"cheapBelow":25}}`, 201), &partial); err != nil {
		t.Fatal(err)
	}
	if got := rule(partial.Key); got != engine.PositionRuleValuation {
		t.Fatalf("只提交个别字段时沿用内置默认的 valuation，得到 %q", got)
	}
	// 修改：把 valuation 策略改成完整的分层参数（缺 rule 键）后变成分层；只改一个字段时规则不变。
	req("PUT", "/api/strategies/"+partial.Key, `{"spec":`+string(layeredSpec)+`}`, 200)
	if got := rule(partial.Key); got != engine.PositionRuleLayered {
		t.Fatalf("PUT 完整分层参数后应为分层，得到 %q", got)
	}
	req("PUT", "/api/strategies/"+partial.Key, `{"spec":{"position":{"rule":"valuation","baseCheap":0.8,"baseFair":0.5,"baseExpensive":0.2,"step":0.2}}}`, 200)
	req("PUT", "/api/strategies/"+partial.Key, `{"spec":{"cheapBelow":28}}`, 200)
	if got := rule(partial.Key); got != engine.PositionRuleValuation {
		t.Fatalf("只改一个字段时持仓规则不变，得到 %q", got)
	}
}
