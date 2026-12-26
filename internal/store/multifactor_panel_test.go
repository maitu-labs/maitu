package store

import (
	"context"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"market-thermometer/internal/backtest"
	ds "market-thermometer/internal/datasource"
)

// panelWindows 取夹具里从第 first 个交易日起、每隔 step 个交易日的决策日窗口。
func panelWindows(f scanFixture, first, step int) (windows []mfWindow, dates []string) {
	for i := first; i < len(f.days); i += step {
		at, _ := time.Parse("20060102", fmt.Sprint(f.days[i]))
		windows = append(windows, mfWindowOf(at))
		dates = append(dates, at.Format(time.DateOnly))
	}
	return windows, dates
}

// sameBits 要求逐位相同（不像 sameRows 那样在 DuckDB 下放宽）。
func sameBits(t *testing.T, name string, got, want []crossRow) {
	t.Helper()
	if len(got) != len(want) {
		t.Errorf("%s：%d 行，应为 %d 行", name, len(got), len(want))
		return
	}
	for i := range got {
		g, w := got[i], want[i]
		for _, pair := range [][2]float64{{g.close, w.close}, {g.p0, w.p0}, {g.p20.Float64, w.p20.Float64}, {g.p60.Float64, w.p60.Float64},
			{g.var20.Float64, w.var20.Float64}, {g.pe.Float64, w.pe.Float64}, {g.pb.Float64, w.pb.Float64}, {g.amount.Float64, w.amount.Float64}} {
			if math.Float64bits(pair[0]) != math.Float64bits(pair[1]) {
				t.Errorf("%s 第 %d 行不同：\n得到 %+v\n应为 %+v", name, i, g, w)
				return
			}
		}
		if g.code != w.code || g.lastD != w.lastD || g.n20 != w.n20 || g.p20.Valid != w.p20.Valid || g.p60.Valid != w.p60.Valid ||
			g.var20.Valid != w.var20.Valid || g.pe.Valid != w.pe.Valid || g.pb.Valid != w.pb.Valid || g.amount.Valid != w.amount.Valid {
			t.Errorf("%s 第 %d 行不同：\n得到 %+v\n应为 %+v", name, i, g, w)
			return
		}
	}
}

// 普通版：多个决策日一起取，和逐日各取一次逐位相同（夹具里有连续除权、长停牌、无效价格与乘数、缺估值）。
func TestCrossSectionsMatchSingleDay(t *testing.T) {
	f, ctx := newScanFixture(t), context.Background()
	windows, dates := panelWindows(f, 3, 7)
	got := must(f.scan.crossSections(ctx, f.codes, windows))(t)
	rows := 0
	for k, date := range dates {
		at, _ := time.Parse(time.DateOnly, date)
		// 只取这一天：窗口就这一个，查询范围和改动前的逐日取数相同
		want := must(f.scan.crossSections(ctx, f.codes, []mfWindow{mfWindowOf(at)}))(t)[0]
		sameBits(t, "截面 "+date, got[k], want)
		rows += len(want)
	}
	if len(dates) < 100 || rows < 3000 {
		t.Fatalf("只比了 %d 天 %d 行，测试没有意义", len(dates), rows)
	}
}

