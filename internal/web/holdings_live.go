package web

import (
	"context"
	"crypto/sha256"
	"fmt"
	"log"
	"math"
	"net/http"
	"strings"
	"sync"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/quote"
	"market-thermometer/internal/sim"
	"market-thermometer/internal/store"
)

// v7 W6（方案 5.1、D2）：持仓估值的共享算法。今日页“我的今天”的持仓盈亏和持仓页的盘中估值调同一份，
// 只在这里决定“一只持仓按什么价估值”；合计怎么算（缺报价时整组不出数，还是只含取到的部分）由调用方决定。

// holdingMark 是一只证券用于估值的价格。
type holdingMark struct {
	Price    float64 // 估值价；取不到为 0
	PreClose float64 // 昨收；取不到为 0
	Time     string  // 行情时间（北京时间 YYYY-MM-DD HH:MM:SS）；报价待核时为空
	Day      string  // 行情所属的交易日（YYYY-MM-DD），涨跌停按这一天的规则判断
	// Suspect：报价待核（行情源价格不可信）。Price、PreClose 都是本地收盘，只够按收盘估市值，今日盈亏为 0；
	// 页面不显示现价与涨跌。
	Suspect bool
}

// holdingRefMaxAge：本地日线最后一根离今天超过这么多天（长期停牌、数据没同步）就不拿它核对实时价，与行情引擎的护栏一致。
const holdingRefMaxAge = 15 * 24 * time.Hour

// holdingRef 是核对实时价用的本地参考：最近收盘（不复权）、它之后到今天缺的交易日数与这只证券的涨跌幅限制。
// Close 为 0 表示不核对。
type holdingRef struct {
	Close     float64
	Lag       int
	uncertain bool
	Limit     float64
}

// holdingRefFor 返回一只证券的核对参考：没有日线或太旧时 Close 为 0（不核对，上市头几天的新股因此不会被误拦）。
// 落后天数与涨跌幅限制与行情引擎的护栏同一套（quote.MissingSessions、quote.DailyLimit），本地日线晚同步几天的连板股不会被误拦。
func holdingRefFor(kind, code string, close float64, date string, now time.Time, cal store.TradingCalendar) holdingRef {
	at, err := time.ParseInLocation(time.DateOnly, date, ds.Shanghai)
	if !(close > 0) || err != nil || now.Sub(at) > holdingRefMaxAge {
		return holdingRef{}
	}
	ref := holdingRef{Close: close}
	// 日历缺失的工作日可能是临时休市，不能据此认定日线落后，也不能断言除权。
	ref.Lag = quote.MissingSessions(date, now, func(day time.Time) bool {
		if open, known := cal[day.Format(time.DateOnly)]; known {
			return open
		}
		if day.Weekday() != time.Saturday && day.Weekday() != time.Sunday {
			ref.uncertain = true
		}
		return cal.Open(day)
	})
	if k, ok := quote.ParseKey(kind, code); ok {
		ref.Limit = quote.DailyLimit(k.Market(), k.Symbol())
	}
	return ref
}

// ref 是“我的今天”核对实时价用的本地参考：closes 前复权到最后一根，最后一个就是最后一根的不复权收盘。
func (b mydayBase) ref(code string, now time.Time, cal store.TradingCalendar) holdingRef {
	if len(b.closes) == 0 {
		return holdingRef{}
	}
	return holdingRefFor(b.kind, code, b.closes[len(b.closes)-1], b.lastDay, now, cal)
}

