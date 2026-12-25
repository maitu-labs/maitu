package store

import (
	"context"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"market-thermometer/internal/backtest"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/screen"
)

func TestScreenerIndustryStatsUseWholeMarketAndMinimumSample(t *testing.T) {
	primary := map[string]Board{}
	var rows []ScreenerRow
	for i, pe := range []float64{10, 20, 30, 40, 50, -5} { // 负 PE 不计入样本
		code := "60000" + string(rune('0'+i))
		primary[code] = Board{Code: "IND1", Name: "银行"}
		rows = append(rows, ScreenerRow{Code: code, Kind: "stock", PETTM: new(pe), PB: new(1.0)})
	}
	for i := range 3 { // 小行业：样本 3 < 5
		code := "00000" + string(rune('1'+i))
		primary[code] = Board{Code: "IND2", Name: "小行业"}
		rows = append(rows, ScreenerRow{Code: code, Kind: "stock", PETTM: new(10.0)})
	}
	rows = append(rows, ScreenerRow{Code: "510300", Kind: "fund", PETTM: new(1.0)})
	primary["510300"] = Board{Code: "IND1"}
	stats := ScreenerIndustryStats(rows, primary)
	for code, want := range map[string]float64{"600000": 0, "600001": 25, "600002": 50, "600004": 100} {
		if got := stats[code].PEPct; got == nil || *got != want {
			t.Errorf("%s pePct=%v want %v", code, got, want)
		}
	}
	if stats["600005"].PEPct != nil || stats["600005"].Board.Name != "银行" {
		t.Errorf("negative PE should keep industry but have no percentile: %+v", stats["600005"])
	}
	if p := stats["600000"].PBPct; p == nil || *p != 50 { // 6 个相同 PB → 中位秩 50
		t.Errorf("tied pb pct=%v", p)
	}
	if stats["000001"].PEPct != nil || stats["000001"].Board.Code != "IND2" {
		t.Errorf("small industry should have null pct: %+v", stats["000001"])
	}
	if _, ok := stats["510300"]; ok {
		t.Error("funds must not join industry samples")
	}
}

// ScreenerMatcher 是选股页与多因子回测共用的过滤实现：设置了的条件遇到缺失数据一律不通过。
func TestScreenerMatcherConditionsAndMissingData(t *testing.T) {
	st := openFactorStore(t)
	ctx := context.Background()
	above, below := true, false
	rows := []ScreenerRow{
		{Code: "600001", Kind: "stock", Name: "甲银行", PETTM: new(8.0), PB: new(0.8), PEPct5Y: new(10.0), TotalMV: new(800.0), Ret20: new(0.05), ROE: new(12.0), AboveMA200: &above, Amount: new(5000.0)},
		{Code: "600002", Kind: "stock", Name: "乙科技", PETTM: new(60.0), PB: new(6.0), PEPct5Y: new(90.0), TotalMV: new(80.0), Ret20: new(0.25), ROE: new(5.0), AboveMA200: &below, Amount: new(900.0)},
		{Code: "600003", Kind: "stock", Name: "丙数据缺失"},
		{Code: "510300", Kind: "fund", Name: "沪深300ETF", PETTM: new(8.0), TotalMV: new(800.0)},
	}
	codes := func(f screen.Filter, watched map[string]bool) []string {
		t.Helper()
		m, err := st.NewScreenerMatcher(ctx, f, watched)
		if err != nil {
			t.Fatal(err)
		}
		matched, _ := m.Apply(rows, nil)
		var out []string
		for _, r := range matched {
			out = append(out, r.Code)
		}
		return out
	}
	cases := []struct {
		name string
		f    screen.Filter
		want []string
	}{
		{"默认只看股票", screen.Filter{}, []string{"600001", "600002", "600003"}},
		{"全部类别", screen.Filter{Kind: "all"}, []string{"600001", "600002", "600003", "510300"}},
		{"PE 上限", screen.Filter{PEMax: new(20.0)}, []string{"600001"}},
		{"PE 下限", screen.Filter{PEMin: new(20.0)}, []string{"600002"}},
		{"PE 分位", screen.Filter{PEPctMax: new(50.0)}, []string{"600001"}},
		{"市值区间", screen.Filter{MVMin: new(50.0), MVMax: new(100.0)}, []string{"600002"}},
		{"前 20 日涨跌按百分数", screen.Filter{Ret20Min: new(10.0)}, []string{"600002"}},
		{"ROE", screen.Filter{ROEMin: new(10.0)}, []string{"600001"}},
		{"站上 MA200", screen.Filter{AboveMA200: "1"}, []string{"600001"}},
		{"位于 MA200 下方", screen.Filter{AboveMA200: "0"}, []string{"600002"}},
		{"成交额", screen.Filter{AmtMin: new(1000.0)}, []string{"600001"}},
		{"关键字", screen.Filter{Q: "科技"}, []string{"600002"}},
		{"关键字匹配代码", screen.Filter{Q: "600003"}, []string{"600003"}},
	}
	for _, c := range cases {
		if got := codes(c.f, nil); !slices.Equal(got, c.want) {
			t.Errorf("%s: got %v want %v", c.name, got, c.want)
		}
	}
	if got := codes(screen.Filter{Watched: true}, map[string]bool{"stock:600002": true}); !slices.Equal(got, []string{"600002"}) {
		t.Errorf("watched: %v", got)
	}
	if _, err := st.NewScreenerMatcher(ctx, screen.Filter{Board: "不存在"}, nil); err == nil {
		t.Error("unknown board must fail")
	} else if _, ok := err.(*BoardNotFoundError); !ok {
		t.Errorf("unknown board error type %T", err)
	}
}

