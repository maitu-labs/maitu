package job

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/engine"
	"market-thermometer/internal/market"
	"market-thermometer/internal/notify"
	"market-thermometer/internal/store"
)

// 推送设置项（存 meta 表）。默认关闭。
const (
	// SettingSignals：实盘信号推送总开关（"on" 为开）。
	SettingSignals = "notify.signals"
	// SettingSignalsSince：打开开关时的最新交易日，只推送晚于它的事件，避免把历史事件补推一遍。
	SettingSignalsSince = "notify.signals_since"
	// SettingWeekly：周报开关（"on" 为开），与信号开关独立。
	SettingWeekly = "notify.weekly"
	// SettingDaily：每日盘后收盘简报开关（"on" 为开）。
	SettingDaily           = "notify.daily"
	SettingDailyBrief      = "notify.daily_brief"
	SettingDailyBriefModel = "notify.daily_brief_model"
	// SettingOpsAlerts：运维告警开关（"on" 为开），盘口采集中断、同步失败、熔断等异常立即推送。
	SettingOpsAlerts = "notify.ops"
	// SettingLinks：外发消息里带打开本站页面的链接，默认开，"off" 为关。
	SettingLinks = "notify.links"
	// SettingScheduleStart / SettingScheduleDeadline：A 股每日调度窗口（北京时间 HH:MM，默认 17:30 / 22:00）。
	SettingScheduleStart    = "schedule.start"
	SettingScheduleDeadline = "schedule.deadline"
	// SettingPushTiming：v6-W3（方案 0.5 C1）“信号表现”表里择时信号一行的推送开关。仅 SetTrackPush 写入 on/off，未设置时默认关；
	// 仍受信号推送总开关（SettingSignals）管：总开关关着时这一行开着也不推。
	SettingPushTiming = "notify.track.timing"
)

// timingPushEvents 是“择时信号”一行的推送开关管的事件（温度计状态机的观察、警戒与正式信号）；估值档切换不受它管。
var timingPushEvents = map[string]bool{
	engine.EvArmedBottom: true, engine.EvArmedTop: true, engine.EvBuyDip: true, engine.EvSellPeak: true,
}

// TrackPushEnabled 读“信号表现”某一行的推送开关；不可配置的行返回 configurable=false。
func TrackPushEnabled(ctx context.Context, st *store.Store, kind string) (enabled, configurable bool, err error) {
	if kind != store.SignalTiming {
		return false, false, nil
	}
	v, err := st.Setting(ctx, SettingPushTiming)
	return v == "on", true, err
}

// SetTrackPush 设置“信号表现”某一行的推送开关；不可配置的行返回 false。
func SetTrackPush(ctx context.Context, st *store.Store, kind string, on bool) (bool, error) {
	if kind != store.SignalTiming {
		return false, nil
	}
	v := "off"
	if on {
		v = "on"
	}
	return true, st.SetSetting(ctx, SettingPushTiming, v)
}

// TrackLineFunc 返回推送末尾的表现行（方案 0.5 C1），例如“回测 20 次，20 日平均跑输随机买入 2.2%；上线到期 0/30”。
// 返回空串表示不附（读取失败等）；不能因为它让推送失败。
type TrackLineFunc func(ctx context.Context, eventType string) string

// pushEvents 是需要推送的强提醒事件（设计文档 §7）。
var pushEvents = map[string]bool{
	engine.EvArmedBottom: true, engine.EvArmedTop: true,
	engine.EvBuyDip: true, engine.EvSellPeak: true, engine.EvTierChange: true,
}

// Pusher 把信号事件与周报推送到已启用的渠道；按 notify_log 去重，可重复调用。
type Pusher struct {
	mu    sync.RWMutex
	store *store.Store
	env   notify.Env
	mkt   market.Market
	now   func() time.Time
	track TrackLineFunc

	onFailure func()        // 有消息最终没发出去（SetOnFailure）
	accessURL func() string // 本站访问地址（SetAccessURL），推送里的链接用它拼
	wake      chan struct{} // 叫醒 RunDeliveries
}

func NewPusher(st *store.Store, env notify.Env, mkt market.Market) *Pusher {
	return &Pusher{store: st, env: env, mkt: mkt, now: time.Now, wake: make(chan struct{}, 1)}
}

