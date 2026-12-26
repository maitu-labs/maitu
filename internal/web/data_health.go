package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/plugin"
	"market-thermometer/internal/store"
)

// 数据健康中心（V4，方案 11.3）：GET /api/data/health 按数据域返回状态、覆盖率、影响范围、最近错误与修复动作；
// POST /api/data/health/fix 触发对应任务。结果缓存 60 秒（任务开始或结束时立即失效），不拖慢首页与顶栏。

const dataHealthTTL = 60 * time.Second

type dataHealthResponse struct {
	GeneratedAt  string             `json:"generatedAt"`
	Status       string             `json:"status"`   // 总体状态：最严重的问题（ok 表示全部正常）
	Problems     int                `json:"problems"` // 有问题的数据域数（正在补齐的不算）
	Critical     bool               `json:"critical"` // 仓位建议依赖的数据缺失（顶栏状态点显示红色）
	Initializing bool               `json:"initializing"`
	InitPaused   bool               `json:"initPaused,omitempty"`
	InitPhase    string             `json:"initPhase,omitempty"`
	Expected     string             `json:"expected"`
	Domains      []job.HealthDomain `json:"domains"`
}

type dataHealthCache struct {
	mu    sync.Mutex
	value dataHealthResponse
	at    time.Time
	key   string
	// 覆盖率骤降检查要按日期数全市场日线（SQLite 回退下要扫全表），只在日线有变化时重算。
	dayKey    string
	dayCounts map[string]int
	// gen 每次作废时加 1：正在算的那一份若开始于作废之前，算完只给当次请求用，不当成新结果缓存。
	gen int
	// “只有收盘价”的日线要按代码数全表（两次分组计数），10 分钟或任务状态变化时在后台重算（见 ohlcSummary）。
	ohlcKey     string
	ohlcAt      time.Time
	ohlc        store.OHLCGapSummary
	ohlcErr     error
	ohlcRunning bool
}

const ohlcHealthTTL = 10 * time.Minute

func (s *Server) invalidateDataHealth() {
	s.dataHealth.mu.Lock()
	s.dataHealth.at = time.Time{}
	s.dataHealth.gen++
	s.dataHealth.mu.Unlock()
}

type healthProgress struct {
	key    string
	init   job.InitStatus
	boards job.BoardProgress
}

// healthProgress：后台任务开始、结束或初始化状态变化时缓存立即失效。
func (s *Server) healthProgress(ctx context.Context) healthProgress {
	var progress healthProgress
	key := "-" + s.runner.TotalReturnProgress().Message
	if cur := s.runner.Current(); cur != nil {
		key += fmt.Sprintf("%d:%s", cur.ID, cur.State)
		if cur.Phase == "derived" {
			key += ":derived"
		}
	}
	if s.opt.Init != nil {
		st := s.opt.Init.Snapshot(ctx)
		progress.init = st
		key += "|" + st.State + ":" + st.Current
	}
	if b := s.opt.Boards; b != nil { // 行业板块不是任务槽里的任务：开始、行业分类就绪、结束时也要重算
		p := b.Progress(ctx)
		progress.boards = p
		key += fmt.Sprintf("|b:%v:%v", p.Running, p.Ready)
	}
	if n := s.us.Earnings().RetryCount(); n > 0 { // 美股财报日的重试开始、有结果时
		key += fmt.Sprintf("|us:%d", n)
	}
	progress.key = key
	return progress
}

func (s *Server) cachedDataHealth(ctx context.Context) dataHealthResponse {
	return s.healthFor(ctx, s.now(), s.healthProgress(ctx))
}

func (s *Server) healthFor(ctx context.Context, now time.Time, progress healthProgress) dataHealthResponse {
	key := progress.key
	s.dataHealth.mu.Lock()
	if s.dataHealth.key == key && !s.dataHealth.at.IsZero() && now.Sub(s.dataHealth.at) < dataHealthTTL {
		v := s.dataHealth.value
		s.dataHealth.mu.Unlock()
		return v
	}
	gen := s.dataHealth.gen
	s.dataHealth.mu.Unlock()
	v, _, _ := s.dataHealthGroup.Do(key, func() (any, error) {
		// 与请求无关的计算：请求取消（例如顶栏切页）不应中断它，否则下一次请求还要从头算。
		res := s.buildDataHealth(context.WithoutCancel(ctx), now, progress)
		s.dataHealth.mu.Lock()
		if s.dataHealth.gen == gen {
			s.dataHealth.value, s.dataHealth.at, s.dataHealth.key = res, now, key
		}
		s.dataHealth.mu.Unlock()
		return res, nil
	})
	return v.(dataHealthResponse)
}

func (s *Server) dataHealthGet(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.cachedDataHealth(r.Context()))
}

// readFailure 把某个数据域的本地读取失败变成一个“部分可用”的数据域，不影响其他数据域。
func readFailure(domain, label, group string, err error) job.HealthDomain {
	return job.HealthDomain{Domain: domain, Label: label, Group: group, Status: job.HealthPartial, Affects: []string{},
		Detail: "读取本地数据失败", LastError: &job.HealthError{Plain: "读取本地数据失败", Raw: job.SanitizeError(err.Error())}}
}

