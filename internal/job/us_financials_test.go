package job

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/plugin/ext"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

// finFakeSource 是只实现 financials.quarterly 的假插件：resp 按代码给结果或错误，calls 记下每次请求。
type finFakeSource struct {
	ds.MarketSource
	mu    sync.Mutex
	calls []string
	resp  map[string]func() ([]ds.MarketFinancial, error)
}

func (f *finFakeSource) Financials(_ context.Context, market, symbol string, limit int) ([]ds.MarketFinancial, error) {
	f.mu.Lock()
	f.calls = append(f.calls, fmt.Sprintf("%s|%s|%d", market, symbol, limit))
	r := f.resp[symbol]
	f.mu.Unlock()
	if r == nil {
		return nil, nil
	}
	return r()
}

func (f *finFakeSource) callCount() int { f.mu.Lock(); defer f.mu.Unlock(); return len(f.calls) }

func fv(v float64) *float64 { return &v }

func aaplRows() []ds.MarketFinancial {
	return []ds.MarketFinancial{
		{PeriodEnd: "2026-09-26", PeriodType: ds.PeriodQuarter, Revenue: fv(114477000000), Currency: "USD", Source: "eastmoney"},
		{PeriodEnd: "2026-09-26", PeriodType: ds.PeriodFY, Revenue: fv(478834000000), Currency: "USD", Source: "eastmoney"},
		{PeriodEnd: "2026-06-27", PeriodType: ds.PeriodQuarter, Revenue: fv(94036000000), Currency: "USD", Source: "eastmoney"},
	}
}

func newFinTest(t *testing.T, now *time.Time) (*USFinancials, *finFakeSource, *store.Store) {
	t.Helper()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "fin.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	src := &finFakeSource{resp: map[string]func() ([]ds.MarketFinancial, error){}}
	u := NewUSMarket(st, ds.Env{})
	u.now = func() time.Time { return *now }
	u.source = func() (ds.MarketSource, string, bool) { return src, "fake-us", true }
	f := NewUSFinancials(st, u)
	f.now = func() time.Time { return *now }
	f.logf = t.Logf
	ctx := t.Context()
	if _, err := st.UpsertIntlSecurities(ctx, []store.IntlSecurity{
		{Market: "US", Symbol: "AAPL", Exchange: "NASDAQ", NameCN: "苹果", Type: "stock", Currency: "USD", Lot: 1},
		{Market: "US", Symbol: "QQQ", Exchange: "NASDAQ", NameCN: "纳指100ETF-Invesco", Type: "etf", Currency: "USD", Lot: 1},
		{Market: "US", Symbol: "SPX", Exchange: "INDEX", NameCN: "标普500", Type: "index", Currency: "USD", Lot: 1},
		{Market: "US", Symbol: "BRK.B", Exchange: "NYSE", NameCN: "伯克希尔B", Type: "stock", Currency: "USD", Lot: 1},
	}, *now); err != nil {
		t.Fatal(err)
	}
	return f, src, st
}

func finState(t *testing.T, st *store.Store, sym string) store.IntlFetchState {
	t.Helper()
	s, ok, err := st.IntlFetchStateOf(t.Context(), "US", sym, store.IntlFinancialsDataset)
	if err != nil || !ok {
		t.Fatalf("%s 没有取数状态 ok=%v err=%v", sym, ok, err)
	}
	return s
}

