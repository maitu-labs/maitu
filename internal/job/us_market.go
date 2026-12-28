package job

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"slices"

	"strings"
	"sync"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
)

// 宿主美股接入（方案 U2）：美股数据由外部插件（协议 v2 market_source，声明 markets 含 US）提供，宿主只负责
//   - 同步：交易日历（market_calendar）、证券清单（intl_security）、自选与“隔夜美股”标的的日线（intl_bar、intl_action）；
//   - 报价：批量 quotes.snapshot（按插件 maxBatch 分批、短缓存），供推流、看盘页与首页小卡共用；
//   - 隔离：美股只写 intl_* 与 market_calendar，从不碰 A 股的 stock_bar / stock_list / 因子快照。
// 日线日期一律是美东当地日期（market.USMeta.LocalDate / LatestFinalDate），不换算成北京日期。

// USMarketID 是美股的市场 ID（插件 markets 与 intl_* 表的 market 列）。
const USMarketID = "US"

// 隔夜美股小卡与同步默认覆盖的标的（U1 的写法：指数不带 ^，type=index）。
var (
	USOvernightIndices = []string{"SPX", "NDX", "DJI", "IXIC", "SOX"}
	USOvernightChina   = []string{"BABA", "PDD", "JD", "BIDU", "NIO", "BILI"}
	USOvernightETFs    = []string{"QQQ", "SPY", "SOXX", "KWEB"}
)

// USOvernightSymbols 返回小卡默认标的（指数、中概股、ETF，去重保序）。
func USOvernightSymbols() []string {
	return slices.Concat(USOvernightIndices, USOvernightChina, USOvernightETFs)
}

const (
	settingUSCalendarDone = "us.sync.calendar.done" // 已同步日历的美东日期
	settingUSListDone     = "us.sync.list.done"     // 已同步清单的美东日期
	settingUSBarsDone     = "us.sync.bars.done"     // 已同步日线的美东定稿日期
	usBarsHistoryDays     = 1100                    // 首次同步回看约 3 年（自然日）
	usBarsOverlapDays     = 7                       // 增量同步向前重叠几天，覆盖插件对最近几根的修正
	usCalendarBackDays    = 30
	usCalendarAheadDays   = 400 // 加上回看不超过协议上限 1200 天
	usQuoteCacheRegular   = 3 * time.Second
	usQuoteCacheClosed    = 60 * time.Second
	usEnsureRetry         = 10 * time.Minute
	usEnsureFailRetry     = time.Minute      // 按需补日线失败后多久可以再试
	usSyncRetry           = 10 * time.Minute // 同步失败后的退避
	usBarsMaxRounds       = 3                // 同一定稿日日线同步最多失败几轮，之后照常写完成
	usPrevCloseTolerance  = 1e-4             // 指数昨收与本地收盘相差超过万分之一才算对不上（小数位数不同不算）
)

// USQuote 是宿主对外（推流、接口）的一条美股报价：插件报价加上涨跌、名称由调用方补。
type USQuote struct {
	Symbol    string  `json:"symbol"`
	Price     float64 `json:"price"`
	PrevClose float64 `json:"prevClose,omitempty"`
	Change    float64 `json:"change"`
	Pct       float64 `json:"pct"`
	Open      float64 `json:"open,omitempty"`
	High      float64 `json:"high,omitempty"`
	Low       float64 `json:"low,omitempty"`
	Volume    float64 `json:"volume,omitempty"`
	TS        int64   `json:"ts"`   // 成交时间 Unix 毫秒
	Date      string  `json:"date"` // 成交时间对应的美东日期
	Delayed   bool    `json:"delayed"`
	DelaySec  int     `json:"delaySec,omitempty"`
	Session   string  `json:"session,omitempty"` // regular | closed（U1：盘前盘后与休市都是最近一次常规时段的价格，标 closed）
	Source    string  `json:"source,omitempty"`
}

func usQuoteFrom(q ds.Quote) USQuote {
	out := USQuote{Symbol: q.Symbol, Price: q.Price, PrevClose: q.PrevClose, Open: q.Open, High: q.High, Low: q.Low, Volume: q.Volume,
		TS: q.TS, Delayed: q.Delayed, DelaySec: q.DelaySec, Session: q.Session, Source: q.Source}
	if q.TS > 0 {
		out.Date = market.USMeta.LocalDate(time.UnixMilli(q.TS))
	}
	return out.withPrevClose(q.PrevClose)
}