// markHolding 按“实时报价 → 报价待核 → 全市场扫描”的顺序取一只证券的估值价。
// q、quoted 是实时报价（quoted=false 表示这只没取到），snap 是最近一轮全市场扫描（可为 nil），
// ref 是本地参考（holdingRefFor，Close 为 0 时不核对）。
//
// 护栏（方案 5.1 第 3 条）：行情引擎已经把错价标成待核；这里对所有来源（含没开引擎时的腾讯直取与全市场扫描）
// 再用 H1 的 quote.SanePriceAged 核对一次，不另写一套阈值。核对不过的按报价待核处理，估值价退回本地收盘。
func markHolding(q LiveQuote, quoted bool, snap *job.HomeMarketSnapshot, code string, ref holdingRef) holdingMark {
	m := holdingMark{}
	switch {
	case quoted && q.Price > 0:
		m = holdingMark{Price: q.Price, PreClose: q.PreClose, Time: q.Time, Day: q.Date}
	case quoted && q.Suspect && q.PreClose > 0:
		return holdingMark{Price: q.PreClose, PreClose: q.PreClose, Suspect: true}
	case snap != nil:
		if hs, ok := snap.Stocks[code]; ok && hs.Price > 0 {
			m = holdingMark{Price: hs.Price, PreClose: hs.PreClose, Time: snap.AsOf.In(ds.Shanghai).Format("2006-01-02 15:04:05"), Day: snap.QuoteDay}
		}
	}
	if m.Price > 0 && ref.Close > 0 {
		if fine, _ := quote.SanePriceAged(m.Price, m.PreClose, ref.Close, ref.Lag, ref.Limit); !fine {
			return holdingMark{Price: ref.Close, PreClose: ref.Close, Suspect: true}
		}
	}
	return m
}

// amounts 返回 qty 股（份）按这个价的市值、今日盈亏（数量 ×（现价 − 昨收））与按昨收的市值；现价或昨收缺一个时 ok=false。
func (m holdingMark) amounts(qty float64) (value, dayPnL, prevValue float64, ok bool) {
	if !(m.Price > 0) || !(m.PreClose > 0) {
		return 0, 0, 0, false
	}
	return qty * m.Price, qty * (m.Price - m.PreClose), qty * m.PreClose, true
}

// ---- GET /api/sim/accounts/{id}/live：持仓页盘中估值（方案 5.1）----
//
// 只读：账户用 job.PreviewSim 在内存里回放（不写撮合结果），不改 GET /api/sim/accounts/{id}、撮合、净值与风控。
// 交易时段（即将开盘、交易中、午间休市、收盘竞价）按实时价估市值、今日盈亏和总资产（estimated=true）；
// 其余时段 estimated=false。可卖数量与下一个成交日任何时段都给。
//
// v9 L13-A（v7 终审 P2-19）：交易日收盘后到零点也给当天的金额（basis=close / daily）。模拟盘回放只到昨天（docs/sim.md “撮合截止”），
// 当天日线入库后账户视图仍停在上一个交易日，所以这一段不能退回账户视图，要在这里算：当天日线已入库的持仓按日线收盘价，
// 还没入库的按 15:00 的收盘报价，逐只切换；停牌、除权日、报价待核的处理与盘中同一套（atCloseReason）。
// 盘前、集合竞价与休市日金额为空，页面显示账户视图的收盘口径。

type holdingsLiveRow struct {
	Code string  `json:"code"`
	Kind string  `json:"kind"`
	Name string  `json:"name"`
	Qty  float64 `json:"qty"`
	// Sellable：现在能提交卖出的数量 = 持仓 − 这只证券待成交的卖出（与提交时 sim.Checkers 同口径）。
	// 回放只到昨天，当日买入要到下一个交易日收盘才成交，所以 T+1 锁定的数量恒为 0。
	Sellable  float64  `json:"sellable"`
	Close     float64  `json:"close"`     // 本地最近收盘（收盘口径的现价）
	CloseDate string   `json:"closeDate"` // 这个收盘价的日期
	Price     *float64 `json:"price"`     // 实时价；没有可用的实时价（见 Reason）时为空
	PreClose  *float64 `json:"preClose"`
	Pct       *float64 `json:"pct"`    // 今日涨跌（小数）
	Value     *float64 `json:"value"`  // 市值：quoted 时按实时价，否则按本地收盘（Close）
	DayPnL    *float64 `json:"dayPnL"` // 数量 ×（现价 − 昨收）；按收盘价计的行为空（合计里记 0）
	PnL       *float64 `json:"pnl"`    // 浮动盈亏 = 市值 − 成本
	PnLPct    *float64 `json:"pnlPct"`
	Quoted    bool     `json:"quoted"`
	Suspect   bool     `json:"suspect,omitempty"` // 报价待核（护栏拦下），按 quoted=false 处理
	// Reason：quoted=false 时为什么按收盘价计：missing 暂无报价 | stale 跨日 | suspect 报价待核 | halted 停牌 | exrights 今日除权。
	Reason    string `json:"reason,omitempty"`
	QuoteTime string `json:"quoteTime,omitempty"`
	// Daily：price 是已入库的当天日线收盘价（收盘后日线同步到这一只了），不是报价。
	Daily bool `json:"daily,omitempty"`
	// NoTrade：当天还没有成交，price 就是昨收（同今日页）；页面涨跌写“无成交”，不写 0.00%。
	NoTrade bool `json:"noTrade,omitempty"`
}