// SetEnv 热更新推送环境的直连与代理 HTTP Client。
func (p *Pusher) SetEnv(env notify.Env) {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.env = env
	p.mu.Unlock()
}

// SetTrackLine 挂上推送末尾战绩行的生成函数（Web 服务用它复用信号表现页的回测缓存）；nil 表示不附。
func (p *Pusher) SetTrackLine(fn TrackLineFunc) {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.track = fn
	p.mu.Unlock()
}

// trackLine 只给正式底部 / 顶部信号附战绩：观察级信号、观察警戒事件不计入战绩，附上会误导。
func (p *Pusher) trackLine(ctx context.Context, e storedEvent) string {
	if e.Observe || (e.Type != engine.EvBuyDip && e.Type != engine.EvSellPeak) {
		return ""
	}
	p.mu.RLock()
	fn := p.track
	p.mu.RUnlock()
	if fn == nil {
		return ""
	}
	return fn(ctx, e.Type)
}

func (p *Pusher) getEnv() notify.Env {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.env
}

// ChannelResult 是单个渠道的发送结果。
type ChannelResult struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Kind  string `json:"kind"`
	Error string `json:"error,omitempty"`
	// Detail 是对方返回的原文（已擦掉渠道地址与密钥）。
	Detail string `json:"detail,omitempty"`
	// Retrying 为 true 表示这次没发出去，但已排进重试队列。
	Retrying bool `json:"retrying,omitempty"`
}

// SendAlert 发送一条运维告警（受 SettingOpsAlerts 开关控制，按 key + 时间槽去重避免刷屏）。
func (p *Pusher) SendAlert(ctx context.Context, key, title string, lines []string) {
	p.SendAlertWithin(ctx, 0, key, title, lines)
}

// SendAlertWithin 同 SendAlert，但只在 ttl 内重试（例如限时确认的提案，过期再推没有意义）；ttl 为 0 用默认时限。
func (p *Pusher) SendAlertWithin(ctx context.Context, ttl time.Duration, key, title string, lines []string) {
	if p == nil {
		return
	}
	on, err := p.on(ctx, SettingOpsAlerts)
	if err != nil || !on {
		return
	}
	chs, err := p.enabledChannels(ctx)
	if err != nil || len(chs) == 0 {
		return
	}
	now := p.now()
	// 同一告警键在 30 分钟时间窗口内只发一次
	slot := now.Unix() / 1800
	dedupeKey := fmt.Sprintf("alert:%s:%d", key, slot)
	if sent, err := p.store.NotifySent(ctx, dedupeKey); err != nil || sent {
		return
	}
	msg := notify.Message{
		Title: title,
		Lines: append(append([]string(nil), lines...), "时间："+now.In(ds.Shanghai).Format("2006-01-02 15:04:05")),
	}
	p.DeliverTo(ctx, chs, Outgoing{Key: dedupeKey, Category: NotifyOps, Message: msg, TTL: ttl})
}

// SendResearchBrief sends once per trade date and channel, retaining failed channels for another attempt.
func (p *Pusher) SendResearchBrief(ctx context.Context, date string, message notify.Message) error {
	channels, err := p.enabledChannels(ctx)
	if err != nil {
		return err
	}
	var failures []error
	for _, c := range channels {
		key := fmt.Sprintf("research-brief:%s:%d", date, c.ID)
		sent, err := p.store.NotifySent(ctx, key)
		if err != nil {
			return err
		}
		if sent {
			continue
		}
		result := p.DeliverTo(ctx, []store.NotifyChannel{c}, Outgoing{Key: key, Category: NotifyDaily, Message: message, Again: true})[0]
		if result.Error != "" && !result.Retrying {
			failures = append(failures, fmt.Errorf("投研简报发送失败，渠道 ID %d", c.ID))
		}
	}
	return errors.Join(failures...)
}

// PushReport 是一次推送检查的摘要。
type PushReport struct {
	Sent     []string // 已推送的消息标题
	Retrying []string // 第一次没发出去、已排队重试的消息标题
	Skipped  string   // 未推送的原因（开关关闭、无渠道等），仅供日志
}

