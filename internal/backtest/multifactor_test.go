package backtest

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"testing"
	"time"
)

// fakeMF 是内存多股夹具：截面按日期给出，日线按代码给出。
type fakeMF struct {
	cross    map[string][]MFStock
	bars     map[string][]MFBar
	delisted map[string]string
	calls    []string
}

func (f *fakeMF) CrossSection(_ context.Context, date string) ([]MFStock, error) {
	f.calls = append(f.calls, date)
	return f.cross[date], nil
}

func (f *fakeMF) Bars(_ context.Context, codes []string, from, to string) (map[string][]MFBar, error) {
	out := map[string][]MFBar{}
	for _, c := range codes {
		for _, b := range f.bars[c] {
			if b.Date >= from && b.Date <= to {
				out[c] = append(out[c], b)
			}
		}
	}
	return out, nil
}

func (f *fakeMF) Delistings(context.Context) (map[string]string, error) { return f.delisted, nil }

func mfDays(n int) []string {
	var out []string
	for d := time.Date(2025, 1, 2, 0, 0, 0, 0, time.UTC); len(out) < n; d = d.AddDate(0, 0, 1) {
		if d.Weekday() != time.Saturday && d.Weekday() != time.Sunday {
			out = append(out, d.Format(time.DateOnly))
		}
	}
	return out
}

func flatBars(days []string, prices map[int]float64, base float64) []MFBar {
	var out []MFBar
	p := base
	for i, d := range days {
		if v, ok := prices[i]; ok {
			p = v
		}
		out = append(out, MFBar{Date: d, Close: p, Mult: 1})
	}
	return out
}

func stock(code string, mom float64) MFStock {
	return MFStock{Code: code, Name: "股票" + code, Traded: true, Close: 10, Ret20: new(mom), Ret60: new(mom)}
}

func mfSpec() MultiFactorSpec {
	return MultiFactorSpec{From: "2025-01-01", Weights: map[string]float64{"momentum": 100}, Rebalance: "monthly", TopN: 3}
}

func benchOf(days []string) map[string]float64 {
	b := map[string]float64{}
	for i, d := range days {
		b[d] = 4000 + float64(i)
	}
	return b
}

func TestMultiFactorNoLookAheadAndNextDayExecution(t *testing.T) {
	days := mfDays(30)
	f := &fakeMF{cross: map[string][]MFStock{}, bars: map[string][]MFBar{}, delisted: map[string]string{}}
	// 决策日 days[0]：A/B/C 动量最好；如果引擎偷看 days[1] 的截面，会选 D/E/F。
	f.cross[days[0]] = []MFStock{stock("A", .3), stock("B", .2), stock("C", .1), stock("D", -.1), stock("E", -.2), stock("F", -.3)}
	f.cross[days[1]] = []MFStock{stock("A", -.3), stock("B", -.2), stock("C", -.1), stock("D", .3), stock("E", .2), stock("F", .1)}
	for _, c := range []string{"B", "C", "D", "E", "F"} {
		f.bars[c] = flatBars(days, nil, 10)
	}
	// A 在成交日 days[1] 收盘已大涨 50%：T+1 收盘成交不能吃到这段涨幅
	f.bars["A"] = flatBars(days, map[int]float64{1: 15, 5: 30}, 10)
	spec := mfSpec()
	res, err := RunMultiFactor(t.Context(), f, spec, days, benchOf(days))
	if err != nil {
		t.Fatal(err)
	}
	decisions := []string{days[0]}
	for _, r := range res.Rebalances[1:] {
		decisions = append(decisions, r.Decision)
	}
	if !slices.Equal(f.calls, decisions) || slices.Contains(f.calls, days[1]) {
		t.Fatalf("cross sections requested %v, want decision dates %v only", f.calls, decisions)
	}
	first := res.Rebalances[0]
	if first.Decision != days[0] || first.Exec != days[1] || len(first.Picks) != 3 || first.Picks[0].Code != "A" || first.Picks[2].Code != "C" {
		t.Fatalf("first rebalance: %+v", first)
	}
	if res.Equity[1] != 1 {
		t.Fatalf("exec-day NAV should not include the decision-to-exec jump: %v", res.Equity[1])
	}
	// days[5]: A 15 → 30（+100%），1/3 仓位 → 净值 1 + 1/3
	if math.Abs(res.Equity[5]-(1+1.0/3)) > 1e-9 {
		t.Fatalf("NAV after A doubles: %v", res.Equity[5])
	}
}

