package web

import (
	"context"
	"log"
	"math"
	"net/http"
	"strconv"
	"sync"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/quote"
)

// V8 首页“今日”（方案第 7 节）：
//   - GET /api/home/market        市场一行带：6 个指数、沪深成交额（较上一交易日同时）、涨平跌家数、涨停跌停与炸板
//   - GET /api/market/industry-heat 行业热力（通达信行业 × 成分股成交额与涨跌）
//   - GET /api/home/my-day        我的今天（自选与持仓里今天有情况的股票，每只一行写清原因）
//   - GET /api/home/watchworthy   值得关注（自选之外、按同类信号历史战绩排序的候选）
//   - SSE home：指数报价（交易时段 3 秒）+ 每轮全市场扫描后的家数与成交额；myday：我的股票的报价（3 秒）与“原因有变化”通知。
// 数据不全时一律返回 sufficient=false 与白话原因，不用 0 冒充。

type homeState struct {
	market   *job.HomeMarket
	loopOnce sync.Once
	myday    mydayCache
	speeds   map[quote.Key]speedSeries // homeLoop 独占，按当前名单替换
	prevAmt  prevAmountCache
	// dailyMin 替换“本地日线够不够代表全市场”的只数门槛（只给测试用）；0 表示按 dailyAmountNeed 计算。
	dailyMin int
	brief    todayBriefSchedule
	// quotes 批量取腾讯报价；为 nil 时用 s.intraday（测试注入假实现，不联网）。
	quotes func(ctx context.Context, items []keyedQuote, now time.Time) (map[string]LiveQuote, error)
}

func (s *Server) fetchKeyed(ctx context.Context, items []keyedQuote, now time.Time) (map[string]LiveQuote, error) {
	if s.home.quotes != nil {
		return s.home.quotes(ctx, items, now)
	}
	if s.quoteEngine != nil {
		return s.engineKeyed(ctx, items, now)
	}
	return s.intraday.fetchTencentKeyed(ctx, items, now)
}

// initHome 把全市场扫描接到推送上（每轮扫描完向 home 主题推一次家数与成交额）。
func (s *Server) initHome() {
	s.home.market.OnSnapshot(func(snap *job.HomeMarketSnapshot) {
		if s.liveQuotes.HasSubscribers("home") {
			s.liveQuotes.Publish("home", job.LiveEvent{Type: "home_breadth", Data: s.homeBreadthView(snap)})
		}
		s.home.myday.invalidateQuotes()
	})
}

// RunHome 在启用定时任务时由 serve 启动：全市场扫描与首页推送循环随服务常驻。
func (s *Server) RunHome(ctx context.Context) {
	s.home.loopOnce.Do(func() { s.goBackground(s.homeLoop) })
	s.home.market.Run(ctx)
}

// startHome 懒启动扫描与推送（未启用定时任务时由首页的第一次请求或订阅触发）。
func (s *Server) startHome() {
	s.home.market.Start(s.goBackground)
	s.home.loopOnce.Do(func() { s.goBackground(s.homeLoop) })
}

