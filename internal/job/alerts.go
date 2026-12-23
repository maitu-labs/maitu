package job

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"market-thermometer/internal/config"
	"market-thermometer/internal/datasource"
	"market-thermometer/internal/engine"
	"market-thermometer/internal/indicator"
	"market-thermometer/internal/market"
	"market-thermometer/internal/notify"
	"market-thermometer/internal/store"
)

type AlertEngine struct {
	store             *store.Store
	hub               *LiveQuoteHub
	now               func() time.Time
	reload            chan struct{}
	watchFailures     chan watchSignal
	watchRetryBase    time.Duration
	dates             chan string
	send              func(context.Context, Outgoing)
	link              func(kind, code, name string) notify.Link
	watchLoopHook     func()
	watchStatusMu     sync.RWMutex
	watchStatuses     map[string]AlertWatchStatus
	compositeMu       sync.Mutex
	compositeRules    map[int64]store.CompositeAlert
	compositeReadings map[int64]map[int]compositeReading
	perpMu            sync.Mutex
	perpConfig        func() config.CryptoPerp
	perpEvery         time.Duration
	// v8-G4：每只美股最近一次在常规时段内收到报价的时刻（规则表“上次取到”；记收到的时刻，延迟报价、冷门股没成交都不算断），
	// 与最近一次收到可评估报价（session=regular 且不早于当天开盘）的时刻（规则表“今晚尚未收到实时报价”）。
	usMu   sync.Mutex
	usLast map[string]time.Time
	usEval map[string]time.Time
	// v8-G4：美股当天的常规时段（按美东日期缓存，10 分钟内不重读日历），每帧判断开盘时刻不再查库。
	usDayMu sync.Mutex
	usDay   usDayCache
	// v7 H5：A 股当天是不是交易日（按北京日期缓存，10 分钟内不重读交易日历），每帧算“当日涨跌幅”基线的起点不再查库。
	cnDayMu sync.Mutex
	cnDay   cnDayCache
}

type cnDayCache struct {
	date string
	at   time.Time
	open bool
}

type usDayCache struct {
	date     string
	at       time.Time
	sessions []market.Interval
}

type watchSignal struct {
	topic      string
	generation uint64
	err        error
	healthy    bool
}

type AlertWatchStatus struct {
	Topic   string `json:"topic"`
	Message string `json:"message"`
}

type compositeReading struct {
	value float64
	at    time.Time
}

var errCompositeNoDailyValue = errors.New("复合告警条件没有本地日线口径")

type alertWatchRules struct {
	alerts     []store.PriceAlert
	composites []store.CompositeAlert
}

func NewAlertEngine(st *store.Store, hub *LiveQuoteHub, pusher *Pusher, now func() time.Time) *AlertEngine {
	return &AlertEngine{store: st, hub: hub, now: now, watchRetryBase: time.Second, reload: make(chan struct{}, 1), watchFailures: make(chan watchSignal, 16), dates: make(chan string, 1), watchStatuses: map[string]AlertWatchStatus{}, compositeRules: map[int64]store.CompositeAlert{}, compositeReadings: map[int64]map[int]compositeReading{},
		link: pusher.SecurityLink,
		// 只登记进发送队列（先落库），不在评估循环里等网络；发送与重试见 notify_deliver.go。
		send: func(ctx context.Context, out Outgoing) {
			if pusher == nil {
				return
			}
			// 触发记录已经写了，正在关停也要登记完，重启后才接得上。
			if err := pusher.Enqueue(context.WithoutCancel(ctx), out); err != nil {
				log.Printf("盯盘告警登记推送失败: %v", err)
			}
		}}
}

const alertPushTitle = "盯盘告警"

// alertTriggerTime 是外发消息里唯一的时间，A 股、美股、加密一致：“触发时间：北京 12-23 22:54:10”，美股后面附美东时间（日期不同时带日期）。
// 不写报价时间：两个时间并排看不出各是什么，延迟行情下还会差几分钟；延迟本身在正文里写明。
func alertTriggerTime(at time.Time, us bool) string {
	bj := at.In(datasource.Shanghai)
	text := "触发时间：北京 " + bj.Format("01-02 15:04:05")
	if us {
		ny, layout := at.In(market.USMeta.Location()), "15:04"
		if ny.Day() != bj.Day() {
			layout = "01-02 15:04"
		}
		text += "（美东 " + ny.Format(layout) + "）"
	}
	return text
}

// push 把一条触发记录交给外发：带触发时间（重试后可能晚到几分钟）和对应证券页面的链接；kind、code 为空时不带链接。
func (e *AlertEngine) push(ctx context.Context, entry store.PriceAlertLog, kind, code string) {
	at := time.UnixMilli(entry.TriggeredAt)
	name := entry.Name
	if name == "" || entry.Kind == "composite" {
		name = code
	}
	text := entry.Push
	if text == "" {
		text = entry.Message
	}
	e.send(ctx, Outgoing{Key: fmt.Sprintf("alert:%d", entry.ID), Category: NotifyAlert, At: at, Message: notify.Message{
		Title: alertPushTitle,
		Lines: []string{text, alertTriggerTime(at, entry.Kind == "us")},
		Link:  e.link(kind, code, name),
	}})
}

// compositeTarget 返回复合告警对应的证券：所有条件都是同一只时才有，跨证券的不知道该打开哪一页。
func compositeTarget(a store.CompositeAlert) (kind, code string) {
	for i, c := range a.Conditions {
		if i > 0 && (c.Kind != kind || c.Code != code) {
			return "", ""
		}
		kind, code = c.Kind, c.Code
	}
	return kind, code
}

func (e *AlertEngine) Reload() {
	select {
	case e.reload <- struct{}{}:
	default:
	}
}

func (e *AlertEngine) QueueDaily(date string) {
	select {
	case e.dates <- date:
	default:
	}
}

