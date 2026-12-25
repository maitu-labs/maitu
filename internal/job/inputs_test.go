package job

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/engine"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

func inputByRole(inputs []CoreInput, role market.Role) CoreInput {
	for _, in := range inputs {
		if in.Role == role {
			return in
		}
	}
	return CoreInput{}
}

func TestCoreInputsStatuses(t *testing.T) {
	now := time.Date(2026, 12, 10, 10, 0, 0, 0, ds.Shanghai) // 15:30 前：应有日期为 12-09（周三）
	cov := []store.Coverage{
		{Metric: ds.CNHS300Close, Source: "csindex", First: "2005-01-04", Last: "2026-12-09", Count: 5266},
		{Metric: ds.CNHS300PE, Source: "csindex", First: "2005-01-04", Last: "2026-11-20", Count: 5200},
		{Metric: ds.CNBondY10, Source: "eastmoney", First: "2026-12-03", Last: "2026-12-09", Count: 5},
		{Metric: ds.CNMarketFloatMV, Source: "eastmoney", First: "2010-01-04", Last: "2026-12-08", Count: 4000},
	}
	inputs := HealthCalendar{}.coreInputs(cov, nil, market.CN, engine.DefaultParams(), now, false)
	if len(inputs) != len(market.CN.Roles) {
		t.Fatalf("inputs: %+v", inputs)
	}
	for role, want := range map[market.Role]string{
		market.RoleClose:     InputOK,
		market.RolePE:        InputStale,    // 落后 13 个交易日，超过允许的前值填充天数
		market.RoleBondY10:   InputShort,    // 只有极速同步拿到的几天
		market.RoleFloatMV:   InputOK,       // T+1 发布，晚 1 天不算过期
		market.RoleAmount:    InputDisabled, // 没有数据也没有配置数据源
		market.RoleBreadth:   InputDisabled, // 没有个股数据源
		market.RoleMarginBuy: InputDisabled,
	} {
		if got := inputByRole(inputs, role); got.Status != want {
			t.Errorf("%s: got %s (%+v), want %s", role, got.Status, got, want)
		}
	}
	if pe := inputByRole(inputs, market.RolePE); pe.Expected != "2026-12-09" || pe.Note == "" || pe.Affects == "" {
		t.Fatalf("pe detail: %+v", pe)
	}
	if CoreHistoryReady(inputs) {
		t.Fatal("bond yield has only 5 days, core history is not ready")
	}
	if summary := inputSummary(inputs); !strings.Contains(summary, "沪深300 市盈率") || !strings.Contains(summary, "10 年期国债收益率") {
		t.Fatalf("summary: %s", summary)
	}
}

func TestCoreInputsPEFallbackIsNotHistory(t *testing.T) {
	now := time.Date(2026, 12, 10, 16, 0, 0, 0, ds.Shanghai)
	cov := []store.Coverage{
		{Metric: ds.CNHS300Close, Source: "tencent", First: "2005-01-04", Last: "2026-12-10", Count: 5267},
		{Metric: ds.CNHS300PE, Source: ds.HS300PEFallbackSource, First: "2026-12-10", Last: "2026-12-10", Count: 1},
	}
	inputs := HealthCalendar{}.coreInputs(cov, nil, market.CN, engine.DefaultParams(), now, true)
	pe := inputByRole(inputs, market.RolePE)
	if pe.Status != InputShort || pe.Count != 0 || pe.Latest != "2026-12-10" {
		t.Fatalf("PE estimated from constituents is not history: %+v", pe)
	}
	if b := inputByRole(inputs, market.RoleBreadth); b.Status != InputMissing || !strings.Contains(b.Note, "全市场") {
		t.Fatalf("breadth with stock sources but no data: %+v", b)
	}
	reason, missing := ValuationBlock(inputs, engine.DefaultParams())
	if len(missing) == 0 || !strings.Contains(reason, "沪深300 市盈率") {
		t.Fatalf("valuation block: %q %v", reason, missing)
	}
}

func TestValuationBlockModes(t *testing.T) {
	inputs := []CoreInput{
		{Role: market.RolePE, Label: "沪深300 市盈率", Status: InputOK, Count: 300},
		{Role: market.RoleBondY10, Label: "10 年期国债收益率", Status: InputMissing},
	}
	p := engine.DefaultParams()
	if reason, missing := ValuationBlock(inputs, p); len(missing) != 1 || missing[0] != "10 年期国债收益率" || !strings.Contains(reason, "缺10 年期国债收益率") {
		t.Fatalf("erp mode: %q %v", reason, missing)
	}
	p.ValuationMode = engine.ValuationPE // 只看 PE：国债缺失不影响，但 PE 不足估值窗口
	if reason, missing := ValuationBlock(inputs, p); len(missing) != 1 || !strings.Contains(reason, "300") || !strings.Contains(reason, "500") {
		t.Fatalf("pe mode: %q %v", reason, missing)
	}
}

