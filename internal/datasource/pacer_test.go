package datasource

import (
	"context"
	"testing"
	"testing/synctest"
	"time"
)

func TestPacerSerializesRejectsLateAndBlocks(t *testing.T) {
	p := &Pacer{Name: "测试", Interval: 80 * time.Millisecond, Cooldown: time.Minute}
	start := time.Now()
	for i := 0; i < 3; i++ {
		if err := p.Wait(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if el := time.Since(start); el < 150*time.Millisecond {
		t.Fatalf("三次请求应至少间隔两个时隙, elapsed=%v", el)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if err := p.Wait(ctx); err == nil {
		t.Fatal("截止时间早于时隙应立即报错")
	}
	p.Observe(&HTTPError{Status: 500})
	p.Observe(&HTTPError{Status: 403})
	time.Sleep(100 * time.Millisecond)
	if err := p.Wait(context.Background()); err == nil {
		t.Fatal("403 后应熔断")
	}
}

func TestPacerQueuedCooldown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &Pacer{Interval: time.Second, Cooldown: time.Minute}
		if err := p.Wait(t.Context()); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- p.Wait(t.Context()) }()
		synctest.Wait()
		p.Observe(&HTTPError{Status: 429})
		if err := <-done; err == nil {
			t.Fatal("released queued request during cooldown")
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if err := new(Pacer).Wait(ctx); err != context.Canceled {
			t.Fatalf("err=%v", err)
		}
	})
}
