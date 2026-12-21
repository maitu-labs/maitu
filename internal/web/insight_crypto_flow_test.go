package web

import (
	"strings"
	"testing"
	"time"

	"market-thermometer/internal/ai/facts"
	"market-thermometer/internal/job"
)

// v8-G5：有主动买卖比、大户持仓多空比时，事实包带上这两项，规则版逐项引用、不写买卖方向字样；没有时不出现、不补说明。
func TestCryptoDerivRuleFlowFacts(t *testing.T) {
	now := time.Date(2026, 12, 21, 16, 0, 0, 0, time.UTC)
	h := time.Hour.Milliseconds()
	for name, c := range map[string]struct {
		taker, top float64
		want       []string
	}{
		"卖盘占优": {0.95, 1.99, []string{"主动买卖比 0.95", "主动卖盘占优", "大户持仓多空比 1.99", "大户多头持仓多于空头持仓"}},
		"买盘占优": {1.08, 0.88, []string{"主动买卖比 1.08", "主动买盘占优", "大户持仓多空比 0.88", "大户空头持仓多于多头持仓"}},
	} {
		d := cdSample(now, 0.0001, 0.1095, 1.85)
		d.Taker = []job.DerivativesTaker{{T: now.UnixMilli() - h, Ratio: c.taker}}
		d.TopPosition = []job.DerivativesLSR{{T: now.UnixMilli() - h, Ratio: c.top}}
		p := cryptoDerivFacts(d, now)
		text := cryptoDerivRule(p)
		for _, w := range c.want {
			if !strings.Contains(text, w) {
				t.Errorf("%s：规则版缺少 %q：\n%s", name, w, text)
			}
		}
		if directionWords.MatchString(text) {
			t.Errorf("%s：规则版不能写买卖方向字样：\n%s", name, text)
		}
		if res := facts.Cite(text, p, facts.Options{}); res.Voided || len(res.Removed) > 0 {
			t.Errorf("%s：规则版没通过引用核对 %+v\n%s", name, res.Removed, text)
		}
		for _, label := range []string{cdTaker, cdTopPos} {
			found := false
			for _, f := range p.Facts {
				if f.Label == label {
					found = strings.Contains(text, "["+f.ID+"]")
				}
			}
			if !found {
				t.Errorf("%s：规则版没有引用 %s", name, label)
			}
		}
	}
	// 没有这两条序列（交易所不提供或已过期）：事实包里没有，规则版也不提。
	d := cdSample(now, 0.0001, 0.1095, 1.85)
	text := cryptoDerivRule(cryptoDerivFacts(d, now))
	if strings.Contains(text, "主动买卖比") || strings.Contains(text, "大户持仓多空比") {
		t.Fatalf("没有数据时不应出现：\n%s", text)
	}
}