func TestMetricFromRefetchesShortHistory(t *testing.T) {
	ctx := t.Context()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "from.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Date(2026, 12, 10, 16, 0, 0, 0, ds.Shanghai)
	start := time.Date(2005, 1, 1, 0, 0, 0, 0, time.UTC)
	r := NewRunner(st, nil, market.CN, start)
	// 极速同步只拿到最近两天：增量起点会让历史永远补不全，必须从 backfill_start 拉起。
	if _, err := st.UpsertPoints(ctx, ds.CNHS300PE, "csindex", []ds.Point{{Date: "2026-12-09", Value: 13}, {Date: "2026-12-10", Value: 13.1}}, now); err != nil {
		t.Fatal(err)
	}
	if from, err := r.metricFrom(ctx, ds.CNHS300PE, false); err != nil || !from.Equal(start) {
		t.Fatalf("short history from: %v %v", from, err)
	}
	var pts []ds.Point
	for day := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC); len(pts) < coreMinHistory; day = day.AddDate(0, 0, 1) {
		if day.Weekday() != time.Saturday && day.Weekday() != time.Sunday {
			pts = append(pts, ds.Point{Date: day.Format(time.DateOnly), Value: 12})
		}
	}
	if _, err := st.UpsertPoints(ctx, ds.CNHS300Close, "csindex", pts, now); err != nil {
		t.Fatal(err)
	}
	last, _ := time.Parse(time.DateOnly, pts[len(pts)-1].Date)
	if from, err := r.metricFrom(ctx, ds.CNHS300Close, false); err != nil || !from.Equal(last.AddDate(0, 0, -incrementalOverlap)) {
		t.Fatalf("incremental from: %v %v (last %s)", from, err, last)
	}
	if from, err := r.metricFrom(ctx, ds.CNHS300Close, true); err != nil || !from.Equal(start) {
		t.Fatalf("full from: %v %v", from, err)
	}
}

func TestTemperatureBlock(t *testing.T) {
	inputs := []CoreInput{
		{Role: market.RoleClose, Label: "沪深300 收盘价", Status: InputOK},
		{Role: market.RoleAmount, Label: "全市场成交额", Status: InputMissing},
		{Role: market.RoleMarginBuy, Label: "融资买入额", Status: InputOK},
		{Role: market.RoleBreadth, Label: "市场广度", Status: InputMissing}, // 广度缺失时按其余维度计算，不算缺
	}
	if reason, missing := TemperatureBlock(inputs); len(missing) != 1 || !strings.Contains(reason, "缺全市场成交额") {
		t.Fatalf("temperature block: %q %v", reason, missing)
	}
	inputs[1].Status = InputOK
	if reason, missing := TemperatureBlock(inputs); missing != nil || !strings.Contains(reason, "尚未发布") {
		t.Fatalf("nothing missing: %q %v", reason, missing)
	}
}

// 长历史只拉到一半（条数够了但最新日期落后几年）也算历史不全：极速同步要升级为完整同步。
func TestCoreHistoryNotReadyWhenFarBehind(t *testing.T) {
	now := time.Date(2026, 12, 10, 16, 0, 0, 0, ds.Shanghai)
	cov := []store.Coverage{
		{Metric: ds.CNHS300Close, Source: "csindex", First: "2005-01-04", Last: "2026-12-10", Count: 5300},
		{Metric: ds.CNHS300PE, Source: "csindex", First: "2005-01-04", Last: "2020-12-31", Count: 3900},
	}
	inputs := HealthCalendar{}.coreInputs(cov, nil, market.CN, engine.DefaultParams(), now, false)
	if pe := inputByRole(inputs, market.RolePE); pe.Status != InputStale || pe.Lag <= coreMaxLag {
		t.Fatalf("pe: %+v", pe)
	}
	if CoreHistoryReady(inputs) {
		t.Fatal("PE six years behind must not count as ready history")
	}
	cov[1].Last = "2026-12-04" // 只差几天：正常的增量同步就能补上
	if !CoreHistoryReady(HealthCalendar{}.coreInputs(cov, nil, market.CN, engine.DefaultParams(), now, false)) {
		t.Fatal("a few days behind is ready history")
	}
}
