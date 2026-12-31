package job

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"maps"
	"math"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/datasource/tdx"
	"market-thermometer/internal/sim"
	"market-thermometer/internal/store"
)

// V8 首页“今日”的全市场扫描：交易时段每 60 秒按代码翻一遍通达信排序行情列表（全部 A 股约 70 页，每页 80 条），
// 汇总涨跌家数、涨停跌停与炸板、沪深成交额，并保存每只股票的现价、昨收与成交额（行业热力、我的今天、值得关注共用）；
// 同一轮顺带取一次 MAC 行业板块行情（一次请求 128 个板块）。频率与页数以 V9a 实测为准（docs/realtime-probe.md 第 7、9 节）。
//
// 非交易时段不轮询：启动后补一轮（拿到最近一个交易日收盘的数据），收盘后（15:05 起）再补一轮收盘定格。
// 扫描失败保留上一轮结果并标注失败原因，不清空。成交额按分钟记一条曲线，保存最近两个交易日，供“较昨日同时”。

const (
	homeScanEvery    = 60 * time.Second
	homeScanGap      = 120 * time.Millisecond // 翻页间隔（V9a：≥100ms）
	homeScanMaxPages = 120                    // 单轮上限（全部 A 股约 70 页），防止异常时无限翻页
	homeCapsRetry    = 5 * time.Minute        // 市值基数没取到（新装时估值还没同步）时，隔多久再试
	homeCurveSetting = "home_market.amount_curve"
)

// HomeStock 是扫描里的一只股票（价格元、成交额元）。
type HomeStock struct {
	Market   uint8
	Price    float64
	PreClose float64
	High     float64
	Low      float64
	Amount   float64
	// v4 P4：盘中总市值、流通市值（元）＝ 最近交易日估值按现价换算（store.IntradayCaps）；没有估值时为 0。
	TotalMV       float64
	FloatMV       float64
	SharesPending bool // 昨收异常且缺少已生效的股本变动
}

// Amp 返回振幅（小数，(最高 − 最低) ÷ 昨收）；没有成交或昨收无效时 ok=false。
func (h HomeStock) Amp() (float64, bool) {
	if h.PreClose <= 0 || h.High <= 0 || h.Low <= 0 || h.High < h.Low {
		return 0, false
	}
	return (h.High - h.Low) / h.PreClose, true
}

// NoTrade 报告停牌或今天还没有成交（此时 Price 不是今天的价）。
func (h HomeStock) NoTrade() bool { return h.Price <= 0 || h.Amount <= 0 }

// Pct 返回涨跌幅（小数）；昨收无效时 ok=false。
func (h HomeStock) Pct() (float64, bool) {
	if h.PreClose <= 0 || h.Price <= 0 {
		return 0, false
	}
	return h.Price/h.PreClose - 1, true
}

// HomeBreadth 是一轮扫描汇总出的市场宽度。
type HomeBreadth struct {
	Total     int     `json:"total"`     // 有昨收的 A 股只数
	Up        int     `json:"up"`        // 上涨
	Flat      int     `json:"flat"`      // 平盘
	Down      int     `json:"down"`      // 下跌
	Halted    int     `json:"halted"`    // 停牌或今天还没有成交
	LimitUp   int     `json:"limitUp"`   // 收在涨停价
	LimitDown int     `json:"limitDown"` // 收在跌停价
	Broken    int     `json:"broken"`    // 盘中摸到涨停但没封住（炸板）
	AmountSH  float64 `json:"amountSH"`  // 沪市成交额（元）
	AmountSZ  float64 `json:"amountSZ"`  // 深市成交额（元）
	AmountBJ  float64 `json:"amountBJ"`  // 北交所成交额（元）
}

// HomeMarketSnapshot 是最近一轮成功扫描的结果。
type HomeMarketSnapshot struct {
	AsOf time.Time
	Day  string // 数据所属交易日（北京时间日期）：盘中为今天，非交易时段为扫描时刻所在的日期
	// QuoteDay 是这些行情所属的交易日：休市日、开盘前扫到的是上一交易日的收盘。涨跌停按这一天的规则判断。
	QuoteDay string
	Breadth  HomeBreadth
	Ranks    HomeRanks
	Stocks   map[string]HomeStock // 六位代码 → 行情（A 股代码三市场不重叠）
	Boards   []tdx.BoardQuote     // MAC 行业板块行情；取失败时为空
	Pages    int
	// v4 P4：一级行业板块（类型 7）行情；取失败时为空（云图按成分估算并标“估算”）。
	BoardsL1 []tdx.BoardQuote
	// CapsDay 是市值换算基数所在的交易日（YYYYMMDD）中最常见的一天；为 0 表示没有估值数据。
	CapsDay int
	// named 是汇总时查得到名称的股票数：2026-07-06 前主板 ST 的 5% 涨跌停要靠名称判断。
	named int
	// capped 是有总市值的股票数。
	capped      int
	capRevision int
}