func (e *AlertEngine) Run(ctx context.Context) {
	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	defer func() { cancel(); wg.Wait() }()
	wg.Go(func() { e.runPerpLoop(ctx) })
	wg.Go(func() {
		for ctx.Err() == nil {
			select {
			case <-ctx.Done():
			case day := <-e.dates:
				func() {
					defer func() {
						if recovered := recover(); recovered != nil {
							log.Printf("盯盘告警收盘评估 %s panic: %v", day, recovered)
						}
					}()
					dailyCtx, cancel := context.WithTimeout(ctx, time.Minute)
					defer cancel()
					if err := e.EvaluateDaily(dailyCtx, day); err != nil && ctx.Err() == nil {
						log.Printf("盯盘告警收盘评估 %s: %v", day, err)
					}
				}()
			}
		}
	})

	type subscription struct {
		cancel     context.CancelFunc
		rules      alertWatchRules
		generation uint64
	}
	type watchHealth struct {
		rules    alertWatchRules
		failures int
		retryAt  time.Time
		isolated bool
	}
	subs := map[string]subscription{}
	health := map[string]watchHealth{}
	var nextGeneration uint64
	for ctx.Err() == nil {
		if e.watchLoopHook != nil {
			e.watchLoopHook()
		}
		for {
			select {
			case signal := <-e.watchFailures:
				current, ok := subs[signal.topic]
				if !ok || current.generation != signal.generation {
					continue
				}
				state := health[signal.topic]
				if signal.healthy {
					state.failures = 0
					state.retryAt = time.Time{}
					health[signal.topic] = state
					continue
				}
				current.cancel()
				delete(subs, signal.topic)
				state.rules = current.rules
				state.failures++
				if state.failures >= 5 {
					state.isolated = true
					state.retryAt = time.Time{}
					health[signal.topic] = state
					log.Printf("盯盘告警实时评估 %s 连续失败 %d 次，已暂停该标的告警", signal.topic, state.failures)
					e.publishWatchStatus(signal.topic, "该标的告警已暂停：评估异常", true)
				} else {
					delay := e.watchRetryBase
					if delay <= 0 {
						delay = time.Second
					}
					for attempt := 1; attempt < state.failures; attempt++ {
						delay *= 2
					}
					if delay > 5*time.Minute {
						delay = 5 * time.Minute
					}
					state.retryAt = time.Now().Add(delay)
					health[signal.topic] = state
					log.Printf("盯盘告警实时评估 %s %v，%v 后重试（连续失败 %d 次）", signal.topic, signal.err, delay, state.failures)
				}
			default:
				goto watchFailuresDrained
			}
		}
	watchFailuresDrained:
		alerts, err := e.store.PriceAlerts(ctx, true)
		composites, compositeErr := e.store.CompositeAlerts(ctx)
		if err == nil && compositeErr == nil {
			e.setCompositeRules(composites)
			configured := e.alertTopics(alerts, composites)
			desired := e.activeAlertTopics(ctx, configured)
			for topic, current := range subs {
				if _, configured := configured[topic]; !configured {
					current.cancel()
					delete(subs, topic)
					if state, ok := health[topic]; ok {
						delete(health, topic)
						if state.isolated {
							e.publishWatchStatus(topic, "", false)
						}
					}
					continue
				}
				if _, active := desired[topic]; !active {
					current.cancel()
					delete(subs, topic)
				}
			}
			for topic := range health {
				if _, ok := configured[topic]; !ok {
					state := health[topic]
					delete(health, topic)
					if state.isolated {
						e.publishWatchStatus(topic, "", false)
					}
				}
			}
			for topic, rules := range desired {
				old := subs[topic]
				state := health[topic]
				if (state.isolated || state.failures > 0) && !sameAlertWatchRules(state.rules, rules) {
					wasIsolated := state.isolated
					delete(health, topic)
					state = watchHealth{}
					if wasIsolated {
						e.publishWatchStatus(topic, "该标的告警已恢复评估", false)
					}
				}
				if sameAlertWatchRules(old.rules, rules) {
					continue
				}
				if state.isolated || (!state.retryAt.IsZero() && time.Now().Before(state.retryAt)) {
					continue
				}
				// Register the new listener before releasing the old one to keep the shared poller alive.
				events, release := e.hub.Subscribe(topic)
				watchCtx, stop := context.WithCancel(ctx)
				nextGeneration++
				generation := nextGeneration
				subs[topic] = subscription{cancel: func() { stop(); release() }, rules: rules, generation: generation}
				state.retryAt = time.Time{}
				health[topic] = state
				if old.cancel != nil {
					old.cancel()
				}
				wg.Go(func() {
					healthy := false
					defer release()
					defer func() {
						if recovered := recover(); recovered != nil {
							signal := watchSignal{topic: topic, generation: generation, err: fmt.Errorf("panic: %v", recovered)}
							select {
							case e.watchFailures <- signal:
							case <-ctx.Done():
							}
							e.Reload()
						}
					}()
					e.watch(watchCtx, topic, rules, events, generation, &healthy)
				})
			}
		} else if ctx.Err() == nil {
			log.Printf("盯盘告警读取规则: %v", err)
		}
		wait := 10 * time.Second
		for _, state := range health {
			if state.retryAt.IsZero() {
				continue
			}
			if delay := time.Until(state.retryAt); delay > 0 && delay < wait {
				wait = delay
			}
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
		case <-e.reload:
		case <-timer.C:
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
	}
}

func (e *AlertEngine) alertTopics(alerts []store.PriceAlert, composites []store.CompositeAlert) map[string]alertWatchRules {
	topics := map[string]alertWatchRules{}
	cryptoSymbols := []string(nil)
	cryptoConfigured := false
	if e.hub != nil && e.hub.crypto != nil {
		cryptoSymbols, cryptoConfigured = e.hub.crypto.Symbols(), e.hub.crypto.Configured()
	}
	for _, a := range alerts {
		if a.Metric != "price" && a.Metric != "change_pct" {
			continue
		}
		a.LastTriggeredAt = 0 // Delivery updates do not change a subscription.
		if a.Kind == "us" {   // v8-G4：美股走美股报价主题，不能落进下面的 quote:{kind}:{code}（那是 A 股轮询器）
			topic := USQuoteTopicPrefix + a.Code
			rules := topics[topic]
			rules.alerts = append(rules.alerts, a)
			topics[topic] = rules
		} else if a.Kind == "crypto" {
			if cryptoConfigured && slices.Contains(cryptoSymbols, a.Code) {
				topic := "crypto:" + a.Code
				rules := topics[topic]
				rules.alerts = append(rules.alerts, a)
				topics[topic] = rules
			}
		} else {
			topic := "quote:" + a.Kind + ":" + a.Code
			rules := topics[topic]
			rules.alerts = append(rules.alerts, a)
			topics[topic] = rules
		}
	}
	for topic, rules := range e.compositeTopics(composites) {
		current := topics[topic]
		current.composites = append(current.composites, rules...)
		topics[topic] = current
	}
	return topics
}

// activeAlertTopics 从已配置的主题里挑出现在该订阅的：A 股主题（quote:）只在 A 股交易时段；
// v8-G4：美股主题（us:quote:）只在美股常规时段、且装了美股插件时订阅，收盘后退订，轮询器随之停下，不白跑。
func (e *AlertEngine) activeAlertTopics(ctx context.Context, configured map[string]alertWatchRules) map[string]alertWatchRules {
	cnTrading := e.hub != nil && e.hub.trading != nil && e.hub.trading()
	usChecked, usOpen := false, false
	active := make(map[string]alertWatchRules, len(configured))
	for topic, rules := range configured {
		if _, us := IsUSQuoteTopic(topic); us {
			if !usChecked {
				usChecked = true
				if u := e.hub.usMarket(); u != nil {
					if _, _, installed := u.Source(); installed {
						_, usOpen = usRegularOpen(ctx, u, e.now())
					}
				}
			}
			if !usOpen {
				continue
			}
		} else if strings.HasPrefix(topic, "quote:") && !cnTrading {
			continue
		}
		active[topic] = rules
	}
	return active
}

// usRegularOpen 返回 now 所在的美股常规时段的开盘时刻（按美股日历，夏令时、节假日、提前收盘都由 market.USMeta 与日历处理）；
// 不在常规时段时 ok 为 false。
func usRegularOpen(ctx context.Context, u *USMarket, now time.Time) (open time.Time, ok bool) {
	if u == nil {
		return time.Time{}, false
	}
	m := &market.USMeta
	day := u.Day(ctx, m.LocalDate(now))
	if !m.InRegularSession(now, day) {
		return time.Time{}, false
	}
	for _, iv := range m.SessionsOn(day) {
		if !now.Before(iv.Open) && now.Before(iv.Close) {
			return iv.Open, true
		}
	}
	return time.Time{}, false
}

// usAlertSample 把一条美股报价换成告警样本（v8-G4，方案 4.8）。三个条件都满足才参与评估：
//  1. 现在在美股常规时段（inSession），且报价的 session 是 regular——盘前盘后插件给的是上一次常规时段的收盘价，拿它判断会误报；
//  2. 报价时间不早于当天常规时段的开盘时刻 open（防止开盘前后拿昨天的收盘价触发，含订阅时回放的上一帧）；
//  3. 阈值条件由调用方判断。
//
// USQuote.Pct 本来就是百分数（5 表示涨 5%，见 usQuoteFrom），不再乘 100；昨收缺失时涨跌幅算不出（NaN），价格照常参与。
// 延迟报价（插件标 delayed）照常判断，不按“2 分钟内”丢弃；只拒绝比现在晚 1 分钟以上的时间戳。
func usAlertSample(q USQuote, now, open time.Time, inSession bool) (price float64, change *float64, at time.Time, ok bool) {
	if !inSession || q.Session != "regular" || q.TS <= 0 || !(q.Price > 0) || math.IsInf(q.Price, 0) {
		return 0, nil, time.Time{}, false
	}
	at = time.UnixMilli(q.TS)
	if at.Before(open) || at.Sub(now) > time.Minute {
		return 0, nil, time.Time{}, false
	}
	pct := math.NaN()
	if q.PrevClose > 0 && !math.IsNaN(q.Pct) && !math.IsInf(q.Pct, 0) {
		pct = q.Pct
	}
	return q.Price, &pct, at, true
}

// usStaleQuoteAfter：触发用的报价比现在早这么久以上（扣掉插件标的延迟）时，文案注明报价是几分钟前的，免得当成刚发生。
const usStaleQuoteAfter = 15 * time.Minute

// usQuoteTime 是美股告警站内文案里的报价时间：“报价 美东 10:31 · 北京 23:31”。写明是报价的时间：触发记录旁边另有触发时间，延迟行情下两者会差几分钟。
func usQuoteTime(at time.Time) string {
	return "报价 美东 " + at.In(market.USMeta.Location()).Format("15:04") + " · 北京 " + at.In(datasource.Shanghai).Format("15:04")
}

// usAlertNote 是美股告警文案末尾的延迟说明：“行情延迟约 15 秒”；没有延迟时为空。
// 报价比现在早 15 分钟以上（不算插件标的延迟）时再加“报价为 N 分钟前”（例如上游断了一阵、恢复前的最后一帧）。
func usAlertNote(q USQuote, at, now time.Time) string {
	var notes []string
	if q.Delayed {
		switch {
		case q.DelaySec >= 60:
			notes = append(notes, fmt.Sprintf("行情延迟约 %d 分钟", q.DelaySec/60))
		case q.DelaySec > 0:
			notes = append(notes, fmt.Sprintf("行情延迟约 %d 秒", q.DelaySec))
		default:
			notes = append(notes, "行情有延迟")
		}
	}
	delay := time.Duration(max(q.DelaySec, 0)) * time.Second
	if age := now.Sub(at); age >= usStaleQuoteAfter+delay {
		notes = append(notes, fmt.Sprintf("报价为 %d 分钟前", int(age/time.Minute)))
	}
	return strings.Join(notes, " · ")
}

// usOpenCached 同 usRegularOpen，但当天的常规时段按美东日期缓存（10 分钟内不重读日历）：watch 每收到一帧都要判断一次。
func (e *AlertEngine) usOpenCached(ctx context.Context, now time.Time) (time.Time, bool) {
	u := e.hub.usMarket()
	if u == nil {
		return time.Time{}, false
	}
	m := &market.USMeta
	date := m.LocalDate(now)
	e.usDayMu.Lock()
	c := e.usDay
	if c.date != date || c.at.IsZero() || now.Sub(c.at).Abs() > 10*time.Minute {
		c = usDayCache{date: date, at: now, sessions: m.SessionsOn(u.Day(ctx, date))}
		e.usDay = c
	}
	e.usDayMu.Unlock()
	for _, iv := range c.sessions {
		if !now.Before(iv.Open) && now.Before(iv.Close) {
			return iv.Open, true
		}
	}
	return time.Time{}, false
}

const (
	// cnDayStartClock 是 A 股“当日涨跌幅”基线起点（北京时间 09:00，距当天 0 点的时长），见 cnDayStart。
	cnDayStartClock = 9 * time.Hour
	// cnRolloverGuardSpan 是“数据源还没换日”防护从基线起点起的生效时长：到 09:30 连续竞价开盘为止。
	// 开盘前与前一天收盘完全相等的帧才跳过；09:30 及以后照常重置并比较（连续一字跌停时次日的值本来就与前一天相等）。
	cnRolloverGuardSpan = 30 * time.Minute
)

// cnDayStart 返回 at 所在北京日期的“当日涨跌幅”基线起点（交易日北京时间 09:00）；那天按交易日历不是交易日时返回零值（不重置基线）。
// 起点要早于当天任何可能参与评估的报价：A 股从 09:15 集合竞价起就评估（datasource.InCNTradingSession），
// 而报价时间允许比服务器时钟早 2 分钟（09:15 时能收到 09:13 的帧）。起点放在 09:30 或 09:15，
// 会让当天已取过的值在起点之后再被当成“新一天”重置一次，同一天推两次；前一个交易日的报价最晚 15:05，不会落在起点之后。
// 交易日历读失败时按交易日处理：止损类提醒宁可按新的一天算，也不要整天不推。
func (e *AlertEngine) cnDayStart(ctx context.Context, at time.Time) time.Time {
	local := at.In(datasource.Shanghai)
	date := local.Format(time.DateOnly)
	now := e.now()
	e.cnDayMu.Lock()
	c := e.cnDay
	if c.date != date || c.at.IsZero() || now.Sub(c.at).Abs() > 10*time.Minute {
		open, err := e.store.IsTradingDay(ctx, date)
		c = cnDayCache{date: date, at: now, open: open || err != nil}
		e.cnDay = c
	}
	e.cnDayMu.Unlock()
	if !c.open {
		return time.Time{}
	}
	return time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, datasource.Shanghai).Add(cnDayStartClock) // 北京无夏令时
}

