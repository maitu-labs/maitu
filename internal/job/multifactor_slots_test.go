package job

import (
	"context"
	"errors"
	"testing"
	"time"

	"market-thermometer/internal/backtest"
)

// 多因子回测全进程同一时刻只跑一次：第二个请求排队；排队中的请求取消或超时立即放弃，不占位；前一个结束后排队的接着跑。
func TestMultiFactorSlotsQueueAndCancel(t *testing.T) {
	release, err := acquireMultiFactorSlot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	released := false
	defer func() {
		if !released {
			release()
		}
	}()

	// 排队中超时：返回超时错误，不占位
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := acquireMultiFactorSlot(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("queued request should give up on deadline, got %v", err)
	}
	// 排队中取消（用户切走页面）
	canceled, cancelNow := context.WithCancel(context.Background())
	cancelNow()
	if _, err := acquireMultiFactorSlot(canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("queued request should give up on cancel, got %v", err)
	}

	// 前一个结束后，排队的请求拿到执行权
	got := make(chan error, 1)
	go func() {
		next, err := acquireMultiFactorSlot(context.Background())
		if err == nil {
			next()
		}
		got <- err
	}()
	select {
	case err := <-got:
		t.Fatalf("second run must wait for the first, got %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	release()
	released = true
	select {
	case err := <-got:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("queued run did not start after the first finished")
	}
}

// 校验失败的参数不排队（不占执行权，也不等别人）。
func TestRunMultiFactorBacktestValidatesBeforeQueueing(t *testing.T) {
	release, err := acquireMultiFactorSlot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	r := &Runner{}
	_, err = r.RunMultiFactorBacktest(ctx, backtest.MultiFactorSpec{From: "2021-13-45"})
	if err == nil || errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("invalid spec should fail validation immediately, got %v", err)
	}
}