// lacksNames 报告汇总这份快照时，本地是不是还缺一成以上的证券名称（新装当天还没同步到）。
func (s *HomeMarketSnapshot) lacksNames() bool { return s.named*10 < len(s.Stocks)*9 }

// LacksCaps 报告还有没有股票没有市值。刚上市、停牌很久的可能一直没有，所以平常日子也常为真，
// 要不要接着补看 HomeMarketStatus.CapsPending。
func (s *HomeMarketSnapshot) LacksCaps() bool { return s.capped < len(s.Stocks) }

// Version 标识这份快照的内容，给按快照缓存结果的地方用：补算（fillBases）只补名称与市值、不改行情时间，
// 只看 AsOf 会一直用补算前的结果。同日更正也要使缓存失效。
func (s *HomeMarketSnapshot) Version() string {
	return fmt.Sprintf("%s/%d/%d/%d/%d", s.AsOf.Format(time.RFC3339Nano), s.CapsDay, s.capped, s.named, s.capRevision)
}

// HomeMarketStatus 是扫描器的状态（接口里写清楚数据新不新、为什么）。
type HomeMarketStatus struct {
	Snapshot  *HomeMarketSnapshot
	LastError string
	LastTry   time.Time
	NextRetry time.Time // 没有可展示的快照且上次扫描失败时，下一轮的重试时间
	Scanning  bool
	// NoTrades：最近一轮扫描时全市场都还没有成交（开盘前），Snapshot 仍是上一轮（上一交易日收盘）的数据。
	NoTrades bool
	// CapsPending：市值基数可能还会变多（估值刚写入过，或上次重取时还在变多），过几分钟会再取一次。
	CapsPending bool
}

// AmountPoint 是成交额曲线的一点：当天分钟数（北京时间）与截至该时刻的累计成交额（元，沪深两市）。
type AmountPoint struct {
	Minute int     `json:"m"`
	Amount float64 `json:"a"`
}

type amountCurve struct {
	Day    string        `json:"day"`
	Points []AmountPoint `json:"points"`
}

type amountCurves struct {
	Today amountCurve `json:"today"`
	Prev  amountCurve `json:"prev"`
}

// HomeMarket 是首页全市场扫描器。
type HomeMarket struct {
	st        *store.Store
	newClient func() tdx.MarketScanClient
	now       func() time.Time
	gap       time.Duration
	every     time.Duration
	maxPages  int
	logf      func(string, ...any)

	startOnce sync.Once
	kick      chan struct{}

	mu       sync.RWMutex
	client   tdx.MarketScanClient
	snap     *HomeMarketSnapshot
	restored *HomeMarketSnapshot // 仅供展示兜底，不代替本进程的首轮扫描，也不作业务判断
	lastErr  string
	lastTry  time.Time
	retryAt  time.Time
	backoff  time.Duration
	scanning bool
	noTrades bool // 最近一轮扫到的全市场都还没有成交（开盘前）
	curves   amountCurves
	loaded   bool
	onSnap   []func(*HomeMarketSnapshot)

	// v4 P4：每分钟一点的价格缓冲与市值换算基数（只在扫描协程里读写，见 capBases）。
	minutes      *MinuteBook
	capsMu       sync.Mutex // 保护下面四项（扫描协程与 ScanNow 可能并发）
	caps         map[string]store.MarketCapBase
	capsFor      string    // 基数对应的扫描日
	capsTry      time.Time // 最近一次加载尝试（要重取时隔 homeCapsRetry 再试）
	capsShareGen uint64    // 上次加载基数时的股本版本
	capsMode     int       // 基数里最常见的基数日
	// capsSettled：上次重取没有再变多，不用再取，直到换了扫描日或又有估值写入（CapsUpdated）。
	capsSettled atomic.Bool
}

