package web

import (
	"context"
	"log"
	"time"

	"market-thermometer/internal/store"
)

// 第一次算选股快照与市场广度要几秒到几十秒（看磁盘）。启动后、以及数据同步写完后由后台先算好，用户打开页面时直接用。
// 给每日同步和用户让路：有同步任务在跑就等它结束；扫描按后台任务取数，用户点进来等的正好是这一份时改按前台的速度算完。

const (
	warmupDelay = 5 * time.Second
	warmupEvery = time.Minute
)

// RunAnalyticsWarmup 定期看选股快照与市场广度要不要重算，直到 ctx 结束。
func (s *Server) RunAnalyticsWarmup(ctx context.Context) {
	var w analyticsWarmup
	delay := warmupDelay
	if store.AnalyticalEngine == "duckdb" {
		delay = 0 // 保留启动时立即预热
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			w.tick(ctx, s)
			timer.Reset(warmupEvery)
		}
	}
}

type analyticsWarmup struct {
	seen, done string // 上一轮看到的数据版本、已经算好的数据版本
	started    bool
}

// tick 在没有同步任务、且数据版本连续两轮没变（写完了）时算一次；程序刚启动的第一轮直接算。算不出来下一轮再试。
func (w *analyticsWarmup) tick(ctx context.Context, s *Server) {
	if s.runner != nil {
		if cur := s.runner.Current(); cur != nil && cur.State == "running" {
			return
		}
	}
	version, err := s.store.AnalyticsVersion(ctx)
	if err != nil || version == "" {
		return
	}
	settled := !w.started || version == w.seen
	w.started, w.seen = true, version
	if !settled || version == w.done {
		return
	}
	began := time.Now()
	ctx, scan := store.WithBackgroundScan(ctx)
	s.warmupScan.Store(scan)
	defer s.warmupScan.Store(nil)
	// 选股会核对版本，前台已算好或正在算的同版截面可直接复用。广度缓存只看日期。
	if w.done != "" {
		s.invalidateMarketBreadth()
	}
	if _, _, _, err := s.loadScreener(ctx, false); err != nil {
		if ctx.Err() == nil {
			log.Printf("web: 后台预算选股快照失败：%v", err)
		}
		return
	}
	if _, err := s.loadMarketBreadth(ctx); err != nil {
		if ctx.Err() == nil {
			log.Printf("web: 后台预算市场广度失败：%v", err)
		}
		return
	}
	w.done = version
	if d := time.Since(began); d > 3*time.Second {
		log.Printf("web: 选股快照与市场广度已在后台算好，用时 %v", d.Round(100*time.Millisecond))
	}
}

// promoteWarmup 在用户请求要等选股快照或市场广度时调用：后台正在算的话，剩下的部分按前台的速度跑完。
func (s *Server) promoteWarmup() {
	if scan := s.warmupScan.Load(); scan != nil {
		scan.Promote()
	}
}
