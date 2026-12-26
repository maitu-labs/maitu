package store

import (
	"path/filepath"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/store/storetest"
	"market-thermometer/internal/valuation"
)

func prepFixture(n int) (bars []ds.StockBar, ext []ds.StockExt) {
	for d, j := time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC), 0; len(bars) < n; d = d.AddDate(0, 0, 1) {
		if d.Weekday() == time.Saturday || d.Weekday() == time.Sunday {
			continue
		}
		c, mult := 10+float64(j%17)*0.1, 1.0
		if j == 100 {
			mult = 2 // 窗口里有一次除权
		}
		day := d.Format(time.DateOnly)
		bars = append(bars, ds.StockBar{Date: day, Close: c, Mult: mult})
		ext = append(ext, ds.StockExt{Date: day, Open: c, High: c, Low: c, Volume: 5e6, Amount: 1e8 + float64(j)})
		j++
	}
	return bars, ext
}

// 预备截面的一行由内存里的一页日线直接算出，不落日线；它和正式快照对同一只股票、同一天算出的近期指标
// （收盘、涨跌、波动、200 日均线、成交额、估值、换手率）逐项相同，近 5 年分位和股息率留空。
func TestPrepScreenerRowMatchesFormalSnapshot(t *testing.T) {
	ctx := t.Context()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "p.db"), Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	bars, ext := prepFixture(230)
	last := bars[len(bars)-1].Date
	row, volume, ok := PrepScreenerRow("600001", bars, ext, last)
	if !ok || row.Date != last || row.Kind != ds.KindStock || row.Ret20 == nil || row.AboveMA200 == nil || row.Amount == nil || volume != 5e6 {
		t.Fatalf("预备行：%+v volume=%v ok=%v", row, volume, ok)
	}
	mv, fmv, pe, pb := 5e10, 2e10, 12.345, 1.234
	ApplyPrepValuation(&row, valuation.Row{D: dateInt(last), TotalMV: &mv, FloatMV: &fmv, PETTM: &pe, PB: &pb}, volume)
	if row.PEPct5Y != nil || row.PBPct5Y != nil || row.DivYieldTTM != nil {
		t.Fatalf("分位和股息率应留空：%+v", row)
	}
	// 截止日早于最后一根：之后的日线不算进去；不是这一天的估值不填
	early, _, ok := PrepScreenerRow("600001", bars, ext, bars[len(bars)-3].Date)
	ApplyPrepValuation(&early, valuation.Row{D: dateInt(last), TotalMV: &mv}, volume)
	if !ok || early.Date != bars[len(bars)-3].Date || early.Close != bars[len(bars)-3].Close || early.TotalMV != nil {
		t.Fatalf("截止日早于最后一根：%+v", early)
	}
	// 截止日当天没有日线（停牌）：行还在，日期是它最后一根，没有当天成交额；停得太久的不要
	if r, v, ok := PrepScreenerRow("600001", bars, ext, "2026-12-01"); !ok || r.Date != last || r.Amount != nil || v != 0 {
		t.Fatalf("停牌：%+v %v %v", r, v, ok)
	}
	if _, _, ok := PrepScreenerRow("600001", bars, ext, "2027-06-01"); ok {
		t.Fatal("停了半年以上的不进截面")
	}
	if _, _, ok := PrepScreenerRow("600001", nil, nil, last); ok {
		t.Fatal("没有日线的不进截面")
	}
	// 同样的数据按正式路径写进去：正式快照里同一只股票逐项相同
	if err := st.UpsertStockList(ctx, []ds.Stock{{Code: "600001", Kind: ds.KindStock}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	ext[len(ext)-1].TotalMV, ext[len(ext)-1].FloatMV, ext[len(ext)-1].PETTM, ext[len(ext)-1].PB = &mv, &fmv, &pe, &pb
	if err := st.SaveStockBatch(ctx, map[string]map[string][]ds.StockBar{"tdx": {"600001": bars}}, map[string][]ds.StockExt{"600001": ext}); err != nil {
		t.Fatal(err)
	}
	formal, _, err := st.BuildScreenerSnapshot(ctx)
	if err != nil || len(formal) != 1 {
		t.Fatalf("正式快照：%d 行 %v", len(formal), err)
	}
	f := formal[0]
	same := func(x, y *float64) bool { return (x == nil) == (y == nil) && (x == nil || *x == *y) }
	if f.Close != row.Close || f.Date != row.Date || !same(f.Ret1, row.Ret1) || !same(f.Ret20, row.Ret20) || !same(f.Ret60, row.Ret60) || !same(f.Vol20, row.Vol20) ||
		!same(f.DistMA200, row.DistMA200) || *f.AboveMA200 != *row.AboveMA200 || !same(f.Amount, row.Amount) ||
		!same(f.PETTM, row.PETTM) || !same(f.PB, row.PB) || !same(f.TotalMV, row.TotalMV) || !same(f.Turnover, row.Turnover) || row.Turnover == nil {
		t.Fatalf("预备行和正式快照不同：\n预备 %+v\n正式 %+v", row, f)
	}
}

// 预备截面和正式快照存在同一张表里、互不干扰：正式快照的读、写、清空都看不到它；它整份发布、整份替换、整份删除。
func TestPrepScreenerPublishIsSeparateFromFormalSnapshot(t *testing.T) {
	ctx := t.Context()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "p.db"), Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if _, _, ok, err := st.LoadPrepScreener(ctx); ok || err != nil {
		t.Fatalf("没发布过：%v %v", ok, err)
	}
	div, pct := 3.3, 10.0
	prep := []ScreenerRow{{Code: "600001", Kind: ds.KindStock, Date: "2026-12-25", Close: 10, DivYieldTTM: &div, PEPct5Y: &pct}, {Code: "600002", Kind: ds.KindStock, Date: "2026-12-25", Close: 20}}
	if err := st.PublishPrepScreener(ctx, "2026-12-25", prep); err != nil {
		t.Fatal(err)
	}
	rows, day, ok, err := st.LoadPrepScreener(ctx)
	if err != nil || !ok || day != "2026-12-25" || len(rows) != 2 || rows[0].Code != "600001" || rows[0].DivYieldTTM != nil || rows[0].PEPct5Y != nil {
		t.Fatalf("发布后：%+v %s %v %v", rows, day, ok, err)
	}
	// 正式快照看不到它
	if _, _, ok, err := st.LoadScreenerSnapshot(ctx); ok || err != nil {
		t.Fatalf("正式快照不该读到预备截面：%v %v", ok, err)
	}
	// 正式快照写入、清空都不动它
	if err := st.SaveScreenerSnapshot(ctx, "2026-12-24", []ScreenerRow{{Code: "510300", Kind: ds.KindFund, Date: "2026-12-24", Close: 4}}); err != nil {
		t.Fatal(err)
	}
	if f, asOf, ok, _ := st.LoadScreenerSnapshot(ctx); !ok || asOf != "2026-12-24" || len(f) != 1 {
		t.Fatalf("正式快照：%+v %s %v", f, asOf, ok)
	}
	if err := st.ClearScreenerSnapshot(ctx); err != nil {
		t.Fatal(err)
	}
	if rows, _, ok, _ := st.LoadPrepScreener(ctx); !ok || len(rows) != 2 {
		t.Fatalf("清空正式快照不该删预备截面：%d %v", len(rows), ok)
	}
	// 再发布：整份替换；删除：只删它
	if err := st.PublishPrepScreener(ctx, "2026-12-28", prep[:1]); err != nil {
		t.Fatal(err)
	}
	if rows, day, _, _ := st.LoadPrepScreener(ctx); day != "2026-12-28" || len(rows) != 1 {
		t.Fatalf("整份替换：%d %s", len(rows), day)
	}
	_ = st.SaveScreenerSnapshot(ctx, "2026-12-24", []ScreenerRow{{Code: "510300", Kind: ds.KindFund, Date: "2026-12-24", Close: 4}})
	if err := st.ClearPrepScreener(ctx); err != nil {
		t.Fatal(err)
	}
	if _, _, ok, _ := st.LoadPrepScreener(ctx); ok {
		t.Fatal("删掉之后不该还有预备截面")
	}
	if _, _, ok, _ := st.LoadScreenerSnapshot(ctx); !ok {
		t.Fatal("删预备截面不该动正式快照")
	}
}
