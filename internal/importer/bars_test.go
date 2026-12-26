package importer

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

func TestParseAndImport(t *testing.T) {
	in := "\ufeffcode,date,close,mult\n510300,2026-11-24,4.01,\n510300,20261125,4.05,1\n159915,2026-11-25,2.3,1.02\n"
	bars, err := ParseBars(strings.NewReader(in))
	if err != nil || len(bars) != 2 || bars["510300"][1].Date != "2026-11-25" || bars["510300"][0].Mult != 1 {
		t.Fatalf("parse: %v %v", bars, err)
	}
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "t.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	res, err := ImportBars(ctx, st, bars, "import", time.Now())
	if err != nil || res.Codes != 2 || res.Rows != 3 {
		t.Fatalf("import: %+v %v", res, err)
	}
	list, _ := st.StockList(ctx)
	if len(list) != 2 || list[1].Code != "510300" || list[1].Kind != "fund" || list[1].LastDate != "2026-11-25" {
		t.Fatalf("list: %+v", list)
	}
}

// 页面让用户自己导入北交所日线，导入就得收这些代码，并记成股票；以前登记时类别写空的也要改过来。
func TestImportBeijingShares(t *testing.T) {
	bars, err := ParseBars(strings.NewReader("code,date,close\n920121,2026-11-24,10\n920121,2026-11-25,10.5\n430047,2026-11-25,8\n"))
	if err != nil || len(bars) != 2 {
		t.Fatalf("parse: %v %v", bars, err)
	}
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "t.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := t.Context()
	if err := st.UpsertStockList(ctx, []ds.Stock{{Code: "920121"}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if res, err := ImportBars(ctx, st, bars, "import", time.Now()); err != nil || res.Rows != 3 {
		t.Fatalf("import: %+v %v", res, err)
	}
	list, _ := st.StockList(ctx)
	for _, s := range list {
		if s.Kind != ds.KindStock || s.LastDate != "2026-11-25" {
			t.Fatalf("%+v", s)
		}
	}
	if got, err := st.StockBars(ctx, "920121", ""); err != nil || len(got) != 2 {
		t.Fatalf("bars: %v %v", got, err)
	}
}

func TestParseErrors(t *testing.T) {
	for in, want := range map[string]string{
		"code,close\n":                                                "date",
		"code,date,close\n123,2026-01-01,1\n":                         "不是沪深京",
		"code,date,close\n600000,2026/1/1,1\n":                        "日期",
		"code,date,close\n600000,2026-01-01,0\n":                      "收盘价",
		"code,date,close\n600000,2026-01-01,1\n600000,2026-01-01,2\n": "重复",
	} {
		if _, err := ParseBars(strings.NewReader(in)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: want %q, got %v", in, want, err)
		}
	}
}

func TestRejectUnsafeCSV(t *testing.T) {
	for _, row := range []string{"600ABC,20260101,1,1", "51ABCD,20260101,1,1", "600000,20260101,NaN,1", "600000,20260101,1,+Inf"} {
		if _, err := ParseBars(strings.NewReader("code,date,close,mult\n" + row)); err == nil {
			t.Error(row)
		}
	}
}
