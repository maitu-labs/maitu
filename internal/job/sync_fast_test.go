package job

import (
	"context"
	"errors"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

// recordingCoreSource 记录每个指标的请求起点，并按请求区间返回工作日数据。
type recordingCoreSource struct {
	name  string
	mu    sync.Mutex
	from  map[ds.MetricID]time.Time
	peErr error
}

func (s *recordingCoreSource) Name() string { return s.name }

func (s *recordingCoreSource) Provides() []ds.MetricID {
	return []ds.MetricID{ds.CNHS300Close, ds.CNHS300PE}
}

func (s *recordingCoreSource) Fetch(_ context.Context, id ds.MetricID, from, to time.Time) ([]ds.Point, error) {
	s.mu.Lock()
	s.from[id] = from
	s.mu.Unlock()
	if id == ds.CNHS300PE && s.peErr != nil {
		return nil, s.peErr
	}
	var pts []ds.Point
	for day := from; !day.After(to); day = day.AddDate(0, 0, 1) {
		if day.Weekday() != time.Saturday && day.Weekday() != time.Sunday {
			pts = append(pts, ds.Point{Date: day.Format(time.DateOnly), Value: 10})
		}
	}
	return pts, nil
}

func newFastSyncRunner(t *testing.T, now time.Time, start time.Time) (*Runner, *store.Store, *recordingCoreSource) {
	t.Helper()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "fast.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	src := &recordingCoreSource{name: "test-fast-core-" + strings.ReplaceAll(t.Name(), "/", "-"), from: map[ds.MetricID]time.Time{}}
	ds.Register(src.name, func(ds.Env) (ds.Source, error) { return src, nil })
	t.Cleanup(func() { ds.Unregister(src.name) })
	hub, err := ds.NewHub(ds.Env{}, []string{src.name}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	r := NewRunner(st, hub, market.CN, start)
	r.now = func() time.Time { return now }
	return r, st, src
}

func jobLogContains(st *Status, text string) bool {
	for _, line := range st.Log {
		if strings.Contains(line, text) {
			return true
		}
	}
	return false
}

// V3：空库时极速同步自动升级为完整同步（从 backfill_start 拉起、不设 4.5 秒预算）。
func TestFastSyncUpgradesWhenCoreHistoryMissing(t *testing.T) {
	now := time.Date(2026, 12, 10, 16, 0, 0, 0, ds.Shanghai)
	start := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	r, st, src := newFastSyncRunner(t, now, start)
	status, err := r.RunSyncFast(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if status.State != "done" || !jobLogContains(status, "自动升级为完整同步") {
		t.Fatalf("status: %+v", status)
	}
	if !src.from[ds.CNHS300PE].Equal(start) || !src.from[ds.CNHS300Close].Equal(start) {
		t.Fatalf("must fetch full history: %+v", src.from)
	}
	inputs, err := CheckCoreInputs(t.Context(), st, r.runtime(t.Context()).hub, market.CN, now, false)
	if err != nil || !CoreHistoryReady(inputs) {
		t.Fatalf("core history after upgrade: %+v %v", inputs, err)
	}

	// 历史已就绪后再跑极速同步：不再升级，只做增量。
	second, err := r.RunSyncFast(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if jobLogContains(second, "自动升级为完整同步") || !src.from[ds.CNHS300PE].After(now.AddDate(0, 0, -30)) {
		t.Fatalf("second fast sync must stay incremental: %+v %+v", second, src.from)
	}
}

// laggingAmountSource 的全市场成交额只到 12-08（主源成功但落后两天）。
type laggingAmountSource struct{ name string }

func (s laggingAmountSource) Name() string            { return s.name }
func (s laggingAmountSource) Provides() []ds.MetricID { return []ds.MetricID{ds.CNCSIAllAmount} }
func (s laggingAmountSource) Fetch(context.Context, ds.MetricID, time.Time, time.Time) ([]ds.Point, error) {
	return []ds.Point{{Date: "2026-12-07", Value: 1.1e12}, {Date: "2026-12-08", Value: 1.2e12}}, nil
}

// V3：主源成功但落后于应有交易日时，用备用源补齐尾部，温度不因成交额晚到而空白。
func TestSyncFillsLaggingTailFromFallback(t *testing.T) {
	now := time.Date(2026, 12, 10, 16, 0, 0, 0, ds.Shanghai)
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "tail.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	src := laggingAmountSource{name: "test-lagging-amount"}
	ds.Register(src.name, func(ds.Env) (ds.Source, error) { return src, nil })
	t.Cleanup(func() { ds.Unregister(src.name) })
	hub, err := ds.NewHub(ds.Env{}, []string{src.name}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	r := NewRunner(st, hub, market.CN, now.AddDate(-1, 0, 0))
	r.now = func() time.Time { return now }
	var asked time.Time
	r.indexFallback = func(_ context.Context, code string, amount bool, from, _ time.Time, _ time.Time) (string, []ds.IndexDailyBar, error) {
		if code != "000985" || !amount {
			t.Errorf("fallback request: %s %v", code, amount)
		}
		asked = from
		return "tencent", []ds.IndexDailyBar{{Date: "2026-12-09", Amount: 1.3e12}, {Date: "2026-12-10", Amount: 1.4e12}}, nil
	}
	var metric ds.Metric
	for _, m := range ds.Metrics() {
		if m.ID == ds.CNCSIAllAmount {
			metric = m
		}
	}
	if err := r.syncOne(t.Context(), metric, now.AddDate(0, 0, -10), now, 0); err != nil {
		t.Fatal(err)
	}
	if asked.Format(time.DateOnly) != "2026-12-09" {
		t.Fatalf("fallback must start after the primary's last day: %v", asked)
	}
	if last, err := st.LastDate(t.Context(), ds.CNCSIAllAmount); err != nil || last != "2026-12-10" {
		t.Fatalf("tail not filled: %s %v", last, err)
	}
	if rows, err := st.Series(t.Context(), ds.CNCSIAllAmount, "tencent", "", ""); err != nil || len(rows) != 2 {
		t.Fatalf("fallback rows are stored under their own source: %v %v", rows, err)
	}
}

// partialSource 模拟长历史拉到一半被封：带回已拿到的部分。
type partialSource struct{ name string }

func (s partialSource) Name() string            { return s.name }
func (s partialSource) Provides() []ds.MetricID { return []ds.MetricID{ds.CNHS300PE} }
func (s partialSource) Fetch(context.Context, ds.MetricID, time.Time, time.Time) ([]ds.Point, error) {
	return nil, &ds.PartialFetchError{Source: s.name, Points: []ds.Point{{Date: "2005-01-04", Value: 15}, {Date: "2005-01-05", Value: 15.2}}, Err: &ds.HTTPError{Status: 403}}
}

// V3：主源中途被封时先保存已拿到的部分历史，下次从断点续拉。
func TestSyncSavesPartialHistory(t *testing.T) {
	now := time.Date(2026, 12, 10, 16, 0, 0, 0, ds.Shanghai)
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "partial.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	src := partialSource{name: "test-partial-pe"}
	ds.Register(src.name, func(ds.Env) (ds.Source, error) { return src, nil })
	t.Cleanup(func() { ds.Unregister(src.name) })
	hub, err := ds.NewHub(ds.Env{}, []string{src.name}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	r := NewRunner(st, hub, market.CN, time.Date(2005, 1, 1, 0, 0, 0, 0, time.UTC))
	r.now = func() time.Time { return now }
	r.peFallback = func(context.Context, time.Time, time.Time, time.Time) ([]ds.Point, error) {
		return nil, errors.New("push2 502")
	}
	var metric ds.Metric
	for _, m := range ds.Metrics() {
		if m.ID == ds.CNHS300PE {
			metric = m
		}
	}
	if err := r.syncOne(t.Context(), metric, time.Date(2005, 1, 1, 0, 0, 0, 0, time.UTC), now, 0); err == nil {
		t.Fatal("the metric is still incomplete, syncOne must report the failure")
	}
	if rows, err := st.Series(t.Context(), ds.CNHS300PE, src.name, "", ""); err != nil || len(rows) != 2 {
		t.Fatalf("partial history must be saved: %v %v", rows, err)
	}
}

// 中证全指成交额：中证官网、东财、通达信 000985 都拿不到时，用国证A指代用：本地没有成交额时原样使用；
// 本地成交额是最近的就不拼接；本地成交额停在很久以前时按接缝日比例缩放、只补接缝日之后。
func TestAmountFallbackUsesScaledGuozhengA(t *testing.T) {
	now := time.Date(2026, 12, 11, 21, 0, 0, 0, ds.Shanghai)
	r, st, _ := newFastSyncRunner(t, now, time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC))
	var asked []string
	r.indexFallback = func(_ context.Context, code string, amount bool, from, _ time.Time, _ time.Time) (string, []ds.IndexDailyBar, error) {
		asked = append(asked, code+"@"+from.Format(time.DateOnly))
		if code == ds.CSIAllAmountProxyCode && amount {
			return "tdx", []ds.IndexDailyBar{
				{Date: "2016-12-30", Close: 1, Amount: 1.07e11}, {Date: "2017-01-03", Close: 1, Amount: 2.14e11},
				{Date: "2026-12-10", Close: 1, Amount: 1.6e12}, {Date: "2026-12-11", Close: 1, Amount: 1.67e12},
			}, nil
		}
		return "", nil, errors.New("无可用成交额备用源: []")
	}
	from := time.Date(2026, 12, 1, 0, 0, 0, 0, ds.Shanghai)
	// 1. 本地没有任何成交额：原样使用
	src, pts, err := r.fallbackMetric(t.Context(), ds.CNCSIAllAmount, from, now)
	if err != nil || src != ds.CSIAllAmountProxySource || len(pts) != 4 || pts[3].Value != 1.67e12 {
		t.Fatalf("empty store: src=%q pts=%v err=%v", src, pts, err)
	}
	// 2. 中证成交额停在 2016 年：从接缝日取，按 1.0e11 / 1.07e11 缩放，只补之后的日子
	if _, err := st.UpsertPoints(t.Context(), ds.CNCSIAllAmount, "csindex", []ds.Point{{Date: "2016-12-29", Value: 0.9e11}, {Date: "2016-12-30", Value: 1.0e11}}, now); err != nil {
		t.Fatal(err)
	}
	asked = nil
	src, pts, err = r.fallbackMetric(t.Context(), ds.CNCSIAllAmount, from, now)
	if err != nil || src != ds.CSIAllAmountProxySource || len(pts) != 3 || pts[0].Date != "2017-01-03" || math.Abs(pts[0].Value-2.0e11) > 1 || !slices.Contains(asked, ds.CSIAllAmountProxyCode+"@2016-12-30") {
		t.Fatalf("stale csindex: src=%q pts=%v err=%v asked=%v", src, pts, err, asked)
	}
	// 3. 中证成交额是最近的：不拼接代用值
	if _, err := st.UpsertPoints(t.Context(), ds.CNCSIAllAmount, "csindex", []ds.Point{{Date: "2026-12-09", Value: 1.5e12}}, now); err != nil {
		t.Fatal(err)
	}
	if src, _, err := r.fallbackMetric(t.Context(), ds.CNCSIAllAmount, from, now); err == nil || src != "" {
		t.Fatalf("recent csindex must not be spliced: src=%q err=%v", src, err)
	}
}

// slowMarginSource：两融融资买入额要 2.8 秒才回来（东财限速串行下的实际情形），比极速同步主源 2.5 秒预算长。
type slowMarginSource struct {
	recordingCoreSource
	delay atomic.Int64 // 纳秒
}

func (s *slowMarginSource) Provides() []ds.MetricID {
	return []ds.MetricID{ds.CNHS300Close, ds.CNHS300PE, ds.CNMarginBuy}
}

func (s *slowMarginSource) Fetch(ctx context.Context, id ds.MetricID, from, to time.Time) ([]ds.Point, error) {
	if id == ds.CNMarginBuy {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Duration(s.delay.Load())):
		}
	}
	return s.recordingCoreSource.Fetch(ctx, id, from, to)
}

// v7 H2：T+1 发布的滞后指标（两融、流通市值）不再挤在极速同步的 4.5 秒预算里——12-21 前每天都在那里超时，
// 本地停在 12-17，温度计少一维。现在它们在核心指标之后单独一个阶段（独立时限），打分之前补到。
func TestFastSyncFetchesLaggedMetricsOutsideTheBudget(t *testing.T) {
	now := time.Date(2026, 12, 21, 17, 30, 0, 0, ds.Shanghai)
	start := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "lag.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	src := &slowMarginSource{recordingCoreSource: recordingCoreSource{name: "test-slow-margin", from: map[ds.MetricID]time.Time{}}}
	ds.Register(src.name, func(ds.Env) (ds.Source, error) { return src, nil })
	t.Cleanup(func() { ds.Unregister(src.name) })
	hub, err := ds.NewHub(ds.Env{}, []string{src.name}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	r := NewRunner(st, hub, market.CN, start)
	r.now = func() time.Time { return now }
	if _, err := r.RunSyncFast(t.Context()); err != nil { // 空库：升级为完整同步，先把历史拉齐
		t.Fatal(err)
	}
	src.delay.Store(int64(2800 * time.Millisecond)) // 只有要验证的极速同步这次才慢
	ctx, id, err := r.begin(t.Context(), fastSyncKind)
	if err != nil {
		t.Fatal(err)
	}
	status := r.runSyncFast(ctx, id, true)
	if jobLogContains(status, "自动升级为完整同步") {
		t.Fatalf("第二次应是极速同步：%+v", status.Log)
	}
	if status.State != "done" || len(status.FailedMetrics) != 0 {
		t.Fatalf("两融在滞后指标阶段取到，不算部分失败：%s %v %v", status.State, status.FailedMetrics, status.Log)
	}
}

func TestMergeCoreResult(t *testing.T) {
	cases := []struct{ state, detail, lagState, lagDetail, wantState, wantDetail string }{
		{"done", "5 个指标同步完成", "done", "2 个指标同步完成", "done", "5 个指标同步完成"},
		{"done", "5 个指标同步完成", "failed", "全部失败：两融融资买入额, A股总流通市值", "partial", "部分失败：两融融资买入额, A股总流通市值"},
		{"partial", "部分失败：中国10年期国债收益率", "partial", "部分失败：两融融资买入额", "partial", "部分失败：中国10年期国债收益率, 两融融资买入额"},
		{"partial", "部分失败：中国10年期国债收益率", "done", "", "partial", "部分失败：中国10年期国债收益率"},
	}
	for _, c := range cases {
		if s, d := mergeCoreResult(c.state, c.detail, c.lagState, c.lagDetail); s != c.wantState || d != c.wantDetail {
			t.Errorf("%+v → %s %q", c, s, d)
		}
	}
}

func TestFastSyncFailureReason(t *testing.T) {
	now := at("2026-12-30", "18:00")
	r, st, src := newFastSyncRunner(t, now, now.AddDate(-3, 0, 0))
	r.peFallback = func(context.Context, time.Time, time.Time, time.Time) ([]ds.Point, error) {
		return nil, errors.New("unavailable")
	}
	src.peErr = errors.New("private-detail: context deadline exceeded")
	status, err := r.RunSyncFast(t.Context())
	if err != nil || status.State != "partial" {
		t.Fatalf("status: %+v %v", status, err)
	}
	jobs, err := st.RecentJobs(t.Context(), 1)
	if err != nil || len(jobs) != 1 || !strings.Contains(jobs[0].Detail, "市盈率(TTM) · 长时间无响应（超时）") || strings.Contains(jobs[0].Detail, "private-detail") {
		t.Fatalf("任务摘要只保留市盈率请求的失败类别：%+v %v", jobs, err)
	}
}
