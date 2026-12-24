package store

import (
	"context"
	"database/sql"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

// 后台扫描：同一时刻只用一个连接；前台扫描没结束前停下来等；提升为前台后马上接着跑、用上全部连接。
func TestBackgroundScanYieldsAndPromotes(t *testing.T) {
	f := newScanFixture(t)
	codes := make([]string, 12*scanBatch)
	for i := range codes {
		codes[i] = f.codes[i%len(f.codes)]
	}
	var running, peak, handled atomic.Int64
	work := func(ctx context.Context, tx *sql.Tx) (func(int, string) error, error) {
		return func(i int, _ string) error {
			handled.Add(1)
			if i%scanBatch == 0 {
				n := running.Add(1)
				defer running.Add(-1)
				for old := peak.Load(); n > old && !peak.CompareAndSwap(old, n); old = peak.Load() {
				}
				time.Sleep(20 * time.Millisecond)
			}
			return nil
		}, nil
	}
	reset := func() { peak.Store(0); handled.Store(0) }

	bg, _ := WithBackgroundScan(context.Background())
	if err := f.scan.each(bg, codes, work); err != nil {
		t.Fatal(err)
	}
	if peak.Load() != 1 || int(handled.Load()) != len(codes) {
		t.Errorf("后台扫描最多同时 %d 批、处理 %d 只，应为 1 批、%d 只", peak.Load(), handled.Load(), len(codes))
	}

	reset()
	f.scan.gate.front.Add(1) // 有用户在等别的结果
	bg, handle := WithBackgroundScan(context.Background())
	done := make(chan error, 1)
	go func() { done <- f.scan.each(bg, codes, work) }()
	time.Sleep(150 * time.Millisecond)
	if n := handled.Load(); n != 0 {
		t.Errorf("前台没结束，后台不该开工，已处理 %d 只", n)
	}
	handle.Promote()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("提升后没有跑完")
	}
	f.scan.gate.front.Add(-1)
	if f.scan.workers > 1 && peak.Load() < 2 {
		t.Errorf("提升后仍只有 %d 批同时跑", peak.Load())
	}
	if int(handled.Load()) != len(codes) {
		t.Errorf("处理了 %d 只，应为 %d 只", handled.Load(), len(codes))
	}

	// 取消与出错：都要及时退出，并报出真正的原因
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := f.scan.each(ctx, codes, work); !errors.Is(err, context.Canceled) {
		t.Errorf("取消后返回 %v", err)
	}
	boom := errors.New("坏了")
	if err := f.scan.each(context.Background(), codes, func(context.Context, *sql.Tx) (func(int, string) error, error) {
		return func(i int, _ string) error {
			if i == 3*scanBatch {
				return boom
			}
			return nil
		}, nil
	}); !errors.Is(err, boom) {
		t.Errorf("出错时返回 %v，应为真正的原因", err)
	}
}