func (s *Server) buildDataHealth(ctx context.Context, now time.Time, progress healthProgress) dataHealthResponse {
	days, calendarErr := s.store.TradingCalendar(ctx, "", ds.LatestFinalDate(now))
	cal := job.HealthCalendar{TradingCalendar: days}
	expected := cal.HealthExpectedDate(now)
	// 页头与“全市场日线”：当天的全市场同步一完成就按当天算；其余各行仍按宽限，不提前报缺
	stockDate := cal.HealthStockDate(now, s.lastFullStocks(ctx))
	res := dataHealthResponse{GeneratedAt: now.UTC().Format(time.RFC3339), Expected: stockDate}
	hasStocks := s.runner.HasStockSource()
	var domains []job.HealthDomain
	if calendarErr != nil {
		domains = append(domains, readFailure("calendar", "交易日历", job.HealthGroupCore, calendarErr))
	}

	// 1. 个股日线（先算：广度的修复动作取决于它）
	stock := s.stockHealth(ctx, stockDate, hasStocks, cal)

	// 2. 核心指标
	inputs, err := cal.CheckCoreInputs(ctx, s.store, s.hub, market.CN, job.HealthNow(now), hasStocks)
	if err != nil {
		domains = append(domains, readFailure("core", "核心指标", job.HealthGroupCore, err))
	} else {
		for _, d := range cal.CoreHealthDomains(inputs) {
			s.decorateCore(ctx, &d, inputs, stock)
			domains = append(domains, d)
		}
		res.Critical = criticalMissing(inputs)
	}
	// v7 W1：今日例行同步（极速同步与全市场日线各自成没成功、什么时候自动重试）
	domains = append(domains, s.dailySyncHealth(ctx, now))
	if d, ok := s.temperatureHealth(ctx, expected); ok {
		domains = append(domains, d)
	}
	if d, ok := s.totalReturnHealth(ctx, expected, cal); ok {
		domains = append(domains, d)
	}

	// 3. 证券与日线
	domains = append(domains, s.nameHealth(ctx, cal), stock, s.ohlcHealth(ctx, now, hasStocks, progress.key), s.fundamentalHealth(ctx, now, hasStocks), s.valuationHealth(ctx, expected, stock))

	// 4. 指数、板块
	domains = append(domains, s.indexHealth(ctx, now, false, expected), s.indexHealth(ctx, now, true, expected), s.boardHealth(ctx, now))

	// 5. 资讯与实时行情
	domains = append(domains, s.newsHealth(ctx, now), s.quoteHealth())
	if d, ok := s.cryptoHealth(ctx, now); ok {
		domains = append(domains, d)
	}
	if d, ok := s.usEarningsHealth(ctx, now); ok { // v8：美股财报日与一致预期（us_earnings_health.go）
		domains = append(domains, d)
	}

	// 6. 数值一致性（v5-D）：两个来源对比、休市时段不该变的数、K 线量为 0、分时根数
	domains = append(domains, s.consistencyDomains(ctx, now)...)

	// 7. 外部插件（协议 v2 的 health.check 与版本不兼容提示）
	domains = append(domains, pluginHealthDomains()...)

	s.markSyncing(progress, &res, domains)
	ensureHealthExits(domains)
	for i := range domains {
		if domains[i].Affects == nil {
			domains[i].Affects = []string{}
		}
	}
	res.Domains = domains
	res.Status, res.Problems = job.HealthRollup(domains)
	return res
}

// healthRecover（v7 W1）：没有一键修复的数据域在什么时候、因为什么自动恢复。数据健康页“操作”列不留空：
// 能修的给按钮（Fix），不能手动修的写这里。数据域自己写了 Recover 的优先（例如成交额对比按原因分开写）。
var healthRecover = map[string]string{
	job.HealthDomainQuotes:       "行情源恢复后下一次请求就恢复；最近 10 分钟成功率回到 95% 以上即正常",
	job.HealthDomainVolumeDrift:  "每个已收盘交易日重新记录；换到下一个交易日后这条重新开始",
	job.HealthDomainZeroVolume:   "每 10 分钟重新扫一次：加密 K 线 7 天后滚出检查窗口，A 股日线在下一次例行同步（交易日 17:30 起）后重新核对",
	job.HealthDomainIntradayBars: "每 30 分钟重新核对一次；数据源补齐分钟线后自动消失",
	job.HealthDomainOverseasPair: "美股插件与海外指数各自例行同步后（北京时间早上）自动对齐",
	job.HealthDomainAmountPair:   amountRecoverSource,
	job.HealthDomainNews:         "下次拉取成功后自动恢复正常频率",
}

// healthRecoverFallback：其余没有专门说明的数据域。
const healthRecoverFallback = "多数数据随下一次例行同步（交易日 17:30 起）自动更新；可点右上角“重新检查”再看一次"

// ensureHealthExits 给每一条不正常、又没有一键修复的数据域补上“什么时候自动恢复”。正在补齐的写“补齐完成后自动恢复”。
func ensureHealthExits(domains []job.HealthDomain) {
	for i := range domains {
		d := &domains[i]
		if job.HealthSeverity(d.Status) == 0 || d.Recover != "" || (d.Fix != nil && !d.Syncing) {
			continue
		}
		switch {
		case d.Syncing:
			d.Recover = "后台补齐完成后自动恢复，进度见下方任务"
		case strings.HasPrefix(d.Domain, "plugin:"):
			d.Recover = "到“插件”页查看、启用或升级这个插件"
		case healthRecover[d.Domain] != "":
			d.Recover = healthRecover[d.Domain]
		default:
			d.Recover = healthRecoverFallback
		}
	}
}

// criticalMissing：沪深300 收盘价、市盈率或国债缺失时仓位建议给不出来，顶栏状态点显示红色。
func criticalMissing(inputs []job.CoreInput) bool {
	for _, in := range inputs {
		switch in.Role {
		case market.RoleClose, market.RolePE, market.RoleBondY10:
			if in.Status == job.InputMissing || in.Status == job.InputShort {
				return true
			}
		}
	}
	return false
}

func metricSourceLabel(name string) string {
	if name == "" {
		return ""
	}
	return pluginDisplayLabel(plugin.KindMetric, name)
}

func (s *Server) decorateCore(ctx context.Context, d *job.HealthDomain, inputs []job.CoreInput, stock job.HealthDomain) {
	var in job.CoreInput
	for _, item := range inputs {
		if job.CoreHealthDomainKey(item.Metric) == d.Domain {
			in = item
		}
	}
	label := metricSourceLabel(d.Source)
	if in.Role == market.RoleBreadth {
		label = "本地计算"
	} else if label == "" && s.hub != nil {
		if route := s.hub.Route(in.Metric); len(route) > 0 {
			label = metricSourceLabel(route[0])
		}
	}
	d.Source = label
	if d.Status != job.HealthOK && d.Status != job.HealthDisabled {
		d.LastError = job.DomainError(ctx, s.store, d.Domain, label)
	}
	if in.Role == market.RoleBreadth && d.Status != job.HealthOK && d.Status != job.HealthDisabled {
		if stock.Status == job.HealthOK || stock.Status == job.HealthSuspect {
			d.Fix = &job.HealthFix{Action: "sync.breadth", Label: "重算市场广度", Estimate: "约 1–3 分钟"}
		} else {
			d.Fix = stock.Fix
			d.Detail = strings.TrimSuffix(d.Detail, "。") + "（广度要等全市场日线覆盖 ≥95% 才能计算）"
		}
	}
	// 可疑规则：成交额日环比、PE 单日跳变（只看主来源，避免与估算来源混比）
	if d.Status == job.HealthOK && (in.Metric == ds.CNCSIAllAmount || in.Metric == ds.CNHS300PE) && in.Source != "" {
		points, err := s.store.LatestMetricPoints(ctx, in.Metric, in.Source, 2)
		if err == nil {
			if reason := job.SeriesJumpCheck(in.Metric, points); reason != "" {
				job.MarkSuspect(d, reason)
				d.Fix = &job.HealthFix{Action: "sync.core", Label: "重新拉取核对", Estimate: "约 1 分钟"}
			}
		}
	}
}

