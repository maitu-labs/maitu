package job

import (
	"path/filepath"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

func TestHS300HistoricalPESkipsUncalibratedFallback(t *testing.T) {
	ctx := t.Context()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "pe.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for source, points := range map[string][]ds.Point{
		"csindex":                {{Date: "2026-11-25", Value: 10}, {Date: "2026-11-27", Value: 12}},
		ds.HS300PEFallbackSource: {{Date: "2026-11-25", Value: 20}, {Date: "2026-11-26", Value: 50}, {Date: "2026-11-27", Value: 24}, {Date: "2026-11-30", Value: 26}},
	} {
		if _, err := st.UpsertPoints(ctx, ds.CNHS300PE, source, points, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	coverage, err := st.Coverage(ctx)
	if err != nil {
		t.Fatal(err)
	}
	official, _, err := LoadMetricRange(ctx, st, ds.CNHS300PE, []string{ds.HS300PEFallbackSource, "csindex"}, coverage, "", "")
	if err != nil || len(official) != 2 || official[0].Value != 10 || official[1].Value != 12 {
		t.Fatalf("official history %v: %v", official, err)
	}
	dates := []string{"2026-11-25", "2026-11-26", "2026-11-27", "2026-11-30", "2026-12-01", "2026-12-02", "2026-12-03", "2026-12-04", "2026-12-07"}
	fallback, err := readHS300PEFallback(ctx, st, dates)
	if err != nil {
		t.Fatal(err)
	}
	fallback = append(fallback, ds.Point{Date: "2026-12-07", Value: 30})
	estimates := hs300PEEstimates(official, fallback, dates)
	if len(estimates) != 1 || estimates["2026-11-30"] != 13 {
		t.Fatalf("expected only calibrated tail value 13, got %v", estimates)
	}
	if value, degraded, err := st.LatestHS300PEForDisplay(ctx, "2026-11-30"); err != nil || value.Value != 26 || !degraded {
		t.Fatalf("latest display should use raw estimate, got %v %v %v", value, degraded, err)
	}
	if value, degraded, err := st.LatestHS300PEForDisplay(ctx, "2026-11-27"); err != nil || value.Value != 12 || degraded {
		t.Fatalf("same-day display must prefer official PE, got %v %v %v", value, degraded, err)
	}
	if est := hs300PEEstimates(official, fallback[3:], dates); len(est) != 0 {
		t.Fatalf("used estimates without overlapping dates: %v", est)
	}
}