func TestMultiFactorDelistingLiquidationAndCosts(t *testing.T) {
	days := mfDays(25)
	f := &fakeMF{cross: map[string][]MFStock{}, bars: map[string][]MFBar{}, delisted: map[string]string{"X": days[6]}}
	f.cross[days[0]] = []MFStock{stock("X", .5), stock("Y", .4), stock("Z", .3), stock("W", .1)}
	f.bars["Y"] = flatBars(days, nil, 10)
	f.bars["Z"] = flatBars(days, nil, 10)
	f.bars["W"] = flatBars(days, nil, 10)
	f.bars["X"] = flatBars(days[:7], map[int]float64{4: 5}, 10) // 退市前跌 50%，days[6] 为最后交易日
	spec := mfSpec()
	spec.CostBps, spec.StampDutyBps = 10, 5
	res, err := RunMultiFactor(t.Context(), f, spec, days, benchOf(days))
	if err != nil {
		t.Fatal(err)
	}
	buyCost := 1 - 1/1.001
	if math.Abs(res.Equity[1]-1/1.001) > 1e-12 || math.Abs(res.Rebalances[0].Cost-buyCost) > 1e-12 {
		t.Fatalf("buy cost: nav=%v cost=%v", res.Equity[1], res.Rebalances[0].Cost)
	}
	if len(res.Liquidations) != 1 || res.Liquidations[0].Code != "X" || res.Liquidations[0].Date != days[7] {
		t.Fatalf("liquidations: %+v", res.Liquidations)
	}
	// X 1/3 仓位跌一半后清算为现金，之后净值保持不变
	want := (1 / 1.001) * (1 - 1.0/6)
	if math.Abs(res.Equity[7]-want) > 1e-9 || math.Abs(res.Equity[10]-want) > 1e-9 {
		t.Fatalf("NAV after delisting liquidation: %v / %v want %v", res.Equity[7], res.Equity[10], want)
	}
	total := 0.0
	for _, r := range res.Rebalances {
		total += r.Cost
	}
	if res.Summary.Liquidations != 1 || math.Abs(res.Summary.TotalCost-total) > 1e-12 {
		t.Fatalf("summary: %+v", res.Summary)
	}
}

func TestMultiFactorSellCostsIncludeStampDutyAndTurnover(t *testing.T) {
	days := mfDays(45) // 跨两个月：首日建仓 + 月末调仓
	f := &fakeMF{cross: map[string][]MFStock{}, bars: map[string][]MFBar{}, delisted: map[string]string{}}
	for _, c := range []string{"A", "B", "C", "D", "E", "F"} {
		f.bars[c] = flatBars(days, nil, 10)
	}
	f.cross[days[0]] = []MFStock{stock("A", .3), stock("B", .2), stock("C", .1), stock("D", 0), stock("E", -.1), stock("F", -.2)}
	spec := mfSpec()
	spec.CostBps, spec.StampDutyBps = 10, 5
	decisions := multiFactorDecisions(days, "monthly")
	second := days[decisions[1]]
	f.cross[second] = []MFStock{stock("D", .3), stock("E", .2), stock("F", .1), stock("A", 0), stock("B", -.1), stock("C", -.2)}
	res, err := RunMultiFactor(t.Context(), f, spec, days, benchOf(days))
	if err != nil {
		t.Fatal(err)
	}
	r := res.Rebalances[1]
	v := 1 / 1.001
	sellFee := v * 0.0015
	cash := v - sellFee
	buyFee := cash - cash/1.001
	if math.Abs(r.Cost-(sellFee+buyFee)) > 1e-12 || math.Abs(r.Turnover-(v+cash/1.001)/2/v) > 1e-12 {
		t.Fatalf("full switch cost=%v turnover=%v", r.Cost, r.Turnover)
	}
	if got := []string{r.Picks[0].Code, r.Picks[1].Code, r.Picks[2].Code}; !slices.Equal(got, []string{"D", "E", "F"}) {
		t.Fatalf("second picks %v", got)
	}
}