// usPricePrefix 是美股价格前的符号：个股、ETF 写 $，指数是点数不写。
func (e *AlertEngine) usPricePrefix(ctx context.Context, code string) string {
	if sec, ok, err := e.store.IntlSecurity(ctx, USMarketID, code); err == nil && ok && sec.Type == "index" {
		return ""
	}
	return "$"
}

func (e *AlertEngine) noteUSSample(code string, at time.Time, evaluable bool) {
	e.usMu.Lock()
	defer e.usMu.Unlock()
	if e.usLast == nil {
		e.usLast, e.usEval = map[string]time.Time{}, map[string]time.Time{}
	}
	if at.After(e.usLast[code]) {
		e.usLast[code] = at
	}
	if evaluable && at.After(e.usEval[code]) {
		e.usEval[code] = at
	}
}

// USLastEvaluable 返回最近一次收到这只美股可评估报价（session=regular、不早于当天开盘）的时刻；本进程从没收到时 ok 为 false。
func (e *AlertEngine) USLastEvaluable(code string) (time.Time, bool) {
	if e == nil {
		return time.Time{}, false
	}
	e.usMu.Lock()
	defer e.usMu.Unlock()
	at, ok := e.usEval[code]
	return at, ok
}

// USLastSample 返回最近一次在常规时段内收到这只美股报价的时刻（v8-G4，规则表写“上次取到”）；本进程从没取到时 ok 为 false。
func (e *AlertEngine) USLastSample(code string) (time.Time, bool) {
	if e == nil {
		return time.Time{}, false
	}
	e.usMu.Lock()
	defer e.usMu.Unlock()
	at, ok := e.usLast[code]
	return at, ok
}

