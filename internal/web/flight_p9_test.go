package web

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sync/singleflight"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

// ---- P9-A4：singleflight 取代持锁扫库，等待方可响应 ctx.Done() ----

func TestSharedLoadDetachesLeaderCancelAndReturnsOnWaiterCancel(t *testing.T) {
	var g singleflight.Group
	var runs atomic.Int32
	release := make(chan struct{})
	fn := func(ctx context.Context) (int, error) {
		runs.Add(1)
		select {
		case <-release:
			return 42, ctx.Err()
		case <-time.After(5 * time.Second):
			return 0, errors.New("timeout")
		}
	}
	leaderCtx, cancelLeader := context.WithCancel(context.Background())
	var leaderErr error
	var follower int
	var followerErr error
	var wg sync.WaitGroup
	wg.Go(func() { _, leaderErr = sharedLoad(leaderCtx, &Server{}, &g, "k", time.Minute, fn) })
	time.Sleep(20 * time.Millisecond)
	wg.Go(func() { follower, followerErr = sharedLoad(context.Background(), &Server{}, &g, "k", time.Minute, fn) })
	waiterCtx, cancelWaiter := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancelWaiter()
	began := time.Now()
	if _, err := sharedLoad(waiterCtx, &Server{}, &g, "k", time.Minute, fn); !errors.Is(err, context.DeadlineExceeded) || time.Since(began) > time.Second {
		t.Fatalf("超时等待方应立即返回 ctx 错误: %v（%v）", err, time.Since(began))
	}
	cancelLeader()
	time.Sleep(20 * time.Millisecond)
	close(release)
	wg.Wait()
	if !errors.Is(leaderErr, context.Canceled) {
		t.Fatalf("首个请求被取消后应返回 ctx 错误: %v", leaderErr)
	}
	if followerErr != nil || follower != 42 {
		t.Fatalf("首个请求取消不应影响共享构建: %v %v", follower, followerErr)
	}
	if runs.Load() != 1 {
		t.Fatalf("并发请求应只构建一次，实际 %d", runs.Load())
	}
}

func TestLoadScreenerWaiterHonorsContextWhileBuilding(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "s.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	if err := st.UpsertStockList(ctx, []ds.Stock{{Code: "600000", Kind: ds.KindStock}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveStockBars(ctx, "fixture", map[string][]ds.StockBar{"600000": {
		{Date: "2026-11-27", Close: 10, Mult: 1}, {Date: "2026-11-30", Close: 11, Mult: 1},
	}}); err != nil {
		t.Fatal(err)
	}
	s := &Server{store: st, now: time.Now}
	// 阻塞构建必需的元数据查询。可选的快照写入遇行情写锁时会跳过。
	unlock, err := st.HoldWriteConn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	releaseLock := func() { once.Do(unlock) }
	defer releaseLock()
	timer := time.AfterFunc(3*time.Second, releaseLock) // 防止旧实现永久卡死
	defer timer.Stop()

	var firstRows []store.ScreenerRow
	var firstErr error
	var wg sync.WaitGroup
	wg.Go(func() { firstRows, _, _, firstErr = s.loadScreener(ctx, false) })
	time.Sleep(100 * time.Millisecond)

	waitCtx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()
	began := time.Now()
	_, _, _, err = s.loadScreener(waitCtx, false)
	if elapsed := time.Since(began); elapsed > time.Second || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("构建进行中等待方应按 ctx 提前返回：err=%v 耗时 %v", err, elapsed)
	}
	releaseLock()
	wg.Wait()
	if firstErr != nil || len(firstRows) != 1 {
		t.Fatalf("首个构建应完成: rows=%d err=%v", len(firstRows), firstErr)
	}
	rows, _, _, err := s.loadScreener(ctx, false)
	if err != nil || len(rows) != 1 {
		t.Fatalf("构建完成后应命中缓存: %d %v", len(rows), err)
	}
}

