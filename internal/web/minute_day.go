package web

// 日 K 双击弹出的“历史某一天分时”（v7 历史分时，调研见 PR 说明）：
//   - A 股（个股、场内基金、指数，含北交所）：通达信历史分时 GetHistoryMinuteTimeData（按日期取当天 240 个分钟点，回溯约 20 年）；
//     当天开高低收取通达信不复权日线；昨收用当天真实昨收：上一交易日收盘价，除权除息日按通达信除权除息信息换算成除权参考价。
//   - 加密现货：现有币安 / OKX 源的 1 分钟线，一天按 UTC 00:00–24:00（与加密日 K 同口径，北京时间 08:00 至次日 08:00），
//     昨收为前一天 23:59 那根的收盘价，均价为成交额加权均价（VWAP）。
//   - 已经收盘的历史日期结果不会再变，存进 mt.db 的 minute_day_cache（容量上限与淘汰见 store/minute_day.go）；
//     A 股当天的分时走现有的实时分时（前端切到“分时”页），加密当天现取不缓存。
//   - 同一天并发请求合并成一次；通达信同时最多 2 个请求在途，单次总时限 12 秒。

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/bensema/gotdx/proto"
	"github.com/bensema/gotdx/types"
	"golang.org/x/sync/singleflight"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/quote"
)

// MinuteDay 是某证券某一天的分时（统一返回结构，A 股与加密共用）。
type MinuteDay struct {
	Market    string `json:"market"` // cn | crypto
	Kind      string `json:"kind,omitempty"`
	Code      string `json:"code"`
	Date      string `json:"date"` // YYYY-MM-DD（A 股为北京时间交易日，加密为 UTC 日期）
	Available bool   `json:"available"`
	// Reason：Available 为 false 时的白话原因（停牌、非交易日、超出可回溯范围等）。
	Reason    string `json:"reason,omitempty"`
	Suspended bool   `json:"suspended,omitempty"`
	// Live：当天（还没收盘或刚收盘）的数据，不缓存。
	Live   bool   `json:"live,omitempty"`
	Cached bool   `json:"cached,omitempty"`
	Source string `json:"source,omitempty"`
	// Session：cn 为 A 股 240 个分钟槽（09:31–15:00，北京时间）；utc24 为加密 1440 个分钟槽（UTC 日）。
	Session string `json:"session"`
	// 美股（Session 为 us）：常规时段开盘时刻（Unix 秒）、分钟槽数（390，提前收盘日 210）与美东相对 UTC 的偏移（秒，夏令时 −14400）。
	SessionOpen int64 `json:"sessionOpen,omitempty"`
	Slots       int   `json:"slots,omitempty"`
	TZOffset    int   `json:"tzOffset,omitempty"`
	// 美股：试了几台扩展行情主站（取到时即命中第几台）；Retryable 为 true 时“没取到”可能是暂时的，卡片给“重试”。
	Attempts  int  `json:"attempts,omitempty"`
	Retryable bool `json:"retryable,omitempty"`
	// PriceNote：价格口径的提示（美股这一天之后发生过拆股时，分时价与前复权日 K 刻度不同）。
	PriceNote string `json:"priceNote,omitempty"`
	// PreClose：昨收基准。A 股为当天真实昨收（除权除息日为除权参考价，见 PreCloseNote）。
	PreClose     float64 `json:"preClose"`
	PreCloseNote string  `json:"preCloseNote,omitempty"`
	Open         float64 `json:"open"`
	High         float64 `json:"high"`
	Low          float64 `json:"low"`
	Close        float64 `json:"close"`
	Change       float64 `json:"change"`
	ChangePct    float64 `json:"changePct"` // %
	Amplitude    float64 `json:"amplitude"` // %，(最高 − 最低) ÷ 昨收
	// OHLCNote：开高低不是取自日线、而是按分时估算时的说明。
	OHLCNote string  `json:"ohlcNote,omitempty"`
	Volume   float64 `json:"volume"` // A 股个股 / 基金为股；指数为股（通达信日线口径）；加密为基础币数量
	Amount   float64 `json:"amount"` // 元；加密为计价币
	// HasAvg：均价线是否有意义（指数的“均价”字段不是均价，为 false）。
	HasAvg bool `json:"hasAvg"`
	// VolKind：分时点 vol 的含义。shares 股；amount 成交额（元，指数）；base 基础币数量（加密）。
	VolKind string              `json:"volKind"`
	Points  []quote.MinutePoint `json:"points"`
}

