package web

import (
	"context"
	"fmt"
	"log"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"

	"github.com/bensema/gotdx/types"
)

// v5-D 数据健康“数值一致性”：同步晚没晚、缺没缺之外，再核对派生数值对不对。
//   - 海外指数 vs 美股插件：同一指数两个来源的最新日期与收盘价；
//   - 放量倍数：休市时段（收盘后、休市日、开盘前）同一交易日的倍数不该随时钟变；
//   - K 线成交量为 0：已收盘的加密 K 线、个股日线有成交额或开盘价却没有量；
//   - 分时根数：最近一个已收盘交易日的 1 分钟线够不够一整段（A 股 240 根，美股常规时段 390 根、提前收盘 210 根）。
// 数据健康在请求路径上（60 秒缓存），这里只读内存与本地库；要扫大表或联网的两项在后台刷新、结果留在内存里，
// 下一次健康重算时带出。

const (
	consistencyScanTTL     = 10 * time.Minute
	consistencyIntradayTTL = 30 * time.Minute
	// overseasCloseTolerance：同一天两个来源的收盘价相差超过它算不一致（Yahoo 与插件同源，正常应完全相同）。
	overseasCloseTolerance = 0.003
	// intradayShortRatio：1 分钟线根数少于应有根数的这个比例算“不足”（个别分钟无成交时数据源会少给一两根）。
	intradayShortRatio = 0.95
	// 参考证券：A 股用平安银行（流动性好、不会整分钟没有成交），美股没有自选时用苹果。
	cnIntradayProbe = "000001"
	usIntradayProbe = "AAPL"
)

var zeroVolumeIntervals = []string{"1h", "4h", "1d"}

type consistencyState struct {
	mu sync.Mutex

	scanAt      time.Time
	scanRunning bool
	scan        zeroVolumeScan
	repairGen   uint64 // 防止修复前启动的扫表覆盖修复后的数量

	barsAt      time.Time
	barsRunning bool
	bars        []intradayCount

	// dailyAmount 缓存本地日线某一天的沪深 A 股全天成交额（按日期查要扫一遍当天的行，10 分钟内不重查）。
	dailyAmount map[string]cachedAmount
}

type cachedAmount struct {
	v    float64
	at   time.Time
	rows int // 算这个数时那一天的日线行数：行数变了（同步写进了新的行）就重查，不沿用半天的合计
}

type zeroVolumeScan struct {
	done       bool
	err        error
	crypto     []store.ZeroVolumeGroup
	stockDay   string
	stockN     int
	stockCodes []string

	// 指数日线里的非交易日行（与成交量为 0 同一轮后台扫表）。
	offDays    store.IndexOffDayReport
	offDaysErr error
	multCount  int
	multErr    error
}

// intradayCount 是某个市场参考证券最近一个已收盘交易日的 1 分钟线根数。
type intradayCount struct {
	Market string // A 股 / 美股
	Symbol string
	Day    string
	Got    int
	Want   int
	Err    string
}

// consistencyDomains 返回“数值一致性”分组的各项（不阻塞：后台检查还没出结果的项显示“暂无样本”）。
func (s *Server) consistencyDomains(ctx context.Context, now time.Time) []job.HealthDomain {
	s.refreshConsistency(now)
	s.consistency.mu.Lock()
	scan, scanAt := s.consistency.scan, s.consistency.scanAt
	bars, barsAt := s.consistency.bars, s.consistency.barsAt
	s.consistency.mu.Unlock()
	out := []job.HealthDomain{s.overseasConsistency(ctx, now), s.amountConsistency(ctx), s.volumeConsistency(ctx)}
	out = append(out, zeroVolumeDomain(scan, scanAt), indexOffDayDomain(scan, scanAt))
	if scan.multErr != nil {
		out = append(out, readFailure(job.HealthDomainMultipliers, "除权乘数", job.HealthGroupConsistency, scan.multErr))
	} else if scan.multCount > 0 {
		out = append(out, job.HealthDomain{
			Domain: job.HealthDomainMultipliers, Label: "除权乘数", Group: job.HealthGroupConsistency, Status: job.HealthSuspect,
			Detail:  fmt.Sprintf("%d 只股票在分红送转日的腾讯日线乘数仍为 1，可能漏记除权", scan.multCount),
			Affects: []string{"复权走势", "市场广度", "策略回测"},
			Fix:     &job.HealthFix{Action: "repair.multipliers", Label: "核对并修复"},
		})
	}
	if s.intradayProbe != nil {
		out = append(out, intradayDomain(bars, barsAt))
	}
	return out
}

