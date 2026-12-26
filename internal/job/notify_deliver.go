package job

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/notify"
	"market-thermometer/internal/store"
)

// 所有外发消息的唯一发送路径：告警、策略巡检、简报、周报、资讯、运维告警与 Polymarket 提案都经 Pusher.Deliver / Enqueue。
//
//   - 每条消息在每个渠道上各一行（store.notify_delivery），先落库再发；失败只重试没发成功的那个渠道。
//   - 只重试可能自己好的错误（连不上、超时、5xx、限流），间隔递增；地址错、签名错等直接记失败。
//   - 每类消息有时限，过了就放弃并记录：迟到很久的告警比没有更误导人。
//   - 等待重试的消息重启后接着发。正在发送的那一刻进程没了，不知道对方收没收到，记为失败、不重发（宁可少一次，不重复）；
//     正常关停会先等在途的那次发完（最多 sendShutdownGrace）。超时重试有极小概率重复：对方收到了但没来得及回应。

// 消息类别，决定时限与设置页发送记录里的叫法（web/src/notifyDelivery.ts）。
const (
	NotifyAlert    = "alert"    // 盯盘、复合告警
	NotifyStrategy = "strategy" // 策略收盘信号
	NotifyDaily    = "daily"    // 择时信号、收盘简报、投研简报、周报
	NotifyNews     = "news"
	NotifyOps      = "ops"  // 运维告警、熔断、Polymarket 提案
	NotifyTest     = "test" // 用户点的测试与试发：只发一次，结果当场显示
)

var deliveryTTL = map[string]time.Duration{
	NotifyAlert: 10 * time.Minute, NotifyNews: 30 * time.Minute, NotifyOps: 30 * time.Minute,
	NotifyStrategy: 4 * time.Hour, NotifyDaily: 4 * time.Hour, // 且不晚于当天的调度截止，见 expiry
}

// deliveryBackoff 是第 1、2、3…次失败后等多久再试；用完后一直按最后一档，直到超过时限放弃。
var deliveryBackoff = []time.Duration{10 * time.Second, 30 * time.Second, time.Minute, 2 * time.Minute, 5 * time.Minute, 10 * time.Minute, 20 * time.Minute, 30 * time.Minute}

const (
	sendTimeout       = 20 * time.Second
	sendShutdownGrace = 5 * time.Second
	deliveryLease     = time.Minute // 认领有效期，须大于 sendTimeout
	deliveryPoll      = 15 * time.Second
	dailyGrace        = 10 * time.Minute
	deliveryKeep      = 30 * 24 * time.Hour
	lostReason        = "发送途中服务中断，不确定对方是否收到，没有重发"
)

// Outgoing 是一条待外发的消息。
type Outgoing struct {
	Key      string // 唯一标识：同一 Key 在同一渠道只发一次
	Category string
	Message  notify.Message
	At       time.Time     // 事情发生的时间，时限从这里算；零值为现在
	TTL      time.Duration // 时限；0 按类别取默认
	// Again 为 true 时，同一 Key 之前放弃过的可以重新发（同步任务每 30 分钟重试时补发）。
	Again bool
	// StrategyID 大于 0 时，消息末尾带上这条策略的链接。
	StrategyID int64
}

// SetOnFailure 登记“最终没发出去”的回调（Web 服务据此在站内提示）；测试与试发不触发。
func (p *Pusher) SetOnFailure(fn func()) {
	p.mu.Lock()
	p.onFailure = fn
	p.mu.Unlock()
}

