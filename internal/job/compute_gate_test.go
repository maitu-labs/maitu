package job

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"market-thermometer/internal/backtest"
)

func testTask(g *computeGate, label string, background bool) *ComputeTask {
	return &ComputeTask{gate: g, label: label, background: background}
}

// hold 起一份占着名额的计算，返回它的结束信号与放手函数。计算收到取消就退出。
func hold(t *testing.T, task *ComputeTask) (entered <-chan struct{}, finish func(), done <-chan error) {
	t.Helper()
	in, stop, out := make(chan struct{}, 8), make(chan struct{}), make(chan error, 1)
	go func() {
		out <- task.Run(context.Background(), func(ctx context.Context) error {
			in <- struct{}{}
			select {
			case <-stop:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
	}()
	return in, func() { close(stop) }, out
}

func recv[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(5 * time.Second):
		t.Fatalf("等不到：%s", what)
		panic("unreachable")
	}
}

func waitQueued(t *testing.T, task *ComputeTask) string {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
		task.gate.mu.Lock()
		n := len(task.gate.waiting)
		task.gate.mu.Unlock()
		if queued, behind := task.Queued(); queued && n > 0 {
			return behind
		}
	}
	t.Fatal("任务没有进入排队")
	return ""
}

// 小内存容器（< 3GB）里因子研究和多因子回测共用一个名额；更大或不限内存时多因子不排队，因子研究仍然只算一份。
func TestComputeGatesFollowContainerLimit(t *testing.T) {
	if heavy, factor := newComputeGates(2 << 30); heavy == nil || heavy != factor {
		t.Fatal("2GB 容器里两类计算应共用一个名额")
	}
	for _, limit := range []int64{0, 3 << 30, 4 << 30} {
		if heavy, factor := newComputeGates(limit); heavy != nil || factor == nil {
			t.Fatalf("limit %d：多因子不应排队，因子研究应有自己的名额", limit)
		}
	}
	ran := false
	if err := testTask(nil, "x", false).Run(context.Background(), func(context.Context) error { ran = true; return nil }); err != nil || !ran {
		t.Fatalf("不排队时应直接执行：%v", err)
	}
}

// 排队：后一份等前一份结束；等到超时返回 ErrComputeBusy（不是“太慢”）；取消时立即放弃，并且不留在队里。
func TestComputeGateQueueAndCancel(t *testing.T) {
	g := &computeGate{}
	in, finish, done := hold(t, testTask(g, "因子研究", false))
	recv(t, in, "第一份开始")

	never := func(context.Context) error { t.Error("前一份没结束就开始了"); return nil }
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if err := testTask(g, "b", false).Run(ctx, never); !errors.Is(err, ErrComputeBusy) || errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("排队超时应报 ErrComputeBusy，得到 %v", err)
	}
	ctx2, cancel2 := context.WithCancel(context.Background())
	waiting := testTask(g, "c", false)
	got := make(chan error, 1)
	go func() { got <- waiting.Run(ctx2, never) }()
	if behind := waitQueued(t, waiting); behind != "因子研究" {
		t.Fatalf("应说明前面在算什么，得到 %q", behind)
	}
	cancel2()
	if err := recv(t, got, "取消后退出"); !errors.Is(err, context.Canceled) {
		t.Fatalf("取消应立即放弃，得到 %v", err)
	}
	finish()
	if err := recv(t, done, "第一份结束"); err != nil {
		t.Fatal(err)
	}
	ran := false
	if err := testTask(g, "d", false).Run(context.Background(), func(context.Context) error { ran = true; return nil }); err != nil || !ran {
		t.Fatalf("名额应已让出：%v", err)
	}
}