func NewHomeMarket(st *store.Store) *HomeMarket {
	h := &HomeMarket{
		st: st, newClient: tdx.NewMarketScanClient, now: time.Now,
		gap: homeScanGap, every: homeScanEvery, maxPages: homeScanMaxPages, logf: log.Printf,
		kick: make(chan struct{}, 1), minutes: NewMinuteBook(),
	}
	if st != nil {
		h.restored = readHomeSnapshot(st)
	}
	return h
}

// OnSnapshot 注册每轮扫描成功后的回调（推送 SSE home 主题）。
func (h *HomeMarket) OnSnapshot(fn func(*HomeMarketSnapshot)) {
	h.mu.Lock()
	h.onSnap = append(h.onSnap, fn)
	h.mu.Unlock()
}

// Status 返回最近一轮扫描结果与状态（快照只读共享，调用方不得修改）。
func (h *HomeMarket) Status() HomeMarketStatus {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.statusLocked()
}

func (h *HomeMarket) statusLocked() HomeMarketStatus {
	return HomeMarketStatus{Snapshot: h.snap, LastError: h.lastErr, LastTry: h.lastTry, NextRetry: h.retryAt, Scanning: h.scanning, NoTrades: h.noTrades,
		CapsPending: !h.capsSettled.Load()}
}

// AmountCompare 在早于 dataDay（快照数据所属的交易日）的最近一条分钟成交曲线上，取 asOf 同一时刻的累计成交额与全天成交额。
// 没有早于 dataDay 的曲线时 day 为空；同一时刻没有点时 ok=false。
//
// v5：以前固定取“上一条”曲线。周末重启后上一条就是周五自己，周六看到的是“周五全天 ÷ 周五同一时刻”
// （指数带放量 +36.3%）与“周五全天 ÷ 周五全天”（今日速览放量 0.00%）。现在按数据所属交易日挑，永远不和自己比。
// fullDay 报告那条曲线是否扫到了收盘（最后一点在 15:00 及以后）：没扫到收盘时 prevTotal 只是半天，不能当全天用。
func (h *HomeMarket) AmountCompare(dataDay string, asOf time.Time) (prevSame, prevTotal float64, prevDay string, ok, fullDay bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	var prev amountCurve
	for _, c := range []amountCurve{h.curves.Today, h.curves.Prev} {
		if c.Day != "" && c.Day < dataDay && len(c.Points) > 0 && c.Day > prev.Day {
			prev = c
		}
	}
	for _, p := range prev.Points {
		fullDay = fullDay || p.Minute >= 15*60
	}
	prevSame, prevTotal, prevDay, ok = compareCurve(prev, minuteOf(asOf))
	return prevSame, prevTotal, prevDay, ok, fullDay
}

// Start 在后台启动扫描循环（只启动一次；未启用定时任务时由首页的第一次请求懒启动）。
func (h *HomeMarket) Start(goFn func(func(context.Context)) bool) {
	h.startOnce.Do(func() { goFn(h.Run) })
}

// Kick 请求尽快补扫一轮（例如首页打开时还没有任何快照）。
func (h *HomeMarket) Kick() {
	select {
	case h.kick <- struct{}{}:
	default:
	}
}

// Run 是扫描循环：交易时段每 60 秒一轮；非交易时段只在缺当日收盘定格时补一轮。
func (h *HomeMarket) Run(ctx context.Context) {
	h.startOnce.Do(func() {}) // 直接调用 Run 时也只跑一份
	h.loadCurves(ctx)
	defer h.closeClient()
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		case <-h.kick:
		}
		if h.due(ctx) {
			h.scanOnce(ctx)
		} else {
			h.fillBases(ctx)
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(h.nextWake())
	}
}

// 页面反复请求会 Kick，不能每次都把定时器重新推迟一分钟。
func (h *HomeMarket) nextWake() time.Duration {
	h.mu.RLock()
	at := h.retryAt
	h.mu.RUnlock()
	if at.IsZero() {
		return h.every
	}
	return min(h.every, max(0, at.Sub(h.now())))
}

