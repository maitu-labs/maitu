package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/datasource/csindex"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

func TestRadar403PreservesLastSuccessfulSnapshot(t *testing.T) {
	_, st := newTestServerStore(t)
	now := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	s := &Server{store: st, now: func() time.Time { return now }}
	var calls atomic.Int32
	blocked := false
	primary := func(ctx context.Context, code string, from, to time.Time) ([]csindex.Row, error) {
		calls.Add(1)
		if blocked {
			return nil, &ds.HTTPError{Status: 403}
		}
		return []csindex.Row{{Date: to.Format(time.DateOnly), Close: new(100.0), PE: new(12.0)}}, nil
	}
	noFallback := func(context.Context, string, time.Time, time.Time) (string, []ds.IndexDailyBar, error) {
		return "", nil, errors.New("offline")
	}
	first := requestRadar(t, s, primary, noFallback, true)
	if first.Stale || countRadarItems(first) != len(radarIndices) {
		t.Fatalf("first response: %+v", first)
	}
	blocked = true
	now = now.Add(time.Minute)
	old := requestRadar(t, s, primary, noFallback, true)
	if !old.Stale || !old.AsOf.Equal(first.AsOf) || countRadarItems(old) != len(radarIndices) {
		t.Fatalf("cached response during 403: %+v", old)
	}
	requestRadar(t, s, primary, noFallback, true)
	if got := calls.Load(); got != 2*int32(len(radarIndices)) {
		t.Fatalf("force refresh exceeded failure cooldown: %d requests", got)
	}
	now = now.Add(2 * time.Minute)
	blocked = false
	if got := requestRadar(t, s, primary, noFallback, true); got.Stale || !got.AsOf.Equal(now) {
		t.Fatalf("recovered response: %+v", got)
	}
}

func TestRadarPriceFallbackAndPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.db")
	st, err := storetest.Open(t, path, store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	now := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	s := &Server{store: st, now: func() time.Time { return now }}
	const peDate = "2026-11-27"
	if _, err := st.UpsertPoints(t.Context(), radarMetric("000905", "pe"), "csindex", []ds.Point{{Date: peDate, Value: 15}}, now); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	denied := func(context.Context, string, time.Time, time.Time) ([]csindex.Row, error) {
		calls.Add(1)
		return nil, &ds.HTTPError{Status: 403}
	}
	fallback := func(_ context.Context, code string, _, to time.Time) (string, []ds.IndexDailyBar, error) {
		if code != "000905" {
			return "", nil, fmt.Errorf("offline: %s", code)
		}
		var bars []ds.IndexDailyBar
		for i := range 252 {
			bars = append(bars, ds.IndexDailyBar{Date: to.AddDate(0, 0, i-251).Format(time.DateOnly), Close: 100 + float64(i)})
		}
		return "tencent", bars, nil
	}
	resp := requestRadar(t, s, denied, fallback, true)
	item := resp.Items[2]
	if !resp.Sufficient || resp.Reason != "" {
		t.Fatalf("有一个指数取到 PE 时估值雷达应可用：%+v", resp.Sufficiency)
	}
	if !resp.Stale || countRadarItems(resp) != 1 || item.Close != 351 || item.MA200Dist == nil || item.Ret250D == nil || item.PE == nil || *item.PE != 15 || item.PEDate != peDate {
		t.Fatalf("price-only fallback with local PE: %+v", item)
	}
	if !s.radarState.expires.Equal(now.Add(5 * time.Minute)) {
		t.Fatalf("degraded TTL: %v", s.radarState.expires.Sub(now))
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st, err = store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	s = &Server{store: st, now: func() time.Time { return now }}
	resp = requestRadar(t, s, denied, fallback, false)
	if got := resp.Items[2]; !resp.Stale || got.Close != item.Close || got.PEDate != peDate || calls.Load() != int32(len(radarIndices)) {
		t.Fatalf("persisted response: %+v, %d upstream requests", got, calls.Load())
	}
}

// 刚重启时先给本地缓存：响应要带上应到的交易日（跳过周末），页面才知道哪几行是旧的、在点位旁写日期。
func TestRadarReportsExpectedSession(t *testing.T) {
	_, st := newTestServerStore(t)
	now := time.Date(2026, 12, 26, 0, 36, 0, 0, ds.Shanghai) // 周六
	s := &Server{store: st, now: func() time.Time { return now }}
	old := missingRadar(now, "fixture")
	old.Items[0].Error, old.Items[0].Close, old.Items[0].Date = "", 100, "2026-12-22"
	s.radarState.snapshot, s.radarState.expires = &old, now.Add(100*time.Hour)
	if resp := requestRadar(t, s, nil, nil, false); resp.Expected != "2026-12-25" || resp.Items[0].Date != "2026-12-22" {
		t.Fatalf("expected %q item %+v", resp.Expected, resp.Items[0])
	}
	now = time.Date(2026, 12, 28, 16, 0, 0, 0, ds.Shanghai) // 快照没换，但又收了一天
	if resp := requestRadar(t, s, nil, nil, false); resp.Expected != "2026-12-28" {
		t.Fatalf("应按请求时刻算：%q", resp.Expected)
	}
}

func TestRadarDoesNotCacheEmptySnapshot(t *testing.T) {
	_, st := newTestServerStore(t)
	s := &Server{store: st, now: time.Now}
	primary := func(context.Context, string, time.Time, time.Time) ([]csindex.Row, error) {
		return nil, &ds.HTTPError{Status: 403}
	}
	fallback := func(context.Context, string, time.Time, time.Time) (string, []ds.IndexDailyBar, error) {
		return "", nil, errors.New("offline")
	}
	resp := requestRadar(t, s, primary, fallback, true)
	if !resp.Stale || countRadarItems(resp) != 0 || s.radarState.snapshot != nil {
		t.Fatalf("empty response was cached: %+v", resp)
	}
	// 一个 PE 都没取到：明确告诉前端数据不足，而不是 6 行“暂不可用”。
	if resp.Sufficient || !strings.Contains(resp.Reason, "市盈率") {
		t.Fatalf("all-missing radar should be insufficient: %+v", resp.Sufficiency)
	}
}

type radarTransport func(*http.Request) (*http.Response, error)

func (f radarTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestRadarPerfCacheHitSkipsPacing(t *testing.T) {
	s := &Server{}
	var calls atomic.Int32
	client := &http.Client{Transport: radarTransport(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		if got := r.URL.Query().Get("endDate"); got != "20261201" {
			return nil, fmt.Errorf("unexpected exclusive end date %s", got)
		}
		body := `{"code":"200","data":[{"tradeDate":"20261130","close":4200,"peg":12}]}`
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	from := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	to := from.AddDate(0, 0, 29)
	if rows, err := s.fetchRadarPerf(t.Context(), client, "000300", from, to); err != nil || len(rows) != 1 {
		t.Fatalf("prime PE cache: %v, %v", rows, err)
	}
	// 占用当前限速槽，使下一次实际请求必须等待至少约 450ms。
	if err := ds.PaceCSIndex(t.Context()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	if rows, err := s.fetchRadarPerf(ctx, client, "000300", from, to); err != nil || len(rows) != 1 || calls.Load() != 1 {
		t.Fatalf("cached radar result: %v, %v, %d upstream calls", rows, err, calls.Load())
	}
}

func TestRadarServesStaleSnapshotDuringSingleRefresh(t *testing.T) {
	_, st := newTestServerStore(t)
	now := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	s := &Server{store: st, now: func() time.Time { return now }}
	old := missingRadar(now.Add(-2*time.Hour), "fixture")
	old.Items[0].Error, old.Items[0].Close = "", 100
	s.radarState.snapshot, s.radarState.expires = &old, now.Add(-time.Hour)
	entered := make(chan struct{}, len(radarIndices))
	release := make(chan struct{})
	var calls atomic.Int32
	primary := func(ctx context.Context, _ string, _, to time.Time) ([]csindex.Row, error) {
		calls.Add(1)
		entered <- struct{}{}
		select {
		case <-release:
			return []csindex.Row{{Date: to.Format(time.DateOnly), Close: new(200.0)}}, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	defer func() {
		close(release)
		s.radarState.mu.Lock()
		refresh := s.radarState.refresh
		s.radarState.mu.Unlock()
		if refresh != nil {
			<-refresh.done
		}
	}()
	requestWithoutWaiting := func(path string) {
		t.Helper()
		reply := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			w := httptest.NewRecorder()
			s.serveRadar(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil), primary, nil)
			reply <- w
		}()
		select {
		case w := <-reply:
			var resp radarResp
			if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil || !resp.Stale || !resp.AsOf.Equal(old.AsOf) {
				t.Fatalf("expected the old snapshot: %s (%v)", w.Body.String(), err)
			}
		case <-time.After(time.Second):
			t.Fatal("snapshot request blocked on upstream refresh")
		}
	}
	requestWithoutWaiting("/api/radar")
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("refresh did not start")
	}
	requestWithoutWaiting("/api/radar?refresh=1")
	if got := calls.Load(); got > 2 {
		t.Fatalf("overlapping client started duplicate refresh: %d calls", got)
	}
}

func requestRadar(t *testing.T, s *Server, primary radarPerfFetcher, fallback radarPriceFetcher, force bool) radarResp {
	t.Helper()
	path := "/api/radar"
	if force {
		path += "?refresh=1"
	}
	w := httptest.NewRecorder()
	s.serveRadar(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil), primary, fallback)
	var resp radarResp
	if err := json.Unmarshal(w.Body.Bytes(), &resp); w.Code != http.StatusOK || err != nil {
		t.Fatalf("radar: %d %s (%v)", w.Code, w.Body.String(), err)
	}
	return resp
}
