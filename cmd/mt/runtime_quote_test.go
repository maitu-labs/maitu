package main

import (
	"path/filepath"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/quote"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

// v7 H1：行情引擎价格护栏的参考收盘取本地 stock_bar 最近一根（不复权收盘与日期）；没有日线时 close 为 0、不报错。
func TestLocalRefClose(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "mt.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	ctx := t.Context()
	d1 := time.Now().AddDate(0, 0, -3).Format(time.DateOnly)
	d2 := time.Now().AddDate(0, 0, -2).Format(time.DateOnly)
	if err := st.SaveStockBars(ctx, "test", map[string][]ds.StockBar{"510300": {{Date: d1, Close: 4.069, Mult: 1}, {Date: d2, Close: 4.078, Mult: 1}}}); err != nil {
		t.Fatal(err)
	}
	ref := localRefClose(st)
	c, d, err := ref(ctx, quote.Key{Kind: quote.KindFund, Code: "510300"})
	if err != nil || c != 4.078 || d != d2 {
		t.Fatalf("ref close = %v %q %v, want 4.078 %q", c, d, err, d2)
	}
	if c, _, err := ref(ctx, quote.Key{Kind: quote.KindFund, Code: "159919"}); err != nil || c != 0 {
		t.Fatalf("missing code = %v %v", c, err)
	}
	if localRefClose(nil) != nil {
		t.Fatal("nil store gives nil checker")
	}
}
