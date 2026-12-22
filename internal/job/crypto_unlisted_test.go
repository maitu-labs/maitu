package job

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/store"
)

// unlistedKlines 模拟没有上架某个交易对的交易所：K 线接口回 HTTP 400（币安 -1121 Invalid symbol）。
type unlistedKlines struct {
	name  string
	calls int
}

func (f *unlistedKlines) Name() string { return f.name }
func (f *unlistedKlines) Klines(context.Context, string, string, int64, int64) ([]ds.Kline, error) {
	f.calls++
	return nil, fmt.Errorf("binance: %w", &ds.HTTPError{Status: 400})
}
func (f *unlistedKlines) Price(context.Context, string) (float64, error) { return 0, nil }

// 交易所回 400 后这一对冷却 6 小时：冷却期内不再请求，另一家照常同步；过了冷却期再试一次。
func TestCryptoSyncSkipsUnlistedPair(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	bad, ok := &unlistedKlines{name: "binance"}, &fakeKlines{name: "okx"}
	now := time.Date(2026, 12, 22, 6, 0, 0, 0, time.UTC)
	c := NewCryptoSyncer(st, []ds.KlineSource{bad, ok}, []string{"OKBUSDT"}, map[string]int{"1d": 3, "1h": 1}, time.Minute)
	c.now = func() time.Time { return now }
	c.logf = func(string, ...any) {}
	if err := c.SyncOnce(ctx); err != nil {
		t.Fatalf("另一家成功时整轮不算失败：%v", err)
	}
	if bad.calls != 2 {
		t.Fatalf("首轮每个周期请求一次：%d", bad.calls)
	}
	now = now.Add(15 * time.Minute)
	if err := c.SyncOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if bad.calls != 2 || len(ok.calls) != 4 {
		t.Fatalf("冷却期内不应再请求没上架的交易所：bad=%d okx=%d", bad.calls, len(ok.calls))
	}
	now = now.Add(cryptoUnlistedRetry)
	if err := c.SyncOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if bad.calls != 4 {
		t.Fatalf("冷却期过后应再试一次：%d", bad.calls)
	}
}

// 所有交易所都没上架：冷却期内照样报错，不能悄悄停更。
func TestCryptoSyncUnlistedEverywhereStillErrors(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	a, b := &unlistedKlines{name: "binance"}, &unlistedKlines{name: "okx"}
	now := time.Date(2026, 12, 22, 6, 0, 0, 0, time.UTC)
	c := NewCryptoSyncer(st, []ds.KlineSource{a, b}, []string{"FOOUSDT"}, map[string]int{"1d": 3}, time.Minute)
	c.now = func() time.Time { return now }
	c.logf = func(string, ...any) {}
	if err := c.SyncOnce(ctx); err == nil {
		t.Fatal("首轮应报错")
	}
	now = now.Add(15 * time.Minute)
	err = c.SyncOnce(ctx)
	if err == nil || a.calls != 1 || b.calls != 1 {
		t.Fatalf("冷却期内不请求但仍报错：err=%v a=%d b=%d", err, a.calls, b.calls)
	}
	if log := strings.Join(c.lastLog, "\n"); !strings.Contains(log, "都没有上架 FOOUSDT") {
		t.Fatalf("日志应写明都没有上架：%q", log)
	}
}
