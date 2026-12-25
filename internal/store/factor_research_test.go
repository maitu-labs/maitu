package store

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"path/filepath"
	"sync"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/store/storetest"
	"market-thermometer/internal/valuation"
)

func TestFactorResearchQueryRunsOnEmptyDuckDB(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "factor.db"), Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.FactorResearchMonthly(t.Context(), "2025-01-01", "2025-12-31"); err != nil {
		t.Fatalf("factor research query: %v", err)
	}
}

func TestFactorResearchDecayUsesRankICPerHorizon(t *testing.T) {
	items := []factorItem{
		{value: 1, returns: &[12]sql.NullFloat64{{Float64: .1, Valid: true}, {Float64: .2, Valid: true}}},
		{value: 2, returns: &[12]sql.NullFloat64{{Float64: .2, Valid: true}, {Float64: .1, Valid: true}}},
		{value: 3, returns: &[12]sql.NullFloat64{{Float64: .3, Valid: true}, {Float64: .3, Valid: true}}},
	}
	if got := rankCorrelationAt(items, 0); got <= 0.9 {
		t.Fatalf("horizon 0 rank IC = %v", got)
	}
	if got := rankCorrelationAt(items, 1); got >= 0.9 {
		t.Fatalf("horizon 1 rank IC = %v, expected a different correlation", got)
	}
}

func TestFactorResearchTurnoverChangesTopQuintile(t *testing.T) {
	previous := map[string]bool{"A": true, "B": true}
	current := map[string]bool{"B": true, "C": true}
	if got := turnoverRate(previous, current); got != 0.5 {
		t.Fatalf("turnover = %v, want 0.5", got)
	}
}

// ---- P9-A1 回归测试 ----

func openFactorStore(t *testing.T) *Store {
	t.Helper()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "factor.db"), Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

// factorDay 返回 2024-01-01 起第 i 个自然日（YYYYMMDD）。
func factorDay(i int) int {
	return dateInt(time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, i).Format(time.DateOnly))
}

type factorBar struct {
	close, mult float64
}