// USRegularOpen 返回 now 所在美股常规时段的开盘时刻（v8-G4，规则表判断“本时段有没有取到报价”）。
func (e *AlertEngine) USRegularOpen(ctx context.Context, now time.Time) (time.Time, bool) {
	if e == nil || e.hub == nil {
		return time.Time{}, false
	}
	return usRegularOpen(ctx, e.hub.usMarket(), now)
}

func sameAlertWatchRules(a, b alertWatchRules) bool {
	return reflect.DeepEqual(a, b)
}

func (e *AlertEngine) compositeTopics(alerts []store.CompositeAlert) map[string][]store.CompositeAlert {
	topics := map[string][]store.CompositeAlert{}
	cryptoSymbols := []string(nil)
	cryptoConfigured := true
	checkCrypto := false
	if e.hub != nil && e.hub.crypto != nil {
		cryptoSymbols, cryptoConfigured = e.hub.crypto.Symbols(), e.hub.crypto.Configured()
		checkCrypto = true
	}
	for _, alert := range alerts {
		if !alert.Enabled {
			continue
		}
		alert.LastTriggeredAt = 0 // Delivery updates do not change a subscription.
		alert.LastEvalDate = ""   // Daily evaluation bookkeeping does not change a subscription.
		if slices.ContainsFunc(alert.Conditions, func(condition store.AlertCondition) bool {
			return !isRealtimeCompositeMetric(condition.Metric)
		}) {
			continue
		}
		seen := map[string]bool{}
		for _, condition := range alert.Conditions {
			if (condition.Metric != "price" && condition.Metric != "change_pct") || strings.TrimSpace(condition.Code) == "" {
				continue
			}
			topic := ""
			if condition.Kind == "crypto" {
				if checkCrypto && (!cryptoConfigured || !slices.Contains(cryptoSymbols, condition.Code)) {
					continue
				}
				topic = "crypto:" + condition.Code
			} else if condition.Kind == "stock" || condition.Kind == "fund" || condition.Kind == "index" {
				topic = "quote:" + condition.Kind + ":" + condition.Code
			}
			if topic != "" && !seen[topic] {
				topics[topic] = append(topics[topic], alert)
				seen[topic] = true
			}
		}
	}
	return topics
}

func isRealtimeCompositeMetric(metric string) bool {
	return metric == "price" || metric == "change_pct"
}

func isRealtimeOnlyComposite(alert store.CompositeAlert) bool {
	if len(alert.Conditions) == 0 {
		return false
	}
	for _, condition := range alert.Conditions {
		if !isRealtimeCompositeMetric(condition.Metric) {
			return false
		}
	}
	return true
}

func (e *AlertEngine) setCompositeRules(alerts []store.CompositeAlert) {
	e.compositeMu.Lock()
	defer e.compositeMu.Unlock()
	next := make(map[int64]store.CompositeAlert, len(alerts))
	changed := len(e.compositeRules) != len(alerts)
	for _, alert := range alerts {
		next[alert.ID] = alert
		if current, ok := e.compositeRules[alert.ID]; !ok || !reflect.DeepEqual(current, alert) {
			changed = true
		}
	}
	if !changed {
		return
	}
	e.compositeRules = next
	e.compositeReadings = make(map[int64]map[int]compositeReading, len(alerts))
}