func TestMultiFactorIndustryCapSuspensionAndFilters(t *testing.T) {
	days := mfDays(10)
	mk := func(code, industry string, mom float64) MFStock {
		s := stock(code, mom)
		s.Industry = industry
		s.AvgAmount = 5e7
		return s
	}
	st := mk("S", "银行", .9)
	st.Name = "*ST 某某"
	thin := mk("T", "医药", .95)
	thin.AvgAmount = 1e6 // 100 万元 < 1000 万元门槛
	halted := mk("H", "医药", .99)
	halted.Traded = false
	cross := []MFStock{mk("A", "银行", .8), mk("B", "银行", .7), mk("C", "银行", .6), mk("D", "汽车", .1), mk("Q", "", .5), st, thin, halted}
	spec := mfSpec()
	spec.MaxPerIndustry, spec.ExcludeST, spec.MinAvgAmount, spec.TopN = 2, true, 1000, 4
	if err := spec.Validate(); err != nil {
		t.Fatal(err)
	}
	picks, universe, _ := SelectMultiFactor(cross, spec)
	codes := []string{}
	for _, p := range picks {
		codes = append(codes, p.Code)
	}
	if universe != 5 || !slices.Equal(codes, []string{"A", "B", "Q", "D"}) {
		t.Fatalf("picks %v universe %d", codes, universe)
	}
	// 成交日停牌：买不进，资金留作现金并计数
	f := &fakeMF{cross: map[string][]MFStock{days[0]: cross[:4]}, bars: map[string][]MFBar{}, delisted: map[string]string{}}
	f.bars["A"] = flatBars(days, nil, 10)
	f.bars["B"] = flatBars(days, nil, 10)
	f.bars["C"] = append([]MFBar{f.bars["A"][0]}, flatBars(days[2:], nil, 10)...) // days[1] 停牌
	spec.MaxPerIndustry, spec.TopN = 0, 3
	res, err := RunMultiFactor(t.Context(), f, spec, days, benchOf(days))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(res.Rebalances[0].BlockedBuys, []string{"C"}) || res.Summary.BlockedBuys != 1 {
		t.Fatalf("blocked buys: %+v", res.Rebalances[0])
	}
	// inv_vol：波动越低权重越高
	lo, hi := stock("L", .5), stock("H2", .4)
	lo.Vol20, hi.Vol20 = new(10.0), new(40.0)
	spec.Weighting, spec.TopN, spec.MinAvgAmount = "inv_vol", 3, 0
	picks, _, _ = SelectMultiFactor([]MFStock{lo, hi, stock("M", .1)}, spec)
	if !(picks[0].Weight > picks[1].Weight) || math.Abs(picks[0].Weight+picks[1].Weight+picks[2].Weight-1) > 1e-12 {
		t.Fatalf("inv vol weights %+v", picks)
	}
}

