package web

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

// 后台预算：启动后第一轮直接算；数据没变不重算；数据变了等连续两轮不变才算，并换掉内存里的旧结果。
func TestAnalyticsWarmup(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "warmup.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Date(2026, 12, 2, 18, 0, 0, 0, ds.Shanghai)
	s, ctx := &Server{store: st, now: func() time.Time { return now }}, context.Background()
	if err := st.UpsertStockList(ctx, []ds.Stock{{Code: "600519", Kind: store.SecStock}}, now); err != nil {
		t.Fatal(err)
	}
	asOf := func() string {
		s.screenerCache.mu.Lock()
		defer s.screenerCache.mu.Unlock()
		return s.screenerCache.asOf
	}
	save := func(day string) {
		t.Helper()
		if err := st.SaveStockBars(ctx, "t", map[string][]ds.StockBar{"600519": {{Date: day, Close: 10, Mult: 1}}}); err != nil {
			t.Fatal(err)
		}
	}
	save("2026-12-01")
	var w analyticsWarmup
	w.tick(ctx, s)
	if asOf() != "2026-12-01" || w.done == "" {
		t.Fatalf("第一轮应直接算好：asOf=%q done=%q", asOf(), w.done)
	}
	first := w.done
	w.tick(ctx, s)
	if w.done != first {
		t.Error("数据没变不应重算")
	}
	save("2026-12-02")
	w.tick(ctx, s)
	if w.done != first {
		t.Error("刚写入时应再等一轮")
	}
	w.tick(ctx, s)
	if asOf() != "2026-12-02" || w.done == first {
		t.Errorf("写完后应重算：asOf=%q", asOf())
	}
	// 又补了历史数据。用户先打开了选股，下一轮预热不能把这次前台计算丢掉。
	save("2026-11-30")
	w.tick(ctx, s)
	if _, _, _, err := s.loadScreener(ctx, false); err != nil {
		t.Fatal(err)
	}
	built := s.screenerCache.builtAt
	w.tick(ctx, s)
	if !s.screenerCache.builtAt.Equal(built) {
		t.Error("预热重复计算了前台已更新的截面")
	}
	if s.warmupScan.Load() != nil {
		t.Error("算完后不应留着后台标记")
	}
	s.promoteWarmup() // 没有后台预算时调用也不出错
}