// due 判断这一刻要不要扫：交易日 09:15–15:05 每轮都扫；其余时间只在“还没有快照”或“收盘后还没定格”时扫一次。
func (h *HomeMarket) due(ctx context.Context) bool {
	now := h.now().In(ds.Shanghai)
	h.mu.RLock()
	snap, lastTry, lastErr, retryAt := h.snap, h.lastTry, h.lastErr, h.retryAt
	h.mu.RUnlock()
	if !retryAt.IsZero() {
		return !now.Before(retryAt)
	}
	if snap == nil {
		// 有磁盘快照兜底时沿用原来的扫描节奏。
		return lastErr == "" || now.Sub(lastTry) >= 5*time.Minute || h.inSession(ctx, now)
	}
	if h.inSession(ctx, now) {
		return true
	}
	// 收盘后补一轮定格：最近一轮在今天 15:05 之前（或更早的日期）。
	if h.tradingDay(ctx, now) && minuteOf(now) >= 15*60+5 {
		return snap.AsOf.In(ds.Shanghai).Format(time.DateOnly) != now.Format(time.DateOnly) || minuteOf(snap.AsOf) < 15*60+5
	}
	return false
}

func (h *HomeMarket) tradingDay(ctx context.Context, now time.Time) bool {
	if wd := now.Weekday(); wd == time.Saturday || wd == time.Sunday {
		return false
	}
	if h.st == nil {
		return true
	}
	open, err := h.st.IsTradingDay(ctx, now.Format(time.DateOnly))
	return open || err != nil
}

// quoteDay 返回 at 这一刻扫到的行情属于哪个交易日：交易日 9:25（集合竞价撮合）起是当天，之前和休市日是上一交易日。
func (h *HomeMarket) quoteDay(ctx context.Context, at time.Time) string {
	at = at.In(ds.Shanghai)
	day := at.Format(time.DateOnly)
	if h.tradingDay(ctx, at) && minuteOf(at) >= 9*60+25 {
		return day
	}
	if h.st != nil {
		if prev, err := h.st.PrevTradingDay(ctx, day); err == nil {
			return prev
		}
	}
	prev := at.AddDate(0, 0, -1)
	for prev.Weekday() == time.Saturday || prev.Weekday() == time.Sunday {
		prev = prev.AddDate(0, 0, -1)
	}
	return prev.Format(time.DateOnly)
}

func (h *HomeMarket) inSession(ctx context.Context, now time.Time) bool {
	m := minuteOf(now)
	return m >= 9*60+15 && m <= 15*60+5 && h.tradingDay(ctx, now)
}

func minuteOf(t time.Time) int {
	l := t.In(ds.Shanghai)
	return l.Hour()*60 + l.Minute()
}

func (h *HomeMarket) closeClient() {
	h.mu.Lock()
	c := h.client
	h.client = nil
	h.mu.Unlock()
	if c != nil {
		_ = c.Close()
	}
}

// scanOnce 扫一轮；失败保留旧快照。
func (h *HomeMarket) scanOnce(ctx context.Context) {
	h.mu.Lock()
	if h.client == nil {
		h.client = h.newClient()
	}
	c := h.client
	h.scanning = true
	h.lastTry = h.now()
	h.retryAt = time.Time{}
	h.mu.Unlock()

	snap, err := h.scan(ctx, c)

	finished := h.now()
	limit := 5 * time.Minute
	if err != nil && h.inSession(ctx, finished.In(ds.Shanghai)) {
		limit = h.every // 盘中不慢于正常刷新频率。
	}
	h.mu.Lock()
	h.scanning = false
	if err != nil {
		h.lastErr = err.Error()
		if h.snap == nil && h.restored == nil {
			// 从失败完成时起算，避免上游超时已花掉整个等待期。
			h.backoff = min(limit, max(30*time.Second, 2*h.backoff))
			h.retryAt = finished.Add(h.backoff)
		}
		h.client = nil
		h.mu.Unlock()
		_ = c.Close()
		if ctx.Err() == nil {
			h.logf("首页全市场扫描失败：%v", err)
		}
		return
	}
	h.lastErr = ""
	h.backoff = 0
	// 开盘前（集合竞价没撮合之前）列表里每只股票都还没有成交：这一轮不算数，保留上一轮（上一交易日收盘）的快照，
	// 不用一屏 0 冒充今天的数据。
	if b := snap.Breadth; b.Total > 0 && b.Up+b.Down+b.Flat == 0 {
		h.noTrades = true
		h.mu.Unlock()
		return
	}
	h.noTrades = false
	h.snap = snap
	h.restored = nil
	persist := false
	if h.tradingDay(ctx, snap.AsOf.In(ds.Shanghai)) {
		h.minutes.Record(snap.Day, snap.AsOf, snap.Stocks)
		// 休市日扫到的是最近一个交易日的收盘：不记成“今天”的成交曲线（否则会把它挪成上一交易日，周一拿周五和“周六”比）。
		persist = h.recordCurveLocked(snap)
	}
	curves := h.curves
	hooks := append([]func(*HomeMarketSnapshot){}, h.onSnap...)
	h.mu.Unlock()
	if persist && h.st != nil {
		if raw, err := json.Marshal(curves); err == nil {
			_ = h.st.SetSetting(ctx, homeCurveSetting, string(raw))
		}
	}
	for _, fn := range hooks {
		fn(snap)
	}
	// 先发布，再在扫描协程内覆盖一份缓存。不持锁，不给每轮再起写盘协程。
	if h.st != nil {
		if err := saveHomeSnapshot(ctx, h.st, snap); err != nil && ctx.Err() == nil {
			h.logf("保存首页行情快照失败：%v", err)
		}
	}
}

