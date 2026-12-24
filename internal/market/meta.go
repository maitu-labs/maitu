package market

import (
	"fmt"
	"time"
	_ "time/tzdata" // 美股按 IANA America/New_York 换算夏令时；主程序已内置，这里保证单测与插件 SDK 同口径

	ds "market-thermometer/internal/datasource"
)

// 市场元数据（方案 8.6）：把散落在行情引擎、读盘、风险地图里的 A 股假设集中成一份定义。
// CN 的每个取值都与现有代码逐位一致（见 meta_test.go 的对照测试），美股按交易所当地时间与规则定义。
// 本包只描述“规则是什么”，不接数据源、不读库；节假日由各市场日历（CN 走 trade_calendar，US 见 nyse.go）提供。

// Clock 是交易所当地的钟点（时、分）。
type Clock struct{ H, M int }

func (c Clock) minutes() int { return c.H*60 + c.M }

// String 返回 HH:MM。
func (c Clock) String() string { return fmt.Sprintf("%02d:%02d", c.H, c.M) }

// ParseClock 解析 HH:MM（00:00–23:59，必须两位数）。
func ParseClock(s string) (Clock, bool) {
	if len(s) != 5 {
		return Clock{}, false
	}
	t, err := time.Parse("15:04", s)
	if err != nil {
		return Clock{}, false
	}
	return Clock{t.Hour(), t.Minute()}, true
}

// Session 是一段交易时段 [Open, Close]，钟点按交易所当地时间。
type Session struct {
	Open  Clock `json:"open"`
	Close Clock `json:"close"`
}

// LimitRule 是涨跌停规则的类型。
type LimitRule string

const (
	// LimitRuleCNBoard：按板块涨跌幅（主板 10%、创业板与科创板 20%、北交所 30%），历次变化、ST 与基金的规则见 sim.PriceLimitRateOn。
	LimitRuleCNBoard LimitRule = "cn_board"
	// LimitRuleNone：没有日内涨跌停价格上下限（美股只有个股熔断 LULD 与全市场熔断，不当作价格上下限）。
	LimitRuleNone LimitRule = "none"
)

// Palette 是涨跌配色惯例。
type Palette string

const (
	PaletteRedUp   Palette = "red_up"   // 红涨绿跌（A 股惯例）
	PaletteGreenUp Palette = "green_up" // 绿涨红跌（欧美惯例）
)

// Meta 是一个市场的交易规则与展示惯例。
type Meta struct {
	ID       string `json:"id"`       // CN / US
	Kind     string `json:"kind"`     // 证券类别（路由里的 {kind}）：A 股用 stock/fund/ofund/index，美股统一为 us
	Name     string `json:"name"`     // 白话名
	TZ       string `json:"tz"`       // IANA 时区
	Currency string `json:"currency"` // ISO 4217
	Symbol   string `json:"symbol"`   // 货币符号（展示用）
	// Regular 是常规连续交易时段（A 股上午、下午两段；美股一段）。
	Regular []Session `json:"regular"`
	// Extended 是盘前、盘后时段（只用于展示说明，首批不轮询）；没有时为空。
	Extended []Session `json:"extended,omitempty"`
	// EarlyClose 是规则日历里提前收盘日的默认钟点（美股 13:00）；没有提前收盘制度时为零值。
	// 实际收盘以当天日历的 Day.EarlyClose 为准（插件同步或手动补录可能给出别的钟点），见 SessionsOn。
	EarlyClose Clock `json:"earlyClose"`
	// QuoteWindows 是行情轮询窗口（含集合竞价与收盘缓冲），与 quote.InSession、datasource.InCNTradingSession 同口径。
	QuoteWindows []Session `json:"quoteWindows"`
	// FinalAfter 是当地日线“定稿”的钟点：早于它只到上一自然日（A 股 15:30，与 datasource.LatestFinalDate 一致）。
	FinalAfter Clock `json:"finalAfter"`
	// LotSize 是最小买入单位（股）：A 股 100，美股 1（不做碎股）。
	LotSize int `json:"lotSize"`
	// Limit 是涨跌停规则；美股 LimitRuleNone。
	Limit LimitRule `json:"limit"`
	// SameDaySell 表示当天买入当天能卖（美股 true；A 股 T+1 为 false）。
	SameDaySell bool `json:"sameDaySell"`
	// StampDuty 表示卖出有印花税（A 股 true；美股没有）。
	StampDuty bool `json:"stampDuty"`
	// Palette 是该市场的涨跌配色惯例；实际显示仍以用户设置为准（美股默认跟随全站红涨绿跌）。
	Palette Palette `json:"palette"`
	// Notes 是白话的规则提醒（例如美股熔断），只做展示。
	Notes []string `json:"notes,omitempty"`

	loc *time.Location
}

