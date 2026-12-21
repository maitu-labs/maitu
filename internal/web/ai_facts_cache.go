package web

// v7 跟进（#165 评审）：副驾拼提示词时查页面事实、美股大盘工具取报价，都可能被美股插件拖慢。
//
//   - aiFactsCache：页面事实（当前美股的名称与报价、当前交易对的本地现价）按证券记住上一次查得的结果。
//     每次提问仍然重新查，但查询放在后台跑：预算（3 秒）内查完就用新结果；顶到上限时改读上一次的结果并写明查于几点，
//     后台那次查完照样更新缓存，下一问就是新的。同一只证券同一时间只查一次，不会因为连问几次在插件上排队。
//   - aiOverviewCache：get_us_market_overview 的结果在进程里缓存 15 秒，连续几轮工具调用、几个人同时问都只问插件一次。

import (
	"context"
	"sync"
	"time"

	ds "market-thermometer/internal/datasource"
)

const (
	// aiFactsStaleAfter：超过这个时间的旧结果不再拿来顶替（宁可写“取不到”，也不给过时太久的价）。
	aiFactsStaleAfter = 10 * time.Minute
	// aiFactsBackground：后台查询自己的时限（不受提问请求取消的影响，查完更新缓存）。
	aiFactsBackground = 15 * time.Second
	// aiUSOverviewTTL：美股大盘工具结果的进程内缓存时长。
	aiUSOverviewTTL = 15 * time.Second
)

type aiFactsEntry struct {
	text string
	at   time.Time
}

type aiFactsCache struct {
	mu       sync.Mutex
	entries  map[string]aiFactsEntry
	inflight map[string]chan struct{}
}

// get 在 budget 内返回 key 的页面事实。compute 返回 (文字, 是否查到真实数据)；只有查到的才进缓存，
// “暂时取不到”这类说明不会覆盖之前查到的结果。返回空串表示预算内没查完、也没有可用的旧结果。
func (c *aiFactsCache) get(ctx context.Context, key string, budget time.Duration, now func() time.Time, compute func(context.Context) (string, bool)) string {
	c.mu.Lock()
	if c.entries == nil {
		c.entries, c.inflight = map[string]aiFactsEntry{}, map[string]chan struct{}{}
	}
	done, running := c.inflight[key]
	var fresh string
	var freshOK bool
	if !running {
		ch := make(chan struct{})
		done = ch
		c.inflight[key] = ch
		go func() {
			cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), aiFactsBackground)
			text, ok := compute(cctx)
			cancel()
			c.mu.Lock()
			if ok {
				c.entries[key] = aiFactsEntry{text: text, at: now()}
			}
			fresh, freshOK = text, ok
			delete(c.inflight, key)
			c.mu.Unlock()
			close(ch)
		}()
	}
	c.mu.Unlock()

	timer := time.NewTimer(budget)
	defer timer.Stop()
	select {
	case <-done:
		c.mu.Lock()
		text, ok, mine := fresh, freshOK, !running
		c.mu.Unlock()
		if mine && ok {
			return text
		}
		if e, hit := c.cached(key, now); hit { // 别人刚查完的（新）或这次没查到时上一次的（旧，写明时间）
			if now().Sub(e.at) < 2*time.Second {
				return e.text
			}
			return e.text + staleNote(e.at)
		}
		if mine {
			return text // 没查到也没有旧结果：用 compute 自己写的“取不到”说明
		}
		return ""
	case <-timer.C:
	case <-ctx.Done():
	}
	if e, hit := c.cached(key, now); hit {
		return e.text + staleNote(e.at)
	}
	return ""
}

func (c *aiFactsCache) cached(key string, now func() time.Time) (aiFactsEntry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[key]
	if !ok || now().Sub(e.at) > aiFactsStaleAfter {
		return aiFactsEntry{}, false
	}
	return e, true
}

func staleNote(at time.Time) string {
	return "（这次查询没在 3 秒内返回，以上是北京 " + at.In(ds.Shanghai).Format("15:04:05") + " 查得的结果，需要最新的用工具再查）"
}

type aiOverviewCache struct {
	mu sync.Mutex
	at time.Time
	v  any
}

func (c *aiOverviewCache) load(now time.Time) (any, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.v == nil || now.Sub(c.at) > aiUSOverviewTTL || now.Before(c.at) {
		return nil, false
	}
	return c.v, true
}

func (c *aiOverviewCache) store(v any, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.v, c.at = v, now
}