// homeLoop 每 3 秒检查一次：有人订阅 home 时推指数报价，有人订阅 myday 时推我的股票报价；
// 非交易时段指数与报价每分钟最多刷新一次（盘前、盘后数字不会变）。
func (s *Server) homeLoop(ctx context.Context) {
	tick := time.NewTicker(3 * time.Second)
	defer tick.Stop()
	var lastIdx, lastMine time.Time
	var lastSig string
	var lastSigAt time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		now := s.now()
		live := isCNTradingSession(now)
		every := time.Minute
		if live {
			every = 3 * time.Second
		}
		if s.liveQuotes.HasSubscribers("home") && now.Sub(lastIdx) >= every {
			lastIdx = now
			indices, at, errText := s.indexQuotes(ctx, every-time.Second)
			s.liveQuotes.Publish("home", job.LiveEvent{Type: "home_indices", Data: map[string]any{
				"indices": indices, "asOf": rfc3339OrEmpty(at), "error": errText,
			}})
		}
		// v4 P8：今日一句话按时段在后台预生成（配置了模型才调；每个时段点最多排队一次），用户打开首页时直接读缓存。
		s.pregenTodayBrief(now)
		if !s.liveQuotes.HasSubscribers("myday") {
			s.home.speeds = nil
			continue
		}
		if now.Sub(lastMine) >= every {
			lastMine = now
			if rows := s.mydayQuotes(ctx); rows != nil {
				s.liveQuotes.Publish("myday", job.LiveEvent{Type: "myday_quotes", Data: map[string]any{"items": rows, "asOf": now.Format(time.RFC3339)}})
			}
		}
		// 原因（异动、资讯、告警）有变化时通知前端重新取“我的今天”：盘中 20 秒查一次，盘外 2 分钟。
		sigEvery := 2 * time.Minute
		if live {
			sigEvery = 20 * time.Second
		}
		if now.Sub(lastSigAt) >= sigEvery {
			lastSigAt = now
			sig := s.mydaySignature(ctx)
			if lastSig != "" && sig != lastSig {
				s.home.myday.invalidate()
				s.liveQuotes.Publish("myday", job.LiveEvent{Type: "myday_changed", Data: map[string]any{"at": now.Format(time.RFC3339)}})
			}
			lastSig = sig
		}
	}
}

func rfc3339OrEmpty(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.In(ds.Shanghai).Format(time.RFC3339)
}

// homeAmount 是沪深成交额与上一交易日的对比。今日页指数带、今日速览、云图左栏与云图一句话、AI 首页解读共用这一份，
// 口径只有一种（v5：以前指数带与今日速览各取各的，休市日一个写“放量 +36.3%”、一个写“全天放量 0.00%”）：
//   - 盘中（Comparable）：今天截至扫描时刻 ÷ 上一交易日同一时刻；
//   - 收盘后与休市日（Final）：数据所属交易日全天 ÷ 它的上一交易日全天（周六看周五较周四）；
//   - 盘中没有可比曲线时只给上一交易日全天（PrevTotal），不拿半天和全天比放量缩量。
//
// 上一交易日优先用分钟成交曲线，曲线不是“数据日的上一交易日”时用本地日线兜底（Daily）。
type homeAmount struct {
	Today      float64
	DataDay    string // 快照数据所属的交易日（休市日是此前最近一个交易日）
	PrevDay    string
	PrevTotal  float64
	PrevSame   float64
	Comparable bool
	Final      bool
	Daily      bool
	// Filling（v9 L13-C）：上一交易日只有本地日线可用，但只数还不够代表全市场（新装后全市场日线要补几个小时）。
	// 这时不给上一交易日的成交额，也不比放量缩量；DailyStocks、DailyNeed 是现有只数与门槛。
	// 上一交易日一只都还没有、但后台正在补时同样算。
	Filling                bool
	DailyStocks, DailyNeed int
}

// Change 是放量 / 缩量的比例（小数）；没有可比基准时 ok=false。
func (a homeAmount) Change() (float64, bool) {
	switch {
	case a.Today <= 0:
		return 0, false
	case a.Comparable && a.PrevSame > 0:
		return a.Today/a.PrevSame - 1, true
	case a.Final && a.PrevTotal > 0:
		return a.Today/a.PrevTotal - 1, true
	}
	return 0, false
}

