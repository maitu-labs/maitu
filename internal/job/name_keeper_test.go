package job

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

func openNamesStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "names.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

// fakeLister 是能一次列出全部名称的假个股数据源（模拟通达信证券清单）。
type fakeLister struct {
	names map[string]string
	err   error
	calls int
}

func (f *fakeLister) Name() string                                   { return "fake-list" }
func (f *fakeLister) ListStocks(context.Context) ([]ds.Stock, error) { return nil, ds.ErrNotSupported }
func (f *fakeLister) Bars(context.Context, string, string, string) ([]ds.StockBar, error) {
	return nil, ds.ErrNotSupported
}
func (f *fakeLister) ListNames(context.Context) (map[string]string, error) {
	f.calls++
	return f.names, f.err
}

func newNamesRunner(t *testing.T, st *store.Store, lister ds.StockSource, now time.Time) *Runner {
	t.Helper()
	r := NewRunner(st, nil, market.CN, time.Date(2005, 1, 1, 0, 0, 0, 0, time.UTC))
	r.now = func() time.Time { return now }
	var stocks []ds.StockSource
	if lister != nil {
		stocks = []ds.StockSource{lister}
	}
	r.ConfigureRuntime(nil, r.runtimeCfg.Load().start, stocks, stocks, 1, false, nil)
	return r
}

func TestRefreshNamesPrefersListerAndRespectsFreshness(t *testing.T) {
	st := openNamesStore(t)
	ctx := t.Context()
	now := time.Date(2026, 12, 10, 0, 45, 0, 0, time.UTC)
	lister := &fakeLister{names: map[string]string{"600519": "贵州茅台", "920000": "安徽凤凰"}}
	r := newNamesRunner(t, st, lister, now)
	// 之前东财分批拉取留下的游标：清单全量成功后作废
	if err := st.SetSetting(ctx, SettingNamesCursor, "1:3"); err != nil {
		t.Fatal(err)
	}
	if err := r.refreshNames(ctx, false); err != nil {
		t.Fatal(err)
	}
	if cur, _ := st.Setting(ctx, SettingNamesCursor); cur != "" {
		t.Fatalf("cursor = %q", cur)
	}
	got, _ := st.SecurityNames(ctx, []store.Security{{Kind: store.SecStock, Code: "920000"}})
	if got["stock:920000"] != "安徽凤凰" || lister.calls != 1 {
		t.Fatalf("names = %v calls = %d", got, lister.calls)
	}
	// 20 小时内再次非强制刷新：跳过
	r.now = func() time.Time { return now.Add(10 * time.Hour) }
	if err := r.refreshNames(ctx, false); err != nil || lister.calls != 1 {
		t.Fatalf("fresh names should skip: calls = %d err = %v", lister.calls, err)
	}
	// 强制刷新与过期后都会再拉
	if err := r.refreshNames(ctx, true); err != nil || lister.calls != 2 {
		t.Fatalf("force: calls = %d err = %v", lister.calls, err)
	}
	r.now = func() time.Time { return now.Add(30 * time.Hour) }
	if err := r.refreshNames(ctx, false); err != nil || lister.calls != 3 {
		t.Fatalf("stale: calls = %d err = %v", lister.calls, err)
	}
}

func TestRefreshNamesListerFailureWithoutFallback(t *testing.T) {
	st := openNamesStore(t)
	lister := &fakeLister{err: errors.New("tdx 连接超时")}
	r := newNamesRunner(t, st, lister, time.Now())
	if err := r.refreshNames(t.Context(), true); err == nil || err.Error() != "tdx 连接超时" {
		t.Fatalf("err = %v", err)
	}
	r = newNamesRunner(t, st, nil, time.Now())
	if err := r.refreshNames(t.Context(), true); err == nil {
		t.Fatal("no sources should error")
	}
}

func newTestKeeper(st *store.Store, fetch func(context.Context, []string) (map[string]string, error)) *NameKeeper {
	return &NameKeeper{
		store: st, now: time.Now, logf: func(string, ...any) {},
		refresh: func(context.Context, bool) error { return nil },
		fetch:   fetch, pending: map[string]bool{}, missed: map[string]time.Time{}, wake: make(chan struct{}, 1),
	}
}

