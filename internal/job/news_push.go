package job

import (
	"context"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"market-thermometer/internal/config"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/notify"
	"market-thermometer/internal/store"
)

// N7 突发新闻推送：NewsHub 保存后的 changed 条目经 Submit 进入带缓冲队列，
// 由独立 goroutine（Run）消费，采集路径永不阻塞；缓冲满时丢弃并计数。
// 去重用 notify_log（key=news:<clusterKey>），跨进程重启不重复；
// 每渠道 10 分钟窗口最多即时推 5 条，超出条目在窗口结束时合并成一条摘要。
// 窗口内容只在内存，进程退出即丢失（不补推），见 docs/handoff.md。

const (
	newsPushBuffer      = 1024
	newsPushWindow      = 10 * time.Minute
	newsPushWindowLimit = 5
	newsPushSummaryMax  = 5
)

// NewsPushStats 是推送组件的累计计数，供一次性命令与 dry-run 报告。
// Pushed/Queued/Summarized 按渠道消息计：单渠道时即条目数。
type NewsPushStats struct {
	Triggered  int64 `json:"triggered"`
	Pushed     int64 `json:"pushed"`
	Queued     int64 `json:"queued"`
	Summarized int64 `json:"summarized"`
	Deduped    int64 `json:"deduped"`
	Muted      int64 `json:"muted"`
	Dropped    int64 `json:"dropped"`
}

// pushWindow 是单个渠道的限频窗口。只由 Run 循环或 Drain 单线程访问。
type pushWindow struct {
	start   time.Time
	count   int
	pending []ds.NewsItem
}

type NewsPusher struct {
	store    *store.Store
	channels func(context.Context) ([]store.NotifyChannel, error)
	send     func(context.Context, []store.NotifyChannel, Outgoing) []ChannelResult
	now      func() time.Time
	cfgFn    func() config.NewsPush
	notifyFn func() config.NewsNotify
	interest func(context.Context) map[string]struct{}

	ch        chan ds.NewsItem
	tickEvery time.Duration
	windows   map[int64]*pushWindow

	mu    sync.Mutex
	stats NewsPushStats
}

// NewNewsPusher 复用 Pusher 的渠道列表与 SendTo；p 为 nil 时由调用方注入 channels/send（测试）。
func NewNewsPusher(st *store.Store, p *Pusher) *NewsPusher {
	np := &NewsPusher{
		store:     st,
		now:       time.Now,
		ch:        make(chan ds.NewsItem, newsPushBuffer),
		tickEvery: 15 * time.Second,
		windows:   map[int64]*pushWindow{},
	}
	if p != nil {
		np.channels = p.enabledChannels
		np.send = p.DeliverTo
	}
	return np
}

// SetConfig 绑定热配置读取；未绑定时视为关闭。
func (p *NewsPusher) SetConfig(fn func() config.NewsPush) { p.cfgFn = fn }

// SetNotify 绑定通知偏好（news.notify）读取：机器人推送与网页悬浮通知共用同一套分类阈值与免打扰时段（V11）。
// 未绑定时按 news.push 推导（全局阈值套到每个分类、自选持仓阈值套到“与我相关”），与 V11 之前的行为一致。
func (p *NewsPusher) SetNotify(fn func() config.NewsNotify) { p.notifyFn = fn }

func (p *NewsPusher) notify(push config.NewsPush) config.NewsNotify {
	var n config.NewsNotify
	if p.notifyFn != nil {
		n = p.notifyFn()
	}
	// 未绑定，或配置还没经过 Normalize（news.notify 缺失）：按 news.push 推导，保持 V11 之前的推送口径。
	if n.Thresholds == nil {
		push.Enabled = true
		return config.DeriveNewsNotify(push).Normalized()
	}
	return n.Normalized()
}

// SetInterest 绑定自选/持仓集合读取（NewsHub 的五分钟缓存）。
func (p *NewsPusher) SetInterest(fn func(context.Context) map[string]struct{}) { p.interest = fn }

func (p *NewsPusher) cfg() config.NewsPush {
	if p.cfgFn == nil {
		return config.NewsPush{}
	}
	return p.cfgFn().Normalized()
}

func (p *NewsPusher) addStats(fn func(*NewsPushStats)) {
	p.mu.Lock()
	fn(&p.stats)
	p.mu.Unlock()
}

// Stats 返回累计计数快照。
func (p *NewsPusher) Stats() NewsPushStats {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stats
}

// Submit 非阻塞入队；开关关闭时不入队，缓冲满时丢弃并计数。
func (p *NewsPusher) Submit(item ds.NewsItem) {
	if p == nil || !p.cfg().Enabled {
		return
	}
	select {
	case p.ch <- item:
	default:
		p.addStats(func(s *NewsPushStats) { s.Dropped++ })
	}
}

// Run 与 NewsHub 共用生命周期：消费队列并周期性检查到期窗口。
// 退出时未发送的窗口内容丢弃（不补推）。
func (p *NewsPusher) Run(ctx context.Context) {
	ticker := time.NewTicker(p.tickEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case item := <-p.ch:
			p.handle(ctx, item)
		case <-ticker.C:
			p.flushDue(ctx)
		}
	}
}

