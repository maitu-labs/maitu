package csindex

import (
	"context"
	"errors"
	"io"
	"log"
	"net"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	ds "market-thermometer/internal/datasource"
)

// sharedPerf 是进程内唯一的 index-perf 缓存：内置 csindex 指标源、外部 csindex 插件与估值雷达共用，
// 同一指数同一区间 5 分钟内只向中证官网请求一次（官网高频请求易触发 403）。
var sharedPerf PerfCache

// SharedPerfCache 返回进程内共用的 index-perf 缓存。
func SharedPerfCache() *PerfCache { return &sharedPerf }

// perfRetryBackoff：一次取数最多尝试 3 次，失败后分别等 2 秒、6 秒再试。
// 每次尝试都重新经过 PaceCSIndex 限速并各自计时；403/429 等封禁响应立即返回、不重试（也不入缓存）。
var perfRetryBackoff = []time.Duration{0, 2 * time.Second, 6 * time.Second}

// perfInFlight：进程内同一时刻只允许一个中证官网请求在途（闸门持有到响应读完）。
// PaceCSIndex 只隔开请求起点，而长历史每段要下载几秒；实测三个指数并发下载时只有一个能拿全，其余在首段就 403。
var perfInFlight = make(chan struct{}, 1)

// perfAttemptTimeout：单次请求的超时（完整 20 年历史一次返回约 5000 行，官网偶尔要十几秒）。
const perfAttemptTimeout = 20 * time.Second

// PerfCache 合并同区间的请求，只缓存有数据的成功响应。
type PerfCache struct {
	mu    sync.Mutex
	items map[string]perfCacheItem
	group singleflight.Group
	// backoff 为空时使用 perfRetryBackoff（测试注入零等待）。
	backoff []time.Duration
}

type perfCacheItem struct {
	rows []Row
	at   time.Time
}

func (c *PerfCache) Fetch(ctx context.Context, code string, from, to time.Time, fetch func(context.Context) ([]Row, error)) ([]Row, error) {
	return c.fetchCached(ctx, code, from, to, fetch, false)
}

// FetchOnce 与 Fetch 相同但只请求一次、不重试：给估值雷达这类调用方很快放弃、可以稍后再来的场景用，
// 避免脱离调用方的重试长时间占住中证官网的请求闸门，挡住核心指标。
func (c *PerfCache) FetchOnce(ctx context.Context, code string, from, to time.Time, fetch func(context.Context) ([]Row, error)) ([]Row, error) {
	return c.fetchCached(ctx, code, from, to, fetch, true)
}

func (c *PerfCache) fetchCached(ctx context.Context, code string, from, to time.Time, fetch func(context.Context) ([]Row, error), once bool) ([]Row, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	key := code + "/" + from.Format(time.DateOnly) + "/" + to.Format(time.DateOnly)
	result := c.group.DoChan(key, func() (any, error) {
		c.mu.Lock()
		for k, item := range c.items {
			if time.Since(item.at) >= 5*time.Minute {
				delete(c.items, k)
			}
		}
		item, ok := c.items[key]
		c.mu.Unlock()
		if ok {
			return item.rows, nil
		}
		backoff := c.backoff
		if len(backoff) == 0 {
			backoff = perfRetryBackoff
		}
		if once {
			backoff = backoff[:1]
		}
		// H00300 历史只发一整段，不做请求内重试，由核心指标同步按缺口退避。
		timeout := perfAttemptTimeout
		if code == "H00300" {
			backoff = backoff[:1]
			if to.After(from.AddDate(2, 0, 0)) {
				timeout = 2 * time.Minute
			}
		}
		rows, err := c.fetchWithRetry(context.WithoutCancel(ctx), backoff, timeout, fetch)
		if err == nil && len(rows) > 0 {
			c.mu.Lock()
			if c.items == nil {
				c.items = make(map[string]perfCacheItem)
			}
			c.items[key] = perfCacheItem{rows: rows, at: time.Now()}
			c.mu.Unlock()
		}
		return rows, err
	})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case res := <-result:
		if res.Err != nil {
			return nil, res.Err
		}
		return res.Val.([]Row), nil
	}
}

// fetchWithRetry 按退避表重试临时失败（超时、网络错误、5xx）；封禁与其他确定性错误直接返回。
func (c *PerfCache) fetchWithRetry(ctx context.Context, backoff []time.Duration, timeout time.Duration, fetch func(context.Context) ([]Row, error)) ([]Row, error) {
	var lastErr error
	for i, wait := range backoff {
		if wait > 0 {
			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil, errors.Join(lastErr, ctx.Err())
			case <-timer.C:
			}
		}
		select {
		case perfInFlight <- struct{}{}:
		case <-ctx.Done():
			return nil, errors.Join(lastErr, ctx.Err())
		}
		attemptCtx, cancel := context.WithTimeout(ctx, timeout)
		err := ds.PaceCSIndex(attemptCtx)
		var rows []Row
		if err == nil {
			rows, err = fetch(attemptCtx)
		}
		cancel()
		<-perfInFlight
		if err == nil {
			return rows, nil
		}
		lastErr = err
		if !retryablePerf(err) {
			break
		}
		if i < len(backoff)-1 {
			log.Printf("中证官网第 %d 次请求失败，稍后重试：%v", i+1, err)
		}
	}
	return nil, lastErr
}

// retryablePerf：超时、网络错误与 5xx 视为临时失败；403/429/501 等封禁和 4xx、解析错误不重试。
func retryablePerf(err error) bool {
	if ds.IsBlocked(err) {
		return false
	}
	var he *ds.HTTPError
	if errors.As(err, &he) {
		return he.Status >= 500
	}
	var ne net.Error
	if errors.As(err, &ne) {
		return true
	}
	return errors.Is(err, context.DeadlineExceeded) || errors.Is(err, io.ErrUnexpectedEOF)
}