// minuteDayBar 是一根不复权日线（Date 为 YYYY-MM-DD）。
type minuteDayBar struct {
	Date                        string
	Open, High, Low, Close, Vol float64
	Amount                      float64
}

// minuteDaySource 是历史分时用到的通达信请求（抽出来便于测试）。
type minuteDaySource interface {
	HistoryMinute(date uint32, market uint8, code string) ([]proto.HistoryMinuteTimeData, error)
	// DailyBars 返回不复权日线，start 为从最新一根往前数的偏移，结果按日期升序。
	DailyBars(index bool, market uint8, code string, start, count uint16) ([]minuteDayBar, error)
	XDXR(market uint8, code string) ([]proto.XDXRItem, error)
}

// minuteDayDeps 是历史分时的运行时依赖：数据源、并发合并、通达信并发上限与除权除息信息缓存。
type minuteDayDeps struct {
	src minuteDaySource
	sf  singleflight.Group
	sem chan struct{}
	// usSem：美股历史分时单独的并发上限（每个请求最多依次连 6 台公共扩展行情主站，不和 A 股的通达信闸门互相挤占）。
	usSem chan struct{}
	mu    sync.Mutex
	xdxr  map[string]xdxrEntry
}

type xdxrEntry struct {
	at    time.Time
	items []proto.XDXRItem
}

const (
	minuteDayTimeout   = 12 * time.Second
	minuteDayXDXRTTL   = 6 * time.Hour
	minuteDayDailyPage = 200
)

func newMinuteDayDeps(src minuteDaySource) *minuteDayDeps {
	return &minuteDayDeps{src: src, sem: make(chan struct{}, 2), usSem: make(chan struct{}, minuteDayUSConcurrency), xdxr: map[string]xdxrEntry{}}
}

// errMinuteDayBusy 表示排队等通达信超时。
var errMinuteDayBusy = errors.New("历史分时请求排队超时")

func (d *minuteDayDeps) acquire(ctx context.Context) error {
	select {
	case d.sem <- struct{}{}:
		return nil
	case <-ctx.Done():
		return errMinuteDayBusy
	}
}

func (d *minuteDayDeps) release() { <-d.sem }

// minuteDayUSConcurrency：同时最多几个美股历史分时在取。
const minuteDayUSConcurrency = 2

func (d *minuteDayDeps) acquireUS(ctx context.Context) error {
	select {
	case d.usSem <- struct{}{}:
		return nil
	case <-ctx.Done():
		return errMinuteDayBusy
	}
}

func (d *minuteDayDeps) releaseUS() { <-d.usSem }

// parseMinuteDayDate 解析 date 参数（YYYY-MM-DD 或 YYYYMMDD）。
func parseMinuteDayDate(s string, loc *time.Location) (time.Time, bool) {
	s = strings.TrimSpace(s)
	for _, layout := range []string{"2006-01-02", "20060102"} {
		if t, err := time.ParseInLocation(layout, s, loc); err == nil && t.Year() >= 1990 {
			return t, true
		}
	}
	return time.Time{}, false
}

