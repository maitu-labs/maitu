package quote

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/bensema/gotdx"
	"github.com/bensema/gotdx/proto"
	"github.com/bensema/gotdx/types"
)

// tdxMaxBatch：通达信批量报价每次最多返回 80 只，多了静默截断（V9a 第 3 节）。
const tdxMaxBatch = 80

// tdxClient 是通达信单连接上用到的方法（抽出来便于测试）。
type tdxClient interface {
	GetSecurityQuotes(markets []uint8, codes []string) (*proto.GetSecurityQuotesReply, error)
	GetMinuteTimeData(market uint8, code string) (*proto.GetMinuteTimeDataReply, error)
	GetTransactionData(market uint8, code string, start uint16, count uint16) (*proto.GetTransactionDataReply, error)
	GetKLine(category uint16, market uint8, code string, start uint16, count uint16, times uint16, adjust uint16) (*proto.GetSecurityBarsReply, error)
	Disconnect() error
}

type tdxDialer func(host string, timeout time.Duration) (tdxClient, error)

func dialTDX(host string, timeout time.Duration) (tdxClient, error) {
	sec := max(1, int(timeout/time.Second))
	c := gotdx.New(gotdx.WithTCPAddress(host), gotdx.WithSingleConnectionMode(), gotdx.WithTimeoutSec(sec))
	if _, err := c.Connect(); err != nil {
		_ = c.Disconnect()
		return nil, err
	}
	return c, nil
}

// hostScore 是一台主站的滚动延迟与失败记录：连接只绑一台主站，失败即换分数最好的那台（V9a 第 2 节：
// 同一主站不同时段可差 3 倍以上并偶发超时，不能写死一台）。
type hostScore struct {
	ewma      time.Duration
	fails     int
	downUntil time.Time
}

type tdxLane struct {
	busy   chan struct{}
	client tdxClient
	host   string
	slow   int // 连续慢请求次数（>1.5 秒），连续 3 次换主站
}

// TDXSource 是通达信批量报价源（同时实现 DetailSource）。
type TDXSource struct {
	dial    tdxDialer
	timeout time.Duration
	now     func() time.Time

	mu     sync.Mutex
	hosts  []string
	scores map[string]*hostScore
	lanes  [3]tdxLane
	closed bool
}

// NewTDXSource 创建通达信源；hosts 为空时用 gotdx 内置主站列表。
func NewTDXSource(hosts []string) *TDXSource {
	if len(hosts) == 0 {
		hosts = gotdx.MainHostAddresses()
	}
	hosts = append([]string(nil), hosts...)
	rand.Shuffle(len(hosts), func(i, j int) { hosts[i], hosts[j] = hosts[j], hosts[i] })
	s := &TDXSource{dial: dialTDX, timeout: 3 * time.Second, now: time.Now, hosts: hosts, scores: map[string]*hostScore{}}
	for i := range s.lanes {
		s.lanes[i].busy = make(chan struct{}, 1)
	}
	return s
}

func (s *TDXSource) Name() string  { return "tdx" }
func (s *TDXSource) Label() string { return "通达信批量报价" }
func (s *TDXSource) MaxBatch() int { return tdxMaxBatch }
func (s *TDXSource) Stamped() bool { return false }

// Close 断开所有连接。
func (s *TDXSource) Close() {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	for i := range s.lanes {
		l := &s.lanes[i]
		l.busy <- struct{}{}
		if l.client != nil {
			_ = l.client.Disconnect()
			l.client = nil
		}
		<-l.busy
	}
}

// pickHost 选分数最好的可用主站：未测过的按 300ms 估计，降级中的跳过；全部降级时选降级最早结束的。
func (s *TDXSource) pickHost(exclude string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	best, bestScore := "", time.Duration(1<<62)
	fallback, fallbackUntil := "", time.Time{}
	for _, h := range s.hosts {
		if h == exclude && len(s.hosts) > 1 {
			continue
		}
		sc := s.scores[h]
		score := 300 * time.Millisecond
		if sc != nil {
			if now.Before(sc.downUntil) {
				if fallback == "" || sc.downUntil.Before(fallbackUntil) {
					fallback, fallbackUntil = h, sc.downUntil
				}
				continue
			}
			if sc.ewma > 0 {
				score = sc.ewma
			}
		}
		if score < bestScore {
			best, bestScore = h, score
		}
	}
	if best == "" {
		return fallback
	}
	return best
}

