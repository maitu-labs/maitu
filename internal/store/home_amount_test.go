package store

import (
	"path/filepath"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/store/storetest"
)

// v4 P8：首页市场带“较上一交易日全天”的兜底基数。两种分析库引擎都要能跑（CI 分别在 CGO=0 / 1 下测）。
func TestPrevDayStockAmount(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "amount.db"), Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := t.Context()
	if total, day, _, err := st.PrevDayStockAmount(ctx, 20261211); err != nil || total != 0 || day != 0 {
		t.Fatalf("空库：%v %d %v", total, day, err)
	}
	row := func(date string, amount float64) ds.StockExt {
		return ds.StockExt{Date: date, Open: 10, High: 11, Low: 9, Volume: 1e6, Amount: amount}
	}
	ext := map[string][]ds.StockExt{
		"600000": {row("2026-12-09", 1e8), row("2026-12-10", 2e8), row("2026-12-11", 99e8)},
		"688981": {row("2026-12-10", 3e8)},
		"000001": {row("2026-12-10", 4e8)},
		"300750": {row("2026-12-10", 5e8)},
		"920000": {row("2026-12-10", 7e8)}, // 北交所：不计
		"510300": {row("2026-12-10", 8e8)}, // ETF：不计
		"159915": {row("2026-12-10", 9e8)}, // ETF：不计
	}
	if err := st.SaveStockExt(ctx, ext); err != nil {
		t.Fatal(err)
	}
	total, day, stocks, err := st.PrevDayStockAmount(ctx, 20261211)
	if err != nil {
		t.Fatal(err)
	}
	if day != 20261210 || total != 14e8 {
		t.Fatalf("12-11 之前最近一个交易日是 12-10，只算沪深 A 股：%v %d", total, day)
	}
	if stocks != 4 {
		t.Fatalf("合计里有成交额的沪深 A 股只数：%d，应为 4", stocks)
	}
	if total, day, _, err = st.PrevDayStockAmount(ctx, 20261210); err != nil || day != 20261209 || total != 1e8 {
		t.Fatalf("12-10 之前：%v %d %v", total, day, err)
	}
}

// 在市沪深 A 股只数：不含北交所、基金、退市。它是上面“够不够代表全市场”的分母，查询出错时门槛会悄悄变低。
func TestListedMainStocks(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "listed.db"), Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := t.Context()
	if n, err := st.ListedMainStocks(ctx); err != nil || n != 0 {
		t.Fatalf("空清单：%d %v", n, err)
	}
	list := []ds.Stock{{Code: "600000", Kind: SecStock}, {Code: "688981", Kind: SecStock}, {Code: "000001", Kind: SecStock}, {Code: "300750", Kind: SecStock},
		{Code: "920000", Kind: SecStock}, {Code: "510300", Kind: SecFund}, {Code: "600001", Kind: SecStock, Delisted: true}}
	if err := st.UpsertStockList(ctx, list, time.Now()); err != nil {
		t.Fatal(err)
	}
	if n, err := st.ListedMainStocks(ctx); err != nil || n != 4 {
		t.Fatalf("在市沪深 A 股 = %d err=%v，应为 4", n, err)
	}
}