// The existing CN quote payload exposes its price and percentage without coupling jobs to HTTP types.
// change 是比率（0.05 表示涨 5%），与 quote.Quote、web.LiveQuote 的 ChangePct 同口径。
type alertQuote interface {
	AlertSample() (price, change float64, at time.Time, valid bool)
}

// alertSample 把一条推流事件换成告警要比较的价格与涨跌幅。涨跌幅统一成百分数（5 表示涨 5%），
// 与告警表单的“涨跌幅 (%)”、已保存的阈值和收盘复合告警（compositeDailyValue）同口径：
// A 股、场内 ETF、指数快照的 ChangePct 是比率，要 ×100；加密的 24 小时涨跌 Pct24h 本来就是百分数，不换算。
// 美股报价不在这里处理（v8-G4）：它有自己的时段与开盘条件，见 usAlertSample，watch 里单独分支。
// needTrading 为 true 时只在 A 股交易时段评估；ok 为 false 表示这条事件不参与评估。
func alertSample(data any) (price float64, change *float64, at time.Time, needTrading, ok bool) {
	switch quote := data.(type) {
	case CryptoTick:
		return quote.Price, quote.Pct24h, quote.Time, false, true
	case alertQuote:
		p, c, when, valid := quote.AlertSample()
		if !valid {
			return 0, nil, time.Time{}, true, false
		}
		pct := c * 100
		return p, &pct, when, true, true
	}
	return 0, nil, time.Time{}, false, false
}

func (e *AlertEngine) watch(ctx context.Context, topic string, rules alertWatchRules, events <-chan LiveEvent, generation uint64, healthy *bool) {
	var usPrefix *string // v8-G4：美股价格前缀，按订阅缓存
	for {
		select {
		case <-ctx.Done():
			return
		case event, ok := <-events:
			if !ok {
				return
			}
			price, change, at, needTrading, sampled := alertSample(event.Data)
			var extra store.AlertObserveExtra
			usQuote, isUS := event.Data.(USQuote)
			if isUS { // v8-G4：美股只在常规时段、且报价不早于当天开盘时评估（usAlertSample）
				now := e.now()
				open, inSession := e.usOpenCached(ctx, now)
				price, change, at, sampled = usAlertSample(usQuote, now, open, inSession)
				needTrading = false
				if inSession { // 常规时段内收到的每一帧都算“取到了”（插件在应答）；冷门股开盘后还没成交也不误报“取不到”
					e.noteUSSample(usQuote.Symbol, now, sampled)
				}
				if sampled {
					if usPrefix == nil { // 证券类型（指数不写 $）在这条订阅里只查一次
						p := e.usPricePrefix(ctx, usQuote.Symbol)
						usPrefix = &p
					}
					extra = store.AlertObserveExtra{PricePrefix: *usPrefix, QuoteTime: usQuoteTime(at), Note: usAlertNote(usQuote, at, now), DayStart: open}
				}
			} else if _, isCN := event.Data.(alertQuote); isCN && sampled {
				// v7 H5：A 股（股票、场内基金、指数）的涨跌幅也是“当日”口径，跨交易日要从 0 起算，否则前一天收在阈值外、次日开盘继续在阈值外时整天不推。
				if start := e.cnDayStart(ctx, at); !start.IsZero() {
					extra.DayStart, extra.RolloverGuardUntil = start, start.Add(cnRolloverGuardSpan)
				}
			}
			if needTrading && !e.hub.trading() {
				continue
			}
			if !sampled {
				continue
			}
			now := e.now()
			// 美股延迟报价照常判断（方案 4.8），不按“2 分钟内”丢弃；开盘条件已在 usAlertSample 里卡过。
			if price <= 0 || at.IsZero() || (!isUS && now.Sub(at) > 2*time.Minute) || at.Sub(now) > time.Minute {
				continue
			}
			for _, rule := range rules.alerts {
				value := price
				if rule.Metric == "change_pct" {
					if change == nil || math.IsNaN(*change) {
						continue
					}
					value = *change
				}
				if err := safePriceAlertObserve(e, ctx, rule, value, at, now, extra); err != nil && ctx.Err() == nil {
					log.Printf("盯盘告警 %d: %v", rule.ID, err)
				}
			}
			for _, composite := range rules.composites {
				satisfied, panicErr := safeCompositeSatisfied(e, composite, topic, price, change, at)
				if panicErr != nil {
					log.Printf("复合告警 %d 实时评估失败: %v", composite.ID, panicErr)
					continue
				}
				if !satisfied {
					continue
				}
				triggered, err := e.store.ObserveComposite(ctx, composite, true, now)
				if err != nil || !triggered {
					continue
				}
				entry, err := e.store.RecordCompositeAlert(ctx, composite, now)
				if err != nil {
					log.Printf("复合告警 %d 记录失败: %v", composite.ID, err)
					continue
				}
				RecordCompositeAlertSignal(ctx, e.store, composite, entry, now)
				e.hub.publish("alerts", nil, LiveEvent{Type: "alert_triggered", Data: entry}, "")
				kind, code := compositeTarget(composite)
				e.push(ctx, entry, kind, code)
			}
			if !*healthy {
				*healthy = true
				select {
				case e.watchFailures <- watchSignal{topic: topic, generation: generation, healthy: true}:
				case <-ctx.Done():
				}
			}
		}
	}
}

func (e *AlertEngine) compositeSatisfiedForTopic(alert store.CompositeAlert, topic string, price float64, change *float64, at time.Time) bool {
	if slices.ContainsFunc(alert.Conditions, func(condition store.AlertCondition) bool {
		return !isRealtimeCompositeMetric(condition.Metric)
	}) {
		return false
	}
	e.compositeMu.Lock()
	defer e.compositeMu.Unlock()
	if e.compositeReadings == nil {
		e.compositeReadings = map[int64]map[int]compositeReading{}
	}
	readings := e.compositeReadings[alert.ID]
	if readings == nil {
		readings = map[int]compositeReading{}
		e.compositeReadings[alert.ID] = readings
	}
	for index, condition := range alert.Conditions {
		if compositeTopic(condition) != topic {
			continue
		}
		value := price
		if condition.Metric == "change_pct" {
			if change == nil || math.IsNaN(*change) || math.IsInf(*change, 0) {
				continue
			}
			value = *change
		}
		readings[index] = compositeReading{value: value, at: at}
	}
	values := make([]bool, 0, len(alert.Conditions))
	now := at
	if e.now != nil {
		now = e.now()
	}
	for index, condition := range alert.Conditions {
		reading, ok := readings[index]
		if !ok || now.Sub(reading.at) > 2*time.Minute || reading.at.Sub(now) > time.Minute {
			values = append(values, false)
			continue
		}
		values = append(values, matchComposite(condition, reading.value))
	}
	if len(values) == 0 {
		return false
	}
	if alert.Logic == "or" {
		for _, value := range values {
			if value {
				return true
			}
		}
		return false
	}
	for _, value := range values {
		if !value {
			return false
		}
	}
	return true
}