func (s *TDXSource) recordHost(host string, latency time.Duration, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sc := s.scores[host]
	if sc == nil {
		sc = &hostScore{}
		s.scores[host] = sc
	}
	if err != nil {
		sc.fails++
		if sc.fails >= 2 {
			sc.downUntil = s.now().Add(2 * time.Minute)
		}
		return
	}
	sc.fails = 0
	if sc.ewma == 0 {
		sc.ewma = latency
	} else {
		sc.ewma = (sc.ewma*4 + latency) / 5
	}
}

// do 在指定通道的连接上执行一次请求；连接不存在就按分数连一台主站；失败断开，下次换主站。
func (s *TDXSource) do(ctx context.Context, lane Lane, fn func(c tdxClient) error) error {
	l := &s.lanes[lane]
	select {
	case <-ctx.Done():
		return ctx.Err()
	case l.busy <- struct{}{}:
	}
	defer func() { <-l.busy }()
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return errors.New("通达信行情源已关闭")
	}
	if l.client == nil {
		host := s.pickHost("")
		if host == "" {
			return errors.New("无可用通达信行情主站")
		}
		timeout := s.timeout
		if dl, ok := ctx.Deadline(); ok {
			timeout = min(timeout, time.Until(dl))
			if timeout <= 0 {
				return context.DeadlineExceeded
			}
		}
		c, err := s.dial(host, timeout)
		if err != nil {
			s.recordHost(host, 0, err)
			return fmt.Errorf("连接通达信主站失败：%w", err)
		}
		l.client, l.host, l.slow = c, host, 0
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	started := time.Now()
	err := fn(l.client)
	latency := time.Since(started)
	s.recordHost(l.host, latency, err)
	if err != nil {
		_ = l.client.Disconnect()
		l.client = nil
		return err
	}
	if latency > slowLatency {
		l.slow++
		if l.slow >= 3 && s.pickHost(l.host) != l.host {
			_ = l.client.Disconnect()
			l.client = nil
		}
	} else {
		l.slow = 0
	}
	return nil
}

