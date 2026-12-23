package job

import (
	"context"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/plugin/ext"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

// fakeEarnSource 是只实现财报日、一致预期的假美股插件（v8-G3）；其余方法不会被调用。
type fakeEarnSource struct {
	ds.MarketSource
	mu        sync.Mutex
	events    func(symbols []string) (ds.MarketEvents, error)
	estimates func(symbols []string) (ds.MarketEstimates, error)
	evReqs    [][]string
	esReqs    [][]string
}

func (f *fakeEarnSource) Name() string      { return "fake-earn" }
func (f *fakeEarnSource) Markets() []string { return []string{"US"} }
func (f *fakeEarnSource) MaxBatch() int     { return 2 }

func (f *fakeEarnSource) Events(_ context.Context, _ string, symbols []string) (ds.MarketEvents, error) {
	f.mu.Lock()
	f.evReqs = append(f.evReqs, slices.Clone(symbols))
	f.mu.Unlock()
	if f.events == nil {
		return ds.MarketEvents{}, ds.ErrNotSupported
	}
	return f.events(symbols)
}

func (f *fakeEarnSource) Estimates(_ context.Context, _ string, symbols []string) (ds.MarketEstimates, error) {
	f.mu.Lock()
	f.esReqs = append(f.esReqs, slices.Clone(symbols))
	f.mu.Unlock()
	if f.estimates == nil {
		return ds.MarketEstimates{}, ds.ErrNotSupported
	}
	return f.estimates(symbols)
}

func (f *fakeEarnSource) asked() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, r := range f.evReqs {
		out = append(out, r...)
	}
	return out
}

func newEarnTest(t *testing.T, now *time.Time, src *fakeEarnSource) (*USEarnings, *store.Store) {
	t.Helper()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "us.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	u := NewUSMarket(st, ds.Env{})
	u.now = func() time.Time { return *now }
	u.logf = t.Logf
	u.source = func() (ds.MarketSource, string, bool) { return src, "fake-earn", true }
	e := u.Earnings()
	e.daily = true
	return e, st
}

func bptr(v bool) *bool { return &v }