// refreshConsistency 按 TTL 在后台重跑扫表与分时根数检查；结果在数据健康下一次重算（最多 60 秒）时出现，
// 不为此打断健康结果的缓存。
func (s *Server) refreshConsistency(now time.Time) {
	c := &s.consistency
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.scanRunning && (c.scanAt.IsZero() || now.Sub(c.scanAt) >= consistencyScanTTL) {
		c.scanRunning = true
		gen := c.repairGen
		if !s.goBackground(func(ctx context.Context) {
			res := s.scanZeroVolume(ctx, now)
			c.mu.Lock()
			if gen != c.repairGen {
				res.multCount, res.multErr = c.scan.multCount, c.scan.multErr
			}
			c.scan, c.scanAt, c.scanRunning = res, now, false
			c.mu.Unlock()
		}) {
			c.scanRunning = false
		}
	}
	if s.intradayProbe != nil && !c.barsRunning && (c.barsAt.IsZero() || now.Sub(c.barsAt) >= consistencyIntradayTTL) {
		c.barsRunning = true
		probe := s.intradayProbe
		if !s.goBackground(func(ctx context.Context) {
			cctx, cancel := context.WithTimeout(ctx, 40*time.Second)
			res := probe(cctx, now)
			cancel()
			c.mu.Lock()
			if len(res) > 0 {
				c.bars = res
			}
			c.barsAt, c.barsRunning = now, false
			c.mu.Unlock()
		}) {
			c.barsRunning = false
		}
	}
}

func (s *Server) scanZeroVolume(ctx context.Context, now time.Time) zeroVolumeScan {
	res := zeroVolumeScan{done: true}
	res.offDays, res.offDaysErr = s.store.FindIndexOffDays(ctx)
	suspects, err := s.store.SuspectMultipliers(ctx)
	res.multCount, res.multErr = len(suspects), err
	since := now.Add(-7 * 24 * time.Hour).UnixMilli()
	for _, iv := range zeroVolumeIntervals {
		dur, ok := ds.KlineIntervals[iv]
		if !ok {
			continue
		}
		// 只看已收盘的：开盘时间早于 now − 周期。
		groups, err := s.store.ZeroVolumeCryptoBars(ctx, since, now.Add(-dur).UnixMilli(), []string{iv})
		if err != nil {
			res.err = err
			return res
		}
		res.crypto = append(res.crypto, groups...)
	}
	day, n, codes, err := s.store.ZeroVolumeStockDays(ctx, 5)
	if err != nil {
		res.err = err
		return res
	}
	res.stockDay, res.stockN, res.stockCodes = day, n, codes
	return res
}

func zeroVolumeDomain(scan zeroVolumeScan, at time.Time) job.HealthDomain {
	d := job.HealthDomain{Domain: job.HealthDomainZeroVolume, Label: "K 线成交量为 0", Group: job.HealthGroupConsistency,
		Affects: []string{"加密行情", "K 线读盘", "放量判断"}}
	switch {
	case !scan.done:
		d.Status, d.Detail = job.HealthIdle, "正在检查本地 K 线，稍后刷新"
		return d
	case scan.err != nil:
		return readFailure(d.Domain, d.Label, d.Group, scan.err)
	}
	var issues []string
	crypto := 0
	for _, g := range scan.crypto {
		crypto += g.Count
	}
	if crypto > 0 {
		parts := make([]string, 0, 3)
		for _, g := range scan.crypto[:min(3, len(scan.crypto))] {
			parts = append(parts, fmt.Sprintf("%s %s %s %s %d 根", g.Venue, cryptoMarketLabel(g.Market), g.Symbol, g.Interval, g.Count))
		}
		more := ""
		if len(scan.crypto) > 3 {
			more = fmt.Sprintf(" 等 %d 组", len(scan.crypto))
		}
		issues = append(issues, fmt.Sprintf("近 7 天已收盘的加密 K 线有 %d 根成交量为 0（%s%s）", crypto, strings.Join(parts, "、"), more))
	}
	if scan.stockN > 0 {
		issues = append(issues, fmt.Sprintf("A 股 %s 有 %d 只日线有开盘价或成交额、成交量却为 0（%s）", scan.stockDay, scan.stockN, strings.Join(scan.stockCodes, "、")))
	}
	if len(issues) > 0 {
		d.Status, d.Detail = job.HealthSuspect, strings.Join(issues, "；")
		return d
	}
	d.Status = job.HealthOK
	d.Latest = scan.stockDay
	d.Detail = fmt.Sprintf("近 7 天已收盘的加密 K 线（%s）与 A 股最新一天日线都没有成交量为 0 的；%s 检查", strings.Join(zeroVolumeIntervals, "、"), at.In(ds.Shanghai).Format("15:04"))
	return d
}