// totalReturnHealth：沪深300 全收益指数不参与打分，但回测的“买入持有”收益依赖它。
func (s *Server) totalReturnHealth(ctx context.Context, expected string, cal job.HealthCalendar) (job.HealthDomain, bool) {
	routed := s.hub != nil && slices.Contains(s.hub.Route(ds.CNHS300TRClose), "csindex")
	c, err := s.store.HS300TotalReturnCoverage(ctx)
	if err != nil {
		return readFailure("core.hs300_tr", "沪深300 全收益指数", job.HealthGroupCore, err), true
	}
	if !routed && c.Real == 0 && c.Estimated == "" {
		return job.HealthDomain{}, false
	}
	d := job.HealthDomain{Domain: "core.hs300_tr", Label: "沪深300 全收益指数", Group: job.HealthGroupCore, Latest: c.Latest, Expected: expected,
		Source: "中证官网实值", Affects: []string{"选股与多因子回测", "含分红对照"}, Coverage: job.Ratio(c.Real, c.Required)}
	behind := cal.TradingDaysBehind(c.Latest, expected)
	switch {
	case c.Real == 0:
		d.Status, d.Detail = job.HealthMissing, "还没有可对照的中证实值"
	case c.GapFrom != "":
		d.Status, d.Detail = job.HealthPartial, fmt.Sprintf("中证实值 %d/%d 日，首个缺口 %s", c.Real, c.Required, c.GapFrom)
	case behind > 1:
		d.Status, d.Detail = job.HealthStale, fmt.Sprintf("中证实值停在 %s，应有 %s（落后 %d 个交易日）", c.Latest, expected, behind)
	default:
		d.Status, d.Detail = job.HealthOK, fmt.Sprintf("自 %s 起 %d 个交易日均为中证实值", c.First, c.Real)
	}
	if d.Status != job.HealthOK {
		d.Note = "暂无其他实值来源"
		if c.Estimated != "" {
			if c.Real == 0 {
				d.Source = "仅有价格外推"
			}
			d.Note = "价格外推到 " + c.Estimated + "，不计入对照。" + d.Note
		}
		if p := s.runner.TotalReturnProgress(); p.Message != "" {
			if p.RetryAt.IsZero() {
				d.Detail += "。" + d.Note
				d.Note = p.Message
			} else if s.runner.TotalReturnAuto() {
				d.Recover = p.RetryAt.In(ds.Shanghai).Format("01-02 15:04 自动再试")
			} else {
				d.Recover = p.RetryAt.In(ds.Shanghai).Format("01-02 15:04 后可同步核心指标")
			}
		} else if routed && s.runner.TotalReturnAuto() {
			d.Detail += "。核心指标同步会自动补齐"
		} else if !routed {
			d.Detail += "。未启用中证官网"
		} else {
			d.Detail += "。同步核心指标时自动补齐"
		}
		if routed && d.Recover == "" {
			d.Fix = &job.HealthFix{Action: "sync.core", Label: "同步核心指标", Estimate: "约 2 分钟"}
		}
		d.LastError = job.DomainError(ctx, s.store, d.Domain, d.Source)
	}
	return d, true
}

func (s *Server) stockHealth(ctx context.Context, expected string, hasStocks bool, cal job.HealthCalendar) job.HealthDomain {
	cov, err := s.store.FreshStockCoverage(ctx, expected)
	if err != nil {
		return readFailure(job.HealthDomainStocks, "全市场日线", job.HealthGroupStocks, err)
	}
	in := job.StockHealthInput{Expected: expected, Latest: cov.Latest, Listed: cov.Total, Covered: cov.Covered, Current: cov.Current, HasSource: hasStocks}
	if cov.Covered > 0 {
		prev := cal.Previous(expected)
		dayKey := fmt.Sprintf("%s|%s|%s|%d|%d", prev, expected, cov.Latest, cov.Covered, cov.Current)
		s.dataHealth.mu.Lock()
		counts := s.dataHealth.dayCounts
		if s.dataHealth.dayKey != dayKey {
			counts = nil
		}
		s.dataHealth.mu.Unlock()
		if counts == nil {
			if counts, err = s.store.StockDayCounts(ctx, prev, expected); err == nil {
				s.dataHealth.mu.Lock()
				s.dataHealth.dayKey, s.dataHealth.dayCounts = dayKey, counts
				s.dataHealth.mu.Unlock()
			}
		}
		in.PrevCount, in.LastCount = counts[prev], counts[expected]
		var cc job.CrossCheckResult
		if ok, err := s.store.LoadJSON(ctx, job.SettingCrossCheck, &cc); err == nil && ok {
			in.CrossCheck = job.CrossCheckIssues(&cc)
		}
	}
	d := job.StockHealthDomain(in)
	d.Source = s.stockSource
	if d.Status != job.HealthOK && d.Status != job.HealthDisabled {
		d.LastError = job.DomainError(ctx, s.store, d.Domain, "")
	}
	return d
}

// ohlcSummary 返回最近一次“只有收盘价”的日线统计，不等它算完：要数两张一千七百多万行的表，普通版重启后磁盘是冷的，
// 实测要一分多钟，会把整页数据健康拖住。过期时在后台重算，还没算过时 ready=false。
func (s *Server) ohlcSummary(now time.Time, key string) (sum store.OHLCGapSummary, ready bool, err error) {
	h := &s.dataHealth
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.ohlcRunning && (h.ohlcAt.IsZero() || h.ohlcKey != key || now.Sub(h.ohlcAt) >= ohlcHealthTTL) {
		h.ohlcRunning = s.goBackground(func(ctx context.Context) {
			ctx, _ = store.WithBackgroundScan(ctx) // 页面在等的几项先取
			sum, err := s.store.StockOHLCGapSummary(ctx)
			h.mu.Lock()
			changed := err == nil && sum.Missing() != h.ohlc.Missing()
			h.ohlcRunning, h.ohlcErr = false, err
			if err == nil { // 失败时保留原来的时间：下一次重算健康结果时再试
				h.ohlc, h.ohlcKey, h.ohlcAt = sum, key, now
			}
			h.mu.Unlock()
			if changed { // 查出缺口、或缺口补上了，马上反映；没有变化时等健康结果自己到期
				s.invalidateDataHealth()
			}
		})
	}
	return h.ohlc, !h.ohlcAt.IsZero(), h.ohlcErr
}