// 金额的口径（holdingsLiveResponse.Basis）。
const (
	liveBasisLive  = "live"  // 交易时段：实时价估算
	liveBasisClose = "close" // 收盘后、当天日线还没到齐：15:00 的收盘报价
	liveBasisDaily = "daily" // 收盘后、当天日线已入库
)

// 账户详情与盘中估值来自独立请求，只有同一回放版本才能拼在一起。
func replayVersion(v *job.SimView) string {
	h := sha256.New()
	fmt.Fprintf(h, "%d/%s/%s/%g/%v/%s", v.Account.ID, v.Cutoff, v.State.AsOf, v.State.Cash, v.State.Positions, simOrdersPrint(v.Orders))
	return fmt.Sprintf("%x", h.Sum(nil))
}

type holdingsLiveResponse struct {
	ReplayVersion string `json:"replayVersion"`
	AsOf          string `json:"asOf"`
	Phase         string `json:"phase"` // 与 GET /api/market/status 同一套：holiday|pre|auction|preopen|open|lunch|closing|closed
	PhaseLabel    string `json:"phaseLabel"`
	// Estimated：金额按实时价估算（交易时段；15:00 刚过、收盘价还没出来的几秒也算）。
	Estimated bool `json:"estimated"`
	// Basis：金额的口径 live | close | daily；为空时没有金额，页面显示账户视图的收盘口径。Day 是金额所属的日期。
	Basis string  `json:"basis,omitempty"`
	Day   string  `json:"day,omitempty"`
	Cash  float64 `json:"cash"`
	// Equity：现金 + 持仓市值。取到实时价的按实时价，其余按本地收盘价计入。缺报或报价跨日时，日盈亏合计和涨跌幅留空。
	Equity    *float64          `json:"equity"`
	Value     *float64          `json:"value"`
	DayPnL    *float64          `json:"dayPnL"`
	DayPnLPct *float64          `json:"dayPnLPct"` // 今日盈亏 ÷ 这些持仓按昨收的市值
	PnL       *float64          `json:"pnl"`
	PnLPct    *float64          `json:"pnlPct"`
	Rows      []holdingsLiveRow `json:"rows"`
	Missing   int               `json:"missing"`           // 取不到报价的持仓数（按收盘价计入）
	Suspect   []string          `json:"suspect"`           // 被护栏拦下的代码（按收盘价计入）
	Waiting   int               `json:"waiting,omitempty"` // 报价缺失或还停在其他交易日的持仓数
	AtClose   int               `json:"atClose"`           // 按收盘价计的持仓数（暂无报价、报价待核、停牌、今日除权）
	CloseDate string            `json:"closeDate"`
	// NextMatchDate：现在提交的委托在哪一天按收盘价成交（今天之后的第一个交易日，按交易日历）。
	NextMatchDate string `json:"nextMatchDate"`
	Note          string `json:"note,omitempty"`
}

// simLiveBase 是一个账户回放结果的缓存：委托指纹或日期变了就重算。
type simLiveBase struct {
	fp   string
	day  string
	at   time.Time
	view *job.SimView
}

// simLiveMaxAge：同一组委托的回放结果最多复用这么久（每日同步写入新日线时整组作废，见 invalidateBase）。
const simLiveMaxAge = 2 * time.Minute

// estimatedPhases：按实时价估算的时段。集合竞价（09:15–09:25）的价格还在变、可撤单，不算；09:25 撮合后到收盘算。
var estimatedPhases = map[string]bool{"preopen": true, "open": true, "lunch": true, "closing": true}

