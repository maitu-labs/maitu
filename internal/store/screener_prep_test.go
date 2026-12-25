package store

import (
	"path/filepath"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/store/storetest"
	"market-thermometer/internal/valuation"
)

func prepDays(n int) []string {
	var out []string
	for d := time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC); len(out) < n; d = d.AddDate(0, 0, 1) {
		if d.Weekday() != time.Saturday && d.Weekday() != time.Sunday {
			out = append(out, d.Format(time.DateOnly))
		}
	}
	return out
}

// 选股预备的临时表只给选股页“最新一天”的截面用：正式的日线表、证券清单的日期、正式快照一行都不受影响；
// 截面里每一行的算法和正式快照相同；近 5 年分位为空；删掉之后什么也不剩。
func TestScreenerPrepIsIsolatedFromFormalData(t *testing.T) {
	ctx := t.Context()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "p.db"), Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.UpsertStockList(ctx, []ds.Stock{{Code: "600001", Kind: ds.KindStock}, {Code: "600002", Kind: ds.KindStock}, {Code: "510300", Kind: ds.KindFund}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	days := prepDays(230)
	last := days[len(days)-1]
	bars := map[string][]ds.StockBar{}
	ext := map[string][]ds.StockExt{}
	for i, code := range []string{"600001", "600002"} {
		for j, d := range days {
			c := 10 + float64(i) + float64(j%17)*0.1
			mult := 1.0
			if j == 100 {
				mult = 2 // 窗口里有一次除权
			}
			bars[code] = append(bars[code], ds.StockBar{Date: d, Close: c, Mult: mult})
			ext[code] = append(ext[code], ds.StockExt{Date: d, Open: c, High: c, Low: c, Volume: 1000, Amount: 1e8 + float64(j)})
		}
	}
	if st.ScreenerPrepActive(ctx) {
		t.Fatal("还没做预备时不该有临时表")
	}
	if _, _, ok, err := st.BuildScreenerPrepSnapshot(ctx); ok || err != nil {
		t.Fatalf("没有临时表时：%v %v", ok, err)
	}
	if err := st.SaveScreenerPrepBars(ctx, bars, ext, time.Now()); err != nil {
		t.Fatal(err)
	}
	mv, pe := 5e10, 12.5
	if err := st.SaveScreenerPrepValuation(ctx, map[string]valuation.Row{"600001": {D: dateInt(last), TotalMV: &mv, FloatMV: &mv, PETTM: &pe, PB: &pe}}); err != nil {
		t.Fatal(err)
	}
	// 正式数据一行没动
	if stats, _ := st.StockStats(ctx); stats.WithBars != 0 || stats.Last != "" {
		t.Fatalf("预备不该动证券清单的日期：%+v", stats)
	}
	if b, _ := st.StockBars(ctx, "600001", ""); len(b) != 0 {
		t.Fatalf("预备不该写正式日线：%d 根", len(b))
	}
	if rows, _, err := st.BuildScreenerSnapshot(ctx); err != nil || len(rows) != 0 {
		t.Fatalf("正式快照应仍是空的：%d 行 %v", len(rows), err)
	}
	if _, _, err := st.BuildScreenerSnapshotAt(ctx, last); err != nil {
		t.Fatalf("历史截面照旧走正式数据：%v", err)
	}
	lastDays, err := st.ScreenerPrepLast(ctx)
	if err != nil || len(lastDays) != 2 || lastDays["600001"] != dateInt(last) {
		t.Fatalf("临时表里每只的最后一天：%v %v", lastDays, err)
	}
	// 预备截面
	prep, asOf, ok, err := st.BuildScreenerPrepSnapshot(ctx)
	if err != nil || !ok || asOf != last || len(prep) != 2 {
		t.Fatalf("预备截面：%d 行 asOf=%s ok=%v %v", len(prep), asOf, ok, err)
	}
	byCode := map[string]ScreenerRow{}
	for _, r := range prep {
		byCode[r.Code] = r
	}
	a, b := byCode["600001"], byCode["600002"]
	if a.TotalMV == nil || *a.TotalMV != 500 || a.PETTM == nil || *a.PETTM != 12.5 || a.Amount == nil || a.Ret20 == nil || a.AboveMA200 == nil {
		t.Fatalf("有当天估值的一只：%+v", a)
	}
	if b.TotalMV != nil || b.PETTM != nil || b.Ret20 == nil || b.Amount == nil {
		t.Fatalf("没算出估值的一只：涨跌、成交照常有，市值为空：%+v", b)
	}
	if a.PEPct5Y != nil || a.PBPct5Y != nil {
		t.Fatalf("预备截面不出近 5 年分位：%+v", a)
	}
	// 删掉临时表，再把同样的数据按正式的路径写进去：正式快照的同一只股票，近期指标逐项相同
	if err := st.DropScreenerPrep(ctx); err != nil || st.ScreenerPrepActive(ctx) {
		t.Fatalf("删除：%v", err)
	}
	if _, _, ok, _ := st.BuildScreenerPrepSnapshot(ctx); ok {
		t.Fatal("删掉之后不该还有预备截面")
	}
	if err := st.SaveScreenerPrepBars(ctx, map[string][]ds.StockBar{}, nil, time.Now()); err != nil || st.ScreenerPrepActive(ctx) {
		t.Fatalf("空写入不建表：%v", err)
	}
	if err := st.SaveStockBatch(ctx, map[string]map[string][]ds.StockBar{"tdx": bars}, ext); err != nil {
		t.Fatal(err)
	}
	formal, _, err := st.BuildScreenerSnapshot(ctx)
	if err != nil || len(formal) != 2 {
		t.Fatalf("正式快照：%d 行 %v", len(formal), err)
	}
	same := func(x, y *float64) bool { return (x == nil) == (y == nil) && (x == nil || *x == *y) }
	for _, f := range formal {
		p := byCode[f.Code]
		if f.Close != p.Close || f.Date != p.Date || !same(f.Ret1, p.Ret1) || !same(f.Ret20, p.Ret20) || !same(f.Ret60, p.Ret60) || !same(f.Vol20, p.Vol20) || !same(f.Amount, p.Amount) ||
			(f.AboveMA200 == nil) != (p.AboveMA200 == nil) || (f.AboveMA200 != nil && *f.AboveMA200 != *p.AboveMA200) {
			t.Fatalf("%s 预备截面和正式快照的近期指标不同：\n预备 %+v\n正式 %+v", f.Code, p, f)
		}
	}
}