// sharedLoad 在注册 singleflight 后才读取等待方的 Done，此时已捕获缓存代际。
type screenerWaitContext struct {
	context.Context
	once  sync.Once
	ready chan struct{}
}

func (c *screenerWaitContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.ready) })
	return c.Context.Done()
}

func TestLoadScreenerInvalidationDropsInFlightResult(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "s.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	if err := st.UpsertStockList(ctx, []ds.Stock{{Code: "600000", Kind: ds.KindStock}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveStockBars(ctx, "fixture", map[string][]ds.StockBar{"600000": {{Date: "2026-11-30", Close: 11, Mult: 1}}}); err != nil {
		t.Fatal(err)
	}
	s := &Server{store: st, now: time.Now}
	unlock, err := st.HoldWriteConn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	waiter := &screenerWaitContext{Context: ctx, ready: make(chan struct{})}
	var rows []store.ScreenerRow
	wg.Go(func() { rows, _, _, err = s.loadScreener(waiter, false) })
	select {
	case <-waiter.ready:
	case <-time.After(5 * time.Second):
		unlock()
		wg.Wait()
		t.Fatal("选股构建未进入等待阶段")
	}
	s.screenerCache.mu.Lock()
	s.screenerCache.gen++ // 等价于 invalidateScreenerCache 的代际推进（不触碰写锁）
	s.screenerCache.mu.Unlock()
	unlock()
	wg.Wait()
	if err != nil || len(rows) != 1 || rows[0].Code != "600000" {
		t.Fatalf("旧代际构建应成功返回指定证券，rows=%v err=%v", rows, err)
	}
	s.screenerCache.mu.Lock()
	cached := len(s.screenerCache.rows)
	s.screenerCache.mu.Unlock()
	if cached != 0 {
		t.Fatal("失效之后完成的旧构建不应写回缓存")
	}
}

// 失效操作等待投研写锁（清理持久化快照）期间，不得持有缓存锁拖住读请求。
func TestInvalidateScreenerCacheDoesNotBlockReaders(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "s.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	s := &Server{store: st, now: time.Now}
	s.screenerCache.rows = []store.ScreenerRow{{Code: "600000"}}
	s.screenerCache.builtAt = time.Now()
	unlock := st.HoldDuckWriteLock()
	var once sync.Once
	release := func() { once.Do(unlock) }
	defer release()
	timer := time.AfterFunc(3*time.Second, release)
	defer timer.Stop()
	var wg sync.WaitGroup
	wg.Go(s.invalidateScreenerCache)
	time.Sleep(100 * time.Millisecond)
	waitCtx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()
	began := time.Now()
	_, _, _, _ = s.loadScreener(waitCtx, false)
	if elapsed := time.Since(began); elapsed > time.Second {
		t.Fatalf("失效清理等待写锁时读请求被缓存锁阻塞 %v", elapsed)
	}
	release()
	wg.Wait()
}

// 停机时共享构建要跟着取消，并且等它退出后才算停完：关库时不能还有查询占着连接。
func TestSharedLoadStopsOnShutdown(t *testing.T) {
	runner := job.NewRunner(nil, nil, market.Market{}, time.Time{})
	s := &Server{runner: runner}
	var g singleflight.Group
	started, exited := make(chan struct{}), make(chan struct{})
	go func() {
		_, _ = sharedLoad(context.Background(), s, &g, "k", time.Minute, func(ctx context.Context) (int, error) {
			close(started)
			<-ctx.Done()
			time.Sleep(50 * time.Millisecond)
			close(exited)
			return 0, ctx.Err()
		})
	}()
	<-started
	if err := runner.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-exited:
	default:
		t.Error("停机返回时共享构建还没退出")
	}
	if _, err := sharedLoad(context.Background(), s, &g, "k2", time.Minute, func(context.Context) (int, error) { return 1, nil }); !errors.Is(err, errShuttingDown) {
		t.Errorf("停机后不应再开始新的构建：%v", err)
	}
}
