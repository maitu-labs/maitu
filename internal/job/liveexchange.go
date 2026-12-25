package job

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"market-thermometer/internal/config"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/datasource/okx"
	"market-thermometer/internal/ws"
)

type exchangeFeed struct {
	source  string
	market  string // spot / perp
	symbols []string
	urls    []string
	args    any
	decode  func([]byte) (string, LiveEvent)
	liq     bool // X4 强平流（如币安 forceOrder）：订阅成功即视为可用，无强平消息属正常，不触发解析 watchdog
}

// ctValLookup 返回 OKX instId 对应的每张合约币数（RQ1）；未取到返回 false。
type ctValLookup func(instID string) (float64, bool)

// ConfigureCrypto 在交易对、已启用来源、永续配置、primary 或代理变化时重订交易所公共行情。
// 永续未启用时不建立任何永续连接。
func (h *LiveQuoteHub) ConfigureCrypto(venues, symbols []string, proxy string, perp config.CryptoPerp, primary string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.ctx.Err() != nil || (slices.Equal(venues, h.venues) && slices.Equal(symbols, h.symbols) && proxy == h.proxy &&
		perp.Enabled == h.perpEnabled && slices.Equal(perp.Venues, h.perpVenues) && slices.Equal(perp.Symbols, h.perpSymbols) && primary == h.primary) {
		return
	}
	if h.stopExchange != nil {
		h.stopExchange()
	}
	h.venues, h.symbols, h.proxy = slices.Clone(venues), slices.Clone(symbols), proxy
	h.perpEnabled, h.perpVenues, h.perpSymbols, h.primary = perp.Enabled, slices.Clone(perp.Venues), slices.Clone(perp.Symbols), primary
	for key, topic := range h.topics {
		if strings.HasPrefix(key, "crypto:") {
			clear(topic.latest)
		}
	}
	ctx, cancel := context.WithCancel(h.ctx)
	h.stopExchange = cancel
	if len(symbols) == 0 && !perp.Enabled {
		return
	}
	if perp.Enabled {
		h.wg.Go(func() { h.flushLiqSummaries(ctx) }) // X4：强平汇总定时滚窗，消息停止后不丢计数
		if slices.Contains(perp.Venues, "okx") {
			h.wg.Go(func() { h.fetchOKXCtVal(ctx, perp.Symbols) }) // RQ1/RS4：每品种取 ctVal，失败按 10 分钟重试
		}
	}
	for _, feed := range buildCryptoFeeds(venues, symbols, perp, h.okxCtValOf) {
		h.wg.Go(func() { h.runExchange(ctx, feed, proxy) })
	}
}

// buildCryptoFeeds 汇总现货与永续订阅源；永续仅在启用时构建。
func buildCryptoFeeds(venues, symbols []string, perp config.CryptoPerp, ctVal ctValLookup) []exchangeFeed {
	var feeds []exchangeFeed
	for _, venue := range venues {
		feeds = append(feeds, cryptoFeeds(venue, symbols)...)
	}
	if perp.Enabled {
		for _, venue := range perp.Venues {
			feeds = append(feeds, cryptoPerpFeeds(venue, perp.Symbols, ctVal)...)
		}
	}
	return feeds
}

func cryptoFeeds(venue string, symbols []string) []exchangeFeed {
	switch venue {
	case "binance":
		var channels []string
		for _, symbol := range symbols {
			prefix := strings.ToLower(symbol)
			channels = append(channels, prefix+"@ticker", prefix+"@kline_1m")
		}
		return []exchangeFeed{{source: venue, market: "spot", symbols: symbols, urls: []string{"wss://stream.binance.com:443/ws", "wss://data-stream.binance.vision:443/ws"}, args: map[string]any{"method": "SUBSCRIBE", "params": channels, "id": 1}, decode: decodeBinanceLive}}
	case "okx":
		byInst := make(map[string]string, len(symbols))
		for _, symbol := range symbols {
			byInst[okx.InstID(symbol)] = symbol
		}
		var feeds []exchangeFeed
		for _, spec := range []struct{ channel, path string }{{"tickers", "public"}, {"candle1m", "business"}} {
			var channels []map[string]string
			for _, symbol := range symbols {
				channels = append(channels, map[string]string{"channel": spec.channel, "instId": okx.InstID(symbol)})
			}
			feeds = append(feeds, exchangeFeed{source: venue, market: "spot", symbols: symbols, urls: []string{"wss://ws.okx.com:8443/ws/v5/" + spec.path}, args: map[string]any{"op": "subscribe", "args": channels}, decode: func(raw []byte) (string, LiveEvent) {
				return decodeOKXLive(raw, byInst, nil)
			}})
		}
		return feeds
	}
	return nil
}

