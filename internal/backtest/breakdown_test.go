package backtest

import (
	"math"
	"testing"
)

func same(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func TestDecomposeYears(t *testing.T) {
	dates := []string{"2020-12-30", "2020-12-31", "2021-01-04", "2021-06-30", "2021-12-31", "2022-01-04", "2022-03-01"}
	equity := []float64{1, 1.1, 1.2, 1.32, 1.21, 1.21, 0.968}
	bench := []float64{100, 100, 110, 120, 130, 130, 117}
	b := Decompose(dates, equity, nil, bench)
	if len(b.Years) != 3 {
		t.Fatalf("years = %+v", b.Years)
	}
	// 2020：首年从区间第一天算；2021：从 2020 年最后一个交易日算；2022：从 2021 年最后一个交易日算。
	want := []struct {
		year       string
		ret, bench float64
		days       int
	}{{"2020", 0.1, 0, 2}, {"2021", 0.1, 0.3, 3}, {"2022", -0.2, -0.1, 2}}
	for i, w := range want {
		y := b.Years[i]
		if y.Year != w.year || !same(y.Ret, w.ret) || y.Bench == nil || !same(*y.Bench, w.bench) || y.Days != w.days {
			t.Fatalf("year %d = %+v (bench %v), want %+v", i, y, y.Bench, w)
		}
		// 只有区间首末两年会标“不满一年”；中间年份交易日少也是整年。
		if wantPartial := i != 1; y.Partial != wantPartial {
			t.Fatalf("year %s partial = %v, want %v", y.Year, y.Partial, wantPartial)
		}
	}
	if b.Rebalances != 0 || len(b.Top) != 0 || b.Worst != nil {
		t.Fatalf("no position series should give no rebalances: %+v", b)
	}
}

func TestDecomposeYearsFullYearNotPartial(t *testing.T) {
	var dates []string
	var equity []float64
	day := 0
	for _, y := range []string{"2019", "2020"} {
		for i := 0; i < 240; i++ {
			dates = append(dates, y+"-"+pad2(1+i/20)+"-"+pad2(1+i%20))
			equity = append(equity, 1+float64(day)*0.001)
			day++
		}
	}
	b := Decompose(dates, equity, nil, nil)
	if len(b.Years) != 2 || b.Years[0].Partial || b.Years[1].Partial {
		t.Fatalf("full years marked partial: %+v", b.Years)
	}
	if b.Years[0].Bench != nil {
		t.Fatal("bench must be nil when no benchmark series")
	}
}

func pad2(n int) string {
	return string(rune('0'+n/10)) + string(rune('0'+n%10))
}

func TestDecomposeRebalancesRankedByContribution(t *testing.T) {
	dates := []string{"2021-01-04", "2021-01-05", "2021-01-06", "2021-01-07", "2021-01-08", "2021-01-11", "2021-01-12", "2021-01-13", "2021-01-14"}
	// 信号次日成交，目标序列已经按成交日对齐。
	position := []float64{0, 0.5, 0.5, 1, 1, 0, 0, 0.8, 0.8}
	equity := []float64{1, 1.01, 1.02, 1.10, 1.05, 1.05, 1.05, 1.05, 1.20}
	bench := []float64{10, 10, 10, 11, 10, 9, 9, 10, 11.5}
	b := Decompose(dates, equity, position, bench)
	if b.Rebalances != 4 {
		t.Fatalf("rebalances = %d", b.Rebalances)
	}
	// 从本次成交收盘到下一次成交收盘。
	//   建仓 0→0.5：[1,3] 1.01→1.10；加到 1：[3,5] 1.10→1.05；清仓：[5,7] 不涨不跌；再建 0.8：[7,8] 1.05→1.20。
	// 只收这段收益为正的，按收益从高到低：再建 0.8、建仓 0.5；清仓那段为 0 不算贡献。
	if len(b.Top) != 2 {
		t.Fatalf("top = %+v", b.Top)
	}
	if b.Top[0].Date != "2021-01-13" || b.Top[0].From != 0 || b.Top[0].To != 0.8 || !same(b.Top[0].Ret, 1.20/1.05-1) || b.Top[0].Until != "2021-01-14" {
		t.Fatalf("top[0] = %+v", b.Top[0])
	}
	if b.Top[0].Bench == nil || !same(*b.Top[0].Bench, 0.15) {
		t.Fatalf("top[0] bench = %v", b.Top[0].Bench)
	}
	if b.Top[1].Date != "2021-01-05" || b.Top[1].From != 0 || b.Top[1].To != 0.5 || !same(b.Top[1].Ret, 1.10/1.01-1) || b.Top[1].Until != "2021-01-07" {
		t.Fatalf("top[1] = %+v", b.Top[1])
	}
	if b.Worst == nil || b.Worst.Date != "2021-01-07" || b.Worst.From != 0.5 || b.Worst.To != 1 || !same(b.Worst.Ret, 1.05/1.10-1) {
		t.Fatalf("worst = %+v", b.Worst)
	}
}

func TestDecomposeTopKeepsAtMostThree(t *testing.T) {
	dates := []string{"a1", "a2", "a3", "a4", "a5", "a6"}
	position := []float64{1, 0.5, 1, 0.5, 1, 0.5}
	equity := []float64{1, 1.1, 1.3, 1.6, 2.0, 2.1}
	b := Decompose(dates, equity, position, nil)
	if b.Rebalances != 6 || len(b.Top) != 3 {
		t.Fatalf("breakdown = %+v", b)
	}
	if b.Top[0].Ret < b.Top[1].Ret || b.Top[1].Ret < b.Top[2].Ret {
		t.Fatalf("top not sorted: %+v", b.Top)
	}
	if b.Top[0].Date != "a4" || !same(b.Top[0].Ret, 2.0/1.6-1) {
		t.Fatalf("top[0] = %+v", b.Top[0])
	}
	if b.Worst != nil {
		t.Fatalf("no losing segment, worst = %+v", b.Worst)
	}
}

func TestDecomposeHoldHasSingleRebalanceAndNoWorst(t *testing.T) {
	dates := []string{"2021-01-04", "2021-01-05", "2021-01-06"}
	b := Decompose(dates, []float64{1, 1.02, 1.03}, []float64{1, 1, 1}, nil)
	if b.Rebalances != 1 || len(b.Top) != 1 || b.Worst != nil || !same(b.Top[0].Ret, 0.03) {
		t.Fatalf("hold breakdown = %+v", b)
	}
}

func TestDecomposeEmptyAndMismatched(t *testing.T) {
	if b := Decompose(nil, nil, nil, nil); len(b.Years) != 0 || len(b.Top) != 0 {
		t.Fatalf("empty = %+v", b)
	}
	if b := Decompose([]string{"2021-01-04"}, []float64{1, 2}, nil, nil); len(b.Years) != 0 {
		t.Fatalf("mismatched equity should give nothing: %+v", b)
	}
}

func TestDecomposeIgnoresSmallDrift(t *testing.T) {
	dates := []string{"d1", "d2", "d3", "d4", "d5", "d6"}
	// 仓位每天微调（不到 5 个百分点）不算调仓；累计漂移到 5 个百分点以上才算一次，调整前仓位按上一次调仓后的值。
	position := []float64{0.70, 0.71, 0.73, 0.76, 0.80, 0}
	equity := []float64{1, 1.01, 1.02, 1.03, 1.04, 1.05}
	b := Decompose(dates, equity, position, nil)
	if b.Rebalances != 3 {
		t.Fatalf("rebalances = %d (%+v)", b.Rebalances, b)
	}
	if len(b.Top) == 0 || b.Top[0].Date != "d1" || b.Top[0].From != 0 || b.Top[0].To != 0.70 || b.Top[0].Until != "d4" {
		t.Fatalf("top = %+v", b.Top)
	}
	for _, s := range b.Top {
		if s.Date == "d4" && (s.From != 0.70 || s.To != 0.76) {
			t.Fatalf("drift rebalance = %+v", s)
		}
	}
}
