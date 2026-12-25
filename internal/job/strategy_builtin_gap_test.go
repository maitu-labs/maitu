package job

import (
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/market"
	"market-thermometer/internal/strategy/registry"
)

// 内置 RSI 模板首次超跌信号在 100，次日跳空至 90 才建仓。如果按 100 重放成本，
// 建仓当天就会误触发 8% 止损。之后收在 82 时才应发出卖出意图。
func TestBuiltinRSIDipEntryGap(t *testing.T) {
	ctx, st := t.Context(), openNamesStore(t)
	now := time.Date(2026, 12, 2, 18, 0, 0, 0, ds.Shanghai)
	runner := NewRunner(st, nil, market.CN, now)
	runner.now = func() time.Time { return now }
	b, ok := registry.LookupBuiltin("builtin:rsi-dip")
	if !ok || b.Custom.ExecLag != 1 {
		t.Fatal("内置 RSI 策略应按次日收盘成交")
	}
	var bars []ds.IndexDailyBar
	for day := time.Date(2026, 11, 9, 0, 0, 0, 0, ds.Shanghai); len(bars) < 15; day = day.AddDate(0, 0, 1) {
		if day.Weekday() != time.Saturday && day.Weekday() != time.Sunday {
			bars = append(bars, ds.IndexDailyBar{Date: day.Format(time.DateOnly), Close: 114 - float64(len(bars))})
		}
	}
	for _, tc := range []struct {
		date          string
		price, weight float64
	}{
		{"2026-11-30", 90, 1}, {"2026-12-01", 82, 0},
	} {
		bars = append(bars, ds.IndexDailyBar{Date: tc.date, Open: tc.price, High: tc.price, Low: tc.price, Close: tc.price})
		if err := st.UpsertIndexBars(ctx, b.Custom.Target.Code, "test", bars, now); err != nil {
			t.Fatal(err)
		}
		target, err := runner.customTarget(ctx, *b.Custom)
		if err != nil || target.Date != tc.date || target.Weight() != tc.weight {
			t.Errorf("%s 目标应为 %v，得到 %+v, err=%v", tc.date, tc.weight, target, err)
		}
	}
}