func safeCompositeSatisfied(e *AlertEngine, alert store.CompositeAlert, topic string, price float64, change *float64, at time.Time) (satisfied bool, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("panic: %v", recovered)
		}
	}()
	return e.compositeSatisfiedForTopic(alert, topic, price, change, at), nil
}

func compositeTopic(condition store.AlertCondition) string {
	if condition.Kind == "crypto" {
		return "crypto:" + condition.Code
	}
	if condition.Kind == "stock" || condition.Kind == "fund" || condition.Kind == "index" {
		return "quote:" + condition.Kind + ":" + condition.Code
	}
	return ""
}

func (e *AlertEngine) observe(ctx context.Context, rule store.PriceAlert, value float64, at, now time.Time) error {
	return e.observeWith(ctx, rule, value, at, now, store.AlertObserveExtra{})
}

func (e *AlertEngine) observeWith(ctx context.Context, rule store.PriceAlert, value float64, at, now time.Time, extra store.AlertObserveExtra) error {
	entry, err := e.store.ObservePriceAlertWith(ctx, rule, value, at, now, extra)
	if err != nil || entry == nil {
		return err
	}
	RecordAlertSignal(ctx, e.store, *entry, now)
	e.hub.publish("alerts", nil, LiveEvent{Type: "alert_triggered", Data: *entry}, "")
	e.push(ctx, *entry, entry.Kind, entry.Code)
	return nil
}

func safePriceAlertObserve(e *AlertEngine, ctx context.Context, rule store.PriceAlert, value float64, at, now time.Time, extra store.AlertObserveExtra) (err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("告警 %d 评估 panic: %v", rule.ID, recovered)
		}
	}()
	return e.observeWith(ctx, rule, value, at, now, extra)
}

func (e *AlertEngine) WatchStatuses() []AlertWatchStatus {
	e.watchStatusMu.RLock()
	defer e.watchStatusMu.RUnlock()
	items := make([]AlertWatchStatus, 0, len(e.watchStatuses))
	for _, status := range e.watchStatuses {
		items = append(items, status)
	}
	slices.SortFunc(items, func(a, b AlertWatchStatus) int { return strings.Compare(a.Topic, b.Topic) })
	return items
}

func (e *AlertEngine) publishWatchStatus(topic, message string, paused bool) {
	e.watchStatusMu.Lock()
	if paused {
		e.watchStatuses[topic] = AlertWatchStatus{Topic: topic, Message: message}
	} else {
		delete(e.watchStatuses, topic)
	}
	e.watchStatusMu.Unlock()
	if e.hub == nil {
		return
	}
	eventType := "alert_watch_resumed"
	if paused {
		eventType = "alert_watch_paused"
	}
	e.hub.publish("alerts", nil, LiveEvent{Type: eventType, Data: AlertWatchStatus{Topic: topic, Message: message}}, "")
}

func (e *AlertEngine) EvaluateDaily(ctx context.Context, day string) error {
	date, err := time.ParseInLocation(time.DateOnly, day, datasource.Shanghai)
	if err != nil {
		return err
	}
	alerts, err := e.store.PriceAlerts(ctx, true)
	if err != nil {
		return err
	}
	type reading struct {
		value *float64
		err   error
	}
	readings := map[[3]string]reading{}
	var failures []error
	for _, a := range alerts {
		if a.Metric != "pe_pct" && a.Metric != "rsi14" {
			continue
		}
		func() {
			defer func() {
				if recovered := recover(); recovered != nil {
					failures = append(failures, fmt.Errorf("告警 %d (%s) 收盘评估 panic: %v", a.ID, a.Name, recovered))
				}
			}()
			key := [3]string{a.Kind, a.Code, a.Metric}
			data, ok := readings[key]
			if !ok {
				if a.Metric == "pe_pct" {
					data.value, data.err = e.store.StockPEPercentile(ctx, a.Code, date)
				} else {
					data.value, data.err = e.dailyRSI(ctx, a, date)
				}
				readings[key] = data
				failures = append(failures, data.err)
			}
			if data.value != nil {
				failures = append(failures, e.observe(ctx, a, *data.value, date, e.now()))
			}
		}()
	}
	if err := e.evaluateCompositeDaily(ctx, date); err != nil {
		failures = append(failures, err)
	}
	return errors.Join(failures...)
}

func (e *AlertEngine) evaluateCompositeDaily(ctx context.Context, date time.Time) error {
	return e.evaluateCompositeDailyWithValueMode(ctx, date, e.compositeDailyValue, true)
}

func safeCompositeDailyValue(dailyValue func(context.Context, store.AlertCondition, time.Time) (*float64, error), ctx context.Context, condition store.AlertCondition, date time.Time) (value *float64, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("复合告警条件 %s/%s 收盘评估 panic: %v", condition.Code, condition.Metric, recovered)
		}
	}()
	return dailyValue(ctx, condition, date)
}

func (e *AlertEngine) evaluateCompositeDailyWithValue(ctx context.Context, date time.Time, dailyValue func(context.Context, store.AlertCondition, time.Time) (*float64, error)) error {
	return e.evaluateCompositeDailyWithValueMode(ctx, date, dailyValue, false)
}

