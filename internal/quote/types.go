// Package quote 是 A 股 / 场内基金 / 指数的盘中行情引擎（方案 8.2，V9b）。
//
// 职责：
//   - 源适配：通达信批量报价（主）与腾讯批量报价（备），按健康状况与新鲜度选主源（V9a 实测：通达信早 0.9–1.7 秒）；
//   - 调度：焦点个股 1.5 秒、自选与指数合并批量 3 秒（每批 ≤80 只）；非交易时段只取首帧，失败按 1/3/10 秒退避；
//   - 合成：焦点个股的当日分时（价、均价、量）与各周期当前这根 K，快照到达即更新，每 60 秒用分时数据校准；
//   - 逐笔：焦点个股每 3 秒按末尾对齐增量拉取；
//   - 推送：经发布函数交给 job.LiveQuoteHub（SSE 主题 quote / bar / minute / tick），本包不依赖 web 与 job。
package quote

import (
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"
)

// Shanghai 是 A 股交易所时区（固定 UTC+8，不依赖系统时区库）。
var Shanghai = time.FixedZone("CST", 8*3600)

// 证券类别：与 store.SecStock / store.SecFund 取值一致，另加指数。
const (
	KindStock = "stock"
	KindFund  = "fund"
	KindIndex = "index"
)

// 市场编号与通达信协议一致：0 深、1 沪、2 北。
const (
	MarketSZ uint8 = 0
	MarketSH uint8 = 1
	MarketBJ uint8 = 2
)

var (
	reSixDigits = regexp.MustCompile(`^\d{6}$`)
	reIndexCode = regexp.MustCompile(`^(sh|sz|bj)\d{6}$`)
)

// Key 唯一标识一只证券。个股与场内基金用 6 位代码（市场由代码推断）；
// 指数必须带市场前缀（如 sh000001 上证指数，与深市 000001 平安银行区分）。
type Key struct {
	Kind string
	Code string
}

// ParseKey 校验类别与代码。
func ParseKey(kind, code string) (Key, bool) {
	switch kind {
	case KindStock, KindFund:
		return Key{kind, code}, reSixDigits.MatchString(code)
	case KindIndex:
		code = strings.ToLower(code)
		return Key{kind, code}, reIndexCode.MatchString(code)
	}
	return Key{}, false
}

func (k Key) String() string { return k.Kind + ":" + k.Code }

// Market 返回通达信市场编号。
func (k Key) Market() uint8 {
	if k.Kind == KindIndex {
		switch k.Code[:2] {
		case "sh":
			return MarketSH
		case "bj":
			return MarketBJ
		}
		return MarketSZ
	}
	return codeMarket(k.Code)
}

// Symbol 返回 6 位代码（指数去掉市场前缀）。
func (k Key) Symbol() string {
	if k.Kind == KindIndex && len(k.Code) == 8 {
		return k.Code[2:]
	}
	return k.Code
}

// Prefixed 返回带市场前缀的代码（腾讯行情的键，如 sh600519、bj920000）。
func (k Key) Prefixed() string {
	if k.Kind == KindIndex {
		return k.Code
	}
	switch k.Market() {
	case MarketSH:
		return "sh" + k.Code
	case MarketBJ:
		return "bj" + k.Code
	}
	return "sz" + k.Code
}

// STAR 判断是否科创板（688/689）：腾讯对科创板成交量以股为单位，其余为手。
func (k Key) STAR() bool {
	return k.Kind != KindIndex && (strings.HasPrefix(k.Code, "688") || strings.HasPrefix(k.Code, "689"))
}

// codeMarket 按 6 位代码推断市场：北交所 4/8 开头与 92 开头；沪市 5/6/9（900 为沪 B）；其余深市。
func codeMarket(code string) uint8 {
	if len(code) != 6 {
		return MarketSZ
	}
	switch {
	case code[0] == '4', code[0] == '8', strings.HasPrefix(code, "92"):
		return MarketBJ
	case code[0] == '5', code[0] == '6', code[0] == '9':
		return MarketSH
	}
	return MarketSZ
}

// 主题：quote:{kind}:{code}、bar:{kind}:{code}:{period}、minute:{kind}:{code}、tick:{kind}:{code}。
const (
	TopicQuote  = "quote"
	TopicBar    = "bar"
	TopicMinute = "minute"
	TopicTick   = "tick"
)

// 事件类型。stock_quote 沿用旧名，旧页面与价格告警按完整快照消费。
const (
	EventQuote  = "stock_quote"
	EventBar    = "bar"
	EventMinute = "minute"
	EventTick   = "tick"
)