// indexOffDayDomain：A 股指数日线（宽基指数日线与中证官网的沪深300 收盘价、全收益、PE、中证全指成交额）里有没有落在非交易日的行。
// 有就给“清理”按钮：删掉这些行并重算温度计得分（得分表从这些指标派生）。
func indexOffDayDomain(scan zeroVolumeScan, at time.Time) job.HealthDomain {
	d := job.HealthDomain{Domain: job.HealthDomainIndexOffDays, Label: "指数日线非交易日行", Group: job.HealthGroupConsistency,
		Affects: []string{"温度计得分", "策略回测", "指数走势"}}
	switch {
	case !scan.done:
		d.Status, d.Detail = job.HealthIdle, "正在检查本地指数日线，稍后刷新"
		return d
	case scan.offDaysErr != nil:
		return readFailure(d.Domain, d.Label, d.Group, scan.offDaysErr)
	}
	rep := scan.offDays
	var gap string
	if len(rep.RefGaps) > 0 {
		dates := rep.RefGaps[:min(3, len(rep.RefGaps))]
		more := ""
		if len(rep.RefGaps) > len(dates) {
			more = fmt.Sprintf(" 等 %d 天", len(rep.RefGaps))
		}
		gap = fmt.Sprintf("上证指数 / 深证成指的日线缺 %s%s，但全市场个股日线这几天有数据，不是休市日（这几天的 %d 行指数日线不清理）",
			strings.Join(dates, "、"), more, rep.RefGapRows)
	}
	if len(rep.Rows) > 0 {
		parts := make([]string, 0, 4)
		for _, g := range rep.Groups[:min(4, len(rep.Groups))] {
			dates := g.Dates[:min(3, len(g.Dates))]
			more := ""
			if len(g.Dates) > len(dates) {
				more = fmt.Sprintf(" 等 %d 天", len(g.Dates))
			}
			parts = append(parts, fmt.Sprintf("%s（%s）%s%s", indexOffDayLabel(g), g.Source, strings.Join(dates, "、"), more))
		}
		if len(rep.Groups) > 4 {
			parts = append(parts, fmt.Sprintf("另有 %d 组", len(rep.Groups)-4))
		}
		d.Status = job.HealthSuspect
		d.Detail = fmt.Sprintf("%d 行指数日线落在休市日：%s", len(rep.Rows), strings.Join(parts, "；"))
		if gap != "" {
			d.Detail += "；另外" + gap
		}
		if len(rep.Rows) > indexOffDayRepairLimit {
			d.Detail += fmt.Sprintf("；超过 %d 行，不提供一键清理，请先人工核对", indexOffDayRepairLimit)
			return d
		}
		d.Fix = &job.HealthFix{Action: "repair.index-offdays", Label: "清理非交易日行", Estimate: "几秒钟，清理后重算温度计得分；删掉的每一行连同原值记进操作记录"}
		return d
	}
	if gap != "" {
		d.Status, d.Detail = job.HealthSuspect, gap
		return d
	}
	if rep.Checked == 0 {
		d.Status, d.Detail = job.HealthIdle, "本地还没有 A 股指数日线"
		return d
	}
	d.Status = job.HealthOK
	basis := "周末与交易日历"
	if rep.Reference {
		basis = fmt.Sprintf("周末、交易日历与上证指数 / 深证成指的开市日（%s 至 %s）", rep.RefFirst, rep.RefLast)
	}
	d.Detail = fmt.Sprintf("%d 行 A 股指数日线都落在交易日（按%s核对）；%s 检查", rep.Checked, basis, at.In(ds.Shanghai).Format("15:04"))
	return d
}

// indexOffDayRepairLimit：一次清理最多删这么多行。超过时多半是参考日线缺了一大段或判定出了问题，拒绝执行、请人工核对。
const indexOffDayRepairLimit = 200

