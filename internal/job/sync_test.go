package job

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
	_ "market-thermometer/internal/strategy/thermometer"
)

type blockedIndexSource struct {
	mu   sync.Mutex // “只同步核心指标”并发拉取各指标
	from map[ds.MetricID]time.Time
}

func (s *blockedIndexSource) Name() string { return "test-sync-index" }

func (s *blockedIndexSource) Provides() []ds.MetricID {
	return []ds.MetricID{ds.CNHS300Close, ds.CNHS300PE, ds.CNHS300TRClose}
}

func (s *blockedIndexSource) Fetch(_ context.Context, id ds.MetricID, from, _ time.Time) ([]ds.Point, error) {
	s.mu.Lock()
	s.from[id] = from
	s.mu.Unlock()
	return nil, &ds.HTTPError{Status: 403}
}

func TestCoreSyncIndexFallbacks(t *testing.T) {
	ctx := t.Context()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "core.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	for _, seed := range []struct {
		metric ds.MetricID
		point  ds.Point
	}{
		{ds.CNHS300Close, ds.Point{Date: "2026-11-27", Value: 4000}},
		{ds.CNHS300PE, ds.Point{Date: "2026-11-26", Value: 12}},
		{ds.CNHS300TRClose, ds.Point{Date: "2026-11-27", Value: 8000}},
	} {
		if _, err := st.UpsertPoints(ctx, seed.metric, "csindex", []ds.Point{seed.point}, now); err != nil {
			t.Fatal(err)
		}
	}
	src := &blockedIndexSource{from: map[ds.MetricID]time.Time{}}
	ds.Register(src.Name(), func(ds.Env) (ds.Source, error) { return src, nil })
	t.Cleanup(func() { ds.Unregister(src.Name()) })
	hub, err := ds.NewHub(ds.Env{}, []string{src.Name()}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	r := NewRunner(st, hub, market.CN, now.AddDate(-1, 0, 0))
	r.now = func() time.Time { return now }
	r.peFallback = func(context.Context, time.Time, time.Time, time.Time) ([]ds.Point, error) {
		return []ds.Point{{Date: "2026-11-30", Value: 13}}, nil
	}
	r.indexFallback = func(context.Context, string, bool, time.Time, time.Time, time.Time) (string, []ds.IndexDailyBar, error) {
		return "tencent", []ds.IndexDailyBar{{Date: "2026-11-30", Close: 4100}}, nil
	}
	_, id, err := r.begin(t.Context(), "sync-core")
	if err != nil {
		t.Fatal(err)
	}
	r.runSync(ctx, id, false, true)
	status := r.Current()
	if status.State != "done" || !src.from[ds.CNHS300Close].Equal(src.from[ds.CNHS300PE]) {
		t.Fatalf("status: %+v, ranges: %+v", status, src.from)
	}
	for _, item := range []struct {
		metric ds.MetricID
		source string
		value  float64
	}{
		{ds.CNHS300Close, "tencent", 4100},
		{ds.CNHS300PE, ds.HS300PEFallbackSource, 13},
		{ds.CNHS300TRClose, ds.HS300TREstimatedSource, 8200},
	} {
		rows, err := st.Series(ctx, item.metric, item.source, "2026-11-30", "2026-11-30")
		if err != nil || len(rows) != 1 || rows[0].Value != item.value {
			t.Fatalf("%s/%s: %v (%v)", item.metric, item.source, rows, err)
		}
	}
	if rows, err := st.Series(ctx, ds.CNHS300Close, src.Name(), "", ""); err != nil || len(rows) != 0 {
		t.Fatalf("fallback data was attributed to the primary source: %v (%v)", rows, err)
	}
	active, err := st.ActiveParams(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	days, err := st.Scores(ctx, market.CN.ID, active.Version(), "2026-11-30", "2026-11-30")
	if err != nil || len(days) != 1 || days[0].Date != "2026-11-30" {
		t.Fatalf("today's score: %v, %v", days, err)
	}
}
