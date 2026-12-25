package datasource

import (
	"context"
	"fmt"
	"math/rand/v2"
	"sync"
	"time"
)

// Pacer 是按主机族共享的串行限速器 + 被拒熔断（P10-A3）。
// 同一风控面的所有客户端必须共用同一个 Pacer，否则各自限速叠加仍会超频。
type Pacer struct {
	Name     string
	Interval time.Duration
	Jitter   time.Duration
	Cooldown time.Duration

	mu           sync.Mutex
	next         time.Time
	blockedUntil time.Time
}

// Eastmoney 是东财系接口（datacenter-web / reportapi）共用的限速器：
// 参考 simonlin1212/a-stock-data (Apache-2.0)「东财防封铁律」——串行、间隔 ≥1s + 随机抖动，被拒后暂停。
var Eastmoney = &Pacer{Name: "东财", Interval: 1200 * time.Millisecond, Jitter: 400 * time.Millisecond, Cooldown: 10 * time.Minute}

// TencentKline 是腾讯 web.ifzq.gtimg.cn（fqkline）共用的被拒熔断：个股日线源与指数备用源打到同一主机、
// 同一 WAF，一处被拦截（501/403/429）后两边一起暂停。Interval 为 0：限速间隔由各调用方自己控制
// （腾讯个股源的 interval_ms 配置），这里只共享熔断状态。
var TencentKline = &Pacer{Name: "腾讯", Cooldown: 30 * time.Minute}

// checkLocked 在预约和实际放行时都检查，排队期间也可能发生熔断。
func (p *Pacer) checkLocked(ctx context.Context, now time.Time) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if now.Before(p.blockedUntil) {
		return fmt.Errorf("%s接口疑似限流，%s 前暂停请求", p.Name, p.blockedUntil.In(Shanghai).Format("15:04"))
	}
	return nil
}

// Wait 预约下一个请求时隙并等待。熔断期内直接报错；若 ctx 截止时间早于时隙则不预约、立即报错，
// 避免排队请求堆积。nil Pacer 不限速。
func (p *Pacer) Wait(ctx context.Context) error {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	now := time.Now()
	if err := p.checkLocked(ctx, now); err != nil {
		p.mu.Unlock()
		return err
	}
	wait := max(p.next.Sub(now), 0)
	if dl, ok := ctx.Deadline(); ok && now.Add(wait).After(dl) {
		p.mu.Unlock()
		return fmt.Errorf("%s请求排队超时（限速串行），稍后重试", p.Name)
	}
	gap := p.Interval
	if p.Jitter > 0 {
		gap += time.Duration(rand.Int64N(int64(p.Jitter)))
	}
	p.next = now.Add(wait + gap)
	p.mu.Unlock()
	if wait == 0 {
		return nil
	}
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		p.mu.Lock()
		defer p.mu.Unlock()
		return p.checkLocked(ctx, time.Now())
	}
}

// Observe 根据请求结果更新熔断：被拒（403/429/501）后暂停 Cooldown。nil Pacer 忽略。
func (p *Pacer) Observe(err error) {
	if p == nil || !IsBlocked(err) || p.Cooldown <= 0 {
		return
	}
	p.mu.Lock()
	p.blockedUntil = time.Now().Add(p.Cooldown)
	p.mu.Unlock()
}
