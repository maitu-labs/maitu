package store

import (
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
)

func TestValuationWindowsMatchScreener(t *testing.T) {
	s, ctx := openTestStore(t), t.Context()
	const code = "000333"
	// 五年边界上的一天计入，前一天不计。两次等于当前值都算，少一条有效 PB 就不出分位。
	rows := []ds.StockExt{
		{Date: "2021-12-24", PETTM: new(20.0), PB: new(2.0)},
		{Date: "2021-12-25", PETTM: new(10.0), PB: new(0.0)},
		{Date: "2022-01-04", PETTM: new(-1.0)},
	}
	for i := range 58 {
		d := time.Date(2026, 1, i+1, 0, 0, 0, 0, time.UTC)
		rows = append(rows, ds.StockExt{Date: d.Format(time.DateOnly), PETTM: new(11.0), PB: new(2.0)})
	}
	rows = append(rows, ds.StockExt{Date: "2026-12-25", PETTM: new(10.0), PB: new(2.0)},
		ds.StockExt{Date: "2026-12-28", Amount: 100}, ds.StockExt{Date: "2026-12-29", PETTM: new(50.0)})
	if err := s.SaveStockExt(ctx, map[string][]ds.StockExt{code: rows}); err != nil {
		t.Fatal(err)
	}
	stored, err := s.StockExt(ctx, code)
	if err != nil {
		t.Fatal(err)
	}
	win := ValuationWindows(stored, "2026-12-28")
	five := win["5y"]
	if five.PE == nil || five.PE.From != "2021-12-25" || five.To != "2026-12-25" || five.PE.Pct != 3.3 || five.PB != nil {
		t.Fatalf("five years: %+v, PE %+v", five, five.PE)
	}
	if win["all"].PB == nil || win["all"].PB.Pct != 100 || win["3y"].PE != nil {
		t.Fatalf("other windows: %+v", win)
	}
	exts, err := s.screenerExts(ctx, []string{code}, 20261228, true)
	if err != nil {
		t.Fatal(err)
	}
	var row ScreenerRow
	exts[code].fill(&row, []screenerBar{{d: 20261228}}, 20261228)
	if row.PEPct5Y == nil || *row.PEPct5Y != five.PE.Pct || row.PBPct5Y != nil {
		t.Fatalf("screener: %+v, watch: %+v", row, five)
	}
}

func TestValuationWindowsDoNotReviveOldPE(t *testing.T) {
	var rows []ds.StockExt
	for i := range 60 {
		d := time.Date(2026, 1, i+1, 0, 0, 0, 0, time.UTC)
		rows = append(rows, ds.StockExt{Date: d.Format(time.DateOnly), PETTM: new(12.0), PB: new(1.0)})
	}
	for _, pe := range []*float64{nil, new(-1.0), new(0.0)} {
		last := ds.StockExt{Date: "2026-12-25", PETTM: pe, PB: new(1.0)}
		got := ValuationWindows(append(rows, last), last.Date)["5y"]
		if got.PE != nil || got.PB == nil || got.PB.Pct != 100 {
			t.Fatalf("invalid current PE: %+v", got)
		}
	}
	if len(ValuationWindows(rows, "2029-12-25")) != 0 {
		t.Fatal("stale valuation shown")
	}
}

func TestValuationWindowsInvalidateOldSnapshot(t *testing.T) {
	s, ctx := openTestStore(t), t.Context()
	rows := []ScreenerRow{{Code: "000333", PEPct5Y: new(88.0)}}
	if err := s.saveScreenerSnapshot(ctx, "2026-12-25", rows, "0+a4"); err != nil {
		t.Fatal(err)
	}
	if _, _, ok, err := s.LoadScreenerSnapshot(ctx); err != nil || ok {
		t.Fatalf("previous snapshot reused: ok=%v err=%v", ok, err)
	}
}
