package registry

import (
	"math"
	"slices"
	"strings"
	"testing"

	"market-thermometer/internal/backtest"
	"market-thermometer/internal/screen"
)

func TestMultiFactorSummaryOriginalPreset(t *testing.T) {
	for _, p := range screen.Presets {
		if p.Factor == "" {
			continue
		}
		f := p.Filter()
		s := backtest.MultiFactorSpec{PresetID: p.ID, Screen: &f, TopN: 10, Rebalance: "monthly", Weighting: "equal"}
		got := MultiFactorSummary(s)
		if !strings.Contains(got, p.Label) || !strings.Contains(got, "原排序") || !strings.Contains(got, "前 10 只") || strings.Contains(got, "打分") {
			t.Errorf("%s 摘要不符：%s", p.ID, got)
		}
		s.PresetID, s.Weights = "", map[string]float64{"quality": 1}
		if got := MultiFactorSummary(s); strings.Contains(got, "原排序") || !strings.Contains(got, "质量 100%") {
			t.Errorf("旧方案误用预设排序：%s", got)
		}
	}
}

func TestBuiltinCatalogIsFixedValidAndUnrecommended(t *testing.T) {
	all := Builtins()
	var keys []string
	for _, b := range all {
		keys = append(keys, b.Key())
		if strings.Contains(b.Name, "推荐") {
			t.Fatalf("内置策略不打推荐标签：%s", b.Name)
		}
		switch b.Kind {
		case KindThermo:
			if b.Params == nil || b.Line == "" {
				t.Fatalf("%s 缺参数或持仓线", b.Key())
			}
			if err := b.Params.Validate(); err != nil {
				t.Fatalf("%s 参数无效：%v", b.Key(), err)
			}
		case KindRule:
			spec := *b.Custom
			if err := backtest.ValidateCustomSpec(&spec); err != nil || spec.Rotation != nil || spec.Plugin != "" {
				t.Fatalf("%s 规则无效：%v", b.Key(), err)
			}
		case KindRotation:
			spec := *b.Rotation
			if err := backtest.ValidateRotationSpec(&spec); err != nil {
				t.Fatalf("%s 轮动无效：%v", b.Key(), err)
			}
		default:
			t.Fatalf("%s 未知 kind %q", b.Key(), b.Kind)
		}
		if _, err := ParseKey(b.Key()); err != nil {
			t.Fatalf("内置 key 无法解析：%v", err)
		}
		if got, ok := LookupBuiltin(b.Key()); !ok || got.Name != b.Name {
			t.Fatalf("LookupBuiltin(%s) = %+v, %v", b.Key(), got, ok)
		}
	}
	want := []string{"builtin:thermo-valuation", "builtin:thermo-layered", "builtin:thermo-signal", "builtin:ma200"}
	if !slices.Equal(keys[:4], want) || len(keys) != 13 {
		t.Fatalf("内置目录顺序：%v", keys)
	}
	seen := map[string]bool{}
	for _, k := range keys {
		if seen[k] {
			t.Fatalf("重复的内置 key %s", k)
		}
		seen[k] = true
	}
	signal, _ := LookupBuiltin("builtin:thermo-signal")
	if signal.Copyable || signal.Homeable {
		t.Fatal("温度计信号持仓只作参照：不能复制、不能设为首页在用")
	}
	// 修改副本不会改到目录本身。
	all[3].Custom.BuyRules[0].Param1 = 120
	if again, _ := LookupBuiltin("builtin:ma200"); again.Custom.BuyRules[0].Param1 != 200 {
		t.Fatal("Builtins 必须每次返回新副本")
	}
}

// 六条条件模板保留原 slug，统一按下一交易日收盘成交。
func TestCustomTemplatesKeepOldIDsAndShape(t *testing.T) {
	var ids []string
	var first Builtin
	for _, b := range Builtins() {
		if b.Kind != KindRule || b.Description == "" || b.Custom == nil {
			continue
		}
		if ids == nil {
			first = b
		}
		ids = append(ids, b.Slug)
		if b.Custom.Target.Code != "000300" || b.Custom.From != "2014-01-01" || b.Custom.Split != "2021-01-01" || b.Custom.CostBps != 5 || b.Custom.ExecLag != 1 {
			t.Fatalf("模板 %s 的默认参数不对：%+v", b.Slug, b.Custom)
		}
	}
	if !slices.Equal(ids, []string{"phased-dip", "turtle-breakout", "dual-ma", "rsi-dip", "thermo-val", "macd-boll"}) {
		t.Fatalf("模板 id：%v", ids)
	}
	if first.Name != "越跌越买 · 分批建仓" {
		t.Fatalf("越跌越买去掉“（推荐）”：%q", first.Name)
	}
}