func (e *AlertEngine) evaluateCompositeDailyWithValueMode(ctx context.Context, date time.Time, dailyValue func(context.Context, store.AlertCondition, time.Time) (*float64, error), skipRealtime bool) error {
	alerts, err := e.store.CompositeAlerts(ctx)
	if err != nil {
		return err
	}
	var failures []error
	for _, alert := range alerts {
		if skipRealtime && isRealtimeOnlyComposite(alert) {
			continue
		}
		if alert.HasPerpMetric() { // 永续指标规则走周期评估（EvaluatePerp），不占用收盘评估
			continue
		}
		values := make([]bool, 0, len(alert.Conditions))
		var conditionFailures []error
		ready := true
		for _, condition := range alert.Conditions {
			value, valueErr := safeCompositeDailyValue(dailyValue, ctx, condition, date)
			if valueErr != nil {
				if errors.Is(valueErr, errCompositeNoDailyValue) {
					values = append(values, false)
					continue
				}
				conditionFailures = append(conditionFailures, valueErr)
				ready = false
				continue
			}
			if value == nil {
				ready = false
				continue
			}
			var previous float64
			hasPrevious := true
			if condition.Op == "cross_up" || condition.Op == "cross_down" {
				prior, priorErr := e.previousCompositeValue(ctx, condition, date)
				if priorErr != nil {
					conditionFailures = append(conditionFailures, priorErr)
					ready = false
					continue
				}
				if prior == nil {
					hasPrevious = false
				} else {
					previous = *prior
				}
			}
			if !hasPrevious {
				ready = false
				continue
			}
			if condition.Op == "cross_up" || condition.Op == "cross_down" {
				values = append(values, matchComposite(condition, *value, previous))
			} else {
				values = append(values, matchComposite(condition, *value))
			}
		}
		if len(conditionFailures) > 0 {
			failures = append(failures, fmt.Errorf("复合告警 %d (%s): %w", alert.ID, alert.Name, errors.Join(conditionFailures...)))
		}
		if !ready {
			continue
		}
		claimed, claimErr := e.store.ClaimCompositeDailyEvaluation(ctx, alert.ID, date.Format(time.DateOnly))
		if claimErr != nil {
			failures = append(failures, fmt.Errorf("复合告警 %d (%s) 认领: %w", alert.ID, alert.Name, claimErr))
			continue
		}
		if !claimed {
			continue
		}
		satisfied := alert.Logic == "or" && slices.Contains(values, true)
		if alert.Logic != "or" {
			satisfied = len(values) > 0 && !slices.Contains(values, false)
		}
		triggered, err := e.store.ObserveComposite(ctx, alert, satisfied, e.now())
		if err != nil || !triggered {
			if err != nil {
				failures = append(failures, err)
			}
			continue
		}
		entry, err := e.store.RecordCompositeAlert(ctx, alert, e.now())
		if err != nil {
			failures = append(failures, err)
			continue
		}
		RecordCompositeAlertSignal(ctx, e.store, alert, entry, e.now())
		e.hub.publish("alerts", nil, LiveEvent{Type: "alert_triggered", Data: entry}, "")
		kind, code := compositeTarget(alert)
		e.push(ctx, entry, kind, code)
	}
	return errors.Join(failures...)
}

func (e *AlertEngine) previousCompositeValue(ctx context.Context, condition store.AlertCondition, date time.Time) (*float64, error) {
	if condition.Kind == "stock" || condition.Kind == "fund" {
		bars, err := e.store.StockBars(ctx, condition.Code, date.AddDate(-1, 0, 0).Format(time.DateOnly))
		if err != nil {
			return nil, err
		}
		var current []datasource.StockBar
		for _, bar := range bars {
			if bar.Date > date.Format(time.DateOnly) {
				break
			}
			current = append(current, bar)
		}
		if len(current) < 2 || current[len(current)-1].Date != date.Format(time.DateOnly) {
			return nil, nil
		}
		if condition.Metric == "price" || condition.Metric == "change_pct" || condition.Metric == "ma20" || condition.Metric == "rsi14" {
			return compositeStockDailyValue(condition, current[:len(current)-1])
		}
		previousDate, err := time.ParseInLocation(time.DateOnly, current[len(current)-2].Date, datasource.Shanghai)
		if err != nil {
			return nil, err
		}
		return e.compositeDailyValue(ctx, condition, previousDate)
	}
	if condition.Metric == "thermo_tier" && condition.Kind == "index" {
		params, err := e.store.ActiveParams(ctx, date)
		if err != nil {
			return nil, err
		}
		days, err := e.store.Scores(ctx, market.CN.ID, params.Version(), date.AddDate(-1, 0, 0).Format(time.DateOnly), date.Format(time.DateOnly))
		if err != nil {
			return nil, err
		}
		for i := len(days) - 1; i >= 0; i-- {
			if days[i].Date >= date.Format(time.DateOnly) {
				continue
			}
			value := float64(map[string]int{engine.TierCheap: 1, engine.TierFair: 2, engine.TierExpensive: 3}[days[i].Tier])
			if value == 0 {
				return nil, nil
			}
			return &value, nil
		}
	}
	return nil, nil
}

func (e *AlertEngine) compositeDailyValue(ctx context.Context, condition store.AlertCondition, date time.Time) (*float64, error) {
	if condition.Metric == "thermo_tier" && condition.Kind == "index" {
		params, err := e.store.ActiveParams(ctx, date)
		if err != nil {
			return nil, err
		}
		days, err := e.store.Scores(ctx, market.CN.ID, params.Version(), date.Format(time.DateOnly), date.Format(time.DateOnly))
		if err != nil || len(days) == 0 {
			return nil, err
		}
		value := float64(map[string]int{engine.TierCheap: 1, engine.TierFair: 2, engine.TierExpensive: 3}[days[0].Tier])
		if value == 0 {
			return nil, nil
		}
		return &value, nil
	}
	if condition.Metric == "news_important" && (condition.Kind == "stock" || condition.Kind == "fund") {
		return e.newsImportanceValue(ctx, condition, date)
	}
	if condition.Kind != "stock" && condition.Kind != "fund" {
		return nil, errCompositeNoDailyValue
	}
	bars, err := e.store.StockBars(ctx, condition.Code, date.AddDate(-1, 0, 0).Format(time.DateOnly))
	if err != nil {
		return nil, err
	}
	var current []datasource.StockBar
	for _, bar := range bars {
		if bar.Date > date.Format(time.DateOnly) {
			break
		}
		current = append(current, bar)
	}
	if len(current) == 0 || current[len(current)-1].Date != date.Format(time.DateOnly) {
		return nil, nil
	}
	switch condition.Metric {
	case "price", "change_pct", "ma20", "rsi14":
		return compositeStockDailyValue(condition, current)
	case "valuation_pct":
		return e.store.StockPEPercentile(ctx, condition.Code, date)
	case "factor_rank":
		return e.store.StockFactorRank(ctx, condition.Code, date)
	case "thermo_tier":
		params, err := e.store.ActiveParams(ctx, date)
		if err != nil {
			return nil, err
		}
		days, err := e.store.Scores(ctx, market.CN.ID, params.Version(), date.Format(time.DateOnly), date.Format(time.DateOnly))
		if err != nil || len(days) == 0 {
			return nil, err
		}
		value := float64(map[string]int{engine.TierCheap: 1, engine.TierFair: 2, engine.TierExpensive: 3}[days[0].Tier])
		return &value, nil
	default:
		return nil, nil
	}
}