// DuckDB 版：多期一起取（Go 里算）与原来每个决策日一条窗口 SQL 对得上。
//   - 最后交易日、收盘价、PE、PB：逐位相同；
//   - 复权价（20 / 60 日涨幅的原料）：窗口内至多两次除权时逐位相同。夹具里除权很密，三次以上时 DuckDB 窗口聚合的结合顺序
//     不保证与顺序累加一致，只要求相对误差 1e-12 以内（真实数据里 130 天内三次除权极少）；
//   - 方差、日均成交额：原 SQL 的聚合是并行的，同一份数据连跑两次末位就可能不同，只要求相对误差 1e-12 以内。
func TestCrossBlockSQLMatchesPerDaySQL(t *testing.T) {
	if !duckDialect() {
		t.Skip("只有 DuckDB 版走 crossBlockSQL")
	}
	f, ctx := newScanFixture(t), context.Background()
	windows, dates := panelWindows(f, 3, 7)
	got := must(f.s.crossBlockSQL(ctx, f.codes, windows, map[float64]float64{}))(t)
	events := map[string][]int{} // 证券 → 除权日
	rows, err := f.s.duck.QueryContext(ctx, `SELECT code, d FROM stock_bar WHERE mult > 0 AND mult <> 1 AND close > 0 ORDER BY code, d`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var code string
		var d int
		if err := rows.Scan(&code, &d); err != nil {
			t.Fatal(err)
		}
		events[code] = append(events[code], d)
	}
	near := func(a, b float64) bool { return math.Abs(a-b) <= 1e-12*max(1, math.Abs(b)) }
	exact, loose, sameVar := 0, 0, 0
	for k, date := range dates {
		at, _ := time.Parse(time.DateOnly, date)
		want := slices.DeleteFunc(must(f.s.crossRowsSQL(ctx, at))(t), func(r crossRow) bool { return !slices.Contains(f.codes, r.code) })
		slices.SortFunc(want, func(a, b crossRow) int { return strings.Compare(a.code, b.code) })
		if len(got[k]) != len(want) {
			t.Fatalf("%s：%d 行，应为 %d 行", date, len(got[k]), len(want))
		}
		for i, w := range want {
			g := got[k][i]
			if !near(g.var20.Float64, w.var20.Float64) || !near(g.amount.Float64, w.amount.Float64) {
				t.Fatalf("%s %s 方差或成交额不同：\n得到 %+v\n应为 %+v", date, w.code, g, w)
			}
			if g.var20 == w.var20 {
				sameVar++
			}
			inWindow := 0
			for _, d := range events[w.code] {
				if d > windows[k].barFrom && d <= windows[k].d {
					inWindow++
				}
			}
			if inWindow > 2 {
				loose++
				if !near(g.p0, w.p0) || !near(g.p20.Float64, w.p20.Float64) || !near(g.p60.Float64, w.p60.Float64) {
					t.Fatalf("%s %s 复权价不同：\n得到 %+v\n应为 %+v", date, w.code, g, w)
				}
				g.p0, g.p20.Float64, g.p60.Float64 = w.p0, w.p20.Float64, w.p60.Float64
			} else {
				exact++
			}
			g.var20.Float64, g.amount.Float64 = w.var20.Float64, w.amount.Float64
			sameBits(t, "截面 "+date+" "+w.code, []crossRow{g}, want[i:i+1])
		}
	}
	// 方差绝大多数应逐位相同：算法或更新顺序写错的话，这里会掉到一半以下
	if total := exact + loose; exact < 2000 || loose == 0 || sameVar*10 < total*9 {
		t.Fatalf("复权价逐位比了 %d 行、放宽比了 %d 行，方差逐位相同 %d 行，不符合预期", exact, loose, sameVar)
	}
}