// Dispatch 检查最新交易日的强提醒事件与周报，向全部已启用渠道推送尚未推送过的消息。
// 只要有一个渠道发送成功就算已推送；连不上、限流等由发送队列接着重试；全部渠道都不能重试（地址错等）时返回错误，下次调用再发。
func (p *Pusher) Dispatch(ctx context.Context) (PushReport, error) {
	var rep PushReport
	signals, err := p.on(ctx, SettingSignals)
	if err != nil {
		return rep, err
	}
	weekly, err := p.on(ctx, SettingWeekly)
	if err != nil {
		return rep, err
	}
	daily, err := p.on(ctx, SettingDaily)
	if err != nil {
		return rep, err
	}
	if !signals && !weekly && !daily {
		rep.Skipped = "信号推送、每日简报与周报均未开启"
		return rep, nil
	}
	chs, err := p.enabledChannels(ctx)
	if err != nil {
		return rep, err
	}
	if len(chs) == 0 {
		rep.Skipped = "没有启用的推送渠道"
		return rep, nil
	}
	params, err := p.store.ActiveParams(ctx, p.now())
	if err != nil {
		return rep, err
	}
	version := params.Version()
	last, phase, err := p.store.LatestPhase(ctx, p.mkt.ID, version)
	if err != nil || last == "" {
		return rep, err
	}
	lastT, _ := time.Parse("2006-01-02", last)
	days, err := p.store.Scores(ctx, p.mkt.ID, version, lastT.AddDate(0, 0, -14).Format("2006-01-02"), "")
	if err != nil {
		return rep, err
	}
	if len(days) == 0 {
		return rep, nil
	}
	events, err := p.events(ctx, version)
	if err != nil {
		return rep, err
	}
	day := days[len(days)-1]

	var msgs []keyed
	if signals {
		since, err := p.store.Setting(ctx, SettingSignalsSince)
		if err != nil {
			return rep, err
		}
		timingOn, _, err := TrackPushEnabled(ctx, p.store, store.SignalTiming)
		if err != nil {
			return rep, err
		}
		for _, e := range events {
			if e.Date == last && e.Date > since && pushEvents[e.Type] {
				if timingPushEvents[e.Type] && !timingOn {
					continue // “信号表现”里择时信号一行的推送关了
				}
				key := fmt.Sprintf("event:%s:%s:%s", p.mkt.ID, e.Date, e.Type)
				if sent, err := p.store.NotifySent(ctx, key); err != nil {
					return rep, err
				} else if sent {
					continue // 已推送过：不必再算战绩行
				}
				msgs = append(msgs, keyed{key, eventMessage(e, day, version, p.trackLine(ctx, e), params.Weights)})
			}
		}
	}
	// 每日盘后收盘简报：每个最新交易日推送一次（仅对最近 72 小时内的交易日触发，防止历史回填刷屏）。
	if daily && p.now().In(ds.Shanghai).Sub(lastT) < 72*time.Hour {
		msgs = append(msgs, keyed{
			fmt.Sprintf("daily:%s:%s", p.mkt.ID, last),
			p.buildDailyMessage(ctx, days, events, phase, version, params.Weights),
		})
	}
	// 周报：最新交易日是周五，且是最近几天的数据（避免数据陈旧时补发旧周报）。周五休市的那一周不发。
	if weekly && lastT.Weekday() == time.Friday && p.now().In(ds.Shanghai).Sub(lastT) < 72*time.Hour {
		y, w := lastT.ISOWeek()
		msgs = append(msgs, keyed{fmt.Sprintf("weekly:%s:%d-W%02d", p.mkt.ID, y, w), weeklyMessage(days, events, phase, version)})
	}

	var errs []error
	for _, km := range msgs {
		sent, err := p.store.NotifySent(ctx, km.key)
		if err != nil {
			return rep, err
		}
		if sent {
			continue
		}
		results := p.DeliverTo(ctx, chs, Outgoing{Key: km.key, Category: NotifyDaily, Message: km.msg, Again: true})
		ok, retrying, summary := 0, 0, make([]string, 0, len(results))
		for _, r := range results {
			switch {
			case r.Error == "":
				ok++
			case r.Retrying:
				retrying++
			default:
				summary = append(summary, r.Name+"："+r.Error)
			}
		}
		if ok == 0 && retrying > 0 {
			rep.Retrying = append(rep.Retrying, km.msg.Title)
			continue
		}
		if ok == 0 {
			errs = append(errs, fmt.Errorf("%s 推送失败：%s", km.msg.Title, strings.Join(summary, "；")))
			continue
		}
		rep.Sent = append(rep.Sent, km.msg.Title)
	}
	return rep, errors.Join(errs...)
}