// CNMeta 是 A 股（沪深北）的规则。取值与现有代码一致：
// 交易时段 quote/session.go；轮询窗口 quote.InSession / datasource.InCNTradingSession；定稿 datasource.LatestFinalDate；
// 一手 100 股 readbar.LotSize / sim.Params.LotSize；时区沿用 datasource.Shanghai。
var CNMeta = Meta{
	ID: "CN", Kind: "stock", Name: "A股", TZ: "Asia/Shanghai", Currency: "CNY", Symbol: "¥",
	Regular:      []Session{{Clock{9, 30}, Clock{11, 30}}, {Clock{13, 0}, Clock{15, 0}}},
	QuoteWindows: []Session{{Clock{9, 15}, Clock{11, 32}}, {Clock{12, 58}, Clock{15, 5}}},
	FinalAfter:   Clock{15, 30},
	LotSize:      100,
	Limit:        LimitRuleCNBoard,
	StampDuty:    true,
	Palette:      PaletteRedUp,
	loc:          ds.Shanghai,
}

// USMeta 是美股（NYSE、NASDAQ 等）的规则：美东 09:30–16:00，盘前 04:00–09:30、盘后 16:00–20:00（首批只显示常规时段）；
// 提前收盘日 13:00；1 股起买、没有涨跌停、当天能卖、没有印花税。日线按美东当地日期，不换算成北京日期。
var USMeta = Meta{
	ID: "US", Kind: "us", Name: "美股", TZ: "America/New_York", Currency: "USD", Symbol: "$",
	Regular:      []Session{{Clock{9, 30}, Clock{16, 0}}},
	Extended:     []Session{{Clock{4, 0}, Clock{9, 30}}, {Clock{16, 0}, Clock{20, 0}}},
	EarlyClose:   Clock{13, 0},
	QuoteWindows: []Session{{Clock{9, 30}, Clock{16, 5}}},
	// 美东 17:00 才算当天日线定稿：Yahoo、腾讯收盘后约 30 分钟才补齐当天成交量（U1 实测，收盘后 2 分钟 AAPL 只有最终量的 89%），
	// 留 1 小时余量；之后每次同步还会重取最近 7 天并覆盖，个别源更晚修正也会在下一个交易日补上。
	FinalAfter:  Clock{17, 0},
	LotSize:     1,
	Limit:       LimitRuleNone,
	SameDaySell: true,
	Palette:     PaletteRedUp,
	Notes: []string{
		"美股没有涨跌停；个股有涨跌幅熔断（LULD），短时暂停交易后恢复",
		"标普 500 指数日内下跌 7%、13% 暂停交易 15 分钟，下跌 20% 当天休市",
		"当天买入当天可卖；保证金账户的日内交易次数另有规则（PDT）",
	},
	loc: mustLoad("America/New_York"),
}

func mustLoad(name string) *time.Location {
	loc, err := time.LoadLocation(name)
	if err != nil {
		panic("market: 加载时区 " + name + " 失败: " + err.Error())
	}
	return loc
}

// Metas 是全部已定义的市场（展示顺序）。
var Metas = []*Meta{&CNMeta, &USMeta}

// MetaFor 按市场 ID（CN / US，大小写不敏感）返回元数据。
func MetaFor(id string) (*Meta, bool) {
	for _, m := range Metas {
		if equalFold(m.ID, id) {
			return m, true
		}
	}
	return nil, false
}

// MetaForKind 按证券类别返回所属市场：us → 美股；stock、fund、ofund、index → A 股。未知类别返回 false。
func MetaForKind(kind string) (*Meta, bool) {
	switch kind {
	case "us":
		return &USMeta, true
	case "stock", "fund", "ofund", "index":
		return &CNMeta, true
	}
	return nil, false
}

func equalFold(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		x, y := a[i], b[i]
		if 'a' <= x && x <= 'z' {
			x -= 'a' - 'A'
		}
		if 'a' <= y && y <= 'z' {
			y -= 'a' - 'A'
		}
		if x != y {
			return false
		}
	}
	return true
}