// securityMinuteDay：GET /api/securities/{kind}/{code}/minute-day?date=YYYY-MM-DD 某一天的分时（A 股个股、场内基金、指数）。
func (s *Server) securityMinuteDay(w http.ResponseWriter, r *http.Request) {
	k, ok := engineKey(w, r)
	if !ok {
		return
	}
	day, ok := parseMinuteDayDate(r.URL.Query().Get("date"), ds.Shanghai)
	if !ok {
		writeErr(w, http.StatusBadRequest, "日期无效（格式 YYYY-MM-DD）")
		return
	}
	date := day.Format("2006-01-02")
	today := s.now().In(ds.Shanghai).Format("2006-01-02")
	base := MinuteDay{Market: "cn", Kind: k.Kind, Code: k.Code, Date: date, Session: "cn", HasAvg: k.Kind != quote.KindIndex, VolKind: "shares", Points: []quote.MinutePoint{}}
	if k.Kind == quote.KindIndex {
		base.VolKind = "amount"
	}
	switch {
	case date > today:
		writeErr(w, http.StatusBadRequest, "还没到这一天")
		return
	case date == today:
		base.Live, base.Reason = true, "当天的分时在“分时”页实时更新"
		writeJSON(w, http.StatusOK, base)
		return
	case day.Weekday() == time.Saturday || day.Weekday() == time.Sunday:
		base.Reason = "这一天是周末，不交易"
		writeJSON(w, http.StatusOK, base)
		return
	}
	cacheCode := k.String()
	if body, err := s.store.MinuteDayCached(r.Context(), "cn", cacheCode, date, s.now()); err == nil && body != nil {
		var md MinuteDay
		if json.Unmarshal(body, &md) == nil {
			md.Cached = true
			writeJSON(w, http.StatusOK, md)
			return
		}
	}
	v, err, _ := s.mday.sf.Do("cn|"+cacheCode+"|"+date, func() (any, error) {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), minuteDayTimeout)
		defer cancel()
		md, cache, err := s.fetchMinuteDayCN(ctx, k, day, base)
		if err != nil {
			return nil, err
		}
		if cache {
			if body, err := json.Marshal(md); err == nil {
				_ = s.store.SaveMinuteDay(context.WithoutCancel(ctx), "cn", cacheCode, date, body, s.now())
			}
		}
		return md, nil
	})
	if err != nil {
		if errors.Is(err, errMinuteDayBusy) {
			writeErr(w, http.StatusServiceUnavailable, "查看历史分时的请求太多，稍后再试")
			return
		}
		writeErr(w, http.StatusBadGateway, "历史分时暂时取不到（通达信行情服务器没有响应），稍后再试")
		return
	}
	writeJSON(w, http.StatusOK, v)
}

// isTDXNoData 判断通达信历史分时的“没有这只证券”应答（已退市、代码不存在时服务端只回 2 字节，gotdx 报长度不足）。
func isTDXNoData(err error) bool {
	return err != nil && strings.Contains(err.Error(), "invalid history minute response length")
}