// repairIndexOffDays 是“清理非交易日行”：当场重新检查一遍再删（不信缓存里的旧结果），然后在后台重算温度计得分。
// 删的只是休市日那一行，同一指数的真实交易日不受影响；同步层已不再写入这种行（csindex.ParsePerf）。
// 删掉的每一行连同原值（表、代码或指标、来源、日期、值、判定依据）写进审计明细，误删后可照着补回。
// 只能单独点按钮执行，不在“修复全部”里（前端 dataBannerModel.fixQueue）。
func (s *Server) repairIndexOffDays(ctx context.Context, res dataHealthFixResult) (dataHealthFixResult, error) {
	rep, err := s.store.FindIndexOffDays(ctx)
	if err != nil {
		return res, err
	}
	if len(rep.Rows) > indexOffDayRepairLimit {
		return res, fixUnavailableError{fmt.Sprintf("要删的指数日线有 %d 行，超过 %d 行，没有执行；请先在数据健康里核对这些日子（多半是参考指数日线缺了一段）", len(rep.Rows), indexOffDayRepairLimit)}
	}
	res.auditRows = rep.Rows
	n, err := s.store.DeleteIndexOffDays(ctx, rep.Rows)
	if err != nil {
		return res, err
	}
	c := &s.consistency
	c.mu.Lock()
	if c.scan.done {
		c.scan.offDays = store.IndexOffDayReport{Checked: rep.Checked - n, Reference: rep.Reference, RefFirst: rep.RefFirst, RefLast: rep.RefLast,
			RefGaps: rep.RefGaps, RefGapRows: rep.RefGapRows}
		c.scan.offDaysErr = nil
	}
	c.mu.Unlock()
	res.Deleted = n
	res.Message = fmt.Sprintf("已删除 %d 行落在休市日的指数日线", n)
	if n > 0 {
		s.invalidateHistoryCaches(ctx)
	}
	if n > 0 && s.goBackground(func(ctx context.Context) {
		if _, err := job.Score(ctx, s.store, s.hub, market.CN, s.now()); err != nil {
			log.Printf("清理非交易日行后重算得分失败: %v", err)
		}
		s.invalidateDataHealth()
	}) {
		res.Message += "，正在后台重算温度计得分"
	}
	log.Printf("数据健康：清理指数日线非交易日行 %d 行", n)
	return res, nil
}

// invalidateHistoryCaches 作废按“参数版本 + 最新日期”缓存的历史结果：改了历史数据而最新日期没变时，
// 这些缓存不会自己失效（策略库回测与体检、信号表现的温度计回测、模型体检）。
func (s *Server) invalidateHistoryCaches(ctx context.Context) {
	if err := s.store.ClearStrategyStats(ctx); err != nil {
		log.Printf("清空策略库回测缓存失败: %v", err)
	}
	s.trackBacktest.mu.Lock()
	s.trackBacktest.key = ""
	s.trackBacktest.mu.Unlock()
	s.modelHealthCache.mu.Lock()
	s.modelHealthCache.key = ""
	s.modelHealthCache.mu.Unlock()
}

func indexOffDayLabel(g store.IndexOffDayGroup) string {
	if g.Table == "raw_metric" {
		if def, ok := ds.Lookup(ds.MetricID(g.Key)); ok {
			return def.Name
		}
		return g.Key
	}
	for _, m := range ds.MajorIndices {
		if m.Code == g.Key {
			return m.Name + "日线"
		}
	}
	return g.Key + " 日线"
}

func cryptoMarketLabel(m string) string {
	if m == "perp" {
		return "永续"
	}
	return "现货"
}

// overseasConsistency：标普 500、纳斯达克 100 在“海外与宏观指数”（index_bar）与美股插件日线（intl_bar）两边的
// 最新日期、同一天收盘价是否一致。
func (s *Server) overseasConsistency(ctx context.Context, now time.Time) job.HealthDomain {
	d := job.HealthDomain{Domain: job.HealthDomainOverseasPair, Label: "海外指数 vs 美股插件", Group: job.HealthGroupConsistency,
		Affects: []string{"全球市场走势", "首页隔夜美股"}}
	if _, _, installed := s.us.Source(); !installed {
		d.Status, d.Detail = job.HealthDisabled, "没有安装美股插件，海外指数只有一个来源，无从对比"
		return d
	}
	from := now.In(ds.Shanghai).AddDate(0, 0, -40).Format(time.DateOnly)
	var issues, oks []string
	indexLags := false
	for _, pair := range []struct{ code, name string }{{"SPX", "标普500"}, {"NDX", "纳斯达克100"}} {
		idx, _, err := s.store.IndexBars(ctx, "global:"+pair.code, from, "9999-12-31")
		if err != nil {
			return readFailure(d.Domain, d.Label, d.Group, err)
		}
		us, err := s.store.IntlBars(ctx, job.USMarketID, pair.code, from, "")
		if err != nil {
			return readFailure(d.Domain, d.Label, d.Group, err)
		}
		latest, issue, lags, ok := compareOverseas(pair.name, idx, us, job.GlobalIndexExpected(now))
		d.Latest = max(d.Latest, latest)
		indexLags = indexLags || lags
		switch {
		case issue != "":
			issues = append(issues, issue)
		case ok:
			oks = append(oks, pair.name)
		}
	}
	switch {
	case len(issues) > 0:
		d.Status, d.Detail = job.HealthSuspect, strings.Join(issues, "；")
		if indexLags {
			d.Fix = &job.HealthFix{Action: "sync.global-indices", Label: "补齐指数", Estimate: "约 1–3 分钟"}
		}
	case len(oks) == 0:
		d.Status, d.Detail = job.HealthIdle, "两个来源还没有可对比的日线"
	default:
		d.Status, d.Detail = job.HealthOK, fmt.Sprintf("%s 两个来源都到 %s，收盘价一致", strings.Join(oks, "、"), d.Latest)
	}
	return d
}