// Enqueue 把消息登记给所有启用的渠道，由 RunDeliveries 发送，不等结果；适合不能被网络拖住的调用方（盘中告警评估）。
func (p *Pusher) Enqueue(ctx context.Context, out Outgoing) error {
	chs, err := p.enabledChannels(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, c := range chs {
		_, _, err := p.addDelivery(ctx, c, out, p.now())
		errs = append(errs, err)
	}
	p.wakeDeliveries()
	return errors.Join(errs...)
}

// Deliver 向所有启用的渠道发送并返回第一次的结果；可重试的失败已排进队列，结果里 Retrying 为 true。
func (p *Pusher) Deliver(ctx context.Context, out Outgoing) ([]ChannelResult, error) {
	chs, err := p.enabledChannels(ctx)
	if err != nil {
		return nil, err
	}
	return p.DeliverTo(ctx, chs, out), nil
}

// DeliverTo 同 Deliver，只发给指定渠道。先给所有渠道写好记录再逐个发：前一个刚发成功就重启时，后面的渠道有记录，重启后会补发。
func (p *Pusher) DeliverTo(ctx context.Context, chs []store.NotifyChannel, out Outgoing) []ChannelResult {
	type entry struct {
		row   store.NotifyDelivery
		added bool
		err   error
	}
	entries := make([]entry, len(chs))
	// 这一轮由本函数自己发，NextAt 留出发完全部渠道的时间，免得 RunDeliveries 抢着发。
	hold := p.now().Add(time.Duration(len(chs))*sendTimeout + deliveryPoll)
	for i, c := range chs {
		e := &entries[i]
		e.row, e.added, e.err = p.addDelivery(ctx, c, out, hold)
	}
	results := make([]ChannelResult, 0, len(chs))
	for i, c := range chs {
		r := ChannelResult{ID: c.ID, Name: c.Name, Kind: c.Kind}
		row, err := entries[i].row, entries[i].err
		if err == nil && entries[i].added && ctx.Err() == nil { // 正在关停就不再开始新的发送，留给重启后
			now := p.now()
			switch claimed, claimErr := p.store.ClaimDeliveryByID(ctx, row.ID, now, now.Add(deliveryLease)); {
			case claimErr == nil:
				row = p.attempt(ctx, c, claimed)
			case !errors.Is(claimErr, sql.ErrNoRows): // ErrNoRows：发送循环已经接手，算在重试
				err = claimErr
			}
		}
		switch {
		case err != nil:
			r.Error = "登记发送记录失败：" + err.Error()
		case row.Status == store.DeliveryFailed:
			r.Error, r.Detail = row.Error, row.Detail
		case row.Status != store.DeliverySent:
			r.Error, r.Detail, r.Retrying = row.Error, row.Detail, true
			if r.Error == "" {
				r.Error = "已排队，稍后发送"
			}
		}
		results = append(results, r)
	}
	return results
}

// expiry 是这条消息最晚发到什么时候。每日这一类（简报、周报、择时信号、策略信号）不晚于当天的调度截止（默认 22:00），
// 免得半夜才推到手机上；截止前后才登记的留 dailyGrace，至少能重试几次。
func (p *Pusher) expiry(ctx context.Context, out Outgoing, now time.Time) time.Time {
	at, ttl := out.At, out.TTL
	if at.IsZero() {
		at = now
	}
	if ttl > 0 {
		return at.Add(ttl)
	}
	end := at.Add(deliveryTTL[out.Category])
	if out.Category != NotifyDaily && out.Category != NotifyStrategy {
		return end
	}
	local := now.In(ds.Shanghai)
	_, deadline := ScheduleWindow(ctx, p.store, DefaultScheduleStart, DefaultScheduleDeadline)
	limit := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, ds.Shanghai).Add(deadline)
	if grace := now.Add(dailyGrace); grace.After(limit) {
		limit = grace
	}
	if end.After(limit) {
		return limit
	}
	return end
}

func (p *Pusher) addDelivery(ctx context.Context, c store.NotifyChannel, out Outgoing, next time.Time) (store.NotifyDelivery, bool, error) {
	body, err := json.Marshal(out.Message)
	if err != nil {
		return store.NotifyDelivery{}, false, err
	}
	now := p.now()
	return p.store.AddDelivery(ctx, store.NotifyDelivery{Key: out.Key, Category: out.Category, ChannelID: c.ID, ChannelName: c.Name,
		Title: deliveryTitle(out.Message), Message: string(body), Status: store.DeliveryPending,
		CreatedAt: now.UnixMilli(), NextAt: next.UnixMilli(), ExpiresAt: p.expiry(ctx, out, now).UnixMilli()}, out.Again)
}