// fetchMinuteDayCN 取 A 股某一历史交易日的分时并补齐开高低收与昨收；cache 表示结果可以长期缓存。
func (s *Server) fetchMinuteDayCN(ctx context.Context, k quote.Key, day time.Time, md MinuteDay) (MinuteDay, bool, error) {
	d := s.mday
	if err := d.acquire(ctx); err != nil {
		return md, false, err
	}
	defer d.release()
	dateInt := uint32(day.Year()*10000 + int(day.Month())*100 + day.Day())
	raw, err := d.src.HistoryMinute(dateInt, k.Market(), k.Symbol())
	if err != nil && !isTDXNoData(err) {
		return md, false, err
	}
	points, suspended := quote.HistoryMinutePoints(k, day, raw)
	md.Source = "tdx"
	if len(points) == 0 {
		md.Reason = "这一天没有分时数据：非交易日（节假日）、还没上市或已经退市"
		return md, false, nil
	}
	if suspended {
		md.Suspended = true
		md.Reason = "这一天停牌，全天没有成交"
		return md, true, nil
	}
	md.Available, md.Points = true, points
	if ctx.Err() != nil {
		return md, false, ctx.Err()
	}
	today := s.now().In(ds.Shanghai)
	bar, prev, found, err := locateDaily(func(start, count int) ([]minuteDayBar, error) {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return d.src.DailyBars(k.Kind == quote.KindIndex, k.Market(), k.Symbol(), uint16(start), uint16(count))
	}, day, today)
	if err != nil && ctx.Err() != nil {
		return md, false, ctx.Err()
	}
	last := points[len(points)-1].Price
	if found {
		md.Open, md.High, md.Low, md.Close = bar.Open, bar.High, bar.Low, bar.Close
		md.Volume, md.Amount = bar.Vol, bar.Amount
		md.PreClose = prev.Close
	} else {
		// 日线没取到（通达信日线请求失败或这只证券日线不连续）：开高低按分时估算，不缓存，下次再试。
		md.Open, md.Close = points[0].Price, last
		md.High, md.Low = last, last
		for _, p := range points {
			md.High, md.Low = math.Max(md.High, p.Price), math.Min(md.Low, p.Price)
			if k.Kind == quote.KindIndex {
				md.Amount += p.Vol
			} else {
				md.Volume += p.Vol
				md.Amount += p.Vol * p.Avg
			}
		}
		md.OHLCNote = "开高低按分钟收盘价估算（日线暂时取不到）"
	}
	if k.Kind != quote.KindIndex && md.PreClose > 0 {
		if items, ok := d.xdxrItems(k); ok {
			if ref, ok := exRightsRef(md.PreClose, items, day, priceDigitsFor(k)); ok {
				md.PreClose = ref
				md.PreCloseNote = "除权除息日：昨收为除权参考价"
			}
		}
	}
	// 份额拆分、折算等没有记成“除权除息”的变动（ETF 常见）：开盘相对昨收的跳空超出涨跌幅限制，
	// 说明昨收与当天价格不在同一刻度，不算涨跌，免得出现假的 −50%、+100%。
	if md.PreCloseNote == "" && implausibleGap(k, md.PreClose, md.Open) {
		md.PreClose = 0
		md.PreCloseNote = "开盘价与上一交易日收盘相差超出涨跌幅限制，可能有份额拆分、折算或股本变动，昨收不可比，这一天不算涨跌"
	}
	md.fillChange()
	return md, found, nil
}

// implausibleGap 判断开盘相对昨收的跳空是否超出 A 股任何板块的涨跌幅限制（场内基金 25%，股票 35%，北交所 30% 也在内）。
// 指数没有拆分，不判断。上市首日没有昨收（为 0），不判断。
func implausibleGap(k quote.Key, pre, open float64) bool {
	if k.Kind == quote.KindIndex || pre <= 0 || open <= 0 {
		return false
	}
	limit := 0.35
	if k.Kind == quote.KindFund {
		limit = 0.25
	}
	return math.Abs(open/pre-1) > limit
}

// fillChange 按昨收算涨跌、涨跌幅与振幅。
func (md *MinuteDay) fillChange() {
	if md.PreClose <= 0 {
		return
	}
	md.Change = md.Close - md.PreClose
	md.ChangePct = md.Change / md.PreClose * 100
	md.Amplitude = (md.High - md.Low) / md.PreClose * 100
}

func priceDigitsFor(k quote.Key) int {
	if k.Kind != quote.KindIndex && quote.TDXFundCode(k.Market(), k.Symbol()) {
		return 3
	}
	return 2
}

// xdxrItems 取这只证券的除权除息记录（内存缓存 6 小时；取不到时返回 false，调用方用未除权的昨收）。
func (d *minuteDayDeps) xdxrItems(k quote.Key) ([]proto.XDXRItem, bool) {
	key := k.String()
	d.mu.Lock()
	e, ok := d.xdxr[key]
	d.mu.Unlock()
	if ok && time.Since(e.at) < minuteDayXDXRTTL {
		return e.items, true
	}
	items, err := d.src.XDXR(k.Market(), k.Symbol())
	if err != nil {
		return nil, false
	}
	d.mu.Lock()
	if len(d.xdxr) > 500 {
		d.xdxr = map[string]xdxrEntry{}
	}
	d.xdxr[key] = xdxrEntry{at: time.Now(), items: items}
	d.mu.Unlock()
	return items, true
}

