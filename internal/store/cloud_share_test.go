package store

import (
	"path/filepath"
	"testing"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/store/storetest"
)

// v4 P6：近 N 个交易日成交额合计（云图一句话的“成交占比”基数）。两种分析库引擎都要能跑（CI 分别在 CGO=0 / 1 下测）。
func TestRecentAmountTotals(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "share.db"), Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := t.Context()
	row := func(date string, amount float64) ds.StockExt {
		return ds.StockExt{Date: date, Open: 10, High: 11, Low: 9, Volume: 1e6, Amount: amount}
	}
	ext := map[string][]ds.StockExt{
		"600000": {row("2026-12-07", 1e8), row("2026-12-08", 2e8), row("2026-12-09", 3e8), row("2026-12-10", 4e8), row("2026-12-11", 99e8)},
		"000001": {row("2026-12-08", 5e8), row("2026-12-10", 6e8)},
		"300001": {row("2026-12-07", 0)},
	}
	if err := st.SaveStockExt(ctx, ext); err != nil {
		t.Fatal(err)
	}
	totals, from, to, err := st.RecentAmountTotals(ctx, 20261211, 3)
	if err != nil {
		t.Fatal(err)
	}
	if from != 20261208 || to != 20261210 {
		t.Fatalf("窗口是 12-11 之前最近 3 个交易日：%d–%d", from, to)
	}
	if totals["600000"] != 9e8 || totals["000001"] != 11e8 {
		t.Fatalf("按代码合计、不含当天：%v", totals)
	}
	if _, ok := totals["300001"]; ok {
		t.Fatalf("窗口外 / 成交额为 0 的不出现：%v", totals)
	}
	empty, from, _, err := st.RecentAmountTotals(ctx, 20200101, 20)
	if err != nil || len(empty) != 0 || from != 0 {
		t.Fatalf("没有更早的数据：%v %d %v", empty, from, err)
	}
	none, _, _, err := st.RecentAmountTotals(ctx, 20261211, 0)
	if err != nil || len(none) != 0 {
		t.Fatalf("days=0：%v %v", none, err)
	}
}
