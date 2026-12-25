package job

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"market-thermometer/internal/config"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/store"
)

// X2 永续合约同步：复用 CryptoSyncer 的节奏与生命周期（同一个 ctx，跟随 -schedule）。
// 首次按 history/fundingDays/oiDays 回填，之后增量（K 线重拉 2 根覆盖修正，资金费率/持仓量从 last+1 开始）；
// 单轮每个 venue/symbol/周期最多 ds.PerpMaxPages 页（窗口按最小页容量 100 保守估计），页间间隔由源保证 ≥200ms。
// 失败写入源健康（请求层统一记录）并计入错误，不影响现货同步。

// ReconfigurePerp 热更新永续配置与数据源；永续源独立构建，不进入现货同步列表。
func (c *CryptoSyncer) ReconfigurePerp(p config.CryptoPerp, sources []ds.KlineSource) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.perp = p
	c.perpSources = append([]ds.KlineSource(nil), sources...)
	c.unlisted = nil // 改了永续配置：旧的“没有上架”冷却作废
	c.mu.Unlock()
	if c.store != nil {
		if p.Enabled {
			c.store.SetCryptoPerpSourceOrder(p.Venues)
		} else {
			c.store.SetCryptoPerpSourceOrder(nil)
		}
	}
}

// PerpConfig 返回当前永续配置快照。
func (c *CryptoSyncer) PerpConfig() config.CryptoPerp {
	if c == nil {
		return config.CryptoPerp{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.perp
}

// PerpSymbols 返回永续配置的品种。
func (c *CryptoSyncer) PerpSymbols() []string {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.perp.Symbols...)
}

// PerpKlineSource 返回指定交易所的永续 KlineSource（未安装返回 nil）；供实时侧做可选能力断言（RQ1 ctVal）。
func (c *CryptoSyncer) PerpKlineSource(venue string) ds.KlineSource {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, s := range c.perpSources {
		if s != nil && s.Name() == venue {
			return s
		}
	}
	return nil
}

// PerpConfigured 表示永续同步已启用且配置了交易所与品种。
func (c *CryptoSyncer) PerpConfigured() bool {
	p := c.PerpConfig()
	return p.Enabled && len(p.Venues) > 0 && len(p.Symbols) > 0
}

// PerpSyncOnce 只同步永续（mt crypto perp-sync 一次性命令用）；未启用时报错且不发请求。
func (c *CryptoSyncer) PerpSyncOnce(ctx context.Context) error {
	c.mu.Lock()
	if c.running {
		c.mu.Unlock()
		return errBusySync
	}
	c.running = true
	perp, perpSrcs := c.perp, c.perpSources
	c.mu.Unlock()
	var lines []string
	errs := 0
	logf := func(f string, a ...any) {
		lines = append(lines, c.now().Format("15:04:05 ")+fmt.Sprintf(f, a...))
	}
	defer func() {
		c.mu.Lock()
		c.running, c.lastRun, c.lastLog, c.lastErrs = false, c.now(), lines, errs
		c.mu.Unlock()
	}()
	if !perp.Enabled {
		return errors.New("crypto.perp 未启用")
	}
	errs = c.syncPerp(ctx, perpSrcs, perp, logf)
	if errs > 0 {
		return fmt.Errorf("%d 项失败", errs)
	}
	return nil
}

func (c *CryptoSyncer) syncPerp(ctx context.Context, sources []ds.KlineSource, perp config.CryptoPerp, logf func(string, ...any)) int {
	errs := 0
	intervals := cryptoIntervals(perp.History)
	for _, venue := range perp.Venues {
		src := perpSourceOf(sources, venue)
		if src == nil {
			errs++
			logf("✗ 永续 %s：源未安装或未实现 PerpSource", venue)
			continue
		}
		if venue == "binance" {
			c.binanceRetentionNote(ctx, perp, logf) // v8-G5：设置天数超过 30 时说明已按 30 天取（在回填前判断是否首次）
		}
	symbols:
		for _, sym := range perp.Symbols {
			// 这家没有上架这个永续交易对（K 线回过 ds.ErrSymbolNotListed）：冷却期内整组跳过（K 线、资金费率、
			// 持仓量、多空比、两个比值都不请求），每轮照样记一项失败，不让它悄悄停更。
			key := unlistedKey("perp", venue, sym)
			if c.isUnlisted(key, c.now()) {
				errs++
				logf("✗ 永续 %s %s：%s 没有上架这个永续交易对，%s 再试", venue, sym, venueNames([]string{venue}), c.unlistedUntilText(key))
				continue
			}
			for _, iv := range intervals {
				if ctx.Err() != nil {
					return errs
				}
				n, err := c.perpSyncKlines(ctx, src, venue, sym, iv, perp.History[iv])
				if err != nil {
					errs++
					logf("✗ 永续 %s %s %s：%v", venue, sym, iv, err)
					if errors.Is(err, ds.ErrSymbolNotListed) {
						c.markUnlisted(key, c.now())
						c.noteUnlisted(logf, "永续 ", venue, sym, c.now(), "")
						continue symbols
					}
					continue
				}
				if n > 0 {
					logf("✓ 永续 %s %s %s：%d 根", venue, sym, iv, n)
				}
			}
			if ctx.Err() != nil {
				return errs
			}
			n, err := c.perpSyncFunding(ctx, src, venue, sym, perp.FundingDays)
			if err != nil {
				errs++
				logf("✗ 永续 %s %s 资金费率：%v", venue, sym, err)
			} else if n > 0 {
				logf("✓ 永续 %s %s 资金费率：%d 条", venue, sym, n)
			}
			n, err = c.perpSyncOI(ctx, src, venue, sym, perp.OIPeriod, perp.OIDays)
			if err != nil {
				errs++
				logf("✗ 永续 %s %s 持仓量：%v", venue, sym, err)
			} else if n > 0 {
				logf("✓ 永续 %s %s 持仓量：%d 条", venue, sym, n)
			}
			n, err = c.perpSyncLSR(ctx, src, venue, sym, perp.OIPeriod, perp.OIDays)
			if err != nil {
				errs++
				logf("✗ 永续 %s %s 多空比：%v", venue, sym, err)
			} else if n > 0 {
				logf("✓ 永续 %s %s 多空比：%d 条", venue, sym, n)
			}
			// v8-G5：主动买卖比、大户持仓多空比（可选能力，源未实现时跳过）。
			for _, kind := range []string{store.CryptoFlowTaker, store.CryptoFlowTopPosition} {
				n, err = c.perpSyncFlow(ctx, src, venue, sym, kind, perp.OIPeriod, perp.OIDays)
				if err != nil {
					errs++
					logf("✗ 永续 %s %s %s：%v", venue, sym, cryptoFlowLabel(kind), err)
				} else if n > 0 {
					logf("✓ 永续 %s %s %s：%d 条", venue, sym, cryptoFlowLabel(kind), n)
				}
			}
			n, err = c.perpSyncSpotBasis(ctx, venue, sym, perp.OIDays)
			if err != nil {
				errs++
				logf("✗ 永续 %s %s 现货基差补齐：%v", venue, sym, err)
			} else if n > 0 {
				logf("✓ 永续 %s %s 现货基差补齐：%d 根", venue, sym, n)
			}
		}
	}
	// v8-G5：两家都同步过后做主动买卖比列序自检（只写日志）。
	if slices.Contains(perp.Venues, "okx") && slices.Contains(perp.Venues, "binance") && ctx.Err() == nil {
		for _, sym := range perp.Symbols {
			c.checkTakerAgreement(ctx, sym, perp.OIPeriod, logf)
		}
	}
	return errs
}

func perpSourceOf(sources []ds.KlineSource, venue string) ds.PerpSource {
	for _, s := range sources {
		if s != nil && s.Name() == venue {
			ps, _ := s.(ds.PerpSource)
			return ps
		}
	}
	return nil
}

// perpSyncSpotBasis 顺带补齐该交易所自身现货 1h 最近 oiDays 天（RQ6，供同交易所基差对齐）。
// 只补缺失的已收盘整点槽位；数据已完整时不发任何请求；现货源未安装时跳过（不报错）。
// 单轮页数上限沿用永续同步（PerpMaxPages×100 根保守估计），页间间隔由源限速保证 ≥200ms。
// 永续关闭时 syncPerp 不被调用，故不会发请求。
func (c *CryptoSyncer) perpSyncSpotBasis(ctx context.Context, venue, sym string, days int) (int, error) {
	if c.spotSourceByName(venue) == nil {
		return 0, nil
	}
	const iv = "1h"
	d := ds.KlineIntervals[iv]
	now := c.now().UnixMilli()
	end := now - now%d.Milliseconds() // 当前整点；t<end 的根均已收盘
	start := end - int64(days)*24*time.Hour.Milliseconds()
	start -= start % d.Milliseconds()
	if end <= start {
		return 0, nil
	}
	local, err := c.store.CryptoBars(ctx, venue, "spot", sym, iv, start, end)
	if err != nil {
		return 0, err
	}
	present := make(map[int64]bool, len(local))
	for _, b := range local {
		present[b.T] = true
	}
	firstMissing, lastMissing := int64(-1), int64(-1)
	for t := start; t < end; t += d.Milliseconds() {
		if !present[t] {
			if firstMissing < 0 {
				firstMissing = t
			}
			lastMissing = t
		}
	}
	if firstMissing < 0 {
		return 0, nil // 已有完整数据：不重复拉取
	}
	// 缺失跨度过大时只取最近一段保守窗口（单轮页数上限沿用永续同步）。
	if span := int64(ds.PerpMaxPages) * 100 * d.Milliseconds(); lastMissing+d.Milliseconds()-firstMissing > span {
		firstMissing = lastMissing + d.Milliseconds() - span
	}
	return c.FetchRangeVenue(ctx, venue, sym, iv, firstMissing, lastMissing+d.Milliseconds())
}

// spotSourceByName 返回指定交易所的现货 KlineSource（未安装返回 nil）。
func (c *CryptoSyncer) spotSourceByName(venue string) ds.KlineSource {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, s := range c.sources {
		if s != nil && s.Name() == venue {
			return s
		}
	}
	return nil
}

// perpSyncKlines 每轮一个窗口：首轮取最新一段；有缺口先向前追平；已最新则向历史回填；全部就绪后重拉 2 根覆盖修正。
func (c *CryptoSyncer) perpSyncKlines(ctx context.Context, src ds.PerpSource, venue, sym, iv string, historyDays int) (int, error) {
	d := ds.KlineIntervals[iv]
	now := c.now().UnixMilli()
	last, err := c.store.KlineLastForVenue(ctx, venue, "perp", sym, iv)
	if err != nil {
		return 0, err
	}
	first, err := c.store.KlineFirstForVenue(ctx, venue, "perp", sym, iv)
	if err != nil {
		return 0, err
	}
	historyStart := now - int64(historyDays)*24*time.Hour.Milliseconds()
	pageWindow := int64(ds.PerpMaxPages) * 100 * d.Milliseconds()
	var from, to int64
	switch {
	case last == 0:
		to = now
		from = max(historyStart, now-pageWindow)
	case last < now-2*d.Milliseconds():
		from = last - 2*d.Milliseconds()
		to = min(now, from+pageWindow)
	case first > historyStart:
		to = first
		from = max(historyStart, first-pageWindow)
	default:
		from = last - 2*d.Milliseconds()
		to = now
	}
	from -= from % d.Milliseconds()
	ks, err := src.PerpKlines(ctx, sym, iv, from, to)
	if err != nil {
		return 0, err
	}
	if err := c.store.SaveKlinesMarket(context.WithoutCancel(ctx), venue, "perp", sym, iv, ks); err != nil {
		return 0, err
	}
	return len(ks), nil
}

// perpHistory 大缺口先恢复最近一段。此后每轮最多补一段历史，资金费率有新结算时先做增量。
// 游标只在落库成功后推进，空窗口也算扫过，重启后可以续扫。
func (c *CryptoSyncer) perpHistory(ctx context.Context, venue, sym, kind, period string, days int, last int64, fetchSave func(from, to int64) (int, error)) (int, error) {
	now := c.now().UnixMilli()
	step := ds.FlowPeriods[period].Milliseconds()
	if kind == "funding" {
		step = time.Hour.Milliseconds() // 最短结算周期
	} else if venue == "binance" {
		days = min(days, ds.BinanceStatsDays)
	}
	floor := now - int64(days)*24*time.Hour.Milliseconds()
	window := int64(ds.PerpMaxPages) * 100 * step
	from, to := max(floor, last+1), now
	if window <= 0 {
		return 0, fmt.Errorf("不支持的周期 %s", period)
	}
	if now-floor <= window {
		if from >= to {
			return 0, nil
		}
		return fetchSave(from, to)
	}
	key := "crypto.perp.history." + venue + "." + sym + "." + kind + "." + period
	var scan struct {
		Start, Before   int64 // 尚未扫描的历史区间 [Start,Before)
		Recent, RetryAt int64 // 近端已检查到的时刻、历史失败后的重试时刻
	}
	ok, err := c.store.LoadJSON(ctx, key, &scan)
	if err != nil {
		return 0, err
	}
	pending := ok && scan.Before > max(floor, scan.Start) && scan.Before <= now
	history := pending
	recent := 0
	saveCtx := context.WithoutCancel(ctx)
	// 按上次检查时间判断是否跨过可能的结算点，避免在同一小时内反复查增量。
	if kind == "funding" && pending && (scan.Recent == 0 || (now-1)/step > (scan.Recent-1)/step) {
		if scan.Recent > 0 {
			from = max(from, scan.Recent-step) // 留一个结算周期重叠，容纳延迟发布
		}
		switch {
		case from < now-window:
			history = false // 长停机后近端本身就超过一窗，先按下方逻辑登记扩大后的缺口。
		case from < now:
			recent, err = fetchSave(from, now)
			if err != nil {
				return 0, err
			}
			scan.Recent = now
			if err := c.store.SaveJSON(saveCtx, key, scan); err != nil {
				return recent, err
			}
			// 同一轮仍允许补一段，否则每两小时采集一次会永远只取近端。
			if err := ctx.Err(); err != nil {
				return recent, err
			}
		}
	}
	if history {
		if now < scan.RetryAt {
			return recent, nil
		}
		from, to = max(floor, scan.Start), scan.Before
	}
	if from >= to {
		return 0, nil
	}
	start := from
	from = max(start, to-window)
	if kind == "funding" && !history && from > start {
		// 先登记近端之外的缺口。即使行情已提交、进度尚未提交时断电，旧段也不会失踪。
		if pending {
			start = min(start, scan.Start)
		}
		scan.Start, scan.Before = start, from
		if err := c.store.SaveJSON(ctx, key, scan); err != nil {
			return 0, err
		}
		pending = true
	}
	n, err := fetchSave(from, to)
	if err != nil {
		if history && kind == "funding" {
			scan.RetryAt = now + time.Hour.Milliseconds()
			err = errors.Join(err, c.store.SaveJSON(saveCtx, key, scan))
		}
		return recent, err
	}
	if kind == "funding" && !history && pending {
		scan.Recent = now
		return n, c.store.SaveJSON(saveCtx, key, scan)
	}
	if from > start {
		scan.Start, scan.Before, scan.RetryAt = start, from, 0
		err = c.store.SaveJSON(saveCtx, key, scan)
	} else if ok {
		err = c.store.SetSetting(saveCtx, key, "")
	}
	return recent + n, err
}

// perpSyncFunding 增量从最后一条结算时间之后开始。
func (c *CryptoSyncer) perpSyncFunding(ctx context.Context, src ds.PerpSource, venue, sym string, days int) (int, error) {
	last, err := c.store.LastFundingRateT(ctx, venue, sym)
	if err != nil {
		return 0, err
	}
	return c.perpHistory(ctx, venue, sym, "funding", "", days, last, func(from, to int64) (int, error) {
		rates, err := src.FundingHistory(ctx, sym, from, to)
		if err != nil {
			return 0, err
		}
		if err := c.store.SaveFundingRates(context.WithoutCancel(ctx), venue, sym, rates); err != nil {
			return 0, err
		}
		return len(rates), nil
	})
}

var perpOIPeriodMS = map[string]int64{"5m": 5 * 60_000, "1H": 3600_000, "1D": 86400_000}

// perpSyncOI 增量从最后一条快照之后开始；窗口按粒度换算，不超过配置天数。
func (c *CryptoSyncer) perpSyncOI(ctx context.Context, src ds.PerpSource, venue, sym, period string, days int) (int, error) {
	last, err := c.store.LastOpenInterestT(ctx, venue, sym, period)
	if err != nil {
		return 0, err
	}
	return c.perpHistory(ctx, venue, sym, "oi", period, days, last, func(from, to int64) (int, error) {
		obs, err := src.OpenInterestHistory(ctx, sym, period, from, to)
		if err != nil {
			return 0, err
		}
		if err := c.store.SaveOpenInterest(context.WithoutCancel(ctx), venue, sym, period, obs); err != nil {
			return 0, err
		}
		return len(obs), nil
	})
}

// perpSyncLSR 增量从最后一条多空比之后开始；粒度与天数复用 oiPeriod/oiDays（受 rubik 窗口校验）。
// LongShortRatio 为可选能力：源未实现时跳过（不计错误、不发请求）；永续关闭时 syncPerp 不被调用。
func (c *CryptoSyncer) perpSyncLSR(ctx context.Context, src ds.PerpSource, venue, sym, period string, days int) (int, error) {
	ls, ok := src.(ds.LongShortRatioSource)
	if !ok {
		return 0, nil
	}
	last, err := c.store.LastLongShortT(ctx, venue, sym, period)
	if err != nil {
		return 0, err
	}
	return c.perpHistory(ctx, venue, sym, "lsr", period, days, last, func(from, to int64) (int, error) {
		pts, err := ls.LongShortRatio(ctx, sym, period, from, to)
		if err != nil {
			return 0, err
		}
		if err := c.store.SaveLongShort(context.WithoutCancel(ctx), venue, sym, period, pts); err != nil {
			return 0, err
		}
		return len(pts), nil
	})
}

// FetchPerpRange 按需从永续数据源拉取 [from,to) 并写入 market='perp'（REST 左拖翻页与实时补最新用）。
// 按 crypto.perp.venues 顺序取首个成功的源；未配置永续源时不发请求。
func (c *CryptoSyncer) FetchPerpRange(ctx context.Context, sym, iv string, from, to int64) (int, string, error) {
	d, ok := ds.KlineIntervals[iv]
	if !ok {
		return 0, "", fmt.Errorf("不支持的周期 %s", iv)
	}
	if from < 0 {
		from = 0
	}
	from -= from % d.Milliseconds()
	if to <= from {
		return 0, "", nil
	}
	c.mu.Lock()
	srcs := append([]ds.KlineSource(nil), c.perpSources...)
	venues := append([]string(nil), c.perp.Venues...)
	c.mu.Unlock()
	var errs []error
	for _, venue := range venues {
		ps := perpSourceOf(srcs, venue)
		if ps == nil {
			continue
		}
		ks, err := ps.PerpKlines(ctx, sym, iv, from, to)
		if err != nil {
			if ctx.Err() != nil {
				return 0, "", ctx.Err()
			}
			errs = append(errs, fmt.Errorf("%s: %w", venue, err))
			continue
		}
		if len(ks) > 0 {
			if err := c.store.SaveKlinesMarket(context.WithoutCancel(ctx), venue, "perp", sym, iv, ks); err != nil {
				return 0, "", err
			}
		}
		return len(ks), venue, nil
	}
	return 0, "", errors.Join(errs...)
}

// FetchPerpRangeVenue 只从指定交易所的永续源拉取 [from,to) 并写入 market='perp'（X3 单一交易所按需拉取）。
// 不回退其他交易所；永续源未安装或未实现 PerpSource 时报错。
func (c *CryptoSyncer) FetchPerpRangeVenue(ctx context.Context, venue, sym, iv string, from, to int64) (int, error) {
	d, ok := ds.KlineIntervals[iv]
	if !ok {
		return 0, fmt.Errorf("不支持的周期 %s", iv)
	}
	if from < 0 {
		from = 0
	}
	from -= from % d.Milliseconds()
	if to <= from {
		return 0, nil
	}
	c.mu.Lock()
	srcs := append([]ds.KlineSource(nil), c.perpSources...)
	c.mu.Unlock()
	ps := perpSourceOf(srcs, venue)
	if ps == nil {
		return 0, fmt.Errorf("交易所 %s 永续源未安装或未实现 PerpSource", venue)
	}
	ks, err := ps.PerpKlines(ctx, sym, iv, from, to)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", venue, err)
	}
	if len(ks) > 0 {
		if err := c.store.SaveKlinesMarket(context.WithoutCancel(ctx), venue, "perp", sym, iv, ks); err != nil {
			return 0, err
		}
	}
	return len(ks), nil
}
