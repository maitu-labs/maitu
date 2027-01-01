package job

import (
	"context"
	"errors"
	"log"
	"slices"
	"strings"
	"sync"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/datasource/okx"
)

type LiveEvent struct {
	Type string
	Data any
}

type NewsEvent struct {
	ds.NewsItem
	Topic string `json:"topic"`
	// V11：关联证券代码 → 名称、是否关联自选或持仓（分级通知“与我相关降一级”用）。
	Names map[string]string `json:"names,omitempty"`
	Mine  bool              `json:"mine"`
}

type CryptoTick struct {
	Symbol string    `json:"symbol"`
	Price  float64   `json:"price"`
	Pct24h *float64  `json:"pct24h,omitempty"`
	Time   time.Time `json:"time"`
	Source string    `json:"source"`
	Venue  string    `json:"venue"`
	Market string    `json:"market"`
}

type CryptoBar struct {
	Symbol string   `json:"symbol"`
	Source string   `json:"source"`
	Venue  string   `json:"venue"`
	Market string   `json:"market"`
	Closed bool     `json:"closed"`
	Bar    ds.Kline `json:"bar"`
}

type StockQuoteRequest struct {
	Kind string
	Code string
}

type liveSnapshot struct {
	event  LiveEvent
	at     time.Time
	source string
}

type liveTopic struct {
	clients map[chan LiveEvent]struct{}
	cancel  context.CancelFunc
	latest  map[string]liveSnapshot
}

// LiveQuoteHub 在同标的 SSE 客户端间共享一个上游采样任务。
type LiveQuoteHub struct {
	ctx        context.Context
	cancel     context.CancelFunc
	wg         sync.WaitGroup
	mu         sync.Mutex
	topics     map[string]*liveTopic
	crypto     *CryptoSyncer
	stock      func(context.Context, string, string) (any, error)
	stockBatch func(context.Context, []StockQuoteRequest) (map[string]any, error)
	trading    func() bool
	stockEvery time.Duration
	// parseWatchdog：连续超过该窗口没有可解析行情（订阅回执不算）时
	// 推送 crypto_unavailable 并重连；零值按 30 秒。
	parseWatchdog time.Duration
	quoteCancel   context.CancelFunc
	// P9-B1：前端 StreamHub 切页时会关旧连接、开新连接，A 股行情主题可能短暂清零。
	// 清零后保留轮询器 quoteIdleGrace（零值按 5 秒）再停止，避免重建连接导致上游（腾讯批量行情）立即全量重拉。
	quoteIdleGrace time.Duration
	quoteIdleTimer *time.Timer

	venues       []string
	perpVenues   []string
	perpEnabled  bool
	perpSymbols  []string
	primary      string
	symbols      []string
	proxy        string
	stopExchange context.CancelFunc
	venueGate    ds.VenueGate
	newsBurst    []NewsEvent
	newsTimer    *time.Timer
	liqStates    map[string]*liqState // X4 强平流每主题限流汇总状态（crypto:liq:VENUE:SYM）
	okxCtVal     map[string]float64   // RQ1：OKX instId → ctVal（每张币数），fetchOKXCtVal 写入、解码读取
	// ctValRetryEvery：RS4 失败品种的重试间隔，零值按 10 分钟；测试可注入短间隔。
	ctValRetryEvery time.Duration
	// quoteStats：A 股批量报价最近 10 分钟的成功率与延迟（V4 数据健康中心）。
	quoteStats quoteStatsRing
	// engine：V9b 行情引擎；设置后 A 股主题（quote / bar / minute / tick）全部委托给它。
	engine          QuoteEngine
	engineSyncTimer *time.Timer
	// 美股报价（U2，livehub_us.go）：主题 us:quote:{代码} 由独立轮询器供数，与 A 股行情互不相干。
	us       *USMarket
	usCancel context.CancelFunc
	usWake   chan struct{}
}

func (h *LiveQuoteHub) SetStockBatch(batch func(context.Context, []StockQuoteRequest) (map[string]any, error)) {
	h.mu.Lock()
	h.stockBatch = batch
	h.mu.Unlock()
}