// 报过多期名单的数据源，逐期截面（含财报、股息率）与不报名单时相同；名单外的日子照常能取。
func TestPlannedCrossSectionMatchesUnplanned(t *testing.T) {
	f, ctx := newScanFixture(t), context.Background()
	if duckDialect() {
		t.Skip("DuckDB 版的数值比对见 TestCrossBlockSQLMatchesPerDaySQL（连续三次以上除权时允许末位误差）")
	}
	var list []ds.Stock
	var funds []ds.Fundamental
	var divs []ds.CashDividend
	for i, code := range f.codes {
		kind := ds.KindStock
		if code[0] == '5' {
			kind = ds.KindFund
		}
		list = append(list, ds.Stock{Code: code, Kind: kind})
		for q := range 10 { // 发布日有早有晚，后一期可能先于前一期发布
			report := time.Date(2023, 3, 31, 0, 0, 0, 0, time.UTC).AddDate(0, 3*q, 0)
			roe := float64(i + q)
			item := ds.Fundamental{Code: code, ReportDate: report.Format(time.DateOnly), Published: report.AddDate(0, 0, 20+(i*7+q*13)%90).Format(time.DateOnly), ROE: &roe}
			if (i+q)%3 == 0 {
				debt := float64(q * 5)
				item.DebtRatio = &debt
			}
			funds = append(funds, item)
		}
		if i%2 == 0 {
			divs = append(divs, ds.CashDividend{Code: code, ExDate: intDate(f.days[200+i]), ReportDate: "2023-12-31", CashPerShare: 0.3})
		}
	}
	if err := f.s.UpsertStockList(ctx, list, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := f.s.SaveFundamentals(ctx, funds, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := f.s.SaveCashDividends(ctx, divs); err != nil {
		t.Fatal(err)
	}
	_, dates := panelWindows(f, 150, 6) // 一百多期，超过一块（mfPanelDates）
	if len(dates) <= mfPanelDates {
		t.Fatalf("只有 %d 期，没有跨块", len(dates))
	}
	from, to := intDate(f.days[0]), intDate(f.days[len(f.days)-1])
	planned, plain := f.s.MultiFactorSource(from, to), f.s.MultiFactorSource(from, to)
	planned.Plan(dates)
	off := intDate(f.days[151]) // 名单外的一天
	byCode := func(a, b backtest.MFStock) int { return strings.Compare(a.Code, b.Code) }
	withFund := 0
	for _, date := range append(slices.Clone(dates), off) {
		got, want := must(planned.CrossSection(ctx, date))(t), must(plain.CrossSection(ctx, date))(t)
		slices.SortFunc(got, byCode)
		slices.SortFunc(want, byCode)
		if len(want) < 20 || !reflect.DeepEqual(got, want) {
			t.Fatalf("%s 的截面不同（%d / %d 只）", date, len(got), len(want))
		}
		for _, s := range want {
			if s.ROE != nil && s.DivYield != nil {
				withFund++
			}
		}
	}
	if withFund == 0 {
		t.Fatal("没有一行同时带财报和股息率，测试没有意义")
	}
}

// 有日线的证券改了股票 / 基金类别，历史行情版本要变：按它存着的逐期筛选结果里还是旧的股票池。
func TestRetypedSecurityBumpsHistoryVersion(t *testing.T) {
	st, ctx := openFactorStore(t), context.Background()
	upsertKinds(t, st, map[string]string{"600001": ds.KindStock, "600002": ds.KindStock})
	if err := st.SaveStockBars(ctx, "fixture", map[string][]ds.StockBar{"600001": {{Date: "2024-01-02", Close: 10, Mult: 1}}}); err != nil {
		t.Fatal(err)
	}
	version := func() string {
		return must(st.screenerHistoryVersion(ctx))(t) + "|" + must(st.AnalyticsVersion(ctx))(t)
	}
	before := version()
	upsertKinds(t, st, map[string]string{"600001": ds.KindStock, "600002": ds.KindFund}) // 类别没变；没有日线的改了也不影响历史
	if got := version(); got != before {
		t.Fatalf("没有影响历史股票池的清单更新不该动版本：%s → %s", before, got)
	}
	upsertKinds(t, st, map[string]string{"600001": ds.KindFund})
	if got := version(); got == before || strings.Split(got, "|")[0] == strings.Split(before, "|")[0] {
		t.Fatalf("有日线的证券改了类别，历史行情版本应变：%s → %s", before, got)
	}
}

// 行情写进去了、版本号却没加上时要记下来（按版本留着的结果先停用），下一次加上了再恢复。
func TestAnalyticsVersionLostUntilNextBump(t *testing.T) {
	st, ctx := openFactorStore(t), context.Background()
	if st.AnalyticsVersionLost() {
		t.Fatal("新库不该是丢版本状态")
	}
	if _, err := st.db.Exec(`ALTER TABLE meta RENAME TO meta_gone`); err != nil {
		t.Fatal(err)
	}
	if err := st.bumpScreenerDataVersion(ctx, 0); err == nil || !st.AnalyticsVersionLost() {
		t.Fatalf("版本没加上应记下来：err=%v lost=%v", err, st.AnalyticsVersionLost())
	}
	if _, err := st.db.Exec(`ALTER TABLE meta_gone RENAME TO meta`); err != nil {
		t.Fatal(err)
	}
	if err := st.bumpScreenerDataVersion(ctx, 0); err != nil || st.AnalyticsVersionLost() {
		t.Fatalf("下一次加上后应恢复：err=%v lost=%v", err, st.AnalyticsVersionLost())
	}
}
