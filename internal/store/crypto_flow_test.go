package store

import (
	"context"
	"path/filepath"
	"testing"
)

// v8-G5：crypto_flow 随 duckSchema 幂等建表（两种引擎都跑：CI 在 CGO_ENABLED=0 与 =1 下各跑一次），重复 Open 数据保留。
func TestCryptoFlowTableIdempotent(t *testing.T) {
	ctx := context.Background()
	metaPath := filepath.Join(t.TempDir(), "mt.db")
	st, err := Open(metaPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveCryptoFlow(ctx, "okx", "BTCUSDT", CryptoFlowTopPosition, "1H", []CryptoFlowPoint{{T: 1000, Ratio: 0.88}}); err != nil {
		t.Fatal(err)
	}
	st.Close()
	st, err = Open(metaPath)
	if err != nil {
		t.Fatalf("第二次 Open 应幂等：%v", err)
	}
	defer st.Close()
	pts, err := st.CryptoFlows(ctx, "okx", "BTCUSDT", CryptoFlowTopPosition, "1H", 0, 0)
	if err != nil || len(pts) != 1 || pts[0].Ratio != 0.88 || pts[0].LongSide != nil || pts[0].ShortSide != nil {
		t.Fatalf("pts=%+v err=%v", pts, err)
	}
}

// 覆盖更新、按 kind/venue/period 隔离、[from,to) 窗口升序、分量可空、最新时间；perp-reset 一起清。
func TestCryptoFlowStorage(t *testing.T) {
	ctx := context.Background()
	st := openPerpStore(t)
	buy, sell := 6248.842, 6278.919
	if err := st.SaveCryptoFlow(ctx, "binance", "BTCUSDT", CryptoFlowTaker, "1H", []CryptoFlowPoint{
		{T: 3000, Ratio: 1.1, LongSide: &buy, ShortSide: &sell},
		{T: 1000, Ratio: 0.9},
		{T: 2000, Ratio: 1.0},
		{T: 1000, Ratio: buy / sell, LongSide: &buy, ShortSide: &sell}, // 同一时间后写覆盖
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveCryptoFlow(ctx, "binance", "BTCUSDT", CryptoFlowTopPosition, "1H", []CryptoFlowPoint{{T: 1000, Ratio: 1.99}}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveCryptoFlow(ctx, "okx", "BTCUSDT", CryptoFlowTaker, "1H", []CryptoFlowPoint{{T: 5000, Ratio: 1.2}}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveCryptoFlow(ctx, "binance", "BTCUSDT", CryptoFlowTaker, "1D", []CryptoFlowPoint{{T: 9000, Ratio: 1.3}}); err != nil {
		t.Fatal(err)
	}
	pts, err := st.CryptoFlows(ctx, "binance", "BTCUSDT", CryptoFlowTaker, "1H", 0, 0)
	if err != nil || len(pts) != 3 || pts[0].T != 1000 || pts[2].T != 3000 {
		t.Fatalf("pts=%+v err=%v", pts, err)
	}
	if pts[0].Ratio != buy/sell || pts[0].LongSide == nil || *pts[0].LongSide != buy || pts[0].ShortSide == nil || *pts[0].ShortSide != sell {
		t.Fatalf("覆盖更新 pts[0]=%+v", pts[0])
	}
	if pts[1].LongSide != nil || pts[1].ShortSide != nil {
		t.Fatalf("分量缺失应为 nil：%+v", pts[1])
	}
	win, err := st.CryptoFlows(ctx, "binance", "BTCUSDT", CryptoFlowTaker, "1H", 2000, 3000)
	if err != nil || len(win) != 1 || win[0].T != 2000 {
		t.Fatalf("[from,to) 窗口 win=%+v err=%v", win, err)
	}
	if last, err := st.LastCryptoFlowT(ctx, "binance", "BTCUSDT", CryptoFlowTaker, "1H"); err != nil || last != 3000 {
		t.Fatalf("last=%d err=%v", last, err)
	}
	if last, err := st.LastCryptoFlowT(ctx, "binance", "ETHUSDT", CryptoFlowTaker, "1H"); err != nil || last != 0 {
		t.Fatalf("无数据 last=%d err=%v", last, err)
	}
	if err := st.SaveCryptoFlow(ctx, "binance", "BTCUSDT", "bogus", "1H", []CryptoFlowPoint{{T: 1, Ratio: 1}}); err == nil {
		t.Fatal("未知种类应报错")
	}
	c, err := st.PerpCounts(ctx)
	if err != nil || c.Flow != 6 {
		t.Fatalf("PerpCounts=%+v err=%v", c, err)
	}
	got, err := st.ResetPerp(ctx)
	if err != nil || got.Flow != 6 {
		t.Fatalf("ResetPerp=%+v err=%v", got, err)
	}
	if left, _ := st.CryptoFlows(ctx, "binance", "BTCUSDT", CryptoFlowTaker, "1H", 0, 0); len(left) != 0 {
		t.Fatalf("perp-reset 后应清空：%+v", left)
	}
}