func NewLiveQuoteHub(crypto *CryptoSyncer, stock func(context.Context, string, string) (any, error), trading func() bool) *LiveQuoteHub {
	ctx, cancel := context.WithCancel(context.Background())
	return &LiveQuoteHub{ctx: ctx, cancel: cancel, topics: map[string]*liveTopic{}, liqStates: map[string]*liqState{}, okxCtVal: map[string]float64{}, crypto: crypto, stock: stock, trading: trading, stockEvery: 3 * time.Second}
}

// Subscribe 返回独立的事件通道和对应的退订函数。
// 持锁期间绝不阻塞发送：先收集各主题的最新快照，再按「基础缓冲 + 快照数」分配通道，
// 快照写入必然有空位（新通道此前没有任何发送者，且其他发布者同样需要 h.mu）。
func (h *LiveQuoteHub) Subscribe(topics ...string) (<-chan LiveEvent, func()) {
	topics = uniqueTopics(topics)
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.ctx.Err() != nil {
		client := make(chan LiveEvent)
		close(client)
		return client, func() {}
	}
	subscribed := make([]*liveTopic, len(topics))
	var snapshots []LiveEvent
	engineChanged := false
	for i, topic := range topics {
		t := h.topics[topic]
		if t == nil {
			ctx, cancel := context.WithCancel(h.ctx)
			t = &liveTopic{clients: map[chan LiveEvent]struct{}{}, cancel: cancel, latest: map[string]liveSnapshot{}}
			h.topics[topic] = t
			if h.engine != nil && isEngineTopic(topic) {
				engineChanged = true
				h.seedEngineTopicLocked(topic, t)
			} else if _, us := IsUSQuoteTopic(topic); us {
				h.ensureUSPollerLocked()
			} else if !isQuoteTopic(topic) {
				h.wg.Go(func() { h.pollTopic(ctx, topic, t) })
			} else {
				h.ensureQuotePollerLocked()
			}
		}
		subscribed[i] = t
		for kind, last := range t.latest {
			// 保留报价时间供现货轮询节流，但不向新订阅重放故障前的旧报价。
			if u := t.latest["crypto_unavailable"]; kind == "crypto_tick" && u.source == last.source && !u.at.Before(last.at) {
				continue
			}
			snapshots = append(snapshots, last.event)
		}
	}
	if engineChanged {
		if h.engineSyncTimer != nil { // 宽限期内有新订阅：立即按当前主题同步，取消挂起的延迟同步
			h.engineSyncTimer.Stop()
			h.engineSyncTimer = nil
		}
		h.syncEngineLocked()
	}
	client := make(chan LiveEvent, 32+2*len(topics)+len(snapshots))
	for _, t := range subscribed {
		t.clients[client] = struct{}{}
	}
	for _, event := range snapshots {
		select {
		case client <- event:
		default:
		}
	}
	return client, sync.OnceFunc(func() { h.unsubscribe(topics, client) })
}

// uniqueTopics 去重主题（保持顺序），避免同一主题重复计入与重复推送快照。
func uniqueTopics(topics []string) []string {
	seen := make(map[string]bool, len(topics))
	out := make([]string, 0, len(topics))
	for _, topic := range topics {
		if !seen[topic] {
			seen[topic] = true
			out = append(out, topic)
		}
	}
	return out
}

func (h *LiveQuoteHub) unsubscribe(topics []string, client chan LiveEvent) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.ctx.Err() != nil {
		return
	}
	for _, topic := range topics {
		t := h.topics[topic]
		if t == nil {
			continue
		}
		delete(t.clients, client)
		if len(t.clients) == 0 {
			t.cancel()
			delete(h.topics, topic)
			delete(h.liqStates, topic) // X4 强平限流状态随主题一起释放

			if h.engine != nil && isEngineTopic(topic) {
				h.scheduleEngineSyncLocked()
			} else if _, us := IsUSQuoteTopic(topic); us {
				h.stopUSPollerIfIdleLocked()
			} else if isQuoteTopic(topic) && h.noQuoteTopicsLocked() && h.quoteCancel != nil {
				h.scheduleQuoteIdleStopLocked()
			}
		}
	}
	close(client)
}

func isQuoteTopic(topic string) bool {
	parts := strings.Split(topic, ":")
	return len(parts) == 3 && parts[0] == "quote"
}