type keyed struct {
	key string
	msg notify.Message
}

// SetSignals 打开或关闭信号推送；打开时把水位线设为当前最新交易日，更早的事件永不推送。
func (p *Pusher) SetSignals(ctx context.Context, on bool) error {
	return p.SaveNotifySettings(ctx, &on, map[string]string{})
}

// SaveNotifySettings 将推送开关与水位线、调度窗口放进同一事务。重复开启不移动水位线。
func (p *Pusher) SaveNotifySettings(ctx context.Context, signals *bool, values map[string]string) error {
	if signals != nil {
		values[SettingSignals] = ""
		if *signals {
			values[SettingSignals] = "on"
			already, err := p.on(ctx, SettingSignals)
			if err != nil {
				return err
			}
			if !already {
				params, err := p.store.ActiveParams(ctx, p.now())
				if err != nil {
					return err
				}
				last, _, err := p.store.LatestPhase(ctx, p.mkt.ID, params.Version())
				if err != nil {
					return err
				}
				values[SettingSignalsSince] = last
			}
		}
	}
	return p.store.SetSettings(ctx, values)
}

func (p *Pusher) on(ctx context.Context, key string) (bool, error) {
	v, err := p.store.Setting(ctx, key)
	return v == "on", err
}

func (p *Pusher) enabledChannels(ctx context.Context) ([]store.NotifyChannel, error) {
	all, err := p.store.NotifyChannels(ctx)
	if err != nil {
		return nil, err
	}
	var out []store.NotifyChannel
	for _, c := range all {
		if c.Enabled {
			out = append(out, c)
		}
	}
	return out, nil
}

// storedEvent 是 signal_event.payload_json 的结构（数值缺失时为 null）。
type storedEvent struct {
	Date    string   `json:"date"`
	Type    string   `json:"type"`
	Reason  string   `json:"reason"`
	Observe bool     `json:"observe"`
	Close   *float64 `json:"close"`
	TS      *float64 `json:"tS"`
	V       *float64 `json:"v"`
	Tier    string   `json:"tier"`
}