func earnRows(t *testing.T, st *store.Store, sym string) []store.IntlEvent {
	t.Helper()
	rows, err := st.IntlEarnings(t.Context(), "US", sym, "2000-01-01")
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func fetchState(t *testing.T, st *store.Store, sym, dataset string) store.IntlFetchState {
	t.Helper()
	s, _, err := st.IntlFetchStateOf(t.Context(), "US", sym, dataset)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// 每日任务：items 写库（过去的财报日过滤掉），ETF 本地就记“没有”不问插件，pending 隔 5 分钟再问，取到后写库。
func TestUSEarningsDailySyncAndPendingRetry(t *testing.T) {
	// 北京 2026-12-21 18:00 = 美东 12-21 05:00：在每日窗口内，不在常规时段
	now := time.Date(2026, 12, 21, 18, 0, 0, 0, ds.Shanghai)
	msftReady := false
	src := &fakeEarnSource{
		events: func(symbols []string) (ds.MarketEvents, error) {
			var res ds.MarketEvents
			for _, s := range symbols {
				switch {
				case s == "AAPL":
					res.Items = append(res.Items,
						ds.MarketEvent{Symbol: "AAPL", Type: "earnings", Date: "2026-10-30", Timing: "amc", Estimated: bptr(false), Source: "yahoo"},
						ds.MarketEvent{Symbol: "AAPL", Type: "earnings", Date: "2027-01-28", Timing: "amc", Estimated: bptr(true), Source: "yahoo"})
				case s == "MSFT" && msftReady:
					res.Items = append(res.Items, ds.MarketEvent{Symbol: "MSFT", Type: "earnings", Date: "2027-01-27", Source: "yahoo"})
				case s == "MSFT":
					res.Pending = append(res.Pending, s)
				}
			}
			return res, nil
		},
		estimates: func(symbols []string) (ds.MarketEstimates, error) {
			var res ds.MarketEstimates
			for _, s := range symbols {
				eps := 2.35
				res.Items = append(res.Items, ds.MarketEstimate{Symbol: s, EpsEstimate: &eps, Currency: "USD", Source: "yahoo"})
			}
			return res, nil
		},
	}
	e, st := newEarnTest(t, &now, src)
	ctx := t.Context()
	if _, err := st.UpsertIntlSecurities(ctx, []store.IntlSecurity{{Market: "US", Symbol: "QQQ", Type: "etf"}}, now); err != nil {
		t.Fatal(err)
	}
	for i, sym := range []string{"AAPL", "QQQ", "MSFT"} {
		if err := st.WatchStock(ctx, store.SecUS, sym, now.Add(time.Duration(i)*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	e.RunOnce(ctx)
	if got := src.asked(); slices.Contains(got, "QQQ") || !slices.Contains(got, "AAPL") || !slices.Contains(got, "MSFT") {
		t.Fatalf("应问 AAPL、MSFT，不问 ETF：%v", got)
	}
	for _, r := range src.evReqs {
		if len(r) > 2 {
			t.Fatalf("每批不超过 maxBatch：%v", src.evReqs)
		}
	}
	rows := earnRows(t, st, "AAPL")
	if len(rows) != 1 || rows[0].Date != "2027-01-28" || rows[0].Estimated == nil || !*rows[0].Estimated || rows[0].Timing != "amc" {
		t.Fatalf("过去的财报日不入库，未来的照写：%+v", rows)
	}
	if s := fetchState(t, st, "QQQ", store.IntlDatasetEvents); s.Status != store.IntlFetchNone {
		t.Fatalf("ETF 记“没有”：%+v", s)
	}
	if s := fetchState(t, st, "MSFT", store.IntlDatasetEvents); s.Status != store.IntlFetchPending {
		t.Fatalf("MSFT 应为 pending：%+v", s)
	}
	if est, ok, _ := st.IntlEstimate(ctx, "US", "AAPL"); !ok || est.EPS == nil || *est.EPS != 2.35 {
		t.Fatalf("一致预期应入库：%+v %v", est, ok)
	}
	// 同一天不再跑每日任务；第一次重试在 30 秒后
	src.evReqs = nil
	now = now.Add(10 * time.Second)
	if asked := e.RunOnce(ctx); len(asked) != 0 {
		t.Fatalf("30 秒内不应再问：%v", asked)
	}
	// 30 秒后只重试 pending 的 MSFT
	msftReady = true
	now = now.Add(usEventsFirstRetry)
	if asked := e.RunOnce(ctx); !slices.Equal(asked, []string{"MSFT"}) {
		t.Fatalf("只重试 MSFT：%v", asked)
	}
	if rows := earnRows(t, st, "MSFT"); len(rows) != 1 || rows[0].Estimated != nil {
		t.Fatalf("MSFT 取到后入库，estimated 未知保持 NULL：%+v", rows)
	}
	if s := fetchState(t, st, "MSFT", store.IntlDatasetEvents); s.Status != store.IntlFetchOK || s.LastOKAt == "" {
		t.Fatalf("MSFT 应为 ok：%+v", s)
	}
}

// 预估日期改了：先删这只今天以后的财报行再写，旧的那一行不残留。
func TestUSEarningsReplaceMovedDate(t *testing.T) {
	now := time.Date(2026, 12, 21, 18, 0, 0, 0, ds.Shanghai)
	date := "2027-01-28"
	src := &fakeEarnSource{events: func(symbols []string) (ds.MarketEvents, error) {
		return ds.MarketEvents{Items: []ds.MarketEvent{{Symbol: "AAPL", Type: "earnings", Date: date, Estimated: bptr(true)}}}, nil
	}}
	e, st := newEarnTest(t, &now, src)
	e.EnsureNow(t.Context(), "AAPL")
	date = "2027-02-03"
	e.EnsureNow(t.Context(), "AAPL")
	if rows := earnRows(t, st, "AAPL"); len(rows) != 1 || rows[0].Date != "2027-02-03" {
		t.Fatalf("改期后只留新日期：%+v", rows)
	}
}

// pending 问满 6 次仍没取到：记为失败（不能和“近期没有财报”长得一样）。
func TestUSEarningsPendingExhaustedBecomesFailed(t *testing.T) {
	now := time.Date(2026, 12, 21, 18, 0, 0, 0, ds.Shanghai)
	src := &fakeEarnSource{events: func(symbols []string) (ds.MarketEvents, error) {
		return ds.MarketEvents{MarketBatchStatus: ds.MarketBatchStatus{Pending: symbols}}, nil
	}}
	e, st := newEarnTest(t, &now, src)
	if err := st.WatchStock(t.Context(), store.SecUS, "AAPL", now); err != nil {
		t.Fatal(err)
	}
	e.RunOnce(t.Context())
	for range usEventsMaxRetries {
		now = now.Add(usEventsRetryEvery)
		e.RunOnce(t.Context())
	}
	if n := len(src.evReqs); n != usEventsMaxRetries+1 {
		t.Fatalf("应问 1+%d 次，实际 %d", usEventsMaxRetries, n)
	}
	s := fetchState(t, st, "AAPL", store.IntlDatasetEvents)
	if s.Status != store.IntlFetchFailed || s.Reason != usEventsPendingReason || s.FailedSince == "" {
		t.Fatalf("问满仍 pending 应记失败：%+v", s)
	}
	now = now.Add(time.Hour)
	if asked := e.RunOnce(t.Context()); len(asked) != 0 {
		t.Fatalf("问满后不再重试，等下一次每日任务：%v", asked)
	}
}

// 整次调用 -32003：记失败（原因、失败起始时间），旧数据保留；连续失败保持第一次失败的时间；恢复后清掉失败。
func TestUSEarningsUpstreamDownKeepsOldData(t *testing.T) {
	now := time.Date(2026, 12, 21, 18, 0, 0, 0, ds.Shanghai)
	down := false
	src := &fakeEarnSource{events: func(symbols []string) (ds.MarketEvents, error) {
		if down {
			return ds.MarketEvents{}, ext.ErrUpstreamDown
		}
		return ds.MarketEvents{Items: []ds.MarketEvent{{Symbol: "AAPL", Type: "earnings", Date: "2027-01-28", Estimated: bptr(true)}}}, nil
	}}
	e, st := newEarnTest(t, &now, src)
	e.EnsureNow(t.Context(), "AAPL")
	down = true
	now = now.Add(24 * time.Hour)
	first := now
	e.EnsureNow(t.Context(), "AAPL")
	now = now.Add(usEventsRetryEvery)
	e.RunOnce(t.Context()) // 重试仍失败
	s := fetchState(t, st, "AAPL", store.IntlDatasetEvents)
	if s.Status != store.IntlFetchFailed || s.Reason == "" || s.FailedSince != first.UTC().Format(time.RFC3339) {
		t.Fatalf("应记失败且失败起始时间保持第一次：%+v（第一次 %s）", s, first.UTC().Format(time.RFC3339))
	}
	if rows := earnRows(t, st, "AAPL"); len(rows) != 1 || rows[0].Date != "2027-01-28" {
		t.Fatalf("取不到时旧数据保留：%+v", rows)
	}
	down = false
	now = now.Add(usEventsRetryEvery)
	e.RunOnce(t.Context())
	if s := fetchState(t, st, "AAPL", store.IntlDatasetEvents); s.Status != store.IntlFetchOK || s.FailedSince != "" || s.Reason != "" {
		t.Fatalf("恢复后清掉失败：%+v", s)
	}
}

// 插件 failed[]：记插件给的原因和时间；插件 0.1.1（没有这两个能力）：什么都不记、不重试。
func TestUSEarningsPluginFailedAndOldPlugin(t *testing.T) {
	now := time.Date(2026, 12, 21, 18, 0, 0, 0, ds.Shanghai)
	src := &fakeEarnSource{events: func(symbols []string) (ds.MarketEvents, error) {
		return ds.MarketEvents{MarketBatchStatus: ds.MarketBatchStatus{Failed: []ds.MarketFetchFailure{{Symbol: "AAPL", Reason: "Yahoo crumb 失效", At: "2026-12-21T09:58:00Z"}}}}, nil
	}}
	e, st := newEarnTest(t, &now, src)
	e.EnsureNow(t.Context(), "AAPL")
	s := fetchState(t, st, "AAPL", store.IntlDatasetEvents)
	if s.Status != store.IntlFetchFailed || s.Reason != "Yahoo crumb 失效" || s.FailedSince != "2026-12-21T09:58:00Z" {
		t.Fatalf("插件 failed 应原样记下：%+v", s)
	}

	old := &fakeEarnSource{} // events / estimates 都回 ErrNotSupported
	e2, st2 := newEarnTest(t, &now, old)
	if err := st2.WatchStock(t.Context(), store.SecUS, "AAPL", now); err != nil {
		t.Fatal(err)
	}
	e2.RunOnce(t.Context())
	if _, found, _ := st2.IntlFetchStateOf(t.Context(), "US", "AAPL", store.IntlDatasetEvents); found {
		t.Fatal("老插件不支持时不记状态（本来就没有，不是失败）")
	}
	if len(e2.retry) != 0 {
		t.Fatalf("老插件不排重试：%v", e2.retry)
	}
	now = now.Add(usEventsRetryEvery)
	if asked := e2.RunOnce(t.Context()); len(asked) != 0 {
		t.Fatalf("老插件：每日任务歇 10 分钟再看：%v", asked)
	}
}

// 每日任务的时间：窗口外不跑；从没跑过的不在美股常规时段立即跑，在常规时段等。
func TestUSEarningsDailyWindow(t *testing.T) {
	// 北京 2026-12-22 23:00 = 美东 12-22 10:00：常规时段
	now := time.Date(2026, 12, 22, 23, 0, 0, 0, ds.Shanghai)
	src := &fakeEarnSource{events: func(symbols []string) (ds.MarketEvents, error) {
		return ds.MarketEvents{MarketBatchStatus: ds.MarketBatchStatus{None: symbols}}, nil
	}}
	e, st := newEarnTest(t, &now, src)
	if err := st.WatchStock(t.Context(), store.SecUS, "AAPL", now); err != nil {
		t.Fatal(err)
	}
	if asked := e.RunOnce(t.Context()); len(asked) != 0 {
		t.Fatalf("从没跑过但在常规时段：不跑 %v", asked)
	}
	now = time.Date(2026, 12, 23, 8, 0, 0, 0, ds.Shanghai) // 美东 12-22 19:00，收盘后
	if asked := e.RunOnce(t.Context()); !slices.Equal(asked, []string{"AAPL"}) {
		t.Fatalf("从没跑过、不在常规时段：立即跑 %v", asked)
	}
	now = time.Date(2026, 12, 24, 12, 0, 0, 0, ds.Shanghai)
	if asked := e.RunOnce(t.Context()); len(asked) != 0 {
		t.Fatalf("窗口外不跑：%v", asked)
	}
	now = time.Date(2026, 12, 24, 17, 30, 0, 0, ds.Shanghai)
	if asked := e.RunOnce(t.Context()); !slices.Equal(asked, []string{"AAPL"}) {
		t.Fatalf("窗口内跑：%v", asked)
	}
	if asked := e.RunOnce(t.Context()); len(asked) != 0 {
		t.Fatalf("同一天只跑一次：%v", asked)
	}
	// -schedule=false：不跑每日任务
	e.daily = false
	now = time.Date(2026, 12, 25, 17, 30, 0, 0, ds.Shanghai)
	if asked := e.RunOnce(t.Context()); len(asked) != 0 {
		t.Fatalf("关闭定时任务时不跑每日任务：%v", asked)
	}
}

// 一致预期：none 删掉旧行；failed 保留旧行。
func TestUSEstimatesNoneDeletesFailedKeeps(t *testing.T) {
	now := time.Date(2026, 12, 21, 18, 0, 0, 0, ds.Shanghai)
	mode := "ok"
	src := &fakeEarnSource{
		events: func(symbols []string) (ds.MarketEvents, error) {
			return ds.MarketEvents{MarketBatchStatus: ds.MarketBatchStatus{None: symbols}}, nil
		},
		estimates: func(symbols []string) (ds.MarketEstimates, error) {
			switch mode {
			case "fail":
				return ds.MarketEstimates{}, ext.ErrRateLimited
			case "none":
				return ds.MarketEstimates{MarketBatchStatus: ds.MarketBatchStatus{None: symbols}}, nil
			}
			tm := 310.0
			return ds.MarketEstimates{Items: []ds.MarketEstimate{{Symbol: "AAPL", TargetMean: &tm, TargetCurrency: "USD",
				Ratings: &ds.MarketRatings{StrongBuy: 10, Buy: 16, Hold: 12, Sell: 4, StrongSell: 2}}}}, nil
		},
	}
	e, st := newEarnTest(t, &now, src)
	ctx := t.Context()
	e.EnsureNow(ctx, "AAPL")
	est, ok, _ := st.IntlEstimate(ctx, "US", "AAPL")
	if !ok || est.EPS != nil || est.TargetMean == nil || *est.TargetMean != 310 || est.Ratings == nil || est.Ratings.Buy != 16 {
		t.Fatalf("一致预期：缺的为 nil，有的照写：%+v", est)
	}
	mode = "fail"
	e.EnsureNow(ctx, "AAPL")
	if _, ok, _ := st.IntlEstimate(ctx, "US", "AAPL"); !ok {
		t.Fatal("取失败时保留旧的一致预期")
	}
	if s := fetchState(t, st, "AAPL", store.IntlDatasetEstimates); s.Status != store.IntlFetchFailed {
		t.Fatalf("应记失败：%+v", s)
	}
	mode = "none"
	e.EnsureNow(ctx, "AAPL")
	if _, ok, _ := st.IntlEstimate(ctx, "US", "AAPL"); ok {
		t.Fatal("none 应删掉旧的一致预期")
	}
}

// 按需补取：同一只 10 分钟最多一次。
func TestUSEarningsEnsureThrottle(t *testing.T) {
	now := time.Date(2026, 12, 21, 18, 0, 0, 0, ds.Shanghai)
	src := &fakeEarnSource{}
	e, _ := newEarnTest(t, &now, src)
	if !e.Ensure("AAPL") {
		t.Fatal("第一次应发起")
	}
	if e.Ensure("AAPL") {
		t.Fatal("10 分钟内不再发起")
	}
	// 不改时钟（后台补取的协程在读它），把上次补取的时间往前挪 10 分钟
	e.mu.Lock()
	e.ensured["AAPL"] = now.Add(-usEventsEnsureEvery)
	e.mu.Unlock()
	if !e.Ensure("AAPL") {
		t.Fatal("10 分钟后可以再发起")
	}
}

// 插件还是 0.1.1 时每日任务不写完成标记：当天升级到 0.2 后 10 分钟内就同步，不用等明天的窗口。
func TestUSEarningsOldPluginDoesNotMarkDailyDone(t *testing.T) {
	now := time.Date(2026, 12, 21, 18, 0, 0, 0, ds.Shanghai)
	src := &fakeEarnSource{}
	e, st := newEarnTest(t, &now, src)
	if err := st.WatchStock(t.Context(), store.SecUS, "AAPL", now); err != nil {
		t.Fatal(err)
	}
	e.RunOnce(t.Context())
	if done, _ := st.Setting(t.Context(), settingUSEventsDone); done != "" {
		t.Fatalf("老插件不支持时不写完成标记：%q", done)
	}
	src.events = func(symbols []string) (ds.MarketEvents, error) {
		return ds.MarketEvents{Items: []ds.MarketEvent{{Symbol: "AAPL", Type: "earnings", Date: "2027-01-28"}}}, nil
	}
	now = now.Add(time.Minute)
	if asked := e.RunOnce(t.Context()); len(asked) != 0 {
		t.Fatalf("老插件之后歇 10 分钟：%v", asked)
	}
	now = now.Add(usEventsUnsupportedIdle)
	if asked := e.RunOnce(t.Context()); !slices.Equal(asked, []string{"AAPL"}) {
		t.Fatalf("升级后 10 分钟内就同步：%v", asked)
	}
	if done, _ := st.Setting(t.Context(), settingUSEventsDone); done != "2026-12-21" {
		t.Fatalf("同步后写完成标记：%q", done)
	}
}

// v8-G3（Fable 评审）：部分条目被宿主丢掉时，除了日志，同步状态里也留一笔（note）；下一次干净的同步清掉。
func TestUSEarningsDroppedItemsNoted(t *testing.T) {
	now := time.Date(2026, 12, 21, 18, 0, 0, 0, ds.Shanghai)
	dropped := true
	src := &fakeEarnSource{events: func(symbols []string) (ds.MarketEvents, error) {
		res := ds.MarketEvents{Items: []ds.MarketEvent{{Symbol: "NVDA", Type: "earnings", Date: "2027-02-25"}}}
		if dropped {
			res.Dropped = map[string]string{"NVDA": `日期 "2027/03/01" 格式应为 YYYY-MM-DD`}
		}
		return res, nil
	}}
	e, st := newEarnTest(t, &now, src)
	e.EnsureNow(t.Context(), "NVDA")
	s := fetchState(t, st, "NVDA", store.IntlDatasetEvents)
	if s.Status != store.IntlFetchOK || s.Note == "" || s.Reason != "" {
		t.Fatalf("部分条目被丢：状态 ok、附注留一笔：%+v", s)
	}
	dropped = false
	e.EnsureNow(t.Context(), "NVDA")
	if s := fetchState(t, st, "NVDA", store.IntlDatasetEvents); s.Note != "" {
		t.Fatalf("干净的同步清掉附注：%+v", s)
	}
}

// v8-G3（Fable 评审）：错过 17–20 点窗口时当天补跑一次（避开美股常规时段）；昨天整天没跑的，今天一早不在常规时段就补。
func TestUSEarningsDailyCatchUp(t *testing.T) {
	src := &fakeEarnSource{events: func(symbols []string) (ds.MarketEvents, error) {
		return ds.MarketEvents{MarketBatchStatus: ds.MarketBatchStatus{None: symbols}}, nil
	}}
	// 北京 2027-01-13 20:30 = 美东 01-13 07:30（周三，盘前）：今天还没跑、窗口已过、不在常规时段 → 补跑
	now := time.Date(2027, 1, 13, 20, 30, 0, 0, ds.Shanghai)
	e, st := newEarnTest(t, &now, src)
	ctx := t.Context()
	if err := st.WatchStock(ctx, store.SecUS, "AAPL", now); err != nil {
		t.Fatal(err)
	}
	_ = st.SetSetting(ctx, settingUSEventsDone, "2027-01-12")
	if asked := e.RunOnce(ctx); !slices.Equal(asked, []string{"AAPL"}) {
		t.Fatalf("错过窗口当天补跑：%v", asked)
	}
	if asked := e.RunOnce(ctx); len(asked) != 0 {
		t.Fatalf("补跑后当天不再跑：%v", asked)
	}
	// 北京 01-14 23:00 = 美东 01-14 10:00（常规时段）：今天没跑也等收盘
	_ = st.SetSetting(ctx, settingUSEventsDone, "2027-01-13")
	now = time.Date(2027, 1, 14, 23, 0, 0, 0, ds.Shanghai)
	if asked := e.RunOnce(ctx); len(asked) != 0 {
		t.Fatalf("常规时段内不补跑：%v", asked)
	}
	// 北京 01-15 06:00 = 美东 01-14 17:00（收盘后）：昨天（01-14）整天没跑 → 补跑
	now = time.Date(2027, 1, 15, 6, 0, 0, 0, ds.Shanghai)
	if asked := e.RunOnce(ctx); !slices.Equal(asked, []string{"AAPL"}) {
		t.Fatalf("昨天整天没跑，今天一早补：%v", asked)
	}
	// 北京 01-16 10:00：昨天（01-15）跑过了 → 等今天 17:00 的窗口
	now = time.Date(2027, 1, 16, 10, 0, 0, 0, ds.Shanghai)
	if asked := e.RunOnce(ctx); len(asked) != 0 {
		t.Fatalf("昨天跑过，今天等窗口：%v", asked)
	}
}
