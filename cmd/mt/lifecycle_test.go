package main

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

// M5：serve 关停时信号处理与 defer 会并发调用 shutdownBackground；两次调用都要等到后台写库全部结束
// 才返回，之后关库不会再有写入。
func TestShutdownBackgroundWaitsForWritesBeforeStoreClose(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "serve-shutdown.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	closed := false
	t.Cleanup(func() {
		if !closed {
			st.Close()
		}
	})
	a := &app{store: st, runner: job.NewRunner(st, nil, market.CN, time.Now())}
	old := backgroundShutdownTimeout
	backgroundShutdownTimeout = 5 * time.Second
	t.Cleanup(func() { backgroundShutdownTimeout = old })

	var writes atomic.Int64
	started := make(chan struct{})
	a.runner.Go(func(ctx context.Context) {
		close(started)
		for i := 0; ctx.Err() == nil; i++ {
			if st.SetSetting(ctx, "serve.shutdown.test", fmt.Sprint(i)) == nil {
				writes.Add(1)
			}
			time.Sleep(2 * time.Millisecond)
		}
		time.Sleep(30 * time.Millisecond) // 收尾写库
		if err := st.SetSetting(context.Background(), "serve.shutdown.test", "final"); err != nil {
			t.Errorf("final write: %v", err)
			return
		}
		writes.Add(1)
	})
	<-started

	var callers sync.WaitGroup
	for range 2 {
		callers.Go(func() {
			a.shutdownBackground()
			if v, err := st.Setting(context.Background(), "serve.shutdown.test"); err != nil || v != "final" {
				t.Errorf("shutdownBackground returned before the final write: %q %v", v, err)
			}
		})
	}
	callers.Wait()
	after := writes.Load()
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	closed = true
	time.Sleep(50 * time.Millisecond)
	if got := writes.Load(); got != after {
		t.Fatalf("writes after shutdown: %d -> %d", after, got)
	}
	if a.runner.Go(func(context.Context) { t.Error("must not start after shutdown") }) {
		t.Fatal("runner.Go after shutdown must return false")
	}
}