// compareOverseas 比较同一指数两个来源的最后一根日线：日期不同时说清谁落后，同一天收盘价差超过 0.3% 算不一致。
// expected 是海外指数应有日期（job.GlobalIndexExpected）：美股收盘后（北京时间 05:00 前后）插件马上有新的一根，
// 海外指数要到 UTC 零点（北京时间 08:00）以后才该更新，这段时间海外指数已到应有日期就不算落后。
// 两边最后一天不同时，再比较共同的最后一天收盘价。ok=false 且 issue 为空表示有一边没有数据、没法比。
func compareOverseas(name string, idx []ds.IndexDailyBar, us []store.IntlBar, expected string) (latest, issue string, indexLags, ok bool) {
	if len(idx) == 0 || len(us) == 0 {
		return "", "", false, false
	}
	a, b := idx[len(idx)-1], us[len(us)-1]
	latest = max(a.Date, b.Date)
	if a.Date < b.Date && a.Date >= expected {
		// 还没到海外指数的更新时间：比较海外指数最后一天两边的收盘价。
		for i := len(us) - 1; i >= 0; i-- {
			if us[i].Date == a.Date {
				b = us[i]
				break
			}
		}
	}
	switch {
	case a.Date < b.Date:
		return latest, fmt.Sprintf("%s：海外指数日线停在 %s，美股插件已到 %s", name, a.Date, b.Date), true, false
	case a.Date > b.Date:
		return latest, fmt.Sprintf("%s：美股插件日线停在 %s，海外指数已到 %s", name, b.Date, a.Date), false, false
	case b.Close > 0 && math.Abs(a.Close/b.Close-1) > overseasCloseTolerance:
		return latest, fmt.Sprintf("%s %s 收盘价对不上：海外指数 %.2f，美股插件 %.2f", name, a.Date, a.Close, b.Close), false, false
	}
	return latest, "", false, true
}

// amountSourceTolerance：同一天沪深成交额，全市场扫描（或分钟曲线）与本地日线相差超过它算不一致。
const amountSourceTolerance = 0.03

// amountConsistency：今日页指数带、今日速览与云图共用的“成交额较上一交易日”（homeAmountFor）。
// 检查基准日是不是数据日之前的交易日（不和自己比），并把同一天的成交额与本地日线对比（两个来源）。
//
// v7 W1：数据日的本地日线要先同步齐才比。交易日收盘后到例行同步（17:30 起）跑完之前，本地日线里当天只有极速同步
// 写进去的自选、持仓与核心 ETF（12-21 17:17 主实例只有 125 亿），拿它和全市场扫描的全天比会报“差 10758%”。
// 当天的日线行数不到上一交易日的 95% 时只写“等今天的日线同步完再核对”，不算可疑。
//
// v9 L13-C：全市场日线补齐前（新装后几个小时）本地日线的合计不代表全市场，两个来源都不拿它比，显示“正在补齐”。
func (s *Server) amountConsistency(ctx context.Context) job.HealthDomain {
	snap := s.home.market.Status().Snapshot
	if snap == nil {
		return amountDomain(nil, amountDaily{})
	}
	a := s.homeAmountFor(snap)
	in := amountDaily{Running: a.Filling && s.stocksFilling(ctx)}
	if a.PrevDay != "" && !a.Daily {
		in.Prev = s.stockAmountOn(ctx, a.PrevDay)
	}
	if a.Final {
		basis := job.PrevTradingDate(a.DataDay)
		if counts, err := s.store.StockDayCounts(ctx, a.DataDay, basis); err == nil {
			in.DataRows, in.BasisRows = counts[a.DataDay], counts[basis]
		}
		if in.DataRows > 0 {
			in.Data = s.stockAmountOnRows(ctx, a.DataDay, in.DataRows)
		}
	}
	return amountDomain(&a, in)
}