// Location 返回交易所时区。
func (m *Meta) Location() *time.Location {
	if m.loc == nil {
		m.loc = mustLoad(m.TZ)
	}
	return m.loc
}

// LocalDate 返回 t 在交易所当地的日期（YYYY-MM-DD）。美股日线日期一律用它，不用北京日期。
func (m *Meta) LocalDate(t time.Time) string { return t.In(m.Location()).Format(time.DateOnly) }

func weekend(t time.Time) bool { return t.Weekday() == time.Saturday || t.Weekday() == time.Sunday }

func inWindows(t time.Time, ws []Session) bool {
	hm := t.Hour()*60 + t.Minute()
	for _, w := range ws {
		if hm >= w.Open.minutes() && hm <= w.Close.minutes() {
			return true
		}
	}
	return false
}

// InQuoteWindow 判断 t 是否在行情轮询窗口内（只排除周末，节假日由调用方的日历覆盖）。
// CN 与 quote.InSession、datasource.InCNTradingSession 逐分钟一致。
func (m *Meta) InQuoteWindow(t time.Time) bool {
	lt := t.In(m.Location())
	return !weekend(lt) && inWindows(lt, m.QuoteWindows)
}

// LatestFinalDate 返回当地“已定稿”的最后一个自然日：早于 FinalAfter 只到前一天（不看节假日）。
// CN 与 datasource.LatestFinalDate 一致。
func (m *Meta) LatestFinalDate(now time.Time) string {
	t := now.In(m.Location())
	if t.Hour()*60+t.Minute() < m.FinalAfter.minutes() {
		t = t.AddDate(0, 0, -1)
	}
	return t.Format(time.DateOnly)
}

// Interval 是一段绝对时间 [Open, Close)。
type Interval struct {
	Open  time.Time `json:"open"`
	Close time.Time `json:"close"`
}

// earlyCloseOn 返回这一天的提前收盘钟点：以当天日历给的钟点（Day.EarlyClose，插件或手动补录）为准，
// 钟点不合法时回落到规则默认值（Meta.EarlyClose）；没有提前收盘返回 false。
func (m *Meta) earlyCloseOn(day Day) (Clock, bool) {
	if day.EarlyClose == "" {
		return Clock{}, false
	}
	if c, ok := ParseClock(day.EarlyClose); ok {
		return c, true
	}
	return m.EarlyClose, m.EarlyClose != (Clock{})
}

// SessionsOn 返回当地日期 date 的常规交易时段（绝对时间，夏令时由时区库换算）。
// day 来自该市场的日历：休市返回 nil；提前收盘时最后一段收在当天的实际钟点（见 earlyCloseOn）。
func (m *Meta) SessionsOn(day Day) []Interval {
	if !day.Open {
		return nil
	}
	d, err := time.ParseInLocation(time.DateOnly, day.Date, m.Location())
	if err != nil {
		return nil
	}
	at := func(c Clock) time.Time {
		return time.Date(d.Year(), d.Month(), d.Day(), c.H, c.M, 0, 0, m.Location())
	}
	out := make([]Interval, 0, len(m.Regular))
	for _, s := range m.Regular {
		iv := Interval{Open: at(s.Open), Close: at(s.Close)}
		if c, early := m.earlyCloseOn(day); early {
			ec := at(c)
			if !iv.Open.Before(ec) {
				continue
			}
			if iv.Close.After(ec) {
				iv.Close = ec
			}
		}
		out = append(out, iv)
	}
	return out
}

// InRegularSession 判断 t 是否在常规交易时段内（含开盘、不含收盘那一刻）；day 是 t 所在当地日期的日历。
func (m *Meta) InRegularSession(t time.Time, day Day) bool {
	if day.Date != m.LocalDate(t) {
		return false
	}
	for _, iv := range m.SessionsOn(day) {
		if !t.Before(iv.Open) && t.Before(iv.Close) {
			return true
		}
	}
	return false
}

// PriceDigits 返回价格小数位：A 股股票 2、场内基金 3；美股 ≥1 美元 2 位（0.01），<1 美元 4 位（0.0001）。
func (m *Meta) PriceDigits(kind string, price float64) int {
	if m.ID == USMeta.ID {
		if price > 0 && price < 1 {
			return 4
		}
		return 2
	}
	if kind == "fund" {
		return 3
	}
	return 2
}

// HasPriceLimit 表示该市场是否有日内涨跌停价格上下限。
func (m *Meta) HasPriceLimit() bool { return m.Limit != LimitRuleNone }