// cryptoPerpFeeds 永续实时订阅：OKX 用现有 WS 的 -SWAP tickers；币安用 fstream /market/ws/<sym>@ticker。
// fstream 无公共镜像，451/403 由 venueGate 短路并推送不可用事件，不换其他交易所价格。
func cryptoPerpFeeds(venue string, symbols []string, ctVal ctValLookup) []exchangeFeed {
	if len(symbols) == 0 {
		return nil
	}
	switch venue {
	case "binance":
		var feeds []exchangeFeed
		for _, symbol := range symbols {
			stream := strings.ToLower(symbol) + "@ticker"
			feeds = append(feeds, exchangeFeed{source: venue, market: "perp", symbols: []string{symbol},
				urls:   []string{"wss://fstream.binance.com/market/ws/" + stream},
				args:   map[string]any{"method": "SUBSCRIBE", "params": []string{stream}, "id": 1},
				decode: decodeBinanceLive})
			// X4 强平流：forceOrder（o 对象大小写冲突键全部显式声明）；liq=true 订阅成功即视为可用。
			liqStream := strings.ToLower(symbol) + "@forceOrder"
			feeds = append(feeds, exchangeFeed{source: venue, market: "perp", symbols: []string{symbol},
				urls:   []string{"wss://fstream.binance.com/market/ws/" + liqStream},
				args:   map[string]any{"method": "SUBSCRIBE", "params": []string{liqStream}, "id": 1},
				decode: decodeBinanceForceOrder, liq: true})
		}
		return feeds
	case "okx":
		byInst := make(map[string]string, len(symbols))
		var channels []map[string]string
		for _, symbol := range symbols {
			byInst[okx.PerpInstID(symbol)] = symbol
			channels = append(channels, map[string]string{"channel": "tickers", "instId": okx.PerpInstID(symbol)})
		}
		// X4：在现有永续公共连接上订阅全 SWAP 强平，decode 按 byInst 只保留已配置品种。
		channels = append(channels, map[string]string{"channel": "liquidation-orders", "instType": "SWAP"})
		return []exchangeFeed{{source: venue, market: "perp", symbols: symbols,
			urls: []string{"wss://ws.okx.com:8443/ws/v5/public"},
			args: map[string]any{"op": "subscribe", "args": channels},
			decode: func(raw []byte) (string, LiveEvent) {
				return decodeOKXLive(raw, byInst, ctVal)
			}}}
	}
	return nil
}

func (h *LiveQuoteHub) runExchange(ctx context.Context, feed exchangeFeed, proxy string) {
	reconnectLive(ctx, time.Second, func() bool {
		return h.readExchange(ctx, feed, proxy)
	})
}