func (h *HomeMarket) scan(ctx context.Context, c tdx.MarketScanClient) (*HomeMarketSnapshot, error) {
	var all []tdx.ListQuote
	pages := 0
	// 单连接失效后客户端会丢弃它并避开原主站。只补当前页一次，仍计入单轮请求上限。
	retried, switching := false, false
	var baseline map[string]HomeStock
	for attempt := 0; attempt < h.maxPages; attempt++ {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if attempt > 0 && h.gap > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(h.gap):
			}
		}
		start := len(all)
		if switching && start > 0 {
			start-- // 换站后从前一页最后一只开始，确认两边的排序位置一致。
		}
		items, err := c.ListPage(uint16(start), tdx.ScanPageSize)
		if err != nil {
			if !retried && attempt+1 < h.maxPages && tdx.ConnBroken(err) {
				if start > 0 {
					h.mu.RLock()
					if h.snap != nil {
						baseline = h.snap.Stocks
					} else if h.restored != nil {
						baseline = h.restored.Stocks
					}
					h.mu.RUnlock()
					if len(baseline) == 0 {
						return nil, err // 没有旧清单可核对，不跨站拼接，等下轮从头扫。
					}
				}
				retried, switching = true, true
				continue
			}
			return nil, err
		}
		short := len(items) < tdx.ScanPageSize
		if switching && len(all) > 0 {
			last := all[len(all)-1]
			if len(items) < 2 || items[0].Code != last.Code || items[0].Market != last.Market {
				return nil, fmt.Errorf("换站后无法核对行情页衔接")
			}
			items = items[1:]
		}
		pages++
		all = append(all, items...)
		if short {
			if baseline != nil && !confirmSwitchedList(all, baseline) {
				return nil, fmt.Errorf("换站后无法确认全市场清单完整")
			}
			break
		}
		switching = false
		if attempt+1 == h.maxPages {
			return nil, fmt.Errorf("全市场扫描达到请求上限，尚未取完")
		}
	}
	boards, err := c.IndustryBoards()
	if err != nil && ctx.Err() == nil {
		h.logf("首页行业板块行情失败（热力图按成分股估算）：%v", err)
	}
	// v4 P4：一级行业行情（可选接口：测试假实现不必实现）。
	var boardsL1 []tdx.BoardQuote
	if l1, ok := c.(interface {
		IndustryL1Boards() ([]tdx.BoardQuote, error)
	}); ok {
		if boardsL1, err = l1.IndustryL1Boards(); err != nil && ctx.Err() == nil {
			h.logf("一级行业板块行情失败（云图按成分估算）：%v", err)
		}
	}
	now := h.now()
	snap := &HomeMarketSnapshot{AsOf: now, Day: now.In(ds.Shanghai).Format(time.DateOnly), Boards: boards, Pages: pages, BoardsL1: boardsL1}
	h.summarize(ctx, snap, all)
	if len(snap.Stocks) == 0 {
		return nil, fmt.Errorf("全市场扫描没有有效行情")
	}
	return snap, nil
}

// 排序接口不返回总数。换站后不能漏掉原快照的证券，也不能靠汇总时去重掩盖错页。
func confirmSwitchedList(all []tdx.ListQuote, baseline map[string]HomeStock) bool {
	seen := make(map[string]bool, len(all))
	for _, q := range all {
		if q.Code == "" || seen[q.Code] {
			return false
		}
		seen[q.Code] = true
	}
	for code := range baseline {
		if !seen[code] {
			return false
		}
	}
	return true
}