func (h *LiveQuoteHub) noQuoteTopicsLocked() bool {
	for key := range h.topics {
		if isQuoteTopic(key) {
			return false
		}
	}
	return true
}

// scheduleQuoteIdleStopLocked 在行情主题清零后延迟停止轮询器；宽限期内重新订阅会复用原轮询器。
func (h *LiveQuoteHub) scheduleQuoteIdleStopLocked() {
	if h.quoteIdleTimer != nil {
		return
	}
	grace := h.quoteIdleGrace
	if grace <= 0 {
		grace = 5 * time.Second
	}
	var timer *time.Timer
	timer = time.AfterFunc(grace, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.quoteIdleTimer != timer {
			return // 已被取消或被新的宽限计时取代
		}
		h.quoteIdleTimer = nil
		if h.noQuoteTopicsLocked() && h.quoteCancel != nil {
			h.quoteCancel()
			h.quoteCancel = nil
		}
	})
	h.quoteIdleTimer = timer
}

func (h *LiveQuoteHub) ensureQuotePollerLocked() {
	if h.quoteIdleTimer != nil {
		h.quoteIdleTimer.Stop()
		h.quoteIdleTimer = nil
	}
	if h.quoteCancel != nil || h.stock == nil && h.stockBatch == nil {
		return
	}
	ctx, cancel := context.WithCancel(h.ctx)
	h.quoteCancel = cancel
	h.wg.Go(func() { h.pollQuotes(ctx) })
}

func (h *LiveQuoteHub) Close() {
	h.mu.Lock()
	h.cancel()
	if h.quoteIdleTimer != nil {
		h.quoteIdleTimer.Stop()
		h.quoteIdleTimer = nil
	}
	if h.engineSyncTimer != nil {
		h.engineSyncTimer.Stop()
		h.engineSyncTimer = nil
	}
	if h.newsTimer != nil {
		h.newsTimer.Stop()
		h.newsTimer = nil
	}
	h.newsBurst = nil
	clients := map[chan LiveEvent]bool{}
	for topic, t := range h.topics {
		for client := range t.clients {
			clients[client] = true
		}
		delete(h.topics, topic)
	}
	for client := range clients {
		close(client)
	}
	h.mu.Unlock()
	h.wg.Wait()
}

