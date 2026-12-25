package store

import (
	"context"
	"database/sql"
	"fmt"
	"maps"
	"math"
	"math/rand"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// 普通版逐只取数（sqlite_market.go）与原来的整表 SQL 必须给出相同结果：
//   - CGO=0：同一个 SQLite 库上比，要求逐位相同；
//   - CGO=1：原 SQL 在 DuckDB 上跑，逐只取数在另一个写入相同数据的 SQLite 文件上跑，浮点允许末位误差。

type scanFixture struct {
	s     *Store
	scan  *sqliteScan
	codes []string // 证券清单（含没有日线的代码；不含有日线但没登记的代码）
	days  []int
}

func newScanFixture(t testing.TB) scanFixture {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "mt.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	f := scanFixture{s: s}
	targets := []*sql.DB{s.duck}
	if duckDialect() {
		db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(filepath.Join(t.TempDir(), "scan.db")))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		if _, err := db.Exec(duckSchema); err != nil {
			t.Fatal(err)
		}
		targets = append(targets, db)
		f.scan = &sqliteScan{db: db, gate: newScanGate(2), workers: 2}
	} else {
		f.scan = s.sqliteScan()
	}
	for d := time.Date(2023, 1, 2, 0, 0, 0, 0, time.UTC); d.Year() < 2026; d = d.AddDate(0, 0, 1) {
		if w := d.Weekday(); w != time.Saturday && w != time.Sunday {
			f.days = append(f.days, dateInt(d.Format(time.DateOnly)))
		}
	}
	r := rand.New(rand.NewSource(7))
	var bars, exts [][]any
	add := func(code string, first, last int) {
		px, fund := 3+r.Float64()*60, code[0] == '5'
		for i := first; i < last; i++ {
			d := f.days[i]
			if r.Intn(40) == 0 {
				i += r.Intn(45) // 停牌一段时间，有的超过除权前收的 30 天回看
			}
			px = max(0.5, px*(1+r.NormFloat64()*0.025))
			c := math.Round(px*100) / 100
			switch r.Intn(300) {
			case 0:
				c = 0 // 无效收盘价
			case 1, 2, 3:
				c = math.Round(c*2) / 2 // 制造相同的价格
			}
			mult := 1.0
			switch r.Intn(120) {
			case 0:
				mult = 1 + r.Float64()*0.4
			case 1:
				mult = 1 + 1e-10 // 当作没有除权
			case 2:
				mult = 0 // 无效乘数
			case 3:
				mult = 0.97
			}
			bars = append(bars, []any{code, d, c, mult, "test"})
			if r.Intn(25) == 0 {
				continue // 当天没有扩展行
			}
			row := []any{code, d, c, c, c, nil, nil, nil, nil, nil, nil}
			if r.Intn(10) > 0 {
				row[5], row[6] = float64(r.Intn(1e6)), float64(r.Intn(1e8))/7
			}
			if !fund && r.Intn(6) > 0 {
				row[7], row[8] = math.Round((c-6)*100)/100, math.Round(c/9*100)/100
				if r.Intn(5) > 0 {
					row[9], row[10] = c*1.3e8, c*1.1e8
				}
			}
			exts = append(exts, row)
		}
	}
	n := len(f.days)
	for i := range 60 {
		prefix := []string{"600", "000", "300", "688", "920", "83", "302", "200", "510"}[i%9]
		code := prefix + fmt.Sprintf("%0*d", 6-len(prefix), i+100)
		first, last := 0, n
		switch i % 5 {
		case 1:
			first = r.Intn(n - 5) // 次新股
		case 2:
			last = n - r.Intn(200) // 停牌或退市
		}
		add(code, first, last)
		if i%19 != 0 { // 留几只有日线但没登记的
			f.codes = append(f.codes, code)
		}
	}
	for _, code := range []string{"510300", "512480", "518880"} { // 主题 ETF
		add(code, 0, n)
		f.codes = append(f.codes, code)
	}
	exts = append(exts, []any{"600999", f.days[n-3], 1.0, 1.0, 1.0, 1.0, 1.0, 5.0, 1.0, 1e9, 1e9}) // 只有估值没有日线
	f.codes = append(f.codes, "600998", "600999")
	slices.Sort(f.codes)
	ctx := context.Background()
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
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

// sameValue 比较两份结果；同一引擎要求逐位相同，跨引擎时浮点允许 1e-9 的相对误差。
func sameValue(a, b reflect.Value) bool {
	switch a.Kind() {
	case reflect.Float64:
		x, y := a.Float(), b.Float()
		if math.Float64bits(x) == math.Float64bits(y) {
			return true
		}
		return duckDialect() && math.Abs(x-y) <= 1e-9*max(1, math.Abs(x))
	case reflect.Struct:
		for i := range a.NumField() {
			if !sameValue(a.Field(i), b.Field(i)) {
				return false
			}
		}
		return true
	case reflect.Array, reflect.Slice:
		if a.Len() != b.Len() {
			return false
		}
		for i := range a.Len() {
			if !sameValue(a.Index(i), b.Index(i)) {
				return false
			}
		}
		return true
	case reflect.String:
		return a.String() == b.String()
	case reflect.Bool:
		return a.Bool() == b.Bool()
	default:
		return a.Int() == b.Int()
	}
}

func sameRows[T any](t *testing.T, name string, got, want []T) {
	t.Helper()
	if len(want) == 0 {
		t.Errorf("%s：对照结果是空的，测试没有意义", name)
	}
	if len(got) != len(want) {
		t.Errorf("%s：%d 行，应为 %d 行", name, len(got), len(want))
		return
	}
	for i := range got {
		if !sameValue(reflect.ValueOf(got[i]), reflect.ValueOf(want[i])) {
			t.Errorf("%s 第 %d 行不同：\n得到 %+v\n应为 %+v", name, i, got[i], want[i])
			return
		}
	}
}

// must 接住“结果, 错误”形式的返回值。
func must[T any](v T, err error) func(testing.TB) T {
	return func(t testing.TB) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

func TestSQLiteScanMatchesSQL(t *testing.T) {
	f, ctx := newScanFixture(t), context.Background()
	last := f.days[len(f.days)-1]
	for _, asOf := range []int{last, f.days[len(f.days)-130], f.days[300], f.days[10]} {
		t.Run(fmt.Sprint(asOf), func(t *testing.T) {
			// 市场广度
			var themes []string
			for _, e := range coreThemeETFs {
				themes = append(themes, e.Code)
			}
			byCode := func(a, b breadthRow) int { return strings.Compare(a.code, b.code) }
			gotB, wantB := must(f.scan.breadth(ctx, asOf, asOf, themes))(t), must(f.s.breadthRowsSQL(ctx, asOf, asOf))(t)
			slices.SortFunc(gotB, byCode)
			slices.SortFunc(wantB, byCode)
			sameRows(t, "广度", gotB, wantB)

			// 选股：日线与估值
			gotBars, wantBars := must(f.scan.recentBars(ctx, f.codes, asOf-20000, asOf, 205))(t), must(f.s.screenerBarsSQL(ctx, asOf))(t)
			gotExt, wantExt := must(f.scan.screenerExt(ctx, f.codes, asOf, true))(t), must(f.s.screenerExtsSQL(ctx, asOf))(t)
			for _, code := range f.codes {
				if len(wantBars[code]) > 0 || len(gotBars[code]) > 0 {
					sameRows(t, "选股日线 "+code, gotBars[code], wantBars[code])
				}
				sameRows(t, "选股估值 "+code, []screenerExt{gotExt[code]}, []screenerExt{wantExt[code]})
			}

			// 多因子截面
			at, _ := time.Parse("20060102", fmt.Sprint(asOf))
			wantX := slices.DeleteFunc(must(f.s.crossRowsSQL(ctx, at))(t), func(r crossRow) bool { return !slices.Contains(f.codes, r.code) })
			slices.SortFunc(wantX, func(a, b crossRow) int { return strings.Compare(a.code, b.code) })
			sameRows(t, "多因子截面", must(f.scan.crossSection(ctx, f.codes, at))(t), wantX)

			// 除权事件（含前收的 30 天回看边界）
			type event struct {
				code       string
				d          int
				mult, prev float64
			}
			collect := func(run func(context.Context, int, int, func(string, int, float64, float64)) error) (out []event) {
				if err := run(ctx, f.days[5], asOf, func(code string, d int, mult, prev float64) { out = append(out, event{code, d, mult, prev}) }); err != nil {
					t.Fatal(err)
				}
				slices.SortFunc(out, func(a, b event) int {
					if c := strings.Compare(a.code, b.code); c != 0 {
						return c
					}
					return a.d - b.d
				})
				return out
			}
			sameRows(t, "除权事件", collect(f.scan.multEvents), collect(f.s.multEventsSQL))
			if duckDialect() { // DuckDB 正式路径用列表取数，须与窗口查询完全相同
				if got, want := collect(f.s.multEventsLists), collect(f.s.multEventsSQL); len(want) == 0 || !slices.Equal(got, want) {
					t.Errorf("列表取的除权事件与窗口查询不同：%d 条，应为 %d 条", len(got), len(want))
				}
			}

			if got := must(f.scan.maxDay(ctx, asOf))(t); got != asOf {
				t.Errorf("最新交易日 = %d，应为 %d", got, asOf)
			}
			if asOf != last {
				sameRows(t, "之后的交易日", must(f.scan.daysAfter(ctx, asOf, 120))(t), must(f.s.barDaysAfterSQL(ctx, asOf, 120))(t))
			}
		})
	}
	for _, from := range []int{f.days[0], f.days[200]} {
		got, want := must(f.scan.factorRows(ctx, f.codes, from, last))(t), must(f.s.factorRowsSQL(ctx, f.codes, from, last))(t)
		key := func(a, b factorResearchRow) int { return strings.Compare(a.code+a.date, b.code+b.date) }
		slices.SortFunc(want, key) // DuckDB 不保证行序
		sameRows(t, "因子", got, want)
	}
}

// 空库与只有一只证券时不报错。
func TestSQLiteScanEmpty(t *testing.T) {
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(filepath.Join(t.TempDir(), "e.db")))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(duckSchema); err != nil {
		t.Fatal(err)
	}
	c, ctx := &sqliteScan{db: db, gate: newScanGate(2), workers: 2}, context.Background()
	if d := must(c.maxDay(ctx, 20260101))(t); d != 0 {
		t.Errorf("空库最新交易日 = %d", d)
	}
	if rows := must(c.breadth(ctx, 20260101, 20260101, []string{"510300"}))(t); len(rows) != 0 {
		t.Errorf("空库广度 = %v", rows)
	}
	if ends := must(factorTargets(ctx, db, 20250101, 20260101))(t); len(ends) != 0 {
		t.Errorf("空库月末 = %v", ends)
	}
}

func TestLastValuationDays(t *testing.T) {
	f, ctx := newScanFixture(t), context.Background()
	from := f.days[len(f.days)-60]
	if got, want := must(f.scan.lastBarDays(ctx, from))(t), must(f.s.lastBarDaysSQL(ctx, from))(t); len(want) == 0 || !maps.Equal(got, want) {
		t.Errorf("最后日线日：%d 只，应为 %d 只，或日期不同", len(got), len(want))
	}
	got, want := must(f.scan.lastValuationDays(ctx, f.codes))(t), must(f.s.lastValuationDaysSQL(ctx))(t)
	for _, code := range f.codes {
		if got[code] != want[code] {
			t.Errorf("%s 最后估值日 = %d，应为 %d", code, got[code], want[code])
		}
	}
	if len(got) < 20 {
		t.Errorf("只有 %d 只有估值，测试没有意义", len(got))
	}
}
