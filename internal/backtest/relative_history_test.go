package backtest

import (
	"strings"
	"testing"

	"market-thermometer/internal/screen"
)

func TestRelativeHistoryLimits(t *testing.T) {
	days := mfDays(1300)
	p, _ := screen.FindPreset("big-value")
	filter := p.Filter()
	spec := MultiFactorSpec{From: days[0], Screen: &filter, PresetID: p.ID, Weighting: "equal", Rebalance: "monthly"}
	src := resumedPreset{&fakeScreenMF{fakeMF: &fakeMF{}}}
	if _, err := RunMultiFactor(t.Context(), src, spec, days, benchOf(days)); err == nil || !strings.Contains(err.Error(), "上限 48") {
		t.Fatalf("前台仍应限制 48 期 %v", err)
	}
	if res, err := RunPreparedPreset(t.Context(), src, spec, days, benchOf(days)); err != nil || len(res.Rebalances) <= 48 {
		t.Fatalf("后台预备名单应能连续回测 %v", err)
	}
}

func TestRelativeHistory(t *testing.T) {
	r := MultiFactorResult{
		Spec:   MultiFactorSpec{From: "2019-01-01", Weights: map[string]float64{"value": 0.5, "quality": 0.5}},
		Dates:  []string{"2019-01-02", "2019-06-03", "2019-12-31", "2020-03-03", "2020-12-31", "2021-01-04", "2021-12-31", "2022-01-04", "2022-02-08"},
		Equity: []float64{1, 1.1, 1.2, 1.5, 1.7, 1.4, 1.3, 1.6, 1.5},
		Bench:  []float64{1, 1.2, 1.4, 1.5, 1.7, 1.7, 1.7, 1.7, 1.7},

		Rebalances: []MFRebalance{
			{Decision: "2019-01-02", Universe: 50},
			{Decision: "2020-01-02", Universe: 50},
			{Decision: "2021-01-04", Universe: 50},
			{Decision: "2022-01-04", Universe: 50},
		},
	}
	r.Yearly = yearlyStats(r.Dates, r.Equity, r.Bench)
	h := RelativeHistoryOf(r)
	if h.From != r.Dates[0] || h.To != r.Dates[8] || h.Longest != 4 || h.Peak != "2020-12-31" || h.Last != h.To || h.Current != 4 ||
		len(h.Years) != 4 || h.Years[0].Partial || !h.Years[3].Partial {
		t.Fatalf("收复后再创新高、末段未收复 %+v", h)
	}
	// 即使仍有别的因子能选出股票，整年质量都记中性也不能拿来算输赢或跨年接续。
	r.Rebalances[2].Neutral = []string{"quality"}
	h = RelativeHistoryOf(r)
	if !h.Years[2].Missing || h.Longest != 2 || h.Current != 1 || h.Last != "2019-12-31" || h.Peak != "2019-01-02" {
		t.Fatalf("跨过缺数年份 %+v", h)
	}
	r.Rebalances[0].Universe = 0
	r.Rebalances[3].Universe = 0
	h = RelativeHistoryOf(r)
	if !h.Years[0].Missing || h.From != "2020-03-03" || h.To != "2020-12-31" || h.Current != 0 {
		t.Fatalf("首尾整年无候选 %+v", h)
	}
	r.Rebalances = nil
	if h := RelativeHistoryOf(r); h.From != "" || !h.Years[0].Missing {
		t.Fatal("全段无候选应隐藏统计并标明缺数据")
	}
}