func reconnectLive(ctx context.Context, base time.Duration, read func() bool) {
	delay := base
	for ctx.Err() == nil {
		if read() {
			delay = base
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		delay = min(delay*2, 30*time.Second)
	}
}

func (h *LiveQuoteHub) readExchange(ctx context.Context, feed exchangeFeed, proxy string) bool {
	for _, url := range feed.urls {
		if h.venueGate.Blocked(url, time.Now()) {
			continue
		}
		received, blocked := h.dialExchange(ctx, feed, url, proxy)
		if blocked {
			continue
		}
		if !received {
			h.publishUnavailable(feed.source, feed.market, feed.symbols, "连接失败或无数据")
		}
		return received
	}
	// 全部候选短路：等到最早到期时刻再探测，不发请求也不空转重试。
	if until := h.venueGate.NextAllowed(feed.urls, time.Now()); !until.IsZero() {
		h.publishUnavailable(feed.source, feed.market, feed.symbols, "451/403 短路")
		select {
		case <-ctx.Done():
		case <-time.After(time.Until(until)):
		}
	}
	return false
}

// dialExchange 连接单个候选地址；451/403 握手失败时短路该地址并报告 blocked，
// 由 readExchange 改用下一个候选；其余失败交给重连退避。
func (h *LiveQuoteHub) dialExchange(ctx context.Context, feed exchangeFeed, url, proxy string) (received bool, blocked bool) {
	started := time.Now()
	dialCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	conn, err := ws.Dial(dialCtx, url, proxy)
	cancel()
	if err != nil {
		var he *ws.HandshakeError
		if errors.As(err, &he) {
			ds.RecordSourceHealth(url, he.Status, time.Since(started), true)
			if he.Status == http.StatusUnavailableForLegalReasons || he.Status == http.StatusForbidden {
				h.venueGate.Block(url, time.Now())
				return false, true
			}
		} else {
			ds.RecordSourceHealth(url, 0, time.Since(started), true)
		}
		return false, false
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	args, _ := json.Marshal(feed.args)
	if err := conn.WriteText(args); err != nil {
		return false, false
	}
	watchdog := h.parseWatchdog
	if watchdog <= 0 {
		watchdog = 30 * time.Second
	}
	var markTicker func(string)
	if feed.source == "okx" {
		pingCtx, stopPing := context.WithCancel(ctx)
		defer stopPing()
		if feed.market == "perp" && !feed.liq && len(feed.symbols) > 1 {
			markTicker = h.watchOKXTickers(pingCtx, conn, feed.symbols, watchdog)
		}
		go func() {
			timer := time.NewTicker(20 * time.Second)
			defer timer.Stop()
			for {
				select {
				case <-pingCtx.Done():
					return
				case <-timer.C:
					if conn.WriteText([]byte("ping")) != nil {
						_ = conn.Close()
						return
					}
				}
			}
		}()
	}
	received = feed.liq // X4：强平 feed 订阅成功即视为可用（无强平消息属正常，不触发 watchdog/误报不可用）
	// 独立于读帧超时。仅有效报价和 K 线续期，回执、心跳和混合流里的强平都不算。
	var timer *time.Timer
	if !feed.liq {
		timer = time.AfterFunc(watchdog, func() {
			if ctx.Err() == nil {
				h.publishUnavailable(feed.source, feed.market, feed.symbols, "已连接但无可解析行情")
				ds.RecordSourceHealth(url, http.StatusOK, watchdog, true)
				log.Printf("live: %s %s 已连接但 %s 内无可解析行情", feed.source, url, watchdog)
			}
			_ = conn.Close()
		})
		defer timer.Stop()
	}
	staleWarned := false
	for ctx.Err() == nil {
		raw, err := conn.ReadMessage(35 * time.Second)
		if err != nil {
			return received, false
		}
		if symbol, event := feed.decode(raw); symbol != "" && ctx.Err() == nil {
			if event.Type == "crypto_liquidation" {
				// RQ2：事件时间早于当前 60 秒以上的旧强平直接丢弃，不推送、不计入汇总；每连接只记一次日志。
				if liq, ok := event.Data.(CryptoLiquidation); ok && isStaleLiquidation(liq.Time, time.Now()) {
					if !staleWarned {
						staleWarned = true
						log.Printf("live: %s %s 丢弃过期强平事件（早于当前 60 秒以上）", feed.source, url)
					}
				} else {
					h.publishLiquidation(feed.source, symbol, event)
				}
			} else {
				if timer != nil {
					if !timer.Stop() {
						return received, false // 已触发断开，不再给旧连接续期
					}
					timer.Reset(watchdog)
				}
				if markTicker != nil && event.Type == "crypto_tick" {
					markTicker(symbol)
				}
				h.publishCrypto(feed.source, feed.market, symbol, event)
				received = true
			}
		}
	}
	return received, false
}

// OKX 永续共用连接。全停由连接计时器重连，部分停更只重订相应 ticker，强平流不参与。
func (h *LiveQuoteHub) watchOKXTickers(ctx context.Context, conn *ws.Conn, symbols []string, timeout time.Duration) func(string) {
	var mu sync.Mutex
	last := make(map[string]time.Time, len(symbols))
	for _, symbol := range symbols {
		last[symbol] = time.Now()
	}
	go func() {
		check := time.NewTicker(max(time.Millisecond, timeout/2))
		defer check.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-check.C:
				var missing []string
				mu.Lock()
				for symbol, at := range last {
					if now.Sub(at) >= timeout {
						missing = append(missing, symbol)
						last[symbol] = now // 给重订留出一个完整周期
					}
				}
				mu.Unlock()
				if len(missing) == 0 || len(missing) == len(symbols) {
					continue
				}
				var channels []map[string]string
				for _, symbol := range missing {
					h.publishCrypto("okx", "perp", symbol, LiveEvent{"crypto_unavailable", CryptoUnavailable{
						Venue: "okx", Market: "perp", Symbol: symbol, Reason: "报价停更，正在重新订阅",
					}})
					channels = append(channels, map[string]string{"channel": "tickers", "instId": okx.PerpInstID(symbol)})
				}
				for _, op := range []string{"unsubscribe", "subscribe"} {
					msg, _ := json.Marshal(map[string]any{"op": op, "args": channels})
					if conn.WriteText(msg) != nil {
						_ = conn.Close()
						return
					}
				}
			}
		}
	}()
	return func(symbol string) {
		mu.Lock()
		last[symbol] = time.Now()
		mu.Unlock()
	}
}