// amountDaily 是本地日线这一侧：基准日、数据日的全天成交额（没有或不需要比时为 0），以及数据日与它上一个交易日的日线行数。
type amountDaily struct {
	Prev, Data          float64
	DataRows, BasisRows int
	Running             bool // 后台正在补全市场日线
}

// amountDailyComplete：数据日的本地日线是否已经同步齐：行数达到上一交易日的 95%，并且不少于 A 股在市只数的下限
// （新装时两天都只有几十行，只看比例会当成已经齐了）。
func amountDailyComplete(in amountDaily) bool {
	return in.DataRows >= job.HealthStockUniverseMin && float64(in.DataRows) >= job.HealthStockCoverageOK*float64(in.BasisRows)
}

// stocksFilling 报告后台是不是正在补全市场日线（首次初始化的这一阶段没做完，或同步任务正在跑）。
func (s *Server) stocksFilling(ctx context.Context) bool {
	return s.domainFilling(ctx, job.HealthDomainStocks, "stocks")
}

// domainFilling 报告某个数据域是不是正在补：有这个域的后台任务在跑，或首次初始化的 phase 阶段还没做完。
func (s *Server) domainFilling(ctx context.Context, domain, phase string) bool {
	if s.runner == nil {
		return false
	}
	if cur := s.runner.Current(); cur != nil && cur.State == "running" && slices.Contains(syncingDomains(cur.Kind), domain) {
		return true
	}
	return s.opt.Init != nil && s.opt.Init.Filling(ctx, phase)
}

// amountRecover：不能一键修的情况写清楚什么时候自动恢复。
const (
	amountRecoverSelf   = "下一轮全市场扫描（盘中每分钟）重新判断"
	amountRecoverCurve  = "下个交易日开盘后换新基准，自动消失"
	amountRecoverSource = "数据源口径不同；下个交易日换日后不再比，连续几天对不上再到“高级维护 · 多源核对”查"
)

// amountDomain：in 是本地日线一侧（见 amountDaily）。
func amountDomain(a *homeAmount, in amountDaily) job.HealthDomain {
	prevDaily, dataDaily := in.Prev, in.Data
	d := job.HealthDomain{Domain: job.HealthDomainAmountPair, Label: "成交额较上一交易日", Group: job.HealthGroupConsistency,
		Affects: []string{"今日页指数带", "今日速览", "云图"}}
	if a == nil {
		d.Status, d.Detail = job.HealthIdle, "首页全市场扫描还没有结果"
		return d
	}
	d.Latest = a.DataDay
	if a.Filling {
		lack := fmt.Sprintf("上一交易日本地只有 %d 只股票的日线（至少要 %d 只才能代表全市场）", a.DailyStocks, a.DailyNeed)
		if in.Running {
			// 影响只是暂时不比：标成“补齐中”，不计入问题。
			d.Status, d.Syncing, d.Detail = job.HealthPartial, true, "正在补齐全市场日线："+lack+"，补齐前不比放量缩量"
			return d
		}
		d.Status, d.Detail = job.HealthIdle, lack+"，先不比放量缩量；全市场日线补齐后自动恢复"
		return d
	}
	if a.PrevDay == "" {
		d.Status, d.Detail = job.HealthIdle, "还没有上一交易日的成交额，暂时比不了"
		return d
	}
	var issues, recover []string
	if a.PrevDay >= a.DataDay {
		issues = append(issues, fmt.Sprintf("基准日 %s 不早于数据日 %s（在和自己比）", a.PrevDay, a.DataDay))
		recover = append(recover, amountRecoverSelf)
	}
	if prevDaily > 0 && math.Abs(a.PrevTotal/prevDaily-1) > amountSourceTolerance {
		issues = append(issues, fmt.Sprintf("%s 全天成交额：分钟曲线 %s、本地日线 %s，差 %.1f%%", a.PrevDay, yuanYi(a.PrevTotal), yuanYi(prevDaily), (a.PrevTotal/prevDaily-1)*100))
		recover = append(recover, amountRecoverCurve)
	}
	pending := a.Final && in.DataRows > 0 && !amountDailyComplete(in)
	if !pending && dataDaily > 0 && math.Abs(a.Today/dataDaily-1) > amountSourceTolerance {
		issues = append(issues, fmt.Sprintf("%s 全天成交额：全市场扫描 %s、本地日线 %s，差 %.1f%%", a.DataDay, yuanYi(a.Today), yuanYi(dataDaily), (a.Today/dataDaily-1)*100))
		recover = append(recover, amountRecoverSource)
	}
	if len(issues) > 0 {
		d.Status, d.Detail, d.Recover = job.HealthSuspect, strings.Join(issues, "；"), strings.Join(recover, "；")
		return d
	}
	d.Status = job.HealthOK
	wait := ""
	if pending {
		wait = fmt.Sprintf("；本地日线 %s 还没同步完（%d 只，上一交易日 %d 只），例行同步（交易日 17:30 起）跑完后再核对两个来源的全天成交额", a.DataDay, in.DataRows, in.BasisRows)
	}
	r, ok := a.Change()
	switch {
	case !ok:
		d.Detail = fmt.Sprintf("盘中还没有可比的分钟曲线，只给上一交易日 %s 全天 %s", a.PrevDay, yuanYi(a.PrevTotal))
	case a.Comparable:
		d.Detail = fmt.Sprintf("%s 截至扫描时刻较 %s 同一时刻 %+.1f%%；指数带、今日速览与云图同一口径", a.DataDay, a.PrevDay, r*100)
	default:
		d.Detail = fmt.Sprintf("%s 全天较 %s 全天 %+.1f%%；指数带、今日速览与云图同一口径", a.DataDay, a.PrevDay, r*100)
	}
	d.Detail += wait
	return d
}