func insertFactorBars(t *testing.T, st *Store, code string, bars []factorBar, offset int) {
	t.Helper()
	rows := make([][]any, len(bars))
	for i, b := range bars {
		rows[i] = []any{code, factorDay(offset + i), b.close, b.mult, "test"}
	}
	tx, err := st.duck.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := bulkUpsert(context.Background(), tx, `INSERT INTO stock_bar(code,d,close,mult,source) VALUES `, ` ON CONFLICT(code,d) DO UPDATE SET close=excluded.close, mult=excluded.mult`, 5, rows, 400); err != nil {
		tx.Rollback()
		t.Fatal(err)
	}
	// 与正式的写入一样：同一事务里记最早、最晚日期，提交后数据版本加 1。
	if err := noteBarDaysTx(context.Background(), tx, factorDay(offset), factorDay(offset+len(bars)-1)); err != nil {
		tx.Rollback()
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := st.bumpScreenerDataVersion(context.Background(), 0); err != nil {
		t.Fatal(err)
	}
}

func upsertKinds(t *testing.T, st *Store, kinds map[string]string) {
	t.Helper()
	list := make([]ds.Stock, 0, len(kinds))
	for code, kind := range kinds {
		list = append(list, ds.Stock{Code: code, Kind: kind})
	}
	if err := st.UpsertStockList(context.Background(), list, time.Now()); err != nil {
		t.Fatal(err)
	}
}

func rowsFor(rows []factorResearchRow, code string) map[string][]factorResearchRow {
	out := map[string][]factorResearchRow{}
	for _, r := range rows {
		if r.code == code {
			out[r.date] = append(out[r.date], r)
		}
	}
	return out
}

func TestFactorResearchRowsUseAdjustedPricesAndExcludeETF(t *testing.T) {
	st := openFactorStore(t)
	ctx := context.Background()
	upsertKinds(t, st, map[string]string{"600001": "stock", "510300": "fund"})
	// 600001：不复权 10 元，第 150 天 10 送 10 → 5 元、mult=2；复权价恒定，所有复权收益应为 0。
	split := make([]factorBar, 300)
	etf := make([]factorBar, 300)
	for i := range split {
		split[i] = factorBar{close: 10, mult: 1}
		if i >= 150 {
			split[i].close = 5
		}
		etf[i] = factorBar{close: 1 + float64(i)*0.01, mult: 1}
	}
	split[150].mult = 2
	insertFactorBars(t, st, "600001", split, 0)
	insertFactorBars(t, st, "510300", etf, 0)

	rows, err := st.loadFactorResearchRows(ctx, "2024-01-01", "2024-12-31")
	if err != nil {
		t.Fatal(err)
	}
	stockRows := 0
	for _, r := range rows {
		if r.code == "510300" {
			t.Fatalf("ETF 510300 不应进入因子研究样本: %+v", r)
		}
		if r.code != "600001" {
			continue
		}
		stockRows++
		for h, ret := range r.returns {
			if ret.Valid && math.Abs(ret.Float64) > 1e-9 {
				t.Fatalf("%s f%d 复权收益=%v，应为 0（送转被当成下跌）", r.date, (h+1)*20, ret.Float64)
			}
		}
		if v := r.values[6]; v.Valid && math.Abs(v.Float64) > 1e-9 {
			t.Fatalf("%s 动量=%v，应为 0", r.date, v.Float64)
		}
		if v := r.values[5]; v.Valid && math.Abs(v.Float64) > 1e-9 {
			t.Fatalf("%s 低波=%v，应为 0", r.date, v.Float64)
		}
	}
	if stockRows < 8 {
		t.Fatalf("600001 月末样本 = %d，太少", stockRows)
	}
}

func TestFactorResearchRowsDedupReportsAndDividendFallback(t *testing.T) {
	st := openFactorStore(t)
	ctx := context.Background()
	upsertKinds(t, st, map[string]string{"600002": "stock", "600003": "stock"})
	// 600002：2024-03-01 除息 1 元（20→19），2024-04-01 10 送 10（19→9.5）。
	bars := make([]factorBar, 182)
	for i := range bars {
		d := factorDay(i)
		switch {
		case d < 20240301:
			bars[i] = factorBar{close: 20, mult: 1}
		case d < 20240401:
			bars[i] = factorBar{close: 19, mult: 1}
		default:
			bars[i] = factorBar{close: 9.5, mult: 1}
		}
		if d == 20240301 {
			bars[i].mult = 20.0 / 19.0
		}
		if d == 20240401 {
			bars[i].mult = 2
		}
	}
	insertFactorBars(t, st, "600002", bars, 0)
	flat := make([]factorBar, 182)
	for i := range flat {
		flat[i] = factorBar{close: 10, mult: 1}
	}
	insertFactorBars(t, st, "600003", flat, 0)
	two := 2.5
	roeAnnual, roeQ1, roe3 := 10.0, 3.0, 8.0
	if err := st.SaveFundamentals(ctx, []ds.Fundamental{
		{Code: "600002", ReportDate: "2023-12-31", Published: "2024-04-20", ROE: &roeAnnual},
		{Code: "600002", ReportDate: "2024-03-31", Published: "2024-04-20", ROE: &roeQ1},
		{Code: "600003", ReportDate: "2023-09-30", Published: "2024-01-10", ROE: &roe3, DivYieldTTM: &two},
	}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveCashDividends(ctx, []ds.CashDividend{
		{Code: "600002", ExDate: "2024-03-01", ReportDate: "2023-12-31", CashPerShare: 1},
		{Code: "600003", ExDate: "2024-02-01", ReportDate: "2023-12-31", CashPerShare: 5},
	}); err != nil {
		t.Fatal(err)
	}
	rows, err := st.loadFactorResearchRows(ctx, "2024-01-01", "2024-06-30")
	if err != nil {
		t.Fatal(err)
	}
	byDate := rowsFor(rows, "600002")
	apr := byDate["20240430"]
	if len(apr) != 1 {
		t.Fatalf("600002 在 2024-04-30 应只有 1 行，实际 %d 行（同日双报未去重）", len(apr))
	}
	if v := apr[0].values[2]; !v.Valid || v.Float64 != 3 {
		t.Fatalf("同日双报应取最新报告期 ROE=3，实际 %+v", v)
	}
	wantApr := 100 * 0.5 / 9.5
	if v := apr[0].values[3]; !v.Valid || math.Abs(v.Float64-wantApr) > 1e-9 {
		t.Fatalf("送转后股息率应为 %.6f，实际 %+v", wantApr, v)
	}
	mar := byDate["20240331"]
	if len(mar) != 1 {
		t.Fatalf("600002 在 2024-03-31 行数 = %d", len(mar))
	}
	if v := mar[0].values[2]; v.Valid {
		t.Fatalf("2024-04-20 发布的财报不能出现在 3 月末: %+v", v)
	}
	if v := mar[0].values[3]; !v.Valid || math.Abs(v.Float64-100.0/19.0) > 1e-9 {
		t.Fatalf("3 月末股息率应为 %.6f，实际 %+v", 100.0/19.0, v)
	}
	other := rowsFor(rows, "600003")["20240430"]
	if len(other) != 1 || !other[0].values[3].Valid || other[0].values[3].Float64 != 2.5 {
		t.Fatalf("已有 div_yield_ttm 不应被分红回退覆盖: %+v", other)
	}
}

func TestFactorResearchDirectionLongQuintile(t *testing.T) {
	var rows []factorResearchRow
	for _, month := range []string{"20240131", "20240229"} {
		for i := 0; i < 10; i++ {
			r := factorResearchRow{code: fmt.Sprintf("6000%02d", i), date: month, close: 10}
			r.values[0] = sql.NullFloat64{Float64: float64(i + 1), Valid: true} // PE 越小越优
			r.values[1] = sql.NullFloat64{Float64: float64(i + 1), Valid: true} // PB 越小越优
			r.values[2] = sql.NullFloat64{Float64: float64(10 - i), Valid: true}
			r.values[5] = sql.NullFloat64{Float64: float64(i + 1), Valid: true} // 波动越小越优
			r.values[6] = sql.NullFloat64{Float64: float64(i), Valid: true}     // 动量越大越优（此处与收益反向）
			r.returns[0] = sql.NullFloat64{Float64: 0.1 * float64(10-i), Valid: true}
			rows = append(rows, r)
		}
	}
	out := aggregateFactorResearch("2024-01-01", "2024-03-31", rows)
	byKey := map[string]FactorResearchFactor{}
	for _, f := range out.Factors {
		byKey[f.Key] = f
	}
	for _, key := range []string{"value", "pb", "quality", "lowVol"} {
		f := byKey[key]
		if f.Months != 2 || math.Abs(f.RankIC-1) > 1e-9 {
			t.Fatalf("%s 应为正向 RankIC=1，实际 months=%d ic=%v", key, f.Months, f.RankIC)
		}
		if !(f.Quintiles[4] > f.Quintiles[0]) {
			t.Fatalf("%s Q5 应为多头组：%v", key, f.Quintiles)
		}
		if f.Turnover != 0 {
			t.Fatalf("%s 多头组不变时换手应为 0，实际 %v", key, f.Turnover)
		}
		if f.HitRate != 1 {
			t.Fatalf("%s 两个月 IC 都为正，命中月份占比应为 1，实际 %v", key, f.HitRate)
		}
	}
	if f := byKey["momentum"]; math.Abs(f.RankIC+1) > 1e-9 || !(f.Quintiles[4] < f.Quintiles[0]) || f.HitRate != 0 {
		t.Fatalf("动量与收益反向时 RankIC 应为 -1、命中月份占比为 0：%+v", f)
	}
}

func TestFactorResearchCacheConcurrentAndInvalidates(t *testing.T) {
	st := openFactorStore(t)
	ctx := context.Background()
	kinds := map[string]string{}
	for i := 0; i < 12; i++ {
		code := fmt.Sprintf("6001%02d", i)
		kinds[code] = "stock"
		bars := make([]factorBar, 200)
		for j := range bars {
			bars[j] = factorBar{close: 10 + float64(i)*0.1 + float64(j)*0.01*float64(i+1), mult: 1}
		}
		insertFactorBars(t, st, code, bars, 0)
	}
	upsertKinds(t, st, kinds)
	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := st.FactorResearchMonthly(ctx, "2024-01-01", "2024-12-31"); err != nil {
				errs <- err
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		roe := 5.0
		if err := st.SaveFundamentals(ctx, []ds.Fundamental{{Code: "600100", ReportDate: "2023-12-31", Published: "2024-03-01", ROE: &roe}}, time.Now()); err != nil {
			errs <- err
		}
	}()
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("并发因子研究失败: %v", err)
	}
	first, err := st.FactorResearchMonthly(ctx, "2024-01-01", "2024-12-31")
	if err != nil {
		t.Fatal(err)
	}
	// 新同步一批日线后缓存必须失效。
	for i := 0; i < 12; i++ {
		bars := make([]factorBar, 60)
		for j := range bars {
			bars[j] = factorBar{close: 12 + float64(j)*0.01*float64(i+1), mult: 1}
		}
		insertFactorBars(t, st, fmt.Sprintf("6001%02d", i), bars, 200)
	}
	second, err := st.FactorResearchMonthly(ctx, "2024-01-01", "2024-12-31")
	if err != nil {
		t.Fatal(err)
	}
	if second.Samples <= first.Samples {
		t.Fatalf("新日线同步后缓存未失效：samples %d → %d", first.Samples, second.Samples)
	}
	var n int
	if err := st.duck.QueryRow(`SELECT COUNT(*) FROM factor_research_cache`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("旧版本缓存应被清理，剩余 %d 条", n)
	}
}

// v7-W5：缓存命中与过期——没指定终点时按日线最新一天算（数据日期写进 asOf）；新日线入库后当前缓存失效，
// 但 mt.db 里留着上一次的结果，页面先显示它。
func TestFactorResearchLastResultSurvivesNewData(t *testing.T) {
	st := openFactorStore(t)
	ctx := context.Background()
	kinds := map[string]string{}
	for i := 0; i < 6; i++ {
		code := fmt.Sprintf("6002%02d", i)
		kinds[code] = "stock"
		bars := make([]factorBar, 120)
		for j := range bars {
			bars[j] = factorBar{close: 10 + float64(j)*0.01*float64(i+1), mult: 1}
		}
		insertFactorBars(t, st, code, bars, 0)
	}
	upsertKinds(t, st, kinds)
	if _, ok, err := st.FactorResearchCached(ctx, "2024-01-01", ""); err != nil || ok {
		t.Fatalf("还没算过不应命中缓存：ok=%v err=%v", ok, err)
	}
	if _, ok, err := st.FactorResearchLastResult(ctx, "2024-01-01", ""); err != nil || ok {
		t.Fatalf("还没算过不应有上次结果：ok=%v err=%v", ok, err)
	}
	first, err := st.FactorResearchMonthly(ctx, "2024-01-01", "")
	if err != nil {
		t.Fatal(err)
	}
	wantAsOf := intDate(factorDay(119))
	if first.AsOf != wantAsOf || first.To != wantAsOf {
		t.Fatalf("没指定终点时应按日线最新一天算：asOf=%s to=%s，想要 %s", first.AsOf, first.To, wantAsOf)
	}
	if hit, ok, err := st.FactorResearchCached(ctx, "2024-01-01", ""); err != nil || !ok || hit.AsOf != wantAsOf {
		t.Fatalf("算过之后应命中缓存：ok=%v asOf=%s err=%v", ok, hit.AsOf, err)
	}
	// 新的一天日线入库：当前版本的缓存失效，上一次的结果还在，数据日期仍是旧的。
	for i := 0; i < 6; i++ {
		insertFactorBars(t, st, fmt.Sprintf("6002%02d", i), []factorBar{{close: 12, mult: 1}}, 120)
	}
	if _, ok, err := st.FactorResearchCached(ctx, "2024-01-01", ""); err != nil || ok {
		t.Fatalf("新日线入库后缓存应失效：ok=%v err=%v", ok, err)
	}
	last, ok, err := st.FactorResearchLastResult(ctx, "2024-01-01", "")
	if err != nil || !ok {
		t.Fatalf("上一次的结果应还在：ok=%v err=%v", ok, err)
	}
	if last.AsOf != wantAsOf || last.Result.AsOf != wantAsOf || last.ComputedAt == "" {
		t.Fatalf("上一次结果的数据日期不对：%+v", last)
	}
	second, err := st.FactorResearchMonthly(ctx, "2024-01-01", "")
	if err != nil {
		t.Fatal(err)
	}
	if second.AsOf != intDate(factorDay(120)) {
		t.Fatalf("重算后数据日期应前进到新的一天：%s", second.AsOf)
	}
	if last, _, _ := st.FactorResearchLastResult(ctx, "2024-01-01", ""); last.AsOf != second.AsOf {
		t.Fatalf("重算后上次结果应换成新的：%s", last.AsOf)
	}
}

func TestFactorResearchMarketTargets(t *testing.T) {
	st := openFactorStore(t)
	upsertKinds(t, st, map[string]string{"600001": "stock", "600002": "stock", "510300": "fund"})
	series := make([]factorBar, 102)
	for i := range series {
		series[i] = factorBar{10, 1}
	}
	insertFactorBars(t, st, "510300", series, -30)
	insertFactorBars(t, st, "600001", series[:61], -30)
	insertFactorBars(t, st, "600002", series[:61], -30)
	// 1 月 31 日后停牌 10 天，2 月 20 日（市场第 20 天）复权价 12，第 30 天复权价 15。
	for i := range series[:20] {
		series[i] = factorBar{6, 1}
	}
	series[0].mult = 2
	series[19].close = 7.5
	insertFactorBars(t, st, "600001", series[:20], 41)
	rows, err := st.loadFactorResearchRows(t.Context(), "2024-01-01", "2024-03-12")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 {
		t.Errorf("预热月混入研究区间，共 %d 行", len(rows))
	}
	for _, code := range []string{"600001", "600002"} {
		jan := rowsFor(rows, code)["20240131"][0]
		want := 0.0
		if code == "600001" {
			want = .2
		}
		if !jan.values[6].Valid || !jan.returns[0].Valid || math.Abs(jan.returns[0].Float64-want) > 1e-10 || !jan.returns[1].Valid || jan.returns[2].Valid {
			t.Errorf("%s 预热动量或市场目标日不符 %+v", code, jan)
		}
	}
}

func TestFactorResearchTies(t *testing.T) {
	var rows []factorResearchRow
	for m := 1; m <= 3; m++ {
		for i := 9; i >= 0; i-- {
			r := factorResearchRow{date: fmt.Sprintf("20240%d28", m), code: fmt.Sprintf("60000%d", i)}
			r.values[2] = sql.NullFloat64{Float64: float64(i / 3), Valid: true}
			r.returns[0] = sql.NullFloat64{Float64: float64(i / 2), Valid: true}
			if m == 1 {
				r.values[2].Float64 = 1
			}
			if m == 2 {
				r.returns[0].Float64 = 1
			}
			r.returns[1] = sql.NullFloat64{Float64: float64(i), Valid: i == 0 || i == 2 || i == 9}
			rows = append(rows, r)
		}
	}
	f := aggregateFactorResearch("2024-01-01", "2024-03-31", rows).Factors[2]
	// 平均秩的离均差平方和分别为 76.5、80，交叉乘积和 74。
	if f.Months != 1 || f.HitRate != 1 || math.Abs(f.RankIC-74/math.Sqrt(76.5*80)) > 1e-10 || math.Abs(f.Decay[1]-math.Sqrt(.75)) > 1e-10 {
		t.Errorf("并列秩或有效月份不符 %+v", f)
	}
	if f.Quintiles[4] != (4+4+1+1+4+4)/6.0 {
		t.Errorf("五分组同分按代码升序 %v", f.Quintiles)
	}
}

func TestFactorResearchWriteVersion(t *testing.T) {
	st, ctx := openFactorStore(t), t.Context()
	upsertKinds(t, st, map[string]string{"600001": "stock"})
	insertFactorBars(t, st, "600001", []factorBar{{10, 1}}, 0)
	v := 10.0
	report := func() {
		if err := st.SaveFundamentals(ctx, []ds.Fundamental{{Code: "600001", ReportDate: "2023-09-30", Published: "2023-10-20", ROE: &v}}, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	report()
	check := func(name string, write func()) {
		t.Helper()
		if _, err := st.FactorResearchMonthly(ctx, "", ""); err != nil {
			t.Fatal(err)
		}
		write()
		if _, ok, err := st.FactorResearchCached(ctx, "", ""); err != nil || ok {
			t.Errorf("%s 后仍命中 %v %v", name, ok, err)
		}
	}
	check("同日更正", func() { insertFactorBars(t, st, "600001", []factorBar{{11, 2}}, 0) })
	v = 12
	check("同公告日重写", report)
	check("只补估值", func() {
		if n, err := st.SaveValuation(ctx, map[string][]valuation.Row{"600001": {{D: 20240101, PETTM: &v, TotalMV: &v}}}); err != nil || n != 1 {
			t.Fatal(n, err)
		}
	})
	if SnapshotSupported {
		snap, err := st.ExportParquetSnapshot(ctx, "valuation", time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.duck.Exec("DELETE FROM stock_daily_ext"); err != nil {
			t.Fatal(err)
		}
		check("快照仅新增估值", func() {
			if _, err := st.ImportParquetSnapshot(ctx, snap.Name, time.Now()); err != nil {
				t.Fatal(err)
			}
		})
	}
	if err := st.saveFactorResearchLast(ctx, "2015-01-01|latest", "2024-01-01", `{"samples":99}`); err != nil {
		t.Fatal(err)
	}
	if old, ok, err := st.FactorResearchLastResult(ctx, "", ""); err != nil || ok && old.Result.Samples == 99 {
		t.Errorf("读到旧口径 %v %v", old, err)
	}
}
