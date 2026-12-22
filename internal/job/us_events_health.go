package job

// 美股财报日与一致预期的同步状态给数据健康用的部分（同步本身见 us_events.go）。

import (
	"context"
	"time"

	ds "market-thermometer/internal/datasource"
)

// USEarningsKey 是一只证券的一类数据（store.IntlDatasetEvents / IntlDatasetEstimates）。
type USEarningsKey struct{ Dataset, Symbol string }

func (k USEarningsKey) key() string { return k.Dataset + ":" + k.Symbol }

// Retrying 判断这一项是否排着自动重试（失败后约半小时内）：还在重试的不算“取不到”。
func (e *USEarnings) Retrying(k USEarningsKey) bool {
	if e == nil {
		return false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.retry[k.key()] != nil
}

// RetryCount 是排着自动重试的项数；数据健康的缓存据此在重试开始、结束时立即失效。
func (e *USEarnings) RetryCount() int {
	if e == nil {
		return 0
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.retry)
}

// RetryNow 立即重试这几项（数据健康的“立即重试”）：重新排进重试队列并叫醒循环，不阻塞；
// 还是取不到时按原来的节奏再试（30 秒后一次，之后隔 5 分钟，共 6 次）。
func (e *USEarnings) RetryNow(keys []USEarningsKey) {
	if e == nil || len(keys) == 0 {
		return
	}
	now := e.u.now()
	e.mu.Lock()
	for _, k := range keys {
		e.retry[k.key()] = &usEarnRetry{next: now}
	}
	e.mu.Unlock()
	select {
	case e.wake <- struct{}{}:
	default:
	}
}

// NextDaily 是下一次每日同步的时刻：北京时间今天 17:00；今天已经跑过或过了 17:00 就是明天 17:00。
func (e *USEarnings) NextDaily(ctx context.Context) time.Time {
	bj := e.u.now().In(ds.Shanghai)
	done, _ := e.u.st.Setting(ctx, settingUSEventsDone)
	next := time.Date(bj.Year(), bj.Month(), bj.Day(), usEventsWindowFrom, 0, 0, 0, ds.Shanghai)
	if done == bj.Format(time.DateOnly) || !bj.Before(next) {
		next = next.AddDate(0, 0, 1)
	}
	return next
}