func (p *Pusher) events(ctx context.Context, version string) ([]storedEvent, error) {
	raw, err := p.store.Events(ctx, p.mkt.ID, version)
	if err != nil {
		return nil, err
	}
	out := make([]storedEvent, 0, len(raw))
	for _, r := range raw {
		var e storedEvent
		if err := json.Unmarshal(r, &e); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, nil
}

// ---- 文案：只做客观描述（设计文档 §7），不出现“建议”“胜率”等字样 ----

var (
	eventText = map[string]string{
		engine.EvArmedBottom: "进入底部观察区", engine.EvArmedTop: "进入顶部警戒区",
		engine.EvBuyDip: "底部信号", engine.EvSellPeak: "顶部信号",
		engine.EvDisarmed: "解除观察/警戒", engine.EvTierChange: "估值档切换", engine.EvDegraded: "数据降级",
	}
	eventIcon = map[string]string{
		engine.EvArmedBottom: "🟡", engine.EvArmedTop: "🟡", engine.EvBuyDip: "🟢", engine.EvSellPeak: "🔴", engine.EvTierChange: "🔵",
	}
	tierText  = map[string]string{engine.TierCheap: "便宜", engine.TierFair: "合理", engine.TierExpensive: "昂贵"}
	phaseText = map[string]string{
		string(engine.PhaseIdle): "平稳观望", string(engine.PhaseBottomArmed): "底部观察区", string(engine.PhaseTopArmed): "顶部警戒区",
		string(engine.PhaseBottomCooldown): "底部信号静默期", string(engine.PhaseTopCooldown): "顶部信号静默期",
	}
)

const disclaimer = "以上为指标的客观描述，不构成投资建议。"

// eventMessage 组一条信号推送；track 非空时在免责声明前附一行回测与上线表现（方案 0.5 C1）。
func eventMessage(e storedEvent, d engine.Day, version, track string, weights [4]float64) notify.Message {
	title := fmt.Sprintf("%s【脉图投研 · %s】%s", eventIcon[e.Type], eventText[e.Type], e.Date)
	reason := e.Reason
	if e.Type == engine.EvTierChange {
		for k, v := range tierText {
			reason = strings.ReplaceAll(reason, k, v)
		}
	}
	lines := []string{
		"**沪深300**：" + money(d.Close),
		"**估值**：" + valuation(d),
		"**择时温度** T_s：" + num(d.TS, 1),
		dims(d),
		"**规则**：" + reason,
	}
	if e.Observe {
		lines = append(lines, "估值处于昂贵档，此底部信号仅作观察。")
	}
	if d.Degraded || engine.NoScore(d) {
		lines = append(lines, degradedLine(d, weights))
	}
	if track != "" {
		lines = append(lines, "**这类信号**："+track)
	}
	lines = append(lines, disclaimer+"参数版本 "+version+"。")
	return notify.Message{Title: title, Lines: lines}
}

func weeklyMessage(days []engine.Day, events []storedEvent, phase, version string) notify.Message {
	last := days[len(days)-1]
	lastT, _ := time.Parse("2006-01-02", last.Date)
	monday := lastT.AddDate(0, 0, -int(lastT.Weekday()-time.Monday)).Format("2006-01-02")
	var week []engine.Day
	prevClose := math.NaN()
	for _, d := range days {
		if d.Date >= monday {
			week = append(week, d)
		} else {
			prevClose = d.Close
		}
	}
	lo, hi := math.Inf(1), math.Inf(-1)
	for _, d := range week {
		if !math.IsNaN(d.TS) {
			lo, hi = math.Min(lo, d.TS), math.Max(hi, d.TS)
		}
	}
	change := ""
	if prevClose > 0 {
		change = fmt.Sprintf("（本周 %+.2f%%）", (last.Close/prevClose-1)*100)
	}
	tsLine := fmt.Sprintf("**择时温度** T_s：周初 %s → 周末 %s", num(week[0].TS, 1), num(last.TS, 1))
	if !math.IsInf(lo, 0) {
		tsLine += fmt.Sprintf("（周内 %.1f ~ %.1f）", lo, hi)
	}
	var evs []string
	for _, e := range events {
		if e.Date >= monday && e.Date <= last.Date && e.Type != engine.EvDegraded {
			evs = append(evs, fmt.Sprintf("%s %s", e.Date[5:], eventText[e.Type]))
		}
	}
	evLine := "**本周事件**：无"
	if len(evs) > 0 {
		evLine = "**本周事件**：" + strings.Join(evs, "，")
	}
	lines := []string{
		"**沪深300**：" + money(last.Close) + change,
		"**估值**：" + valuation(last),
		tsLine,
		dims(last),
		"**状态机**：" + phaseLabel(phase),
		evLine,
		disclaimer + "参数版本 " + version + "。",
	}
	return notify.Message{Title: fmt.Sprintf("📊【脉图投研 · 周报】%s ~ %s", monday, last.Date), Lines: lines}
}

// SendDailyNow 立即生成并向所有已启用渠道试推一份最新交易日的收盘简报（不受开关与去重限制，供界面一键预览）。
func (p *Pusher) SendDailyNow(ctx context.Context) ([]ChannelResult, error) {
	chs, err := p.enabledChannels(ctx)
	if err != nil {
		return nil, err
	}
	if len(chs) == 0 {
		return nil, errors.New("请先添加并启用至少一个消息推送渠道")
	}
	params, err := p.store.ActiveParams(ctx, p.now())
	if err != nil {
		return nil, err
	}
	version := params.Version()
	last, phase, err := p.store.LatestPhase(ctx, p.mkt.ID, version)
	if err != nil {
		return nil, err
	}
	if last == "" {
		return nil, errors.New("本地尚无大盘温度数据，请先在「数据同步」执行一次同步")
	}
	lastT, _ := time.Parse("2006-01-02", last)
	days, err := p.store.Scores(ctx, p.mkt.ID, version, lastT.AddDate(0, 0, -14).Format("2006-01-02"), "")
	if err != nil || len(days) == 0 {
		return nil, errors.New("无法读取最新交易日打分结果")
	}
	events, _ := p.events(ctx, version)
	msg := p.buildDailyMessage(ctx, days, events, phase, version, params.Weights)
	return p.DeliverTo(ctx, chs, Outgoing{Key: fmt.Sprintf("test:daily:%d", p.now().UnixNano()), Category: NotifyTest, Message: msg}), nil
}

func (p *Pusher) buildDailyMessage(ctx context.Context, days []engine.Day, events []storedEvent, phase, version string, weights [4]float64) notify.Message {
	last := days[len(days)-1]
	chg := ""
	if len(days) >= 2 && days[len(days)-2].Close > 0 {
		chg = fmt.Sprintf("（当日 %+.2f%%）", (last.Close/days[len(days)-2].Close-1)*100)
	}
	tempFeel := "中性温和"
	switch {
	case last.TS <= 20:
		tempFeel = "极寒冰点"
	case last.TS <= 38:
		tempFeel = "偏冷蓄势"
	case last.TS >= 80:
		tempFeel = "沸腾过热"
	case last.TS >= 65:
		tempFeel = "偏热活跃"
	}

	// 计算模型参考总仓位（估值底仓 + 最近信号加减仓）
	refPos := 0.60
	switch last.Tier {
	case engine.TierCheap:
		refPos = 0.80
	case engine.TierExpensive:
		refPos = 0.30
	}
	for i := len(events) - 1; i >= 0; i-- {
		switch events[i].Type {
		case engine.EvBuyDip:
			refPos = math.Min(1.0, refPos+0.20)
			i = -1
		case engine.EvSellPeak:
			refPos = math.Max(0.0, refPos-0.30)
			i = -1
		}
	}

	var todayEvs []string
	for _, e := range events {
		if e.Date == last.Date && e.Type != engine.EvDegraded {
			todayEvs = append(todayEvs, eventText[e.Type])
		}
	}
	sigLine := "**择时状态**：" + phaseLabel(phase)
	if len(todayEvs) > 0 {
		sigLine += "（今日触发：" + strings.Join(todayEvs, "、") + "）"
	} else {
		sigLine += "（今日无新信号，维持纪律即可）"
	}

	lines := []string{
		"**沪深300**：" + money(last.Close) + chg,
		fmt.Sprintf("**大盘温度**：%s°（%s）｜**估值水位**：%s", num(last.TS, 1), tempFeel, valuation(last)),
		fmt.Sprintf("**模型参考总仓位**：%.0f%%", refPos*100),
		dims(last),
		sigLine,
	}
	if last.Degraded || engine.NoScore(last) {
		lines = append(lines, degradedLine(last, weights))
	}

	// 附加自选股/ETF 当日涨跌速览
	if watched, err := p.store.StockWatched(ctx); err == nil && len(watched) > 0 {
		type mover struct {
			label string
			ret   float64
		}
		var movers []mover
		secs := make([]store.Security, 0, len(watched))
		for _, w := range watched {
			if w.Kind == "stock" || w.Kind == "fund" {
				secs = append(secs, store.Security{Kind: w.Kind, Code: w.Code})
			}
		}
		names, _ := p.store.SecurityNames(ctx, secs)
		for _, s := range secs {
			bars, err := p.store.StockBars(ctx, s.Code, last.Date[:4]+"-01-01")
			if err != nil || len(bars) < 2 {
				continue
			}
			b1, b0 := bars[len(bars)-1], bars[len(bars)-2]
			if b0.Close <= 0 || b1.Mult <= 0 {
				continue
			}
			r := (b1.Close*b1.Mult/b0.Close - 1) * 100
			nm := names[s.Kind+":"+s.Code]
			if nm == "" {
				nm = s.Code
			}
			movers = append(movers, mover{fmt.Sprintf("%s %+.2f%%", nm, r), r})
		}
		if len(movers) > 0 {
			// 简单按涨跌幅降序排列取代表项
			for i := 0; i < len(movers); i++ {
				for j := i + 1; j < len(movers); j++ {
					if movers[j].ret > movers[i].ret {
						movers[i], movers[j] = movers[j], movers[i]
					}
				}
			}
			limit := min(4, len(movers))
			parts := make([]string, limit)
			for i := range limit {
				parts[i] = movers[i].label
			}
			lines = append(lines, "**自选表现**："+strings.Join(parts, " · "))
		}
	}

	lines = append(lines, disclaimer+"参数版本 "+version+"。")
	return notify.Message{
		Title: fmt.Sprintf("🌅【脉图投研 · 每日收盘简报】%s", last.Date),
		Lines: lines,
	}
}

func phaseLabel(p string) string {
	if t, ok := phaseText[p]; ok {
		return t
	}
	return "—"
}

func valuation(d engine.Day) string {
	t := tierText[d.Tier]
	if t == "" {
		t = "—"
	}
	s := fmt.Sprintf("%s（V %s", t, num(d.V, 1))
	if !math.IsNaN(d.ERP) {
		s += fmt.Sprintf("，ERP %.2f%%", d.ERP*100)
	}
	return s + "）"
}

// degradedLine（v7 H2/H3）：降级日写明缺哪个维度、按几维计算；温度没算出（缺两维及以上）时直说今天没有温度。
// 缺的是两融、流通市值这类次日发布的数据时说明原因。weights 是当前参数的维度权重（权重为 0 的维度不算缺）。
func degradedLine(d engine.Day, weights [4]float64) string {
	missing := engine.MissingDims(d, weights)
	enabled := 0
	for _, w := range weights {
		if w > 0 {
			enabled++
		}
	}
	if engine.NoScore(d) {
		why := "启用的维度缺两个及以上"
		if len(missing) > 0 {
			why = "缺「" + strings.Join(missing, "、") + "」维度"
			if allLagged(missing) {
				why += "；两融、流通市值是交易所次日发布的数据，今天还没取到"
			}
		}
		return "⚠ 今天的温度没算出（" + why + "），不显示温度、本日不武装、不触发；数据补齐后自动重算。"
	}
	if len(missing) == 0 {
		return "⚠ 当日估值用了备用来源，数据不完整，本日不武装、不触发。"
	}
	lagged := true
	for k, name := range engine.DimNames {
		if slices.Contains(missing, name) && !engine.LaggedDims[k] {
			lagged = false
		}
	}
	why := ""
	if lagged {
		why = "（两融、流通市值是交易所次日发布的数据，今天还没取到）"
	}
	return fmt.Sprintf("⚠ 当日缺「%s」维度，按 %d 维计算%s，本日不武装、不触发。", strings.Join(missing, "、"), enabled-len(missing), why)
}

// allLagged：缺的维度是否全是用到 T+1 滞后数据的维度（engine.LaggedDims）。
func allLagged(missing []string) bool {
	for k, name := range engine.DimNames {
		if slices.Contains(missing, name) && !engine.LaggedDims[k] {
			return false
		}
	}
	return len(missing) > 0
}

func dims(d engine.Day) string {
	// v7 H3：维度名与 degradedLine、页面同一套（engine.DimNames），同一条推送里不混用两套叫法。
	return fmt.Sprintf("%s T1 %s｜%s T2 %s｜%s T3 %s｜%s T4 %s",
		engine.DimNames[0], num(d.T[0], 0), engine.DimNames[1], num(d.T[1], 0), engine.DimNames[2], num(d.T[2], 0), engine.DimNames[3], num(d.T[3], 0))
}

func num(x float64, digits int) string {
	if math.IsNaN(x) {
		return "—"
	}
	return fmt.Sprintf("%.*f", digits, x)
}

// money 格式化价格，带千分位：3933 → 3,933.00。
func money(x float64) string {
	if math.IsNaN(x) {
		return "—"
	}
	s := fmt.Sprintf("%.2f", x)
	intPart, frac := s[:len(s)-3], s[len(s)-3:]
	var b strings.Builder
	for i, c := range intPart {
		if i > 0 && (len(intPart)-i)%3 == 0 && intPart[i-1] != '-' {
			b.WriteByte(',')
		}
		b.WriteRune(c)
	}
	return b.String() + frac
}
