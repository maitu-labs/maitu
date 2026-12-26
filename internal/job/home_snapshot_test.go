package job

import (
	"path/filepath"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/datasource/tdx"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

func TestHomeMarketRanksUseTradedStocks(t *testing.T) {
	stocks := map[string]HomeStock{
		"600010": {Price: 20, PreClose: 10}, // 无成交
		"600011": {Price: 8, PreClose: 10, Amount: 1},
		"600012": {Price: 9, PreClose: 10, Amount: 1},
		"600013": {Price: 10, PreClose: 10, Amount: 1},
	}
	for i := range 10 {
		stocks[itoa6(600000+i)] = HomeStock{Price: 11, PreClose: 10, Amount: 1}
	}
	ranks := homeRanks(stocks, nil)
	if len(ranks.Rise) != 8 || ranks.Rise[0].Code != "600000" || ranks.Rise[7].Code != "600007" {
		t.Fatalf("同涨幅只留代码在前的八只：%v", ranks.Rise)
	}
	if len(ranks.Fall) != 2 || ranks.Fall[0].Code != "600011" || ranks.Fall[1].Code != "600012" {
		t.Fatalf("跌幅榜：%v", ranks.Fall)
	}
}

func TestHomeMarketRestartDisplayOnly(t *testing.T) {
	ctx := t.Context()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "home.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Date(2026, 12, 25, 10, 5, 0, 0, ds.Shanghai)
	if err := st.SaveNames(ctx, map[string]string{"600000": "浦发银行", "600001": "测试"}, now); err != nil {
		t.Fatal(err)
	}
	page := fullPage(tdx.MarketSH, 0)[:2]
	page[1].Price = 9
	client := &fakeScanClient{pages: [][]tdx.ListQuote{page}, boards: []tdx.BoardQuote{{Code: "881001", Price: 99}}}
	restart := func() *HomeMarket {
		h := NewHomeMarket(st)
		h.now = func() time.Time { return now }
		h.SetNewClient(func() tdx.MarketScanClient { return client })
		return h
	}
	h := restart()
	h.ScanNow(ctx)
	first := h.Status().Snapshot
	now = now.Add(time.Minute)
	h = restart()
	pushed := 0
	h.OnSnapshot(func(*HomeMarketSnapshot) { pushed++ })
	checkDisplayOnly := func() {
		t.Helper()
		display := h.DisplayStatus(ctx, now)
		s := display.Snapshot
		if !display.Restored || display.LatestClose || s == nil || s.Version() != first.Version() || s.Breadth != first.Breadth || len(s.Boards) != 1 || s.Stocks["600000"] != first.Stocks["600000"] {
			t.Fatalf("恢复快照：%+v", display)
		}
		if len(s.Ranks.Rise) != 1 || s.Ranks.Rise[0].Name != "浦发银行" || len(s.Ranks.Fall) != 1 || s.Ranks.Fall[0].Code != "600001" {
			t.Fatalf("涨跌榜：%+v", s.Ranks)
		}
		// 即使同一天重启，原有业务读取入口、扫描回调和分时都不应看到恢复值。
		if h.Status().Snapshot != nil || pushed != 0 || h.Minutes().Day() != "" || !h.due(ctx) {
			t.Fatal("旧快照被当作今天的新扫描")
		}
	}
	checkDisplayOnly()
	client = &fakeScanClient{failAt: 1}
	h.ScanNow(ctx)
	checkDisplayOnly()
	h = restart()
	client = &fakeScanClient{pages: [][]tdx.ListQuote{{{Market: tdx.MarketSH, Code: "600000", PreClose: 10}}}}
	h.ScanNow(ctx)
	if !h.Status().NoTrades {
		t.Fatal("零成交不应覆盖快照")
	}
	checkDisplayOnly()
	now = time.Date(2026, 12, 26, 11, 0, 0, 0, ds.Shanghai)
	if restart().DisplayStatus(ctx, now).LatestClose {
		t.Fatal("周五盘中的快照不能当收盘")
	}
	now = time.Date(2026, 12, 25, 15, 6, 0, 0, ds.Shanghai)
	h = restart()
	h.OnSnapshot(func(*HomeMarketSnapshot) { pushed++ })
	client = &fakeScanClient{pages: [][]tdx.ListQuote{page[:1]}}
	h.ScanNow(ctx)
	if fresh := h.DisplayStatus(ctx, now); fresh.Restored || fresh.Snapshot != h.Status().Snapshot || fresh.Snapshot.Breadth.Total != 1 || pushed != 1 {
		t.Fatal("新一轮未接替展示并推送")
	}
	now = now.AddDate(0, 0, 1)
	h = restart()
	if d := h.DisplayStatus(ctx, now); !d.Restored || !d.LatestClose || !h.due(ctx) {
		t.Fatal("周六应正常展示周五收盘，同时仍需补扫")
	}
	if h.DisplayStatus(ctx, now.AddDate(0, 0, 2)).LatestClose {
		t.Fatal("周一收盘后不能用周五收盘冒充")
	}
	if err := st.SetSetting(ctx, homeSnapshotKey, "broken"); err != nil {
		t.Fatal(err)
	}
	if restart().DisplayStatus(ctx, now).Snapshot != nil {
		t.Fatal("损坏缓存应忽略")
	}
}
