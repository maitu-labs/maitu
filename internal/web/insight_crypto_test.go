package web

import (
	"regexp"
	"strings"
	"testing"
	"time"

	"market-thermometer/internal/ai/facts"
	"market-thermometer/internal/job"
)

func cdSample(now time.Time, rate float64, annual float64, ratio float64) job.CryptoDerivatives {
	h := time.Hour.Milliseconds()
	end := now.UnixMilli()
	d := job.CryptoDerivatives{Symbol: "BTCUSDT", Venue: "okx", Days: 7}
	for i := 20; i >= 0; i-- { // 7 天 21 期，每 8 小时一期；前面 4 期为负
		r := rate
		if i > 16 {
			r = -0.00002
		}
		a := r * 3 * 365
		if i == 0 {
			a = annual
		}
		d.Funding = append(d.Funding, job.DerivativesFunding{T: end - int64(i)*8*h, Rate: r, Annualized: &a})
	}
	d.Settled = &d.Funding[len(d.Funding)-1]
	long := ratio / (1 + ratio)
	short := 1 - long
	for i := 48; i >= 0; i-- {
		d.LSR = append(d.LSR, job.DerivativesLSR{T: end - int64(i)*h, Ratio: ratio - float64(i)*0.005, LongPct: &long, ShortPct: &short})
		d.OI = append(d.OI, job.DerivativesOI{T: end - int64(i)*h, OIUSD: 3.2e9 * (1 - float64(i)*0.002)})
	}
	d.Basis = []job.DerivativesBasis{{T: end - h, Perp: 46600, Spot: 46557.78, Basis: 42.22, BasisPct: 42.22 / 46557.78}}
	return d
}

var directionWords = regexp.MustCompile(`偏多|偏空|看多|看空|利好|利空|买入|卖出|做多吧|做空吧`)

// 规则版的每个数字都要带引用且能和事实对上（与 AI 版用同一个核对器），也不写涨跌方向。
func TestCryptoDerivRulePassesCiteCheck(t *testing.T) {
	now := time.Date(2026, 12, 11, 16, 0, 0, 0, time.UTC)
	for name, c := range map[string]struct {
		rate, annual, ratio float64
		want                string
	}{
		"多头付费": {0.0001, 0.1095, 1.85, "多头略多"},
		"多头过热": {0.0004, 0.438, 2.6, "多头明显拥挤"},
		"空头付费": {-0.00008, -0.0876, 0.82, "空头更拥挤"},
		"接近零":  {0.000005, 0.0055, 1.0, "大致平衡"},
	} {
		d := cdSample(now, c.rate, c.annual, c.ratio)
		d.Signals = []job.DerivativesSignal{{Kind: "overheat", Status: "triggered", Venue: "okx", Reasons: []string{"资金费率年化 43.8% ≥ 30%"}}}
		p := cryptoDerivFacts(d, now)
		if p.Empty || len(p.Facts) < 8 {
			t.Fatalf("%s：事实包不完整 %+v", name, p)
		}
		text := cryptoDerivRule(p)
		if !strings.HasPrefix(text, "结论：") || !strings.Contains(text, c.want) {
			t.Errorf("%s：结论不对：\n%s", name, text)
		}
		if directionWords.MatchString(text) {
			t.Errorf("%s：规则版不能写涨跌方向或买卖：\n%s", name, text)
		}
		res := facts.Cite(text, p, facts.Options{})
		if res.Voided || len(res.Removed) > 0 {
			t.Errorf("%s：规则版没通过引用核对 %+v\n%s", name, res.Removed, text)
		}
		for _, label := range []string{cdFundingRate, cdFundingAnnual, cdLSR, cdLongPct, cdLSRPrev, cdOIUSD, cdOIChange, cdBasis, cdSignal} {
			found := false
			for _, f := range p.Facts {
				if f.Label == label {
					found = true
					if !strings.Contains(text, "["+f.ID+"]") {
						t.Errorf("%s：规则版没有引用 %s", name, label)
					}
				}
			}
			if !found {
				t.Errorf("%s：事实包缺少 %s", name, label)
			}
		}
	}
}