// exRightsRef 按交易所除权公式把上一交易日收盘价换成除权参考价：
// 参考价 =（前收 × 10 − 每 10 股派现 + 配股价 × 每 10 股配股）÷（10 + 每 10 股送转 + 每 10 股配股）。
// 通达信除权除息信息按每 10 股给出（600519 2025-12-19 派 239.57 元 / 10 股，前收 1431.00 → 参考价 1407.04）。
// 只认这一天的“除权除息”（类别 1）记录；没有时返回 false。
func exRightsRef(pre float64, items []proto.XDXRItem, day time.Time, digits int) (float64, bool) {
	date := day.Format("2006-01-02")
	for _, it := range items {
		if it.Category != 1 || it.Date.Format("2006-01-02") != date {
			continue
		}
		f := func(p *float32) float64 {
			if p == nil {
				return 0
			}
			return float64(*p)
		}
		cash, songzhuan, peigu, peigujia := f(it.Fenhong), f(it.Songzhuangu), f(it.Peigu), f(it.Peigujia)
		den := 10 + songzhuan + peigu
		if den <= 0 || (cash == 0 && songzhuan == 0 && peigu == 0) {
			return 0, false
		}
		ref := (pre*10 - cash + peigujia*peigu) / den
		if !(ref > 0) {
			return 0, false
		}
		scale := math.Pow(10, float64(digits))
		return math.Round(ref*scale) / scale, true
	}
	return 0, false
}

// weekdaysBetween 数 (from, to] 之间的工作日（周一到周五）个数；to 不晚于 from 时为 0。
func weekdaysBetween(from, to time.Time) int {
	a := time.Date(from.Year(), from.Month(), from.Day(), 0, 0, 0, 0, time.UTC)
	b := time.Date(to.Year(), to.Month(), to.Day(), 0, 0, 0, 0, time.UTC)
	days := int(b.Sub(a).Hours() / 24)
	if days <= 0 {
		return 0
	}
	n := days / 7 * 5
	wd := int(a.Weekday())
	for i := 1; i <= days%7; i++ {
		if w := (wd + i) % 7; w != 0 && w != 6 {
			n++
		}
	}
	return n
}

// tradingGap 把工作日个数估成交易日个数（A 股每年约 250 个交易日 / 261 个工作日）。
func tradingGap(weekdays int) int { return int(math.Round(float64(weekdays) * 0.955)) }

// locateDaily 在通达信日线里找到 day 那一根及其前一根。通达信日线只能按“从最新往前数的偏移”取，
// 这里按工作日估算偏移、取一页 200 根，没落在页里就按差了多少再估一次，最多 4 次。
// 没有这一天的日线（停牌、非交易日）或请求失败时 found 为 false。
func locateDaily(fetch func(start, count int) ([]minuteDayBar, error), day, today time.Time) (bar, prev minuteDayBar, found bool, err error) {
	date := day.Format("2006-01-02")
	count := minuteDayDailyPage
	start := max(0, tradingGap(weekdaysBetween(day, today))-count/2)
	for try := 0; try < 4; try++ {
		if start > math.MaxUint16-count {
			return bar, prev, false, nil
		}
		bars, err := fetch(start, count)
		if err != nil {
			return bar, prev, false, err
		}
		if len(bars) == 0 {
			if start == 0 {
				return bar, prev, false, nil
			}
			start /= 2 // 偏移超出了这只证券的全部历史（估多了），往新的方向收
			continue
		}
		first, last := bars[0].Date, bars[len(bars)-1].Date
		switch {
		case date < first:
			if len(bars) < count {
				return bar, prev, false, nil // 已经到这只证券最早的一根，还在它之前：上市前
			}
			g := tradingGap(weekdaysBetween(day, mustDate(first)))
			start = start + len(bars) - 1 + g - count/2
			continue
		case date > last:
			if start == 0 {
				return bar, prev, false, nil
			}
			g := tradingGap(weekdaysBetween(mustDate(last), day))
			start = max(0, start-g-count/2)
			continue
		}
		for i, b := range bars {
			if b.Date != date {
				continue
			}
			if i > 0 {
				return b, bars[i-1], true, nil
			}
			older, err := fetch(start+len(bars), 1)
			if err != nil || len(older) == 0 {
				return b, prev, err == nil, err
			}
			return b, older[len(older)-1], true, nil
		}
		return bar, prev, false, nil // 这一天落在页内但没有日线：停牌或非交易日
	}
	return bar, prev, false, nil
}