// closeQuoteSettled 报告收盘报价是否已定格：行情引擎 15:05 之后才停止更新，这之后取到的就是收盘价；
// 15:00–15:05 之间要每只报价的时间都到了 15:00（收盘竞价的成交价可能晚几秒才出来）。times 为 YYYY-MM-DD HH:MM:SS，空的不看。
func closeQuoteSettled(now time.Time, times []string) bool {
	local := now.In(ds.Shanghai)
	if minuteOfDay(local) > 15*60+5 {
		return true
	}
	for _, t := range times {
		if len(t) >= 19 && t[11:19] < "15:00:00" {
			return false
		}
	}
	return true
}

// dailyMark 返回一只持仓按已入库的当天日线收盘价的估值价；15:30 定稿之前、当天没有日线（停牌、还没同步到）时 ok=false。
// preClose 是当天报价给的昨收（报价可信时才传，否则传 0）：优先用它，与入库之前同一个数，切换时今日盈亏不变；
// 没有时用前一根收盘 ÷ 除权乘数。
func (s *Server) dailyMark(ctx context.Context, code string, preClose float64, now time.Time) (holdingMark, bool) {
	today := now.In(ds.Shanghai).Format(time.DateOnly)
	if ds.LatestFinalDate(now) != today {
		return holdingMark{}, false
	}
	bars, err := s.store.StockBars(ctx, code, now.In(ds.Shanghai).AddDate(0, 0, -30).Format(time.DateOnly))
	if err != nil || len(bars) == 0 {
		return holdingMark{}, false
	}
	last := bars[len(bars)-1]
	if last.Date != today || !(last.Close > 0) {
		return holdingMark{}, false
	}
	if !(preClose > 0) && len(bars) > 1 {
		preClose = bars[len(bars)-2].Close
		if last.Mult > 0 {
			preClose /= last.Mult
		}
	}
	return holdingMark{Price: last.Close, PreClose: preClose, Day: today, Time: today + " 15:00:00"}, true
}

// simOrdersPrint 是一个账户全部委托的指纹（编号、状态、数量），任何提交、撤单、撮合都会改变它。
func simOrdersPrint(orders []sim.Order) string {
	var b strings.Builder
	for _, o := range orders {
		fmt.Fprintf(&b, "%d:%s:%g;", o.ID, o.Status, o.Qty)
	}
	return b.String()
}

// simLiveView 回放账户（只读），同一组委托在 simLiveMaxAge 内复用。
func (s *Server) simLiveView(ctx context.Context, id int64, now time.Time) (*job.SimView, error) {
	orders, err := s.store.SimOrders(ctx, id)
	if err != nil {
		return nil, err
	}
	fp := simOrdersPrint(orders)
	day := now.In(ds.Shanghai).Format(time.DateOnly)
	c := &s.home.myday
	c.mu.Lock()
	if b, ok := c.sims[id]; ok && b.fp == fp && b.day == day && now.Sub(b.at) < simLiveMaxAge {
		c.mu.Unlock()
		return b.view, nil
	}
	c.mu.Unlock()
	v, err := job.PreviewSim(ctx, s.store, s.hub, market.CN, id, now)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	if c.sims == nil {
		c.sims = map[int64]simLiveBase{}
	}
	c.sims[id] = simLiveBase{fp: fp, day: day, at: now, view: v}
	c.mu.Unlock()
	return v, nil
}

// cnTradingDay 判断某天是不是 A 股交易日（周末一律不是；日历读失败按工作日处理，与顶栏市场状态一致）。
func (s *Server) cnTradingDay(ctx context.Context, date string) bool {
	d, err := time.Parse(time.DateOnly, date)
	if err != nil || d.Weekday() == time.Saturday || d.Weekday() == time.Sunday {
		return false
	}
	open, err := s.store.IsTradingDay(ctx, date)
	return open || err != nil
}

// nextMatchDate 返回现在提交的模拟委托的成交日：严格晚于今天（北京时间）的第一个交易日。
// 撮合条件是“提交日 < 撮合日”，所以不分盘中盘后：周五 10:00 和 16:00 提交都在下周一（若是交易日）收盘成交。
func nextMatchDate(now time.Time, isOpen func(date string) bool) string {
	d := now.In(ds.Shanghai)
	for range 40 {
		d = d.AddDate(0, 0, 1)
		if date := d.Format(time.DateOnly); isOpen(date) {
			return date
		}
	}
	return ""
}