func TestMultiFactorSpecValidationAndDecisions(t *testing.T) {
	bad := []MultiFactorSpec{
		{From: "2025-01-01", Weights: map[string]float64{"magic": 1}},
		{From: "2025-01-01", Weights: map[string]float64{"value": 0}},
		{From: "2025-01-01", Weights: map[string]float64{"value": 1}, TopN: 60},
		{From: "2025-01-01", Weights: map[string]float64{"value": 1}, Rebalance: "daily"},
		{Weights: map[string]float64{"value": 1}},
	}
	for _, s := range bad {
		if s.Validate() == nil {
			t.Errorf("accepted %+v", s)
		}
	}
	ok := MultiFactorSpec{From: "2025-01-01", Weights: map[string]float64{"value": 30, "momentum": 10}}
	if err := ok.Validate(); err != nil || ok.TopN != 10 || ok.Rebalance != "monthly" || ok.Weighting != "equal" || ok.Weights["value"] != .75 {
		t.Fatalf("defaults: %+v %v", ok, err)
	}
	days := mfDays(70)
	monthly, weekly, biweekly := multiFactorDecisions(days, "monthly"), multiFactorDecisions(days, "weekly"), multiFactorDecisions(days, "biweekly")
	if len(monthly) != 4 || days[monthly[1]] != "2025-01-31" || len(weekly) != 15 || len(biweekly) != 8 {
		t.Fatalf("decisions monthly=%v weekly=%d biweekly=%d", monthly, len(weekly), len(biweekly))
	}
}

func TestMultiFactorReportsNeutralFactors(t *testing.T) {
	spec := MultiFactorSpec{From: "2025-01-01", Weights: map[string]float64{"quality": 50, "momentum": 50}, TopN: 3}
	if err := spec.Validate(); err != nil {
		t.Fatal(err)
	}
	_, _, neutral := SelectMultiFactor([]MFStock{stock("A", .1), stock("B", .2), stock("C", .3)}, spec)
	if !slices.Equal(neutral, []string{"quality"}) {
		t.Fatalf("neutral factors %v", neutral)
	}
}

// v6.1 P2-8：基准序列里混进的节假日（截面里没有一只当天有日线）不当决策日，顺延到下一天，不会整期空仓。
func TestMultiFactorDefersDecisionOnHoliday(t *testing.T) {
	days := mfDays(30)
	f := &fakeMF{cross: map[string][]MFStock{}, bars: map[string][]MFBar{}, delisted: map[string]string{}}
	closed := func(code string) MFStock { s := stock(code, .1); s.Traded = false; return s }
	f.cross[days[0]] = []MFStock{closed("A"), closed("B"), closed("C"), closed("D")}
	f.cross[days[1]] = []MFStock{stock("A", .3), stock("B", .2), stock("C", .1), stock("D", -.1)}
	for _, c := range []string{"A", "B", "C", "D"} {
		f.bars[c] = flatBars(days[1:], nil, 10)
	}
	f.bars["A"] = flatBars(days[1:], map[int]float64{4: 20}, 10) // days[5] A 翻倍
	res, err := RunMultiFactor(t.Context(), f, mfSpec(), days, benchOf(days))
	if err != nil {
		t.Fatal(err)
	}
	first := res.Rebalances[0]
	if first.Decision != days[1] || first.Exec != days[2] || first.Universe != 4 || len(first.Picks) != 3 || first.Picks[0].Code != "A" {
		t.Fatalf("first rebalance should be deferred to %s: %+v", days[1], first)
	}
	if len(f.calls) < 2 || f.calls[0] != days[0] || f.calls[1] != days[1] {
		t.Fatalf("cross sections requested %v", f.calls)
	}
	// 买进去了：A 在 days[5] 翻倍，1/3 仓位 → 净值 1 + 1/3（原来休市日决策会整期空仓，净值一直是 1）
	if math.Abs(res.Equity[5]-(1+1.0/3)) > 1e-9 {
		t.Fatalf("NAV after deferred buy: %v", res.Equity[5])
	}
	for _, r := range res.Rebalances {
		if r.Decision == days[0] {
			t.Fatalf("holiday should not be a decision: %+v", r)
		}
	}
}

