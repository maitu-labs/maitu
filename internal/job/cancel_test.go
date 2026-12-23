package job

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

type blockedStockSync struct {
	ready, canceled, release chan struct{}
}

func (*blockedStockSync) Name() string { return "test" }
func (*blockedStockSync) ListStocks(context.Context) ([]ds.Stock, error) {
	return []ds.Stock{{Code: "600001", Kind: ds.KindStock}, {Code: "600002", Kind: ds.KindStock}}, nil
}
func (s *blockedStockSync) Bars(ctx context.Context, code, _, _ string) ([]ds.StockBar, error) {
	if code == "600002" {
		close(s.ready)
		<-ctx.Done()
		close(s.canceled)
		<-s.release
		return nil, ctx.Err()
	}
	return []ds.StockBar{{Date: "2026-11-30", Close: 10.0, Mult: 1}}, nil
}

func TestCancelStockSyncWaitsForWorkerAndDropsPendingWrites(t *testing.T) {
	ctx := t.Context()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "cancel.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	hub, _ := ds.NewHub(ds.Env{}, nil, nil, nil)
	r := NewRunner(st, hub, market.CN, time.Now())
	r.now = func() time.Time { return time.Date(2026, 12, 1, 11, 0, 0, 0, ds.Shanghai) }
	src := &blockedStockSync{ready: make(chan struct{}), canceled: make(chan struct{}), release: make(chan struct{})}
	r.SetStocks([]ds.StockSource{src}, 1)
	status, err := r.StartSyncStocks()
	if err != nil || !status.Cancelable {
		t.Fatalf("status=%+v err=%v", status, err)
	}
	released := false
	t.Cleanup(func() {
		_ = r.Cancel(status.ID)
		if !released {
			close(src.release)
		}
	})
	select {
	case <-src.ready:
	case <-time.After(2 * time.Second):
		t.Fatal("sync did not reach the blocked request")
	}
	if err := r.Cancel(status.ID + 1); !errors.Is(err, ErrJobNotRunning) {
		t.Fatalf("wrong id: %v", err)
	}
	if err := r.Cancel(status.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-src.canceled:
	case <-time.After(time.Second):
		t.Fatal("cancel did not reach the data source")
	}
	if current := r.Current(); !current.CancelRequested || current.State != "running" || current.Cancelable {
		t.Fatalf("before worker exits: %+v", current)
	}
	if _, err := r.StartSyncFast(); !errors.Is(err, ErrBusy) {
		t.Fatalf("released before worker exit: %v", err)
	}
	close(src.release)
	released = true
	for deadline := time.Now().Add(2 * time.Second); r.Current().State == "running" && time.Now().Before(deadline); {
		time.Sleep(5 * time.Millisecond)
	}
	if current := r.Current(); current.State != "canceled" || current.FinishedAt.IsZero() {
		t.Fatalf("final state: %+v", current)
	}
	if bars, err := st.StockBars(ctx, "600001", ""); err != nil || len(bars) != 0 {
		t.Fatalf("uncommitted bars survived: %+v err=%v", bars, err)
	}
	if recent, err := st.RecentJobs(ctx, 2); err != nil || len(recent) != 1 || recent[0].Status != "canceled" {
		t.Fatalf("recent=%+v err=%v", recent, err)
	}
	if err := st.SaveStockBars(ctx, "test", map[string][]ds.StockBar{"600001": {{Date: "2026-11-30", Close: 10, Mult: 1}}}); err != nil {
		t.Fatal(err)
	}
	if _, nextID, err := r.begin(ctx, "next-test-job"); err != nil || nextID == status.ID {
		t.Fatalf("could not acquire queue after cancel: %d %v", nextID, err)
	} else {
		r.finish(nextID, "done", "ok")
	}
}

func TestJobETAResetsWithPhase(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "eta.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	r := NewRunner(st, nil, market.CN, time.Now())
	now := time.Now()
	r.now = func() time.Time { return now }
	_, id, err := r.begin(t.Context(), "test")
	if err != nil {
		t.Fatal(err)
	}
	defer r.finish(id, "done", "ok")
	r.update(func(s *Status) { s.Phase, s.Total = "core", 10 })
	now = now.Add(20 * time.Second)
	r.update(func(s *Status) { s.Done = 4 })
	if got := r.Current().EtaSec; got != 30 {
		t.Fatalf("ETA=%d", got)
	}
	r.update(func(s *Status) { s.Phase, s.Total, s.Done = "stocks", 50, 0 })
	if got := r.Current().EtaSec; got != 0 {
		t.Fatalf("stale ETA in next phase=%d", got)
	}
}

type batchTestStockSource struct {
	batchCalls, singleCalls int
	unsupported             bool
}

func (*batchTestStockSource) Name() string { return "test-batch" }
func (*batchTestStockSource) ListStocks(context.Context) ([]ds.Stock, error) {
	return nil, ds.ErrNotSupported
}
func (s *batchTestStockSource) BarsBatch(_ context.Context, requests []ds.StockBarRequest, to string) (map[string][]ds.StockBar, error) {
	s.batchCalls++
	if s.unsupported {
		return nil, ds.ErrNotSupported
	}
	out := make(map[string][]ds.StockBar, len(requests))
	for _, r := range requests[1:] {
		out[r.Code] = []ds.StockBar{{Date: to, Close: 20, Mult: 1}}
	}
	return out, nil
}
func (s *batchTestStockSource) Bars(context.Context, string, string, string) ([]ds.StockBar, error) {
	s.singleCalls++
	return []ds.StockBar{{Date: "2026-11-30", Close: 10, Mult: 1}}, nil
}

func TestStockBatchAndSingleFallback(t *testing.T) {
	for _, unsupported := range []bool{false, true} {
		t.Run(fmt.Sprint(unsupported), func(t *testing.T) {
			ctx := t.Context()
			st, err := storetest.Open(t, filepath.Join(t.TempDir(), "batch.db"), store.Open)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { st.Close() })
			r := NewRunner(st, nil, market.CN, time.Now())
			r.now = func() time.Time { return time.Date(2026, 11, 30, 19, 0, 0, 0, ds.Shanghai) }
			src := &batchTestStockSource{unsupported: unsupported}
			r.SetStocks([]ds.StockSource{src}, 1)
			var tasks []stockBarTask
			for i := range 40 {
				tasks = append(tasks, stockBarTask{code: fmt.Sprintf("600%03d", i), kind: ds.KindStock, from: "2026-11-01"})
			}
			changed := false
			if err := r.syncStockTasks(ctx, ctx, tasks, &changed, false); err != nil || !changed {
				t.Fatalf("sync: %v changed=%v", err, changed)
			}
			wantSingles, wantLast := 1, 20.0
			if unsupported {
				wantSingles, wantLast = 40, 10
			}
			if src.batchCalls != 1 || src.singleCalls != wantSingles {
				t.Fatalf("calls batch=%d single=%d", src.batchCalls, src.singleCalls)
			}
			for code, want := range map[string]float64{"600000": 10, "600039": wantLast} {
				bars, err := st.StockBars(ctx, code, "")
				if err != nil || len(bars) != 1 || bars[0].Close != want {
					t.Fatalf("%s bars=%+v err=%v", code, bars, err)
				}
			}
		})
	}
}
