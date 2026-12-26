package backtest

import (
	"math"
	"strings"
	"testing"
	"time"
)

// mfCheckFixture 造一段 2018–2025 的多因子回测结果：策略年化 strat、基准年化 bench（按交易日复利），
// 每月一期调仓，每期候选股 universe 只（持股 10 只）。
func mfCheckFixture(strat, bench float64, universe int) MultiFactorResult {
	res := MultiFactorResult{Spec: MultiFactorSpec{TopN: 10}}
	month := ""
	for d := time.Date(2018, 1, 2, 0, 0, 0, 0, time.UTC); d.Year() < 2026; d = d.AddDate(0, 0, 1) {
		if d.Weekday() == time.Saturday || d.Weekday() == time.Sunday {
			continue
		}
		i := float64(len(res.Dates))
		date := d.Format(time.DateOnly)
		res.Dates = append(res.Dates, date)
		res.Equity = append(res.Equity, math.Pow(1+strat, i/242))
		res.Bench = append(res.Bench, math.Pow(1+bench, i/242)*(1+0.2*math.Sin(i/60)))
		if m := date[:7]; m != month {
			month = m
			res.Rebalances = append(res.Rebalances, MFRebalance{Decision: date, Exec: date, Universe: universe})
		}
	}
	return res
}

func checkStatuses(res CheckResult) map[string]string {
	out := map[string]string{}
	for _, it := range res.Items {
		out[it.ID] = it.Status
	}
	return out
}

// 先确认有效样本，达到门槛后才评交易次数、样本外和成本。
func TestCheckMultiFactorPassAndFail(t *testing.T) {
	// 通过：96 期有效调仓（样本外 60 期）；样本外年化 15% 高于基准 5%；成本翻倍后年化 13% 仍跑赢。
	base := mfCheckFixture(0.15, 0.05, 200)
	doubled := mfCheckFixture(0.13, 0.05, 200)
	res, err := CheckMultiFactor(base, doubled, false, "", CheckOptions{})
	if err != nil {
		t.Fatal(err)
	}
	got := checkStatuses(res)
	if len(res.Items) != 3 || got[checkItemTrades] != CheckStatusPass || got[checkItemOOS] != CheckStatusPass || got[checkItemCost] != CheckStatusPass || res.Status != CheckStatusPass {
		t.Fatalf("应全部通过：%s %+v", res.Status, got)
	}
	if res.Backtest == nil || res.Backtest.Split != CheckDefaultSplit || res.Backtest.Unit != "次" || res.Backtest.Trades != 96 || res.Runs != 2 {
		t.Fatalf("回测摘要 = %+v runs=%d", res.Backtest, res.Runs)
	}

	bad, err := CheckMultiFactor(mfCheckFixture(-0.10, 0.05, 200), mfCheckFixture(-0.12, 0.05, 200), false, "", CheckOptions{})
	if err != nil || bad.Status != CheckStatusFail || bad.Headline == "" || checkStatuses(bad)[checkItemCost] != CheckStatusFail || checkStatuses(bad)[checkItemOOS] != CheckStatusFail {
		t.Fatalf("样本足够但跑输时应未通过：%+v %v", bad, err)
	}
	for _, test := range []MultiFactorResult{mfCheckFixture(-0.10, 0.05, 15), base} {
		if test.Rebalances[0].Universe == 200 {
			test.Dates, test.Equity, test.Bench = test.Dates[:249], test.Equity[:249], test.Bench[:249]
		}
		got, err := CheckMultiFactor(test, MultiFactorResult{}, false, "", CheckOptions{})
		if err != nil || got.Status != CheckStatusUnsupported || !strings.Contains(got.Reason, "样本不足，不评") || got.Backtest != nil {
			t.Fatalf("样本不足不应评级：%+v %v", got, err)
		}
	}
}

// 成本加倍：原成本跑赢、翻倍后不再跑赢记谨慎；成本已到上限没能真正翻倍也记谨慎。印花税不跟着翻倍。
func TestCheckMultiFactorCostCaution(t *testing.T) {
	base := mfCheckFixture(0.08, 0.05, 200)
	res, err := CheckMultiFactor(base, mfCheckFixture(0.02, 0.05, 200), false, "", CheckOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got := checkStatuses(res); got[checkItemCost] != CheckStatusCaution {
		t.Fatalf("翻倍后跑输应谨慎：%+v", got)
	}
	spec, capped := MultiFactorDoubledCost(MultiFactorSpec{CostBps: 150, StampDutyBps: 10})
	if spec.CostBps != 200 || !capped || spec.StampDutyBps != 10 {
		t.Fatalf("成本封顶 = %+v capped=%v", spec, capped)
	}
	if spec, capped := MultiFactorDoubledCost(MultiFactorSpec{CostBps: 5, StampDutyBps: 10}); spec.CostBps != 10 || capped || spec.StampDutyBps != 10 {
		t.Fatalf("成本翻倍 = %+v capped=%v", spec, capped)
	}
	if _, err := CheckMultiFactor(MultiFactorResult{}, base, false, "", CheckOptions{}); err == nil {
		t.Fatal("没有行情应报错")
	}
}