func (s *Server) homeAmountFor(snap *job.HomeMarketSnapshot) homeAmount {
	b := snap.Breadth
	// 数据日是行情所属的交易日：休市日、开盘前扫到的（例如凌晨重启后补扫的一轮）是上一交易日全天，记在那一天名下，
	// 也和那一天的上一交易日比。
	day := s.snapQuoteDay(snap)
	pa := s.prevDayAmount(day)
	a := homeAmount{Today: b.AmountSH + b.AmountSZ, DataDay: day, Final: scanFinal(snap, day)}
	same, total, day, ok, fullDay := s.home.market.AmountCompare(a.DataDay, snap.AsOf)
	// 基准日按交易日历定（数据日的上一个交易日）；日历读不到时退回“早于数据日的最近一天”。
	basis := pa.basis
	match := func(d string) bool { return d != "" && d < a.DataDay && (basis == "" || d == basis) }
	curve, daily := match(day), pa.total > 0 && match(pa.prevDay)
	if curve && ok && same > 0 && !a.Final {
		a.PrevSame, a.Comparable = same, true
	}
	switch {
	case curve && fullDay:
		a.PrevDay, a.PrevTotal = day, total
	case daily:
		// v4 P8：没有上一交易日扫到收盘的分钟曲线（部署后第一天、周末重启、那天扫描中断）时，用本地日线的全天成交额兜底。
		a.PrevDay, a.PrevTotal, a.Daily = pa.prevDay, pa.total, true
	case a.Comparable:
		a.PrevDay = day // 只有同一时刻可比，没有可靠的全天
	case pa.stocks > 0 && match(pa.prevDay), a.DataDay != "" && s.stocksFilling(context.Background()):
		a.Filling = true
	}
	if match(pa.prevDay) {
		a.DailyStocks = pa.stocks
	}
	a.DailyNeed = pa.need
	return a
}