// 用户在等的先算：打断正在算的后台任务，后台任务排到后面重算；同时排队时也排在后台任务前面。
func TestComputeGateUserFirst(t *testing.T) {
	g := &computeGate{}
	bgIn, bgFinish, bgDone := hold(t, testTask(g, "后台", true))
	recv(t, bgIn, "后台开始")
	bg2In, bg2Finish, bg2Done := hold(t, testTask(g, "后台二", true))

	userIn, userFinish, userDone := hold(t, testTask(g, "用户", false))
	recv(t, userIn, "用户的计算打断后台")
	select {
	case <-bgIn:
		t.Fatal("用户的还没算完，后台就又开始了")
	case <-bg2In:
		t.Fatal("用户的还没算完，另一个后台就开始了")
	case <-time.After(30 * time.Millisecond):
	}
	userFinish()
	if err := recv(t, userDone, "用户算完"); err != nil {
		t.Fatal(err)
	}
	bgFinish()
	bg2Finish()
	if err := recv(t, bgDone, "后台重算完"); err != nil {
		t.Fatalf("被打断的后台任务应自己重算完：%v", err)
	}
	if err := recv(t, bg2Done, "后台二算完"); err != nil {
		t.Fatal(err)
	}
}

// 用户的计算不会被别的用户打断；后台任务最多让 computeMaxYields 次。
func TestComputeGateYieldLimits(t *testing.T) {
	g := &computeGate{}
	in, finish, done := hold(t, testTask(g, "用户甲", false))
	recv(t, in, "甲开始")
	in2, finish2, done2 := hold(t, testTask(g, "用户乙", false))
	select {
	case <-in2:
		t.Fatal("乙不应打断甲")
	case <-time.After(30 * time.Millisecond):
	}
	finish()
	recv(t, done, "甲结束")
	recv(t, in2, "乙开始")
	finish2()
	recv(t, done2, "乙结束")

	bgIn, bgFinish, bgDone := hold(t, testTask(g, "后台", true))
	recv(t, bgIn, "后台开始")
	for range computeMaxYields {
		if err := testTask(g, "用户", false).Run(context.Background(), func(context.Context) error { return nil }); err != nil {
			t.Fatal(err)
		}
		recv(t, bgIn, "后台重新开始")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if err := testTask(g, "用户", false).Run(ctx, func(context.Context) error { return nil }); !errors.Is(err, ErrComputeBusy) {
		t.Fatalf("让够次数后不应再被打断，得到 %v", err)
	}
	bgFinish()
	if err := recv(t, bgDone, "后台算完"); err != nil {
		t.Fatal(err)
	}
}

// 后台在算的正好是用户点进来要的那份：改成前台后不再被打断；反过来，等的人走了改回后台就会让路。
func TestComputeTaskSetBackground(t *testing.T) {
	g := &computeGate{}
	task := testTask(g, "因子研究", true)
	in, finish, done := hold(t, task)
	recv(t, in, "开始")
	task.SetBackground(false)
	userIn, userFinish, userDone := hold(t, testTask(g, "用户", false))
	select {
	case <-userIn:
		t.Fatal("改成前台后不应被打断")
	case <-time.After(30 * time.Millisecond):
	}
	task.SetBackground(true)
	recv(t, userIn, "改回后台后让路")
	userFinish()
	recv(t, userDone, "用户算完")
	recv(t, in, "重新开始")
	finish()
	if err := recv(t, done, "算完"); err != nil {
		t.Fatal(err)
	}
}

// 计算 panic 也要让出名额。
func TestComputeGateReleasesOnPanic(t *testing.T) {
	g := &computeGate{}
	func() {
		defer func() { _ = recover() }()
		_ = testTask(g, "x", false).Run(context.Background(), func(context.Context) error { panic("boom") })
	}()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := testTask(g, "y", false).Run(ctx, func(context.Context) error { return nil }); err != nil {
		t.Fatalf("panic 后名额没有让出：%v", err)
	}
}

// 校验失败的参数不排队：即使名额被占着，也立即返回校验错误。
func TestRunMultiFactorBacktestValidatesBeforeQueueing(t *testing.T) {
	prev := heavyGate
	heavyGate = &computeGate{}
	t.Cleanup(func() { heavyGate = prev })
	in, finish, done := hold(t, testTask(heavyGate, "x", false))
	recv(t, in, "占住名额")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, err := (&Runner{}).RunMultiFactorBacktest(ctx, backtest.MultiFactorSpec{From: "2021-13-45"})
	if err == nil || errors.Is(err, ErrComputeBusy) {
		t.Fatalf("参数不对应立即返回校验错误，得到 %v", err)
	}
	finish()
	recv(t, done, "结束")
}

// 多因子回测排队时能查到前面在算什么、等了多久；取消以后不再算排队。
func TestWatchComputeReportsQueue(t *testing.T) {
	prev := heavyGate
	heavyGate = &computeGate{}
	t.Cleanup(func() { heavyGate = prev })
	in, finish, done := hold(t, testTask(heavyGate, "因子研究", false))
	recv(t, in, "占住名额")
	ctx, wait := WatchCompute(context.Background())
	if behind, _ := wait.Queued(); behind != "" {
		t.Fatalf("还没提交时不算排队：%q", behind)
	}
	ctx, cancel := context.WithCancel(ctx)
	got := make(chan error, 1)
	go func() {
		_, err := (&Runner{}).RunMultiFactorBacktest(ctx, backtest.MultiFactorSpec{From: "2024-01-01", Weights: map[string]float64{"value": 1}, Rebalance: "monthly", TopN: 10, Weighting: "equal"})
		got <- err
	}()
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		if behind, waited := wait.Queued(); behind == "因子研究" && waited > 0 {
			break
		}
		select {
		case err := <-got:
			t.Fatalf("应在排队，却结束了：%v", err)
		default:
		}
		if time.Now().After(end) {
			t.Fatal("查不到排队情况")
		}
	}
	cancel()
	if err := recv(t, got, "取消后退出"); !errors.Is(err, context.Canceled) {
		t.Fatalf("取消应立即放弃，得到 %v", err)
	}
	finish()
	recv(t, done, "结束")
	if behind, _ := wait.Queued(); behind != "" {
		t.Fatalf("名额空了就不算排队：%q", behind)
	}
}