// ohlcHealth：日线里“只有收盘价、没有开高低与成交量”的部分（K 线画不出蜡烛）。
func (s *Server) ohlcHealth(ctx context.Context, now time.Time, hasStocks bool, key string) job.HealthDomain {
	sum, ready, err := s.ohlcSummary(now, key)
	switch {
	case err != nil:
		return readFailure(job.HealthDomainOHLC, "日线开高低与成交量", job.HealthGroupStocks, err)
	case !ready:
		d := job.OHLCHealthDomain(job.OHLCHealthInput{})
		d.Status, d.Detail, d.Source = job.HealthIdle, "正在检查本地日线，稍后刷新", s.stockSource
		return d
	}
	in := job.OHLCHealthInput{Summary: sum, HasSource: hasStocks}
	var last job.OHLCBackfillResult
	if ok, err := s.store.LoadJSON(ctx, job.SettingOHLCBackfill, &last); err == nil && ok {
		in.Last = &last
	}
	var items []store.Security
	for _, c := range sum.Codes[:min(len(sum.Codes), 20)] {
		kind := store.SecStock
		if ds.KindOf(c.Code) == ds.KindFund {
			kind = store.SecFund
		}
		items = append(items, store.Security{Kind: kind, Code: c.Code})
	}
	if len(items) > 0 {
		names := s.secNames(ctx, items)
		in.Names = make(map[string]string, len(items))
		for _, it := range items {
			in.Names[it.Code] = names[it.Kind+":"+it.Code]
		}
	}
	d := job.OHLCHealthDomain(in)
	d.Source = s.stockSource
	return d
}

func (s *Server) nameHealth(ctx context.Context, cal job.HealthCalendar) job.HealthDomain {
	listed, named, err := s.store.NameCoverage(ctx)
	if err != nil {
		return readFailure(job.HealthDomainNames, "证券清单与名称", job.HealthGroupStocks, err)
	}
	refreshed := ""
	if at, err := s.store.Setting(ctx, job.SettingNamesAt); err == nil && at != "" {
		if t, err := time.Parse(time.RFC3339, at); err == nil {
			refreshed = t.In(ds.Shanghai).Format("2006-01-02 15:04")
		}
	}
	listDay, behind := cal.StockListReuse(ctx, s.store)
	d := job.NameHealthDomain(listed, named, refreshed)
	d.Source = "通达信证券清单"
	job.MarkStockListReused(&d, listDay, behind)
	if d.Status != job.HealthOK {
		d.LastError = job.DomainError(ctx, s.store, d.Domain, "")
	}
	return d
}

func (s *Server) fundamentalHealth(ctx context.Context, now time.Time, hasStocks bool) job.HealthDomain {
	quarter := latestRequiredReport(now.In(ds.Shanghai))
	d := job.HealthDomain{Domain: job.HealthDomainFundamental, Label: "财报与现金分红", Group: job.HealthGroupStocks, Expected: quarter,
		Source: "东方财富数据中心", Affects: []string{"选股（财务因子、财报类预设）", "预设回测", "因子研究（质量、成长）", "分红除权"}}
	tdx := s.runner.ValuationSourceName() == "tdx"
	if tdx {
		d.Source = "通达信专业财务数据（全市场历史）+ 东方财富数据中心（重点股票）"
	}
	reports, err := s.store.FreshFundamentalCoverage(ctx, quarter)
	if err != nil {
		return readFailure(d.Domain, d.Label, d.Group, err)
	}
	stocks, err := s.store.FreshStockCoverage(ctx, quarter)
	if err != nil {
		return readFailure(d.Domain, d.Label, d.Group, err)
	}
	universe := max(stocks.Total, job.HealthStockUniverseMin)
	d.Latest = reports.Report
	d.Coverage = job.Ratio(reports.Current, universe)
	fix := &job.HealthFix{Action: "sync.fundamentals", Label: "同步财报", Estimate: "约 10–30 分钟（后台进行）"}
	if tdx { // 全市场财报来自通达信财务文件，与个股估值同一个任务
		fix = &job.HealthFix{Action: "sync.valuation", Label: "补齐全市场财报", Estimate: "首次约 1 小时，之后几分钟（后台进行）"}
	}
	switch {
	case reports.Covered == 0:
		d.Status, d.Detail, d.Fix = job.HealthMissing, "还没有同步财报与分红", fix
	case float64(reports.Current) < 0.8*float64(universe):
		d.Status, d.Fix = job.HealthPartial, fix
		d.Detail = fmt.Sprintf("已过披露期限的报告期 %s，只有 %d / %d 只股票有这期财报", quarter, reports.Current, universe)
	default:
		d.Status = job.HealthOK
		d.Detail = fmt.Sprintf("%d 只股票已有 %s 报告期财报", reports.Current, quarter)
	}
	if reports.First != "" && reports.First < quarter {
		d.Detail += fmt.Sprintf("；历史财报自 %s 起（%d 只股票）", reports.First, reports.Covered)
	}
	if failures, _ := s.store.Setting(ctx, job.SettingFirstBackfill+".fundamentals.done.failures"); failures != "" && failures != "0" && d.Status != job.HealthOK {
		d.LastError = &job.HealthError{Plain: "自动回填连续失败 " + failures + " 次，已暂停自动重试"}
	}
	return d
}

// indexHealthNote 是指数两行的口径（数据健康页 L1 悬停，≤28 字）：这里看的是收盘后入库的日线，
// 和看盘页、估值页盘中用的实时快照不是同一条链路，两边日期可能不同（v5 终审 P2-10）。
const indexHealthNote = "看本地指数日线库（收盘后入库），不是看盘页的实时快照"

func (s *Server) indexHealth(ctx context.Context, now time.Time, global bool, expected string) job.HealthDomain {
	d := job.HealthDomain{Domain: job.HealthDomainCNIndices, Label: "境内宽基指数", Group: job.HealthGroupOther, Expected: expected,
		Affects: []string{"指数走势", "风格罗盘", "估值雷达"}, Note: indexHealthNote}
	action := "sync.cn-indices"
	if global {
		d = job.HealthDomain{Domain: job.HealthDomainGlobal, Label: "海外与宏观指数", Group: job.HealthGroupOther,
			Expected: job.GlobalIndexExpected(now), Affects: []string{"全球市场走势"}, Note: indexHealthNote}
		action = "sync.global-indices"
	}
	dates, err := s.store.LatestIndexDates(ctx)
	if err != nil {
		return readFailure(d.Domain, d.Label, d.Group, err)
	}
	total, covered, current := 0, 0, 0
	var lagging []string
	for _, def := range ds.StrategyIndices() {
		if (def.Global != nil) != global {
			continue
		}
		total++
		last := dates[def.Code]
		if def.Code == "000300" {
			// 沪深300 的指数日线是 index_bar 与核心指标“沪深300 收盘价”合并读（见 job.loadStrategyIndex 的 withLegacyHS300Closes），
			// 合并后已到最新时不再补 index_bar，所以 index_bar 里的 000300 会停在核心指标落后的那天。按合并后的最新日期算，
			// 与数据新鲜度（data_freshness.go）同一口径（v5 终审 P2-10：此前只在 index_bar 没有 000300 时才看核心指标）。
			core, _ := s.store.LastDate(ctx, ds.CNHS300Close)
			last = max(last, core)
		}
		if last != "" {
			covered++
			d.Latest = max(d.Latest, last)
		}
		if last != "" && last >= d.Expected {
			current++
		} else if last == "" {
			lagging = append(lagging, def.Name+"（没有日线）")
		} else {
			lagging = append(lagging, def.Name+"（停在 "+last+"）")
		}
	}
	d.Coverage = job.Ratio(current, total)
	switch {
	case total == 0:
		d.Status = job.HealthDisabled
	case covered == 0:
		d.Status, d.Detail = job.HealthMissing, "还没有指数日线"
	case current == 0:
		d.Status, d.Detail = job.HealthStale, fmt.Sprintf("%d 个指数的日线都停在 %s 之前", covered, d.Expected)
	case current < total:
		d.Status, d.Detail = job.HealthPartial, fmt.Sprintf("%d / %d 个指数已更新到 %s；落后：%s", current, total, d.Expected, laggingSummary(lagging, 3))
	default:
		d.Status = job.HealthOK
	}
	if d.Status != job.HealthOK && d.Status != job.HealthDisabled && s.indexWarmup != nil {
		d.Fix = &job.HealthFix{Action: action, Label: "补齐指数", Estimate: "约 1–3 分钟"}
	}
	return d
}

