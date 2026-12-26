package job

import (
	"context"
	"errors"
	"log"
	"sync"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/datasource/events"
	"market-thermometer/internal/store"
)

// EventSource 是写入 corporate_event.source 的联网事件来源标记。
const EventSource = store.CorporateEventSource

// 同步范围。
const (
	EventScopeWatch  = "watchlist" // 自选 + 组合持仓（默认）
	EventScopeMarket = "market"    // 全市场近期
)

var (
	ErrEventSyncBusy     = errors.New("事件同步正在进行，请稍后")
	ErrEventSyncCooldown = errors.New("距上次同步不足 3 分钟，请稍后再试（防止触发数据源封禁）")
)

// EventFetcher 抓取一类事件（events.Client 实现）。
type EventFetcher interface {
	Fetch(ctx context.Context, kind events.Kind, q events.Query) ([]events.Event, error)
}

// EventKindReport 是单类事件的同步结果；Error 非空不影响其余类型。
type EventKindReport struct {
	Kind     events.Kind `json:"kind"`
	Label    string      `json:"label"`
	Fetched  int         `json:"fetched"`
	Kept     int         `json:"kept"`
	Inserted int         `json:"inserted"`
	Error    string      `json:"error,omitempty"`
}

// EventSyncReport 是一次事件同步的统计。
type EventSyncReport struct {
	Scope    string            `json:"scope"`
	Codes    int               `json:"codes"`
	Inserted int               `json:"inserted"`
	Kinds    []EventKindReport `json:"kinds"`
	Message  string            `json:"message,omitempty"`
	Started  time.Time         `json:"startedAt"`
	Finished time.Time         `json:"finishedAt"`
}

// EventSyncer 把财报预约 / 业绩预告 / 解禁 / 增减持 / 回购 / 机构调研幂等写入本地日历。
// 为避免批量请求触发封 IP，不逐只查询：每类事件按全市场近期时间窗取一次（东财限速串行，财报预约另按报告期复查），
// 再按范围在本地过滤。同一时间只允许一次同步，两次同步至少间隔 3 分钟。
type EventSyncer struct {
	st       *store.Store
	fetch    EventFetcher
	now      func() time.Time
	logf     func(string, ...any)
	cooldown time.Duration

	reminderMu sync.Mutex
	pusher     *Pusher
	publish    func(CalendarDigest)
	runMu      sync.Mutex
	mu         sync.Mutex
	lastRun    time.Time
	lastDay    string
	attempts   int
}

func NewEventSyncer(st *store.Store, fetch EventFetcher) *EventSyncer {
	return &EventSyncer{st: st, fetch: fetch, now: time.Now, logf: log.Printf, cooldown: 3 * time.Minute}
}

// eventWindows 返回每类事件的时间窗与条数上限。
func eventWindows(now time.Time) map[events.Kind]events.Query {
	today := now.In(ds.Shanghai)
	day := func(d int) string { return today.AddDate(0, 0, d).Format(time.DateOnly) }
	return map[events.Kind]events.Query{
		events.KindAppointment: {From: day(0), To: day(30), Limit: 12000},
		events.KindForecast:    {From: day(-30), To: day(0), Limit: 2000},
		events.KindLockup:      {From: day(-7), To: day(90), Limit: 2000},
		events.KindHolder:      {From: day(-30), To: day(0), Limit: 1000},
		events.KindBuyback:     {From: day(-30), To: day(0), Limit: 500},
		events.KindSurvey:      {From: day(-30), To: day(0), Limit: 2000},
	}
}

// WatchCodes 返回自选、组合与模拟盘持仓中的 A 股 / 场内基金代码。
func WatchCodes(ctx context.Context, st *store.Store) (map[string]string, error) {
	codes, _, err := EventWatchScope(ctx, st)
	return codes, err
}

// EventWatchScope 同时返回日历事件范围和是否有自选。仅有持仓时保留事件，不显示自选检查提示。
func EventWatchScope(ctx context.Context, st *store.Store) (map[string]string, bool, error) {
	return eventScope(ctx, st, true)
}

func eventScope(ctx context.Context, st *store.Store, includePending bool) (map[string]string, bool, error) {
	codes := map[string]string{}
	watched, err := st.StockWatched(ctx)
	if err != nil {
		return nil, false, err
	}
	for _, item := range watched {
		if item.Kind == store.SecStock || item.Kind == store.SecFund {
			codes[item.Code] = item.Kind
		}
	}
	hasWatch := len(codes) > 0
	portfolios, err := st.Portfolios(ctx)
	if err != nil {
		return nil, false, err
	}
	for _, p := range portfolios {
		for _, item := range p.Items {
			if item.Kind == store.SecStock || item.Kind == store.SecFund {
				codes[item.Code] = item.Kind
			}
		}
	}
	// 模拟盘持仓也算“持仓”（V15）：组合与模拟盘页的持仓事件依赖这里把它们纳入同步范围。
	held, err := st.SimPositionCodes(ctx, includePending)
	if err != nil {
		return nil, false, err
	}
	for code, kind := range held {
		if kind == store.SecStock || kind == store.SecFund {
			codes[code] = kind
		}
	}
	return codes, hasWatch, nil
}