// 价格区间含端点、按不复权价比较；有实时价时用实时价；前缀与上市板块可以组合。
func TestScreenerMatcherPricePrefixAndMarket(t *testing.T) {
	st := openFactorStore(t)
	rows := []ScreenerRow{
		{Code: "000001", Kind: "stock", Close: 3.5, Ret1: new(0.07)},
		{Code: "002001", Kind: "stock", Close: 4.5, Ret1: new(-0.03), Turnover: new(2.0)},
		{Code: "000003", Kind: "stock", Close: 4.51},
		{Code: "000004", Kind: "stock", Close: 4.4, Price: 4.84}, // 盘中已涨出区间
		{Code: "300001", Kind: "stock", Close: 4},
		{Code: "600001", Kind: "stock", Close: 4},
		{Code: "688001", Kind: "stock", Close: 4},
		{Code: "920001", Kind: "stock", Close: 4},
		{Code: "159001", Kind: "fund", Close: 4},
		{Code: "000009", Kind: "stock"}, // 没有价格
	}
	for _, c := range []struct {
		name string
		f    screen.Filter
		want []string
	}{
		{"上下限含端点", screen.Filter{PriceMin: new(3.5), PriceMax: new(4.5), Prefix: "00", Market: "main"}, []string{"000001", "002001"}},
		{"只有下限", screen.Filter{PriceMin: new(4.51)}, []string{"000003", "000004"}},
		{"空区间", screen.Filter{PriceMin: new(3.6), PriceMax: new(3.9)}, nil},
		{"主板含沪市", screen.Filter{PriceMax: new(4.0), Market: "main"}, []string{"000001", "600001"}},
		{"多个板块", screen.Filter{Market: "chinext,star"}, []string{"300001", "688001"}},
		{"北交所", screen.Filter{Market: "bse"}, []string{"920001"}},
		{"前缀与板块矛盾", screen.Filter{Prefix: "00", Market: "star"}, nil},
		{"多个前缀", screen.Filter{Prefix: "30, 68"}, []string{"300001", "688001"}},
		{"板块条件排除基金", screen.Filter{Kind: "all", Market: "main", PriceMin: new(4.0), PriceMax: new(4.0)}, []string{"600001"}},
		{"涨跌幅端点", screen.Filter{ChgMin: new(7.0), ChgMax: new(7.0)}, []string{"000001"}},
		{"换手率", screen.Filter{TurnoverMin: new(2.0), TurnoverMax: new(2.0)}, []string{"002001"}},
	} {
		m, err := st.NewScreenerMatcher(t.Context(), c.f, nil)
		if err != nil {
			t.Fatal(err)
		}
		matched, _ := m.Apply(rows, nil)
		var got []string
		for _, r := range matched {
			got = append(got, r.Code)
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: got %v want %v", c.name, got, c.want)
		}
	}
}

