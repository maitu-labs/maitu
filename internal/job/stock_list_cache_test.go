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
	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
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
	if src.barCalls.Load() != 2 || !strings.Contains(r.stockListNote, "2026-12-21") {
		t.Fatalf("同步了 %d 只，说明 %q", src.barCalls.Load(), r.stockListNote)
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
}

// 清单和日线都取不到时提前停下，不把全市场逐只试一遍。
func TestSyncWithCachedListStopsWhenBarsAreDown(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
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