// withPrevClose 换上昨收并重算涨跌额、涨跌幅（昨收缺失时都为 0）。
func (q USQuote) withPrevClose(prev float64) USQuote {
	q.PrevClose, q.Change, q.Pct = prev, 0, 0
	if prev > 0 {
		q.Change = q.Price - prev
		q.Pct = q.Change / prev * 100
	}
	return q
}

type usCachedQuote struct {
	q  USQuote
	at time.Time
}

// USMarketStatus 是美股插件的接入状态（页面据此决定显示还是隐藏美股入口）。
type USMarketStatus struct {
	// Installed：有启用的美股插件在提供数据（前端据此显示或隐藏全部美股入口）。停用的插件不算。
	Installed bool `json:"installed"`
	// PluginState 区分“没装”和“装了但停用”：ready（同 Installed）/ disabled（装了提供 US 的插件但已停用）/ missing（没装）。
	PluginState string   `json:"pluginState"`
	Source      string   `json:"source,omitempty"`      // 插件名
	DataLicense string   `json:"dataLicense,omitempty"` // 插件 market.meta 的数据授权说明
	MetaDiffs   []string `json:"metaDiffs,omitempty"`   // 插件规则与宿主不一致之处（只提示，宿主规则为准）
	LastSync    string   `json:"lastSync,omitempty"`    // 最近一次日线同步完成的美东定稿日期
	SyncError   string   `json:"syncError,omitempty"`
}

// USMarket 是宿主侧的美股数据服务。
type USMarket struct {
	st   *store.Store
	env  ds.Env
	now  func() time.Time
	logf func(string, ...any)
	// every 是同步循环的检查间隔（零值 1 分钟，装上插件后很快做第一次同步）；pace 是逐只拉日线之间的间隔（零值 15 秒）。
	every, pace time.Duration
	// source 可在测试中替换；默认取已挂载、启用、声明提供 US 的 market_source。
	source func() (ds.MarketSource, string, bool)
	// state 可在测试中替换；默认按 ds.MarketSourceState 区分“停用”和“没装”（只在 source 取不到时调用）。
	state func() (name, state string)
	// v8-G3：财报日与一致预期的同步器（us_events.go），第一次调用 Earnings() 时创建
	earnings *USEarnings

	mu          sync.Mutex
	quotes      map[string]usCachedQuote
	ensured     map[string]ensureState   // 按需补日线的最近一次尝试（时间与结果）
	inflight    map[string]chan struct{} // 正在补日线的代码：同时来的请求等它补完，不读到补之前的旧数据
	license     string
	metaDiffs   []string
	metaSource  string
	syncErr     string
	syncRunning bool
	metaLoading bool
	barFinal    string // 日线同步失败轮数所属的定稿日
	barFails    int
	retryAt     time.Time // 上一轮有失败时，到这个时间之前不再试（每分钟检查，但失败后退避 10 分钟）
	// v8-G2：报价头估值的缓存与每日估值快照的重试状态（us_valuation.go）
	val usValState
}

// NewUSMarket 创建美股数据服务。env 用于构造插件适配器（外部插件不使用其中的 HTTP 客户端）。
func NewUSMarket(st *store.Store, env ds.Env) *USMarket {
	u := &USMarket{st: st, env: env, now: time.Now, logf: log.Printf, quotes: map[string]usCachedQuote{}, ensured: map[string]ensureState{},
		inflight: map[string]chan struct{}{}}
	u.source = func() (ds.MarketSource, string, bool) { return ds.MarketSourceFor(USMarketID, u.env) }
	u.state = func() (string, string) { return ds.MarketSourceState(USMarketID, u.env) }
	return u
}

// Source 返回提供美股数据的插件；没装时 ok 为 false。
func (u *USMarket) Source() (ds.MarketSource, string, bool) {
	if u == nil {
		return nil, "", false
	}
	return u.source()
}