// v6.1 P2b：顺延的决策正好撞上下一个正常决策日时，丢掉顺延的旧一期，不会先调新一期、第二天又按旧一期再调一次。
func TestMultiFactorDropsDeferredDecisionWhenNextDecisionArrives(t *testing.T) {
	days := mfDays(30) // days[0] 是周四，days[1] 周五（周频的第一个周末决策日），days[6] 是下一个周五
	f := &fakeMF{cross: map[string][]MFStock{}, bars: map[string][]MFBar{}, delisted: map[string]string{}}
	closed := func(code string) MFStock { s := stock(code, .1); s.Traded = false; return s }
	f.cross[days[0]] = []MFStock{closed("A"), closed("B"), closed("C"), closed("D")}
	f.cross[days[1]] = []MFStock{stock("A", .3), stock("B", .2), stock("C", .1), stock("D", -.1)}
	for _, c := range []string{"A", "B", "C", "D"} {
		f.bars[c] = flatBars(days[1:], nil, 10)
	}
	spec := mfSpec()
	spec.Rebalance = "weekly"
	res, err := RunMultiFactor(t.Context(), f, spec, days, benchOf(days))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Rebalances) < 2 || res.Rebalances[0].Decision != days[1] || res.Rebalances[0].Exec != days[2] || res.Rebalances[1].Decision != days[6] {
		t.Fatalf("rebalances = %+v", res.Rebalances)
	}
	if slices.Contains(f.calls, days[2]) {
		t.Fatalf("the dropped deferred decision ran on %s: calls %v", days[2], f.calls)
	}
}

// 同一份数据回测两次，结果逐字节相同：持仓市值按代码顺序相加，不跟着 map 的遍历顺序变。
func TestMultiFactorResultIsReproducible(t *testing.T) {
	days := mfDays(60)
	f := &fakeMF{cross: map[string][]MFStock{}, bars: map[string][]MFBar{}, delisted: map[string]string{"C03": days[20], "C07": days[20]}}
	var cross []MFStock
	for i := range 12 {
		code := fmt.Sprintf("C%02d", i)
		cross = append(cross, stock(code, float64(i)/100))
		prices := map[int]float64{}
		for d := range days {
			prices[d] = 10 * (1 + 0.37*math.Sin(float64(d*(i+3))/7.3)) // 各不相同、除不尽的价格
		}
		f.bars[code] = flatBars(days, prices, 10)
	}
	for _, d := range days {
		f.cross[d] = cross
	}
	spec := mfSpec()
	spec.Rebalance, spec.TopN, spec.CostBps = "weekly", 10, 7
	first := ""
	for i := range 8 {
		res, err := RunMultiFactor(t.Context(), f, spec, days, benchOf(days))
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(res)
		if i == 0 {
			first = string(raw)
			if len(res.Liquidations) < 2 || len(res.Rebalances) < 5 {
				t.Fatalf("夹具没有走到清算和多次调仓：%d / %d", len(res.Liquidations), len(res.Rebalances))
			}
		} else if string(raw) != first {
			t.Fatalf("第 %d 次回测的结果与第一次不同", i+1)
		}
	}
}

// 多个权重归一化的结果每次都一样（按固定顺序求和），已经归一化过的再校验一遍也不变。
func TestMultiFactorWeightsNormalizeStably(t *testing.T) {
	raw := map[string]float64{"value": 0.1, "quality": 0.2, "momentum": 0.3, "lowVol": 0.7, "growth": 0.11, "dividend": 0.13, "pb": 0.17}
	normalize := func(in map[string]float64) string {
		spec := mfSpec()
		spec.Weights = map[string]float64{}
		for k, v := range in {
			spec.Weights[k] = v
		}
		if err := spec.Validate(); err != nil {
			t.Fatal(err)
		}
		js, _ := json.Marshal(spec.Weights)
		return string(js)
	}
	first := normalize(raw)
	for i := range 300 {
		if got := normalize(raw); got != first {
			t.Fatalf("第 %d 次归一化的权重不同：\n%s\n%s", i+2, got, first)
		}
	}
	var once map[string]float64
	if err := json.Unmarshal([]byte(first), &once); err != nil {
		t.Fatal(err)
	}
	if again := normalize(once); again != first {
		t.Fatalf("归一化过的权重再校验一遍变了：\n%s\n%s", again, first)
	}
}
