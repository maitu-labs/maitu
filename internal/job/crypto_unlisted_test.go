package job

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"market-thermometer/internal/config"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

// errKlines 是一个总失败的交易所：notListed 时按数据源的口径包上 ds.ErrSymbolNotListed（币安 -1121 / OKX 51001），
// 否则是普通 400（例如 -1120 周期非法），不能冷却。
type errKlines struct {
	name      string
	notListed bool
	calls     int
}

func (f *errKlines) Name() string { return f.name }
func (f *errKlines) Klines(context.Context, string, string, int64, int64) ([]ds.Kline, error) {
	f.calls++
	he := &ds.HTTPError{Status: 400}
	if f.notListed {
		return nil, fmt.Errorf("%s: %w: %w", f.name, ds.ErrSymbolNotListed, he)
	}
	return nil, fmt.Errorf("%s: %w", f.name, he)
}
func (f *errKlines) Price(context.Context, string) (float64, error) { return 0, nil }

func newUnlistedSyncer(t *testing.T, sources []ds.KlineSource, symbols []string, history map[string]int, now *time.Time) (*CryptoSyncer, *[]string) {
	t.Helper()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "t.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	c := NewCryptoSyncer(st, sources, symbols, history, time.Minute)
	c.now = func() time.Time { return *now }
	var procLog []string
	c.logf = func(f string, a ...any) { procLog = append(procLog, fmt.Sprintf(f, a...)) }
	return c, &procLog
}

// 没上架：冷却 6 小时，冷却期内不再请求，另一家照常同步；标记那一刻同步日志、进程日志各写一行（另一家成功也照写）；
// 过了冷却期再试一次。
func TestCryptoSyncSkipsUnlistedPair(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 22, 6, 0, 0, 0, time.UTC)
	bad, ok := &errKlines{name: "binance", notListed: true}, &fakeKlines{name: "okx"}
	c, procLog := newUnlistedSyncer(t, []ds.KlineSource{bad, ok}, []string{"OKBUSDT"}, map[string]int{"1d": 3, "1h": 1}, &now)
	if err := c.SyncOnce(ctx); err != nil {
		t.Fatalf("另一家成功时整轮不算失败：%v", err)
	}
	if bad.calls != 1 {
		t.Fatalf("标记是即时的，同一轮后面的周期不再请求：%d", bad.calls)
	}
	syncLog := strings.Join(c.lastLog, "\n")
	if strings.Count(syncLog, "币安 没有上架 OKBUSDT") != 1 || !strings.Contains(syncLog, "12-22 20:00 前不再请求（由 OKX 提供）") {
		t.Fatalf("同步日志应写一行没上架与到期时间：%q", c.lastLog)
	}
	if len(*procLog) != 1 || !strings.Contains((*procLog)[0], "币安 没有上架 OKBUSDT") {
		t.Fatalf("进程日志应写一行：%q", *procLog)
	}
	now = now.Add(15 * time.Minute)
	if err := c.SyncOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if bad.calls != 1 || len(ok.calls) != 4 {
		t.Fatalf("冷却期内不应再请求没上架的交易所：bad=%d okx=%d", bad.calls, len(ok.calls))
	}
	if strings.Contains(strings.Join(c.lastLog, "\n"), "没有上架") || len(*procLog) != 1 {
		t.Fatalf("同一次冷却只写一次：%q %q", c.lastLog, *procLog)
	}
	now = now.Add(cryptoUnlistedRetry)
	if err := c.SyncOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if bad.calls != 2 {
		t.Fatalf("冷却期过后应再试一次：%d", bad.calls)
	}
}

// 其它 400（不是“交易对不存在”）不冷却：每轮照常请求，照常报错。
func TestCryptoSyncOther400NotCooled(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 22, 6, 0, 0, 0, time.UTC)
	bad, ok := &errKlines{name: "binance"}, &fakeKlines{name: "okx"}
	c, procLog := newUnlistedSyncer(t, []ds.KlineSource{bad, ok}, []string{"BTCUSDT"}, map[string]int{"1d": 3, "1h": 1}, &now)
	for range 2 {
		if err := c.SyncOnce(ctx); err != nil {
			t.Fatal(err)
		}
		now = now.Add(15 * time.Minute)
	}
	if bad.calls != 4 || len(*procLog) != 0 || strings.Contains(strings.Join(c.lastLog, "\n"), "没有上架") {
		t.Fatalf("普通 400 不应冷却：calls=%d proc=%q log=%q", bad.calls, *procLog, c.lastLog)
	}
}