// Status 返回接入状态（不调用插件）。
// 插件的数据授权说明与规则核对结果在内存里：重启后（或换了插件）第一次查状态时在后台读一次 market.meta，不拖慢这次请求。
func (u *USMarket) Status(ctx context.Context) USMarketStatus {
	src, name, ok := u.Source()
	if !ok {
		st := USMarketStatus{PluginState: ds.MarketSourceMissing}
		if u != nil && u.state != nil {
			if n, state := u.state(); state == ds.MarketSourceDisabled {
				st.PluginState, st.Source = state, n
			}
		}
		return st
	}
	st := USMarketStatus{Installed: true, PluginState: ds.MarketSourceReady, Source: name}
	u.mu.Lock()
	if u.metaSource == name {
		st.DataLicense, st.MetaDiffs = u.license, slices.Clone(u.metaDiffs)
	} else if !u.metaLoading {
		u.metaLoading = true
		go u.loadMeta(src, name)
	}
	st.SyncError = u.syncErr
	u.mu.Unlock()
	if u.st != nil {
		st.LastSync, _ = u.st.Setting(ctx, settingUSBarsDone)
	}
	return st
}

// Day 返回美东当地日期 date 的开市情况：market_calendar 有记录（插件同步、手动补录）以表为准，否则按 NYSE 规则。
func (u *USMarket) Day(ctx context.Context, date string) market.Day {
	if u != nil && u.st != nil {
		if row, ok, err := u.st.MarketCalendarDay(ctx, USMarketID, date); err == nil && ok {
			return row.MarketDay
		}
	}
	day, err := market.NYSEDay(date)
	if err != nil {
		return market.Day{Date: date}
	}
	return day
}

// usSpecialDaysAhead 是找下一个休市日或提前收盘日最多往后看几天（一年里最长的间隔约 80 天：劳动节到感恩节）。
const usSpecialDaysAhead = 120

// NextSpecialDay 返回美东日期 after 之后第一个休市日或提前收盘日（普通周末不算）。
func (u *USMarket) NextSpecialDay(ctx context.Context, after string) (market.Day, bool) {
	return u.nextDay(ctx, after, func(d market.Day) bool { return !d.Open || d.EarlyClose != "" })
}

// NextOpenDay 返回美东日期 after 之后第一个开市日。
func (u *USMarket) NextOpenDay(ctx context.Context, after string) (market.Day, bool) {
	return u.nextDay(ctx, after, func(d market.Day) bool { return d.Open })
}

// nextDay 返回 after 之后第一个符合 match 的工作日，日历口径与 Day 相同：表里有的以表为准，其余按 NYSE 规则。
func (u *USMarket) nextDay(ctx context.Context, after string, match func(market.Day) bool) (market.Day, bool) {
	d, err := time.Parse(time.DateOnly, after)
	if err != nil {
		return market.Day{}, false
	}
	from, to := d.AddDate(0, 0, 1).Format(time.DateOnly), d.AddDate(0, 0, usSpecialDaysAhead).Format(time.DateOnly)
	days, err := market.NYSECalendar(from, to)
	if err != nil {
		return market.Day{}, false
	}
	known := map[string]market.Day{}
	if u != nil && u.st != nil {
		rows, _ := u.st.MarketCalendarDays(ctx, USMarketID, from, to) // 读不到就只按规则
		for _, r := range rows {
			known[r.Date] = r.MarketDay
		}
	}
	for _, day := range days {
		if k, ok := known[day.Date]; ok {
			day = k
		}
		if t, err := time.Parse(time.DateOnly, day.Date); err != nil || t.Weekday() == time.Saturday || t.Weekday() == time.Sunday {
			continue
		}
		if match(day) {
			return day, true
		}
	}
	return market.Day{}, false
}

// InRegularSession 判断 t 是否在美股常规交易时段内（按当天日历，含提前收盘的实际钟点）。
func (u *USMarket) InRegularSession(ctx context.Context, t time.Time) bool {
	m := &market.USMeta
	return m.InRegularSession(t, u.Day(ctx, m.LocalDate(t)))
}

// ---- 报价 ----