// summarize 用本地的证券名称与市值基数，把行情汇总进 snap。
func (h *HomeMarket) summarize(ctx context.Context, snap *HomeMarketSnapshot, all []tdx.ListQuote) {
	names := map[string]string{}
	if h.st != nil && len(all) > 0 {
		items := make([]store.Security, 0, len(all))
		for _, q := range all {
			items = append(items, store.Security{Kind: store.SecStock, Code: q.Code})
		}
		if got, err := h.st.SecurityNames(ctx, items); err == nil {
			for k, v := range got {
				names[k[len(store.SecStock)+1:]] = v
			}
		}
	}
	snap.QuoteDay = h.quoteDay(ctx, snap.AsOf)
	snap.Stocks, snap.Breadth = SummarizeMarket(all, names, snap.QuoteDay)
	snap.Ranks = homeRanks(snap.Stocks, names)
	snap.named = len(names)
	caps, capsDay := h.capBases(ctx, snap.QuoteDay)
	ApplyIntradayCaps(snap.Stocks, caps)
	snap.CapsDay = capsDay
	snap.capped = 0
	for _, s := range snap.Stocks {
		if s.TotalMV > 0 {
			snap.capped++
		}
	}
}

// fillBases 补算“扫得太早”的快照：新装当天，收盘后的行情只扫一轮，那时证券名称和估值往往还没同步，
// 靠名称判断的 ST 涨跌停会算错，云图面积只能用成交额。等本地有了，用同一份行情重新汇总，不联网、不改数据时间。
// 估值分很多批入库，补算可能赶在中途，所以有市值的股票还会变多时接着补（见 capBases）。
func (h *HomeMarket) fillBases(ctx context.Context) {
	h.mu.RLock()
	snap := h.snap
	h.mu.RUnlock()
	if h.st == nil || snap == nil || !snap.lacksNames() && !h.capsDue(snap.QuoteDay) {
		return
	}
	all := make([]tdx.ListQuote, 0, len(snap.Stocks))
	for code, s := range snap.Stocks {
		all = append(all, tdx.ListQuote{Market: s.Market, Code: code, Price: s.Price, PreClose: s.PreClose, High: s.High, Low: s.Low, Amount: s.Amount})
	}
	next := *snap
	h.summarize(ctx, &next, all)
	if next.named <= snap.named && next.capped == snap.capped && next.CapsDay == snap.CapsDay {
		if maps.EqualFunc(next.Stocks, snap.Stocks, func(a, b HomeStock) bool {
			return a.TotalMV == b.TotalMV && a.FloatMV == b.FloatMV && a.SharesPending == b.SharesPending
		}) {
			return
		}
	}
	next.capRevision++
	h.mu.Lock()
	if h.snap != snap { // 这期间又扫了新的一轮
		h.mu.Unlock()
		return
	}
	h.snap = &next
	hooks := append([]func(*HomeMarketSnapshot){}, h.onSnap...)
	h.mu.Unlock()
	for _, fn := range hooks {
		fn(&next)
	}
}

// CapsUpdated 在估值写入一段之后调用：下一次扫描或补算时重新取市值基数。
func (h *HomeMarket) CapsUpdated() {
	h.capsMu.Lock()
	h.capsTry = time.Time{}
	h.capsSettled.Store(false)
	h.capsMu.Unlock()
}

// capsDue 报告现在要不要重取 day 的市值基数。
func (h *HomeMarket) capsDue(day string) bool {
	h.capsMu.Lock()
	defer h.capsMu.Unlock()
	return h.capsDueLocked(day)
}

func (h *HomeMarket) capsDueLocked(day string) bool {
	if h.capsFor != day || h.st != nil && h.capsShareGen != h.st.ShareGeneration() {
		return true
	}
	if len(h.caps) > 0 && h.capsSettled.Load() {
		return false
	}
	return h.now().Sub(h.capsTry) >= homeCapsRetry
}