// Periods 是服务端合成“当前这根 K”的周期（周、月 K 由前端用日线合成）。
var Periods = []string{"1m", "5m", "15m", "30m", "60m", "1d"}

var periodMinutes = map[string]int{"1m": 1, "5m": 5, "15m": 15, "30m": 30, "60m": 60}

// Topic 是解析后的行情主题。
type Topic struct {
	Name   string // quote / bar / minute / tick
	Key    Key
	Period string // 仅 bar
}

// ParseTopic 解析行情主题；不是本引擎的主题返回 false。
func ParseTopic(topic string) (Topic, bool) {
	parts := strings.Split(topic, ":")
	if len(parts) < 3 {
		return Topic{}, false
	}
	key, ok := ParseKey(parts[1], parts[2])
	if !ok {
		return Topic{}, false
	}
	switch parts[0] {
	case TopicQuote, TopicMinute, TopicTick:
		if len(parts) != 3 {
			return Topic{}, false
		}
		return Topic{Name: parts[0], Key: key}, true
	case TopicBar:
		if len(parts) != 4 || !validPeriod(parts[3]) {
			return Topic{}, false
		}
		return Topic{Name: TopicBar, Key: key, Period: parts[3]}, true
	}
	return Topic{}, false
}

func validPeriod(p string) bool {
	_, ok := periodMinutes[p]
	return ok || p == "1d"
}

// Focus 表示该主题需要焦点级服务（1.5 秒快照、分时、当前 K、逐笔）。
func (t Topic) Focus() bool { return t.Name != TopicQuote }

func (t Topic) String() string {
	if t.Name == TopicBar {
		return fmt.Sprintf("%s:%s:%s:%s", t.Name, t.Key.Kind, t.Key.Code, t.Period)
	}
	return fmt.Sprintf("%s:%s:%s", t.Name, t.Key.Kind, t.Key.Code)
}

// QuoteTopic / BarTopic / MinuteTopic / TickTopic 构造主题字符串。
func QuoteTopic(k Key) string              { return TopicQuote + ":" + k.String() }
func BarTopic(k Key, period string) string { return TopicBar + ":" + k.String() + ":" + period }
func MinuteTopic(k Key) string             { return TopicMinute + ":" + k.String() }
func TickTopic(k Key) string               { return TopicTick + ":" + k.String() }

// Level 是五档盘口的一档（量为手）。
type Level struct {
	Price float64 `json:"price"`
	Vol   int64   `json:"vol"`
}

// Quote 是一笔规范化后的行情快照。JSON 字段与 web.LiveQuote 保持一致（旧页面与告警直接消费），
// 另加 recvAt / feed / seq 三个引擎字段。
type Quote struct {
	Kind      string  `json:"kind"`
	Code      string  `json:"code"`
	Name      string  `json:"name"`
	Price     float64 `json:"price"`
	PreClose  float64 `json:"preClose"`
	Open      float64 `json:"open"`
	High      float64 `json:"high"`
	Low       float64 `json:"low"`
	Change    float64 `json:"change"`
	ChangePct float64 `json:"changePct"`
	Volume    float64 `json:"volume"` // 股
	Amount    float64 `json:"amount"` // 元
	Date      string  `json:"date"`   // YYYY-MM-DD
	// Time 是快照时间（北京时间 YYYY-MM-DD HH:MM:SS）。腾讯取交易所快照时间；
	// 通达信报价没有可用的快照时间（ServerTime 不是墙钟，见 docs/realtime-probe.md），取服务端收到的时间。
	Time         string  `json:"time"`
	ExchangeTime bool    `json:"exchangeTime"` // 快照时间来自交易所。切回接收时间时增量帧要带 false。
	Trading      bool    `json:"trading"`
	Source       string  `json:"source"`
	Bids         []Level `json:"bids,omitempty"`
	Asks         []Level `json:"asks,omitempty"`
	// RecvAt 是服务端收到这笔快照的时间（Unix 毫秒），前端据此显示“N 秒前”与延迟。
	RecvAt int64 `json:"recvAt"`
	// Feed：live 主源实时；backup 主源不可用、备源 3 秒；slow 主备都失败、10 秒重试；closed 非交易时段。
	Feed string `json:"feed"`
	Seq  uint64 `json:"seq"`
	// Suspect：所有源的价格都偏离本地收盘过大（单位错等），这笔不带价格，页面写“报价待核”。不加 omitempty：增量推送要能推回 false。
	Suspect bool `json:"suspect"`
	// Halted：停牌（见 halt.go）。价格是昨收、涨跌为 0，页面写“停牌”，不写“交易中”和 0.00%。同样不加 omitempty。
	Halted bool `json:"halted"`
}