func mustDate(s string) time.Time {
	t, _ := time.Parse("2006-01-02", s)
	return t
}

// ---------------- 通达信实现 ----------------

// tdxMinuteDaySource 用分钟行情连接池实现 minuteDaySource（每次借一条连接，失败即断开换新）。
type tdxMinuteDaySource struct{ pool *tdxIntradayPool }

func (t tdxMinuteDaySource) HistoryMinute(date uint32, market uint8, code string) ([]proto.HistoryMinuteTimeData, error) {
	started := time.Now()
	c, err := t.pool.borrow()
	if err != nil {
		t.pool.recordHealth(started, err)
		return nil, err
	}
	reply, err := c.GetHistoryMinuteTimeData(date, market, code)
	t.pool.release(c, err)
	if isTDXNoData(err) {
		t.pool.recordHealth(started, nil)
		return nil, err
	}
	t.pool.recordHealth(started, err)
	if err != nil {
		return nil, err
	}
	return reply.List, nil
}

func (t tdxMinuteDaySource) DailyBars(index bool, market uint8, code string, start, count uint16) ([]minuteDayBar, error) {
	started := time.Now()
	c, err := t.pool.borrow()
	if err != nil {
		t.pool.recordHealth(started, err)
		return nil, err
	}
	var out []minuteDayBar
	if index {
		var reply *proto.GetIndexBarsReply
		reply, err = c.GetIndexBars(types.KLINE_TYPE_DAILY, market, code, start, count)
		if err == nil {
			for _, b := range reply.List {
				out = append(out, minuteDayBar{Date: b.DateTime.Format("2006-01-02"), Open: b.Open, High: b.High, Low: b.Low, Close: b.Close, Vol: b.Vol, Amount: b.Amount})
			}
		}
	} else {
		var reply *proto.GetSecurityBarsReply
		reply, err = c.GetKLine(types.KLINE_TYPE_DAILY, market, code, start, count, 1, types.AdjustNone)
		if err == nil {
			for _, b := range reply.List {
				out = append(out, minuteDayBar{Date: b.DateTime.Format("2006-01-02"), Open: b.Open, High: b.High, Low: b.Low, Close: b.Close, Vol: b.Vol, Amount: b.Amount})
			}
		}
	}
	t.pool.release(c, err)
	t.pool.recordHealth(started, err)
	return out, err
}

func (t tdxMinuteDaySource) XDXR(market uint8, code string) ([]proto.XDXRItem, error) {
	started := time.Now()
	c, err := t.pool.borrow()
	if err != nil {
		t.pool.recordHealth(started, err)
		return nil, err
	}
	reply, err := c.GetXDXRInfo(market, code)
	t.pool.release(c, err)
	t.pool.recordHealth(started, err)
	if err != nil {
		return nil, err
	}
	return reply.List, nil
}

// ---------------- 加密 ----------------