// todaySnapshot 只在全市场扫描是今天的时才拿它兜底：开盘初某只没取到实时价时，不能拿上一交易日的扫描价
// 把昨天的涨跌算成“今日盈亏”。
func todaySnapshot(snap *job.HomeMarketSnapshot, today string) *job.HomeMarketSnapshot {
	if snap == nil || snap.Day != today || snap.QuoteDay != "" && snap.QuoteDay != today {
		return nil
	}
	return snap
}

// exRightsDrop：行情源给的昨收比本地最近收盘（且本地日线不落后）低这么多，就认为今天除权除息。
// 模拟盘把分红送转都折成持股数（相当于红利再投资），回放只到昨天，今天的持股数还是除权前的，按除权后的价算市值会偏低；
// 这种持仓当天按收盘价计、不算今日盈亏，收盘同步后恢复。0.5% 以下的小额派息忽略（市值偏低不到 0.5%）。
const exRightsDrop = 0.995

// atCloseReason 判断一只持仓这一刻有没有可用的实时价；没有时返回按收盘价计的原因：
// suspect 报价待核、halted 停牌、stale 报价日期不符、missing 暂无报价、exrights 今日除权。有可用实时价时返回 ""。
func atCloseReason(mark holdingMark, q LiveQuote, quoted bool, ref holdingRef, today string) string {
	switch {
	case quoted && q.Halted:
		return "halted"
	case mark.Day != "" && mark.Day != today || quoted && q.Date != "" && q.Date != today:
		return "stale"
	case mark.Suspect:
		return "suspect"
	case !(mark.Price > 0) || !(mark.PreClose > 0) || mark.Day == "" && q.Date == "":
		return "missing"
	case ref.Close > 0 && mark.PreClose < ref.Close*exRightsDrop:
		if ref.uncertain {
			return "suspect"
		}
		if ref.Lag == 0 {
			return "exrights"
		}
	}
	return ""
}

// dailyMarkSane：入库的当天收盘价同样过一次护栏（与报价同一套），离谱时不用它，仍按报价那一侧处理。
func dailyMarkSane(m holdingMark, ref holdingRef) bool {
	if !(ref.Close > 0) {
		return true
	}
	ok, _ := quote.SanePriceAged(m.Price, m.PreClose, ref.Close, ref.Lag, ref.Limit)
	return ok
}

// minuteOfDay 是北京时间当天的分钟数。
func minuteOfDay(t time.Time) int {
	l := t.In(ds.Shanghai)
	return l.Hour()*60 + l.Minute()
}

var simLiveErrLog struct {
	mu sync.Mutex
	at time.Time
}

// logSimLiveQuoteErr 记下取实时报价失败的原文（每分钟最多一行；交易时段页面每 5 秒轮询一次，不刷屏）。
func logSimLiveQuoteErr(err error, now time.Time) {
	simLiveErrLog.mu.Lock()
	defer simLiveErrLog.mu.Unlock()
	if now.Sub(simLiveErrLog.at) < time.Minute && now.After(simLiveErrLog.at) {
		return
	}
	simLiveErrLog.at = now
	log.Printf("持仓页盘中估值：%v", err)
}