// Drain 处理全部缓冲条目并强制合并所有待发摘要，供 mt news fetch 等一次性命令收尾。
func (p *NewsPusher) Drain(ctx context.Context) {
	for {
		select {
		case item := <-p.ch:
			p.handle(ctx, item)
			continue
		default:
		}
		break
	}
	now := p.now()
	chs, err := p.channels(ctx)
	if err != nil {
		log.Printf("新闻推送读取渠道失败：%v", err)
		return
	}
	enabled := make(map[int64]store.NotifyChannel, len(chs))
	for _, ch := range chs {
		enabled[ch.ID] = ch
	}
	for id, w := range p.windows {
		if ch, ok := enabled[id]; ok {
			p.flushWindow(ctx, ch, w, now)
		}
		delete(p.windows, id)
	}
}

func (p *NewsPusher) handle(ctx context.Context, item ds.NewsItem) {
	cfg := p.cfg()
	if !cfg.Enabled {
		return
	}
	// 盘中异动快讯（tdx_unusual）固定 1 分，“与我相关降一级”也不能把它推到机器人。
	if item.Source == "tdx_unusual" || item.Importance <= 0 {
		return
	}
	rules := p.notify(cfg)
	mine := false
	if p.interest != nil {
		mine = hasNewsInterest(item, p.interest(ctx))
	}
	if !rules.Allows(item.Category, item.Importance, mine) {
		return
	}
	p.addStats(func(s *NewsPushStats) { s.Triggered++ })
	now := p.now()
	if rules.Quiet(now, shanghaiLocation()) {
		p.addStats(func(s *NewsPushStats) { s.Muted++ })
		log.Printf("新闻推送处于静默时段，跳过（不补推）：%s", item.Title)
		return
	}
	clusterKey := item.ID
	if item.ClusterID != "" {
		clusterKey = item.ClusterID
	}
	key := "news:" + clusterKey
	if sent, err := p.store.NotifySent(ctx, key); err != nil {
		log.Printf("新闻推送去重查询失败：%v", err)
		return
	} else if sent {
		p.addStats(func(s *NewsPushStats) { s.Deduped++ })
		return
	}
	chs, err := p.channels(ctx)
	if err != nil {
		log.Printf("新闻推送读取渠道失败：%v", err)
		return
	}
	if len(chs) == 0 {
		return
	}
	msg := newsPushMessage(item)
	anyOK, anyQueued := false, false
	results := make([]string, 0, len(chs))
	for _, ch := range chs {
		w := p.windowFor(ctx, ch, now)
		if w.count < newsPushWindowLimit {
			if p.deliver(ctx, ch, key, msg) {
				w.count++
				anyOK = true
				results = append(results, ch.Name+"：成功")
				p.addStats(func(s *NewsPushStats) { s.Pushed++ })
			} else {
				w.pending = append(w.pending, item)
				anyQueued = true
				results = append(results, ch.Name+"：失败，转入摘要")
				p.addStats(func(s *NewsPushStats) { s.Queued++ })
			}
		} else {
			w.pending = append(w.pending, item)
			anyQueued = true
			results = append(results, ch.Name+"：限频，转入摘要")
			p.addStats(func(s *NewsPushStats) { s.Queued++ })
		}
	}
	// dry-run 不写去重记录，避免影响后续真实推送。
	if !cfg.DryRun && (anyOK || anyQueued) {
		_ = p.store.LogNotify(ctx, store.NotifyLog{Key: key, Title: item.Title, Result: strings.Join(results, "；")}, now)
	}
}

// windowFor 返回渠道当前窗口；到期时先合并旧窗口摘要再开新窗口。
func (p *NewsPusher) windowFor(ctx context.Context, ch store.NotifyChannel, now time.Time) *pushWindow {
	w := p.windows[ch.ID]
	if w == nil {
		w = &pushWindow{start: now}
		p.windows[ch.ID] = w
		return w
	}
	if now.Sub(w.start) >= newsPushWindow {
		p.flushWindow(ctx, ch, w, now)
		w.start = now
		w.count = 0
	}
	return w
}

// flushDue 合并所有到期的窗口摘要；渠道已禁用时丢弃其待发内容。
func (p *NewsPusher) flushDue(ctx context.Context) {
	if len(p.windows) == 0 {
		return
	}
	now := p.now()
	chs, err := p.channels(ctx)
	if err != nil {
		log.Printf("新闻推送读取渠道失败：%v", err)
		return
	}
	enabled := make(map[int64]store.NotifyChannel, len(chs))
	for _, ch := range chs {
		enabled[ch.ID] = ch
	}
	for id, w := range p.windows {
		if now.Sub(w.start) < newsPushWindow {
			continue
		}
		ch, ok := enabled[id]
		if !ok {
			delete(p.windows, id)
			continue
		}
		p.flushWindow(ctx, ch, w, now)
		delete(p.windows, id)
	}
}

