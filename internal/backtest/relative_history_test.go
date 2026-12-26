package backtest

import (
	"strings"
	"testing"
	"time"

	"market-thermometer/internal/screen"
)

func TestRelativeHistoryTradingYear(t *testing.T) {
	open := func(d time.Time) bool {
		return d.Weekday() != time.Saturday && d.Weekday() != time.Sunday && d.Format(time.DateOnly) != "2023-01-02"
	}
	r := MultiFactorResult{
		Spec:       MultiFactorSpec{From: "2023-01-03", To: "2023-12-29"},
		Dates:      []string{"2023-01-03", "2023-12-29"},
		Equity:     []float64{1, 0.9},
		Bench:      []float64{1, 1},
		Rebalances: []MFRebalance{{Decision: "2023-01-03", Universe: 20}},
	}
	check := func(partial bool) {
		t.Helper()
		r.Yearly = yearlyStats(r.Dates, r.Equity, r.Bench)
		if got := RelativeHistoryOf(r, open).Years[0].Partial; got != partial {
			t.Fatalf("请求 %s 至 %s，实际 %v，部分年度=%v", r.Spec.From, r.Spec.To, r.Dates, got)
		}
	}
	check(false)
	r.Spec.From, r.Spec.To = "2023-01-01", "2023-12-31"
	check(false)
	r.Dates[1] = "2023-12-28"
	check(true)
	r.Dates[0], r.Dates[1] = "2023-01-04", "2023-12-29"
	check(true)
}

func TestRelativeHistoryCalendarGap(t *testing.T) {
	r := MultiFactorResult{
		Dates:  []string{"2020-01-02", "2020-12-31", "2022-01-04", "2022-12-30", "2023-01-03", "2023-12-29"},
		Equity: []float64{1, .95, .90, .86, .84, .80},
		Bench:  []float64{1, 1, 1, 1, 1, 1},
	}
	for i := 0; i < len(r.Dates); i += 2 {
		r.Rebalances = append(r.Rebalances, MFRebalance{Decision: r.Dates[i], Universe: 20})
	}
	r.Yearly = yearlyStats(r.Dates, r.Equity, r.Bench)
	open := func(d time.Time) bool {
		return d.Weekday() != time.Saturday && d.Weekday() != time.Sunday && (d.Month() != time.January || d.Day() > 2 && d.Format(time.DateOnly) != "2022-01-03")
	}
	h := RelativeHistoryOf(r, open)
	if len(h.Years) != 4 || h.Years[1].Year != "2021" || !h.Years[1].Missing || h.Longest != 3 || h.Current != 3 || h.Peak != "2022-01-04" {
		t.Fatalf("不应跨过完全没有日历的年份 %+v", h)
	}
	if y := h.Years[2]; !y.Partial || y.Excess != r.Equity[3]/r.Equity[2]-1 || h.Years[3].Partial {
		t.Fatalf("缺上年底基点的年度应仅算本年片段 %+v", h.Years)
	}
}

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
	open := func(d time.Time) bool { return d.Month() != time.January || d.Day() != 1 }
	h := RelativeHistoryOf(r, open)
	if h.From != r.Dates[0] || h.To != r.Dates[8] || h.Longest != 4 || h.Peak != "2020-12-31" || h.Last != h.To || h.Current != 4 ||
		len(h.Years) != 4 || h.Years[0].Partial || !h.Years[3].Partial {
		t.Fatalf("收复后再创新高、末段未收复 %+v", h)
	}
	// 即使仍有别的因子能选出股票，整年质量都记中性也不能拿来算输赢或跨年接续。
	r.Rebalances[2].Neutral = []string{"quality"}
	h = RelativeHistoryOf(r, open)
	if !h.Years[2].Missing || h.Longest != 2 || h.Current != 1 || h.Last != "2019-12-31" || h.Peak != "2019-01-02" {
		t.Fatalf("跨过缺数年份 %+v", h)
	}
	r.Rebalances[0].Universe = 0
	r.Rebalances[3].Universe = 0
	h = RelativeHistoryOf(r, open)
	if !h.Years[0].Missing || h.From != "2020-03-03" || h.To != "2020-12-31" || h.Current != 0 {
		t.Fatalf("首尾整年无候选 %+v", h)
	}
	r.Rebalances = nil
	if h := RelativeHistoryOf(r, open); h.From != "" || !h.Years[0].Missing {
		t.Fatal("全段无候选应隐藏统计并标明缺数据")
	}
}
