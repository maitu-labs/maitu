package job

import (
	"path/filepath"
	"testing"
	"time"

	"market-thermometer/internal/backtest"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

// 轮动的行情要带上基金名称：深市的创业板 ETF 只能按简称认出是 20%，漏了就会按 10% 判断涨跌停。
func TestRotationUniverseCarriesFundNames(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "rotation.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	ctx := t.Context()
	if err := st.SaveNames(ctx, map[string]string{"159915": "创业板ETF易方达"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	bars := []ds.StockBar{{Date: "2026-12-22", Close: 2.2, Mult: 1}, {Date: "2026-12-23", Close: 2.243, Mult: 1}}
	if err := st.SaveStockBars(ctx, "tdx", map[string][]ds.StockBar{"159915": bars}); err != nil {
		t.Fatal(err)
	}
	r := NewRunner(st, nil, market.CN, time.Now())
	r.now = func() time.Time { return time.Date(2026, 12, 24, 10, 0, 0, 0, ds.Shanghai) }
	got, err := r.rotationUniverse(ctx, backtest.RotationSpec{Universe: []string{"159915"}}, false)
	if err != nil || len(got["159915"]) != 2 {
		t.Fatalf("%+v %v", got, err)
	}
	for _, p := range got["159915"] {
		if p.Name != "创业板ETF易方达" {
			t.Fatalf("name missing: %+v", p)
		}
	}
}