func (s *Server) boardHealth(ctx context.Context, now time.Time) job.HealthDomain {
	d := job.HealthDomain{Domain: job.HealthDomainBoards, Label: "行业与概念板块", Group: job.HealthGroupOther, Source: "通达信",
		Affects: []string{"行业热力", "选股行业筛选", "个股所属行业"}}
	count, err := s.store.BoardCount(ctx)
	if err != nil {
		return readFailure(d.Domain, d.Label, d.Group, err)
	}
	var last time.Time
	if v, err := s.store.Setting(ctx, job.SettingTDXBoardsSync); err == nil && v != "" {
		if ms, err := strconv.ParseInt(v, 10, 64); err == nil && ms > 0 {
			last = time.UnixMilli(ms)
		}
	}
	if count == 0 && s.opt.Boards == nil {
		d.Status, d.Detail = job.HealthDisabled, "板块同步未启用（服务以 -schedule=false 运行）"
		return d
	}
	d = job.DailyRefreshDomain(d, count, last, now, 48*time.Hour)
	if d.Status == job.HealthMissing {
		d.Detail = "还没有同步行业与概念板块"
	} else if last.IsZero() && d.Status != job.HealthOK { // 新装：行业分类已先落库，概念板块这一轮还没取完
		d.Status, d.Detail = job.HealthPartial, "行业分类已就绪，概念板块还没有同步完"
	}
	if d.Status != job.HealthOK {
		if s.opt.Boards != nil {
			d.Fix = &job.HealthFix{Action: "sync.boards", Label: "重新同步板块", Estimate: "行业分类约 3 分钟，概念板块约 10–20 分钟（后台进行）"}
		}
		if h := s.hostHealth(ctx, "tdx-mac"); h != nil && !h.Healthy() {
			e := &job.HealthError{Plain: "通达信板块接口最近一次请求失败", Raw: fmt.Sprintf("tdx-mac 最近状态 %d，耗时 %d ms", h.LastStatus, h.LastMs)}
			if !h.LastAt.IsZero() {
				e.At = h.LastAt.UTC().Format(time.RFC3339)
			}
			d.LastError = e
		}
	}
	return d
}

func (s *Server) hostHealth(ctx context.Context, host string) *ds.SourceHealth {
	items, err := s.store.SourceHealth(ctx)
	if err != nil {
		return nil
	}
	for _, item := range items {
		if item.Host == host {
			return &item
		}
	}
	return nil
}

// newsStaleAfter：7×24 快讯源正常时几分钟就有新条目；超过这么久没有任何新资讯视为过期。
const newsStaleAfter = 12 * time.Hour

func (s *Server) newsHealth(ctx context.Context, now time.Time) job.HealthDomain {
	d := job.HealthDomain{Domain: job.HealthDomainNews, Label: "资讯源", Group: job.HealthGroupFeeds, Affects: []string{"快讯", "重要资讯通知", "个股资讯"}}
	var sources []string
	var reports []job.NewsSourceReport
	if s.opt.News != nil {
		sources = s.opt.News.ActiveSources()
		reports = s.opt.News.Reports()
	}
	d.Source = strings.Join(sources, "、")
	if len(sources) == 0 {
		d.Status, d.Detail = job.HealthDisabled, "没有启用资讯源"
		return d
	}
	latest, count, err := s.store.LatestNewsTime(ctx)
	if err != nil {
		return readFailure(d.Domain, d.Label, d.Group, err)
	}
	failed := 0
	var lastErr, failedSource string
	var failedNames []string
	for _, r := range reports {
		if r.Error != "" && slices.Contains(sources, r.Source) {
			failed++
			lastErr, failedSource = r.Error, r.Source
			detail := s.newsSourceLastSeen(ctx, r.Source, now)
			if r.RetryAt.After(now) {
				detail += "，" + r.RetryAt.In(ds.Shanghai).Format("01-02 15:04:05") + " 重试"
			}
			failedNames = append(failedNames, detail)
		}
	}
	if latest > 0 {
		d.Latest = time.UnixMilli(latest).In(ds.Shanghai).Format("2006-01-02 15:04")
	}
	// v7 W1：失败的源写出名字和上次收到它的资讯的时间，判断断的是不是自己关心的那一路。
	which := ""
	if len(failedNames) > 0 {
		which = "（" + strings.Join(failedNames, "；") + "）"
	}
	switch {
	case count == 0:
		d.Status, d.Detail = job.HealthMissing, "还没有收到任何资讯"+which
	case now.Sub(time.UnixMilli(latest)) > newsStaleAfter:
		d.Status, d.Detail = job.HealthStale, fmt.Sprintf("最新一条资讯在 %s，超过 %d 小时没有新资讯", d.Latest, int(newsStaleAfter.Hours()))+which
	case failed*2 > len(sources):
		d.Status, d.Detail = job.HealthPartial, fmt.Sprintf("%d / %d 个资讯源最近一次拉取失败%s", failed, len(sources), which)
	case failed > 0:
		d.Status, d.Minor = job.HealthPartial, true
		d.Detail = fmt.Sprintf("%d 个资讯源最近一次拉取失败%s，其余正常", failed, which)
	default:
		d.Status = job.HealthOK
	}
	if d.Status != job.HealthOK && !d.Minor {
		if failed < len(sources) {
			d.Fix = &job.HealthFix{Action: "news.fetch", Label: "立即拉取", Estimate: "约 10 秒"}
		}
		if lastErr != "" {
			d.LastError = job.NewHealthError(failedSource, lastErr, time.Time{})
		}
	}
	return d
}