// deliveryTitle 是发送记录里显示的标题：告警、资讯的标题都一样，带上正文第一行才分得清。
func deliveryTitle(m notify.Message) string {
	title := m.Title
	if len(m.Lines) > 0 && (m.Title == alertPushTitle || m.Title == newsPushTitle) {
		title += " · " + m.Lines[0]
	}
	return truncateText(strings.ReplaceAll(title, "**", ""), 120)
}

// attempt 发送一条已认领的消息并写入结果，返回更新后的行。
func (p *Pusher) attempt(ctx context.Context, c store.NotifyChannel, row store.NotifyDelivery) store.NotifyDelivery {
	var msg notify.Message
	err := json.Unmarshal([]byte(row.Message), &msg)
	if err == nil {
		if !p.linksOn(ctx) { // 发送时再判断：关掉开关后，已经排着队的也不带
			msg.Link = notify.Link{}
		}
		err = p.sendOnce(ctx, c, msg)
	}
	now := p.now()
	next := now
	row.Detail = errorDetail(err)
	switch retry, after := notify.Retryable(err); {
	case err == nil:
		row.Status, row.Error = store.DeliverySent, ""
	case ctx.Err() != nil && errors.Is(err, context.Canceled):
		row.Status, row.Error = store.DeliveryFailed, lostReason
	case row.Category == NotifyTest || !retry:
		row.Status, row.Error = store.DeliveryFailed, truncateText(err.Error(), 200)
	default:
		row.Status, row.Error = store.DeliveryPending, truncateText(err.Error(), 200)
		next = now.Add(max(deliveryBackoff[min(row.Attempts, len(deliveryBackoff))-1], after))
		if next.UnixMilli() > row.ExpiresAt {
			row.Status = store.DeliveryFailed
			row.Error = fmt.Sprintf("试了 %d 次没发出去，已超过有效时间，不再重试。最后一次：%s", row.Attempts, row.Error)
		}
	}
	return p.finish(ctx, row, next, now)
}

// errorDetail 取对方返回的原文；没有原文（自己写的说明、配置没填全）时为空。
func errorDetail(err error) string {
	var se *notify.SendError
	if !errors.As(err, &se) {
		return ""
	}
	return truncateText(se.Detail, 300)
}

// finish 写入结果并返回更新后的行。关停时 ctx 已取消，结果仍要写进去，否则重启后会当成“发送途中中断”。
func (p *Pusher) finish(ctx context.Context, row store.NotifyDelivery, next, now time.Time) store.NotifyDelivery {
	row.NextAt, row.UpdatedAt = next.UnixMilli(), now.UnixMilli()
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if row.Status == store.DeliverySent && row.Category != NotifyTest {
		if err := p.store.LogNotify(wctx, store.NotifyLog{Key: row.Key, Title: row.Title, Result: row.ChannelName + "：成功"}, now); err != nil {
			log.Printf("推送去重记录写入失败：%v", err)
		}
	}
	if err := p.store.FinishDelivery(wctx, row); err != nil {
		log.Printf("推送结果写入失败，渠道 ID %d：%v", row.ChannelID, err)
	}
	switch row.Status {
	case store.DeliveryPending:
		log.Printf("推送失败，渠道 ID %d，第 %d 次，%v 后重试：%s %s", row.ChannelID, row.Attempts, next.Sub(now), row.Error, row.Detail)
		p.wakeDeliveries()
	case store.DeliveryFailed:
		log.Printf("推送没有发出，渠道 ID %d：%s %s", row.ChannelID, row.Error, row.Detail)
		if row.Category != NotifyTest {
			p.notifyFailure()
		}
	}
	return row
}

func (p *Pusher) notifyFailure() {
	p.mu.RLock()
	fn := p.onFailure
	p.mu.RUnlock()
	if fn != nil {
		fn()
	}
}

// sendOnce 发送一次。关停（ctx 取消）时给在途请求 sendShutdownGrace 收尾，尽量知道结果。
func (p *Pusher) sendOnce(ctx context.Context, c store.NotifyChannel, m notify.Message) error {
	n, err := notify.Build(c.Kind, c.Config, p.getEnv())
	if err != nil {
		return err
	}
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sendTimeout)
	defer cancel()
	stop := context.AfterFunc(ctx, func() {
		timer := time.NewTimer(sendShutdownGrace)
		defer timer.Stop()
		select {
		case <-timer.C:
			cancel()
		case <-sctx.Done():
		}
	})
	defer stop()
	err = n.Send(sctx, m)
	if err != nil && errors.Is(sctx.Err(), context.Canceled) {
		return context.Canceled
	}
	return err
}

