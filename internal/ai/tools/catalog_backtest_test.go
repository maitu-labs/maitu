package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"market-thermometer/internal/backtest"
)

type previewBackend struct {
	Backend
	spec backtest.CustomSpec
}

func (b *previewBackend) CustomBacktestPreview(_ context.Context, spec backtest.CustomSpec) (any, error) {
	b.spec = spec
	return map[string]any{}, nil
}

// run_custom_backtest_preview 不传 execLag 时按下一交易日收盘成交，schema 描述写明这个默认值。
func TestCustomBacktestPreviewDefaultsToNextClose(t *testing.T) {
	b := &previewBackend{}
	tool := customBacktestTool(b)
	var params struct {
		Properties map[string]struct {
			Description string `json:"description"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(tool.Parameters, &params); err != nil {
		t.Fatal(err)
	}
	if d := params.Properties["execLag"].Description; !strings.Contains(d, "默认") || !strings.Contains(d, "下一交易日") {
		t.Fatalf("execLag description = %q, want the next-close default documented", d)
	}
	args := `{"target":{"kind":"index","code":"000300"},"from":"2020-01-01","buyRules":[{"type":"rsi","op":"lt","param1":14,"value":30}],"stopLossPct":10}`
	if _, err := tool.Execute(context.Background(), json.RawMessage(args)); err != nil {
		t.Fatal(err)
	}
	if b.spec.ExecLag != 1 {
		t.Fatalf("omitted execLag → %d, want 1", b.spec.ExecLag)
	}
	if _, err := tool.Execute(context.Background(), json.RawMessage(strings.Replace(args, `"from"`, `"execLag":0,"from"`, 1))); err != nil {
		t.Fatal(err)
	}
	if b.spec.ExecLag != 0 {
		t.Fatalf("explicit execLag 0 → %d", b.spec.ExecLag)
	}
}

type multiFactorBackend struct {
	Backend
	spec *backtest.MultiFactorSpec
}

func (b *multiFactorBackend) MultiFactorPreview(_ context.Context, spec backtest.MultiFactorSpec) (any, error) {
	b.spec = &spec
	return map[string]any{}, nil
}

// run_multifactor_preview 的 screen 与选股页同口径：schema 列出条件，参数透传到回测方案，未知键与基金类别被拒绝。
func TestMultiFactorPreviewAcceptsScreen(t *testing.T) {
	b := &multiFactorBackend{}
	tool := multiFactorTool(b)
	var params struct {
		Properties map[string]struct {
			Properties map[string]json.RawMessage `json:"properties"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(tool.Parameters, &params); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"peMax", "pePctMax", "mvMin", "industry", "board", "industryPePctMax", "aboveMa200", "watched"} {
		if _, ok := params.Properties["screen"].Properties[key]; !ok {
			t.Errorf("screen schema missing %s", key)
		}
	}
	from := time.Now().AddDate(-1, 0, 0).Format(time.DateOnly)
	args := `{"from":"` + from + `","weights":{"value":1},"screen":{"pePctMax":30,"mvMin":50,"industry":"银行","aboveMa200":"1"}}`
	if _, err := tool.Execute(context.Background(), json.RawMessage(args)); err != nil {
		t.Fatal(err)
	}
	s := b.spec.Screen
	if s == nil || s.PEPctMax == nil || *s.PEPctMax != 30 || *s.MVMin != 50 || s.Industry != "银行" || s.AboveMA200 != "1" || s.Kind != "stock" {
		t.Fatalf("screen passed to backend: %+v", s)
	}
	for _, bad := range []string{
		`{"from":"` + from + `","weights":{"value":1},"screen":{"magic":1}}`,
		`{"from":"` + from + `","weights":{"value":1},"screen":{"kind":"fund","peMax":10}}`,
		// 带 screen 时期数上限更低：约 3 年月频超过上限
		`{"from":"` + time.Now().AddDate(-3, 0, 0).Format(time.DateOnly) + `","weights":{"value":1},"screen":{"peMax":20}}`,
	} {
		if _, err := tool.Execute(context.Background(), json.RawMessage(bad)); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	// 空 screen 等价于不带条件
	b.spec = nil
	if _, err := tool.Execute(context.Background(), json.RawMessage(`{"from":"`+from+`","weights":{"value":1},"screen":{}}`)); err != nil || b.spec.Screen != nil {
		t.Fatalf("empty screen: %v %+v", err, b.spec)
	}
}

func TestPreviewRejectsInvalidAssumptions(t *testing.T) {
	b := &previewBackend{}
	tool := customBacktestTool(b)
	const base = `{"target":{"kind":"index","code":"000300"},"from":"2020-01-01","buyRules":[{"type":"rsi","op":"lt","param1":14,"value":30}],"stopLossPct":10`
	for _, extra := range []string{
		`"positionPct":30`, `"positionPct":0`, `"positionPct":null`, `"positionPct":-1`, `"buyLogic":"xor"`,
		`"costBps":201`, `"trailingPct":-1`, `"takeProfitPct":301`,
		`"sellRules":[{"type":"breakout","op":"bad","param1":20}]`,
		`"sellRules":[{"type":"unknown","op":"lt"}]`,
		`"sellRules":[{"type":"rsi","op":"gt","param1":1,"value":70}]`,
		`"sellRules":[{"type":"thermo","op":"gt","value":101}]`,
		`"sellRules":[{"type":"ma_cross","op":"cross_up","param1":10}]`,
	} {
		b.spec = backtest.CustomSpec{}
		if _, err := tool.Execute(t.Context(), json.RawMessage(base+","+extra+"}")); err == nil || b.spec.From != "" {
			t.Errorf("错误参数进入了回测：%s", extra)
		}
	}
	for extra, want := range map[string]float64{"": 1, `,"positionPct":0.3`: 0.3} {
		if _, err := tool.Execute(t.Context(), json.RawMessage(base+extra+"}")); err != nil || b.spec.PositionPct != want {
			t.Fatalf("仓位 %s 得到 %v, %v", extra, b.spec.PositionPct, err)
		}
	}
	if !strings.Contains(string(tool.Parameters), "0.3") || !strings.Contains(string(tool.Parameters), "回撤 ≥") {
		t.Fatal("缺少仓位或回撤方向说明")
	}
}

func TestPreviewRequiresNumericThreshold(t *testing.T) {
	b := &previewBackend{}
	tool := customBacktestTool(b)
	for rule, valid := range map[string]bool{
		`{"type":"rsi","op":"gt","param1":14,"value":null}`:     false,
		`{"type":"thermo","op":"gt"}`:                           false,
		`{"type":"kdj","op":"gt","param1":9}`:                   false,
		`{"type":"roc","op":"cross_up","param1":3,"value":"0"}`: false,
		`{"type":"rsi","op":"gt","param1":14,"value":0}`:        true,
		`{"type":"kdj","op":"cross_up","param1":9}`:             true,
		`{"type":"breakout","op":"lt","param1":5}`:              true,
		`{"type":"macd","op":"cross_down"}`:                     true,
		`{"type":"price_ma","op":"gt","param1":60,"unknown":1}`: false,
	} {
		b.spec = backtest.CustomSpec{}
		_, err := tool.Execute(t.Context(), json.RawMessage(`{"target":{"kind":"index","code":"000300"},"from":"2020-01-01","buyRules":[`+rule+`],"stopLossPct":8}`))
		if (err == nil) != valid || (b.spec.From != "") != valid {
			t.Errorf("规则 %s, valid=%v, err=%v", rule, valid, err)
		}
	}
}
