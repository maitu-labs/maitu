package web

import (
	"context"
	"maps"
	"slices"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/screen"
	"market-thermometer/internal/store"
)

// 选股的价格口径（v9）：价格与当日涨跌取全市场扫描的实时价（盘中每分钟一轮，收盘后定格）；没有扫描结果、
// 或当天日线已经入库时用入库的收盘价。两种都是不复权的真实价格，并逐行带上时间。
// 停牌或当天没有成交的股票不拿昨收冒充现价：保留更早那天的收盘价和日期，标 noTrade，涨跌留空。

// screenPricing 说明这次筛选用的价格。
type screenPricing struct {
	Basis   string `json:"basis"`   // live 实时价 | close 收盘价
	At      string `json:"at"`      // live 为行情时间 YYYY-MM-DD HH:MM:SS，close 为收盘日 YYYY-MM-DD
	Section string `json:"section"` // 其余指标（市值、PE、成交额、换手等）的截面日
	NoTrade int    `json:"noTrade"` // 命中的里面停牌或当天没有成交的只数
}

// sectionDays 按多数行的日线日期给出每类证券的截面日。库里最新一天可能只同步了自选那几只，不能直接用它。
func sectionDays(rows []store.ScreenerRow) map[string]string {
	counts := map[string]map[string]int{}
	for _, r := range rows {
		if counts[r.Kind] == nil {
			counts[r.Kind] = map[string]int{}
		}
		counts[r.Kind][r.Date]++
	}
	out := map[string]string{}
	for kind, days := range counts {
		best := ""
		for d := range maps.Keys(days) {
			if best == "" || days[d] > days[best] || (days[d] == days[best] && d > best) {
				best = d
			}
		}
		out[kind] = best
	}
	return out
}

// priceScreenerRows 返回带价格口径的新切片（不改入参，入参是共享缓存）。liveDay 是扫描数据所属的交易日，为空表示不用实时价。
func priceScreenerRows(rows []store.ScreenerRow, snap *job.HomeMarketSnapshot, liveDay string) ([]store.ScreenerRow, screenPricing) {
	section := sectionDays(rows)
	pricing := screenPricing{Basis: "close", Section: section[store.SecStock]}
	if pricing.Section == "" {
		pricing.Section = section[store.SecFund]
	}
	pricing.At = pricing.Section
	at := ""
	if snap != nil && liveDay != "" {
		at = snap.AsOf.In(ds.Shanghai).Format("2006-01-02 15:04:05")
	}
	out := make([]store.ScreenerRow, len(rows))
	liveRows, synced := 0, 0 // 真用了实时价的行数；当天日线已经入库、用收盘价的行数
	for i, r := range rows {
		r.Price, r.PriceAt = r.Close, r.Date
		live := false
		if at != "" && r.Kind == store.SecStock && liveDay <= r.Date {
			synced++
		} else if at != "" && r.Kind == store.SecStock {
			if q, ok := snap.Stocks[r.Code]; ok {
				live = true
				r.NoTrade, r.Ret1 = q.NoTrade(), nil
				if !r.NoTrade {
					liveRows++
					r.Price, r.PriceAt = q.Price, at
					if pct, ok := q.Pct(); ok {
						r.Ret1 = new(round4(pct))
					}
				}
			}
		}
		if !live && r.Date < section[r.Kind] {
			r.NoTrade, r.Ret1 = true, nil
		}
		out[i] = r
	}
	// 口径写多数行用的那种：当天日线入库后只剩停牌股（或个别没同步到的）不在今天，整次仍是收盘价，少数行自己带时间。
	if liveRows > 0 && liveRows >= synced {
		pricing.Basis, pricing.At = "live", at
	}
	return out, pricing
}

// liveScreenSnapshot 返回可用于选股的全市场扫描与它所属的交易日；开盘前扫到的是上一交易日的数据，不算今天的价。
func (s *Server) liveScreenSnapshot(ctx context.Context) (*job.HomeMarketSnapshot, string) {
	snap := s.home.market.Status().Snapshot
	if snap == nil {
		return nil, ""
	}
	if day := s.screenLiveDay(ctx, snap); day != "" {
		return snap, day
	}
	return nil, ""
}

// screenLiveDay 返回扫描数据所属的交易日；开盘前（9:25 之前）与休市日扫到的不是当天的价，返回空。
func (s *Server) screenLiveDay(ctx context.Context, snap *job.HomeMarketSnapshot) string {
	at := snap.AsOf.In(ds.Shanghai)
	if at.Hour()*60+at.Minute() < 9*60+25 {
		return ""
	}
	if data, ok := s.lastTradingDayOnOrBefore(ctx, at); !ok || data.Format(time.DateOnly) != snap.Day {
		return ""
	}
	return snap.Day
}