// snapQuoteDay 是这一轮行情所属的交易日。扫描时已写在快照里；没有时（测试注入的快照）按同一规则推。
func (s *Server) snapQuoteDay(snap *job.HomeMarketSnapshot) string {
	if snap.QuoteDay != "" {
		return snap.QuoteDay
	}
	t, err := time.ParseInLocation(time.DateOnly, snap.Day, ds.Shanghai)
	if err != nil {
		return snap.Day
	}
	if scanBeforeOpen(snap) {
		t = t.AddDate(0, 0, -1)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if day, ok := s.lastTradingDayOnOrBefore(ctx, t); ok {
		return day.Format(time.DateOnly)
	}
	return snap.Day
}

// scanBeforeOpen：这一轮是扫描日 9:25 集合竞价撮合之前扫的，今天还没有成交，数据是上一交易日的收盘。
func scanBeforeOpen(snap *job.HomeMarketSnapshot) bool {
	return snap.AsOf.In(ds.Shanghai).Format(time.DateOnly) == snap.Day && minuteOfDay(snap.AsOf) < 9*60+25
}

// homeBreadthView 是一轮全市场扫描的对外视图（家数、涨跌停、成交额与较上一交易日）。
func (s *Server) homeBreadthView(snap *job.HomeMarketSnapshot) map[string]any {
	b := snap.Breadth
	a := s.homeAmountFor(snap)
	amount := map[string]any{"today": a.Today, "sh": b.AmountSH, "sz": b.AmountSZ, "bj": b.AmountBJ, "comparable": a.Comparable, "dataDay": a.DataDay}
	if a.PrevDay != "" {
		amount["prevDay"] = a.PrevDay
	}
	if a.PrevTotal > 0 {
		amount["prevTotal"] = a.PrevTotal
	}
	if a.Comparable {
		amount["prevSame"] = a.PrevSame
	}
	if a.Daily {
		amount["prevSource"] = "daily"
	}
	if a.Final {
		amount["final"] = true // 今天的成交额已是全天（收盘后或休市日）
	}
	if a.Filling {
		amount["prevFilling"] = true // 上一交易日的全市场日线还没补齐：不写放量缩量
	}
	return map[string]any{
		"breadth": b, "amount": amount, "ranks": snap.Ranks, "asOf": rfc3339OrEmpty(snap.AsOf), "day": snap.Day, "pages": snap.Pages,
	}
}

// homeMarket GET /api/home/market
func (s *Server) homeMarket(w http.ResponseWriter, r *http.Request) {
	s.startHome()
	ctx := r.Context()
	now := s.now()
	local := now.In(ds.Shanghai)
	tradingDay := true
	if wd := local.Weekday(); wd == time.Saturday || wd == time.Sunday {
		tradingDay = false
	} else if open, err := s.store.IsTradingDay(ctx, local.Format(time.DateOnly)); err == nil {
		tradingDay = open
	}
	maxAge := time.Minute
	if isCNTradingSession(now) {
		maxAge = 3 * time.Second
	}
	indices, idxAt, idxErr := s.indexQuotes(ctx, maxAge)
	payload := map[string]any{
		"phase":   marketPhase(now, tradingDay),
		"indices": indices, "indicesAsOf": rfc3339OrEmpty(idxAt), "indicesError": idxErr,
	}
	st := s.home.market.DisplayStatus(ctx, now)
	payload["scanning"] = st.Scanning
	if st.Snapshot == nil {
		s.home.market.Kick()
		payload["sufficient"] = false
		payload["scanFailed"] = st.LastError != ""
		payload["reason"] = noSnapshotReason(st.HomeMarketStatus, "显示涨跌家数和成交额")
		writeJSON(w, http.StatusOK, payload)
		return
	}
	for k, v := range s.homeBreadthView(st.Snapshot) {
		payload[k] = v
	}
	payload["sufficient"] = true
	displayScanState(payload, st)
	writeJSON(w, http.StatusOK, payload)
}

// 大小云图、市场带和涨跌榜共用时间口径。重启后的第一轮无论是否开市都继续等推送。
func displayScanState(payload map[string]any, st job.HomeDisplayStatus) {
	if st.LastError != "" {
		payload["scanFailed"] = true
	}
	if st.Restored {
		payload["restored"] = true
		if st.LatestClose {
			return
		}
	}
	if st.NoTrades && !st.Restored {
		payload["note"] = "今天还没开盘，下面是上一交易日收盘的数据"
	}
	if st.Restored || st.LastError != "" {
		snap := st.Snapshot
		label := snap.AsOf.In(ds.Shanghai).Format("01-02 15:04")
		if scanFinal(snap, snap.QuoteDay) && len(snap.QuoteDay) == 10 {
			label = snap.QuoteDay[5:] + " 收盘"
		}
		payload["stale"] = true
		payload["snapshotLabel"] = "快照 " + label
		payload["staleReason"] = "历史快照 · " + label + "，非实时行情"
		if st.LastError != "" {
			payload["staleReason"] = "行情读取失败，显示 " + label + " 的快照"
		}
	}
}

// scanFinal 报告这一轮扫描的成交额是否已是全天：quoteDay（行情所属的交易日）收盘之后才扫的。
func scanFinal(snap *job.HomeMarketSnapshot, quoteDay string) bool {
	local := snap.AsOf.In(ds.Shanghai)
	return local.Format(time.DateOnly) != quoteDay || local.Hour()*60+local.Minute() >= 15*60
}

// prevAmount 是某个交易日的“上一交易日全天成交额”兜底结果。
type prevAmount struct {
	total   float64
	prevDay string
	// basis 是交易日历上的上一个交易日：成交额对比的基准日只能是它（本地日线晚同步一天时不拿更早的一天凑数）。
	basis string
	// stocks 是 prevDay 那天本地有成交额的沪深 A 股只数，need 是代表全市场至少要有的只数；不够时 total 为 0。
	stocks, need int
}

// dailyAmountNeed：本地日线某一天的合计能代表沪深全市场，至少要有多少只股票：在市沪深 A 股的 95%；
// 清单还没取全时按 A 股在市只数的下限算（与数据健康的全市场日线同一组门槛）。
func (s *Server) dailyAmountNeed(ctx context.Context) int {
	if s.home.dailyMin > 0 {
		return s.home.dailyMin
	}
	listed, err := s.store.ListedMainStocks(ctx)
	if err != nil { // 门槛会退回固定下限，不完整的合计可能被当成全市场，要留下痕迹
		log.Printf("web: 读取在市沪深 A 股只数失败，上一交易日成交额的门槛按固定下限 %d 只算：%v", job.HealthStockUniverseMin, err)
		listed = 0
	}
	return max(job.HealthStockUniverseMin, int(math.Ceil(job.HealthStockCoverageOK*float64(listed))))
}

// prevAmountCache 缓存兜底结果，每个数据日查一次库；查不到或只数不够时 10 分钟后再试，全市场日线有更新时立即重查。
type prevAmountCache struct {
	mu  sync.Mutex
	day string // 数据日
	at  time.Time
	val prevAmount
}

// lastTradingDayOnOrBefore 往前找最近一个交易日（只读：交易日历已知行优先，缺失日按工作日与内置休市日推断，不写库——
// 首页对比也会被 AI 只读工具调用）。
func (s *Server) lastTradingDayOnOrBefore(ctx context.Context, day time.Time) (time.Time, bool) {
	d, err := s.store.PrevTradingDay(ctx, day.AddDate(0, 0, 1).Format(time.DateOnly))
	if err != nil {
		return time.Time{}, false
	}
	t, err := time.ParseInLocation(time.DateOnly, d, ds.Shanghai)
	return t, err == nil
}

// prevDayAmount：数据日（行情所属的交易日，YYYY-MM-DD）之前最近一个交易日的沪深 A 股全天成交额（本地 stock_daily_ext）。
// 周末、节假日看的是最近一个交易日的收盘，和它前一个交易日比（例如周六看周五较周四）。
func (s *Server) prevDayAmount(dataDay string) prevAmount {
	data, err := time.ParseInLocation(time.DateOnly, dataDay, ds.Shanghai)
	if err != nil {
		return prevAmount{}
	}
	c := &s.home.prevAmt
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.day == dataDay && (c.val.total > 0 || s.now().Sub(c.at) < 10*time.Minute) {
		return c.val
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	c.day, c.at, c.val = dataDay, s.now(), prevAmount{need: s.dailyAmountNeed(ctx)}
	if basis, err := s.store.PrevTradingDay(ctx, dataDay); err == nil {
		c.val.basis = basis
	}
	before, _ := strconv.Atoi(data.Format("20060102"))
	total, day, stocks, err := s.store.PrevDayStockAmount(ctx, before)
	if err == nil && total > 0 && day > 0 {
		c.val.prevDay, c.val.stocks = formatDayInt(day), stocks
		// v9 L13-C：全市场日线补齐前本地只有自选、核心 ETF 与已补到的几只，合计当全市场会写出“放量 +6719%”。
		if stocks >= c.val.need {
			c.val.total = total
		}
	}
	return c.val
}

// invalidate 让下一次读取重新查库（全市场日线写进了新的行）。
func (c *prevAmountCache) invalidate() {
	c.mu.Lock()
	c.day = ""
	c.mu.Unlock()
}

// noSnapshotReason 说明为什么还没有全市场快照（市场带、云图、行业热力、云图一句话共用）；then 是有了之后会怎样，如“画出云图”。
// 开盘前重启时没有上一轮数据，扫到的全是零成交：要写等 9:25，不能写“约 1 分钟”。
func noSnapshotReason(st job.HomeMarketStatus, then string) string {
	switch {
	case st.Scanning && st.LastError != "":
		return "正在重新读取全市场行情，完成后" + then
	case st.LastError != "":
		reason := "行情读取失败，上次尝试 " + st.LastTry.In(ds.Shanghai).Format("01-02 15:04:05")
		if !st.NextRetry.IsZero() {
			return reason + "，预计 " + st.NextRetry.In(ds.Shanghai).Format("01-02 15:04:05") + " 重试"
		}
		return reason + "，稍后自动重试"
	case st.NoTrades:
		return "今天还没有成交，集合竞价撮合（9:25）后" + then
	}
	return "正在扫描全市场行情（约 1 分钟），扫完就" + then
}