func decodeBinanceLive(raw []byte) (string, LiveEvent) {
	var msg struct {
		Event  string `json:"e"`
		Symbol string `json:"s"`
		Price  string `json:"c"`
		Pct    string `json:"P"`
		Time   int64  `json:"E"`
		// RO1：显式声明仅大小写不同的冲突键，避免 encoding/json 大小写不敏感匹配
		// 造成类型错误（C 数字撞 c 字符串）或覆盖（p 涨跌额撞 P 涨跌幅）。
		Change    string `json:"p"`
		CloseTime int64  `json:"C"`
		Kline     struct {
			T int64  `json:"t"`
			O string `json:"o"`
			H string `json:"h"`
			L string `json:"l"`
			C string `json:"c"`
			V string `json:"v"`
			Q string `json:"q"`
			X bool   `json:"x"`
			// RO1：T 收盘时间、L 最后成交 id（数字，撞 l）、V/Q 主动买入量（撞 v/q）。
			CloseT int64  `json:"T"`
			LastID int64  `json:"L"`
			TakerV string `json:"V"`
			TakerQ string `json:"Q"`
		} `json:"k"`
	}
	if json.Unmarshal(raw, &msg) != nil {
		return "", LiveEvent{}
	}
	switch msg.Event {
	case "24hrTicker":
		if price := liveFloat(msg.Price); price > 0 {
			pct, err := strconv.ParseFloat(msg.Pct, 64)
			tick := CryptoTick{Symbol: msg.Symbol, Source: "binance", Price: price, Time: time.UnixMilli(msg.Time)}
			if err == nil {
				tick.Pct24h = &pct
			}
			return msg.Symbol, LiveEvent{"crypto_tick", tick}
		}
	case "kline":
		k := msg.Kline
		bar := ds.Kline{T: k.T, Open: liveFloat(k.O), High: liveFloat(k.H), Low: liveFloat(k.L), Close: liveFloat(k.C), Volume: liveFloat(k.V), Quote: liveFloat(k.Q)}
		if bar.T > 0 && bar.Close > 0 {
			return msg.Symbol, LiveEvent{"crypto_bar", CryptoBar{Symbol: msg.Symbol, Source: "binance", Bar: bar, Closed: k.X}}
		}
	}
	return "", LiveEvent{}
}