// stockAmountOn 是本地日线里某一天的沪深 A 股全天成交额（没有那一天、或只数不够代表全市场时为 0；10 分钟缓存）。
func (s *Server) stockAmountOn(ctx context.Context, day string) float64 {
	return s.stockAmountOnRows(ctx, day, -1)
}

// stockAmountOnRows 同 stockAmountOn；rows ≥ 0 时缓存只在那一天的日线行数没变时沿用（同步写进新行后立刻重查）。
func (s *Server) stockAmountOnRows(ctx context.Context, day string, rows int) float64 {
	t, err := time.Parse(time.DateOnly, day)
	if err != nil {
		return 0
	}
	c := &s.consistency
	now := s.now()
	c.mu.Lock()
	if e, ok := c.dailyAmount[day]; ok && now.Sub(e.at) < consistencyScanTTL && (rows < 0 || e.rows == rows) {
		c.mu.Unlock()
		return e.v
	}
	c.mu.Unlock()
	before, _ := strconv.Atoi(t.AddDate(0, 0, 1).Format("20060102"))
	total, d, stocks, err := s.store.PrevDayStockAmount(ctx, before)
	if err != nil {
		return 0
	}
	if formatDayInt(d) != day || stocks < s.dailyAmountNeed(ctx) {
		total = 0
	}
	c.mu.Lock()
	if c.dailyAmount == nil || len(c.dailyAmount) > 16 {
		c.dailyAmount = map[string]cachedAmount{}
	}
	c.dailyAmount[day] = cachedAmount{v: total, at: now, rows: rows}
	c.mu.Unlock()
	return total
}

func yuanYi(v float64) string { return fmt.Sprintf("%.0f 亿", v/1e8) }

// volumeConsistency：首页“放量”倍数在休市时段是否随时钟变化（见 recordVolumePrint）。
func (s *Server) volumeConsistency(ctx context.Context) job.HealthDomain {
	d := job.HealthDomain{Domain: job.HealthDomainVolumeDrift, Label: "放量倍数（休市时段不变）", Group: job.HealthGroupConsistency,
		Affects: []string{"首页“我的”", "K 线读盘"}}
	day, n, drifts := s.home.myday.volumePrint()
	d.Latest = day
	switch {
	case n == 0:
		d.Status, d.Detail = job.HealthIdle, "收盘后或休市日打开首页“我的”后开始记录"
	case len(drifts) > 0:
		parts := make([]string, 0, 3)
		for _, dr := range drifts[max(0, len(drifts)-3):] {
			name := s.securityName(ctx, dr.Code)
			if name == "" {
				name = dr.Code
			}
			parts = append(parts, fmt.Sprintf("%s %.2f→%.2f 倍（%s）", name, dr.From, dr.To, dr.At))
		}
		d.Status = job.HealthSuspect
		d.Detail = fmt.Sprintf("%s 的放量倍数在休市时段变了 %d 次：%s", day, len(drifts), strings.Join(parts, "；"))
	default:
		d.Status = job.HealthOK
		d.Detail = fmt.Sprintf("已收盘交易日 %s：%d 只自选与持仓的放量倍数在休市时段没有变化，与 K 线读盘同一口径", day, n)
	}
	return d
}

