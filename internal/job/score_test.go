package job

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	_ "market-thermometer/internal/datasource/csindex"
	"market-thermometer/internal/engine"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

type historicalMetricSource string

func (s historicalMetricSource) Name() string { return string(s) }

func (s historicalMetricSource) Provides() []ds.MetricID { return []ds.MetricID{ds.CNHS300Close} }

func (s historicalMetricSource) Fetch(context.Context, ds.MetricID, time.Time, time.Time) ([]ds.Point, error) {
	panic("reading local history must not fetch data")
}

func TestLoadDaysMergesLongHistoryAndFallbackTail(t *testing.T) {
	ctx := t.Context()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "history.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })

	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	var history, tail []ds.Point
	for date := time.Date(2014, 1, 1, 0, 0, 0, 0, time.UTC); !date.After(now); date = date.AddDate(0, 0, 1) {
		if date.Weekday() == time.Saturday || date.Weekday() == time.Sunday {
			continue
		}
		d := date.Format(time.DateOnly)
		if d <= "2026-11-27" {
			history = append(history, ds.Point{Date: d, Value: 4000})
		}
		if d >= "2026-11-20" {
			tail = append(tail, ds.Point{Date: d, Value: 4100})
		}
	}
	for source, points := range map[string][]ds.Point{"csindex": history, "tencent": tail} {
		if _, err := st.UpsertPoints(ctx, ds.CNHS300Close, source, points, now); err != nil {
			t.Fatal(err)
		}
	}
	ds.Register("tencent", func(ds.Env) (ds.Source, error) { return historicalMetricSource("tencent"), nil })
	t.Cleanup(func() { ds.Unregister("tencent") })
	for _, tc := range []struct {
		name    string
		route   []string
		primary string
		overlap float64
	}{
		{"routed primary", []string{"csindex", "tencent"}, "csindex", 4000},
		{"no route", nil, "csindex", 4000},
		{"only fallback routed", []string{"tencent"}, "tencent", 4100},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hub, err := ds.NewHub(ds.Env{}, []string{"csindex", "tencent"}, map[string][]string{string(ds.CNHS300Close): tc.route}, nil)
			if err != nil {
				t.Fatal(err)
			}
			days, sources, err := LoadDays(ctx, st, hub, market.CN, engine.DefaultParams())
			if err != nil {
				t.Fatal(err)
			}
			if len(days) != len(history)+2 {
				t.Fatalf("got %d trading days, want %d", len(days), len(history)+2)
			}
			for i, point := range history {
				value := point.Value
				if point.Date >= tail[0].Date {
					value = tc.overlap
				}
				if days[i].Date != point.Date || days[i].Close != value {
					t.Fatalf("day %d = %s %.0f, want %s %.0f", i, days[i].Date, days[i].Close, point.Date, value)
				}
			}
			for i, date := range []string{"2026-11-30", "2026-12-01"} {
				if day := days[len(history)+i]; day.Date != date || day.Close != 4100 {
					t.Fatalf("unexpected fallback day: %s %.0f", day.Date, day.Close)
				}
			}
			if sources[market.RoleClose] != tc.primary {
				t.Fatalf("unexpected primary source: %v", sources)
			}
		})
	}
}

func TestMetricSeriesUsesDeterministicOrderForUnlistedSources(t *testing.T) {
	ctx := t.Context()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "priority.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	metric := ds.CNCSIAllAmount
	for src, value := range map[string]float64{"ext-z": 10, "ext-a": 20} {
		if _, err := st.UpsertPoints(ctx, metric, src, []ds.Point{{Date: "2026-12-01", Value: value}}, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	cov, err := st.Coverage(ctx)
	if err != nil {
		t.Fatal(err)
	}
	points, source, err := loadMetricSeries(ctx, st, metric, nil, cov)
	if err != nil || source != "ext-a" || len(points) != 1 || points[0].Value != 20 {
		t.Fatalf("got %v from %q (%v)", points, source, err)
	}
}