func decodeOKXLive(raw []byte, byInst map[string]string, ctVal ctValLookup) (string, LiveEvent) {
	var msg struct {
		Arg struct {
			Channel string `json:"channel"`
			InstID  string `json:"instId"`
		} `json:"arg"`
		Data []json.RawMessage `json:"data"`
	}
	if json.Unmarshal(raw, &msg) != nil || len(msg.Data) == 0 {
		return "", LiveEvent{}
	}
	if msg.Arg.Channel == "liquidation-orders" {
		return decodeOKXLiquidation(msg.Data, byInst, ctVal) // X4：instId 在 data 内，arg 只有 instType
	}
	if byInst[msg.Arg.InstID] == "" {
		return "", LiveEvent{}
	}
	sym := byInst[msg.Arg.InstID]
	switch msg.Arg.Channel {
	case "tickers":
		var ticker struct{ Last, Open24h, Ts string }
		if json.Unmarshal(msg.Data[0], &ticker) == nil {
			price, open := liveFloat(ticker.Last), liveFloat(ticker.Open24h)
			if price > 0 {
				stamp, _ := strconv.ParseInt(ticker.Ts, 10, 64)
				tick := CryptoTick{Symbol: sym, Source: "okx", Price: price, Time: time.UnixMilli(stamp)}
				if open > 0 {
					tick.Pct24h = new((price/open - 1) * 100)
				}
				return sym, LiveEvent{"crypto_tick", tick}
			}
		}
	case "candle1m":
		var k []string
		if json.Unmarshal(msg.Data[0], &k) == nil && len(k) >= 9 {
			stamp, _ := strconv.ParseInt(k[0], 10, 64)
			bar := ds.Kline{T: stamp, Open: liveFloat(k[1]), High: liveFloat(k[2]), Low: liveFloat(k[3]), Close: liveFloat(k[4]), Volume: liveFloat(k[5]), Quote: liveFloat(k[7])}
			if bar.T > 0 && bar.Close > 0 {
				return sym, LiveEvent{"crypto_bar", CryptoBar{Symbol: sym, Source: "okx", Bar: bar, Closed: k[8] == "1"}}
			}
		}
	}
	return "", LiveEvent{}
}

// decodeOKXLiquidation 解析 liquidation-orders 强平（只保留 byInst 里已配置品种）。
// side 取 details[].posSide（被强平的持仓方向 long/short）；单向持仓（net）模式按订单 side 映射
// （sell 平多 → 多头被强平 long，buy 平空 → 空头被强平 short）。订单 side（buy/sell）是平仓方向。
// OKX sz 为张数（合约），bkPx 为破产价；qty=sz×ctVal（币数）、qtyUsd=qty×price；
// 取不到 ctVal 时 qty/qtyUsd 置 nil（RQ1），不推送错误数值。
func decodeOKXLiquidation(data []json.RawMessage, byInst map[string]string, ctVal ctValLookup) (string, LiveEvent) {
	var item struct {
		InstID  string `json:"instId"`
		Details []struct {
			BkPx    string `json:"bkPx"`
			PosSide string `json:"posSide"`
			Side    string `json:"side"`
			Sz      string `json:"sz"`
			Ts      string `json:"ts"`
		} `json:"details"`
	}
	if json.Unmarshal(data[0], &item) != nil {
		return "", LiveEvent{}
	}
	sym := byInst[item.InstID]
	if sym == "" || len(item.Details) == 0 {
		return "", LiveEvent{}
	}
	var sz, price float64
	var ts int64
	side := ""
	for _, d := range item.Details {
		sz += liveFloat(d.Sz)
		if price == 0 {
			price = liveFloat(d.BkPx)
		}
		if side == "" {
			side = okxLiqSide(d.PosSide, d.Side)
		}
		if t, _ := strconv.ParseInt(d.Ts, 10, 64); t > ts {
			ts = t
		}
	}
	if side != "long" && side != "short" {
		return "", LiveEvent{}
	}
	liq := CryptoLiquidation{Symbol: sym, Side: side, Price: price, Time: ts}
	if ctVal != nil && sz > 0 {
		if cv, ok := ctVal(item.InstID); ok && cv > 0 {
			qty := sz * cv
			liq.Qty = new(qty)
			liq.QtyUSD = new(qty * price)
		}
	}
	return sym, LiveEvent{"crypto_liquidation", liq}
}