func intradayDomain(bars []intradayCount, at time.Time) job.HealthDomain {
	d := job.HealthDomain{Domain: job.HealthDomainIntradayBars, Label: "分时根数", Group: job.HealthGroupConsistency,
		Affects: []string{"看盘分时", "美股看盘"}}
	if len(bars) == 0 {
		d.Status, d.Detail = job.HealthIdle, "正在核对最近一个交易日的 1 分钟线根数，稍后刷新"
		return d
	}
	var issues, oks []string
	for _, b := range bars {
		label := fmt.Sprintf("%s %s %s", b.Market, b.Symbol, b.Day)
		switch {
		case b.Err != "":
			issues = append(issues, fmt.Sprintf("%s 1 分钟线取不到：%s", label, b.Err))
		case float64(b.Got) < intradayShortRatio*float64(b.Want):
			issues = append(issues, fmt.Sprintf("%s 1 分钟线只有 %d / %d 根", label, b.Got, b.Want))
		default:
			oks = append(oks, fmt.Sprintf("%s %d / %d 根", label, b.Got, b.Want))
		}
		d.Latest = max(d.Latest, b.Day)
	}
	if len(issues) > 0 {
		d.Status, d.Detail = job.HealthSuspect, strings.Join(issues, "；")
		return d
	}
	d.Status = job.HealthOK
	d.Detail = "1 分钟线完整：" + strings.Join(oks, "；") + "；" + at.In(ds.Shanghai).Format("15:04") + " 核对"
	return d
}

// probeIntradayCounts 联网核对参考证券最近一个已收盘交易日的 1 分钟线根数（每 30 分钟最多一次，每个市场一个请求）。
// A 股交易日 09:15–15:30 不查（今天这段还没走完；午休时最新 240 根里一半是今天的，会误报“不足”）。
func (s *Server) probeIntradayCounts(ctx context.Context, now time.Time) []intradayCount {
	var out []intradayCount
	local := now.In(ds.Shanghai)
	isOpen := func(date string) bool {
		open, err := s.store.IsTradingDay(ctx, date)
		return err == nil && open
	}
	if s.intraday != nil && cnIntradayProbeAllowed(local, isOpen) {
		day := volumeModeAt(local, isOpen).Closed
		c := intradayCount{Market: "A 股", Symbol: cnIntradayProbe, Day: day, Want: 240}
		bars, _, _, err := s.intraday.fetchTDXIntraday(cnIntradayProbe, types.KLINE_TYPE_1MIN, 0, 240)
		if err != nil {
			c.Err = "通达信分钟线请求失败"
		}
		for _, b := range bars {
			if time.Unix(b.T, 0).In(ds.Shanghai).Format(time.DateOnly) == day {
				c.Got++
			}
		}
		out = append(out, c)
	}
	if src, _, installed := s.us.Source(); installed && src != nil {
		var last *intradaySession
		for _, iv := range s.usSessionDays(ctx, now, 2) {
			if !iv.Close.After(now) {
				last = &intradaySession{open: iv.Open, close: iv.Close}
			}
		}
		if last != nil {
			sym := usIntradayProbe
			if watched, err := s.store.IntlWatched(ctx, store.SecUS); err == nil && len(watched) > 0 {
				sym = watched[0].Code
			}
			c := intradayCount{Market: "美股", Symbol: sym, Day: market.USMeta.LocalDate(last.open), Want: int(last.close.Sub(last.open) / time.Minute)}
			bars, err := src.IntradayBars(ctx, job.USMarketID, sym, "1m", last.open.UnixMilli(), last.close.UnixMilli())
			if err != nil {
				c.Err = "美股插件分钟线请求失败"
			}
			for _, b := range bars {
				if b.T >= last.open.UnixMilli() && b.T < last.close.UnixMilli() {
					c.Got++
				}
			}
			out = append(out, c)
		}
	}
	return out
}

type intradaySession struct{ open, close time.Time }

// cnIntradayProbeAllowed：A 股分时根数只在今天这段走完（15:30 以后）或不交易的时候核对。
func cnIntradayProbeAllowed(local time.Time, isOpen func(string) bool) bool {
	if !isOpen(local.Format(time.DateOnly)) {
		return true
	}
	m := local.Hour()*60 + local.Minute()
	return m < 9*60+15 || m >= 15*60+30
}

// 修复完成后立即重新统计，不等十分钟的后台扫表。
func (s *Server) afterMultiplierRepair(ctx context.Context, changed bool) {
	if changed {
		s.invalidateHistoryCaches(ctx)
	}
	suspects, err := s.store.SuspectMultipliers(ctx)
	c := &s.consistency
	c.mu.Lock()
	c.repairGen++
	c.scan.multCount, c.scan.multErr = len(suspects), err
	c.mu.Unlock()
	s.invalidateDataHealth()
}