// newsSourceLastSeen 写“财联社，上次收到 12-21 09:12（3 小时前）”：源的中文名 + 库里这个源最新一条资讯的时间（今天的只写时分）；
// 库里没有这个源的资讯时写“还没收到过”。
func (s *Server) newsSourceLastSeen(ctx context.Context, source string, now time.Time) string {
	label := job.NewsSourceLabel(source)
	rows, err := s.store.News(ctx, store.NewsQuery{Sources: []string{source}, Limit: 1})
	if err != nil {
		return label
	}
	if len(rows) == 0 {
		return label + "，还没收到过"
	}
	at := time.UnixMilli(rows[0].TS).In(ds.Shanghai)
	layout := "01-02 15:04"
	if at.Format(time.DateOnly) == now.In(ds.Shanghai).Format(time.DateOnly) {
		layout = "15:04"
	}
	age := now.Sub(at)
	elapsed := fmt.Sprintf("%d 分钟", max(0, int(age.Minutes())))
	if age >= 2*time.Hour {
		elapsed = fmt.Sprintf("%d 小时", int(age.Hours()))
	}
	return label + "，上次收到 " + at.Format(layout) + "（" + elapsed + "前）"
}

func (s *Server) quoteHealth() job.HealthDomain {
	source := "逐只报价"
	var stats job.QuoteStats
	if s.liveQuotes != nil {
		stats = s.liveQuotes.QuoteStats()
		source = s.liveQuotes.QuoteSourceLabel()
	}
	return job.QuoteHealthDomain(stats, source)
}

func (s *Server) cryptoHealth(ctx context.Context, now time.Time) (job.HealthDomain, bool) {
	if !s.opt.Crypto.Configured() || !s.opt.Modules.Crypto(ctx) {
		return job.HealthDomain{}, false
	}
	f, err := s.cryptoFreshness(ctx, now)
	d := job.HealthDomain{Domain: job.HealthDomainCrypto, Label: "加密行情", Group: job.HealthGroupOther, Affects: []string{"加密行情", "全球市场"}}
	if err != nil {
		return readFailure(d.Domain, d.Label, d.Group, err), true
	}
	f.classify()
	d.Latest, d.Coverage = f.Latest, job.Ratio(f.Current, f.Total)
	if len(f.Lagging) > 0 {
		d.Detail = fmt.Sprintf("%d / %d 组交易对 × 周期已是最新；落后：%s", f.Current, f.Total, laggingSummary(f.Lagging, 3))
	}
	switch f.Status {
	case "missing":
		d.Status = job.HealthMissing
	case "lagging":
		d.Status = job.HealthStale
	case "partial":
		d.Status = job.HealthPartial
	default:
		d.Status = job.HealthOK
	}
	if d.Status != job.HealthOK {
		d.Fix = &job.HealthFix{Action: "sync.crypto", Label: "同步加密行情", Estimate: "约 1–5 分钟"}
	}
	return d, true
}

// laggingSummary 列出前 n 项，其余写“等 N 项”。
func laggingSummary(items []string, n int) string {
	if len(items) <= n {
		return strings.Join(items, "、")
	}
	return strings.Join(items[:n], "、") + fmt.Sprintf(" 等 %d 项", len(items))
}

// syncingDomains：后台任务正在补齐的数据域（按任务类型）。
func syncingDomains(kind string) []string {
	core := []string{"core.hs300_close", "core.hs300_pe", "core.bond_y10", "core.amount", "core.float_mv", "core.margin_buy", "core.hs300_tr"}
	switch kind {
	case "sync", "backfill":
		return append(core, job.HealthDomainStocks, "core.breadth", job.HealthDomainNames)
	case "sync-core", "sync-fast", "init-core":
		return core
	case "derived", "init-derived":
		return initPhaseDomains("derived")
	case "breadth", "breadth-backfill", "init-stocks", "init-watchlist":
		return []string{job.HealthDomainStocks, "core.breadth"}
	case "names", "init-names", "daily-maintenance":
		return []string{job.HealthDomainNames}
	case "fundamentals", "init-fundamentals":
		return []string{job.HealthDomainFundamental}
	case "valuation", "init-valuation":
		return []string{job.HealthDomainValuation, job.HealthDomainFundamental}
	case "crosscheck", "gapfill", "crosscheck-repair":
		return []string{job.HealthDomainStocks}
	case "ohlc-backfill":
		return []string{job.HealthDomainOHLC}
	case "init-indices":
		return []string{job.HealthDomainCNIndices, job.HealthDomainGlobal}
	case "cn-index-warmup":
		return []string{job.HealthDomainCNIndices}
	case "global-index-warmup":
		return []string{job.HealthDomainGlobal}
	}
	return nil
}

// markSyncing 标出正在由后台任务（含首次初始化）补齐的数据域：不计入总体状态，修复按钮暂不显示。
func (s *Server) markSyncing(progress healthProgress, res *dataHealthResponse, domains []job.HealthDomain) {
	const paused = "首次初始化已暂停"
	busy := map[string]string{}
	for domain := range s.fixPending() {
		busy[domain] = "修复已排队，等首次初始化让出后台任务后自动开始"
	}
	if cur := s.runner.Current(); cur != nil && cur.State == "running" {
		for _, key := range syncingDomains(cur.Kind) {
			busy[key] = "后台正在同步"
		}
		if cur.Phase == "derived" {
			for _, key := range initPhaseDomains("derived") {
				busy[key] = "正在重算历史数据"
			}
		}
	}
	if progress.boards.Running {
		busy[job.HealthDomainBoards] = "后台正在同步"
	}
	if s.opt.Init != nil {
		st := progress.init
		if st.State == job.InitRunning || st.State == job.InitPaused {
			res.Initializing = st.State == job.InitRunning
			res.InitPaused = st.State == job.InitPaused
			reason := "首次初始化正在补齐"
			if res.InitPaused {
				reason = paused
			}
			for _, p := range st.Phases {
				if p.Key == st.Current {
					res.InitPhase = p.Label
				}
			}
			// 只有还没完成的阶段才算“正在补齐”：核心阶段已完成后，核心指标过期要照常报出来。
			for _, p := range st.Phases {
				if p.State == job.PhaseDone || p.State == job.PhaseSkipped || p.State == job.PhaseFailed {
					continue
				}
				for _, key := range initPhaseDomains(p.Key) {
					if _, ok := busy[key]; !ok {
						busy[key] = reason
					}
				}
			}
			// 指数阶段做过一轮仍有缺的（多半是境外行情源连不上）：初始化期间不算异常，例行同步之后会自动再试。
			for _, key := range []string{job.HealthDomainCNIndices, job.HealthDomainGlobal} {
				if _, ok := busy[key]; !ok && res.Initializing {
					busy[key] = "还没有全部更新到最新，之后会自动再试"
				}
			}
		}
	}
	if p := s.runner.TotalReturnProgress(); p.Message != "" && p.RetryAt.IsZero() {
		busy["core.hs300_tr"] = p.Message
	}
	for i := range domains {
		reason, ok := busy[domains[i].Domain]
		if !ok || job.HealthSeverity(domains[i].Status) == 0 {
			continue
		}
		domains[i].Syncing = true
		domains[i].Fix = nil
		if reason == paused {
			domains[i].Recover = "点“继续初始化”后接着补齐"
		}
		if !strings.Contains(domains[i].Detail, reason) {
			domains[i].Detail = strings.TrimSpace(reason + "。" + domains[i].Detail)
		}
	}
}