// 每分钟最多取一只；指数、ETF 不取；取到的写库、7 天内不再取；空结果记 none；美股常规时段不取。
func TestUSFinancialsRunOnce(t *testing.T) {
	// 北京 2026-12-22 08:00 = 美东 12-21 19:00：不在常规时段
	now := time.Date(2026, 12, 22, 8, 0, 0, 0, ds.Shanghai)
	f, src, st := newFinTest(t, &now)
	ctx := t.Context()
	for i, c := range []string{"SPX", "QQQ", "BRK.B", "AAPL"} { // added_at 越晚越靠前：AAPL、BRK.B、QQQ、SPX
		if err := st.WatchStock(ctx, store.SecUS, c, now.Add(time.Duration(i)*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	src.resp["AAPL"] = func() ([]ds.MarketFinancial, error) { return aaplRows(), nil }
	// BRK.B：东财 F10 查不到，插件答空列表

	if got := f.RunOnce(ctx); got != "AAPL" {
		t.Fatalf("第一轮取 %q，应取 AAPL", got)
	}
	if src.calls[0] != "US|AAPL|12" {
		t.Fatalf("请求 = %v，应带 limit 12（单季与全年合计）", src.calls)
	}
	rows, _ := st.IntlFinancials(ctx, "US", "AAPL")
	if len(rows) != 3 || *rows[0].Revenue != 114477000000 || rows[1].PeriodType != "FY" {
		t.Fatalf("AAPL 行 = %+v", rows)
	}
	if s := finState(t, st, "AAPL"); s.Status != store.IntlFetchOK || s.LastOKAt == "" {
		t.Fatalf("AAPL 状态 = %+v", s)
	}
	if got := f.RunOnce(ctx); got != "BRK.B" {
		t.Fatalf("第二轮取 %q，应取 BRK.B", got)
	}
	if s := finState(t, st, "BRK.B"); s.Status != store.IntlFetchNone {
		t.Fatalf("BRK.B 状态 = %+v，应为 none", s)
	}
	if got := f.RunOnce(ctx); got != "" || src.callCount() != 2 {
		t.Fatalf("第三轮取 %q、共 %d 次请求：指数和 ETF 不应请求", got, src.callCount())
	}
	// 6 天后还不到期；7 天后重新取
	now = now.Add(6 * 24 * time.Hour)
	if got := f.RunOnce(ctx); got != "" {
		t.Fatalf("6 天后不应再取，取了 %q", got)
	}
	// 美东常规时段内不取：北京 12-30 00:00 = 美东 12-29 11:00
	now = time.Date(2026, 12, 30, 0, 0, 0, 0, ds.Shanghai)
	if got := f.RunOnce(ctx); got != "" {
		t.Fatalf("常规时段不应取，取了 %q", got)
	}
	now = time.Date(2026, 12, 30, 8, 0, 0, 0, ds.Shanghai)
	if got := f.RunOnce(ctx); got != "AAPL" {
		t.Fatalf("7 天后应重新取 AAPL，取了 %q", got)
	}
}

// -32003：记 pending，5 分钟后再问；连续 6 次仍没有记 failed（带原因）；之后按 6 小时重试；失败期间保留上一次的行。
func TestUSFinancialsPendingThenFailed(t *testing.T) {
	now := time.Date(2026, 12, 22, 8, 0, 0, 0, ds.Shanghai)
	f, src, st := newFinTest(t, &now)
	ctx := t.Context()
	_ = st.WatchStock(ctx, store.SecUS, "AAPL", now)
	if err := st.ReplaceIntlFinancials(ctx, "US", "AAPL", aaplRows(), now.Add(-30*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	src.resp["AAPL"] = func() ([]ds.MarketFinancial, error) {
		return nil, fmt.Errorf("上游较慢，已在后台继续取：%w", ext.ErrUpstreamDown)
	}
	if got := f.RunOnce(ctx); got != "AAPL" {
		t.Fatalf("取了 %q", got)
	}
	if s := finState(t, st, "AAPL"); s.Status != store.IntlFetchPending {
		t.Fatalf("状态 = %+v，应为 pending", s)
	}
	now = now.Add(4 * time.Minute)
	if got := f.RunOnce(ctx); got != "" {
		t.Fatal("pending 后 4 分钟不应再问")
	}
	for i := 2; i <= usFinMaxPending; i++ {
		now = now.Add(usFinPendingRetry)
		if got := f.RunOnce(ctx); got != "AAPL" {
			t.Fatalf("第 %d 次应再问 AAPL", i)
		}
	}
	s := finState(t, st, "AAPL")
	if s.Status != store.IntlFetchFailed || s.FailedSince == "" || s.Reason == "" {
		t.Fatalf("连续 %d 次 pending 后状态 = %+v，应为 failed 并带原因", usFinMaxPending, s)
	}
	if rows, _ := st.IntlFinancials(ctx, "US", "AAPL"); len(rows) != 3 {
		t.Fatalf("失败期间应保留上一次的 3 行，剩 %d 行", len(rows))
	}
	calls := src.callCount()
	now = now.Add(time.Hour)
	if f.RunOnce(ctx); src.callCount() != calls {
		t.Fatal("failed 后 1 小时不应重试")
	}
	now = now.Add(usFinFailedRetry)
	src.resp["AAPL"] = func() ([]ds.MarketFinancial, error) { return aaplRows()[:1], nil }
	if got := f.RunOnce(ctx); got != "AAPL" {
		t.Fatal("6 小时后应重试")
	}
	if s := finState(t, st, "AAPL"); s.Status != store.IntlFetchOK || s.FailedSince != "" || s.Reason != "" {
		t.Fatalf("恢复后状态 = %+v", s)
	}
	if rows, _ := st.IntlFinancials(ctx, "US", "AAPL"); len(rows) != 1 {
		t.Fatalf("恢复后应整只替换为 1 行，得到 %d 行", len(rows))
	}
}

// 插件还是 0.1.1（不提供季度财务）：不写任何状态，1 小时内不再问；其他错误记 failed。
func TestUSFinancialsUnsupportedAndErrors(t *testing.T) {
	now := time.Date(2026, 12, 22, 8, 0, 0, 0, ds.Shanghai)
	f, src, st := newFinTest(t, &now)
	ctx := t.Context()
	_ = st.WatchStock(ctx, store.SecUS, "AAPL", now)
	src.resp["AAPL"] = func() ([]ds.MarketFinancial, error) { return nil, ds.ErrNotSupported }
	f.RunOnce(ctx)
	if _, ok, _ := st.IntlFetchStateOf(ctx, "US", "AAPL", store.IntlFinancialsDataset); ok {
		t.Fatal("插件不提供季度财务时不应写状态")
	}
	now = now.Add(30 * time.Minute)
	if f.RunOnce(ctx); src.callCount() != 1 {
		t.Fatalf("1 小时内不应再问，共 %d 次", src.callCount())
	}
	now = now.Add(31 * time.Minute)
	src.resp["AAPL"] = func() ([]ds.MarketFinancial, error) {
		return nil, errors.New("插件 us-market 的 financials.quarterly 返回的数据不合法")
	}
	if got := f.RunOnce(ctx); got != "AAPL" {
		t.Fatal("1 小时后应再问")
	}
	if s := finState(t, st, "AAPL"); s.Status != store.IntlFetchFailed || s.Reason != "美股插件没有取到季度财务" {
		t.Fatalf("状态 = %+v，应为 failed", s)
	}
}

// 新加自选时补取：-32003 时隔一会儿再问，取到为止（最多 tries 次）；指数、ETF 不取；7 天内取到过的不重复取。
func TestUSFinancialsFetchOnWatch(t *testing.T) {
	now := time.Date(2026, 12, 22, 23, 0, 0, 0, ds.Shanghai) // 美东常规时段内也补（单只、插件 3 秒内先答）
	f, src, _ := newFinTest(t, &now)
	ctx := t.Context()
	n := 0
	src.resp["AAPL"] = func() ([]ds.MarketFinancial, error) {
		if n++; n < 3 {
			return nil, ext.ErrUpstreamDown
		}
		return aaplRows(), nil
	}
	if got := f.FetchOnWatch(ctx, "AAPL", time.Millisecond, 4); got != store.IntlFetchOK || src.callCount() != 3 {
		t.Fatalf("FetchOnWatch = %q，请求 %d 次", got, src.callCount())
	}
	if got := f.FetchOnWatch(ctx, "AAPL", time.Millisecond, 4); got != store.IntlFetchOK || src.callCount() != 3 {
		t.Fatalf("7 天内取到过不应再请求：%q，%d 次", got, src.callCount())
	}
	if got := f.FetchOnWatch(ctx, "QQQ", time.Millisecond, 4); got != "" {
		t.Fatalf("ETF 不应补取：%q", got)
	}
	if got := f.FetchOnWatch(ctx, "SPX", time.Millisecond, 4); got != "" || src.callCount() != 3 {
		t.Fatalf("指数不应补取：%q", got)
	}
	// 一直 -32003：tries 次后停，留 pending（之后由每周任务接着问）
	src.resp["BRK.B"] = func() ([]ds.MarketFinancial, error) { return nil, ext.ErrUpstreamDown }
	if got := f.FetchOnWatch(ctx, "BRK.B", time.Millisecond, 2); got != store.IntlFetchPending || src.callCount() != 5 {
		t.Fatalf("一直 -32003：%q，%d 次", got, src.callCount())
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if got := f.FetchOnWatch(cctx, "BRK.B", time.Hour, 3); got != "" {
		t.Fatalf("ctx 取消后应立即停：%q", got)
	}
}

// 每周刷新：表里原来是 ok（8 天前取到），这次插件回 -32003 → 记 pending（last_ok_at 不动）；
// 下一分钟不应再问（按 pending 的节奏隔 5 分钟），也不挡别的股票；取到后恢复 7 天一次。
func TestUSFinancialsRefreshPendingKeepsPace(t *testing.T) {
	now := time.Date(2026, 12, 22, 8, 0, 0, 0, ds.Shanghai)
	f, src, st := newFinTest(t, &now)
	ctx := t.Context()
	_ = st.WatchStock(ctx, store.SecUS, "BRK.B", now)
	_ = st.WatchStock(ctx, store.SecUS, "AAPL", now.Add(time.Second)) // AAPL 排在前面
	old := now.Add(-8 * 24 * time.Hour)
	if err := st.ReplaceIntlFinancials(ctx, "US", "AAPL", aaplRows(), old); err != nil {
		t.Fatal(err)
	}
	_ = st.SetIntlFetchState(ctx, "US", "AAPL", store.IntlFinancialsDataset, store.IntlFetchOK, "", "", old)
	_ = st.SetIntlFetchState(ctx, "US", "BRK.B", store.IntlFinancialsDataset, store.IntlFetchNone, "", "", old)
	src.resp["AAPL"] = func() ([]ds.MarketFinancial, error) { return nil, ext.ErrUpstreamDown }
	if got := f.RunOnce(ctx); got != "AAPL" {
		t.Fatalf("到期应先取 AAPL，取了 %q", got)
	}
	if s := finState(t, st, "AAPL"); s.Status != store.IntlFetchPending || s.LastOKAt != old.UTC().Format(time.RFC3339) {
		t.Fatalf("pending：状态记 pending、last_ok_at 不动（与 G3a 一致）：%+v", s)
	}
	now = now.Add(time.Minute)
	if got := f.RunOnce(ctx); got != "BRK.B" {
		t.Fatalf("1 分钟后应轮到 BRK.B（AAPL 隔 5 分钟再问），取了 %q", got)
	}
	now = now.Add(time.Minute)
	if got := f.RunOnce(ctx); got != "" {
		t.Fatalf("2 分钟后不应再问 AAPL，取了 %q；插件调用 %v", got, src.calls)
	}
	now = now.Add(4 * time.Minute)
	src.resp["AAPL"] = func() ([]ds.MarketFinancial, error) { return aaplRows(), nil }
	if got := f.RunOnce(ctx); got != "AAPL" {
		t.Fatalf("5 分钟后应再问 AAPL，取了 %q", got)
	}
	if s := finState(t, st, "AAPL"); s.Status != store.IntlFetchOK || s.LastOKAt != now.UTC().Format(time.RFC3339) {
		t.Fatalf("取到后：%+v", s)
	}
	now = now.Add(time.Minute)
	if got := f.RunOnce(ctx); got != "" {
		t.Fatalf("取到后 7 天内不再取，取了 %q", got)
	}
}

// 失败原因是固定白话（进库、上页面），插件原文不出现；每周任务与加自选补取共用同一个同步对象。
func TestUSFinancialsPlainReasonAndShared(t *testing.T) {
	for _, c := range []struct {
		err  error
		want string
	}{
		{ext.ErrUpstreamDown, "插件的上游暂时不可用"},
		{ext.ErrRateLimited, "插件的上游限流"},
		{context.DeadlineExceeded, "美股插件超时没有回应"},
		{errors.New("dial tcp 10.0.0.1:443: connection refused"), "美股插件没有取到季度财务"},
	} {
		if got := usFinErrReason(c.err); got != c.want {
			t.Errorf("usFinErrReason(%v) = %q，应为 %q", c.err, got, c.want)
		}
	}
	u := NewUSMarket(nil, ds.Env{})
	if SharedUSFinancials(nil, u) != SharedUSFinancials(nil, u) {
		t.Fatal("同一个美股服务应返回同一个同步对象")
	}
	if SharedUSFinancials(nil, u) == SharedUSFinancials(nil, NewUSMarket(nil, ds.Env{})) {
		t.Fatal("不同的美股服务不应共用")
	}
}
