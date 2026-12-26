package web

import (
	"context"
	"sync"
	"time"

	"market-thermometer/internal/store"
)

// 历史某一天的选股截面：同一天、同一数据版本只构建一次，改条件、改排序直接在它上面筛。只留最近一份。

// screenerHistoryTTL 与最新截面的内存缓存一致：证券简称、清单不跟行情库版本走，靠它定期换新。
const screenerHistoryTTL = 10 * time.Minute

// historySection 是一份历史截面，done 关闭之后只读。
type historySection struct {
	rows []store.ScreenerRow
	asOf string
	days []int // 截面日之后的交易日（算未来收益用），nil 表示没取到
}

type historyBuild struct {
	key     string
	cancel  context.CancelFunc
	waiters int
	done    chan struct{}
	historySection
	at  time.Time
	err error
}

func (b *historyBuild) reusable() bool {
	select {
	case <-b.done:
		return b.err == nil && time.Since(b.at) < screenerHistoryTTL
	default:
		return true
	}
}

// screenerHistory 里 cur 是最近一次要的那份：在建时后来的同键请求一起等，建好后直接用。
type screenerHistory struct {
	mu  sync.Mutex
	cur *historyBuild
}

// replace 换掉当前这份（nil 为清空）；换下来的没人在等就停掉，不占着读取名额。须持有 mu。
func (h *screenerHistory) replace(b *historyBuild) {
	if old := h.cur; old != nil && old.waiters == 0 {
		old.cancel()
	}
	h.cur = b
}

func (h *screenerHistory) drop() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.replace(nil)
}

// load 返回 key 对应的截面，没有就用 fn 构建。构建不跟着某一个请求取消：改条件时浏览器先断开旧请求再发新的，
// 新请求接着等同一份。没人等、而且已经换了日期（或作废）的才停掉。
func (h *screenerHistory) load(ctx context.Context, s *Server, key string, fresh bool, fn func(context.Context) (historySection, error)) (historySection, error) {
	h.mu.Lock()
	b := h.cur
	if fresh || b == nil || b.key != key || !b.reusable() {
		buildCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), screenerBuildTimeout)
		b = &historyBuild{key: key, cancel: cancel, done: make(chan struct{}), err: errShuttingDown}
		h.replace(b)
		go func(b *historyBuild) {
			defer close(b.done)
			defer cancel()
			s.doBackground(func(life context.Context) {
				defer context.AfterFunc(life, cancel)()
				b.historySection, b.err = fn(buildCtx)
				b.at = time.Now()
			})
		}(b)
	}
	b.waiters++
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if b.waiters--; b.waiters == 0 && h.cur != b {
			b.cancel()
		}
	}()
	select {
	case <-b.done:
		return b.historySection, b.err
	case <-ctx.Done():
		return historySection{}, ctx.Err()
	}
}

// loadScreenerHistory 返回 asOf 那天的截面。上一次行情写入后版本号没能加上时，版本说明不了数据变没变，照常重建。
func (s *Server) loadScreenerHistory(ctx context.Context, asOf string, refresh bool) (historySection, error) {
	version, err := s.store.AnalyticsVersion(ctx)
	if err != nil {
		return historySection{}, err
	}
	return s.screenerHistory.load(ctx, s, asOf+"|"+version, refresh || s.store.AnalyticsVersionLost(), func(ctx context.Context) (out historySection, err error) {
		if out.rows, out.asOf, err = s.store.BuildScreenerSnapshotAt(ctx, asOf); err == nil {
			out.days, _ = s.store.ScreenerForwardDays(ctx, out.asOf)
		}
		return out, err
	})
}