// initPhaseDomains：首次初始化各阶段负责补齐的数据域。
func initPhaseDomains(phase string) []string {
	switch phase {
	case "core":
		return []string{"core.hs300_close", "core.hs300_pe", "core.bond_y10", "core.amount", "core.float_mv", "core.margin_buy", "core.hs300_tr"}
	case "names":
		return []string{job.HealthDomainNames}
	case "indices":
		return []string{job.HealthDomainCNIndices, job.HealthDomainGlobal}
	case "stocks":
		return []string{job.HealthDomainStocks, job.HealthDomainOHLC, "core.breadth"}
	case "derived":
		return []string{"core.breadth", healthDomainTemperature}
	case "valuation":
		return []string{job.HealthDomainValuation, job.HealthDomainFundamental}
	case "fundamentals":
		return []string{job.HealthDomainFundamental}
	}
	return nil
}

// ---- 一键修复 ----

type dataHealthFixResult struct {
	Domain  string      `json:"domain"`
	Action  string      `json:"action"`
	Message string      `json:"message"`
	Job     *job.Status `json:"job,omitempty"`
	Queued  bool        `json:"queued,omitempty"`  // 已排队：等首次初始化让出任务槽后自动开始
	Deleted int         `json:"deleted,omitempty"` // 清理类修复删掉的行数
	// auditRows：清理类修复删掉的行（含原值），只写进审计明细，不回给前端。
	auditRows []store.IndexOffDayRow
}