// simLive GET /api/sim/accounts/{id}/live
func (s *Server) simLive(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		writeErr(w, http.StatusNotFound, "账户不存在")
		return
	}
	resp, err := s.loadSimLive(r.Context(), id)
	if s.simErr(w, err) {
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// 同一轮持仓只认一个交易日。盘前和休市时今日页保留上个交易日的日期，持仓页直接显示回放收盘。
type holdingSession struct {
	now        time.Time
	day        string
	afterClose bool
	snap       *job.HomeMarketSnapshot
	cal        store.TradingCalendar
}

func (s *Server) holdingSession(ctx context.Context, now time.Time, phase string, snap *job.HomeMarketSnapshot) holdingSession {
	day := now.In(ds.Shanghai).Format(time.DateOnly)
	if phase != "closed" && !estimatedPhases[phase] {
		day, _ = s.store.PrevTradingDay(ctx, day)
	}
	snap = todaySnapshot(snap, day)
	if snap != nil && (s.snapQuoteDay(snap) != day || phase == "closed" && minuteOfDay(snap.AsOf) < 15*60) {
		snap = nil
	}
	from := now.In(ds.Shanghai).Add(-holdingRefMaxAge).Format(time.DateOnly)
	cal, _ := s.store.ConfirmedCalendar(ctx, from, day)
	return holdingSession{now, day, phase == "closed", snap, cal}
}

// 停牌、除权和报价待核按回放收盘估值，不参与日盈亏。缺报或跨日时整组等待。
func holdingWaiting(reason string) bool {
	return reason == "missing" || reason == "stale"
}

// holdingPrice 同时供持仓页、今日页和推送使用。核对基准取模拟回放的收盘，不能用今天刚入库的价格代替昨收。
func (s *Server) holdingPrice(ctx context.Context, session holdingSession, m mydaySec, q LiveQuote, quoted bool) (mark holdingMark, reason string, daily bool) {
	ref := holdingRefFor(m.Kind, m.Code, m.Close, m.CloseDate, session.now, session.cal)
	if q.Date == "" && len(q.Time) >= 10 {
		q.Date = q.Time[:10]
	}
	mark = markHolding(q, quoted, session.snap, m.Code, ref)
	if session.afterClose {
		pre := 0.0
		if quoted && !mark.Suspect && q.Date == session.day {
			pre = q.PreClose
		}
		if bar, ok := s.dailyMark(ctx, m.Code, pre, session.now); ok && dailyMarkSane(bar, ref) {
			mark, q, quoted, daily = bar, LiveQuote{}, false, true
		}
	}
	if mark.Day == "" {
		mark.Day = q.Date
		if session.snap != nil && mark.Time != "" && mark.Day == "" {
			mark.Day = session.day
		}
	}
	if mark.Day != "" && !strings.HasPrefix(mark.Time, mark.Day) {
		mark.Time = mark.Day
	}
	if session.day != "" && session.day == m.CloseDate && m.Close > 0 {
		// 回放已到报价日，现有股数已折算，不能再把当日收盘当作除权前的昨收。
		ref.Close = 0
		if mark.Price > 0 {
			mark.Price = m.Close
		}
	}
	reason = atCloseReason(mark, q, quoted, ref, session.day)
	return mark, reason, daily
}

func (s *Server) loadSimLive(ctx context.Context, id int64) (*holdingsLiveResponse, error) {
	now := s.now()
	local := now.In(ds.Shanghai)
	v, err := s.simLiveView(ctx, id, now)
	if err != nil {
		return nil, err
	}
	isOpen := func(date string) bool { return s.cnTradingDay(ctx, date) }
	st := marketPhase(now, isOpen(local.Format(time.DateOnly)))
	resp := &holdingsLiveResponse{
		ReplayVersion: replayVersion(v),
		AsOf:          local.Format(time.RFC3339), Phase: st.Phase, PhaseLabel: st.Label, Estimated: estimatedPhases[st.Phase],
		Cash: v.State.Cash, Rows: []holdingsLiveRow{}, Suspect: []string{}, NextMatchDate: nextMatchDate(now, isOpen),
	}
	pendingSell := map[string]float64{}
	for _, o := range v.Orders {
		if o.Status == sim.StatusPending && o.Side == sim.Sell {
			pendingSell[o.Code] += o.Qty
		}
	}
	var secs []store.Security
	for _, p := range v.State.Positions {
		if p.Qty <= 0 {
			continue
		}
		resp.Rows = append(resp.Rows, holdingsLiveRow{Code: p.Code, Kind: p.Kind, Name: v.Names[p.Code], Qty: p.Qty,
			Sellable: math.Max(0, p.Qty-pendingSell[p.Code]), Close: p.Price, CloseDate: p.PriceDate})
		secs = append(secs, store.Security{Kind: p.Kind, Code: p.Code})
		if p.PriceDate > resp.CloseDate {
			resp.CloseDate = p.PriceDate
		}
	}
	afterClose := st.Phase == "closed"
	if !resp.Estimated && !afterClose {
		return resp, nil
	}
	quotes, qerr := s.liveQuotesFor(ctx, secs)
	today := local.Format(time.DateOnly)
	session := s.holdingSession(ctx, now, st.Phase, s.home.market.Status().Snapshot)
	cost := map[string]float64{}
	for _, p := range v.State.Positions {
		cost[p.Code] = p.Cost
	}
	var value, dayPnL, prevValue, pnl, costSum float64
	quotedRows, dailyRows := 0, 0
	var quoteTimes []string
	for i := range resp.Rows {
		row := &resp.Rows[i]
		q, quoted := quotes[row.Kind+":"+row.Code]
		sec := mydaySec{Kind: row.Kind, Code: row.Code, Close: row.Close, CloseDate: row.CloseDate}
		mark, reason, daily := s.holdingPrice(ctx, session, sec, q, quoted)
		row.Daily = daily
		c := cost[row.Code]
		if reason != "" {
			// 没有可用的实时价：按本地收盘价计入市值和总资产，不参加日盈亏计算。
			row.Reason, row.Daily = reason, false
			if holdingWaiting(reason) {
				resp.Waiting++
			}
			switch reason {
			case "suspect":
				row.Suspect = true
				resp.Suspect = append(resp.Suspect, row.Code)
			case "missing":
				resp.Missing++
			}
			resp.AtClose++
			if row.Close > 0 {
				val := row.Qty * row.Close
				row.Value, row.PnL = floatPtr(val), floatPtr(val-c)
				if c > 0 {
					row.PnLPct = floatPtr((val - c) / c)
				}
				value, pnl, costSum = value+val, pnl+val-c, costSum+c
			}
			continue
		}
		val, d, pv, _ := mark.amounts(row.Qty)
		row.Quoted, row.QuoteTime, row.NoTrade = true, mark.Time, !daily && quoted && noTradeQuote(q)
		row.Price, row.PreClose, row.Pct = floatPtr(mark.Price), floatPtr(mark.PreClose), floatPtr(mark.Price/mark.PreClose-1)
		row.Value, row.DayPnL, row.PnL = floatPtr(val), floatPtr(d), floatPtr(val-c)
		if c > 0 {
			row.PnLPct = floatPtr((val - c) / c)
		}
		value, dayPnL, prevValue, pnl, costSum = value+val, dayPnL+d, prevValue+pv, pnl+val-c, costSum+c
		quotedRows++
		if row.Daily {
			dailyRows++
		} else {
			quoteTimes = append(quoteTimes, mark.Time)
		}
	}
	if qerr != nil {
		logSimLiveQuoteErr(qerr, now)
	}
	if len(resp.Rows) > 0 && quotedRows == 0 {
		// 一只都没取到：不出盘中合计，页面整体显示收盘口径。原始错误只进日志，不显示在页面上（Fable 评审 #153 第 2 条）
		resp.Note = "实时报价暂时取不到，金额按收盘口径显示"
		if afterClose {
			resp.Note = "今天的收盘报价暂时取不到，金额按上一个收盘价显示"
		}
		for i := range resp.Rows {
			resp.Rows[i].Value, resp.Rows[i].PnL, resp.Rows[i].PnLPct = nil, nil, nil
		}
		return resp, nil
	}
	resp.Day = today
	switch {
	case !afterClose:
		resp.Basis = liveBasisLive
	case dailyRows == quotedRows && dailyRows > 0:
		resp.Basis = liveBasisDaily
	case closeQuoteSettled(now, quoteTimes):
		resp.Basis = liveBasisClose
	default:
		resp.Basis, resp.Estimated = liveBasisLive, true
	}
	resp.Value, resp.DayPnL, resp.PnL = floatPtr(value), floatPtr(dayPnL), floatPtr(pnl)
	resp.Equity = floatPtr(v.State.Cash + value)
	if prevValue > 0 {
		resp.DayPnLPct = floatPtr(dayPnL / prevValue)
	}
	if resp.Waiting > 0 {
		resp.DayPnL, resp.DayPnLPct = nil, nil
	}
	if costSum > 0 {
		resp.PnLPct = floatPtr(pnl / costSum)
	}
	return resp, nil
}
