package job

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

// flakyList：清单可以单独失败、日线可以单独失败的数据源。
type flakyList struct {
	list     []ds.Stock
	listErr  error
	barsErr  error
	barCalls atomic.Int64
}

func (f *flakyList) Name() string { return "tdx" }
func (f *flakyList) ListStocks(context.Context) ([]ds.Stock, error) {
	return f.list, f.listErr
}
func (f *flakyList) Bars(context.Context, string, string, string) ([]ds.StockBar, error) {
	f.barCalls.Add(1)
	return nil, f.barsErr
}

// localService：没有启动的本机服务（同 stockdb：实现 ds.Pinger，请求时连接被拒）。
type localService struct{}

var errRefused = errors.New("dial tcp 127.0.0.1:7899: connect: connection refused")

func (localService) Name() string                                   { return "stockdb" }
func (localService) Ping(context.Context) error                     { return errRefused }
func (localService) ListStocks(context.Context) ([]ds.Stock, error) { return nil, errRefused }
func (localService) Bars(context.Context, string, string, string) ([]ds.StockBar, error) {
	return nil, errRefused
}

func stockCodes(n int) []ds.Stock {
	var out []ds.Stock
	for i := range n {
		out = append(out, ds.Stock{Code: fmt.Sprintf("600%03d", i), Kind: ds.KindStock})
	}
	return out
}

