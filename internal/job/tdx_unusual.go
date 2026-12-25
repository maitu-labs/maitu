package job

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/datasource/tdx"
)

// V2：盘中异动后台采集器。
//
// 协议事实（2026-12-10 测试机实测）：普通行情主站的异动列表与 MAC 主站的市场监控列表都是
// 「最早在前」的正序（index 0 = 09:15 集合竞价），单次最多 600 条，一天两市合计约 1.7 万条
// （深 8143、沪 8946，沪市含 15:05–15:30 盘后固定价格交易）。MAC 接口自带名称，但顺序同样是正序、
// 偏移只有 uint16，不能替代尾部定位，所以仍用普通主站。
//
// 做法：
//   - 冷启动按页定位列表尾部（页 = 600 条，探测 1、2、4、8… 页，再二分，满页探测同时就是数据），
//     探测阶段不加接口间隔，全天约 8–9k 条时不超过 8 次调用；定位进度记在市场状态里，失败后从断点续。
//   - 定位后立即发布尾部数据，再带 350ms 间隔向前回补，直到装下全天（自选与持仓优先需要全天数据）。
//   - 交易时段每 20 秒只重取尾页（满页则继续向后）；gotdx 换主站后同一秒内顺序不同，对不上时按内容合并，
//     尾页连续 3 轮为空才视为列表被重置、重新定位（见 refreshUnusualMarket）。数据按交易日保存，交易日变化时清空。
//   - 非交易时段不轮询；缓冲不是当前数据日、收盘后还没完整采过、或还有待回补的页时才采一次。
//   - HTTP 只读内存快照，立即返回；采集失败时继续返回旧数据并标记 stale，有过数据后不会变成不可用。

const (
	unusualPageSize     = 600              // 协议单次返回上限，也是分页单位
	unusualCollectEvery = 20 * time.Second // 采集窗口内的采集间隔
	unusualRetryEvery   = 5 * time.Second  // 采集窗口内一轮失败后的重试间隔
	unusualIdleEvery    = time.Minute      // 采集窗口外的检查间隔（不一定发请求）
	unusualWarmWait     = 1500 * time.Millisecond
	unusualColdProbeCap = 16              // 单次冷启动探测调用上限
	unusualMaxPages     = 50              // 每市场最多保留 50 页（3 万条），更早的丢弃
	unusualRoundTimeout = 2 * time.Minute // 单轮采集（含回补）总时限
	unusualFailAfter    = time.Minute     // 从未成功时，连续失败超过该时长才对外报不可用
	unusualShrinkRounds = 3               // 尾页连续几轮为空才视为列表被重置
)

var unusualMarkets = []uint8{tdx.MarketSZ, tdx.MarketSH}

var errUnusualProbeCap = errors.New("异动列表尾部定位超出探测上限")

// UnusualItem 是缓冲里的一条个股异动（已过滤板块/指数代码），附白话描述与方向。
type UnusualItem struct {
	tdx.Unusual
	Offset uint32 // 在当日协议列表中的序号
	Text   string // 白话描述（纯文本）
	Dir    int    // 1 偏多、-1 偏空、0 中性
}

// unusualMarket 是单个市场当日列表的采集状态（只由采集轮次读写，collectMu 保护）。
type unusualMarket struct {
	located  bool
	tail     int // 最后一个非空页；-1 表示列表为空
	pages    map[int][]tdx.Unusual
	probeLo  int // 已知满页的最大页号（-1 未知）
	probeHi  int // 已知空页的最小页号（-1 未知）
	probeK   int // 下一次探测的页号
	backfill int // 下一个待回补的页号（向前）；-1 表示补完
	shrink   int // 尾页连续取到空页（当前主站列表比已采的短）的轮数
}

func newUnusualMarket() *unusualMarket {
	return &unusualMarket{tail: -1, pages: map[int][]tdx.Unusual{}, probeLo: -1, probeHi: -1, probeK: 1, backfill: -1}
}

// backfillFloor 是回补的最低页号（只保留最近 unusualMaxPages 页）。
func (s *unusualMarket) backfillFloor() int { return max(0, s.tail-unusualMaxPages+1) }

func (s *unusualMarket) pendingBackfill() bool {
	return s.located && s.backfill >= s.backfillFloor()
}

