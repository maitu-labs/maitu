package store

import (
	"path/filepath"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/store/storetest"
)

// stock_list.hist_from：记下本地日线从哪天起是取全的，全市场同步据此认出“只有近期一段”的证券（评审 R2-12）。
func TestStockHistFrom(t *testing.T) {
	ctx := t.Context()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "h.db"), Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.UpsertStockList(ctx, []ds.Stock{{Code: "600001", Kind: ds.KindStock}, {Code: "600002", Kind: ds.KindStock}, {Code: "600003", Kind: ds.KindStock}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	info := func(code string) StockInfo {
		t.Helper()
		list, err := st.StockList(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range list {
			if x.Code == code {
				return x
			}
		}
		t.Fatalf("%s 不在清单里", code)
		return StockInfo{}
	}
	save := func(code string, cover *BarCover, dates ...string) {
		t.Helper()
		var bars []ds.StockBar
		for _, d := range dates {
			bars = append(bars, ds.StockBar{Date: d, Close: 10, Mult: 1})
		}
		var c map[string]BarCover
		if cover != nil {
			c = map[string]BarCover{code: *cover}
		}
		if err := st.SaveStockBatchCovering(ctx, map[string]map[string][]ds.StockBar{"tdx": {code: bars}}, nil, c); err != nil {
			t.Fatal(err)
		}
	}
	if x := info("600001"); x.Shallow() || x.HistFrom != "" {
		t.Fatalf("还没有日线：%+v", x)
	}
	steps := []struct {
		name    string
		cover   BarCover
		dates   []string
		want    string
		shallow bool
	}{
		{"个股页先取了最近五年", BarCover{From: "2021-12-25"}, []string{"2021-12-27", "2026-12-24"}, "2021-12-25", true},
		{"之后的增量不改起点", BarCover{From: "2026-12-10"}, []string{"2026-12-24", "2026-12-25"}, "2021-12-25", true},
		{"接不上的更早一段不算", BarCover{From: "2001-01-01", To: "2003-12-31"}, []string{"2003-12-30"}, "2021-12-25", true},
		{"K 线向左翻一页，正好接上", BarCover{From: "2015-12-27", To: "2021-12-26"}, []string{"2015-12-28", "2021-12-24"}, "2015-12-27", true},
		{"全市场同步从头取", BarCover{From: "2005-01-01"}, []string{"2010-01-04", "2026-12-25"}, "2005-01-01", false},
		{"取全之后不会再变浅", BarCover{From: "2026-12-10"}, []string{"2026-12-25"}, "2005-01-01", false},
	}
	redoAfter := map[string]bool{"K 线向左翻一页，正好接上": true, "全市场同步从头取": true, "取全之后不会再变浅": true}
	for _, s := range steps {
		save("600001", &s.cover, s.dates...)
		// 起点前移（补上了更早的日线）时标记“估值从头重算”；首次写入、普通增量、接不上的一段都不标。
		if redo, err := st.ValuationRedoCodes(ctx); err != nil || redo["600001"] != redoAfter[s.name] {
			t.Fatalf("%s：估值重算标记 %v（%v），应为 %v", s.name, redo, err, redoAfter[s.name])
		}
		if x := info("600001"); x.HistFrom != s.want || x.Shallow() != s.shallow || x.LastDate != "2026-12-25" && x.LastDate != "2026-12-24" {
			t.Fatalf("%s：%+v，起点应为 %s、只有近期一段=%v", s.name, x, s.want, s.shallow)
		}
	}
	if err := st.ClearValuationRedo(ctx, []string{"600001"}); err != nil {
		t.Fatal(err)
	}
	if redo, _ := st.ValuationRedoCodes(ctx); len(redo) != 0 {
		t.Fatalf("清掉之后：%v", redo)
	}
	// 不知道取了哪一段的写入（导入、盘后包）：不记起点，按取全对待；之后的同步也不会把它标成只有近期一段。
	save("600002", nil, "2026-12-24")
	save("600002", &BarCover{From: "2026-12-10"}, "2026-12-25")
	if x := info("600002"); x.HistFrom != "" || x.Shallow() || x.LastDate != "2026-12-25" {
		t.Fatalf("没有范围的写入：%+v", x)
	}
	// 手动修复：把已经当成“取全了”的证券标回只有近期一段，下次全市场同步从头取；取全后恢复。
	if got, err := st.MarkHistoryShallow(ctx, []string{"600002", "600001", "999999"}); err != nil || !got["600002"] || !got["600001"] || got["999999"] || len(got) != 3 {
		t.Fatalf("应标上 600002、600001，999999 不在清单里标不上：%v %v", got, err)
	}
	if x := info("600002"); !x.Shallow() || x.LastDate != "2026-12-25" {
		t.Fatalf("标记之后：%+v", x)
	}
	save("600002", &BarCover{From: "2005-01-01"}, "2012-01-04", "2026-12-25")
	if x := info("600002"); x.Shallow() || x.HistFrom != "2005-01-01" {
		t.Fatalf("从头取全之后：%+v", x)
	}
	if got, err := st.MarkHistoryShallow(ctx, []string{"600003"}); err != nil || got["600003"] {
		t.Fatalf("还没有日线的不标：%v %v", got, err)
	}
	// 同一批里只给了别的代码的范围：这只不受影响。
	if err := st.SaveStockBatchCovering(ctx, map[string]map[string][]ds.StockBar{"tdx": {"600003": {{Date: "2026-12-25", Close: 1, Mult: 1}}}}, nil,
		map[string]BarCover{"600001": {From: "2026-12-20"}}); err != nil {
		t.Fatal(err)
	}
	if x := info("600003"); x.HistFrom != "" || x.LastDate != "2026-12-25" {
		t.Fatalf("同批没列出的代码：%+v", x)
	}
}

// 这一列出现之前建的库：升级后补上列，已有的证券按“取全了”对待，不会整库重拉。
func TestStockHistFromUpgrade(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mt.db")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertStockList(t.Context(), []ds.Stock{{Code: "600001", Kind: ds.KindStock}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveStockBars(t.Context(), "tdx", map[string][]ds.StockBar{"600001": {{Date: "2026-12-25", Close: 10, Mult: 1}}}); err != nil {
		t.Fatal(err)
	}
	st.Close()
	editMeta(t, path, `ALTER TABLE stock_list DROP COLUMN hist_from`)
	st, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	list, err := st.StockList(t.Context())
	if err != nil || len(list) != 1 || list[0].LastDate != "2026-12-25" || list[0].Shallow() {
		t.Fatalf("升级后：%+v %v", list, err)
	}
}