// 快照里的价格是不复权收盘价；当日涨跌还原除权；换手率只在有当天成交量和流通市值时算。
func TestScreenerSnapshotRawPriceChangeAndTurnover(t *testing.T) {
	st := openFactorStore(t)
	ctx := t.Context()
	upsertKinds(t, st, map[string]string{"000001": "stock", "000002": "stock"})
	if err := st.SaveStockBars(ctx, "fixture", map[string][]ds.StockBar{
		"000001": {{Date: "2026-12-10", Close: 10, Mult: 1}, {Date: "2026-12-11", Close: 4.2, Mult: 2.5}}, // 除权日：还原后涨 5%
		"000002": {{Date: "2026-12-10", Close: 5, Mult: 1}, {Date: "2026-12-11", Close: 5, Mult: 1}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveStockExt(ctx, map[string][]ds.StockExt{
		"000001": {{Date: "2026-12-11", Volume: 3e6, Amount: 1.26e7, TotalMV: new(8.4e8), FloatMV: new(4.2e8)}},
		"000002": {{Date: "2026-12-11", Volume: 1e6, Amount: 5e6}},
	}); err != nil {
		t.Fatal(err)
	}
	rows, _, err := st.BuildScreenerSnapshotAt(ctx, "2026-12-11")
	if err != nil || len(rows) != 2 {
		t.Fatalf("rows=%d %v", len(rows), err)
	}
	if r := rows[0]; r.Close != 4.2 || r.Ret1 == nil || *r.Ret1 != 0.05 || r.Turnover == nil || *r.Turnover != 3 {
		t.Errorf("000001: %+v ret1=%v turnover=%v", r, r.Ret1, r.Turnover)
	}
	if rows[1].Turnover != nil {
		t.Errorf("no float cap must leave turnover empty: %v", *rows[1].Turnover)
	}
}

// 决策日停牌的股票在截面里还带着更早交易日的涨跌幅和换手率，可能满足条件；但它当天没有日线，选股时一律剔除，不会买进。
func TestMultiFactorScreenNeverPicksHaltedStock(t *testing.T) {
	st := openFactorStore(t)
	ctx := t.Context()
	codes := []string{"600001", "600002", "600003", "600004"}
	kinds, ext := map[string]string{}, map[string][]ds.StockExt{}
	for i, code := range codes {
		kinds[code] = "stock"
		last := 30
		if i == 0 {
			last = 29 // 600001 决策日停牌
		}
		var bars []factorBar
		for d := range last + 1 {
			price := 10.0
			if d == last {
				price = 11 // 各自最后一个交易日都涨 10%、换手 20%
			}
			bars = append(bars, factorBar{close: price, mult: 1})
		}
		insertFactorBars(t, st, code, bars, 0)
		ext[code] = []ds.StockExt{{Date: intDate(factorDay(last)), Volume: 2e7, Amount: 2.2e8, TotalMV: new(1.1e9), FloatMV: new(1.1e9)}}
	}
	upsertKinds(t, st, kinds)
	if err := st.SaveStockExt(ctx, ext); err != nil {
		t.Fatal(err)
	}
	date := intDate(factorDay(30))
	spec := backtest.MultiFactorSpec{Weights: map[string]float64{"momentum": 100}, TopN: 10, Weighting: "equal", Screen: &screen.Filter{ChgMin: new(9.0), TurnoverMin: new(15.0)}}
	cross, err := backtest.MultiFactorCross(ctx, st.MultiFactorSource(intDate(factorDay(0)), date), spec, date)
	if err != nil {
		t.Fatal(err)
	}
	if len(cross) == 0 {
		t.Fatal("conditions should match the traded stocks")
	}
	picks, _, _ := backtest.SelectMultiFactor(cross, spec)
	var got []string
	for _, p := range picks {
		got = append(got, p.Code)
	}
	slices.Sort(got)
	if !slices.Equal(got, codes[1:]) {
		t.Fatalf("picks %v, want %v", got, codes[1:])
	}
}

// 多因子回测的逐期选股过滤只用决策日及以前的数据：决策日之后的估值、市值与价格变化不影响该日的筛选结果。
func TestMultiFactorScreenCodesUseOnlyDataUpToDecisionDate(t *testing.T) {
	st := openFactorStore(t)
	ctx := context.Background()
	upsertKinds(t, st, map[string]string{"600001": "stock", "600002": "stock"})
	const decision, total = 239, 250
	// A 一路上涨后在决策日之后暴跌，B 一路下跌后在决策日之后暴涨：决策日 A 站上 MA200、B 位于下方，之后反转。
	var barsA, barsB []factorBar
	for i := range total {
		a, b := 50+float64(i)*0.2, 100-float64(i)*0.2
		if i > decision {
			a, b = 10, 300
		}
		barsA, barsB = append(barsA, factorBar{close: a, mult: 1}), append(barsB, factorBar{close: b, mult: 1})
	}
	insertFactorBars(t, st, "600001", barsA[:decision+1], 0)
	insertFactorBars(t, st, "600002", barsB[:decision+1], 0)
	ext := func(code string, from, to int, pe, mv float64) {
		t.Helper()
		var list []ds.StockExt
		for i := from; i < to; i++ {
			list = append(list, ds.StockExt{Date: intDate(factorDay(i)), Amount: 1e8, PETTM: new(pe), PB: new(1.0), TotalMV: new(mv)})
		}
		if err := st.SaveStockExt(ctx, map[string][]ds.StockExt{code: list}); err != nil {
			t.Fatal(err)
		}
	}
	// 决策日及以前：A 便宜（PE 10）、市值 100 亿；B 贵（PE 30）、市值 20 亿。
	ext("600001", 0, decision+1, 10, 100e8)
	ext("600002", 0, decision+1, 30, 20e8)

	date := intDate(factorDay(decision))
	f := screen.Filter{PEMax: new(20.0), MVMin: new(50.0), AboveMA200: "1"}
	src := st.MultiFactorSource(intDate(factorDay(0)), intDate(factorDay(total-1)))
	before, err := src.ScreenCodes(ctx, date, f)
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]bool{"600001": true}; !maps.Equal(before, want) {
		t.Fatalf("决策日筛选：got %v want %v", before, want)
	}

	// 写入决策日之后的数据：估值、市值与价格全部反转。
	insertFactorBars(t, st, "600001", barsA[decision+1:], decision+1)
	insertFactorBars(t, st, "600002", barsB[decision+1:], decision+1)
	ext("600001", decision+1, total, 80, 10e8)
	ext("600002", decision+1, total, 5, 500e8)

	after, err := src.ScreenCodes(ctx, date, f)
	if err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(after, before) {
		t.Fatalf("决策日之后的数据影响了决策日筛选：before %v after %v", before, after)
	}
	// 对照：在最后一天筛选时确实看到了新数据。
	later, err := st.MultiFactorSource(intDate(factorDay(0)), intDate(factorDay(total-1))).ScreenCodes(ctx, intDate(factorDay(total-1)), f)
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]bool{"600002": true}; !maps.Equal(later, want) {
		t.Fatalf("最后一天筛选：got %v want %v", later, want)
	}
	if _, err := src.ScreenCodes(ctx, "", f); err == nil {
		t.Fatal("空决策日会落到最新快照，必须拒绝")
	}
}

func TestScreenerPendingValuationPercentiles(t *testing.T) {
	ctx := t.Context()
	s := openFactorStore(t)
	upsertKinds(t, s, map[string]string{"000001": "stock", "000002": "stock"})
	start := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	var bars []ds.StockBar
	var ext []ds.StockExt
	for i := range 80 {
		day := start.AddDate(0, 0, i).Format(time.DateOnly)
		bars = append(bars, ds.StockBar{Date: day, Close: 10, Mult: 1})
		ext = append(ext, ds.StockExt{Date: day, PETTM: new(10.0), PB: new(2.0), TotalMV: new(1e9)})
	}
	if err := s.SaveStockBars(ctx, "tdx", map[string][]ds.StockBar{"000001": bars, "000002": bars}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveStockExt(ctx, map[string][]ds.StockExt{"000001": ext, "000002": ext}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveShareChanges(ctx, map[string][]ds.ShareChange{"000001": {{Date: "2020-01-01", Total: 10}}}); err != nil {
		t.Fatal(err)
	}
	rows, _, err := s.BuildScreenerSnapshot(ctx)
	if err != nil || len(rows) != 2 || rows[0].PEPct5Y == nil {
		t.Fatalf("预热旧快照 %+v %v", rows, err)
	}
	preset := screen.Filter{PEPctMax: new(100.0)}
	source := s.MultiFactorSource("2025-01-01", "2025-03-31")
	source.SaveScreens([]screen.Filter{preset})
	if _, err := source.ScreenCodes(ctx, bars[70].Date, preset); err != nil {
		t.Fatal(err)
	}
	if _, err := s.duck.Exec("INSERT INTO valuation_pending(code,after_day,revision) VALUES ('000001',0,1)"); err != nil {
		t.Fatal(err)
	}
	if _, err := source.ScreenCodes(ctx, bars[70].Date, preset); err != ErrValuationPercentilesPending {
		t.Errorf("沿用了旧的分位筛选结果 %v", err)
	}
	for _, day := range []string{"", bars[70].Date} {
		rows, _, err := s.BuildScreenerSnapshotAt(ctx, day)
		if err != nil || len(rows) != 2 || rows[0].PEPct5Y != nil || rows[0].PBPct5Y != nil || rows[0].PETTM == nil || rows[1].PBPct5Y == nil || rows[1].PEPct5Y == nil {
			t.Errorf("%q 未按重算进度遮住分位 %+v %v", day, rows, err)
		}
	}
	for _, filter := range []screen.Filter{{PEPctMax: new(10.0)}, {PBPctMax: new(30.0)}} {
		if _, err := s.NewScreenerMatcher(ctx, filter, nil); err == nil || !strings.Contains(err.Error(), "历史重算中") {
			t.Errorf("未暂缓分位筛选 %v", err)
		}
	}
	if _, err := s.NewScreenerMatcher(ctx, screen.Filter{}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.duck.Exec("DELETE FROM valuation_pending"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.NewScreenerMatcher(ctx, preset, nil); err != nil {
		t.Fatal(err)
	}
}
