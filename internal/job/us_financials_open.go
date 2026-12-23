package job

// 打开一只不在自选里的美股个股页时，按需补取季度财务（v8 G7 P2-2）。每周任务只管自选股，见 us_financials.go。
//
//   - 只排队，不阻塞页面；和每周任务、加自选共用同一个取数函数与状态表，7 天内取到过（或确认没有）的不再取；
//   - 限速：同一时间只取一只，两次之间隔 usFinOpenGap（插件对东财 F10 的限速是每分钟 6 次）；
//     同一只 usFinOpenEvery 内只排一轮，一轮最多问 usFinOpenTries 次（插件回“还在取”时）；
//   - 队列只留最近打开的 usFinOpenQueue 只，后打开的先取：用方向键扫一遍列表不会打出一串请求。
//
// 美股常规时段也取：主人正开着这一页在等，一次调用插件 3 秒内必答，对报价的影响可以接受。

import (
	"context"
	"slices"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/store"
)

const (
	usFinOpenGap   = 10 * time.Second
	usFinOpenEvery = 10 * time.Minute
	usFinOpenTries = 4
	usFinOpenQueue = 3
)

// usFinOpenState 是按需补取的队列（由 USFinancials.mu 保护）。
type usFinOpenState struct {
	queue   []string             // 排着的代码，后打开的在后面（先取）
	tries   map[string]int       // 这一轮已经问过几次
	started map[string]time.Time // 最近一次排队的时间
	busy    bool
}

// NeedsFetch 判断一只个股的季度财务是不是该取了：没有记录、插件还在取，或到了该再取的时候。
func (f *USFinancials) NeedsFetch(st store.IntlFetchState, has bool) bool {
	return !has || st.Status == store.IntlFetchPending || f.due(st, f.now())
}

// EnsureOnOpen 把一只排进按需补取的队列。spawn 用来在后台跑队列（服务关闭时随之取消，返回 false 表示没有启动）。
// 调用方已经按 NeedsFetch 判断过；指数、ETF、插件不提供季度财务时不排。
func (f *USFinancials) EnsureOnOpen(sym, secType string, spawn func(func(context.Context)) bool) {
	src, _, ok := f.source()
	if !ok || f.st == nil || !store.IsIntlSymbol(sym) || !usHasFinancials(secType) || !ds.MarketHasCapability(src, ds.MarketCapFinancials) {
		return
	}
	now := f.now()
	f.mu.Lock()
	o := &f.open
	if o.tries == nil {
		o.tries, o.started = map[string]int{}, map[string]time.Time{}
	}
	if at, seen := o.started[sym]; now.Before(f.unsupportedUntil) || (seen && now.Sub(at) < usFinOpenEvery) {
		f.mu.Unlock()
		return
	}
	for k, at := range o.started {
		if now.Sub(at) >= usFinOpenEvery {
			delete(o.started, k)
		}
	}
	o.started[sym], o.tries[sym] = now, 0
	o.queue = append(slices.DeleteFunc(o.queue, func(s string) bool { return s == sym }), sym)
	for len(o.queue) > usFinOpenQueue { // 挤掉最早打开的；它的记录也清掉，再打开时可以马上重排
		delete(o.started, o.queue[0])
		delete(o.tries, o.queue[0])
		o.queue = o.queue[1:]
	}
	start := !o.busy
	o.busy = true
	f.mu.Unlock()
	if start && !spawn(f.runOpenQueue) {
		f.mu.Lock()
		o.busy = false
		f.mu.Unlock()
	}
}

// runOpenQueue 一只一只取到队列空为止。
func (f *USFinancials) runOpenQueue(ctx context.Context) {
	gap := f.openGap
	if gap <= 0 {
		gap = usFinOpenGap
	}
	for {
		f.mu.Lock()
		o := &f.open
		n := len(o.queue)
		if n == 0 || ctx.Err() != nil {
			o.busy = false
			f.mu.Unlock()
			return
		}
		sym := o.queue[n-1]
		o.queue = o.queue[:n-1]
		o.tries[sym]++
		tries := o.tries[sym]
		f.mu.Unlock()

		status := ""
		if src, _, ok := f.source(); ok {
			status = f.fetch(ctx, src, sym)
		}
		f.mu.Lock()
		if status == store.IntlFetchPending && tries < usFinOpenTries && !slices.Contains(o.queue, sym) {
			o.queue = append([]string{sym}, o.queue...) // 插件还在取：排到最后，先取后打开的
		} else if !slices.Contains(o.queue, sym) {
			delete(o.tries, sym)
		}
		f.mu.Unlock()
		select {
		case <-ctx.Done():
		case <-time.After(gap):
		}
	}
}