func (p *NewsPusher) flushWindow(ctx context.Context, ch store.NotifyChannel, w *pushWindow, now time.Time) {
	if len(w.pending) == 0 {
		return
	}
	items := w.pending
	w.pending = nil
	msg := newsPushSummaryMessage(items)
	key := fmt.Sprintf("news:summary:%d:%d", ch.ID, w.start.UnixMilli())
	if p.deliver(ctx, ch, key, msg) {
		p.addStats(func(s *NewsPushStats) { s.Summarized += int64(len(items)) })
	}
}

// deliver 发送单渠道消息；已发出或已排队重试都算成功（不再放进摘要，免得发两遍）；dry-run 只打印不发送。
func (p *NewsPusher) deliver(ctx context.Context, ch store.NotifyChannel, key string, msg notify.Message) bool {
	if p.cfg().DryRun {
		log.Printf("[新闻推送 dry-run] 渠道 %s：%s", ch.Name, strings.Join(append([]string{msg.Title}, msg.Lines...), " | "))
		return true
	}
	results := p.send(ctx, []store.NotifyChannel{ch}, Outgoing{Key: key, Category: NotifyNews, Message: msg})
	if len(results) > 0 && (results[0].Error == "" || results[0].Retrying) {
		return true
	}
	if len(results) > 0 {
		log.Printf("新闻推送渠道 %s 失败：%s", ch.Name, results[0].Error)
	}
	return false
}

var newsSourceLabels = map[string]string{
	"eastmoney_101": "东方财富", "eastmoney_102": "东方财富", "eastmoney_notice": "东方财富公告",
	"sina_724": "新浪", "wallstreetcn": "华尔街见闻", "ths_724": "同花顺", "jin10": "金十",
	"okx_announce": "OKX 公告", "coindesk_rss": "CoinDesk", "cointelegraph_rss": "Cointelegraph",
	"cls_telegraph": "财联社", "cninfo_notice": "巨潮公告",
}

// NewsSourceLabel 返回新闻来源中文名（未知来源原样返回），供推送与盘后简报共用。
func NewsSourceLabel(source string) string {
	if label, ok := newsSourceLabels[source]; ok {
		return label
	}
	return source
}

const newsPushTitle = "突发新闻"

// newsPushMessage 只推标题、来源中文名、时间和链接，不推正文。
// 标题是不可信文本：按纯文本处理，Markdown 控制字符中和为全角；链接只允许 http/https。
func newsPushMessage(item ds.NewsItem) notify.Message {
	lines := []string{
		SanitizeNewsMarkdown(item.Title),
		"来源：" + NewsSourceLabel(item.Source),
		"时间：" + time.UnixMilli(item.TS).In(shanghaiLocation()).Format("2006-01-02 15:04"),
	}
	if u := safeNewsPushURL(item.URL); u != "" {
		lines = append(lines, u)
	}
	return notify.Message{Title: newsPushTitle, Lines: lines}
}

func newsPushSummaryMessage(items []ds.NewsItem) notify.Message {
	lines := []string{fmt.Sprintf("另有 %d 条突发新闻", len(items))}
	for i, item := range items {
		if i >= newsPushSummaryMax {
			break
		}
		lines = append(lines, SanitizeNewsMarkdown(item.Title))
	}
	return notify.Message{Title: "突发新闻摘要", Lines: lines}
}

// SanitizeNewsMarkdown 把会构成 Markdown 语法的字符换成全角或安全字符，防止新闻标题注入链接或格式。
// 不用反斜杠转义：钉钉/企业微信 Markdown 不支持反斜杠转义，Telegram 是纯文本，反斜杠会原样显示。
// 行首的 #（含其前导空白）去掉，避免构成标题语法。
func SanitizeNewsMarkdown(s string) string {
	var b strings.Builder
	lineStart := true
	for _, r := range s {
		if lineStart {
			if r == '#' || r == ' ' || r == '\t' {
				continue
			}
			lineStart = false
		}
		switch r {
		case '\n':
			lineStart = true
			b.WriteRune(r)
		case '[':
			b.WriteRune('［')
		case ']':
			b.WriteRune('］')
		case '(':
			b.WriteRune('（')
		case ')':
			b.WriteRune('）')
		case '`':
			b.WriteRune('\'')
		case '*':
			b.WriteRune('＊')
		case '_':
			b.WriteRune('＿')
		case '<':
			b.WriteRune('＜')
		case '>':
			b.WriteRune('＞')
		case '|':
			b.WriteRune('｜')
		case '~':
			b.WriteRune('～')
		case '\\':
			b.WriteRune('＼')
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// safeNewsPushURL 只放行 http/https、无空白与控制字符、长度受限的链接。
func safeNewsPushURL(raw string) string {
	u := strings.TrimSpace(raw)
	if u == "" || len(u) > 512 {
		return ""
	}
	lower := strings.ToLower(u)
	if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
		return ""
	}
	if strings.ContainsAny(u, " \t\r\n\"<>\\") {
		return ""
	}
	return u
}