// capBases 返回扫描日 day 的市值换算基数（扫描协程内，不在请求路径上）。换了扫描日就取；估值可能还在分批入库，
// 取到的比上次多时隔 homeCapsRetry 再取一次，没有再变多就停，有新的估值写入（CapsUpdated）再接着取。
// 加载失败或为空时也隔 homeCapsRetry 再试，加载失败只沿用同一行情日的基数。
func (h *HomeMarket) capBases(ctx context.Context, day string) (map[string]store.MarketCapBase, int) {
	if h.st == nil {
		return nil, 0
	}
	h.capsMu.Lock()
	defer h.capsMu.Unlock()
	if !h.capsDueLocked(day) {
		return h.caps, h.capsMode
	}
	before, beforeMode := 0, 0
	if h.capsFor == day {
		before, beforeMode = len(h.caps), h.capsMode
	} else {
		// 换行情日后不能把上一天的旧股本带进除权日。
		h.caps, h.capsMode = nil, 0
		h.capsSettled.Store(false)
	}
	h.capsTry = h.now()
	h.capsFor = day
	gen := h.st.ShareGeneration()
	got, err := h.st.MarketCapBases(ctx, day)
	if err != nil {
		if ctx.Err() == nil {
			h.logf("云图市值基数加载失败（面积口径暂只能用成交额）：%v", err)
		}
		return h.caps, h.capsMode
	}
	h.capsShareGen = gen
	if len(got) == 0 {
		h.caps, h.capsMode = nil, 0
		h.capsSettled.Store(true)
		return nil, 0
	}
	counts := map[int]int{}
	for _, b := range got {
		counts[b.Day]++
	}
	mode, best := 0, 0
	for d, n := range counts {
		if n > best || (n == best && d > mode) {
			mode, best = d, n
		}
	}
	h.capsSettled.Store(len(got) <= before && mode == beforeMode)
	h.caps, h.capsMode = got, mode
	return got, mode
}

// ApplyIntradayCaps 给扫描个股填上盘中总市值与流通市值（纯函数，就地修改）。
func ApplyIntradayCaps(stocks map[string]HomeStock, caps map[string]store.MarketCapBase) {
	if len(caps) == 0 {
		return
	}
	for code, st := range stocks {
		b, ok := caps[code]
		if !ok {
			continue
		}
		st.SharesPending = b.SharesPending(st.PreClose)
		st.TotalMV, st.FloatMV = store.IntradayCaps(b, st.Price, st.PreClose)
		stocks[code] = st
	}
}

// SummarizeMarket 把排序行情列表汇总成个股表与市场宽度（纯函数）。
// 涨跌停按 day（行情所属的交易日）的交易所涨跌幅限制（sim.PriceLimitRateOn）算出的价格判定，
// 与模拟盘撮合同一口径（sim.AtPriceLimit）；上市初期不设涨跌幅的新股不会被误判（价格不会恰好落在限价上）。
func SummarizeMarket(items []tdx.ListQuote, names map[string]string, day string) (map[string]HomeStock, HomeBreadth) {
	stocks := make(map[string]HomeStock, len(items))
	var b HomeBreadth
	for _, q := range items {
		if _, dup := stocks[q.Code]; dup || q.PreClose <= 0 {
			continue
		}
		s := HomeStock{Market: q.Market, Price: q.Price, PreClose: q.PreClose, High: q.High, Low: q.Low, Amount: q.Amount}
		stocks[q.Code] = s
		b.Total++
		switch q.Market {
		case tdx.MarketSH:
			b.AmountSH += q.Amount
		case tdx.MarketBJ:
			b.AmountBJ += q.Amount
		default:
			b.AmountSZ += q.Amount
		}
		if s.NoTrade() {
			b.Halted++
			continue
		}
		name := names[q.Code]
		switch {
		case sim.AtPriceLimit(q.Code, name, day, sim.Buy, q.PreClose, q.Price, 1):
			b.LimitUp++
		case sim.AtPriceLimit(q.Code, name, day, sim.Sell, q.PreClose, q.Price, 1):
			b.LimitDown++
		case q.High > 0 && sim.AtPriceLimit(q.Code, name, day, sim.Buy, q.PreClose, q.High, 1):
			b.Broken++
		}
		diff := math.Round((q.Price-q.PreClose)*1000) / 1000
		switch {
		case diff > 0:
			b.Up++
		case diff < 0:
			b.Down++
		default:
			b.Flat++
		}
	}
	return stocks, b
}

// recordCurveLocked 把本轮沪深成交额记进当天曲线（每分钟一点）；换日时把今天的曲线挪成“上一交易日”。
// 返回是否需要持久化（每 5 分钟或收盘后）。调用方持有 h.mu。
func (h *HomeMarket) recordCurveLocked(snap *HomeMarketSnapshot) bool {
	local := snap.AsOf.In(ds.Shanghai)
	minute := minuteOf(local)
	// 只记连续竞价开始后、收盘前后的点：盘前的数据是上一交易日的收盘。
	if minute < 9*60+30 || minute > 15*60+5 {
		return false
	}
	day := local.Format(time.DateOnly)
	if h.curves.Today.Day != day {
		if h.curves.Today.Day != "" && len(h.curves.Today.Points) > 0 {
			h.curves.Prev = h.curves.Today
		}
		h.curves.Today = amountCurve{Day: day}
	}
	amount := snap.Breadth.AmountSH + snap.Breadth.AmountSZ
	pts := h.curves.Today.Points
	if n := len(pts); n > 0 && pts[n-1].Minute == minute {
		pts[n-1].Amount = amount
	} else {
		pts = append(pts, AmountPoint{Minute: minute, Amount: amount})
	}
	h.curves.Today.Points = pts
	return minute%5 == 0 || minute >= 15*60
}