// unusualState 是对外发布的缓冲（unusualMu 保护）。view 只整体替换、不原地修改，读方可在锁外使用。
type unusualState struct {
	day       string // 数据所属交易日（Asia/Shanghai）
	markets   map[uint8]*unusualMarket
	view      []UnusualItem // 两市合并，时间倒序
	published bool          // 本交易日已发布过数据
	asOf      time.Time     // 最近一次两市都成功的采集时刻
	lastErr   string        // 最近一轮的失败原因（成功后清空）
	since     time.Time     // 本交易日开始采集的时刻（warming 计时）
	final     bool          // 采集窗口外已完整采过一轮
}

func (m *TDXMonitor) resetUnusualLocked(day string) {
	m.ustate = unusualState{day: day, markets: map[uint8]*unusualMarket{}, since: m.now()}
	for _, mk := range unusualMarkets {
		m.ustate.markets[mk] = newUnusualMarket()
	}
}

// unusualClock 返回当前数据所属交易日与是否处于采集窗口。
// 交易日 09:15 起算当天（窗口 09:15–11:32、12:58–15:35，覆盖集合竞价与沪市盘后固定价格交易）；
// 其余时间数据属于上一交易日。
func (m *TDXMonitor) unusualClock(ctx context.Context) (string, bool) {
	now := m.now().In(ds.Shanghai)
	today := now.Format("2006-01-02")
	hm := now.Hour()*100 + now.Minute()
	if hm >= 915 && m.isTradingDay(ctx, today) {
		return today, hm <= 1132 || (hm >= 1258 && hm < 1535)
	}
	return m.prevTradingDay(ctx, today), false
}

func (m *TDXMonitor) isTradingDay(ctx context.Context, date string) bool {
	if m.store != nil {
		if open, err := m.store.IsTradingDay(ctx, date); err == nil {
			return open
		}
	}
	d, err := time.Parse(time.DateOnly, date)
	return err == nil && d.Weekday() != time.Saturday && d.Weekday() != time.Sunday
}

func (m *TDXMonitor) prevTradingDay(ctx context.Context, date string) string {
	if m.store != nil {
		if prev, err := m.store.PrevTradingDay(ctx, date); err == nil && prev != "" {
			return prev
		}
	}
	d, err := time.Parse(time.DateOnly, date)
	if err != nil {
		return date
	}
	for {
		d = d.AddDate(0, 0, -1)
		if d.Weekday() != time.Saturday && d.Weekday() != time.Sunday {
			return d.Format(time.DateOnly)
		}
	}
}

// StartUnusualCollector 在新 goroutine 里启动后台采集循环（幂等，已在运行则不做事）。Close 时停止。
func (m *TDXMonitor) StartUnusualCollector(ctx context.Context) {
	if ctx, ok := m.claimUnusualLoop(ctx); ok {
		go m.unusualLoop(ctx)
	}
}

// RunUnusualCollector 在当前 goroutine 运行后台采集循环，直到 ctx 取消或 Close（供 Runner 生命周期托管，
// 关停时等它退出后再关库）。已有循环在运行时直接返回。
func (m *TDXMonitor) RunUnusualCollector(ctx context.Context) {
	if ctx, ok := m.claimUnusualLoop(ctx); ok {
		m.unusualLoop(ctx)
	}
}

func (m *TDXMonitor) claimUnusualLoop(ctx context.Context) (context.Context, bool) {
	m.loopMu.Lock()
	defer m.loopMu.Unlock()
	if m.loopCancel != nil {
		return nil, false
	}
	ctx, cancel := context.WithCancel(ctx)
	m.loopCancel = cancel
	m.unusualMu.Lock()
	if m.ustate.since.IsZero() {
		m.ustate.since = m.now()
	}
	m.unusualMu.Unlock()
	return ctx, true
}

