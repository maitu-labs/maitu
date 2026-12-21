package store

import (
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
)

func TestScreenerSnapshotInvalidatesAfterStockBarsWrite(t *testing.T) {
	s := openTemp(t)
	ctx := t.Context()
	rows := []ScreenerRow{{Code: "600000", Date: "2026-12-01", Close: 10}}
	if err := s.SaveStockBars(ctx, "fixture", map[string][]ds.StockBar{"600000": {{Date: "2026-12-01", Close: 10, Mult: 1}}}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveScreenerSnapshot(ctx, "2026-12-01", rows); err != nil {
		t.Fatal(err)
	}
	if _, _, ok, err := s.LoadScreenerSnapshot(ctx); err != nil || !ok {
		t.Fatalf("fresh snapshot not loaded: %v %v", ok, err)
	}
	if err := s.SaveStockBars(ctx, "fixture", map[string][]ds.StockBar{"600000": {{Date: "2026-12-02", Close: 11, Mult: 1}}}); err != nil {
		t.Fatal(err)
	}
	if _, _, ok, err := s.LoadScreenerSnapshot(ctx); err != nil || ok {
		t.Fatalf("stale snapshot loaded after new bars: %v %v", ok, err)
	}
}

func TestScreenerSnapshotInvalidatesAfterExtFundamentalAndDividendWrites(t *testing.T) {
	ctx := t.Context()
	for _, tc := range []struct {
		name  string
		write func(*Store) error
	}{
		{name: "ext", write: func(s *Store) error {
			return s.SaveStockExt(ctx, map[string][]ds.StockExt{"600000": {{Date: "2026-12-01", PETTM: new(10.0)}}})
		}},
		{name: "fundamental", write: func(s *Store) error {
			return s.SaveFundamentals(ctx, []ds.Fundamental{{Code: "600000", ReportDate: "2026-09-30", Published: "2026-10-30", ROE: new(10.0)}}, time.Now())
		}},
		{name: "dividend", write: func(s *Store) error {
			return s.SaveCashDividends(ctx, []ds.CashDividend{{Code: "600000", ExDate: "2026-07-01", ReportDate: "2025-12-31", CashPerShare: 0.2}})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := openTemp(t)
			rows := []ScreenerRow{{Code: "600000", Date: "2026-12-01", Close: 10}}
			if err := s.SaveScreenerSnapshot(ctx, "2026-12-01", rows); err != nil {
				t.Fatal(err)
			}
			if err := tc.write(s); err != nil {
				t.Fatal(err)
			}
			if _, _, ok, err := s.LoadScreenerSnapshot(ctx); err != nil || ok {
				t.Fatalf("snapshot remained fresh after %s write: %v %v", tc.name, ok, err)
			}
		})
	}
}

func TestScreenerSnapshotInvalidatesAfterAlgorithmChange(t *testing.T) {
	s := openTemp(t)
	ctx := t.Context()
	if err := s.SaveScreenerSnapshot(ctx, "2026-12-01", []ScreenerRow{{Code: "600000", Date: "2026-12-01", Close: 10}}); err != nil {
		t.Fatal(err)
	}
	// 升级前的版本存的是只有数据版本的旧格式：口径变了要重算，不能沿用旧快照。
	if err := s.SetSetting(ctx, "screener.snapshot_version", "0"); err != nil {
		t.Fatal(err)
	}
	if _, _, ok, err := s.LoadScreenerSnapshot(ctx); err != nil || ok {
		t.Fatalf("旧口径的快照不应再用：%v %v", ok, err)
	}
}