// Quotes 批量取报价：按插件 maxBatch 分批；短缓存（常规时段 3 秒、其余 60 秒），推流、看盘页与首页共用一份。
// 插件没返回的代码不出现在结果里；pollHint 是插件建议的轮询间隔（秒，取各批最大值，0 表示没给）。
func (u *USMarket) Quotes(ctx context.Context, symbols []string) (map[string]USQuote, int, error) {
	src, _, ok := u.Source()
	if !ok {
		return nil, 0, ErrUSNotInstalled
	}
	now := u.now()
	ttl := usQuoteCacheClosed
	if u.InRegularSession(ctx, now) {
		ttl = usQuoteCacheRegular
	}
	out := make(map[string]USQuote, len(symbols))
	var missing []string
	u.mu.Lock()
	for _, sym := range symbols {
		if c, hit := u.quotes[sym]; hit && now.Sub(c.at) < ttl {
			out[sym] = c.q
		} else if !slices.Contains(missing, sym) {
			missing = append(missing, sym)
		}
	}
	u.mu.Unlock()
	hint := 0
	batch := ds.MarketBatch(src)
	var firstErr error
	fixed := make([]USQuote, 0, len(missing))
	for start := 0; start < len(missing); start += batch {
		chunk := missing[start:min(start+batch, len(missing))]
		cctx, cancel := context.WithTimeout(ctx, 12*time.Second)
		snap, err := src.Quotes(cctx, USMarketID, chunk)
		cancel()
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		hint = max(hint, snap.PollHintSec)
		for _, q := range snap.Items {
			fixed = append(fixed, usQuoteFrom(q))
		}
	}
	if len(fixed) > 0 {
		u.fixPrevCloses(ctx, fixed)
		u.mu.Lock()
		for _, q := range fixed {
			// 后续批次还在取时，单只看盘可能已经写入更新的成交。相同时刻仍接受修正。
			if cached, ok := u.quotes[q.Symbol]; ok && keepUSQuote(cached.q, q) {
				out[q.Symbol] = cached.q
				continue
			}
			out[q.Symbol] = q
			u.quotes[q.Symbol] = usCachedQuote{q: q, at: now}
		}
		if len(u.quotes) > 2000 { // 只是防御：清掉过期项
			for k, c := range u.quotes {
				if now.Sub(c.at) > usQuoteCacheClosed {
					delete(u.quotes, k)
				}
			}
		}
		u.mu.Unlock()
	}
	if len(out) == 0 && firstErr != nil {
		return nil, hint, firstErr
	}
	return out, hint, nil
}

// 同一交易日收盘状态优先于盘中时间戳；盘前带当天时间的 closed 快照不算收盘定稿。
func keepUSQuote(prev, next USQuote) bool {
	if prev.Date != "" && prev.Date == next.Date && prev.Session != next.Session {
		closed := func(q USQuote) bool {
			t := time.UnixMilli(q.TS).In(market.USMeta.Location())
			return q.Session == "closed" && t.Hour()*60+t.Minute() >= 9*60+30
		}
		if closed(prev) || closed(next) {
			return prev.Session == "closed"
		}
	}
	return prev.TS > next.TS
}

