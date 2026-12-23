package job

import (
	"path/filepath"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

func TestPMEvalCoverageChecksBothFeedsInTheSameWindow(t *testing.T) {
	ctx := t.Context()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "coverage.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	start := time.Date(2026, 11, 30, 15, 45, 0, 0, time.UTC)
	middle := start.Add(15 * time.Minute)
	end := middle.Add(15 * time.Minute)
	const series = "btc-up-or-down-15m"
	makeEvent := func(id string, from, to time.Time, settled bool) ds.PMEvent {
		winner := -1
		if settled {
			winner = 0
		}
		return ds.PMEvent{ID: id, Slug: id, Series: series, Start: from, End: to, Closed: settled,
			Markets: []ds.PMMarket{{ConditionID: id, Tokens: []string{id}, Start: from, End: to, Closed: settled, Winner: winner}}}
	}
	events := []ds.PMEvent{makeEvent("before", start.Add(-15*time.Minute), start, true),
		makeEvent("first", start, middle, true), makeEvent("second", middle, end, false)}
	if err := st.SavePMEvents(ctx, events, end); err != nil {
		t.Fatal(err)
	}
	first, err := st.PMBookKey(ctx, "first")
	if err != nil {
		t.Fatal(err)
	}
	second, err := st.PMBookKey(ctx, "second")
	if err != nil {
		t.Fatal(err)
	}
	bids := []ds.BookLevel{{Price: .49, Size: 10}}
	asks := []ds.BookLevel{{Price: .50, Size: 12}}
	books := []store.PMBookRow{
		{Key: first, T: start.UnixMilli(), Bids: bids, Asks: asks},
		{Key: first, T: start.Add(4 * time.Minute).UnixMilli(), Bids: bids, Asks: asks},
		{Key: first, T: start.Add(11 * time.Minute).UnixMilli(), Bids: bids, Asks: asks},
		{Key: second, T: middle.Add(-time.Second).UnixMilli(), Bids: bids, Asks: asks},
		{Key: second, T: middle.UnixMilli(), Asks: asks},
		{Key: second, T: end.UnixMilli(), Bids: bids, Asks: asks},
	}
	spots := []store.PMSpot{{Symbol: "BTCUSDT", T: start.Add(-time.Second).UnixMilli(), P: 90},
		{Symbol: "BTCUSDT", T: start.Add(time.Second).UnixMilli(), P: 91},
		{Symbol: "BTCUSDT", T: start.Add(4 * time.Second).UnixMilli(), P: 93},
		{Symbol: "BTCUSDT", T: end.UnixMilli(), P: 99}}
	if err := st.SavePMSnapshot(ctx, books, spots); err != nil {
		t.Fatal(err)
	}
	reports, err := PMEvalCoverage(ctx, st, []string{series}, start.UnixMilli(), end.UnixMilli())
	if err != nil || len(reports) != 1 {
		t.Fatalf("coverage: %+v, %v", reports, err)
	}
	r := reports[0]
	if r.Markets != 2 || r.WithBook != 1 || r.Resolved != 1 || r.MarketMillis != (30*time.Minute).Milliseconds() || r.BookMillis != (15*time.Minute).Milliseconds() {
		t.Fatalf("market coverage: %+v", r)
	}
	if r.BookSnapshots != 3 || r.BookMaxGapMs != (15*time.Minute).Milliseconds() {
		t.Fatalf("book coverage with a missing market: %+v", r)
	}
	if r.Spot.Samples != 2 || r.Spot.MaxGapMs != 3000 || r.SpotWindowGapMs != (30*time.Minute-4*time.Second).Milliseconds() {
		t.Fatalf("feed coverage: %+v", r)
	}
	firstMarket, err := PMEvalCoverage(ctx, st, []string{series}, start.UnixMilli(), middle.UnixMilli())
	if err != nil || len(firstMarket) != 1 || firstMarket[0].BookMaxGapMs != (7*time.Minute).Milliseconds() {
		t.Fatalf("gap inside a covered market: %+v, %v", firstMarket, err)
	}
}