// okxLiqSide 映射被强平持仓方向：long/short 直接用；单向持仓 net 按平仓方向 side 映射
// （sell 平多 → long，buy 平空 → short）；其余返回空（丢弃）。
func okxLiqSide(posSide, side string) string {
	switch posSide {
	case "long", "short":
		return posSide
	case "net":
		switch side {
		case "sell":
			return "long"
		case "buy":
			return "short"
		}
	}
	return ""
}

// isStaleLiquidation 判断强平事件是否过期（早于当前时间 60 秒以上，RQ2）。
func isStaleLiquidation(eventMS int64, now time.Time) bool {
	return now.UnixMilli()-eventMS > 60_000
}

// decodeBinanceForceOrder 解析 forceOrder 强平事件。o 对象与顶层的大小写冲突键全部显式声明
// （s/S 品种/方向、e/E 事件类型/时间，及 q/p/ap/l/z/T/X/o/f），避免 encoding/json 大小写不敏感匹配互相覆盖。
// side 映射：S=SELL → 多头被强平（long，卖出平多）；S=BUY → 空头被强平（short，买入平空）。
// 价格取均价 ap（缺失退回 p），数量取原始量 q（币本位），qtyUsd=q×ap。
func decodeBinanceForceOrder(raw []byte) (string, LiveEvent) {
	var msg struct {
		Event string `json:"e"`
		Time  int64  `json:"E"`
		Order struct {
			Symbol      string `json:"s"`
			Side        string `json:"S"`
			OrderType   string `json:"o"`
			TimeInForce string `json:"f"`
			Qty         string `json:"q"`
			Price       string `json:"p"`
			AvgPrice    string `json:"ap"`
			Status      string `json:"X"`
			LastQty     string `json:"l"`
			FilledQty   string `json:"z"`
			TradeTime   int64  `json:"T"`
		} `json:"o"`
	}
	if json.Unmarshal(raw, &msg) != nil || msg.Event != "forceOrder" {
		return "", LiveEvent{}
	}
	o := msg.Order
	price := liveFloat(o.AvgPrice)
	if price == 0 {
		price = liveFloat(o.Price)
	}
	qty := liveFloat(o.Qty)
	if qty <= 0 || price <= 0 || o.Symbol == "" {
		return "", LiveEvent{}
	}
	var side string
	switch o.Side {
	case "SELL":
		side = "long"
	case "BUY":
		side = "short"
	default:
		return "", LiveEvent{}
	}
	ts := o.TradeTime
	if ts == 0 {
		ts = msg.Time
	}
	return o.Symbol, LiveEvent{"crypto_liquidation", CryptoLiquidation{Symbol: o.Symbol, Side: side, Price: price, Qty: new(qty), QtyUSD: new(qty * price), Time: ts}}
}

func liveFloat(s string) float64 {
	v, _ := strconv.ParseFloat(s, 64)
	return v
}

// annotateCryptoVenue 给实时事件标注交易所与市场（X3：事件必须带 venue/market）。
func annotateCryptoVenue(event LiveEvent, venue, market string) LiveEvent {
	switch data := event.Data.(type) {
	case CryptoTick:
		data.Venue, data.Market = venue, market
		event.Data = data
	case CryptoBar:
		data.Venue, data.Market = venue, market
		event.Data = data
	}
	return event
}