func TestCryptoDerivFactsEmptyAndPartial(t *testing.T) {
	now := time.Date(2026, 12, 11, 16, 0, 0, 0, time.UTC)
	p := cryptoDerivFacts(job.CryptoDerivatives{Symbol: "ETHUSDT", Venue: "binance"}, now)
	if !p.Empty || !strings.Contains(p.Reason, "ETHUSDT") {
		t.Fatalf("没有数据时应说明缺什么：%+v", p)
	}
	// 只有多空比（例如资金费率还没同步到）：结论写清缺资金费率，其余照常引用。
	d := cdSample(now, 0.0001, 0.1, 1.3)
	d.Settled, d.Funding, d.Basis = nil, nil, nil
	p = cryptoDerivFacts(d, now)
	text := cryptoDerivRule(p)
	if p.Empty || !strings.Contains(text, "还没有资金费率数据") || !strings.Contains(text, "多空账户比") {
		t.Fatalf("部分数据时的规则版不对：\n%s", text)
	}
	if res := facts.Cite(text, p, facts.Options{}); res.Voided || len(res.Removed) > 0 {
		t.Fatalf("部分数据时的规则版没通过引用核对 %+v\n%s", res.Removed, text)
	}
}

func TestCryptoDerivSubject(t *testing.T) {
	s := &Server{}
	for in, want := range map[string]string{
		"BTCUSDT":         "BTCUSDT:okx",
		"btcusdt":         "BTCUSDT:okx",
		"ETHUSDT:binance": "ETHUSDT:binance",
		"ethusdt:BINANCE": "ETHUSDT:binance",
	} {
		got, err := s.cryptoDerivSubject(in)
		if err != nil || got != want {
			t.Errorf("%q → %q %v，期望 %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "BTC", "BTCUSDT:ftx", "BTCUSDT:okx:x", "../x"} {
		if _, err := s.cryptoDerivSubject(bad); err == nil {
			t.Errorf("%q 应被拒绝", bad)
		}
	}
}

// 永续没开时事实包为空并说清怎么开（页面据此显示“开启永续合约行情”）。
func TestCryptoDerivPackPerpOff(t *testing.T) {
	s := &Server{now: time.Now}
	p, err := s.cryptoDerivPack(t.Context(), "BTCUSDT:okx")
	if err != nil || !p.Empty || !strings.Contains(p.Reason, "永续合约行情还没开启") {
		t.Fatalf("永续没开时应返回空事实包并说明：%+v %v", p, err)
	}
}

func TestCryptoDerivSettlementAndExpiry(t *testing.T) {
	now := time.Date(2026, 12, 31, 16, 0, 0, 0, time.UTC)
	d := cdSample(now, 0.0004, 0.438, 1.85)
	d.Settled = &job.DerivativesFunding{T: now.UnixMilli(), Rate: -0.0003, Annualized: new(-0.3285)}
	d.Signals = []job.DerivativesSignal{{Kind: "freeze", Status: "triggered", Venue: "okx"}}
	current := cryptoDerivRule(cryptoDerivFacts(d, now))
	if !strings.Contains(current, "−0.0300%") || !strings.Contains(current, "−32.85%") || !strings.Contains(current, "冰点") {
		t.Fatalf("未按有效结算解读：%s", current)
	}
	d.Settled = nil
	d.Signals = nil
	p := cryptoDerivFacts(d, now.Add(13*time.Hour))
	for _, f := range p.Facts {
		if f.Label == cdFundingRate || f.Label == cdFundingAnnual || f.Label == cdSignal {
			t.Fatalf("历史数据冒充当前结算：%+v", f)
		}
	}
	text := cryptoDerivRule(p)
	if !strings.Contains(text, "暂无有效结算") || !strings.Contains(text, "近 7 天 21 期") ||
		strings.Contains(text, "拥挤") || strings.Contains(text, "持续付费") {
		t.Fatalf("断更后费率只列历史统计：%s", text)
	}
}

func TestCryptoDerivOutdated(t *testing.T) {
	now := time.Date(2026, 12, 31, 16, 0, 0, 0, time.UTC)
	d := cdSample(now, 0.0004, 0.438, 1.85)
	d.Signals = []job.DerivativesSignal{{Kind: "overheat", Status: "triggered", Venue: "okx"}}
	old := cryptoDerivFacts(d, now)
	if cryptoDerivOutdated(old.Facts, cryptoDerivFacts(d, now.Add(time.Minute))) {
		t.Fatal("仅刷新时间变化不应撤掉解读")
	}
	d.Signals[0].Status = "insufficient"
	next := cryptoDerivFacts(d, now.Add(time.Minute))
	if !cryptoDerivOutdated(old.Facts, next) {
		t.Fatal("过热失效后仍沿用旧解读")
	}
	d.Settled = nil
	if !cryptoDerivOutdated(next.Facts, cryptoDerivFacts(d, now.Add(13*time.Hour))) {
		t.Fatal("结算失效后仍沿用旧解读")
	}
}
