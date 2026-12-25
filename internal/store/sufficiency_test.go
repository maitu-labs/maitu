package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestSufficiencyJSONAlwaysCarriesTheFlag(t *testing.T) {
	// sufficient:false 必须出现在 JSON 里（不能被 omitempty 吞掉），前端只认显式的 false。
	b, _ := json.Marshal(Lacking("缺 %d 只", 3))
	if string(b) != `{"sufficient":false,"reason":"缺 3 只"}` {
		t.Fatalf("lacking json = %s", b)
	}
	b, _ = json.Marshal(Enough())
	if string(b) != `{"sufficient":true}` {
		t.Fatalf("enough json = %s", b)
	}
}

func TestFactorResearchSufficiencyThreshold(t *testing.T) {
	if s := factorResearchSufficiency(5000, 24); !s.Sufficient || s.Reason != "" {
		t.Fatalf("24 个达标月份应充足：%+v", s)
	}
	s := factorResearchSufficiency(4, 0)
	if s.Sufficient || !strings.Contains(s.Reason, "300 只股票 × 24 个月") || !strings.Contains(s.Reason, "单月最多 4 只") {
		t.Fatalf("样本不足的白话原因缺少当前与需要的数量：%+v", s)
	}
	if s := factorResearchSufficiency(0, 0); s.Sufficient || !strings.Contains(s.Reason, "本地还没有可用的个股日线") {
		t.Fatalf("空库的白话原因：%+v", s)
	}
}

// 样本不足时不返回全零的因子统计：factors 为空数组（不是 null，也不是 7 行 0）。
func TestGateFactorResearchClearsFactorsWhenInsufficient(t *testing.T) {
	var rows []factorResearchRow
	for _, month := range []string{"20240131", "20240229"} {
		for i := 0; i < 10; i++ {
			r := factorResearchRow{code: fmt.Sprintf("6000%02d", i), date: month, close: 10}
			r.values[0] = sql.NullFloat64{Float64: float64(i + 1), Valid: true}
			r.returns[0] = sql.NullFloat64{Float64: 0.01 * float64(i), Valid: true}
			rows = append(rows, r)
		}
	}
	raw := aggregateFactorResearch("2024-01-01", "2024-03-31", rows)
	if raw.Stocks != 10 || raw.EligibleMonths != 0 {
		t.Fatalf("横截面统计：stocks=%d eligible=%d", raw.Stocks, raw.EligibleMonths)
	}
	out := gateFactorResearch(raw)
	if out.Sufficient || out.Reason == "" || out.Factors == nil || len(out.Factors) != 0 {
		t.Fatalf("样本不足应清空因子统计并给出原因：%+v", out)
	}
	b, _ := json.Marshal(out)
	if !strings.Contains(string(b), `"factors":[]`) || !strings.Contains(string(b), `"sufficient":false`) {
		t.Fatalf("json = %s", b)
	}
}

// 横截面达到 300 只且满 24 个月才算充足；没有下月收益的行不计入横截面。
func TestGateFactorResearchKeepsFactorsWhenSufficient(t *testing.T) {
	var rows []factorResearchRow
	for m := 0; m < factorResearchMinMonths; m++ {
		month := fmt.Sprintf("%d%02d28", 2022+m/12, m%12+1)
		for i := 0; i < factorResearchMinStocks+1; i++ {
			r := factorResearchRow{code: fmt.Sprintf("%06d", i), date: month, close: 10}
			r.values[0] = sql.NullFloat64{Float64: float64(i + 1), Valid: true}
			if i < factorResearchMinStocks {
				r.returns[0] = sql.NullFloat64{Float64: 0.001 * float64(i%7), Valid: true}
			}
			rows = append(rows, r)
		}
	}
	out := gateFactorResearch(aggregateFactorResearch("2022-01-01", "2023-12-31", rows))
	if !out.Sufficient || out.Stocks != factorResearchMinStocks || out.EligibleMonths != factorResearchMinMonths || len(out.Factors) != len(factorResearchSpecs) {
		t.Fatalf("充足样本应保留因子统计：sufficient=%v stocks=%d eligible=%d factors=%d", out.Sufficient, out.Stocks, out.EligibleMonths, len(out.Factors))
	}
	// 把起点移进第二个月，首月仍可供滚动计算，但不能让 23 个月通过门槛。
	rows = researchRange(rows, "2022-02-01", "2023-12-31")
	short := gateFactorResearch(aggregateFactorResearch("2022-02-01", "2023-12-31", rows))
	if short.Sufficient || short.EligibleMonths != 23 {
		t.Fatalf("区间内合格月=%d，预热不应参与门槛", short.EligibleMonths)
	}
}

func TestFactorResearchOnEmptyStoreIsInsufficient(t *testing.T) {
	st := openFactorStore(t)
	out, err := st.FactorResearchMonthly(context.Background(), "2025-01-01", "2025-12-31")
	if err != nil {
		t.Fatal(err)
	}
	if out.Sufficient || out.Reason == "" || len(out.Factors) != 0 {
		t.Fatalf("空库应返回 sufficient:false 而不是全零统计：%+v", out)
	}
}

func TestBreadthSufficiencyUsesCoverageAndAbsoluteFloor(t *testing.T) {
	cases := []struct {
		compared, listed int
		want             bool
	}{
		{0, 0, false},       // 空库
		{6, 0, false},       // 只有几只自选股
		{999, 0, false},     // 未同步清单时按绝对下限 1000
		{1000, 0, true},     // 清单为空时达到下限即可
		{3000, 5400, false}, // 在市 5400 只需要 4320 只
		{4000, 5400, true},  // 需要量封顶 4000
		{5200, 5400, true},
		{4100, 9000, true}, // 清单里残留大量已退市代码时也不误判
		{3999, 9000, false},
	}
	for _, c := range cases {
		got := breadthSufficiency(c.compared, c.listed)
		wantReason := fmt.Sprintf("只覆盖 %d 只", c.compared)
		if c.compared == 0 {
			wantReason = "本地还没有全市场个股日线（至少需要 1000 只）"
		}
		if got.Sufficient != c.want || (!c.want && !strings.Contains(got.Reason, wantReason)) {
			t.Fatalf("breadthSufficiency(%d,%d) = %+v", c.compared, c.listed, got)
		}
	}
}

func TestMarketBreadthOnEmptyStoreIsInsufficient(t *testing.T) {
	st := openFactorStore(t)
	out, err := st.MarketBreadthDetail(context.Background(), "2026-12-09")
	if err != nil {
		t.Fatal(err)
	}
	if out.Sufficient || !strings.Contains(out.Reason, "还没有全市场个股日线") {
		t.Fatalf("空库广度应为 sufficient:false：%+v", out.Sufficiency)
	}
}

func TestSectorETFSufficiencyCountsRowsWith20DayHistory(t *testing.T) {
	ret := 0.01
	rows := []SectorETFRow{{Ret20D: &ret}, {Ret20D: &ret}, {Ret20D: &ret}, {Ret20D: &ret}, {}}
	if s := SectorETFSufficiency(rows); s.Sufficient || !strings.Contains(s.Reason, "只有 4 只") {
		t.Fatalf("4 只有 20 日数据应不足：%+v", s)
	}
	rows[4].Ret20D = &ret
	if s := SectorETFSufficiency(rows); !s.Sufficient {
		t.Fatalf("5 只应充足：%+v", s)
	}
	if s := SectorETFSufficiency(nil); s.Sufficient {
		t.Fatal("空榜单应不足")
	}
}
