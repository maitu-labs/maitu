package job

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

type snapshotStockSource struct {
	*fakeStocks
	listing chan struct{}
	resume  chan struct{}
}

func (f *snapshotStockSource) ListStocks(ctx context.Context) ([]ds.Stock, error) {
	close(f.listing)
	select {
	case <-f.resume:
		return f.fakeStocks.ListStocks(ctx)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestStockSyncKeepsSourcesAcrossReload(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "fixture.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	r := NewRunner(st, nil, market.CN, time.Date(2005, 1, 1, 0, 0, 0, 0, time.UTC))
	original := &snapshotStockSource{fakeStocks: &fakeStocks{dates: tradingDays(2), upTo: 2, calls: map[string]int{}}, listing: make(chan struct{}), resume: make(chan struct{})}
	replacement := &fakeStocks{dates: tradingDays(2), upTo: 2, bump: 5, calls: map[string]int{}}
	r.SetStocks([]ds.StockSource{original}, 1)
	jobCtx, id, err := r.begin(ctx, "snapshot-test")
	if err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() { result <- r.syncStocks(jobCtx) }()
	select {
	case <-original.listing:
	case <-ctx.Done():
		t.Fatal("stock sync did not reach its first data source")
	}
	r.SetStocks([]ds.StockSource{replacement}, 2)
	close(original.resume)
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	r.finish(id, "done", "snapshot-test")
	if original.calls["600000"] == 0 || replacement.calls["600000"] != 0 {
		t.Fatalf("source changed mid-job: original=%d replacement=%d", original.calls["600000"], replacement.calls["600000"])
	}
}