func TestSyncUsesRecentStockListWhenListFails(t *testing.T) {
	ctx := context.Background()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "t.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Date(2026, 12, 14, 18, 0, 0, 0, ds.Shanghai)
	src := &flakyList{list: stockCodes(3)}
	r := NewRunner(st, nil, market.CN, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	r.now = func() time.Time { return now }
	r.SetStocks([]ds.StockSource{src, localService{}}, 1)
	if err := r.syncStocks(ctx); err != nil {
		t.Fatal(err)
	}
	// 第二份清单少了 600002：之后沿用时不应再同步它
	now = time.Date(2026, 12, 21, 18, 0, 0, 0, ds.Shanghai)
	src.list = stockCodes(2)
	if err := r.syncStocks(ctx); err != nil {
		t.Fatal(err)
	}

	now = time.Date(2026, 12, 22, 17, 32, 0, 0, ds.Shanghai)
	src.listErr = errors.New("tdx 证券清单（市场 0）：EOF")
	src.barCalls.Store(0)
	if err := r.syncStocks(ctx); err != nil {
		t.Fatalf("应当沿用昨天的清单继续同步：%v", err)
	}
	if src.barCalls.Load() != 2 || !strings.Contains(r.stockListNote, "2026-12-21 的清单，新股可能缺失") {
		t.Fatalf("同步了 %d 只，说明 %q", src.barCalls.Load(), r.stockListNote)
	}

	if day, behind := (HealthCalendar{}).StockListReuse(ctx, st); day != "2026-12-21" || behind != 1 {
		t.Fatalf("沿用 %q，旧了 %d 个交易日", day, behind)
	}
	now = time.Date(2026, 12, 23, 17, 32, 0, 0, ds.Shanghai)
	if err := r.syncStocks(ctx); err != nil {
		t.Fatal(err)
	}
	if day, behind := (HealthCalendar{}).StockListReuse(ctx, st); day != "2026-12-21" || behind != 2 {
		t.Fatalf("沿用 %q，旧了 %d 个交易日", day, behind)
	}

	// 沿用不会刷新清单日期：过期后才失败，报错写明日期，不提没启动的 stockdb
	now = time.Date(2026, 12, 29, 17, 32, 0, 0, ds.Shanghai)
	src.barCalls.Store(0)
	err = r.syncStocks(ctx)
	if err == nil || src.barCalls.Load() != 0 {
		t.Fatalf("清单过旧应当失败：err=%v，请求 %d 次", err, src.barCalls.Load())
	}
	if msg := err.Error(); !strings.Contains(msg, "2026-12-21") || !strings.Contains(msg, "EOF") || strings.Contains(msg, "stockdb") {
		t.Fatalf("报错：%v", err)
	}

	// 清单恢复后说明清掉
	src.listErr = nil
	if err := r.syncStocks(ctx); err != nil || r.stockListNote != "" {
		t.Fatalf("err=%v note=%q", err, r.stockListNote)
	}
	if day, _ := (HealthCalendar{}).StockListReuse(ctx, st); day != "" {
		t.Fatalf("清单恢复后不应再提示沿用：%q", day)
	}
}

func TestMarkStockListReused(t *testing.T) {
	d := HealthDomain{Status: HealthOK, Detail: "5400 只证券都有名称"}
	MarkStockListReused(&d, "2026-12-21", 1)
	if d.Status != HealthOK || d.Fix != nil {
		t.Fatalf("沿用 1 天以内不报：%+v", d)
	}
	MarkStockListReused(&d, "2026-12-21", 2)
	if d.Status != HealthPartial || !strings.Contains(d.Detail, "2026-12-21") || !strings.Contains(d.Detail, "新股可能缺失") || d.Fix == nil || d.Fix.Action != "sync.stocks" {
		t.Fatalf("沿用超过 1 天要报：%+v", d)
	}
	bad := HealthDomain{Status: HealthMissing, Detail: "还没有证券名称", Fix: &HealthFix{Action: "sync.names"}}
	MarkStockListReused(&bad, "2026-12-21", 3)
	if bad.Status != HealthMissing || bad.Fix.Action != "sync.names" || !strings.Contains(bad.Detail, "2026-12-21") {
		t.Fatalf("更严重的问题保留，只补一句：%+v", bad)
	}
}

// 清单正常、日线源中途坏掉：有历史的股票连续失败到上限就停；还没有日线的和基金失败不计数。
func TestSyncStopsAfterConsecutiveStockFailures(t *testing.T) {
	src := &flakyList{barsErr: errors.New("EOF")}
	run := func(tasks []stockBarTask, ignore map[string]bool) (int64, error) {
		st, err := storetest.Open(t, filepath.Join(t.TempDir(), "t.db"), store.Open)
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		r := NewRunner(st, nil, market.CN, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
		r.SetStocks([]ds.StockSource{src}, 2)
		src.barCalls.Store(0)
		changed := false
		err = r.syncStockTasksUntil(r.withRuntime(context.Background()), context.Background(), tasks, &changed, false, stockMaxFails, ignore, nil)
		return src.barCalls.Load(), err
	}
	var stocks, funds []stockBarTask
	ignore := map[string]bool{}
	for i := range 600 {
		stocks = append(stocks, stockBarTask{fmt.Sprintf("600%03d", i), ds.KindStock, "2026-12-01"})
		funds = append(funds, stockBarTask{fmt.Sprintf("510%03d", i), ds.KindFund, "2026-12-01"})
		ignore[stocks[i].code] = true
	}
	if n, err := run(stocks, nil); err == nil || !strings.Contains(err.Error(), "连续 200 只") || n > stockMaxFails+10 {
		t.Fatalf("应当停在 200 只左右：请求 %d 次，err=%v", n, err)
	}
	if n, _ := run(stocks, ignore); n != 600 {
		t.Fatalf("还没有日线的失败不应中断：请求 %d 次", n)
	}
	if n, err := run(funds, nil); n != 600 || err != nil {
		t.Fatalf("基金失败不应中断：请求 %d 次，err=%v", n, err)
	}
}

// 清单和日线都取不到时提前停下，不把全市场逐只试一遍。
func TestSyncWithCachedListStopsWhenBarsAreDown(t *testing.T) {
	ctx := context.Background()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "t.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	src := &flakyList{list: stockCodes(500)}
	r := NewRunner(st, nil, market.CN, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	r.now = func() time.Time { return time.Date(2026, 12, 22, 17, 32, 0, 0, ds.Shanghai) }
	r.SetStocks([]ds.StockSource{src}, 2)
	if err := r.syncStocks(ctx); err != nil {
		t.Fatal(err)
	}
	src.listErr, src.barsErr = errors.New("EOF"), errors.New("EOF")
	src.barCalls.Store(0)
	if err := r.syncStocks(ctx); err == nil || src.barCalls.Load() > cachedListMaxFails+10 {
		t.Fatalf("err=%v，请求 %d 次", err, src.barCalls.Load())
	}
}

func TestJoinSourceErrorsHidesStoppedLocalService(t *testing.T) {
	local := sourceError{localService{}, errRefused}
	remote := sourceError{&flakyList{}, errors.New("EOF")}
	if got := joinSourceErrors([]error{remote, local}).Error(); got != "tdx: EOF" {
		t.Fatalf("got %q", got)
	}
	if got := joinSourceErrors([]error{local}); got == nil || !strings.Contains(got.Error(), "refused") {
		t.Fatalf("唯一来源出错时要照常报：%v", got)
	}
	if joinSourceErrors(nil) != nil {
		t.Fatal("没有错误时应为 nil")
	}
}
