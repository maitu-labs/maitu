package job

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

func TestCryptoResonanceAggregatesClosedHourlyBars(t *testing.T) {
	ctx := context.Background()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "crypto.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	var hourly []ds.Kline
	for i := range 244 {
		price := 100 + float64(i*i)/100
		hourly = append(hourly, ds.Kline{T: start.Add(time.Duration(i) * time.Hour).UnixMilli(), Open: price - 1, High: price + 2, Low: price - 2, Close: price, Volume: 2, Quote: 3})
	}
	now := start.Add(242 * time.Hour)
	if err := st.SaveKlines(ctx, "BTCUSDT", "1h", "test", hourly); err != nil {
		t.Fatal(err)
	}
	result, err := LoadCryptoResonance(ctx, st, "BTCUSDT", now)
	if err != nil || len(result.Periods) != 4 || result.Up != 2 || result.Down != 0 || result.Ready != 2 {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	four := result.Periods[2]
	if four.AsOf != start.Add(240*time.Hour).UnixMilli() || four.Trend != "up" || four.MACD != "up" || four.RSI == nil || *four.RSI != 100 {
		t.Fatalf("four hours=%+v", four)
	}
	if result.Periods[0].Trend != "unavailable" || result.Periods[3].RSI != nil {
		t.Fatalf("missing intervals=%+v", result.Periods)
	}
	aggregated := cryptoFourHours(append(append([]ds.Kline{}, hourly[:1]...), hourly[2:8]...))
	if len(aggregated) != 1 || aggregated[0].T != hourly[4].T || aggregated[0].Open != hourly[4].Open || aggregated[0].Close != hourly[7].Close ||
		aggregated[0].Low != hourly[4].Low || aggregated[0].High != hourly[7].High || aggregated[0].Volume != 8 || aggregated[0].Quote != 12 {
		t.Fatalf("aggregation with gap=%+v", aggregated)
	}
}