func (h *LiveQuoteHub) pollTopic(ctx context.Context, key string, topic *liveTopic) {
	if venue, market, symbol, ok := parseCryptoTopic(key); ok {
		h.pollCrypto(ctx, topic, venue, market, symbol)
		return
	}
	if !isQuoteTopic(key) {
		return
	}
	parts := strings.Split(key, ":")
	if h.stock == nil {
		return
	}
	timer := time.NewTicker(h.stockEvery)
	defer timer.Stop()
	for first := true; ctx.Err() == nil; first = false {
		if first || h.trading() {
			request, cancel := context.WithTimeout(ctx, 6*time.Second)
			quote, err := h.stock(request, parts[1], parts[2])
			cancel()
			if err == nil {
				h.publish(key, topic, LiveEvent{"stock_quote", quote}, "")
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
	}
}

func (h *LiveQuoteHub) pollQuotes(ctx context.Context) {
	timer := time.NewTicker(h.stockEvery)
	defer timer.Stop()
	// attempted 记录已至少拉取过一次的主题：非交易时段只为新加入的主题补一次首帧快照。
	attempted := map[string]bool{}
	for ctx.Err() == nil {
		h.mu.Lock()
		requests := make([]StockQuoteRequest, 0)
		fresh := make([]StockQuoteRequest, 0)
		current := map[string]bool{}
		for topic := range h.topics {
			if !isQuoteTopic(topic) {
				continue
			}
			parts := strings.Split(topic, ":")
			request := StockQuoteRequest{Kind: parts[1], Code: parts[2]}
			requests = append(requests, request)
			current[topic] = true
			if !attempted[topic] {
				fresh = append(fresh, request)
			}
		}
		batch := h.stockBatch
		trading := h.trading == nil || h.trading()
		h.mu.Unlock()
		for topic := range attempted {
			if !current[topic] {
				delete(attempted, topic)
			}
		}
		// 非交易时段只为新主题补首帧；宽限期内暂无行情主题时 requests 为空，不请求上游，等待重新订阅或被取消。
		if !trading {
			requests = fresh
		}
		for _, request := range requests {
			attempted["quote:"+request.Kind+":"+request.Code] = true
		}
		if len(requests) > 0 {
			requestCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
			if batch != nil {
				started := time.Now()
				quotes, err := batch(requestCtx, requests)
				if ctx.Err() == nil {
					h.quoteStats.record(time.Now(), time.Since(started), err)
				}
				if err == nil {
					for _, request := range requests {
						if quote, ok := quotes[request.Kind+":"+request.Code]; ok {
							h.publish("quote:"+request.Kind+":"+request.Code, nil, LiveEvent{"stock_quote", quote}, "")
						}
					}
				}
			} else if h.stock != nil {
				for _, request := range requests {
					quote, err := h.stock(requestCtx, request.Kind, request.Code)
					if err == nil {
						h.publish("quote:"+request.Kind+":"+request.Code, nil, LiveEvent{"stock_quote", quote}, "")
					}
				}
			}
			cancel()
		}
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
	}
}

// parseCryptoTopic 解析加密主题：旧 crypto:SYM 等价 auto/spot；新 crypto:VENUE:MARKET:SYM。
func parseCryptoTopic(topic string) (venue, market, symbol string, ok bool) {
	parts := strings.Split(topic, ":")
	switch len(parts) {
	case 2:
		if parts[0] == "crypto" && parts[1] != "" {
			return "auto", "spot", parts[1], true
		}
	case 4:
		if parts[0] == "crypto" && (parts[1] == "auto" || parts[1] == "okx" || parts[1] == "binance") &&
			(parts[2] == "spot" || parts[2] == "perp") && parts[3] != "" {
			return parts[1], parts[2], parts[3], true
		}
	}
	return "", "", "", false
}

func (h *LiveQuoteHub) pollCrypto(ctx context.Context, topic *liveTopic, venue, market, symbol string) {
	if h.crypto == nil || market == "perp" {
		return // 永续实时只走交易所 WS，不做 REST 轮询
	}
	timer := time.NewTicker(10 * time.Second)
	defer timer.Stop()
	for ctx.Err() == nil {
		h.mu.Lock()
		last := topic.latest["crypto_tick"]
		h.mu.Unlock()
		if time.Since(last.at) > 10*time.Second {
			request, cancel := context.WithTimeout(ctx, 6*time.Second)
			var price float64
			var source string
			var err error
			if venue != "auto" {
				price, err = h.crypto.PriceVenue(request, venue, symbol)
				source = venue
			} else {
				price, source, err = h.crypto.Price(request, symbol)
			}
			cancel()
			if err == nil && price > 0 {
				h.publishCrypto(source, market, symbol, LiveEvent{"crypto_tick", CryptoTick{Symbol: symbol, Price: price, Time: time.Now(), Source: source, Venue: source, Market: market}})
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
	}
}

func (h *LiveQuoteHub) publish(key string, forTopic *liveTopic, event LiveEvent, source string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.publishLocked(key, forTopic, event, source, h.venues)
}

func (h *LiveQuoteHub) publishLocked(key string, forTopic *liveTopic, event LiveEvent, source string, venues []string) {
	t := h.topics[key]
	if t == nil || (forTopic != nil && t != forTopic) {
		return
	}
	now := time.Now()
	last := t.latest[event.Type]
	previousPriority := slices.Index(venues, last.source)
	priority := slices.Index(venues, source)
	if previousPriority >= 0 && (priority < 0 || priority > previousPriority) && now.Sub(last.at) < 10*time.Second {
		return
	}
	if key != "alerts" && key != "news" && key != "news:important" {
		if event.Type == "crypto_tick" && t.latest["crypto_unavailable"].source == source {
			delete(t.latest, "crypto_unavailable")
		} else if event.Type == "crypto_bar" && t.latest["crypto_unavailable:bar"].source == source {
			delete(t.latest, "crypto_unavailable:bar")
		}
		t.latest[event.Type] = liveSnapshot{event: event, at: now, source: source}
	}
	for client := range t.clients {
		select {
		case client <- event:
		default:
		}
	}
}

// publishCrypto 把交易所事件扇出到规范主题 crypto:VENUE:MARKET:SYM、auto 别名与旧主题（仅现货且 primary 匹配）。
// 事件统一在此标注 venue/market。
func (h *LiveQuoteHub) publishCrypto(venue, market, symbol string, event LiveEvent) {
	event = annotateCryptoVenue(event, venue, market)
	h.mu.Lock()
	defer h.mu.Unlock()
	venues := h.venues
	if market == "perp" {
		venues = h.perpVenues
	}
	for _, key := range h.cryptoTopicKeysLocked(venue, market, symbol) {
		h.publishLocked(key, nil, event, venue, venues)
	}
}

func (h *LiveQuoteHub) cryptoTopicKeysLocked(venue, market, symbol string) []string {
	keys := []string{"crypto:" + venue + ":" + market + ":" + symbol, "crypto:auto:" + market + ":" + symbol}
	if market == "spot" && (h.primary == "" || h.primary == "auto" || h.primary == venue) {
		keys = append(keys, "crypto:"+symbol)
	}
	return keys
}

// CryptoUnavailable 标明该交易所/市场实时不可用（连接失败或 451/403 短路），不悄悄替换其他交易所价格。
type CryptoUnavailable struct {
	Venue   string `json:"venue"`
	Market  string `json:"market"`
	Symbol  string `json:"symbol"`
	Reason  string `json:"reason"`
	Purpose string `json:"purpose"` // quote / bar / liquidation
}

func (h *LiveQuoteHub) publishUnavailable(feed exchangeFeed, reason string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := time.Now()
	venue, market := feed.source, feed.market
	for _, symbol := range feed.symbols {
		send := func(key, purpose string) {
			t := h.topics[key]
			slot := "crypto_unavailable"
			if purpose == "bar" {
				slot += ":bar" // 分钟线失败不能占掉报价的限流窗口
			}
			if t == nil || now.Sub(t.latest[slot].at) < 10*time.Second {
				return
			}
			event := LiveEvent{"crypto_unavailable", CryptoUnavailable{Venue: venue, Market: market, Symbol: symbol, Reason: reason, Purpose: purpose}}
			t.latest[slot] = liveSnapshot{event: event, at: now, source: venue}
			for client := range t.clients {
				select {
				case client <- event:
				default:
				}
			}
		}
		if !feed.liq {
			purpose := "quote"
			if feed.barOnly {
				purpose = "bar"
			}
			for _, key := range h.cryptoTopicKeysLocked(venue, market, symbol) {
				send(key, purpose)
			}
		}
		// OKX 永续的报价和强平共用连接，币安分开。
		if feed.liq || market == "perp" && venue == "okx" {
			send("crypto:liq:"+venue+":"+symbol, "liquidation")
		}
	}
}

// liqRateLimit 是每个强平主题每秒最多推送的逐条事件数，超出合并为一条汇总（X4）。
const liqRateLimit = 20

// CryptoLiquidation 是一条强平事件（只推送不入库）。Side 统一 long（多头被强平）/short（空头被强平）。
type CryptoLiquidation struct {
	Venue  string   `json:"venue"`
	Symbol string   `json:"symbol"`
	Side   string   `json:"side"`
	Price  float64  `json:"price"`
	Qty    *float64 `json:"qty"`
	QtyUSD *float64 `json:"qtyUsd"`
	Time   int64    `json:"time"`
}

// CryptoLiqSummary 是一秒窗口内超出逐条上限的强平汇总（计数守恒，不丢条）。
type CryptoLiqSummary struct {
	Venue         string  `json:"venue"`
	Symbol        string  `json:"symbol"`
	Count         int     `json:"count"`
	QtyUSD        float64 `json:"qtyUsd"`
	QtyUSDMissing int     `json:"qtyUsdMissing"`
	From          int64   `json:"from"`
	To            int64   `json:"to"`
}

// liqState 是单个强平主题的限流窗口状态。
type liqState struct {
	windowStart    time.Time
	emitted        int
	pendingCount   int
	pendingUSD     float64
	pendingMissing int
	pendingFrom    int64
	pendingTo      int64
	venue          string
	symbol         string
}

// publishLiquidation 把强平事件推到 crypto:liq:VENUE:SYM；每秒最多 liqRateLimit 条逐条，超出累计待汇总。
func (h *LiveQuoteHub) publishLiquidation(venue, symbol string, event LiveEvent) {
	key := "crypto:liq:" + venue + ":" + symbol
	h.mu.Lock()
	defer h.mu.Unlock()
	t := h.topics[key]
	if t == nil {
		return
	}
	now := time.Now()
	st := h.liqStates[key]
	if st == nil {
		st = &liqState{windowStart: now, venue: venue, symbol: symbol}
		h.liqStates[key] = st
	}
	h.rollLiqWindowLocked(key, st, now)
	liq, ok := event.Data.(CryptoLiquidation)
	if !ok {
		return
	}
	liq.Venue = venue
	if st.emitted < liqRateLimit {
		st.emitted++
		event.Data = liq
		for client := range t.clients {
			select {
			case client <- event:
			default:
			}
		}
		return
	}
	st.pendingCount++
	if liq.QtyUSD != nil {
		st.pendingUSD += *liq.QtyUSD
	} else {
		st.pendingMissing++
	}
	if st.pendingFrom == 0 || liq.Time < st.pendingFrom {
		st.pendingFrom = liq.Time
	}
	if liq.Time > st.pendingTo {
		st.pendingTo = liq.Time
	}
}

// rollLiqWindowLocked 窗口满一秒时把累计超出部分汇总成一条 crypto_liquidation_summary 并重置（计数守恒）。
func (h *LiveQuoteHub) rollLiqWindowLocked(key string, st *liqState, now time.Time) {
	if now.Sub(st.windowStart) < time.Second {
		return
	}
	if st.pendingCount > 0 {
		if t := h.topics[key]; t != nil {
			event := LiveEvent{"crypto_liquidation_summary", CryptoLiqSummary{
				Venue: st.venue, Symbol: st.symbol, Count: st.pendingCount, QtyUSD: st.pendingUSD, QtyUSDMissing: st.pendingMissing, From: st.pendingFrom, To: st.pendingTo,
			}}
			for client := range t.clients {
				select {
				case client <- event:
				default:
				}
			}
		}
	}
	st.windowStart = now
	st.emitted = 0
	st.pendingCount = 0
	st.pendingUSD = 0
	st.pendingMissing = 0
	st.pendingFrom = 0
	st.pendingTo = 0
}

// flushLiqSummaries 定期滚动各强平主题窗口，保证消息停止后最后一窗的汇总不丢（挂交易所 ctx）。
func (h *LiveQuoteHub) flushLiqSummaries(ctx context.Context) {
	t := time.NewTicker(250 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			h.mu.Lock()
			now := time.Now()
			for key, st := range h.liqStates {
				h.rollLiqWindowLocked(key, st, now)
			}
			h.mu.Unlock()
		}
	}
}

// okxCtValOf 返回已缓存的 OKX 合约面值（RQ1）；未取到返回 false，解码侧把数量按未知处理。
func (h *LiveQuoteHub) okxCtValOf(instID string) (float64, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	v, ok := h.okxCtVal[instID]
	return v, ok
}

// okxCtValRetryEvery 是 ctVal 获取失败后的默认重试间隔（RS4）。
const okxCtValRetryEvery = 10 * time.Minute

// okxCtValGateKey 是 OKX REST ctVal 请求的 VenueGate 短路键（RS4：403/451 短路期内不额外重试）。
const okxCtValGateKey = "okx-rest-instruments"

// fetchOKXCtVal 建立 OKX 永续强平订阅时对每个已配置品种温和取 ctVal 并缓存（RQ1）。
// 失败的品种按 ctValRetryEvery（默认 10 分钟）重试直到成功（RS4）；已成功的品种不再请求。
// 403/451 沿用 VenueGate 短路（30 分钟），短路期内不额外重试；取不到只记日志、不缓存，
// 解码侧数量按未知处理，不推送错误数值。
func (h *LiveQuoteHub) fetchOKXCtVal(ctx context.Context, symbols []string) {
	if h.crypto == nil {
		return
	}
	cv, ok := h.crypto.PerpKlineSource("okx").(ds.ContractValueSource)
	if !ok {
		return
	}
	pending := slices.Clone(symbols)
	for len(pending) > 0 {
		if ctx.Err() != nil {
			return
		}
		var failed []string
		blocked := false
		for _, sym := range pending {
			if ctx.Err() != nil {
				return
			}
			v, err := cv.ContractValue(ctx, sym)
			if err != nil {
				log.Printf("live: okx %s ctVal 获取失败，强平数量按未知处理（将重试）：%v", sym, err)
				var he *ds.HTTPError
				if errors.As(err, &he) && (he.Status == 403 || he.Status == 451) {
					h.venueGate.Block(okxCtValGateKey, time.Now())
					blocked = true
				}
				failed = append(failed, sym)
				continue
			}
			h.mu.Lock()
			h.okxCtVal[okx.PerpInstID(sym)] = v
			h.mu.Unlock()
		}
		pending = failed
		if len(pending) == 0 {
			return
		}
		wait := h.ctValRetryEvery
		if wait <= 0 {
			wait = okxCtValRetryEvery
		}
		if blocked {
			if until := h.venueGate.NextAllowed([]string{okxCtValGateKey}, time.Now()); !until.IsZero() && time.Until(until) > wait {
				wait = time.Until(until)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

func (h *LiveQuoteHub) PublishNews(item ds.NewsItem) { h.PublishNewsEvent(NewsEvent{NewsItem: item}) }

// PublishNewsEvent 推送带名称与“与我相关”标记的资讯（Topic 由推送时按主题填写）。
func (h *LiveQuoteHub) PublishNewsEvent(ev NewsEvent) {
	h.mu.Lock()
	if h.ctx.Err() != nil { // 已关闭：不再启动合并定时器
		h.mu.Unlock()
		return
	}
	h.newsBurst = append(h.newsBurst, ev)
	if h.newsTimer == nil {
		h.newsTimer = time.AfterFunc(50*time.Millisecond, h.flushNewsBurst)
	}
	h.mu.Unlock()
}

func (h *LiveQuoteHub) flushNewsBurst() {
	h.mu.Lock()
	items := slices.Clone(h.newsBurst)
	h.newsBurst = nil
	h.newsTimer = nil
	recipients := map[chan LiveEvent]struct{}{}
	if len(items) > 20 {
		for _, topic := range []string{"news", "news:important"} {
			count := 0
			var minFirstSeen int64
			for _, item := range items {
				if topic == "news:important" && item.Importance < 2 {
					continue
				}
				count++
				if item.FirstSeen > 0 && (minFirstSeen == 0 || item.FirstSeen < minFirstSeen) {
					minFirstSeen = item.FirstSeen
				}
			}
			if count == 0 {
				continue
			}
			t := h.topics[topic]
			if t == nil {
				continue
			}
			event := LiveEvent{Type: "news_summary", Data: map[string]any{
				"topic": topic, "count": count, "important": topic == "news:important", "minFirstSeen": minFirstSeen,
			}}
			for client := range t.clients {
				if _, seen := recipients[client]; seen {
					continue
				}
				recipients[client] = struct{}{}
				select {
				case client <- event:
				default:
				}
			}
		}
		h.mu.Unlock()
		return
	}
	for _, item := range items {
		h.publishNewsItemLocked(item, map[chan LiveEvent]struct{}{})
	}
	h.mu.Unlock()
}

func (h *LiveQuoteHub) publishNewsItemLocked(item NewsEvent, recipients map[chan LiveEvent]struct{}) {
	for _, topic := range []string{"news", "news:important"} {
		if topic == "news:important" && item.Importance < 2 {
			continue
		}
		t := h.topics[topic]
		if t == nil {
			continue
		}
		ev := item
		ev.Topic = topic
		event := LiveEvent{Type: "news", Data: ev}
		for client := range t.clients {
			if _, seen := recipients[client]; seen {
				continue
			}
			recipients[client] = struct{}{}
			select {
			case client <- event:
			default:
			}
		}
	}
}

// Publish 向外部推送主题广播一条事件。主题没有订阅者时丢弃事件，不启动上游轮询。
func (h *LiveQuoteHub) Publish(topic string, event LiveEvent) { h.publish(topic, nil, event, "") }