// Sync 执行一次同步。kinds 为空表示全部类型。
func (e *EventSyncer) Sync(ctx context.Context, scope string, kinds []events.Kind) (EventSyncReport, error) {
	if scope == "" {
		scope = EventScopeWatch
	}
	rep := EventSyncReport{Scope: scope, Started: e.now()}
	if scope != EventScopeWatch && scope != EventScopeMarket {
		return rep, errors.New("scope 只能是 watchlist 或 market")
	}
	if !e.runMu.TryLock() {
		return rep, ErrEventSyncBusy
	}
	defer e.runMu.Unlock()
	e.mu.Lock()
	if !e.lastRun.IsZero() && e.now().Sub(e.lastRun) < e.cooldown {
		e.mu.Unlock()
		return rep, ErrEventSyncCooldown
	}
	e.mu.Unlock()
	if len(kinds) == 0 {
		kinds = events.AllKinds
	}
	var filter map[string]string
	if scope == EventScopeWatch {
		codes, err := WatchCodes(ctx, e.st)
		if err != nil {
			return rep, err
		}
		if len(codes) == 0 {
			rep.Message = "自选与组合持仓为空，未发起联网请求"
			rep.Finished = e.now()
			return rep, nil
		}
		filter = codes
		rep.Codes = len(codes)
	}
	e.mu.Lock()
	e.lastRun = e.now()
	e.mu.Unlock()
	windows := eventWindows(e.now())
	failed := 0
	var reminders []events.Event
	for _, kind := range kinds {
		kr := EventKindReport{Kind: kind, Label: kind.Label()}
		q, ok := windows[kind]
		if !ok {
			kr.Error = "未知事件类型"
			rep.Kinds = append(rep.Kinds, kr)
			failed++
			continue
		}
		if kind == events.KindAppointment {
			upcoming, err := e.syncAppointments(ctx, q, filter, &kr)
			if err != nil {
				kr.Error = err.Error()
				failed++
			}
			reminders = append(reminders, upcoming...)
			rep.Inserted += kr.Inserted
			rep.Kinds = append(rep.Kinds, kr)
			continue
		}
		evs, err := e.fetch.Fetch(ctx, kind, q)
		if err != nil {
			kr.Error = err.Error()
			rep.Kinds = append(rep.Kinds, kr)
			failed++
			if ctx.Err() != nil {
				break
			}
			continue
		}
		kr.Fetched = len(evs)
		rows := make([]store.CorporateEvent, 0, len(evs))
		for _, ev := range evs {
			secKind := store.SecStock
			if filter != nil {
				k, ok := filter[ev.Code]
				if !ok {
					continue
				}
				secKind = k
			} else if ds.KindOf(ev.Code) == ds.KindFund {
				secKind = store.SecFund
			}
			title := ev.Title
			if ev.Name != "" {
				title = ev.Name + " " + title
			}
			rows = append(rows, store.CorporateEvent{ReminderName: ev.Name, ReminderGroup: ev.Group, Kind: secKind, Code: ev.Code, Type: string(ev.Kind), Date: ev.Date, Title: title, Source: EventSource})
		}
		kr.Kept = len(rows)
		var n int
		switch {
		case kind == events.KindLockup && kr.Fetched >= q.Limit:
			err = errors.New("解禁记录达到查询上限，已保留上次结果")
		case kind == events.KindLockup:
			n, err = e.st.ReplaceSyncedEvents(ctx, string(kind), filter, q.From, q.To, rows, e.now())
		default:
			n, err = e.st.InsertSyncedCorporateEvents(ctx, rows, e.now())
		}
		if err != nil {
			kr.Error = err.Error()
			failed++
		} else if kind == events.KindLockup {
			reminders = append(reminders, evs...)
		}
		kr.Inserted = n
		rep.Inserted += n
		rep.Kinds = append(rep.Kinds, kr)
	}
	rep.Finished = e.now()
	e.recordCheck(ctx, rep, filter, windows)
	if len(reminders) > 0 {
		if err := e.remind(ctx, reminders, rep.Finished, true); err != nil {
			e.logf("日历提醒失败：%v", err)
		}
	}
	if failed == len(kinds) {
		return rep, errors.New("全部事件子源同步失败")
	}
	return rep, nil
}

// Run 每天北京时间 18:00 后同步，失败时利用后续半小时轮次有界重试。
func (e *EventSyncer) Run(ctx context.Context) {
	t := time.NewTicker(30 * time.Minute)
	defer t.Stop()
	for {
		e.runDaily(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (e *EventSyncer) runDaily(ctx context.Context) {
	now := e.now().In(ds.Shanghai)
	if now.Hour() < 18 {
		e.RecheckReminders(ctx)
		return
	}
	day := now.Format(time.DateOnly)
	e.mu.Lock()
	if e.lastDay != day {
		e.lastDay = day
		e.attempts = 0
	}
	const maxAttempts = 4
	if e.attempts >= maxAttempts {
		e.mu.Unlock()
		e.RecheckReminders(ctx)
		return
	}
	e.attempts++
	e.mu.Unlock()
	rep, err := e.Sync(ctx, EventScopeWatch, nil)
	failed := err != nil
	for _, k := range rep.Kinds {
		if k.Error != "" {
			failed = true
		}
	}
	if failed {
		if err != nil {
			e.logf("事件日历自动同步失败：%v", err)
		}
		e.RecheckReminders(ctx)
		return
	}
	e.mu.Lock()
	e.attempts = maxAttempts
	e.mu.Unlock()
	if rep.Inserted > 0 {
		e.logf("事件日历自动同步：新增 %d 条（自选+持仓 %d 只）", rep.Inserted, rep.Codes)
	}
}
