package job

import (
	"context"
	"math"
	"path/filepath"
	"slices"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

func TestStyleCompassLocalPairsAndFallback(t *testing.T) {
	ctx := context.Background()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "market.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, ds.Shanghai)
	last, err := time.Parse(time.DateOnly, ds.LatestFinalDate(now))
	if err != nil {
		t.Fatal(err)
	}
	var large, small []ds.IndexDailyBar
	for i := range 61 {
		date := last.AddDate(0, 0, i-60).Format(time.DateOnly)
		large = append(large, ds.IndexDailyBar{Date: date, Close: 100 + float64(i)})
		small = append(small, ds.IndexDailyBar{Date: date, Close: 100})
	}
	large = append(large, ds.IndexDailyBar{Date: "2026-12-01", Close: 900})
	small = append(small, ds.IndexDailyBar{Date: "2026-12-01", Close: 100})
	if err := st.UpsertIndexBars(ctx, "000300", "test", large, now); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertIndexBars(ctx, "000852", "test", small, now); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveStockBars(ctx, "test", map[string][]ds.StockBar{
		"159915": {{Date: large[59].Date, Close: 10, Mult: 1}, {Date: large[60].Date, Close: 5, Mult: 2}},
		"510880": {{Date: large[59].Date, Close: 10, Mult: 1}, {Date: large[60].Date, Close: 10, Mult: 1}},
	}); err != nil {
		t.Fatal(err)
	}
	groups, err := LoadStyleCompass(ctx, st, nil, now)
	if err != nil || len(groups) != 2 {
		t.Fatalf("groups=%+v err=%v", groups, err)
	}
	size := groups[0]
	near := func(got, want float64) bool { return math.Abs(got-want) < 1e-10 }
	if size.ID != "size" || size.AsOf != large[60].Date || size.Samples != 61 || len(size.Series) != 61 || size.Leader != "大盘占优" ||
		!near(size.Percentile, 60.5/61) || size.Momentum20 == nil || !near(*size.Momentum20, 160.0/140-1) || size.Momentum60 == nil || !near(*size.Momentum60, 160.0/100-1) {
		t.Fatalf("size=%+v", size)
	}
	growth := groups[1]
	if growth.ID != "growth" || growth.Left.Code != "159915" || !slices.Equal(growth.ETFPool, []string{"159915", "510880"}) ||
		len(growth.Series) != 2 || growth.Series[1].Value != 1 || growth.Percentile != 0.5 || growth.Momentum20 != nil {
		t.Fatalf("growth=%+v", growth)
	}
}

func TestStyleCompassCombinesLegacyClosesAndFlagsDelayedPairs(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "market.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := t.Context()
	now := time.Date(2026, 12, 1, 18, 0, 0, 0, ds.Shanghai)
	dates := []string{"2026-11-25", "2026-11-26", "2026-11-27", "2026-11-30", "2026-12-01"}
	var points []ds.Point
	var small []ds.IndexDailyBar
	for _, date := range dates {
		points = append(points, ds.Point{Date: date, Value: 100})
		small = append(small, ds.IndexDailyBar{Date: date, Close: 10})
	}
	if _, err := st.UpsertPoints(ctx, ds.CNHS300Close, "fixture", points[:2], now); err != nil {
		t.Fatal(err)
	}
	for code, bars := range map[string][]ds.IndexDailyBar{"000852": small, "000688": small[:2]} {
		if err := st.UpsertIndexBars(ctx, code, "fixture", bars, now); err != nil {
			t.Fatal(err)
		}
	}
	groups, err := LoadStyleCompass(ctx, st, nil, now)
	if err != nil || len(groups) != 2 || groups[0].AsOf != dates[1] || !groups[0].Stale || groups[0].Behind != 3 || !groups[1].Stale || groups[1].AsOf != dates[1] || groups[1].Behind != 3 {
		t.Fatalf("groups=%+v err=%v", groups, err)
	}
}