func (s *Server) dataHealthFix(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Domain string `json:"domain"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&req); err != nil || req.Domain == "" {
		writeErr(w, http.StatusBadRequest, "请指定要修复的数据域")
		return
	}
	health := s.cachedDataHealth(r.Context())
	var domain *job.HealthDomain
	for i := range health.Domains {
		if health.Domains[i].Domain == req.Domain {
			domain = &health.Domains[i]
		}
	}
	switch {
	case domain == nil:
		writeErr(w, http.StatusNotFound, "未知的数据域")
		return
	case domain.Syncing:
		writeErr(w, http.StatusConflict, "这项数据正在后台补齐，完成后状态会自动更新")
		return
	case domain.Fix == nil:
		writeErr(w, http.StatusBadRequest, "这项数据目前不需要修复")
		return
	}
	res, err := s.runHealthFix(r.Context(), *domain)
	switch {
	case errors.Is(err, job.ErrBusy):
		msg := "后台正在运行其他同步任务，等它结束后再点一次“" + domain.Fix.Label + "”"
		if domain.Fix.Action == "sync.crypto" {
			msg = "加密行情正在同步，完成后状态会自动更新；没有好转再点一次“" + domain.Fix.Label + "”"
		} else if domain.Fix.Action == "sync.boards" {
			msg = "行业板块正在同步，完成后会自动出现，不用再点"
		} else if cur := s.runner.Current(); cur != nil && strings.HasPrefix(cur.Kind, "init-") {
			msg = "首次初始化正在占用后台任务，几秒后再点一次“" + domain.Fix.Label + "”"
		}
		writeErr(w, http.StatusConflict, msg)
		return
	case errors.Is(err, job.ErrNoStockSource):
		writeErr(w, http.StatusBadRequest, "没有配置个股数据源，无法补齐")
		return
	case errors.Is(err, job.ErrNoValuationInputs):
		writeErr(w, http.StatusBadRequest, "没有配置估值数据源（通达信 tdx），无法补齐")
		return
	case errors.Is(err, errFixUnavailable):
		// 能说清原因的（模块没开、服务正在关闭等）写原因和下一步，其余用通用说法（复评 P2-5）。
		msg := "这项修复在当前运行模式下不可用"
		var why fixUnavailableError
		if errors.As(err, &why) && why.reason != "" {
			msg = why.reason
		}
		writeErr(w, http.StatusServiceUnavailable, msg)
		return
	case err != nil:
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	s.invalidateDataHealth()
	detail := map[string]any{"action": res.Action}
	if res.Deleted > 0 {
		detail["deleted"] = res.Deleted
	}
	if len(res.auditRows) > 0 {
		detail["rows"] = res.auditRows
	}
	s.audit(r.Context(), "data.health.fix", domain.Domain, detail)
	writeJSON(w, http.StatusAccepted, res)
}

var errFixUnavailable = errors.New("fix unavailable")

// fixUnavailableError 是带白话原因的 errFixUnavailable：横幅和状态胶囊把 reason 原样显示给用户（写清为什么没启动、下一步去哪）。
type fixUnavailableError struct{ reason string }

func (e fixUnavailableError) Error() string        { return e.reason }
func (e fixUnavailableError) Is(target error) bool { return target == errFixUnavailable }

// 常见的“没有启动”原因（复评 P2-5）。
var (
	errFixShuttingDown = fixUnavailableError{"服务正在关闭或重启，稍后再点一次"}
	errFixNoBoards     = fixUnavailableError{"这台实例没有启用板块同步（没有配置通达信板块数据源）"}
	errFixNewsOff      = fixUnavailableError{"资讯抓取已关闭（启动参数 -news=off），开启后才能立即拉取"}
	errFixCryptoOff    = fixUnavailableError{"加密行情模块没有开启或没有关注的交易对，到设置里开启后再同步"}
	errFixUSOff        = fixUnavailableError{"美股插件没有安装或已停用，到插件页启用后再试"}
	errFixNoWarmup     = fixUnavailableError{"这台实例没有启用后台任务，无法补齐指数"}
)

// fixQueueWait：首次初始化的全市场分片让路后，排队的修复最多等这么久拿任务槽。
// 通达信批量请求不响应取消，分片收尾实测要几十秒到几分钟。
const fixQueueWait = 15 * time.Minute

// errFixQueued 表示修复已排队，等首次初始化让出任务槽后自动开始。
var errFixQueued = errors.New("fix queued")

// startOrQueue 启动一个占用任务槽的修复任务。首次初始化正在回填全市场日线（每片最长 5 分钟、要跑数小时）时，
// 请它提前结束本片，修复在后台排队，任务槽一空出来就自动开始；其他任务在跑时照常返回 ErrBusy。
func (s *Server) startOrQueue(domain string, start func() (*job.Status, error)) (*job.Status, error) {
	st, err := start()
	if !errors.Is(err, job.ErrBusy) || s.opt.Init == nil || !s.opt.Init.YieldSlot() {
		return st, err
	}
	s.dataHealthPendingMu.Lock()
	if s.dataHealthPending == nil {
		s.dataHealthPending = map[string]time.Time{}
	}
	s.dataHealthPending[domain] = time.Now()
	s.dataHealthPendingMu.Unlock()
	done := func() {
		s.dataHealthPendingMu.Lock()
		delete(s.dataHealthPending, domain)
		s.dataHealthPendingMu.Unlock()
		s.invalidateDataHealth()
	}
	if !s.goBackground(func(ctx context.Context) {
		defer done()
		deadline := time.NewTimer(fixQueueWait)
		defer deadline.Stop()
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-deadline.C:
				return
			case <-tick.C:
				if _, err := start(); !errors.Is(err, job.ErrBusy) {
					return
				}
			}
		}
	}) {
		done()
		return nil, errFixUnavailable
	}
	s.invalidateDataHealth()
	return nil, errFixQueued
}

// fixPending 返回仍在排队的修复（数据域 → 排队时间）。
func (s *Server) fixPending() map[string]bool {
	s.dataHealthPendingMu.Lock()
	defer s.dataHealthPendingMu.Unlock()
	out := map[string]bool{}
	for domain, at := range s.dataHealthPending {
		if time.Since(at) < fixQueueWait {
			out[domain] = true
		}
	}
	return out
}

func (s *Server) runHealthFix(ctx context.Context, d job.HealthDomain) (dataHealthFixResult, error) {
	res := dataHealthFixResult{Domain: d.Domain, Action: d.Fix.Action, Message: "已开始" + d.Fix.Label}
	if d.Fix.Estimate != "" {
		res.Message += "，" + d.Fix.Estimate
	}
	var st *job.Status
	var err error
	switch d.Fix.Action {
	case "sync.core":
		st, err = s.startOrQueue(d.Domain, func() (*job.Status, error) { return s.runner.StartSyncCore(false) })
	case "sync.stocks":
		st, err = s.startOrQueue(d.Domain, func() (*job.Status, error) { return s.runner.StartBreadth(false) })
	case "sync.breadth":
		st, err = s.startOrQueue(d.Domain, func() (*job.Status, error) { return s.runner.StartBreadth(true) })
	case "sync.names":
		st, err = s.startOrQueue(d.Domain, s.runner.StartNames)
	case "sync.ohlc":
		st, err = s.startOrQueue(d.Domain, s.runner.StartOHLCBackfill)
	case "sync.valuation":
		st, err = s.startOrQueue(d.Domain, func() (*job.Status, error) { return s.runner.StartValuation(false) })
	case "sync.fundamentals":
		if err = job.ResetFirstBackfillFailures(ctx, s.store, "fundamentals"); err == nil {
			st, err = s.startOrQueue(d.Domain, func() (*job.Status, error) { return s.runner.StartFundamentalSync("") })
		}
	case "sync.cn-indices", "sync.global-indices":
		if s.indexWarmup == nil {
			return res, errFixNoWarmup
		}
		global := d.Fix.Action == "sync.global-indices"
		if global {
			if err = job.ResetFirstBackfillFailures(ctx, s.store, "global-indices"); err != nil {
				return res, err
			}
		}
		st, err = s.startOrQueue(d.Domain, func() (*job.Status, error) { return s.indexWarmup.Start(global) })
	case "crosscheck", "gapfill":
		var cc job.CrossCheckResult
		if ok, lerr := s.store.LoadJSON(ctx, job.SettingCrossCheck, &cc); lerr != nil || !ok {
			return res, errors.Join(errFixUnavailable, lerr)
		}
		issue := job.CrossCheckIssues(&cc)
		source := ""
		if d.Fix.Action == "gapfill" {
			source = issue.GapSource
		}
		st, err = s.startOrQueue(d.Domain, func() (*job.Status, error) {
			return s.runner.StartRepairCrossCheck(source, issue.GapCodes, issue.Recheck)
		})
	case "sync.boards":
		boards := s.opt.Boards
		if boards == nil {
			return res, errFixNoBoards
		}
		if boards.Progress(ctx).Running {
			return res, job.ErrBusy
		}
		if !s.goBackground(func(ctx context.Context) {
			if _, err := boards.SyncOnce(ctx); err == nil {
				s.invalidateDataHealth()
			}
		}) {
			return res, errFixShuttingDown
		}
	case "news.fetch":
		news := s.opt.News
		if news == nil {
			return res, errFixNewsOff
		}
		if !s.goBackground(func(ctx context.Context) {
			ctx, cancel := context.WithTimeout(ctx, time.Minute)
			defer cancel()
			_, _ = news.FetchOnce(ctx)
			s.invalidateDataHealth()
		}) {
			return res, errFixShuttingDown
		}
	case "sync.crypto":
		c := s.opt.Crypto
		if !c.Configured() {
			return res, errFixCryptoOff
		}
		if c.Status().Running {
			return res, job.ErrBusy
		}
		if !s.goBackground(func(ctx context.Context) { _ = c.SyncOnce(ctx); s.invalidateDataHealth() }) {
			return res, errFixShuttingDown
		}
	case "sync.us-earnings":
		if !s.usInstalled() {
			return res, errFixUSOff
		}
		s.retryUSEarnings(ctx)
	case "repair.index-offdays":
		return s.repairIndexOffDays(ctx, res)
	default:
		return res, fmt.Errorf("未知的修复动作 %q", d.Fix.Action)
	}
	if errors.Is(err, errFixQueued) {
		res.Queued = true
		res.Message = "首次初始化正在回填全市场日线，已请它让出后台任务；“" + d.Fix.Label + "”会在它让出后自动开始（通常 1–5 分钟）"
		return res, nil
	}
	res.Job = st
	return res, err
}

// valuationHealth：个股估值（V-D）按“当天有日线的 A 股里有市值与 PB 的比例”与估值最新日期判断。
func (s *Server) valuationHealth(ctx context.Context, expected string, stock job.HealthDomain) job.HealthDomain {
	ref := expected
	if stock.Latest != "" && stock.Latest < expected {
		ref = stock.Latest
	}
	cov, err := s.store.ValuationCoverageAt(ctx, ref)
	if err != nil {
		return readFailure(job.HealthDomainValuation, "个股估值", job.HealthGroupStocks, err)
	}
	name := s.runner.ValuationSourceName()
	d := job.ValuationHealthDomain(job.ValuationHealthInput{Expected: expected, RefDate: ref, Coverage: cov, HasSource: name != ""})
	switch name {
	case "":
	case "tdx":
		d.Source = "通达信股本与专业财务数据（本地推算）"
	default:
		d.Source = name
	}
	if d.Status != job.HealthOK && d.Status != job.HealthDisabled {
		d.LastError = job.DomainError(ctx, s.store, d.Domain, "")
	}
	return d
}