// screenResult 是一次选股的完整结果（未分页）。
type screenResult struct {
	Rows          []store.ScreenerRow // 筛选前的全部证券（翻页缓存里不留）
	Universe      int                 // 筛选前的只数
	Matched       []store.ScreenerRow
	AsOf          string
	ElapsedMs     int64
	Watched       int
	IndustryCount int
	Industry      *store.Board
	Board         *store.Board
	Excluded      []store.Board // 按条件去掉的行业 / 概念
	NoIndustry    int           // 有排除条件时，命中的股票里没有行业信息、因此保留的只数
	Pricing       screenPricing
	NoData        []string // 条件选了、但本地一只都没有的上市板块名称（例如还没有北交所日线）
	// Prep：这次的截面来自选股预备的临时表（新装时全市场日线还没取完）。HistoryLacking 不为空表示条件用到了
	// 要多年历史的字段，这次的空结果不能当成“没有符合条件的”。
	Prep           bool
	HistoryLacking string
}

// loadScreenerPrep 取选股预备的截面（缓存一分钟：预备和正式回填期间临时表只在预备阶段变）。没有临时表时 ok=false。
func (s *Server) loadScreenerPrep(ctx context.Context) ([]store.ScreenerRow, string, bool) {
	c := &s.screenerPrep
	c.mu.Lock()
	defer c.mu.Unlock()
	if !s.store.ScreenerPrepActive(ctx) {
		c.rows = nil
		return nil, "", false
	}
	if c.rows != nil && time.Since(c.at) < time.Minute {
		return c.rows, c.asOf, true
	}
	rows, asOf, ok, err := s.store.BuildScreenerPrepSnapshot(ctx)
	if err != nil || !ok {
		return nil, "", false
	}
	c.rows, c.asOf, c.at = rows, asOf, time.Now()
	return rows, asOf, true
}

// runScreen 执行筛选（未排序）：选股页与 AI / MCP 的 query_screener 共用。asOf 非空时看历史截面，价格就是那天的收盘价。
// 行业 / 板块不存在时返回 *store.BoardNotFoundError。
// prep 为 true（只有选股页传）并且是最新一天的截面时，新装的全市场日线还没取完就先读选股预备的临时表
// （见 store/screener_prep.go）。AI / MCP 的 query_screener、历史截面都不读它，和没有这一步时一样。
func (s *Server) runScreen(ctx context.Context, filter screen.Filter, asOf string, refresh, prep bool) (*screenResult, error) {
	res := &screenResult{}
	var err error
	if asOf == "" && prep {
		began := time.Now()
		if res.Rows, res.AsOf, res.Prep = s.loadScreenerPrep(ctx); res.Prep {
			res.ElapsedMs = time.Since(began).Milliseconds()
			if filter.PEPctMax != nil || filter.PBPctMax != nil {
				res.HistoryLacking = "条件用到了近 5 年估值分位。现在用的是每只股票最近一年多的日线，完整的历史还在取，取完后才有分位"
			}
		}
	}
	if res.Prep {
	} else if asOf != "" {
		began := time.Now()
		res.Rows, res.AsOf, err = s.store.BuildScreenerSnapshotAt(ctx, asOf)
		res.ElapsedMs = time.Since(began).Milliseconds()
	} else {
		s.promoteWarmup()
		res.Rows, res.AsOf, res.ElapsedMs, err = s.loadScreener(ctx, refresh)
	}
	if err != nil {
		return nil, err
	}
	if asOf != "" {
		res.Rows, res.Pricing = priceScreenerRows(res.Rows, nil, "")
	} else {
		snap, day := s.liveScreenSnapshot(ctx)
		res.Rows, res.Pricing = priceScreenerRows(res.Rows, snap, day)
	}
	res.Universe = len(res.Rows)
	watchedList, _ := s.store.StockWatched(ctx)
	watched := map[string]bool{}
	for _, w := range watchedList {
		watched[w.Kind+":"+w.Code] = true
	}
	res.Watched = len(watchedList)
	if filter.Kind == "" {
		filter.Kind = "stock"
	}
	// 通达信主行业与行业内估值分位：先在全市场计算再筛选；板块成分只有当前快照，历史截面时在响应中披露。
	primary, boardErr := s.primaryIndustries(ctx)
	if boardErr != nil && (filter.Industry != "" || filter.Board != "" || filter.Exclude != "") {
		return nil, boardErr
	}
	matcher, err := s.store.NewScreenerMatcher(ctx, filter, watched)
	if err != nil {
		return nil, err
	}
	matched, stats := matcher.Apply(res.Rows, primary)
	res.Matched, res.IndustryCount, res.Industry, res.Board = matched, len(stats), matcher.Industry, matcher.Board
	res.Excluded = matcher.Excluded
	// 只排除概念（含 ST）时，没有行业信息不影响判断，不用说。
	byIndustry := slices.ContainsFunc(res.Excluded, func(b store.Board) bool { return b.Kind != store.BoardConcept })
	for _, r := range matched {
		if byIndustry && r.Kind == store.SecStock && r.IndustryCode == "" {
			res.NoIndustry++
		}
	}
	for _, key := range screen.SplitList(filter.Market) {
		if slices.ContainsFunc(res.Rows, func(r store.ScreenerRow) bool { return ds.ListingBoard(r.Code) == key }) {
			continue
		}
		if i := slices.IndexFunc(screen.Markets, func(m screen.Market) bool { return m.Key == key }); i >= 0 {
			res.NoData = append(res.NoData, screen.Markets[i].Label)
		}
	}
	for _, r := range matched {
		if r.NoTrade {
			res.Pricing.NoTrade++
		}
	}
	return res, nil
}