// cryptoMinuteDay：GET /api/crypto/minute-day?symbol=BTCUSDT&date=YYYY-MM-DD&venue=auto|binance|okx
// 某一天（UTC 日，与加密日 K 同口径）的 1 分钟走势。
func (s *Server) cryptoMinuteDay(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	sym := q.Get("symbol")
	if s.opt.Crypto == nil {
		writeErr(w, http.StatusBadRequest, "未配置加密行情")
		return
	}
	if !s.cryptoSymbol(w, sym) {
		return
	}
	venue := q.Get("venue")
	if venue == "" {
		venue = "auto"
	}
	if venue != "auto" && venue != "okx" && venue != "binance" {
		writeErr(w, http.StatusBadRequest, "venue 须为 auto、okx 或 binance")
		return
	}
	day, ok := parseMinuteDayDate(q.Get("date"), time.UTC)
	if !ok {
		writeErr(w, http.StatusBadRequest, "日期无效（格式 YYYY-MM-DD）")
		return
	}
	date := day.Format("2006-01-02")
	now := s.now().UTC()
	today := now.Format("2006-01-02")
	if date > today {
		writeErr(w, http.StatusBadRequest, "还没到这一天")
		return
	}
	live := date == today
	cacheCode := venue + ":" + sym
	if !live {
		if body, err := s.store.MinuteDayCached(r.Context(), "crypto", cacheCode, date, s.now()); err == nil && body != nil {
			var md MinuteDay
			if json.Unmarshal(body, &md) == nil {
				md.Cached = true
				writeJSON(w, http.StatusOK, md)
				return
			}
		}
	}
	v, err, _ := s.mday.sf.Do("crypto|"+cacheCode+"|"+date, func() (any, error) {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 25*time.Second)
		defer cancel()
		from := day.UnixMilli() - time.Minute.Milliseconds()
		to := day.Add(24 * time.Hour).UnixMilli()
		if live {
			to = min(to, now.UnixMilli())
		}
		ks, src, err := s.opt.Crypto.DayKlines(ctx, venue, sym, "1m", from, to)
		if err != nil {
			return nil, err
		}
		md := buildCryptoMinuteDay(sym, day, ks)
		md.Source, md.Live = src, live
		if !live && len(md.Points) >= 1430 {
			if body, err := json.Marshal(md); err == nil {
				_ = s.store.SaveMinuteDay(context.WithoutCancel(ctx), "crypto", cacheCode, date, body, s.now())
			}
		}
		return md, nil
	})
	if err != nil {
		writeErr(w, http.StatusBadGateway, "加密 1 分钟线暂时取不到（交易所接口没有响应），稍后再试")
		return
	}
	writeJSON(w, http.StatusOK, v)
}

// buildCryptoMinuteDay 把 [当天 00:00 前一分钟, 次日 00:00) 的 1 分钟线整理成分时：
// 第 i 个点是 UTC 当天第 i 分钟（开盘时刻），昨收取前一天 23:59 那根的收盘价（没有时用当天第一根的开盘价），
// 均价为当天累计成交额 ÷ 累计成交量（VWAP；成交额缺失时按分钟收盘价估算）。
func buildCryptoMinuteDay(sym string, day time.Time, ks []ds.Kline) MinuteDay {
	md := MinuteDay{Market: "crypto", Code: sym, Date: day.Format("2006-01-02"), Session: "utc24", HasAvg: true, VolKind: "base", Points: []quote.MinutePoint{}}
	start := day.UnixMilli()
	end := day.Add(24 * time.Hour).UnixMilli()
	var cumV, cumQ float64
	for _, k := range ks {
		if k.T == start-time.Minute.Milliseconds() {
			md.PreClose = k.Close
			continue
		}
		if k.T < start || k.T >= end || k.Close <= 0 {
			continue
		}
		i := int((k.T - start) / time.Minute.Milliseconds())
		if len(md.Points) == 0 {
			md.Open, md.High, md.Low = k.Open, k.High, k.Low
		}
		md.High, md.Low = math.Max(md.High, k.High), math.Min(md.Low, k.Low)
		md.Close = k.Close
		q := k.Quote
		if q <= 0 {
			q = k.Close * k.Volume
		}
		cumV += k.Volume
		cumQ += q
		avg := k.Close
		if cumV > 0 {
			avg = cumQ / cumV
		}
		t := time.UnixMilli(k.T)
		md.Points = append(md.Points, quote.MinutePoint{I: i, T: t.Unix(), Label: t.In(ds.Shanghai).Format("15:04"), Price: k.Close, Avg: avg, Vol: k.Volume})
	}
	if len(md.Points) == 0 {
		md.Reason = "这一天没有 1 分钟数据：交易对当时还没上线，或交易所暂时取不到"
		md.PreClose = 0
		return md
	}
	if md.PreClose <= 0 {
		md.PreClose = md.Open
	}
	md.Available = true
	md.Volume, md.Amount = cumV, cumQ
	md.fillChange()
	return md
}