// newsImportanceValue 返回评估日窗口内关联新闻 / 公告的最高重要度（无新闻为 0，不阻塞整条规则）。
// 窗口终点为评估日 24:00（北京时间）与当前时刻的较早者，只查本地 news_item / news_code，不发网络请求。
func (e *AlertEngine) newsImportanceValue(ctx context.Context, condition store.AlertCondition, date time.Time) (*float64, error) {
	hours := condition.WindowHours
	if hours <= 0 {
		hours = store.DefaultNewsWindowHours
	}
	y, m, d := date.In(datasource.Shanghai).Date()
	end := time.Date(y, m, d, 0, 0, 0, 0, datasource.Shanghai).AddDate(0, 0, 1)
	if now := e.now(); now.Before(end) {
		end = now
	}
	value, err := e.store.MaxNewsImportance(ctx, condition.Code, end.Add(-time.Duration(hours)*time.Hour).UnixMilli(), end.UnixMilli())
	if err != nil {
		return nil, err
	}
	out := float64(value)
	return &out, nil
}

func compositeStockDailyValue(condition store.AlertCondition, bars []datasource.StockBar) (*float64, error) {
	if len(bars) == 0 || bars[len(bars)-1].Close <= 0 || math.IsNaN(bars[len(bars)-1].Close) || math.IsInf(bars[len(bars)-1].Close, 0) {
		return nil, nil
	}
	closes := make([]float64, 0, len(bars))
	mults := make([]float64, 0, len(bars))
	for _, bar := range bars {
		closes = append(closes, bar.Close)
		mults = append(mults, bar.Mult)
	}
	series := frontAdjustedSeries(closes, mults)
	switch condition.Metric {
	case "price":
		return &closes[len(closes)-1], nil
	case "change_pct":
		if len(series) < 2 || series[len(series)-2] == 0 {
			return nil, nil
		}
		value := (series[len(series)-1]/series[len(series)-2] - 1) * 100
		return &value, nil
	case "ma20":
		if len(series) < 20 {
			return nil, nil
		}
		var sum float64
		for _, value := range series[len(series)-20:] {
			sum += value
		}
		value := sum / 20
		return &value, nil
	case "rsi14":
		if len(series) < 15 {
			return nil, nil
		}
		value := indicator.RSI(series, 14)[len(series)-1]
		return &value, nil
	default:
		return nil, nil
	}
}

func matchComposite(condition store.AlertCondition, value float64, previous ...float64) bool {
	switch condition.Op {
	case "gte":
		return value >= condition.Threshold
	case "cross_up":
		return len(previous) > 0 && previous[0] < condition.Threshold && value >= condition.Threshold
	case "gt":
		return value > condition.Threshold
	case "lte":
		return value <= condition.Threshold
	case "cross_down":
		return len(previous) > 0 && previous[0] > condition.Threshold && value <= condition.Threshold
	case "lt":
		return value < condition.Threshold
	default:
		return false
	}
}

// frontAdjustedSeries builds a pre-adjusted series anchored to the latest raw close.
// The multiplier at i describes the corporate action between i-1 and i.
func frontAdjustedSeries(close, mult []float64) []float64 {
	if len(close) == 0 {
		return nil
	}
	filteredClose := make([]float64, 0, len(close))
	filteredMult := make([]float64, 0, len(close))
	pendingMult := 1.0
	for i, value := range close {
		if value <= 0 || math.IsNaN(value) || math.IsInf(value, 0) {
			if i < len(mult) && mult[i] > 0 && !math.IsNaN(mult[i]) && !math.IsInf(mult[i], 0) {
				pendingMult *= mult[i]
			}
			continue
		}
		factor := pendingMult
		if i < len(mult) && mult[i] > 0 && !math.IsNaN(mult[i]) && !math.IsInf(mult[i], 0) {
			factor *= mult[i]
		}
		filteredClose = append(filteredClose, value)
		filteredMult = append(filteredMult, factor)
		pendingMult = 1
	}
	out := append([]float64(nil), filteredClose...)
	for i := len(out) - 2; i >= 0; i-- {
		factor := 1.0
		if i+1 < len(filteredMult) && filteredMult[i+1] > 0 {
			factor = filteredMult[i+1]
		}
		out[i] = out[i+1] * filteredClose[i] / (filteredClose[i+1] * factor)
	}
	return out
}

func (e *AlertEngine) dailyRSI(ctx context.Context, a store.PriceAlert, date time.Time) (*float64, error) {
	var closes []float64
	if a.Kind == "crypto" {
		// Daily crypto candles use UTC and must have closed by the evaluation time.
		end := date.Add(12 * time.Hour).UTC().Truncate(24 * time.Hour).UnixMilli()
		bars, err := e.store.KlinesBefore(ctx, a.Code, "1d", end, 250)
		if err != nil || len(bars) == 0 || bars[len(bars)-1].T != end-24*time.Hour.Milliseconds() {
			return nil, err
		}
		for _, b := range bars {
			closes = append(closes, b.Close)
		}
	} else {
		bars, err := e.store.StockBars(ctx, a.Code, date.AddDate(-1, 0, 0).Format(time.DateOnly))
		if err != nil {
			return nil, err
		}
		day := date.Format(time.DateOnly)
		var dates []string
		var raw, mults []float64
		for _, b := range bars {
			if b.Date > day {
				break
			}
			dates, raw, mults = append(dates, b.Date), append(raw, b.Close), append(mults, b.Mult)
		}
		if len(dates) == 0 || dates[len(dates)-1] != day {
			return nil, nil
		}
		if raw[len(raw)-1] <= 0 || math.IsNaN(raw[len(raw)-1]) || math.IsInf(raw[len(raw)-1], 0) {
			return nil, nil
		}
		closes = frontAdjustedSeries(raw, mults)
	}
	if len(closes) < 15 {
		return nil, nil
	}
	rsi := indicator.RSI(closes, 14)
	return &rsi[len(rsi)-1], nil
}
