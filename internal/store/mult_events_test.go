package store

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
)

// 取除权日在 DuckDB 版按证券分批：跨过多批时不漏不重，前收仍是同一只证券的上一根，结果和一次算完全相同。
func TestMultEventsBatchesMatchSingleQuery(t *testing.T) {
	s := openTemp(t)
	ctx := context.Background()
	bars := map[string][]ds.StockBar{}
	for i := range multEventsBatch*2 + 7 {
		code := fmt.Sprintf("%06d", 600000+i*3)
		for d := range 5 {
			b := ds.StockBar{Date: time.Date(2026, 1, 5+d, 0, 0, 0, 0, time.UTC).Format(time.DateOnly), Close: float64(10 + i%50 + d), Mult: 1}
			if d == i%5 {
				b.Mult = 1.05
			}
			bars[code] = append(bars[code], b)
		}
	}
	if err := s.SaveStockBars(ctx, "t", bars); err != nil {
		t.Fatal(err)
	}
	var got []string
	if err := s.multEventsSQL(ctx, 20260105, 20260108, func(code string, d int, mult, prev float64) {
		got = append(got, fmt.Sprintf("%s %d %.2f %.0f", code, d, mult, prev))
	}); err != nil {
		t.Fatal(err)
	}
	slices.Sort(got)
	var want []string
	for code, list := range bars {
		for i, b := range list[:4] {
			if b.Mult == 1 {
				continue
			}
			prev := 0.0
			if i > 0 {
				prev = list[i-1].Close
			}
			want = append(want, fmt.Sprintf("%s %d %.2f %.0f", code, dateInt(b.Date), b.Mult, prev))
		}
	}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("得到 %d 条，应为 %d 条", len(got), len(want))
	}
}