func useHeavyGate(t *testing.T) *computeGate {
	t.Helper()
	prev := heavyGate
	heavyGate = &computeGate{}
	t.Cleanup(func() { heavyGate = prev })
	return heavyGate
}

// 排队比计算上限还久，轮到以后仍有完整的计算时间。
func TestComputeLimitsLongQueueStillRuns(t *testing.T) {
	g := useHeavyGate(t)
	in, finish, done := hold(t, testTask(g, "因子研究", false))
	recv(t, in, "占住名额")
	const run = 500 * time.Millisecond
	ctx, cancel := WithComputeLimits(context.Background(), time.Minute, run)
	defer cancel()
	task := testTask(g, "多因子回测", false)
	got := make(chan error, 1)
	go func() { got <- task.Run(ctx, func(ctx context.Context) error { return ctx.Err() }) }()
	waitQueued(t, task)
	time.Sleep(run + 100*time.Millisecond)
	finish()
	recv(t, done, "前一份结束")
	if err := recv(t, got, "轮到后算完"); err != nil {
		t.Fatalf("排队的时间不应算进计算上限：%v", err)
	}
}

// 排队到点：说明是排队太久、前面在算什么，不叫人改条件；并从队里撤掉。
func TestComputeLimitsQueueExpires(t *testing.T) {
	g := useHeavyGate(t)
	in, finish, done := hold(t, testTask(g, "因子研究", false))
	recv(t, in, "占住名额")
	ctx, cancel := WithComputeLimits(context.Background(), 20*time.Millisecond, time.Minute)
	defer cancel()
	err := testTask(g, "多因子回测", false).Run(ctx, func(context.Context) error { t.Error("没轮到就开始了"); return nil })
	if !errors.Is(err, ErrComputeBusy) || errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "因子研究") || !strings.Contains(err.Error(), "稍后再试") {
		t.Fatalf("应说明排队太久：%v", err)
	}
	if !errors.Is(context.Cause(ctx), ErrComputeBusy) {
		t.Fatalf("同一请求里别的计算也应知道原因：%v", context.Cause(ctx))
	}
	g.mu.Lock()
	n := len(g.waiting)
	g.mu.Unlock()
	if n != 0 {
		t.Fatalf("还留在队里：%d", n)
	}
	finish()
	recv(t, done, "结束")
	if got := (&computeBusyError{"因子研究", 5 * time.Minute}).Error(); !strings.HasPrefix(got, "排队等了 5 分钟还没轮到") {
		t.Fatal(got)
	}
}

