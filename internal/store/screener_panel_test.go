package store

import (
	"context"
	"database/sql"
	"maps"
	"math"
	"math/rand"
	"reflect"
	"slices"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/screen"
)

// panelFixture 在 newScanFixture 上补齐证券清单、财报与分红；分红日一部分正好是除权日。
func panelFixture(t *testing.T) scanFixture {
	f, ctx := newScanFixture(t), context.Background()
	targets := []*sql.DB{f.s.duck}
	if duckDialect() {
		targets = append(targets, f.scan.db)
	}
	var bars, exts, funds, divs [][]any
	// 夹具只有三年：另加几只九年的，近 5 年分位的窗口两头才都有数据。有些日子只有成交量没有成交额。
	rnd := rand.New(rand.NewSource(11))
	for _, code := range []string{"600777", "000777", "300777"} {
		f.codes = append(f.codes, code)
		px := 20.0
		for d := time.Date(2017, 1, 2, 0, 0, 0, 0, time.UTC); d.Year() < 2026; d = d.AddDate(0, 0, 1+int(d.Weekday()/5)*2) {
			px = max(1, px*(1+rnd.NormFloat64()*0.02))
			day, amount := dateInt(d.Format(time.DateOnly)), any(px*1e6)
			if rnd.Intn(4) == 0 {
				amount = nil
			}
			bars = append(bars, []any{code, day, px, 1.0, "test"})
			exts = append(exts, []any{code, day, px, px, px, 1e6, amount, px - 5, px / 8, px * 1e8, px * 9e7})
		}
	}
	slices.Sort(f.codes)
	seen := map[string]bool{}
	for i, code := range f.codes {
		kind := SecStock
		if ds.IsExchangeFund(code) {
			kind = SecFund
		}
		if _, err := f.s.db.Exec(`INSERT INTO stock_list(code,kind,delisted,last_date,updated_at) VALUES(?,?,?,?,'x')`, code, kind, i%7/6, f.days[len(f.days)-1]); err != nil {
			t.Fatal(err)
		}
		for q, report := range []string{"2022-12-31", "2023-06-30", "2023-12-31", "2024-06-30", "2024-12-31", "2025-06-30"} {
			at, _ := time.Parse(time.DateOnly, report)
			roe, debt := float64(i+q), any(float64(q*10))
			if q == 2 {
				debt = nil
			}
			funds = append(funds, []any{code, report, at.AddDate(0, 0, 40+i%60).Format(time.DateOnly), roe, float64(i - q*3), 1.5, float64(q) / 2, debt, "x"})
		}
		add := func(d int, cash float64) {
			if key := code + intDate(d); !seen[key] {
				seen[key] = true
				divs = append(divs, []any{code, intDate(d), intDate(d), cash})
			}
		}
		for k := 40 + i; k < len(f.days); k += 170 {
			add(f.days[k], 0.1+float64(i%5)/10)
		}
		rows, err := f.scan.db.QueryContext(ctx, `SELECT d FROM stock_bar WHERE code=? AND mult>1.01 ORDER BY d`, code)
		if err != nil {
			t.Fatal(err)
		}
		for n := 0; rows.Next(); n++ {
			var d int
			if err := rows.Scan(&d); err != nil {
				t.Fatal(err)
			}
			if n%3 == 0 {
				add(d, 0.2)
			}
		}
		rows.Close()
	}
	for _, db := range targets {
		tx, err := db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		if err := bulkInsertLiteral(ctx, tx, `INSERT INTO stock_bar(code,d,close,mult,source) VALUES `, bars, 0); err != nil {
			t.Fatal(err)
		}
		if err := bulkInsertLiteral(ctx, tx, `INSERT INTO stock_daily_ext(code,d,open,high,low,volume,amount,pe_ttm,pb,total_mv,float_mv) VALUES `, exts, 0); err != nil {
			t.Fatal(err)
		}
		if err := bulkInsertLiteral(ctx, tx, `INSERT INTO stock_fundamental(code,report_date,published_at,roe,net_profit_yoy,rev_yoy,div_yield_ttm,debt_ratio,updated_at) VALUES `, funds, 0); err != nil {
			t.Fatal(err)
		}
		if err := bulkInsertLiteral(ctx, tx, `INSERT INTO stock_cash_dividend(code,ex_date,report_date,cash_per_share) VALUES `, divs, 0); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

// sameColumn 比较一列；浮点要求逐位相同（NaN 等于 NaN：夹具里有收盘价为 0 的日子）。
func sameColumn(a, b reflect.Value) bool {
	x, ok := a.Interface().(*float64)
	if y, _ := b.Interface().(*float64); ok && x != nil && y != nil {
		return math.Float64bits(*x) == math.Float64bits(*y) || math.IsNaN(*x) && math.IsNaN(*y)
	}
	return reflect.DeepEqual(a.Interface(), b.Interface())
}

// 多期一起取的截面与选股页那一天的截面逐行逐列相同（浮点逐位）。两边的取数口径各写了一份，这里防止改一处漏一处。
func TestScreenerPanelMatchesSnapshot(t *testing.T) {
	f, ctx := panelFixture(t), context.Background()
	m := f.s.MultiFactorSource(intDate(f.days[0]), intDate(f.days[len(f.days)-1]))
	if err := m.init(ctx); err != nil {
		t.Fatal(err)
	}
	var dates []int
	for i := 5; i < len(f.days); i += 23 {
		dates = append(dates, f.days[i])
	}
	readers := map[string]func(p *screenPanel) error{"普通版取法": func(p *screenPanel) error { return p.readSQLite(ctx, f.scan) }}
	if duckDialect() {
		readers["DuckDB 取法"] = func(p *screenPanel) error { return p.readDuck(ctx, f.s.duckRead) }
	}
	filled := map[string]int{}
	late := dates[len(dates)-4:] // 只取靠后几期：近 5 年分位要另外往前读一段
	for name, read := range readers {
		for _, c := range []struct {
			need  screenNeed
			dates []int
		}{{screenNeed{pct: true, div: true}, dates}, {screenNeed{pct: true, div: true}, late}, {screenNeed{}, late}} {
			need, dates := c.need, c.dates
			got, err := m.runScreenPanel(ctx, dates, need, read)
			if err != nil {
				t.Fatal(name, err)
			}
			for k, d := range dates {
				want, _, err := f.s.BuildScreenerSnapshotAt(ctx, intDate(d))
				if err != nil {
					t.Fatal(err)
				}
				want = slices.DeleteFunc(want, func(r ScreenerRow) bool { return r.Kind != SecStock })
				if len(got[k]) != len(want) {
					t.Fatalf("%s %d：%d 行，应为 %d 行", name, d, len(got[k]), len(want))
				}
				for i, w := range want {
					if !need.pct {
						w.PEPct5Y, w.PBPct5Y = nil, nil
					}
					if !need.div {
						w.DivYieldTTM = nil
					}
					g, wv := reflect.ValueOf(got[k][i]), reflect.ValueOf(w)
					for c := range wv.NumField() {
						col := wv.Type().Field(c).Name
						if !sameColumn(g.Field(c), wv.Field(c)) {
							t.Fatalf("%s %d %s 的 %s 不同：得到 %v，应为 %v", name, d, w.Code, col, reflect.Indirect(g.Field(c)), reflect.Indirect(wv.Field(c)))
						}
						if !wv.Field(c).IsZero() {
							filled[col]++
						}
					}
				}
			}
		}
	}
	for _, col := range []string{"Close", "Ret1", "Turnover", "Ret20", "Ret60", "AboveMA200", "DistMA200", "PETTM", "PB", "ROE", "DivYieldTTM",
		"ProfitYoY", "DebtRatio", "Vol20", "PEPct5Y", "PBPct5Y", "TotalMV", "Amount"} {
		if filled[col] < 50 {
			t.Errorf("%s 只有 %d 处有值，比对没有意义", col, filled[col])
		}
	}
}

// 报过名单的回测与逐日单独取选出的股票相同，且名单里的日子只读一遍；落库的条件把后面几期一起存下。
func TestPlannedScreensMatchPerDay(t *testing.T) {
	f, ctx := panelFixture(t), context.Background()
	var days []string
	for i := 230; i < len(f.days); i += 40 {
		days = append(days, intDate(f.days[i]))
	}
	days = append(days, "2025-06-08") // 周日没有日线：退到前一个交易日，和单日截面一样
	slices.Sort(days)
	open := func() *MultiFactorSource { return f.s.MultiFactorSource("2023-01-01", "2025-12-31") }
	filters := []screen.Filter{{PEPctMax: ptr(40)}, {DivYieldMin: ptr(1), Vol20Max: ptr(60)}, {AboveMA200: "1", PEMax: ptr(80)}, {TurnoverMin: ptr(0.1), ROEMin: ptr(5)}}
	want := map[screenStep][]string{}
	for i, flt := range filters {
		single, planned := open(), open()
		planned.Plan(days)
		total := 0
		for n, day := range days {
			codes := must(single.screenCodes(ctx, day, flt))(t)
			if got := must(planned.screenCodes(ctx, day, flt))(t); !slices.Equal(got, codes) {
				t.Fatalf("条件 %d %s：得到 %v，应为 %v", i, day, got, codes)
			}
			if n == 0 && len(planned.screened) != len(days)-1 {
				t.Fatalf("第一期应把有日线的 %d 期一次算好，实际 %d 期", len(days)-1, len(planned.screened))
			}
			total += len(codes)
			flt.Kind = "stock"
			want[screenStep{day, must(screenStepKey(flt))(t)}] = codes
		}
		if total == 0 {
			t.Fatalf("条件 %d 一只都没选出", i)
		}
	}
	saved := open()
	saved.SaveScreens(filters)
	saved.Plan(days)
	must(saved.screenCodes(ctx, days[0], filters[1]))(t)
	rows, err := f.s.db.Query(`SELECT d, filter, codes FROM preset_screen_step`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	stored := map[screenStep][]string{}
	for rows.Next() {
		var d, key, codes string
		if err := rows.Scan(&d, &key, &codes); err != nil {
			t.Fatal(err)
		}
		stored[screenStep{d, key}] = screen.SplitList(codes)
	}
	maps.DeleteFunc(want, func(s screenStep, _ []string) bool { return s.date == "2025-06-08" })
	if len(stored) != len(want) {
		t.Fatalf("存了 %d 条，应为 %d 条", len(stored), len(want))
	}
	for step, codes := range want {
		if !slices.Equal(stored[step], codes) && len(stored[step])+len(codes) > 0 {
			t.Fatalf("%v：存的是 %v，应为 %v", step, stored[step], codes)
		}
	}
}

// 同一个数据源算到一半时历史数据变了：它手里的财报、分红还是旧的，按旧数据算的结果不能存成新版本，
// 也不能把别的计算按新版本存好的行删掉；新建的数据源取到的是按新数据算的结果。
func TestSavedScreensKeepVersionOfLoadedData(t *testing.T) {
	f, ctx := panelFixture(t), context.Background()
	day := func(i int) string { return intDate(f.days[i]) }
	first, second, third := []string{day(300), day(320)}, []string{day(460), day(480)}, []string{day(490), day(500)}
	flt := screen.Filter{ROEMin: ptr(30)}
	open := func(save bool, days []string) *MultiFactorSource {
		m := f.s.MultiFactorSource("2023-01-01", "2025-12-31")
		if save {
			m.SaveScreens([]screen.Filter{flt})
		}
		m.Plan(days)
		return m
	}
	running := open(true, first)
	must(running.screenCodes(ctx, first[0], flt))(t)
	before := must(open(false, second).screenCodes(ctx, second[0], flt))(t)

	var items []ds.Fundamental
	for i, code := range f.codes {
		items = append(items, ds.Fundamental{Code: code, ReportDate: "2024-06-30", Published: "2024-08-01", ROE: ptr(float64(60 - i))})
	}
	if err := f.s.SaveFundamentals(ctx, items, time.Now()); err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{}
	for _, d := range slices.Concat(second, third) {
		want[d] = must(open(false, nil).screenCodes(ctx, d, flt))(t)
	}
	if len(before) == 0 || len(want[second[0]]) == 0 || slices.Equal(before, want[second[0]]) {
		t.Fatalf("改财报前后选出的应不同：%v / %v", before, want[second[0]])
	}
	must(open(true, third).screenCodes(ctx, third[0], flt))(t) // 别的计算已按新数据存好后面两期

	running.Plan(second)
	must(running.screenCodes(ctx, second[0], flt))(t)
	version := must(f.s.screenerHistoryVersion(ctx))(t)
	stored := map[string][]string{}
	rows, err := f.s.db.Query(`SELECT d, codes FROM preset_screen_step WHERE version=?`, version)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var d, codes string
		if err := rows.Scan(&d, &codes); err != nil {
			t.Fatal(err)
		}
		if stored[d] = screen.SplitList(codes); !slices.Equal(stored[d], want[d]) {
			t.Errorf("%s 按旧数据算的结果存成了新版本：%v，应为 %v", d, stored[d], want[d])
		}
	}
	for _, d := range third {
		if _, ok := stored[d]; !ok {
			t.Errorf("%s 按新版本存好的结果被删掉了", d)
		}
	}
	for d, codes := range want {
		if got := must(open(true, nil).screenCodes(ctx, d, flt))(t); !slices.Equal(got, codes) {
			t.Errorf("%s 新建的数据源取到 %v，应为 %v", d, got, codes)
		}
	}
}
