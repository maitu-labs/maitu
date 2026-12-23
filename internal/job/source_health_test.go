package job

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

func findHealth(items []ds.SourceHealth, host string) (ds.SourceHealth, bool) {
	for _, item := range items {
		if item.Host == host {
			return item, true
		}
	}
	return ds.SourceHealth{}, false
}

func TestFlushSourceHealthPersistsDeltasOnce(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "health.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	const host = "flush-once.example.test"
	ds.RecordSourceHealth("https://"+host+"/a", 200, time.Millisecond, false)
	ds.RecordSourceHealth("https://"+host+"/b", 403, time.Millisecond, true)
	if err := FlushSourceHealth(t.Context(), st); err != nil {
		t.Fatal(err)
	}
	if err := FlushSourceHealth(t.Context(), st); err != nil {
		t.Fatal(err)
	}
	items, err := st.SourceHealth(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	got, ok := findHealth(items, host)
	if !ok || got.Requests != 2 || got.Successes != 1 || got.Forbidden != 1 || got.LastStatus != 403 {
		t.Fatalf("persisted health (a second flush must not double count): %+v", items)
	}
}

func TestRunSourceHealthFlushWritesOnShutdown(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "health.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	const host = "flush-shutdown.example.test"
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		RunSourceHealthFlush(ctx, st, time.Hour) // 周期很长：只能靠关停时的最后一次写库
	}()
	ds.RecordSourceHealth("https://"+host+"/a", 200, time.Millisecond, false)
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("flusher did not exit after cancel")
	}
	items, err := st.SourceHealth(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := findHealth(items, host); !ok || got.Requests != 1 {
		t.Fatalf("final flush missing: %+v", items)
	}
}
