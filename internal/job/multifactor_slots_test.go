package job

import (
	"context"
	"errors"
	"testing"
	"time"

	"market-thermometer/internal/backtest"
)

// 只有小内存容器（< 3GB）排队；不限内存或更大的容器（主实例 4GB）不排队，行为不变。
func TestNewMultiFactorSlotsFollowsContainerLimit(t *testing.T) {
	if s := newMultiFactorSlots(2 << 30); s == nil || cap(s) != 1 {
		t.Fatalf("2GB container should queue with 1 slot, got %v", s)
	}
	for _, limit := range []int64{0, 3 << 30, 4 << 30} {
		if s := newMultiFactorSlots(limit); s != nil {
			t.Fatalf("limit %d should not queue", limit)
		}
	}
	release, err := acquireMultiFactorSlot(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	release()
}

// 排队：第二个请求等前一个结束；排队中取消（切走页面）立即放弃；排队等到超时返回 ErrMultiFactorBusy（不是“回测太慢”）。
func TestMultiFactorSlotsQueueAndCancel(t *testing.T) {
	slots := newMultiFactorSlots(2 << 30)
	release, err := acquireMultiFactorSlot(context.Background(), slots)
	if err != nil {
		t.Fatal(err)
	}
	released := false
	defer func() {
		if !released {
			release()
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := acquireMultiFactorSlot(ctx, slots); !errors.Is(err, ErrMultiFactorBusy) || errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("queue timeout should report busy, got %v", err)
	}
	canceled, cancelNow := context.WithCancel(context.Background())
	cancelNow()
	if _, err := acquireMultiFactorSlot(canceled, slots); !errors.Is(err, context.Canceled) {
		t.Fatalf("queued request should give up on cancel, got %v", err)
	}

	got := make(chan error, 1)
	go func() {
		next, err := acquireMultiFactorSlot(context.Background(), slots)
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

// 校验失败的参数不排队：即使执行权被占着，也立即返回校验错误。
func TestRunMultiFactorBacktestValidatesBeforeQueueing(t *testing.T) {
	prev := multiFactorSlots
	multiFactorSlots = newMultiFactorSlots(2 << 30)
	t.Cleanup(func() { multiFactorSlots = prev })
	release, err := acquireMultiFactorSlot(context.Background(), multiFactorSlots)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, err = (&Runner{}).RunMultiFactorBacktest(ctx, backtest.MultiFactorSpec{From: "2021-13-45"})
	if err == nil || errors.Is(err, ErrMultiFactorBusy) {
		t.Fatalf("invalid spec should fail validation immediately, got %v", err)
	}
}