// AlertSample 供价格告警引擎使用（与 web.LiveQuote 同口径）。
func (q Quote) AlertSample() (float64, float64, time.Time, bool) {
	at, err := time.ParseInLocation("2006-01-02 15:04:05", q.Time, Shanghai)
	change := q.ChangePct
	if q.PreClose <= 0 {
		change = math.NaN()
	}
	return q.Price, change, at, q.Trading && err == nil && !q.Suspect && !q.Halted && q.Price > 0 // 报价待核的占位不带价格、停牌没有行情，都不触发告警
}

// Key 返回快照对应的证券。
func (q Quote) Key() Key { return Key{q.Kind, q.Code} }

// sameContent 判断两笔快照的行情内容是否相同（含五档），用于去重：没变就不推。
func sameContent(a, b Quote) bool {
	if a.Price != b.Price || a.Volume != b.Volume || a.Amount != b.Amount || a.High != b.High || a.Low != b.Low ||
		a.Open != b.Open || a.PreClose != b.PreClose || a.Trading != b.Trading || a.Name != b.Name || a.Suspect != b.Suspect || a.Halted != b.Halted {
		return false
	}
	return levelsEqual(a.Bids, b.Bids) && levelsEqual(a.Asks, b.Asks)
}

func levelsEqual(a, b []Level) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// finish 补全涨跌额与涨跌幅、价格兜底。
func (q *Quote) finish() {
	if q.Price <= 0 {
		q.Price = q.PreClose
	}
	if q.PreClose > 0 && q.Price > 0 {
		q.Change = math.Round((q.Price-q.PreClose)*1e4) / 1e4 // 去掉浮点尾差，增量推送不因尾差误判“变化”
		q.ChangePct = math.Round((q.Price-q.PreClose)/q.PreClose*1e8) / 1e8
	}
}

// Bar 是一根 K 线（与 web.IntradayBar 同口径：T 为该根结束时刻的 Unix 秒，Label 为北京时间）。
type Bar struct {
	T     int64   `json:"t"`
	Label string  `json:"label"`
	O     float64 `json:"o"`
	H     float64 `json:"h"`
	L     float64 `json:"l"`
	C     float64 `json:"c"`
	V     float64 `json:"v"` // 股
}

// BarEvent 是 bar 主题的事件：当前这根的最新状态；换根时 Closed 带上一根的最终值。
type BarEvent struct {
	Kind      string `json:"kind"`
	Code      string `json:"code"`
	Period    string `json:"period"`
	Bar       Bar    `json:"bar"`
	Closed    *Bar   `json:"closed,omitempty"`
	Synthetic bool   `json:"synthetic"` // true：还没有用通达信分钟数据校准过
	RecvAt    int64  `json:"recvAt"`
}

// MinutePoint 是分时的一个点（第 I 个交易分钟；T 为该分钟结束时刻，与 1 分钟 K 同口径）。
type MinutePoint struct {
	I     int     `json:"i"`
	T     int64   `json:"t"`
	Label string  `json:"label"` // HH:MM
	Price float64 `json:"price"`
	Avg   float64 `json:"avg"`
	Vol   float64 `json:"vol"` // 股；指数为成交额（元，通达信指数分时的“量”是成交额）
}

// MinuteEvent 是 minute 主题的事件：Full 为 true 时 Points 是全天全量（校准后），否则只含变化的点。
type MinuteEvent struct {
	Generation string        `json:"generation,omitempty"`
	Kind       string        `json:"kind"`
	Code       string        `json:"code"`
	Date       string        `json:"date"`
	PreClose   float64       `json:"preClose"`
	Seq        uint64        `json:"seq"`
	Full       bool          `json:"full"`
	Synthetic  bool          `json:"synthetic"`
	Points     []MinutePoint `json:"points"`
}

// Tick 是一笔逐笔成交。通达信逐笔时间只到分钟；ID 在当日内单调递增，用于 since 补齐。
type Tick struct {
	ID    uint64  `json:"id"`
	Time  string  `json:"time"` // HH:MM
	Price float64 `json:"price"`
	Lots  int     `json:"lots"` // 手
	Num   int     `json:"num"`  // 笔数
	Side  string  `json:"side"` // buy 主动买 / sell 主动卖 / neutral
}

// TickEvent 是 tick 主题的事件：本次新增的逐笔；Gap 为 true 表示两次拉取之间新增过多、可能漏数。
type TickEvent struct {
	Date       string `json:"date"`
	Generation string `json:"generation"`
	Kind       string `json:"kind"`
	Code       string `json:"code"`
	Last       uint64 `json:"last"`
	Gap        bool   `json:"gap,omitempty"`
	Ticks      []Tick `json:"ticks"`
}