// 单只与批量可能来自不同源。在写入公共报价缓存前按美东报价日统一昨收，
// 让看盘、推流、列表、告警使用相同的涨跌幅。不同代码的最后一笔成交可能不在同一天。
func (u *USMarket) fixPrevCloses(ctx context.Context, quotes []USQuote) {
	if u.st == nil {
		return
	}
	byDate := make(map[string][]string)
	for _, q := range quotes {
		if q.PrevClose > 0 {
			byDate[q.Date] = append(byDate[q.Date], q.Symbol)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	final := market.USMeta.LatestFinalDate(u.now())
	for date, symbols := range byDate {
		d, err := time.Parse(time.DateOnly, date)
		if err != nil || !u.Day(ctx, date).Open {
			continue
		}
		prev := u.lastOpenDay(ctx, d.AddDate(0, 0, -1).Format(time.DateOnly))
		if prev > final {
			continue
		}
		closes, err := u.st.IntlPreviousCloses(ctx, USMarketID, prev, date, symbols)
		if err != nil {
			continue
		}
		for i, q := range quotes {
			bar := closes[q.Symbol]
			if q.Date != date || !(q.PrevClose > 0) || !(bar.Close > 0) {
				continue
			}
			if slices.Contains(USOvernightIndices, q.Symbol) {
				// 核心指数仍只纠正超过万分之一的偏差（如源给了再前一日的收盘）。
				if math.Abs(q.PrevClose/bar.Close-1) <= usPrevCloseTolerance {
					continue
				}
			} else if bar.HasAction || q.PrevClose < bar.Close-bar.Close*0.001 || q.PrevClose > bar.Close+bar.Close*0.001 {
				// 个股和 ETF 只抹平微小差异，避免覆盖尚未登记的拆股、除息调整。
				continue
			}
			quotes[i] = q.withPrevClose(bar.Close)
		}
	}
}

// ErrUSNotInstalled 表示没有安装提供美股数据的插件。
var ErrUSNotInstalled = errors.New("还没有安装美股插件")

// ---- 同步 ----

// Run 每分钟检查一次（只读几个设置项，到点才真正同步）：日历与清单每个美东日期同步一次；日线在美东收盘定稿（17:00，收盘后 1 小时，当天成交量已补齐）后同步一次（北京时间早上）。
// 没装插件时什么都不做；同步排在美股常规时段之外（插件进程同一时间只处理一个请求，别堵住盘中报价），
// 但从没同步过的（刚装上插件）立即做一次。
func (u *USMarket) Run(ctx context.Context) {
	every := u.every
	if every <= 0 {
		every = time.Minute
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		u.RunOnce(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// RunOnce 做一轮该做的同步，返回本轮做了哪些（测试与日志用）。
func (u *USMarket) RunOnce(ctx context.Context) []string {
	src, name, ok := u.Source()
	if !ok || u.st == nil {
		return nil
	}
	u.mu.Lock()
	if u.syncRunning || u.now().Before(u.retryAt) {
		u.mu.Unlock()
		return nil
	}
	u.syncRunning = true
	u.mu.Unlock()
	defer func() { u.mu.Lock(); u.syncRunning = false; u.mu.Unlock() }()

	m := &market.USMeta
	now := u.now()
	today := m.LocalDate(now)
	final := m.LatestFinalDate(now)
	inSession := u.InRegularSession(ctx, now)
	var did []string
	var errs []string
	due := func(key, want string) bool {
		done, _ := u.st.Setting(ctx, key)
		return done != want && (done == "" || !inSession)
	}
	if due(settingUSCalendarDone, today) {
		if err := u.SyncCalendar(ctx, src, name); err != nil {
			errs = append(errs, "日历："+err.Error())
		} else {
			_ = u.st.SetSetting(ctx, settingUSCalendarDone, today)
			did = append(did, "calendar")
		}
	}
	if due(settingUSListDone, today) {
		if n, err := u.SyncSecurities(ctx, src); err != nil {
			errs = append(errs, "清单："+err.Error())
		} else {
			_ = u.st.SetSetting(ctx, settingUSListDone, today)
			did = append(did, fmt.Sprintf("list:%d", n))
		}
	}
	if due(settingUSBarsDone, final) {
		syms, err := u.SyncSymbols(ctx)
		var failed []string
		if err == nil {
			failed, err = u.SyncBars(ctx, src, name, syms, final)
		}
		switch {
		case err != nil:
			errs = append(errs, "日线："+err.Error())
		case len(failed) > 0 && u.barRetry(final) < usBarsMaxRounds:
			// 有没取到的（插件限流、超时、上游不可用）先不写完成标记：退避后再跑，已经是最新的会跳过，只补没取到的
			errs = append(errs, fmt.Sprintf("日线：%d 只没取到（%s），稍后重试", len(failed), strings.Join(failed[:min(5, len(failed))], "、")))
		case len(failed) > 0:
			// 重试几轮仍取不到（例如插件不认的代码）：照常写完成，没取到的留在同步状态里，下一个定稿日再试
			errs = append(errs, fmt.Sprintf("日线：%d 只重试 %d 轮仍没取到（%s），下一个交易日再试", len(failed), usBarsMaxRounds, strings.Join(failed[:min(5, len(failed))], "、")))
			_ = u.st.SetSetting(ctx, settingUSBarsDone, final)
			did = append(did, "bars")
		default:
			_ = u.st.SetSetting(ctx, settingUSBarsDone, final)
			did = append(did, "bars")
		}
	}
	// v8-G2：日线写完成之后做每日估值快照（失败不进同步错误、不影响日线完成标记，见 us_valuation.go）
	u.syncValuations(ctx, src, name, final, inSession)
	u.mu.Lock()
	u.syncErr = strings.Join(errs, "；")
	u.retryAt = time.Time{}
	if len(errs) > 0 {
		u.retryAt = now.Add(usSyncRetry)
	}
	u.mu.Unlock()
	if len(errs) > 0 {
		u.logf("美股同步（插件 %s）：%s", name, strings.Join(errs, "；"))
	}
	return did
}

// SyncCalendar 写美股日历：先按 NYSE 规则写 [今天−30, 今天+400]，再用插件的 market.calendar 覆盖（插件没有日历能力时只用规则）；
// 手动补录的行两者都不覆盖。顺带核对插件的 market.meta，记下数据授权说明与口径差异。
func (u *USMarket) SyncCalendar(ctx context.Context, src ds.MarketSource, name string) error {
	m := &market.USMeta
	now := u.now().In(m.Location())
	from := now.AddDate(0, 0, -usCalendarBackDays).Format(time.DateOnly)
	to := now.AddDate(0, 0, usCalendarAheadDays).Format(time.DateOnly)
	rules, err := market.NYSECalendar(from, to)
	if err != nil {
		return err
	}
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	u.applyMeta(cctx, src, name)
	// 先取插件日历再写：插件这次取不到时什么都不写，免得规则把上次插件给的临时休市、特殊收盘盖掉
	days, err := src.Calendar(cctx, USMarketID, from, to)
	pluginCal := err == nil
	if err != nil && !errors.Is(err, ds.ErrNotSupported) {
		return err
	}
	if err := u.st.UpsertMarketCalendar(ctx, USMarketID, rules, store.MarketCalendarRules, u.now()); err != nil {
		return err
	}
	if !pluginCal {
		return nil
	}
	return u.st.UpsertMarketCalendar(ctx, USMarketID, days, "plugin:"+name, u.now())
}

// barRetry 记一轮日线同步失败，返回同一定稿日已失败的轮数（含这一轮）。
func (u *USMarket) barRetry(final string) int {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.barFinal != final {
		u.barFinal, u.barFails = final, 0
	}
	u.barFails++
	return u.barFails
}

// applyMeta 读插件的 market.meta：记下数据授权说明，并与宿主规则逐项核对（以宿主为准，只记差异）。
func (u *USMarket) applyMeta(ctx context.Context, src ds.MarketSource, name string) {
	meta, err := src.Meta(ctx, USMarketID)
	if err != nil {
		if !errors.Is(err, ds.ErrNotSupported) {
			u.logf("美股插件 %s 的 market.meta 读取失败：%v", name, err)
		}
		u.mu.Lock()
		u.metaSource = name // 不支持或失败：本次进程内不再反复读，等下一次日历同步
		u.mu.Unlock()
		return
	}
	diffs := market.CheckPluginMeta(&market.USMeta, meta)
	u.mu.Lock()
	u.license, u.metaDiffs, u.metaSource = meta.DataLicense, diffs, name
	u.mu.Unlock()
	if len(diffs) > 0 {
		u.logf("美股插件 %s 的市场规则与宿主不一致（以宿主为准）：%s", name, strings.Join(diffs, "；"))
	}
}

func (u *USMarket) loadMeta(src ds.MarketSource, name string) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	u.applyMeta(ctx, src, name)
	u.mu.Lock()
	u.metaLoading = false
	u.mu.Unlock()
}

// SyncSecurities 翻完插件的 securities.list 写入 intl_security；代码不合法（不是统一写法）的行跳过。
func (u *USMarket) SyncSecurities(ctx context.Context, src ds.MarketSource) (int, error) {
	cctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	items, err := ds.ListAllSecurities(cctx, src, USMarketID)
	if errors.Is(err, ds.ErrNotSupported) {
		return 0, nil
	}
	if err != nil && len(items) == 0 {
		return 0, err
	}
	rows := make([]store.IntlSecurity, 0, len(items))
	for _, it := range items {
		sym := strings.ToUpper(strings.TrimSpace(it.Symbol))
		if !store.IsIntlSymbol(sym) {
			continue
		}
		rows = append(rows, store.IntlSecurity{Market: USMarketID, Symbol: sym, Exchange: it.Exchange, NameCN: it.NameCn, NameEN: it.NameEn,
			Type: it.Type, Currency: it.Currency, Lot: it.Lot, Delisted: it.Delisted})
	}
	return u.st.UpsertIntlSecurities(ctx, rows, u.now())
}

// SyncSymbols 返回日线同步覆盖的标的：美股自选 + 隔夜小卡的指数、中概股、ETF（去重，自选在前）。
func (u *USMarket) SyncSymbols(ctx context.Context) ([]string, error) {
	watched, err := u.st.IntlWatched(ctx, store.SecUS)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(watched)+16)
	for _, w := range watched {
		out = append(out, w.Code)
	}
	for _, s := range USOvernightSymbols() {
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out, nil
}

// SyncBars 逐只增量拉日线（不复权，日期为美东当地日期）与拆股分红，写入 intl_bar / intl_action；返回没取到的代码。
// 本地已经到最近一个开市日的跳过（不发请求）；真正去取的两只之间隔 15 秒（每只两次调用：日线与公司行动），
// 让插件对上游保持每分钟个位数请求。
func (u *USMarket) SyncBars(ctx context.Context, src ds.MarketSource, name string, symbols []string, final string) ([]string, error) {
	var failed []string
	pace := u.pace
	if pace <= 0 {
		pace = 15 * time.Second
	}
	want := u.lastOpenDay(ctx, final)
	fetched := 0
	for _, sym := range symbols {
		if ctx.Err() != nil {
			return failed, ctx.Err()
		}
		if last, err := u.st.IntlLastBarDate(ctx, USMarketID, sym); err == nil && last != "" && last >= want {
			continue
		}
		if fetched > 0 {
			select {
			case <-ctx.Done():
				return failed, ctx.Err()
			case <-time.After(pace):
			}
		}
		fetched++
		if err := u.fetchBars(ctx, src, name, sym, final); err != nil {
			if errors.Is(err, ds.ErrNotSupported) {
				return failed, fmt.Errorf("插件 %s 不提供美股日线", name)
			}
			failed = append(failed, sym)
		}
	}
	return failed, nil
}

func (u *USMarket) fetchBars(ctx context.Context, src ds.MarketSource, name, sym, final string) error {
	last, err := u.st.IntlLastBarDate(ctx, USMarketID, sym)
	if err != nil {
		return err
	}
	finalDay, err := time.Parse(time.DateOnly, final)
	if err != nil {
		return err
	}
	from := finalDay.AddDate(0, 0, -usBarsHistoryDays).Format(time.DateOnly)
	if last != "" {
		if t, err := time.Parse(time.DateOnly, last); err == nil {
			from = t.AddDate(0, 0, -usBarsOverlapDays).Format(time.DateOnly)
		}
	}
	if from > final {
		return nil
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	bars, err := src.DailyBars(cctx, USMarketID, sym, from, final, "none")
	if err != nil {
		return err
	}
	if len(bars) == 0 {
		return u.checkBars(ctx, sym, final)
	}
	// 拆股与日线要一起落库：先取公司行动，取不到（插件出错）就整只不写，免得新的不复权日线配上缺了拆股的记录，
	// 前复权后在除权日出现一根假暴跌。插件不提供公司行动时照常只写日线。
	actions, err := src.Actions(cctx, USMarketID, sym, from)
	if err != nil && !errors.Is(err, ds.ErrNotSupported) {
		return fmt.Errorf("公司行动取不到：%w", err)
	}
	if err == nil {
		if _, err := u.st.UpsertIntlActions(ctx, USMarketID, sym, "plugin:"+name, mergeActions(actions)); err != nil {
			return err
		}
	}
	rows := make([]store.IntlBar, 0, len(bars))
	for _, b := range bars {
		rows = append(rows, store.IntlBar{Date: b.Date, Open: b.Open, High: b.High, Low: b.Low, Close: b.Close, Volume: b.Volume, Amount: b.Amount})
	}
	if _, err = u.st.UpsertIntlBars(ctx, USMarketID, sym, "plugin:"+name, rows); err != nil {
		return err
	}
	return u.checkBars(ctx, sym, final)
}

var errUSUnpublished = errors.New("美股日线尚未更新")

// 以实际落库日期为准，空响应和只返回重叠旧行都不能标记成功。
func (u *USMarket) checkBars(ctx context.Context, sym, final string) error {
	last, err := u.st.IntlLastBarDate(ctx, USMarketID, sym)
	if err != nil {
		return err
	}
	want := u.lastOpenDay(ctx, final)
	if last >= want {
		return nil
	}
	if sec, ok, err := u.st.IntlSecurity(ctx, USMarketID, sym); err == nil && ok && sec.Delisted {
		return nil
	}
	return fmt.Errorf("%w：%s 缺少 %s 的收盘数据", errUSUnpublished, sym, want)
}

// ErrUSEnsuring 表示这只的日线正在向插件补取（另一个请求已经在取）。
var ErrUSEnsuring = errors.New("正在向美股插件补这只的日线，稍后刷新")

// ensureState 是按需补日线的最近一次尝试。
type ensureState struct {
	at  time.Time
	err error
}

// EnsureBars 按需补一只证券的日线（看盘页打开不在同步清单里的代码时）：本地最后一根早于美东定稿日才去取。
// 取成功后同一只 10 分钟内不再取；取失败（例如插件正忙于清单同步而超时）1 分钟后可以再试，
// 等待期间返回上一次的失败原因，页面写清“没补上”的原因，而不是显示一张空图。正在取的时候同时来的调用
// （看盘页日 K 与读盘同时打开）等这次取完、返回它的结果，不会先返回去读补之前的旧日线。插件没装时返回 ErrUSNotInstalled。
func (u *USMarket) EnsureBars(ctx context.Context, sym string) error {
	src, name, ok := u.Source()
	if !ok {
		return ErrUSNotInstalled
	}
	final := market.USMeta.LatestFinalDate(u.now())
	last, err := u.st.IntlLastBarDate(ctx, USMarketID, sym)
	if err != nil {
		return err
	}
	if last != "" && last >= u.lastOpenDay(ctx, final) {
		return nil
	}
	u.mu.Lock()
	for u.inflight[sym] != nil {
		ch := u.inflight[sym]
		u.mu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			return ctx.Err()
		}
		u.mu.Lock() // 发起方离开页面时没有可复用的结果，重新竞争本次补取。
	}
	if st, tried := u.ensured[sym]; tried {
		wait := usEnsureRetry
		if st.err != nil && !errors.Is(st.err, errUSUnpublished) { // 未发布仍等原来的 10 分钟，避免反复催取
			wait = usEnsureFailRetry
		}
		if u.now().Sub(st.at) < wait {
			u.mu.Unlock()
			return st.err
		}
	}
	u.ensured[sym] = ensureState{at: u.now(), err: ErrUSEnsuring}
	ch := make(chan struct{})
	u.inflight[sym] = ch
	u.mu.Unlock()
	err = u.fetchBars(ctx, src, name, sym, final)
	u.mu.Lock()
	if err != nil && ctx.Err() == context.Canceled {
		delete(u.ensured, sym)
	} else {
		u.ensured[sym] = ensureState{at: u.now(), err: err}
	}
	delete(u.inflight, sym)
	u.mu.Unlock()
	close(ch)
	return err
}

// lastOpenDay 返回不晚于 date 的最近一个开市日（最多回看 10 天，找不到返回 date）。
func (u *USMarket) lastOpenDay(ctx context.Context, date string) string {
	d, err := time.Parse(time.DateOnly, date)
	if err != nil {
		return date
	}
	for range 10 {
		key := d.Format(time.DateOnly)
		if u.Day(ctx, key).Open {
			return key
		}
		d = d.AddDate(0, 0, -1)
	}
	return date
}

// LastSession 返回不晚于 now 的最近一次已经收盘的美股常规时段（美东日期与北京时间收盘时刻），最多回看 10 天。
func (u *USMarket) LastSession(ctx context.Context, now time.Time) (date string, closeAt time.Time, ok bool) {
	m := &market.USMeta
	d := now.In(m.Location())
	for range 10 {
		day := u.Day(ctx, d.Format(time.DateOnly))
		if ivs := m.SessionsOn(day); len(ivs) > 0 {
			if c := ivs[len(ivs)-1].Close; !c.After(now) {
				return day.Date, c, true
			}
		}
		d = d.AddDate(0, 0, -1)
	}
	return "", time.Time{}, false
}

// mergeActions 把同一除权日的拆股与分红合成一行（插件按两条返回，intl_action 以除权日为主键）。
func mergeActions(actions []ds.CorporateAction) []store.IntlAction {
	byDate := map[string]*store.IntlAction{}
	var order []string
	for _, a := range actions {
		row := byDate[a.ExDate]
		if row == nil {
			row = &store.IntlAction{ExDate: a.ExDate}
			byDate[a.ExDate] = row
			order = append(order, a.ExDate)
		}
		if a.Split > 0 {
			row.SplitRatio = a.Split
		}
		if a.CashDiv > 0 {
			row.CashDiv += a.CashDiv
		}
	}
	out := make([]store.IntlAction, 0, len(order))
	for _, d := range order {
		out = append(out, *byDate[d])
	}
	return out
}