func TestNameKeeperFillPending(t *testing.T) {
	st := openNamesStore(t)
	ctx := t.Context()
	if err := st.SaveNames(ctx, map[string]string{"600519": "贵州茅台"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var asked [][]string
	k := newTestKeeper(st, func(_ context.Context, codes []string) (map[string]string, error) {
		mu.Lock()
		asked = append(asked, slices.Sorted(slices.Values(codes)))
		mu.Unlock()
		out := map[string]string{}
		for _, c := range codes {
			if c == "920000" {
				out[c] = "安徽凤凰"
			}
		}
		return out, nil
	})
	var nilKeeper *NameKeeper
	nilKeeper.Request("600000") // nil 接收者不 panic
	k.Request("600519", "920000", "600000", "600000", "abc", "399001", "")
	if len(k.pending) != 3 {
		t.Fatalf("pending = %v", k.pending)
	}
	k.fillPending(ctx)
	// 已有名称的 600519 不请求；查不到的 600000 进负缓存
	if fmt.Sprint(asked) != "[[600000 920000]]" {
		t.Fatalf("asked = %v", asked)
	}
	got, _ := st.SecurityNames(ctx, []store.Security{{Kind: store.SecStock, Code: "920000"}})
	if got["stock:920000"] != "安徽凤凰" {
		t.Fatalf("names = %v", got)
	}
	k.Request("600000")
	if len(k.pending) != 0 {
		t.Fatalf("missed code should be skipped for a while: %v", k.pending)
	}
	k.now = func() time.Time { return time.Now().Add(nameFillMissTTL + time.Minute) }
	k.Request("600000")
	if !k.pending["600000"] {
		t.Fatal("missed code should be retried after TTL")
	}
}

func TestNameKeeperFillBatches(t *testing.T) {
	st := openNamesStore(t)
	calls := 0
	k := newTestKeeper(st, func(_ context.Context, codes []string) (map[string]string, error) {
		calls++
		if len(codes) > 60 {
			t.Errorf("batch too large: %d", len(codes))
		}
		return nil, errors.New("timeout")
	})
	var codes []string
	for i := range 130 {
		codes = append(codes, fmt.Sprintf("600%03d", i))
	}
	k.Request(codes...)
	k.fillPending(t.Context())
	if calls != 3 || len(k.missed) != 130 {
		t.Fatalf("calls = %d missed = %d", calls, len(k.missed))
	}
	// 请求失败只短暂避让：1 分钟内不重试，5 分钟后可以重试
	k.now = func() time.Time { return time.Now().Add(time.Minute) }
	k.Request("600000")
	if k.Pending() != 0 {
		t.Fatal("failed batch should back off briefly")
	}
	k.now = func() time.Time { return time.Now().Add(nameFillErrRetry + time.Minute) }
	k.Request("600000")
	if k.Pending() != 1 {
		t.Fatal("failed batch should be retried after nameFillErrRetry")
	}
}

func TestRefreshNamesScheduledIgnoresFreshness(t *testing.T) {
	st := openNamesStore(t)
	ctx := t.Context()
	sh := ds.Shanghai
	lister := &fakeLister{names: map[string]string{"600519": "贵州茅台"}}
	// 前一天收盘后同步刷新过名称
	r := newNamesRunner(t, st, lister, time.Date(2026, 12, 9, 17, 20, 0, 0, sh))
	if err := r.refreshNames(ctx, false); err != nil || lister.calls != 1 {
		t.Fatalf("calls = %d err = %v", lister.calls, err)
	}
	// 次日 08:45 盘前：常规同步口径会跳过，盘前刷新必须重新拉清单
	r.now = func() time.Time { return time.Date(2026, 12, 10, 8, 45, 0, 0, sh) }
	if err := r.refreshNames(ctx, false); err != nil || lister.calls != 1 {
		t.Fatalf("sync path should still skip: calls = %d err = %v", lister.calls, err)
	}
	if err := r.refreshNamesScheduled(ctx, false); err != nil || lister.calls != 2 {
		t.Fatalf("premarket refresh should re-list: calls = %d err = %v", lister.calls, err)
	}
}

func TestNameKeeperBootstrapRetries(t *testing.T) {
	st := openNamesStore(t)
	ctx := t.Context()
	var forced []bool
	k := newTestKeeper(st, func(context.Context, []string) (map[string]string, error) { return nil, nil })
	k.refresh = func(_ context.Context, force bool) error {
		forced = append(forced, force)
		return errors.New("tdx 不可达")
	}
	if d := k.refreshOnce(ctx, 0); d != nameBootstrapBackoff[0] {
		t.Fatalf("first retry = %v", d)
	}
	if d := k.refreshOnce(ctx, 9); d != nameBootstrapBackoff[len(nameBootstrapBackoff)-1] {
		t.Fatalf("capped retry = %v", d)
	}
	if fmt.Sprint(forced) != "[true false]" {
		t.Fatalf("forced = %v", forced)
	}
	names := map[string]string{}
	for i := range namesBootstrapMin {
		names[fmt.Sprintf("6%05d", i)] = fmt.Sprintf("名称%d", i)
	}
	k.refresh = func(ctx context.Context, force bool) error { return st.SaveNames(ctx, names, time.Now()) }
	if d := k.refreshOnce(ctx, 1); d != 0 {
		t.Fatalf("enough names should stop retrying: %v", d)
	}
}

func TestNextPremarket(t *testing.T) {
	sh := ds.Shanghai
	allOpen := func(string) bool { return true }
	cases := []struct {
		now, want time.Time
		trading   func(string) bool
	}{
		{time.Date(2026, 12, 10, 7, 0, 0, 0, sh), time.Date(2026, 12, 10, 8, 45, 0, 0, sh), allOpen},
		{time.Date(2026, 12, 10, 9, 0, 0, 0, sh), time.Date(2026, 12, 11, 8, 45, 0, 0, sh), allOpen},
		// 周五盘后 → 下周一（周末休市）
		{time.Date(2026, 12, 11, 16, 0, 0, 0, sh), time.Date(2026, 12, 14, 8, 45, 0, 0, sh), func(d string) bool {
			return d != "2026-12-12" && d != "2026-12-13"
		}},
	}
	for _, c := range cases {
		if got := nextPremarket(c.now, c.trading); !got.Equal(c.want) {
			t.Errorf("nextPremarket(%v) = %v, want %v", c.now, got, c.want)
		}
	}
}