// Quotes 批量取报价（每批 ≤80）；按市场 + 代码对应结果，不按位置。
func (s *TDXSource) Quotes(ctx context.Context, lane Lane, keys []Key) (map[Key]Quote, error) {
	if len(keys) == 0 {
		return map[Key]Quote{}, nil
	}
	if len(keys) > tdxMaxBatch {
		keys = keys[:tdxMaxBatch]
	}
	markets := make([]uint8, len(keys))
	codes := make([]string, len(keys))
	lookup := make(map[string][]Key, len(keys))
	for i, k := range keys {
		markets[i], codes[i] = k.Market(), k.Symbol()
		id := fmt.Sprintf("%d:%s", markets[i], codes[i])
		lookup[id] = append(lookup[id], k)
	}
	var reply *proto.GetSecurityQuotesReply
	err := s.do(ctx, lane, func(c tdxClient) error {
		var e error
		reply, e = c.GetSecurityQuotes(markets, codes)
		return e
	})
	if err != nil {
		return nil, err
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	now := s.now()
	out := make(map[Key]Quote, len(keys))
	for _, item := range reply.List {
		for _, k := range lookup[fmt.Sprintf("%d:%s", item.Market, strings.TrimSpace(item.Code))] {
			if q, ok := tdxQuote(k, item, now); ok {
				out[k] = q
			}
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("通达信%w（请求 %d 只）", errEmpty, len(keys))
	}
	return out, nil
}

// tdxQuote 把通达信报价转成规范快照：成交量（手）×100 → 股；快照时间用服务端收到的时间（ServerTime 不可用）。
// 价格按证券真实精度换算（场内基金协议单位是厘，gotdx 按分解码会放大 10 倍，见 tdxunit.go）。
func tdxQuote(k Key, item proto.SecurityQuote, now time.Time) (Quote, bool) {
	price := item.Price
	if price <= 0 {
		price = item.Close
	}
	q := Quote{
		Kind: k.Kind, Code: k.Code, Price: k.quotePrice(price), PreClose: k.quotePrice(item.PreClose), Open: k.quotePrice(item.Open),
		High: k.quotePrice(item.High), Low: k.quotePrice(item.Low), Volume: float64(item.Vol) * 100, Amount: item.Amount, Source: "tdx",
	}
	for _, lv := range item.BidLevels {
		if lv.Price > 0 {
			q.Bids = append(q.Bids, Level{Price: k.quotePrice(lv.Price), Vol: int64(lv.Vol)})
		}
	}
	for _, lv := range item.AskLevels {
		if lv.Price > 0 {
			q.Asks = append(q.Asks, Level{Price: k.quotePrice(lv.Price), Vol: int64(lv.Vol)})
		}
	}
	if k.Kind == KindIndex { // 指数没有五档，协议在这些位置放的是别的数
		q.Bids, q.Asks = nil, nil
	}
	q.finish()
	if q.Price <= 0 {
		return Quote{}, false
	}
	sh := now.In(Shanghai)
	q.Date, q.Time = sh.Format("2006-01-02"), sh.Format("2006-01-02 15:04:05")
	return q, true
}

// Minute 取当日分时：第 i 个点对应开盘后第 i 个交易分钟，最后一点是正在走的这一分钟（V9a 第 5 节）。
func (s *TDXSource) Minute(ctx context.Context, key Key) ([]RawMinute, error) {
	var reply *proto.GetMinuteTimeDataReply
	err := s.do(ctx, LaneDetail, func(c tdxClient) error {
		var e error
		reply, e = c.GetMinuteTimeData(key.Market(), key.Symbol())
		return e
	})
	if err != nil {
		return nil, err
	}
	out := make([]RawMinute, 0, len(reply.List))
	for _, p := range reply.List {
		out = append(out, RawMinute{Price: key.detailPrice(p.Price), Avg: key.detailAvg(p.Avg), Lots: p.Vol})
	}
	return out, ctx.Err()
}

// Ticks 取逐笔（start=0 最新一页，页内升序）。
func (s *TDXSource) Ticks(ctx context.Context, key Key, start, count int) ([]RawTick, error) {
	var reply *proto.GetTransactionDataReply
	err := s.do(ctx, LaneDetail, func(c tdxClient) error {
		var e error
		reply, e = c.GetTransactionData(key.Market(), key.Symbol(), uint16(start), uint16(count))
		return e
	})
	if err != nil {
		return nil, err
	}
	out := make([]RawTick, 0, len(reply.List))
	for _, t := range reply.List {
		side := "neutral"
		switch strings.ToUpper(t.Action) {
		case "BUY":
			side = "buy"
		case "SELL":
			side = "sell"
		}
		out = append(out, RawTick{Time: t.Time, Price: key.detailPrice(t.Price), Lots: t.Vol, Num: t.Num, Side: side})
	}
	return out, ctx.Err()
}

var tdxBarCategory = map[string]uint16{
	"1m": types.KLINE_TYPE_1MIN, "5m": types.KLINE_TYPE_5MIN, "15m": types.KLINE_TYPE_15MIN,
	"30m": types.KLINE_TYPE_30MIN, "60m": types.KLINE_TYPE_1HOUR,
}

// Bars 取最近 count 根分钟 K（升序，时间为该根结束时刻）。
func (s *TDXSource) Bars(ctx context.Context, key Key, period string, count int) ([]Bar, error) {
	cat, ok := tdxBarCategory[period]
	if !ok {
		return nil, fmt.Errorf("不支持的周期 %s", period)
	}
	var reply *proto.GetSecurityBarsReply
	err := s.do(ctx, LaneDetail, func(c tdxClient) error {
		var e error
		reply, e = c.GetKLine(cat, key.Market(), key.Symbol(), 0, uint16(count), 1, types.AdjustNone)
		return e
	})
	if err != nil {
		return nil, err
	}
	out := make([]Bar, 0, len(reply.List))
	for _, b := range reply.List {
		if b.Close <= 0 {
			continue
		}
		dt := time.Date(b.DateTime.Year(), b.DateTime.Month(), b.DateTime.Day(), b.DateTime.Hour(), b.DateTime.Minute(), 0, 0, Shanghai)
		out = append(out, Bar{T: dt.Unix(), Label: dt.Format("2006-01-02 15:04"), O: b.Open, H: b.High, L: b.Low, C: b.Close, V: b.Vol})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].T < out[j].T })
	return out, ctx.Err()
}