func TestSummariesAreDeterministicPlainText(t *testing.T) {
	ma200, _ := LookupBuiltin("builtin:ma200")
	spec := *ma200.Custom
	spec.BuyRules[0].Param1, spec.SellRules[0].Param1 = 120, 120
	got := RuleSummary(spec)
	if !strings.Contains(got, "120 日均线") || !strings.Contains(got, "沪深300 000300") || strings.Contains(got, "200 日均线") {
		t.Fatalf("改成 120 后的白话：%q", got)
	}
	if RuleSummary(spec) != got {
		t.Fatal("summary 必须确定性生成")
	}
	dip, _ := LookupBuiltin("builtin:phased-dip")
	text := RuleSummary(*dip.Custom)
	for _, want := range []string{"大盘温度不高于 30", "，或", "每次加仓 30%", "每次减仓 50%", "再跌 4%", "间隔 5 个交易日", "回落 12%", "回撤 ≥ 12%"} {
		if !strings.Contains(text, want) {
			t.Fatalf("越跌越买的白话缺“%s”：%q", want, text)
		}
	}
	rot, _ := LookupBuiltin("builtin:rotation-size-momentum")
	if got := RotationSummary(*rot.Rotation, map[string]string{"510300": "沪深300ETF"}); !strings.Contains(got, "沪深300ETF 510300") || !strings.Contains(got, "每周") || !strings.Contains(got, "511010") {
		t.Fatalf("轮动白话：%q", got)
	}
	// v6-W7：策略库和一句话建策略的白话是同一个函数，不再各写一套。
	if RuleSummary(spec) != backtest.SummarizeCustomSpec(spec) || RotationSummary(*rot.Rotation, nil) != backtest.SummarizeRotationSpec(*rot.Rotation, nil) {
		t.Fatal("registry 的白话必须和 backtest.Summarize* 一致")
	}
	if got := RuleSummary(backtest.CustomSpec{Target: backtest.CustomTarget{Kind: "index", Code: "000300", Name: "沪深300"}, Plugin: "demo"}); !strings.Contains(got, "外部插件「demo」") {
		t.Fatalf("插件策略白话：%q", got)
	}
	valuation, _ := LookupBuiltin("builtin:thermo-valuation")
	layered, _ := LookupBuiltin("builtin:thermo-layered")
	if v, l := ThermoSummary(*valuation.Params), ThermoSummary(*layered.Params); !strings.Contains(v, "便宜档") || !strings.Contains(l, "底仓 80% / 50% / 20%") {
		t.Fatalf("温度计白话：%q / %q", v, l)
	}
	mf := backtest.MultiFactorSpec{Weights: map[string]float64{"value": 0.6, "quality": 0.4}, Rebalance: "monthly", TopN: 10, Weighting: "equal", ExcludeST: true}
	if got := MultiFactorSummary(mf); !strings.Contains(got, "价值 60%、质量 40%") || !strings.Contains(got, "前 10 只") || !strings.Contains(got, "剔除 ST") {
		t.Fatalf("多因子白话：%q", got)
	}
	if got := Execution(1, 5); got != "下一交易日收盘成交 · 单边万 5" {
		t.Fatalf("成交口径：%q", got)
	}
}

