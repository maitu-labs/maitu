package web

import (
	"encoding/json"
	"strings"
	"testing"

	"market-thermometer/internal/backtest"
	"market-thermometer/internal/store"
	"market-thermometer/internal/strategy/registry"
)

func TestSeriesSufficiency(t *testing.T) {
	if s := seriesSufficiency(0, "标的"); s.Sufficient || !strings.Contains(s.Reason, "标的没有可用的日线") {
		t.Fatalf("0 天：%+v", s)
	}
	if s := seriesSufficiency(100, "轮动池"); s.Sufficient || !strings.Contains(s.Reason, "轮动池只有 100 个交易日") {
		t.Fatalf("100 天：%+v", s)
	}
	if s := seriesSufficiency(backtestMinDays, "母组合"); !s.Sufficient || s.Reason != "" {
		t.Fatalf("%d 天：%+v", backtestMinDays, s)
	}
}

func mfResult(topN, periods, universe, days int) backtest.MultiFactorResult {
	res := backtest.MultiFactorResult{Spec: backtest.MultiFactorSpec{TopN: topN}, Dates: make([]string, days)}
	for range periods {
		res.Rebalances = append(res.Rebalances, backtest.MFRebalance{Universe: universe})
	}
	return res
}

func TestMultiFactorSufficiency(t *testing.T) {
	if s := multiFactorSufficiency(mfResult(10, 24, 0, 500)); s.Sufficient || !strings.Contains(s.Reason, "没有通过过滤的候选股") {
		t.Fatalf("空候选：%+v", s)
	}
	// 只有 4 只候选（自选几只），持股 10 只：排序没有意义。
	if s := multiFactorSufficiency(mfResult(10, 24, 4, 500)); s.Sufficient || !strings.Contains(s.Reason, "单期最多 4 只") {
		t.Fatalf("候选太少：%+v", s)
	}
	if s := multiFactorSufficiency(mfResult(10, 11, 3000, 500)); s.Sufficient || !strings.Contains(s.Reason, "只有 11 期") {
		t.Fatalf("期数不足：%+v", s)
	}
	if s := multiFactorSufficiency(mfResult(10, 12, 20, 260)); !s.Sufficient {
		t.Fatalf("12 期、每期 20 只候选（持股 10 只）应充足：%+v", s)
	}
	if s := multiFactorSufficiency(mfResult(10, 12, 3000, 200)); s.Sufficient {
		t.Fatalf("交易日不足 250 天应不足：%+v", s)
	}
}

// 轮动与母组合的结果用嵌入结构输出：sufficient / reason 与原字段平铺在同一层，原字段不变。
func TestEmbeddedSufficiencyKeepsResultFieldsFlat(t *testing.T) {
	b, err := json.Marshal(struct {
		backtest.ComboResult
		store.Sufficiency
	}{backtest.ComboResult{Dates: []string{"2026-12-09"}, Rebalances: 3}, seriesSufficiency(1, "母组合")})
	if err != nil {
		t.Fatal(err)
	}
	var v map[string]any
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	if v["sufficient"] != false || !strings.Contains(v["reason"].(string), "母组合只有 1 个交易日") || v["rebalances"] != float64(3) {
		t.Fatalf("json = %s", b)
	}
}

func TestMultiFactorSameSampleEverywhere(t *testing.T) {
	for _, tc := range []struct {
		days, universe int
		enough         bool
	}{{260, 19, false}, {249, 20, false}, {250, 20, true}} {
		res := mfResult(10, 12, tc.universe, tc.days)
		res.Dates[0], res.Dates[tc.days-1] = "2024-01-02", "2025-01-03"
		for i := range res.Rebalances {
			res.Rebalances[i].Picks = []backtest.MFPick{{Code: "600001"}}
		}
		s := sbtSummarize(res, res.Spec, "")
		b := registry.FromMultiFactorResult(res, "")
		if b.Available != tc.enough || s.Usable != tc.enough || multiFactorSufficiency(res).Sufficient != tc.enough || !tc.enough && (b.Reason == "" || b.CAGR != nil) {
			t.Errorf("样本 %+v，选股 %+v，策略 %+v", tc, s, b)
		}
	}
}