// 所有交易所都没上架：冷却期内照样报错，不能悄悄停更。
func TestCryptoSyncUnlistedEverywhereStillErrors(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 22, 6, 0, 0, 0, time.UTC)
	a, b := &errKlines{name: "binance", notListed: true}, &errKlines{name: "okx", notListed: true}
	c, _ := newUnlistedSyncer(t, []ds.KlineSource{a, b}, []string{"FOOUSDT"}, map[string]int{"1d": 3}, &now)
	if err := c.SyncOnce(ctx); err == nil {
		t.Fatal("首轮应报错")
	}
	if log := strings.Join(c.lastLog, "\n"); strings.Contains(log, "提供）") || strings.Count(log, "没有上架 FOOUSDT") != 2 {
		t.Fatalf("两家都没上架：各写一行、不写“由谁提供”：%q", c.lastLog)
	}
	now = now.Add(15 * time.Minute)
	err := c.SyncOnce(ctx)
	if err == nil || a.calls != 1 || b.calls != 1 {
		t.Fatalf("冷却期内不请求但仍报错：err=%v a=%d b=%d", err, a.calls, b.calls)
	}
	if log := strings.Join(c.lastLog, "\n"); !strings.Contains(log, "币安、OKX 都没有上架 FOOUSDT，12-22 20:00 再试") {
		t.Fatalf("日志应写明都没有上架与到期时间：%q", log)
	}
}

// 改关注列表（Reconfigure）或手动同步（ClearUnlisted）时清掉冷却，下一轮重新请求。
func TestCryptoUnlistedClearedOnReconfigureAndManualSync(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 22, 6, 0, 0, 0, time.UTC)
	bad, ok := &errKlines{name: "binance", notListed: true}, &fakeKlines{name: "okx"}
	sources := []ds.KlineSource{bad, ok}
	c, _ := newUnlistedSyncer(t, sources, []string{"OKBUSDT"}, map[string]int{"1d": 3}, &now)
	if err := c.SyncOnce(ctx); err != nil {
		t.Fatal(err)
	}
	c.ClearUnlisted()
	if err := c.SyncOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if bad.calls != 2 {
		t.Fatalf("手动同步清掉冷却后应再请求：%d", bad.calls)
	}
	c.Reconfigure(sources, []string{"OKBUSDT", "BTCUSDT"}, map[string]int{"1d": 3}, time.Minute)
	if err := c.SyncOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if bad.calls != 4 { // OKBUSDT 重新试 1 次 + 新加的 BTCUSDT 1 次
		t.Fatalf("改关注列表后应清掉冷却：%d", bad.calls)
	}
}

// 永续同样：K 线回“没上架”后这家这一对整组冷却（资金费率、持仓量等都不请求），每轮照样记一项失败。
func TestPerpSyncSkipsUnlistedPair(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 22, 6, 0, 0, 0, time.UTC)
	src := &fakePerpSource{name: "binance", klines: func(int64, int64) ([]ds.Kline, error) {
		return nil, fmt.Errorf("binance: %w: %w", ds.ErrSymbolNotListed, &ds.HTTPError{Status: 400})
	}}
	perp := config.CryptoPerp{Enabled: true, Venues: []string{"binance"}, Symbols: []string{"FOOUSDT"},
		History: map[string]int{"1h": 7, "1d": 30}, FundingDays: 7, OIPeriod: "1H", OIDays: 7}
	c, _ := newPerpSyncer(t, now, nil, perp, []ds.KlineSource{src})
	var procLog []string
	c.logf = func(f string, a ...any) { procLog = append(procLog, fmt.Sprintf(f, a...)) }
	if err := c.PerpSyncOnce(ctx); err == nil {
		t.Fatal("没上架应计入失败")
	}
	if len(src.kWindows) != 1 || len(src.fWindows) != 0 || len(src.oWindows) != 0 {
		t.Fatalf("同一轮后面的周期和资金费率、持仓量都不应请求：k=%d f=%d o=%d", len(src.kWindows), len(src.fWindows), len(src.oWindows))
	}
	if log := strings.Join(c.lastLog, "\n"); !strings.Contains(log, "永续 币安 没有上架 FOOUSDT") || len(procLog) != 1 {
		t.Fatalf("应留痕：%q %q", c.lastLog, procLog)
	}
	now = now.Add(15 * time.Minute)
	c.now = func() time.Time { return now }
	if err := c.PerpSyncOnce(ctx); err == nil {
		t.Fatal("冷却期内仍应计入失败")
	}
	if len(src.kWindows) != 1 || !strings.Contains(strings.Join(c.lastLog, "\n"), "没有上架这个永续交易对，12-22 20:00 再试") {
		t.Fatalf("冷却期内不请求、写明到期：k=%d log=%q", len(src.kWindows), c.lastLog)
	}
}