func (p *Pusher) wakeDeliveries() {
	select {
	case p.wake <- struct{}{}:
	default:
	}
}

// RunDeliveries 发送排队与到点重试的消息，直到 ctx 结束；重启后从库里接着发。渠道之间互不等待：一个渠道卡住不影响其他渠道。
func (p *Pusher) RunDeliveries(ctx context.Context) {
	var wg sync.WaitGroup
	defer wg.Wait()
	var mu sync.Mutex
	busy := map[int64]bool{}
	var pruned time.Time
	for ctx.Err() == nil {
		now := p.now()
		if lost, err := p.store.FailLostDeliveries(ctx, lostReason, now); err != nil && ctx.Err() == nil {
			log.Printf("推送队列检查失败：%v", err)
		} else if len(lost) > 0 {
			p.notifyFailure()
		}
		if now.Sub(pruned) >= 24*time.Hour {
			if err := p.store.PruneDeliveries(ctx, now.Add(-deliveryKeep)); err == nil {
				pruned = now
			}
		}
		due, err := p.store.DueDeliveryChannels(ctx, now)
		if err != nil && ctx.Err() == nil {
			log.Printf("推送队列读取失败：%v", err)
		}
		for _, id := range due {
			mu.Lock()
			skip := busy[id]
			busy[id] = true
			mu.Unlock()
			if skip {
				continue
			}
			wg.Go(func() {
				defer func() {
					if r := recover(); r != nil {
						log.Printf("推送渠道 ID %d panic：%v", id, r)
					}
					mu.Lock()
					delete(busy, id)
					mu.Unlock()
				}()
				p.drainChannel(ctx, id)
			})
		}
		wait := deliveryPoll
		if at, err := p.store.NextDeliveryAt(ctx); err == nil && at > 0 {
			wait = min(wait, max(time.UnixMilli(at).Sub(p.now()), time.Second))
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
		case <-p.wake:
		case <-timer.C:
		}
		timer.Stop()
	}
}

// drainChannel 逐条发完某渠道到点的消息；渠道已删除、停用或消息过了时限的直接记失败。
func (p *Pusher) drainChannel(ctx context.Context, id int64) {
	for ctx.Err() == nil {
		now := p.now()
		row, err := p.store.ClaimDelivery(ctx, id, now, now.Add(deliveryLease))
		if err != nil {
			if !errors.Is(err, sql.ErrNoRows) && ctx.Err() == nil {
				log.Printf("推送队列认领失败：%v", err)
			}
			return
		}
		c, err := p.store.NotifyChannel(ctx, id)
		reason := ""
		switch {
		case errors.Is(err, sql.ErrNoRows):
			reason = "渠道已删除"
		case err != nil: // 读库失败：放回去，下一轮再试
			p.finish(ctx, withStatus(row, store.DeliveryPending, "读取渠道失败"), now.Add(deliveryPoll), now)
			return
		case !c.Enabled:
			reason = "渠道已停用"
		case now.UnixMilli() > row.ExpiresAt:
			reason = "已超过有效时间，没有再发"
			if row.Error != "" {
				reason += "。上一次：" + row.Error
			}
		}
		if reason != "" {
			row.Attempts--
			p.finish(ctx, withStatus(row, store.DeliveryFailed, reason), now, now)
			continue
		}
		keep, err := p.filterCalendar(ctx, &row, now)
		if err != nil {
			row.Attempts--
			p.finish(ctx, withStatus(row, store.DeliveryPending, "读取日历提醒范围失败"), now.Add(deliveryPoll), now)
			return
		}
		if !keep {
			if err := p.store.DiscardCalendarDelivery(ctx, row.ID); err != nil {
				log.Printf("取消日历投递失败：%v", err)
			}
			continue
		}
		p.attempt(ctx, c, row)
	}
}

func withStatus(row store.NotifyDelivery, status, reason string) store.NotifyDelivery {
	row.Status, row.Error = status, reason
	return row
}
