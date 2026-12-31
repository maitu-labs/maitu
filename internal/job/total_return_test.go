package job

import (
	"context"
	"fmt"
	"io"
	"net/http"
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

type trTransport func(*http.Request) (*http.Response, error)

func (f trTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestTotalReturnBackfillAndRetry(t *testing.T) {
	ctx := t.Context()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "tr.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Date(2026, 12, 25, 21, 0, 0, 0, ds.Shanghai)
	dates := []string{"2005-04-08", "2016-12-09", "2026-12-24", "2026-12-25"}
	var price []ds.Point
	for _, d := range dates {
		price = append(price, ds.Point{Date: d, Value: 100})
	}
	save := func(m ds.MetricID, src string, rows []ds.Point) {
		t.Helper()
		if _, err := st.UpsertPoints(ctx, m, src, rows, now); err != nil {
			t.Fatal(err)
		}
	}
	var calls atomic.Int32
	var r *Runner
	client := &http.Client{Transport: trTransport(func(req *http.Request) (*http.Response, error) {
		q := req.URL.Query()
		n := calls.Add(1)
		want := []struct{ from, end, progress string }{
			{"20050408", "20070408", "已补 0 / 2 段"},
			{"20250408", "20261225", "已补 1 / 2 段"},
			{"20261224", "20261225", "已补 1 / 2 段"},
		}
		if n > int32(len(want)) || q.Get("indexCode") != "H00300" || q.Get("startDate") != want[n-1].from || q.Get("endDate") != want[n-1].end || !strings.Contains(r.TotalReturnProgress().Message, want[n-1].progress) {
			return nil, fmt.Errorf("unexpected request %d: %v %+v", n, q, r.TotalReturnProgress())
		}
		if n == 2 {
			// 下一段请求发出前必须已经提交第一段。第一段响应越界的点不能混进来。
			c, err := st.HS300TotalReturnCoverage(ctx)
			if err != nil || c.Real != 3 || c.GapFrom != dates[2] {
				t.Errorf("first segment not committed: %+v %v", c, err)
			}
			return &http.Response{StatusCode: 403, Body: http.NoBody}, nil
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"code":"200","data":[{"tradeDate":"20050408","close":200},{"tradeDate":"20161209","close":210},{"tradeDate":"20261224","close":220}]}`))}, nil
	})}
	hub, err := ds.NewHub(ds.Env{HTTP: client, Now: func() time.Time { return now }}, []string{"csindex"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	newRunner := func() *Runner {
		r := NewRunner(st, hub, market.CN, now.AddDate(-3, 0, 0))
		r.now = func() time.Time { return now }
		return r
	}
	r = newRunner()
	if err := r.fillTotalReturn(ctx); err != nil || calls.Load() != 0 {
		t.Fatal("must wait for price calendar")
	}
	save(ds.CNHS300Close, "tdx", price)
	save(ds.CNHS300TRClose, ds.HS300TREstimatedSource, price)
	save(ds.CNHS300TRClose, "csindex", []ds.Point{price[1], price[3]})
	if err := r.syncCoreTotalReturn(ctx, coreParallel); err == nil || calls.Load() != 2 || !strings.Contains(r.TotalReturnProgress().Message, "已补 1 / 2 段") {
		t.Fatalf("blocked %v, calls %d", err, calls.Load())
	}
	r = newRunner()
	if err := r.fillTotalReturn(ctx); err != nil || calls.Load() != 2 || r.TotalReturnProgress().RetryAt.IsZero() || !strings.Contains(r.TotalReturnProgress().Message, "已补 1 / 2 段") {
		t.Fatalf("restart ignored backoff: %v %+v", err, r.TotalReturnProgress())
	}
	now = now.Add(5 * time.Minute)
	// 重启后仅靠后台启动自检触发，不手点同步。完成后同一次写入唤醒选股和多因子。
	var changed atomic.Int32
	updated := make(chan struct{}, 1)
	r.OnTotalReturnUpdated(func(context.Context) { changed.Add(1); updated <- struct{}{} })
	worker, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); r.RunTotalReturnHistory(worker) }()
	defer func() { cancel(); <-done }()
	select {
	case <-updated:
	case <-time.After(15 * time.Second):
		t.Fatalf("startup did not fill: %+v", r.TotalReturnProgress())
	}
	cancel()
	<-done
	c, err := st.HS300TotalReturnCoverage(ctx)
	if err != nil || c.Real != 4 || c.Required != 4 || c.GapFrom != "" || c.Estimated != dates[3] || r.TotalReturnProgress().Message != "" || len(r.tr.changed) != 1 || changed.Load() != 1 {
		t.Fatalf("after fill: %+v %+v %v", c, r.TotalReturnProgress(), err)
	}
	if err := r.fillTotalReturn(ctx); err != nil || calls.Load() != 3 || changed.Load() != 1 {
		t.Fatalf("repeated request %v %d", err, calls.Load())
	}
}

func TestSeparateBenchmarkGaps(t *testing.T) {
	_, st, _, spec := presetResumeFixture(t)
	ctx := t.Context()
	now := time.Now()
	hub, err := ds.NewHub(ds.Env{}, []string{"csindex"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	r := NewRunner(st, hub, market.CN, now)
	old := PresetBacktest{From: spec.From, To: spec.To, Eligible: 12}
	if err := old.fillDays(ctx, st, map[[2]string]int{}); err != nil || old.Days < 250 {
		t.Fatalf("从交易日历补回旧摘要的天数 %d, %v", old.Days, err)
	}
	if _, err := st.UpsertPoints(ctx, ds.CNHS300Close, "fixture", []ds.Point{{Date: "2022-12-30", Value: 100}, {Date: "2025-01-02", Value: 110}}, now); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveJSON(ctx, trRetryKey, trRetry{Next: now.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if err := r.fillTotalReturn(ctx); err != nil {
		t.Fatal(err)
	}
	p, err := r.BacktestBenchmark(ctx)
	if err != nil {
		t.Fatal(err)
	}
	p.FullDay = ""
	if p.For(spec.From, spec.To) != "" || p.For("2022-12-30", "2022-12-30") == "" || p.For("2025-01-02", "") == "" {
		t.Fatalf("两端缺口之间的完整区间不应等待：%+v", p)
	}
	p.FullDay = spec.To
	p.Gaps = append([][2]string{{"1999-01-04", "1999-01-04"}}, p.Gaps...)
	if gap := p.ForScreener(); !strings.Contains(gap, "2022-12-30") {
		t.Fatalf("按实际截止日前推三年应报区间内缺口 %q", gap)
	}
	p.Gaps = append(p.Gaps[:1], p.Gaps[2:]...)
	if gap := p.ForScreener(); gap != "" {
		t.Fatalf("选股回测被首尾区间外缺口阻塞 %s", gap)
	}
	p.Gaps = [][2]string{{"2022-12-30", "2022-12-30"}, {"2025-01-02", "2025-01-02"}}
	if p.For(spec.From, "") != "" || !strings.Contains(p.For("2022-12-30", ""), "2022-12-30") {
		t.Fatal("应先裁掉尚未齐全的尾段，区间内缺值要给出日期")
	}
}

func TestTotalReturnWaitsForToday(t *testing.T) {
	ctx := t.Context()
	now := at("2026-12-29", "17:30")
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "today.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	pts := []ds.Point{{Date: "2026-12-28", Value: 100}, {Date: "2026-12-29", Value: 101}}
	if _, err := st.UpsertPoints(ctx, ds.CNHS300Close, "tdx", pts, now); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertPoints(ctx, ds.CNHS300TRClose, "csindex", pts[:1], now); err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Transport: trTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"code":"200","data":[]}`))}, nil
	})}
	hub, err := ds.NewHub(ds.Env{HTTP: client, Now: func() time.Time { return now }}, []string{"csindex"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	r := NewRunner(st, hub, market.CN, now.AddDate(-3, 0, 0))
	r.now = func() time.Time { return now }
	if err := r.fillTotalReturn(ctx); err != nil {
		t.Fatalf("只缺当日实值应等待公布：%v", err)
	}
	p := r.TotalReturnProgress()
	if !p.RetryAt.Equal(now.Add(5*time.Minute)) || !strings.Contains(p.Message, "等待") || DomainError(ctx, st, CoreHealthDomainKey(ds.CNHS300TRClose), "") != nil {
		t.Fatalf("公布前状态：%+v", p)
	}
	now = at("2026-12-29", "22:00")
	if err := r.fillTotalReturn(ctx); err == nil || r.TotalReturnProgress().Pending {
		t.Fatalf("截止时仍无实值不能再按等待公布处理：%v", err)
	}
}
