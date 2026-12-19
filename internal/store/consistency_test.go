package store

import (
	"context"
	"testing"

	ds "market-thermometer/internal/datasource"
)

func TestZeroVolumeCryptoBarsCountsOnlyClosedBarsInWindow(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	const h = int64(3600_000)
	base := int64(1_797_600_000_000)
	ks := []ds.Kline{
		{T: base, Open: 1, High: 1, Low: 1, Close: 1, Volume: 5},
		{T: base + h, Open: 1, High: 1, Low: 1, Close: 1, Volume: 0},
		{T: base + 2*h, Open: 1, High: 1, Low: 1, Close: 1, Volume: 0}, // 还没收盘的那根
	}
	if err := s.SaveKlinesMarket(ctx, "binance", "spot", "BTCUSDT", "1h", ks); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveKlinesMarket(ctx, "binance", "spot", "BTCUSDT", "1m", []ds.Kline{{T: base, Open: 1, High: 1, Low: 1, Close: 1}}); err != nil {
		t.Fatal(err)
	}
	got, err := s.ZeroVolumeCryptoBars(ctx, base, base+2*h, []string{"1h", "4h"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Symbol != "BTCUSDT" || got[0].Interval != "1h" || got[0].Count != 1 || got[0].Venue != "binance" || got[0].Market != "spot" {
		t.Fatalf("只算窗口内已收盘、周期在列表里的：%+v", got)
	}
}

func TestZeroVolumeStockDaysFlagsContradictoryRows(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	ext := map[string][]ds.StockExt{
		"000001": {{Date: "2026-12-17", Open: 10, High: 10, Low: 10, Volume: 0, Amount: 0}, {Date: "2026-12-18", Open: 10, High: 10.2, Low: 9.9, Volume: 1e6, Amount: 1e7}},
		"600519": {{Date: "2026-12-18", Open: 1500, High: 1510, Low: 1490, Volume: 0, Amount: 5e9}},
	}
	if err := s.SaveStockExt(ctx, ext); err != nil {
		t.Fatal(err)
	}
	day, n, codes, err := s.ZeroVolumeStockDays(ctx, 5)
	if err != nil {
		t.Fatal(err)
	}
	if day != "2026-12-18" || n != 1 || len(codes) != 1 || codes[0] != "600519" {
		t.Fatalf("只看最新一天、有成交额却没有量的：%s %d %v", day, n, codes)
	}
}