// 计算到点：报计算超时，不报排队；同一请求里还在排队的另一份也一样。名额让出来。
func TestComputeLimitsRunExpires(t *testing.T) {
	g := useHeavyGate(t)
	ctx, cancel := WithComputeLimits(context.Background(), time.Minute, 50*time.Millisecond)
	defer cancel()
	first, second := make(chan error, 1), make(chan error, 1)
	started := make(chan struct{})
	go func() {
		first <- testTask(g, "多因子回测", false).Run(ctx, func(ctx context.Context) error { close(started); <-ctx.Done(); return ctx.Err() })
	}()
	recv(t, started, "开始计算")
	go func() {
		second <- testTask(g, "多因子回测", false).Run(ctx, func(context.Context) error { return errors.New("不应轮到") })
	}()
	for _, ch := range []chan error{first, second} {
		if err := recv(t, ch, "计算到点"); !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrComputeBusy) {
			t.Fatalf("应报计算超时：%v", err)
		}
	}
	if err := testTask(g, "x", false).Run(context.Background(), func(context.Context) error { return nil }); err != nil {
		t.Fatalf("名额没有让出：%v", err)
	}
}

// 后台任务让路后从头再算：回到排队计时，不接着用上一轮剩下的计算时间。
func TestComputeLimitsRestartAfterYield(t *testing.T) {
	g := useHeavyGate(t)
	ctx, cancel := WithComputeLimits(context.Background(), time.Minute, time.Minute)
	defer cancel()
	limits := computeLimitsOf(ctx)
	started := func() bool { limits.mu.Lock(); defer limits.mu.Unlock(); return limits.started }
	entered, stop, got := make(chan struct{}, 4), make(chan struct{}), make(chan error, 1)
	bg := testTask(g, "后台", true)
	go func() {
		got <- bg.Run(ctx, func(ctx context.Context) error {
			entered <- struct{}{}
			select {
			case <-stop:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
	}()
	recv(t, entered, "后台开始")
	if !started() {
		t.Fatal("轮到后应开始计算计时")
	}
	in, finish, done := hold(t, testTask(g, "用户", false))
	recv(t, in, "用户开始")
	waitQueued(t, bg)
	if started() {
		t.Fatal("重新排队时应停下计算计时")
	}
	finish()
	recv(t, done, "用户算完")
	recv(t, entered, "后台重新开始")
	close(stop)
	if err := recv(t, got, "后台算完"); err != nil {
		t.Fatal(err)
	}
}

// 不经排队的部署：就是普通的计算超时。
func TestComputeLimitsWithoutGate(t *testing.T) {
	prev := heavyGate
	heavyGate = nil
	t.Cleanup(func() { heavyGate = prev })
	ctx, cancel := WithComputeLimits(context.Background(), time.Hour, time.Minute)
	defer cancel()
	if d, ok := ctx.Deadline(); !ok || time.Until(d) > time.Minute {
		t.Fatalf("应从现在起计 1 分钟：%v %v", d, ok)
	}
}

// 页面切走或取消：排队的立即撤掉，报取消而不是排队太久。排队到点的同时刚好轮到，也要说明是排队。
func TestComputeLimitsCancelWhileQueued(t *testing.T) {
	g := useHeavyGate(t)
	in, finish, done := hold(t, testTask(g, "因子研究", false))
	recv(t, in, "占住名额")
	parent, leave := context.WithCancel(context.Background())
	ctx, cancel := WithComputeLimits(parent, time.Minute, time.Minute)
	defer cancel()
	task := testTask(g, "多因子回测", false)
	got := make(chan error, 1)
	go func() {
		got <- task.Run(ctx, func(context.Context) error { t.Error("取消后不应开始"); return nil })
	}()
	waitQueued(t, task)
	leave()
	if err := recv(t, got, "取消后退出"); !errors.Is(err, context.Canceled) || errors.Is(err, ErrComputeBusy) {
		t.Fatalf("应报取消：%v", err)
	}
	g.mu.Lock()
	n := len(g.waiting)
	g.mu.Unlock()
	if n != 0 {
		t.Fatalf("还留在队里：%d", n)
	}
	finish()
	recv(t, done, "结束")

	raced, stop := context.WithCancelCause(context.Background())
	err := testTask(g, "多因子回测", false).Run(raced, func(ctx context.Context) error { stop(ErrComputeBusy); return ctx.Err() })
	if !errors.Is(err, ErrComputeBusy) {
		t.Fatalf("应说明是排队太久：%v", err)
	}
}