func (m *TDXMonitor) unusualLoop(ctx context.Context) {
	for {
		wait := m.unusualStep(ctx)
		m.markUnusualWarm()
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func (m *TDXMonitor) stopUnusualCollector() {
	m.loopMu.Lock()
	defer m.loopMu.Unlock()
	if m.loopCancel != nil {
		m.loopCancel()
	}
}

func (m *TDXMonitor) markUnusualWarm() { m.warmOnce.Do(func() { close(m.warmCh) }) }

// unusualStep 是一次调度：窗口内采集；窗口外只在需要时采集。返回下次等待时长。
func (m *TDXMonitor) unusualStep(ctx context.Context) time.Duration {
	day, window := m.unusualClock(ctx)
	if window {
		m.collectUnusual(ctx, day, false)
		m.unusualMu.Lock()
		failed := m.ustate.lastErr != ""
		m.unusualMu.Unlock()
		if failed {
			return unusualRetryEvery
		}
		return unusualCollectEvery
	}
	m.unusualMu.Lock()
	need := m.ustate.day != day || !m.ustate.final || m.ustate.lastErr != ""
	if !need {
		for _, st := range m.ustate.markets {
			need = need || st.pendingBackfill()
		}
	}
	m.unusualMu.Unlock()
	if need {
		m.collectUnusual(ctx, day, true)
	}
	return unusualIdleEvery
}

// collectUnusual 采集一轮：两市刷新尾部（未定位则冷启动定位）→ 发布 → 带间隔回补更早的页。
func (m *TDXMonitor) collectUnusual(ctx context.Context, day string, offWindow bool) {
	m.collectMu.Lock()
	defer m.collectMu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, unusualRoundTimeout)
	defer cancel()
	m.unusualMu.Lock()
	if m.ustate.day != day || m.ustate.markets == nil {
		m.resetUnusualLocked(day)
	}
	markets := m.ustate.markets
	m.unusualMu.Unlock()

	var errs []string
	for _, mk := range unusualMarkets {
		err := m.refreshUnusualMarket(ctx, mk, markets[mk])
		if err != nil && ctx.Err() == nil {
			// 2026-12-11 下午实测：单次请求失败要等下一个 20 秒周期才重试，asOf 年龄涨到 47 秒。
			// 失败时连接已换到下一台主站，本轮立即重试一次。
			m.logf("tdx 异动 %s 刷新失败，立即重试：%v", unusualMarketLabel(mk), err)
			err = m.refreshUnusualMarket(ctx, mk, markets[mk])
		}
		if err != nil {
			m.logf("tdx 异动 %s 刷新失败（%v 后再试）：%v", unusualMarketLabel(mk), unusualRetryEvery, err)
			errs = append(errs, unusualMarketLabel(mk)+"："+err.Error())
		}
	}
	m.publishUnusual(markets, errs, true, offWindow)
	m.markUnusualWarm()

	for _, mk := range unusualMarkets {
		st := markets[mk]
		for st.pendingBackfill() && ctx.Err() == nil {
			k := st.backfill
			if p := st.pages[k]; len(p) == unusualPageSize {
				st.backfill--
				continue
			}
			p, err := m.fetchUnusualPage(ctx, mk, k, true)
			if err != nil {
				m.logf("tdx 异动回补 %s 第 %d 页失败（下轮续补）：%v", unusualMarketLabel(mk), k, err)
				break
			}
			if len(p) > 0 {
				st.pages[k] = p
			}
			st.backfill--
			m.publishUnusual(markets, nil, false, false)
		}
	}
	m.runUnusualHook(ctx, day)
}

// SetUnusualHook 设置每轮采集结束后的回调（V6 信号战绩：记录自选与持仓的异动）。
func (m *TDXMonitor) SetUnusualHook(hook func(ctx context.Context, day string, items []UnusualItem)) {
	m.hookMu.Lock()
	m.unusualHook = hook
	m.hookMu.Unlock()
}

func (m *TDXMonitor) runUnusualHook(ctx context.Context, day string) {
	m.hookMu.RLock()
	hook := m.unusualHook
	m.hookMu.RUnlock()
	if hook == nil {
		return
	}
	m.unusualMu.Lock()
	view := m.ustate.view
	same := m.ustate.day == day
	m.unusualMu.Unlock()
	if same && len(view) > 0 {
		// 采集轮次的 ctx 可能已到时限：回调用独立的短时限，不影响采集。
		hctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		hook(hctx, day, view)
	}
}

func unusualMarketLabel(mk uint8) string {
	switch mk {
	case tdx.MarketSH:
		return "沪市"
	case tdx.MarketBJ:
		return "北交所"
	}
	return "深市"
}

// fetchUnusualPage 取第 k 页（偏移 k*600）。paced=false 时不等接口间隔（只用于冷启动探测）。
func (m *TDXMonitor) fetchUnusualPage(ctx context.Context, mk uint8, k int, paced bool) ([]tdx.Unusual, error) {
	var out []tdx.Unusual
	err := m.callWith(ctx, paced, func(c tdx.MonitorClient) error {
		var e error
		out, e = c.Unusual(mk, uint32(k*unusualPageSize), unusualPageSize)
		return e
	})
	return out, err
}

// refreshUnusualMarket 未定位时冷启动定位；已定位时重取尾页（满页则继续向后）。
//
// 2026-12-11 盘中实测：gotdx 每分钟按测速把连接迁到更快的主站，而不同主站的列表内容相同、
// 同一秒内条目的先后顺序却不同（沪市 09:15:00 集合竞价那批第 5 条起就不一样），落后的主站还会少
// 最近十来秒。所以重取的页与已采内容对不上时按内容合并（并重取前一页修补页边界），不丢已采内容；
// 当前主站暂时比已采的短（尾页为空）时保留已采内容，连续 unusualShrinkRounds 轮仍为空才视为
// 列表被重置，丢弃本市场缓冲重新定位。
func (m *TDXMonitor) refreshUnusualMarket(ctx context.Context, mk uint8, st *unusualMarket) error {
	if !st.located {
		return m.locateUnusualTail(ctx, mk, st)
	}
	for k := max(st.tail, 0); ; k++ {
		p, err := m.fetchUnusualPage(ctx, mk, k, true)
		if err != nil {
			return err
		}
		old := st.pages[k]
		switch {
		case unusualPrefixMatch(old, p):
			if len(p) > 0 {
				st.pages[k] = p
				st.tail = k
			}
		case len(p) == 0:
			st.shrink++
			if st.shrink < unusualShrinkRounds {
				return nil
			}
			m.logf("tdx 异动 %s 列表连续 %d 轮比已采的短，视为重置并重新定位", unusualMarketLabel(mk), st.shrink)
			*st = *newUnusualMarket()
			return m.locateUnusualTail(ctx, mk, st)
		default:
			st.pages[k] = mergeUnusual(old, p)
			st.tail = k
			if k > 0 {
				if prev, err := m.fetchUnusualPage(ctx, mk, k-1, true); err == nil && len(prev) > 0 {
					st.pages[k-1] = mergeUnusual(st.pages[k-1], prev)
				}
			}
		}
		st.shrink = 0
		if len(p) < unusualPageSize {
			return nil
		}
	}
}

// mergeUnusual 以新取的页为准，补上旧页里有、新页里没有的条目（按内容计数，保留真实重复）。
func mergeUnusual(old, fresh []tdx.Unusual) []tdx.Unusual {
	seen := make(map[tdx.Unusual]int, len(fresh))
	for _, it := range fresh {
		seen[it]++
	}
	out := append(make([]tdx.Unusual, 0, len(fresh)+8), fresh...)
	for _, it := range old {
		if seen[it] > 0 {
			seen[it]--
			continue
		}
		out = append(out, it)
	}
	return out
}

// unusualPrefixMatch 报告新取的页是否以旧页内容为前缀（列表只追加时成立）。
func unusualPrefixMatch(old, fresh []tdx.Unusual) bool {
	if len(fresh) < len(old) {
		return false
	}
	for i := range old {
		if old[i] != fresh[i] {
			return false
		}
	}
	return true
}

// locateUnusualTail 冷启动定位列表尾页：按页号 1、2、4、8… 探测到空页，再在满页与空页之间二分。
// 每次都取满页，所以探到的页同时就是数据；遇到不足一页的页即为尾页。进度记在 st 中，失败后续探。
func (m *TDXMonitor) locateUnusualTail(ctx context.Context, mk uint8, st *unusualMarket) error {
	for probes := 0; ; probes++ {
		if st.probeHi >= 0 && st.probeHi-st.probeLo <= 1 {
			// probeLo 是最后一个满页（-1 表示列表为空）。
			st.located, st.tail = true, st.probeLo
			st.backfill = st.tail - 1
			return nil
		}
		if probes >= unusualColdProbeCap {
			return errUnusualProbeCap
		}
		k := st.probeK
		p, err := m.fetchUnusualPage(ctx, mk, k, false)
		if err != nil {
			return err
		}
		switch {
		case len(p) >= unusualPageSize:
			st.pages[k] = p
			st.probeLo = k
		case len(p) > 0:
			st.pages[k] = p
			st.located, st.tail = true, k
			st.backfill = k - 1
			return nil
		default:
			st.probeHi = k
		}
		if st.probeHi < 0 {
			st.probeK = k * 2
		} else {
			st.probeK = (st.probeLo + st.probeHi) / 2
		}
	}
}

// publishUnusual 重建两市合并视图并发布。round=true 表示一轮刷新结束，按 errs 更新 asOf / lastErr。
func (m *TDXMonitor) publishUnusual(markets map[uint8]*unusualMarket, errs []string, round, offWindow bool) {
	located := false
	var view []UnusualItem
	for _, mk := range unusualMarkets {
		st := markets[mk]
		if !st.located {
			continue
		}
		located = true
		floor := st.backfillFloor()
		keys := make([]int, 0, len(st.pages))
		for k := range st.pages {
			if k < floor {
				delete(st.pages, k)
				continue
			}
			keys = append(keys, k)
		}
		sort.Ints(keys)
		// 不同主站的页可能在页边界上重复同一条（同一秒内排序不同），按内容去重。
		dup := map[tdx.Unusual]bool{}
		for _, k := range keys {
			for i, it := range st.pages[k] {
				if !unusualStockCode(it.Code) || dup[it] {
					continue
				}
				dup[it] = true
				text, dir := UnusualText(it)
				view = append(view, UnusualItem{Unusual: it, Offset: uint32(k*unusualPageSize + i), Text: text, Dir: dir})
			}
		}
	}
	sort.SliceStable(view, func(i, j int) bool {
		if view[i].Time != view[j].Time {
			return view[i].Time > view[j].Time
		}
		if view[i].Market != view[j].Market {
			return view[i].Market > view[j].Market
		}
		return view[i].Offset > view[j].Offset
	})
	now := m.now()
	m.unusualMu.Lock()
	defer m.unusualMu.Unlock()
	if m.ustate.markets == nil || !sameMarkets(m.ustate.markets, markets) {
		return // 已被新的交易日替换
	}
	if located {
		m.ustate.view = view
		m.ustate.published = true
	}
	if round {
		if len(errs) == 0 {
			m.ustate.asOf = now
			m.ustate.lastErr = ""
			m.ustate.final = offWindow
		} else {
			m.ustate.lastErr = strings.Join(errs, "；")
			m.ustate.final = false
		}
	}
}

func sameMarkets(a, b map[uint8]*unusualMarket) bool {
	for _, mk := range unusualMarkets {
		if a[mk] != b[mk] {
			return false
		}
	}
	return true
}

// TDXUnusualResult 是盘中异动的读取结果（只读内存缓冲）。
//   - Warming：本交易日还没有数据，后台正在定位（ElapsedSec 为已用秒数）。
//   - Stale：最近一轮采集失败，返回的是 AsOf 时刻的旧数据，Reason 为原因原文。
//   - Available=false：从未取到数据且连续失败超过 1 分钟。
type TDXUnusualResult struct {
	Available  bool
	Warming    bool
	ElapsedSec int
	Stale      bool
	Reason     string
	AsOf       int64  // 最近一次成功采集（Unix 毫秒），0 表示尚无
	Day        string // 数据所属交易日
	Total      int    // 当日缓冲中的个股异动条数
	Items      []UnusualItem
}

// Unusual 读取盘中异动（时间倒序，截取 limit）。prefer 非空时与之相关的排在前面，
// 最多占 limit 的一半（其余仍按时间，保证全市场最新异动可见）；mineOnly 时只返回 prefer 中的。
// 首次调用会懒启动后台采集；尚无数据时最多等 1.5 秒。
func (m *TDXMonitor) Unusual(ctx context.Context, limit int, prefer map[string]bool, mineOnly bool) TDXUnusualResult {
	res, view := m.readUnusual(ctx)
	if view != nil {
		res.Items = pickUnusual(view, limit, prefer, mineOnly)
	}
	return res
}

// UnusualCount 是一只股票当日的盘中异动：总条数与最近一条。
type UnusualCount struct {
	N      int
	Latest UnusualItem
}

// UnusualByCode 按股票汇总当日全部异动，不截断条数（结果的 Items 为空）。首页“我的”用它：自选和持仓合起来常超过几百条，
// 先截断再数会让总数偏小、最近一条停在旧值。
func (m *TDXMonitor) UnusualByCode(ctx context.Context, codes map[string]bool) (TDXUnusualResult, map[string]UnusualCount) {
	res, view := m.readUnusual(ctx)
	return res, CountUnusual(view, codes)
}

// CountUnusual 汇总 codes 里每只股票的条数和最近一条；view 按时间倒序，同一秒的取排在前面的。
func CountUnusual(view []UnusualItem, codes map[string]bool) map[string]UnusualCount {
	out := map[string]UnusualCount{}
	for _, it := range view {
		if !codes[it.Code] {
			continue
		}
		c := out[it.Code]
		if c.N == 0 || it.Time > c.Latest.Time {
			c.Latest = it
		}
		c.N++
		out[it.Code] = c
	}
	return out
}

// readUnusual 读取采集状态和当日全部异动（只读，不要改）；还没有数据时第二个返回值为 nil。
func (m *TDXMonitor) readUnusual(ctx context.Context) (TDXUnusualResult, []UnusualItem) {
	if m.autoStart {
		m.StartUnusualCollector(context.Background())
	}
	m.unusualMu.Lock()
	published := m.ustate.published
	m.unusualMu.Unlock()
	if !published && m.warmWait > 0 {
		timer := time.NewTimer(m.warmWait)
		select {
		case <-m.warmCh:
		case <-ctx.Done():
		case <-timer.C:
		}
		timer.Stop()
	}
	m.unusualMu.Lock()
	s := m.ustate
	m.unusualMu.Unlock()
	res := TDXUnusualResult{Day: s.day, Total: len(s.view), Reason: s.lastErr}
	if !s.asOf.IsZero() {
		res.AsOf = s.asOf.UnixMilli()
	}
	if !s.published {
		elapsed := m.now().Sub(s.since)
		if s.since.IsZero() || elapsed < 0 {
			elapsed = 0
		}
		if s.lastErr != "" && elapsed >= unusualFailAfter {
			return res, nil
		}
		res.Available, res.Warming, res.ElapsedSec = true, true, int(elapsed/time.Second)
		return res, nil
	}
	res.Available = true
	res.Stale = s.lastErr != ""
	if s.view == nil {
		return res, []UnusualItem{}
	}
	return res, s.view
}

// pickUnusual 按偏好挑选：相关的在前（最多占一半，mineOnly 时不限），其余按时间倒序补足。
func pickUnusual(view []UnusualItem, limit int, prefer map[string]bool, mineOnly bool) []UnusualItem {
	if limit <= 0 || limit > len(view) {
		limit = len(view)
	}
	out := make([]UnusualItem, 0, limit)
	if len(prefer) == 0 {
		if mineOnly {
			return out
		}
		return append(out, view[:limit]...)
	}
	mineCap := (limit + 1) / 2
	if mineOnly {
		mineCap = limit
	}
	picked := make([]bool, len(view))
	for i, it := range view {
		if len(out) >= mineCap {
			break
		}
		if prefer[it.Code] {
			out = append(out, it)
			picked[i] = true
		}
	}
	if mineOnly {
		return out
	}
	for i, it := range view {
		if len(out) >= limit {
			break
		}
		if !picked[i] {
			out = append(out, it)
		}
	}
	return out
}

// unusualStockCode 报告 code 是否为 A 股个股代码（RV1）。
// 异动协议会混入通达信板块/指数代码（如 880099、881130、399001）：它们没有证券名称，
// 前端会链接到无效个股页。个股范围依据：沪市主板 60、科创板 68；深市主板 00、创业板 30；
// 北交所 4/8/92 开头（43/83/87/88/920），其中 880/881 为通达信板块指数、399 为深市指数系列，剔除。
// B 股（900/200）、ETF/LOF（5x/15x/16x）等不是个股，同样不保留。
func unusualStockCode(code string) bool {
	if len(code) != 6 {
		return false
	}
	for _, r := range code {
		if r < '0' || r > '9' {
			return false
		}
	}
	if strings.HasPrefix(code, "880") || strings.HasPrefix(code, "881") || strings.HasPrefix(code, "399") {
		return false
	}
	switch {
	case strings.HasPrefix(code, "60"), strings.HasPrefix(code, "68"),
		strings.HasPrefix(code, "00"), strings.HasPrefix(code, "30"),
		strings.HasPrefix(code, "4"), strings.HasPrefix(code, "8"), strings.HasPrefix(code, "92"):
		return true
	}
	return false
}
