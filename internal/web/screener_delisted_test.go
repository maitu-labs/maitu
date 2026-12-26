package web

import (
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
)

func TestScreenerDelistingInvalidatesLatestOnly(t *testing.T) {
	s, _, st := newTestServerWithStore(t)
	ctx := t.Context()
	const day = "2026-12-25"
	list := []ds.Stock{{Code: "600100", Kind: ds.KindStock}, {Code: "600101", Kind: ds.KindStock}}
	if err := st.UpsertStockList(ctx, list, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveStockBars(ctx, "fixture", map[string][]ds.StockBar{
		"600100": {{Date: day, Close: 10, Mult: 1}}, "600101": {{Date: day, Close: 15, Mult: 1}},
	}); err != nil {
		t.Fatal(err)
	}
	for _, delisted := range []bool{false, true, false} {
		list[0].Delisted = delisted
		if err := st.UpsertStockList(ctx, list, time.Now()); err != nil {
			t.Fatal(err)
		}
		want := 2
		if delisted {
			want = 1
		}
		if rows, _, _, err := s.loadScreener(ctx, false); err != nil || len(rows) != want {
			t.Errorf("退市=%t 最新内存快照应有 %d 只，得到 %d %v", delisted, want, len(rows), err)
		}
		if rows, _, err := st.BuildScreenerSnapshot(ctx); err != nil || len(rows) != want {
			t.Errorf("退市=%t 持久快照应有 %d 只，得到 %d %v", delisted, want, len(rows), err)
		}
		if rows, _, err := st.BuildScreenerSnapshotAt(ctx, day); err != nil || len(rows) != 2 {
			t.Errorf("历史截面仍应有两只，得到 %d %v", len(rows), err)
		}
	}
}