func TestUsesAndSpecVersion(t *testing.T) {
	dip, _ := LookupBuiltin("builtin:phased-dip")
	dual, _ := LookupBuiltin("builtin:dual-ma")
	if got := Uses(KindRule, dip.Custom); !slices.Equal(got, []string{UsesThermo}) {
		t.Fatalf("越跌越买用到大盘温度：%v", got)
	}
	if got := Uses(KindRule, dual.Custom); got == nil || len(got) != 0 {
		t.Fatalf("双均线不用大盘温度，且 uses 是空数组：%#v", got)
	}
	if got := Uses(KindThermo, nil); !slices.Equal(got, []string{UsesThermo}) {
		t.Fatalf("温度计策略：%v", got)
	}
	if got := SpecVersion(KindRule, "aaaaaaaaaaaa", []string{UsesThermo}, "bbbbbbbbbbbb"); got != "aaaaaaaaaaaa-bbbbbbbbbbbb" || SpecHashOf(got) != "aaaaaaaaaaaa" {
		t.Fatalf("用到大盘温度时拼上首页参数版本：%q", got)
	}
	if got := SpecVersion(KindRule, "aaaaaaaaaaaa", []string{}, "bbbbbbbbbbbb"); got != "aaaaaaaaaaaa" {
		t.Fatalf("不用大盘温度时只有 spec 哈希：%q", got)
	}
	if got := SpecVersion(KindThermo, "cccccccccccc", []string{UsesThermo}, "bbbbbbbbbbbb"); got != "cccccccccccc" {
		t.Fatalf("温度计策略的 specVersion 就是参数哈希：%q", got)
	}
}

func TestParseKey(t *testing.T) {
	for _, key := range []string{"builtin:ma200", "cs:12", "mf:3", "thermo:0a1b2c3d4e5f"} {
		if _, err := ParseKey(key); err != nil {
			t.Fatalf("%s: %v", key, err)
		}
	}
	for _, key := range []string{"", "cs:0", "cs:-1", "cs:01", "mf:x", "builtin:", "builtin:MA200", "thermo:../x", "other:1", "cs:1 OR 1=1"} {
		if _, err := ParseKey(key); err == nil {
			t.Fatalf("%q 应被拒绝", key)
		}
	}
}

func TestAlignUsesCommonRangeAndNormalizes(t *testing.T) {
	a := Curve{Key: "a", Name: "早", Dates: []string{"2020-01-01", "2020-01-02", "2020-01-03", "2020-01-06"}, Equity: []float64{1, 2, 4, 8}}
	b := Curve{Key: "b", Name: "晚", Dates: []string{"2020-01-02", "2020-01-03", "2020-01-06", "2020-01-07"}, Equity: []float64{10, 10, 5, 5}}
	bad := Curve{Key: "c", Name: "坏", Err: "没有数据"}
	bench := Curve{Name: "基准", Dates: []string{"2019-12-31", "2020-01-02", "2020-01-06"}, Equity: []float64{100, 110, 121}}
	res := Align([]Curve{a, b, bad}, &bench)
	if res.From != "2020-01-02" || res.To != "2020-01-06" || !slices.Equal(res.Dates, []string{"2020-01-02", "2020-01-03", "2020-01-06"}) {
		t.Fatalf("共同区间：%s–%s %v", res.From, res.To, res.Dates)
	}
	if !slices.Equal(res.Series[0].Equity, []float64{1, 2, 4}) || !slices.Equal(res.Series[1].Equity, []float64{1, 1, 0.5}) {
		t.Fatalf("起点归一：%v %v", res.Series[0].Equity, res.Series[1].Equity)
	}
	if res.Series[2].Error != "没有数据" || len(res.Series[2].Equity) != 0 {
		t.Fatalf("失败的曲线单独报错：%+v", res.Series[2])
	}
	if res.Benchmark == nil || len(res.Benchmark.Equity) != 3 || res.Benchmark.Equity[1] != 1 || math.Abs(res.Benchmark.Equity[2]-1.1) > 1e-9 {
		t.Fatalf("基准缺的日子沿用前一天：%+v", res.Benchmark)
	}
	if res.Series[1].MaxDD == nil || math.Abs(*res.Series[1].MaxDD+0.5) > 1e-9 || res.Series[0].TotalRet == nil || *res.Series[0].TotalRet != 3 {
		t.Fatalf("对齐后重算指标：%+v %+v", res.Series[0], res.Series[1])
	}
	if res.Series[0].Excess != nil || res.Series[0].OwnFrom != "2020-01-01" {
		t.Fatalf("超额与自身区间：%+v", res.Series[0])
	}
	if !strings.Contains(res.Note, "2020-01-02 至 2020-01-06") || !strings.Contains(res.Note, "晚") {
		t.Fatalf("返回里写明实际区间：%q", res.Note)
	}
	if empty := Align([]Curve{bad}, nil); len(empty.Dates) != 0 || empty.Series[0].Error == "" {
		t.Fatalf("全部失败时：%+v", empty)
	}
}