func (h *HomeMarket) loadCurves(ctx context.Context) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.loaded || h.st == nil {
		return
	}
	h.loaded = true
	raw, err := h.st.Setting(ctx, homeCurveSetting)
	if err != nil || raw == "" {
		return
	}
	var c amountCurves
	if json.Unmarshal([]byte(raw), &c) != nil {
		return
	}
	// 旧版本在休市日也记过曲线（数据其实是上一交易日的）：休市日的曲线丢掉。
	for _, cur := range []*amountCurve{&c.Today, &c.Prev} {
		if d, err := time.ParseInLocation(time.DateOnly, cur.Day, ds.Shanghai); err != nil || !h.tradingDay(ctx, d) {
			*cur = amountCurve{}
		}
	}
	// 进程重启跨了日也原样保留两条：AmountCompare 按数据所属交易日挑“早于它的最近一条”，不靠位置；
	// 以前在这里把保存的“今天”挪成上一条，周末重启就把周四的曲线丢了，周六只能拿周五和自己比。
	// 新交易日第一次记曲线时 recordCurveLocked 照常换日。
	if c.Today.Day == "" && c.Prev.Day == "" {
		return
	}
	h.curves = c
}

// compareCurve 在上一交易日曲线上找同一分钟（取不晚于它的最近一点）的累计成交额。
func compareCurve(prev amountCurve, minute int) (same, total float64, day string, ok bool) {
	pts := prev.Points
	if len(pts) == 0 {
		return 0, 0, "", false
	}
	sorted := sort.SliceIsSorted(pts, func(i, j int) bool { return pts[i].Minute < pts[j].Minute })
	if !sorted {
		pts = append([]AmountPoint(nil), pts...)
		sort.Slice(pts, func(i, j int) bool { return pts[i].Minute < pts[j].Minute })
	}
	total = pts[len(pts)-1].Amount
	i := sort.Search(len(pts), func(i int) bool { return pts[i].Minute > minute }) - 1
	if i < 0 {
		return 0, total, prev.Day, false
	}
	// 同一时刻的点离得太远（上一交易日那段时间没有扫描）就不比，免得拿 10 点的数比 14 点。
	if minute-pts[i].Minute > 10 {
		return 0, total, prev.Day, false
	}
	return pts[i].Amount, total, prev.Day, true
}

// SeedAmountCurves 直接设置“今天”与“上一条”分钟成交曲线（测试注入，不落盘）。
func (h *HomeMarket) SeedAmountCurves(todayDay string, today []AmountPoint, prevDay string, prev []AmountPoint) {
	h.mu.Lock()
	h.curves = amountCurves{Today: amountCurve{Day: todayDay, Points: today}, Prev: amountCurve{Day: prevDay, Points: prev}}
	h.mu.Unlock()
}

// SeedSnapshot 直接设置最近一轮扫描结果（测试注入，不联网）。
func (h *HomeMarket) SeedSnapshot(snap *HomeMarketSnapshot) {
	h.mu.Lock()
	h.snap = snap
	h.mu.Unlock()
}

// SetNewClient 替换扫描客户端构造函数（测试注入假实现，不联网）。
func (h *HomeMarket) SetNewClient(fn func() tdx.MarketScanClient) {
	h.mu.Lock()
	h.newClient = fn
	h.mu.Unlock()
}

// Minutes 返回每分钟一点的价格缓冲（云图浮窗迷你分时，v4 P4）。
func (h *HomeMarket) Minutes() *MinuteBook { return h.minutes }

// ScanNow 同步扫一轮（测试与命令行用）。
func (h *HomeMarket) ScanNow(ctx context.Context) { h.scanOnce(ctx) }

// FillNow 立即补算一次名称与市值，不等重试间隔（测试用）。
func (h *HomeMarket) FillNow(ctx context.Context) {
	h.CapsUpdated()
	h.fillBases(ctx)
}
