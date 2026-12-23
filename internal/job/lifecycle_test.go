package job

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

func TestNilLifecycleRunsUntracked(t *testing.T) {
	var l *Lifecycle
	done := make(chan struct{})
	if !l.Go(func(ctx context.Context) {
		if ctx.Err() != nil {
			t.Error("nil lifecycle ctx should never be canceled")
		}
		close(done)
	}) {
		t.Fatal("nil lifecycle must start the goroutine")
	}
	<-done
	if err := l.Shutdown(t.Context()); err != nil || l.Closing() {
		t.Fatalf("nil shutdown: %v closing=%v", err, l.Closing())
	}
}

func TestLifecycleShutdownTimesOutAndRejectsNewWork(t *testing.T) {
	l := NewLifecycle()
	release := make(chan struct{})
	l.Go(func(ctx context.Context) {
		<-ctx.Done()
		<-release // 模拟收尾很慢的 goroutine
	})
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if err := l.Shutdown(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("shutdown should time out while a goroutine is stuck: %v", err)
	}
	if l.Go(func(context.Context) { t.Error("must not start after shutdown") }) {
		t.Fatal("Go after shutdown must return false")
	}
	close(release)
	if err := l.Shutdown(t.Context()); err != nil {
		t.Fatalf("second shutdown: %v", err)
	}
}

// M5：Shutdown 取消正在运行的任务与经 Go 启动的后台循环，并等到它们（包括收尾写库）全部结束才返回；
// 返回之后不会再有写库操作，关库是安全的。-race 下由 WaitGroup 建立先后关系。
func TestRunnerShutdownWaitsForJobsAndBackgroundWrites(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "shutdown.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	closed := false
	t.Cleanup(func() {
		if !closed {
			st.Close()
		}
	})
	hub, _ := ds.NewHub(ds.Env{}, nil, nil, nil)
	r := NewRunner(st, hub, market.CN, time.Now())
	r.now = func() time.Time { return time.Date(2026, 12, 1, 11, 0, 0, 0, ds.Shanghai) }
	src := &blockedStockSync{ready: make(chan struct{}), canceled: make(chan struct{}), release: make(chan struct{})}
	r.SetStocks([]ds.StockSource{src}, 1)
	if _, err := r.StartSyncStocks(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-src.ready:
	case <-time.After(2 * time.Second):
		t.Fatal("job did not reach the blocked request")
	}

	var writes atomic.Int64
	loopStarted := make(chan struct{})
	if !r.Go(func(ctx context.Context) {
		close(loopStarted)
		for i := 0; ctx.Err() == nil; i++ {
			if err := st.SetSetting(ctx, "lifecycle.test", fmt.Sprint(i)); err == nil {
				writes.Add(1)
			}
			time.Sleep(2 * time.Millisecond)
		}
		// 收尾写库：ctx 已取消后仍要落盘的状态，Shutdown 必须等它写完。
		time.Sleep(30 * time.Millisecond)
		if err := st.SetSetting(context.Background(), "lifecycle.test", "final"); err != nil {
			t.Errorf("final write: %v", err)
			return
		}
		writes.Add(1)
	}) {
		t.Fatal("Go before shutdown must start")
	}
	<-loopStarted

	shutdownDone := make(chan error, 1)
	go func() { shutdownDone <- r.Shutdown(context.Background()) }()
	select {
	case <-src.canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("shutdown did not cancel the running job")
	}
	select {
	case err := <-shutdownDone:
		t.Fatalf("shutdown returned before the job finished: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	close(src.release)
	select {
	case err := <-shutdownDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown did not return after the job finished")
	}

	// 任务结束状态已在 Shutdown 返回前写入。
	if cur := r.Current(); cur.State != "canceled" || cur.FinishedAt.IsZero() {
		t.Fatalf("job state after shutdown: %+v", cur)
	}
	if v, err := st.Setting(context.Background(), "lifecycle.test"); err != nil || v != "final" {
		t.Fatalf("final write missing before shutdown returned: %q %v", v, err)
	}
	after := writes.Load()
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	closed = true
	time.Sleep(50 * time.Millisecond)
	if got := writes.Load(); got != after {
		t.Fatalf("writes after shutdown: %d -> %d", after, got)
	}

	// 关停后拒绝新任务与新 goroutine。
	if _, err := r.StartSyncFast(); !errors.Is(err, ErrShuttingDown) {
		t.Fatalf("start after shutdown: %v", err)
	}
	if r.Go(func(context.Context) { t.Error("must not run after shutdown") }) {
		t.Fatal("Go after shutdown must return false")
	}
}

// 零值 Runner（部分测试直接构造）不跟踪生命周期，begin/finish 仍然可用。
func TestZeroRunnerBeginFinishWithoutLifecycle(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "zero.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	r := &Runner{store: st, now: time.Now}
	ctx, id, err := r.begin(t.Context(), "zero")
	if err != nil {
		t.Fatal(err)
	}
	if ctx.Err() != nil {
		t.Fatal("job ctx canceled early")
	}
	if st := r.finish(id, "done", "ok"); st.State != "done" {
		t.Fatalf("finish: %+v", st)
	}
	if err := r.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
}
