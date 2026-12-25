package job

import (
	"context"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"

	"market-thermometer/internal/config"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
)

// 数据健康中心（V4）：按“数据域”给出状态、覆盖率、影响范围、最近错误（白话 + 原文）与一键修复动作。
// 这里只放纯判定逻辑与错误记录；HTTP、缓存与修复派发在 internal/web/data_health.go。

// 数据域状态。前五种来自方案 11.3；disabled（未配置数据源）与 idle（暂无请求样本）不算问题。
const (
	HealthOK       = "ok"
	HealthStale    = "stale"   // 有数据，但最新日期落后于应有日期
	HealthMissing  = "missing" // 本地没有
	HealthPartial  = "partial" // 有一部分（历史不够、覆盖率不足、部分请求失败）
	HealthSuspect  = "suspect" // 数据齐全但看起来不对（跳变、覆盖率骤降、多源不一致）
	HealthDisabled = "disabled"
	HealthIdle     = "idle"
)

// 可疑规则阈值（方案 11.3）。
const (
	SuspectAmountRatio  = 5.0  // 成交额日环比超过 5 倍（或跌到 1/5 以下）
	SuspectPEJump       = 0.30 // PE 单日跳变超过 30%
	SuspectCoverageDrop = 0.05 // 当天覆盖率比前一天下降超过 5%

	// HealthStockUniverseMin：A 股在市股票约 5000 只以上。证券清单比这个少时按这个数算覆盖率，
	// 避免清单里只有自选的 6 只、6 只都有日线就显示“全市场日线 100%”。
	HealthStockUniverseMin = store.StockUniverseMin
	// HealthStockCoverageOK：全市场日线覆盖率门槛（方案 14.2）。
	HealthStockCoverageOK = store.StockCoverageOK
	// HealthNameCoverageOK：证券名称覆盖率门槛（方案 14.2）。
	HealthNameCoverageOK = 0.99
	// HealthQuoteSuccessOK：实时行情最近 10 分钟成功率门槛（方案 14.2）。
	HealthQuoteSuccessOK = 0.95

	// healthGrace：收盘后到例行完整同步（17:30）跑完之前，“今天的数据还没有”是正常的。
	// 健康判定按 now-3h 计算应有日期：18:30 之后今天的数据仍没到才算过期。
	healthGrace = 3 * time.Hour
)

// HealthError 是一个数据域最近一次失败：白话说明在前，原文（已脱敏、截断）折叠展示。
type HealthError struct {
	Plain string `json:"plain"`
	Raw   string `json:"raw,omitempty"`
	At    string `json:"at,omitempty"`
}

// HealthFix 是一键修复动作；Action 由 POST /api/data/health/fix 按数据域派发。
type HealthFix struct {
	Action   string `json:"action"`
	Label    string `json:"label"`
	Estimate string `json:"estimate,omitempty"`
}

// HealthDomain 是一个数据域的健康状态（GET /api/data/health 的 domains[]）。
type HealthDomain struct {
	Domain    string       `json:"domain"`
	Label     string       `json:"label"`
	Group     string       `json:"group"`
	Status    string       `json:"status"`
	Latest    string       `json:"latest,omitempty"`
	Expected  string       `json:"expected,omitempty"`
	Coverage  *float64     `json:"coverage"` // 0–1；不适用时为 null
	Source    string       `json:"source,omitempty"`
	Affects   []string     `json:"affects"`
	Detail    string       `json:"detail,omitempty"` // 白话：缺什么、为什么
	Note      string       `json:"note,omitempty"`   // 口径说明（前端放在数据项名称的 L1 悬停里，≤28 字）
	LastError *HealthError `json:"lastError,omitempty"`
	Fix       *HealthFix   `json:"fix,omitempty"`
	Syncing   bool         `json:"syncing,omitempty"` // 正在由后台任务补齐：不计入总体状态
	// Recover（v7 W1）：没有一键修复时写清楚什么时候、因为什么自动恢复（数据健康页“操作”列不留空）。
	Recover string `json:"recover,omitempty"`
	// Minor：影响很小（例如个别美股取不到财报日、其余正常），只在数据健康页列出，不计入总体状态与问题数，
	// 首页横幅、顶栏不提示——点了重试也未必消得掉的提示不该一直挂着。
	Minor bool `json:"minor,omitempty"`
}

// 非核心指标的数据域键。
const (
	HealthDomainStocks      = "stocks.daily"
	HealthDomainNames       = "securities.names"
	HealthDomainCrossCheck  = "stocks.crosscheck"
	HealthDomainFundamental = "fundamentals"
	HealthDomainCNIndices   = "indices.cn"
	HealthDomainGlobal      = "indices.global"
	HealthDomainBoards      = "boards.industry"
	HealthDomainNews        = "news.sources"
	HealthDomainQuotes      = "realtime.quotes"
	HealthDomainCrypto      = "crypto.klines"
	HealthDomainValuation   = "stocks.valuation"
	HealthDomainOHLC        = "stocks.ohlc"
	HealthDomainUSEarnings  = "us.earnings" // v8：美股财报日与一致预期
	// v5-D 数值一致性
	HealthDomainOverseasPair = "consistency.overseas"
	HealthDomainVolumeDrift  = "consistency.volume"
	HealthDomainZeroVolume   = "consistency.zero-volume"
	HealthDomainIntradayBars = "consistency.intraday"
	HealthDomainAmountPair   = "consistency.amount"
	HealthDomainIndexOffDays = "consistency.index-offdays"
)

// 数据域分组（前端按组展示）。
const (
	HealthGroupCore   = "核心指标"
	HealthGroupStocks = "证券与日线"
	HealthGroupFeeds  = "资讯与行情"
	// HealthGroupConsistency：同一指标两个来源对比、休市时段不该变的数、K 线量为 0、分时根数（v5-D）。
	HealthGroupConsistency = "数值一致性"
	HealthGroupOther       = "其他"
)

// HealthSeverity 越大越严重；不算问题的状态为 0。
func HealthSeverity(status string) int {
	switch status {
	case HealthMissing:
		return 4
	case HealthStale:
		return 3
	case HealthPartial:
		return 2
	case HealthSuspect:
		return 1
	}
	return 0
}

// HealthRollup 返回总体状态（最严重的问题）与问题数；正在后台补齐的、影响很小的（Minor）数据域不计入。
func HealthRollup(domains []HealthDomain) (status string, problems int) {
	status = HealthOK
	for _, d := range domains {
		if d.Syncing || d.Minor || HealthSeverity(d.Status) == 0 {
			continue
		}
		problems++
		if HealthSeverity(d.Status) > HealthSeverity(status) {
			status = d.Status
		}
	}
	return status, problems
}

// HealthExpectedDate 返回健康判定用的应有交易日（含收盘后宽限，见 healthGrace）。
func HealthExpectedDate(now time.Time) string { return expectedTradingDate(now.Add(-healthGrace)) }

// HealthStockDate 是全市场日线的应有交易日：平时同 HealthExpectedDate；synced（最近一次成功的全市场日线任务的开始时刻，
// 没有时为零值）已经覆盖到更新的交易日时按它算，当天同步完成后不必等到 18:30 才换日。
func HealthStockDate(now, synced time.Time) string {
	expected := HealthExpectedDate(now)
	if synced.IsZero() || synced.After(now) {
		return expected
	}
	return max(expected, expectedTradingDate(synced))
}

// HealthNow 是传给 CheckCoreInputs 的判定时刻（含宽限）。
func HealthNow(now time.Time) time.Time { return now.Add(-healthGrace) }

// PrevTradingDate 返回 date 之前的最近一个交易日（工作日去掉内置休市）。
func PrevTradingDate(date string) string {
	day, err := time.Parse(time.DateOnly, date)
	if err != nil {
		return ""
	}
	for range 15 {
		day = day.AddDate(0, 0, -1)
		d := day.Format(time.DateOnly)
		if day.Weekday() != time.Saturday && day.Weekday() != time.Sunday && !store.IsBuiltInClosure(d) {
			return d
		}
	}
	return ""
}

// TradingDaysBehind 返回 latest 落后 expected 的交易日数（latest 为空时返回 -1）。
func TradingDaysBehind(latest, expected string) int {
	if latest == "" {
		return -1
	}
	return tradingDaysAfter(latest, expected)
}

func ratio(n, d int) *float64 {
	if d <= 0 {
		return nil
	}
	v := math.Min(1, float64(n)/float64(d))
	return &v
}

// Ratio 是 n/d（封顶 1）；d<=0 时返回 nil（前端显示“不适用”）。
func Ratio(n, d int) *float64 { return ratio(n, d) }

// ---- 核心指标 ----

var coreHealthDomain = map[market.Role]string{
	market.RoleClose:     "core.hs300_close",
	market.RolePE:        "core.hs300_pe",
	market.RoleBondY10:   "core.bond_y10",
	market.RoleAmount:    "core.amount",
	market.RoleFloatMV:   "core.float_mv",
	market.RoleMarginBuy: "core.margin_buy",
	market.RoleBreadth:   "core.breadth",
}

var coreHealthAffects = map[market.Role][]string{
	market.RoleClose:     {"温度", "估值", "仓位建议"},
	market.RolePE:        {"估值", "仓位建议"},
	market.RoleBondY10:   {"估值（股债利差）", "仓位建议"},
	market.RoleAmount:    {"温度（成交热度）"},
	market.RoleFloatMV:   {"温度（换手热度）"},
	market.RoleMarginBuy: {"温度（两融杠杆）"},
	market.RoleBreadth:   {"温度（市场广度）", "择时信号"},
}

// CoreHealthDomainKey 返回核心指标对应的数据域键（不是核心指标时返回空）。
func CoreHealthDomainKey(metric ds.MetricID) string {
	for role, id := range market.CN.Roles {
		if id == metric {
			return coreHealthDomain[role]
		}
	}
	if metric == ds.CNHS300TRClose {
		return "core.hs300_tr"
	}
	return ""
}

// CoreHealthDomains 把打分输入完整性检查（V3 CheckCoreInputs）映射为数据域。
// 广度的修复动作由调用方按全市场日线覆盖率决定。
func CoreHealthDomains(inputs []CoreInput) []HealthDomain {
	out := make([]HealthDomain, 0, len(inputs))
	for _, in := range inputs {
		d := HealthDomain{
			Domain: coreHealthDomain[in.Role], Label: in.Label, Group: HealthGroupCore,
			Latest: in.Latest, Expected: in.Expected, Source: in.Source, Affects: coreHealthAffects[in.Role],
		}
		if d.Domain == "" {
			d.Domain = "core." + string(in.Role)
		}
		if in.Role == market.RoleBreadth {
			d.Group = HealthGroupStocks // 广度由全市场日线本地计算，修复也是补全市场日线
		}
		if d.Affects == nil {
			d.Affects = []string{in.Affects}
		}
		switch in.Status {
		case InputOK:
			d.Status, d.Coverage = HealthOK, ratio(1, 1)
		case InputStale:
			d.Status, d.Coverage = HealthStale, ratio(1, 1)
			d.Detail = fmt.Sprintf("最新数据停在 %s，应有 %s（落后 %d 个交易日）", in.Latest, in.Expected, in.Lag)
		case InputShort:
			d.Status, d.Coverage = HealthPartial, ratio(in.Count, coreMinHistory)
			d.Detail = in.Note
		case InputMissing:
			d.Status, d.Coverage = HealthMissing, ratio(0, 1)
			d.Detail = in.Note
		default:
			d.Status, d.Detail = HealthDisabled, in.Note
		}
		if in.Role != market.RoleBreadth && d.Status != HealthDisabled && d.Status != HealthOK {
			d.Fix = &HealthFix{Action: "sync.core", Label: "重新拉取", Estimate: "约 1 分钟"}
			if d.Status == HealthMissing || d.Status == HealthPartial {
				d.Fix.Label, d.Fix.Estimate = "补齐历史", "1–4 分钟"
			}
		}
		laggedDue(&d, in)
		out = append(out, d)
	}
	return out
}

// laggedDue（v7 H2）：T+1 发布的滞后输入（两融、流通市值）按“应到日期”报——应到前一交易日，缺几天、什么时候自动补，
// 按钮写“立即补数”（同一个 sync.core 入口）。12-21 前这两项每天在极速同步里超时，本地停在 12-17，健康页却只在 18:30 后才看得出。
func laggedDue(d *HealthDomain, in CoreInput) {
	if !market.LaggedRoles[in.Role] || in.Expected == "" {
		return
	}
	due := PrevTradingDate(in.Expected)
	if due == "" {
		return
	}
	d.Expected = due
	if d.Status != HealthStale {
		return
	}
	d.Detail = fmt.Sprintf("缺 %d 个交易日：最新 %s，应到 %s（交易所次日发布；打分用前一交易日的值，缺了当天温度少一维）", max(1, in.Lag-1), in.Latest, due)
	d.Recover = "交易日 17:30 例行同步里单独补（滞后数据阶段）；没取到时每 30 分钟后台重试，最多 3 次"
	if d.Fix != nil {
		d.Fix.Label = "立即补数"
	}
}

// ---- 可疑规则（只在数据域本来是 ok 时生效：缺失、过期优先于可疑） ----

// AmountJumpSuspect：成交额日环比超过 5 倍或跌到 1/5 以下。
func AmountJumpSuspect(prev, last float64) bool {
	if prev <= 0 || last <= 0 {
		return false
	}
	return last/prev > SuspectAmountRatio || prev/last > SuspectAmountRatio
}

// PEJumpSuspect：市盈率单日跳变超过 30%。
func PEJumpSuspect(prev, last float64) bool {
	if prev <= 0 || last <= 0 {
		return false
	}
	return math.Abs(last/prev-1) > SuspectPEJump
}

// CoverageDropSuspect：当天有日线的证券数比前一个交易日少 5% 以上。
func CoverageDropSuspect(prevCount, lastCount int) bool {
	return prevCount > 0 && float64(lastCount) < float64(prevCount)*(1-SuspectCoverageDrop)
}

// MarkSuspect 在数据域本来正常时标为可疑并写明原因；已有更严重的状态时只追加说明。
func MarkSuspect(d *HealthDomain, reason string) {
	if d.Status == HealthOK {
		d.Status, d.Detail = HealthSuspect, reason
		return
	}
	if d.Detail == "" {
		d.Detail = reason
	} else if !strings.Contains(d.Detail, reason) {
		d.Detail += "；" + reason
	}
}

// SeriesJumpCheck 对最近两个点做跳变检查，返回可疑原因（不可疑时为空）。points 按日期升序。
func SeriesJumpCheck(metric ds.MetricID, points []ds.Point) string {
	if len(points) < 2 {
		return ""
	}
	prev, last := points[len(points)-2], points[len(points)-1]
	switch metric {
	case ds.CNCSIAllAmount:
		if AmountJumpSuspect(prev.Value, last.Value) {
			return fmt.Sprintf("%s 成交额是前一日的 %.1f 倍，可能取到了不完整或错误的数据", last.Date, last.Value/prev.Value)
		}
	case ds.CNHS300PE:
		if PEJumpSuspect(prev.Value, last.Value) {
			return fmt.Sprintf("%s 市盈率 %.2f，比前一日 %.2f 跳变 %.0f%%，超过 30%% 的正常范围", last.Date, last.Value, prev.Value, (last.Value/prev.Value-1)*100)
		}
	}
	return ""
}

// CrossCheckIssue 汇总最近一次多源交叉核对中“非近期”的不一致；没有不一致时 Count=0。
type CrossCheckIssue struct {
	Count     int
	Summary   string
	GapSource string   // 有“来源有、本地缺”时可以一键补齐的来源
	GapCodes  []string // 对应股票（最多 50 只，与 /api/jobs/gapfill 的上限一致）
	Recheck   []string // 修复后重新核对的股票（有非近期差异的，最多 50 只）
}

// CrossCheckIssues 复用现有交叉核对结果判断多源不一致。
func CrossCheckIssues(res *CrossCheckResult) CrossCheckIssue {
	var out CrossCheckIssue
	if res == nil {
		return out
	}
	var parts []string
	for _, s := range res.Sources {
		n := s.Close + s.Mult + s.OnlySource
		if n == 0 {
			continue
		}
		out.Count += n
		var kinds []string
		if s.Close > 0 {
			kinds = append(kinds, fmt.Sprintf("收盘价不一致 %d 处", s.Close))
		}
		if s.Mult > 0 {
			kinds = append(kinds, fmt.Sprintf("除权乘数不一致 %d 处", s.Mult))
		}
		if s.OnlySource > 0 {
			kinds = append(kinds, fmt.Sprintf("本地缺 %d 天", s.OnlySource))
		}
		parts = append(parts, s.Source+"："+strings.Join(kinds, "、"))
		for _, d := range res.Diffs {
			if d.Src == s.Source && !d.Recent && !slices.Contains(out.Recheck, d.Code) && len(out.Recheck) < 50 {
				out.Recheck = append(out.Recheck, d.Code)
			}
		}
		if s.OnlySource > 0 && out.GapSource == "" {
			out.GapSource = s.Source
			seen := map[string]bool{}
			for _, d := range res.Diffs {
				if d.Src == s.Source && d.Kind == "only_source" && !d.Recent && !seen[d.Code] && len(out.GapCodes) < 50 {
					seen[d.Code] = true
					out.GapCodes = append(out.GapCodes, d.Code)
				}
			}
		}
	}
	if out.Count > 0 {
		out.Summary = fmt.Sprintf("%s 多源交叉核对发现不一致（%s）", res.At.In(ds.Shanghai).Format("01-02 15:04"), strings.Join(parts, "；"))
	}
	return out
}

// ---- 全市场日线 ----

// StockHealthInput 是全市场日线数据域的输入。
type StockHealthInput struct {
	Expected string
	Latest   string
	Listed   int // 证券清单里在市的股票数
	Covered  int // 有日线的股票数
	Current  int // 日线已到应有日期的股票数
	// 长历史还没就绪（首次初始化第二遍没做完）：Shallow 是只有近期一段日线的股票数，
	// ValuationRedo 是日线已补全、估值还没按完整历史重算的股票数。
	HistoryPending bool
	Shallow        int
	ValuationRedo  int
	HasSource      bool
	PrevCount      int // 前一交易日有日线的证券数（覆盖率骤降检查）
	LastCount      int // 应有日期当天有日线的证券数
	CrossCheck     CrossCheckIssue
}

// StockHealthDomain 按覆盖率（不是只看最新日期）判断全市场日线。
func StockHealthDomain(in StockHealthInput) HealthDomain {
	d := HealthDomain{Domain: HealthDomainStocks, Label: "全市场日线", Group: HealthGroupStocks, Latest: in.Latest, Expected: in.Expected,
		Affects: []string{"选股", "市场广度", "因子研究", "个股估值"}}
	universe := max(in.Listed, HealthStockUniverseMin)
	d.Coverage = ratio(in.Current, universe)
	fix := &HealthFix{Action: "sync.stocks", Label: "补齐全市场日线", Estimate: stockFixEstimate(universe - in.Current)}
	switch {
	case !in.HasSource && in.Covered == 0:
		d.Status, d.Detail = HealthDisabled, "未配置个股数据源"
		return d
	case in.Covered == 0:
		d.Status, d.Detail, d.Fix = HealthMissing, "还没有拉取全市场个股日线", fix
	case in.Listed < HealthStockUniverseMin:
		d.Status, d.Fix = HealthPartial, fix
		d.Detail = fmt.Sprintf("证券清单只有 %d 只股票（全市场应有 %d 只以上），只有 %d 只有日线", in.Listed, HealthStockUniverseMin, in.Covered)
	case float64(in.Current) < HealthStockCoverageOK*float64(universe):
		d.Fix = fix
		if in.Current == 0 {
			d.Status = HealthStale
			d.Detail = fmt.Sprintf("全部 %d 只股票的日线都停在 %s 之前", in.Covered, in.Expected)
		} else {
			d.Status = HealthPartial
			d.Detail = fmt.Sprintf("%d / %d 只股票的日线已到 %s（%.0f%%，需要 ≥%.0f%%）", in.Current, universe, in.Expected,
				100*float64(in.Current)/float64(universe), HealthStockCoverageOK*100)
		}
	case in.HistoryPending:
		// 当天的日线是齐的，但长历史还没就绪：按“到没到最新”看是 100%，其实历史不全。
		d.Status, d.Fix = HealthPartial, fix
		d.Detail = fmt.Sprintf("%d / %d 只股票的日线已到 %s；历史还在补：%d 只只有最近一年多的日线，%d 只的估值待按完整历史重算。回测、因子研究、市场广度和多年分位要等补完",
			in.Current, universe, in.Expected, in.Shallow, in.ValuationRedo)
	default:
		d.Status = HealthOK
		d.Detail = fmt.Sprintf("%d / %d 只股票的日线已到 %s", in.Current, universe, in.Expected)
	}
	if CoverageDropSuspect(in.PrevCount, in.LastCount) {
		MarkSuspect(&d, fmt.Sprintf("%s 有日线的证券 %d 只，比前一交易日 %d 只少 %.0f%%", in.Expected, in.LastCount, in.PrevCount,
			100*(1-float64(in.LastCount)/float64(in.PrevCount))))
		if d.Status == HealthSuspect {
			d.Fix = fix
		}
	}
	if in.CrossCheck.Count > 0 {
		MarkSuspect(&d, in.CrossCheck.Summary)
		if d.Status == HealthSuspect && (d.Fix == nil || d.Fix.Action != "sync.stocks") {
			d.Fix = &HealthFix{Action: "crosscheck", Label: "重新核对", Estimate: "约 1–3 分钟"}
			if len(in.CrossCheck.GapCodes) > 0 {
				d.Fix = &HealthFix{Action: "gapfill", Label: fmt.Sprintf("补齐缺失交易日（%d 只）", len(in.CrossCheck.GapCodes)), Estimate: "约 1 分钟"}
			}
		}
	}
	return d
}

func stockFixEstimate(missing int) string {
	switch {
	case missing <= 300:
		return "约 5 分钟"
	case missing <= 1500:
		return "约 30 分钟（后台进行）"
	default:
		return "几十分钟到几小时，看网络快慢（后台进行，可随时离开）"
	}
}

// NameHealthDomain：证券清单与名称按覆盖率判断（名称数 / 清单内在市证券数）。
func NameHealthDomain(listed, named int, refreshedAt string) HealthDomain {
	d := HealthDomain{Domain: HealthDomainNames, Label: "证券清单与名称", Group: HealthGroupStocks, Latest: refreshedAt,
		Affects: []string{"证券名称", "搜索", "涨跌排行"}}
	fix := &HealthFix{Action: "sync.names", Label: "重新拉取名称", Estimate: "约 1 分钟"}
	universe := max(listed, HealthStockUniverseMin)
	d.Coverage = ratio(named, universe)
	switch {
	case named == 0:
		d.Status, d.Detail, d.Fix = HealthMissing, "还没有证券名称，列表里只能显示代码", fix
	case float64(named) < HealthNameCoverageOK*float64(universe):
		d.Status, d.Fix = HealthPartial, fix
		d.Detail = fmt.Sprintf("有名称的证券 %d 只，清单内应有 %d 只（需要 ≥%.0f%%）", min(named, universe), universe, HealthNameCoverageOK*100)
	default:
		d.Status = HealthOK
		d.Detail = fmt.Sprintf("%d 只证券都有名称", min(named, universe))
	}
	return d
}

// MarkStockListReused：沿用旧证券清单超过 1 个交易日时，在“证券清单与名称”里写明日期与影响。
func MarkStockListReused(d *HealthDomain, day string, behind int) {
	if day == "" || behind <= 1 {
		return
	}
	text := fmt.Sprintf("证券清单已沿用 %s 的（旧了 %d 个交易日），此后上市的新股可能缺失", day, behind)
	d.Affects = append(d.Affects, "全市场日线", "选股")
	if HealthSeverity(d.Status) > 0 {
		d.Detail += "；" + text
		return
	}
	d.Status, d.Detail = HealthPartial, text
	d.Fix = &HealthFix{Action: "sync.stocks", Label: "重新拉取清单", Estimate: "约 5 分钟"}
}

// DailyRefreshDomain：按“最近一次成功更新”判断每天更新一次的数据（行业板块等）。
func DailyRefreshDomain(d HealthDomain, count int, last time.Time, now time.Time, maxAge time.Duration) HealthDomain {
	switch {
	case count == 0:
		d.Status = HealthMissing
	case last.IsZero() || now.Sub(last) > maxAge:
		d.Status = HealthStale
		if !last.IsZero() {
			d.Detail = fmt.Sprintf("上次更新在 %s，超过 %d 小时没有更新", last.In(ds.Shanghai).Format("01-02 15:04"), int(maxAge.Hours()))
		}
	default:
		d.Status = HealthOK
	}
	if !last.IsZero() {
		d.Latest = last.In(ds.Shanghai).Format("2006-01-02 15:04")
	}
	return d
}

// QuoteHealthDomain：实时行情源按最近 10 分钟的成功率与延迟判断。
func QuoteHealthDomain(stats QuoteStats, source string) HealthDomain {
	d := HealthDomain{Domain: HealthDomainQuotes, Label: "实时行情源", Group: HealthGroupFeeds, Source: source,
		Affects: []string{"看盘实时报价", "自选列表"}}
	if !stats.LastAt.IsZero() {
		d.Latest = stats.LastAt.In(ds.Shanghai).Format("2006-01-02 15:04:05")
	}
	if stats.Samples == 0 {
		d.Status, d.Detail = HealthIdle, "最近 10 分钟没有行情请求（打开看盘页后开始统计）"
		return d
	}
	d.Coverage = ratio(stats.Successes, stats.Samples)
	rate := float64(stats.Successes) / float64(stats.Samples)
	d.Detail = fmt.Sprintf("最近 10 分钟 %d 次请求，成功 %.0f%%，最近一次耗时 %d 毫秒", stats.Samples, rate*100, stats.LastMs)
	switch {
	case stats.Successes == 0 && stats.Samples >= 3:
		d.Status = HealthMissing
	case rate < HealthQuoteSuccessOK:
		d.Status = HealthPartial
	default:
		d.Status = HealthOK
	}
	if stats.LastErr != "" && d.Status != HealthOK {
		d.LastError = NewHealthError(source, stats.LastErr, stats.LastErrAt)
	}
	return d
}

// ---- 最近错误：白话 + 原文 ----

var (
	urlPattern = regexp.MustCompile(`https?://[^\s"'<>]+`)
	plainRules = []struct {
		re    *regexp.Regexp
		plain string
	}{
		{regexp.MustCompile(`(?i)deadline exceeded|timeout|timed out|i/o timeout|超时`), "长时间无响应（超时）"},
		{regexp.MustCompile(`(?i)\b(403|429)\b|forbidden|too many requests|rate limit|限流`), "拒绝访问或限流，稍后会自动重试"},
		{regexp.MustCompile(`(?i)\b(500|502|503|504)\b|bad gateway|service unavailable`), "服务暂时不可用"},
		{regexp.MustCompile(`(?i)冷却|cooldown|circuit`), "此前连续失败，正在冷却，稍后会自动重试"},
		{regexp.MustCompile(`(?i)no such host|connection refused|connection reset|network is unreachable|dial tcp|broken pipe|\bEOF\b`), "网络连接失败"},
		{regexp.MustCompile(`(?i)未配置|not configured|no .*source`), "没有配置数据源"},
	}
)

// PlainError 把原始错误翻译成一句白话（不认识的错误统一为“同步失败”）。
func PlainError(raw string) string {
	for _, r := range plainRules {
		if r.re.MatchString(raw) {
			return r.plain
		}
	}
	return "同步失败"
}

// SanitizeError 去掉 URL 中的口令、查询串与片段，并截断到 300 字，用于持久化与接口展示。
func SanitizeError(raw string) string {
	raw = urlPattern.ReplaceAllStringFunc(raw, func(u string) string {
		if clean, ok := config.RedactURL(u); ok {
			return clean
		}
		return "[链接]"
	})
	raw = strings.TrimSpace(raw)
	if r := []rune(raw); len(r) > 300 {
		raw = string(r[:300]) + "…"
	}
	return raw
}

// NewHealthError 组合白话与原文；source 是数据源的中文名（可为空）。
func NewHealthError(source, raw string, at time.Time) *HealthError {
	plain := PlainError(raw)
	if source != "" {
		plain = source + "：" + plain
	}
	e := &HealthError{Plain: plain, Raw: SanitizeError(raw)}
	if !at.IsZero() {
		e.At = at.UTC().Format(time.RFC3339)
	}
	return e
}

const settingHealthErrPrefix = "health.err."

type healthErrRecord struct {
	Raw string    `json:"raw"`
	At  time.Time `json:"at"`
}

// noteDomainResult 记录（或在成功时清除）一个数据域最近一次同步错误。用户取消不算失败。
func (r *Runner) noteDomainResult(ctx context.Context, domain string, err error) {
	if domain == "" || errors.Is(err, context.Canceled) {
		return
	}
	// 落库不受任务取消影响：任务的 ctx 结束了也要记下这次失败。
	ctx = context.WithoutCancel(ctx)
	key := settingHealthErrPrefix + domain
	if err == nil {
		if prev, _ := r.store.Setting(ctx, key); prev != "" {
			_ = r.store.SetSetting(ctx, key, "")
		}
		return
	}
	_ = r.store.SaveJSON(ctx, key, healthErrRecord{Raw: SanitizeError(err.Error()), At: r.now().UTC()})
}

// DomainError 读取一个数据域最近一次记录的同步错误（没有时返回 nil）。
func DomainError(ctx context.Context, st *store.Store, domain, source string) *HealthError {
	var rec healthErrRecord
	if ok, err := st.LoadJSON(ctx, settingHealthErrPrefix+domain, &rec); err != nil || !ok || rec.Raw == "" {
		return nil
	}
	return NewHealthError(source, rec.Raw, rec.At)
}

// ---- 个股估值（V-D） ----

// ValuationHealthInput 是个股估值数据域的输入。RefDate 是用来算覆盖率的交易日：
// 应有日期当天已有日线就用它，否则用本地最新日线日期（日线落后由“全市场日线”数据域报告）。
type ValuationHealthInput struct {
	Expected  string
	RefDate   string
	Coverage  store.ValuationCoverage
	HasSource bool
}

// HealthValuationCoverageOK：当天有日线的 A 股中，有市值与 PB 的比例门槛（PE 因亏损为空是正常的，不计入）。
const HealthValuationCoverageOK = 0.95

// ValuationHealthDomain 按覆盖率与新鲜度判断个股估值（总市值、流通市值、PE(TTM)、PB）。
func ValuationHealthDomain(in ValuationHealthInput) HealthDomain {
	cov := in.Coverage
	d := HealthDomain{Domain: HealthDomainValuation, Label: "个股估值", Group: HealthGroupStocks, Latest: cov.Latest, Expected: in.Expected,
		Affects: []string{"选股（市值、PE/PB 与历史分位）", "预设回测", "因子研究（价值、PB）", "策略战绩", "值得关注"}}
	fix := &HealthFix{Action: "sync.valuation", Label: "补齐个股估值", Estimate: "首次约 1–1.5 小时，之后几分钟（后台进行）"}
	if cov.Stocks > 0 {
		d.Coverage = ratio(min(cov.MV, cov.PB), cov.Stocks)
	}
	switch {
	case !in.HasSource && cov.Latest == "":
		d.Status, d.Detail = HealthDisabled, "未配置估值数据源（启用通达信 tdx 后由股本与财报推算）"
		return d
	case cov.Latest == "":
		d.Status, d.Detail, d.Fix = HealthMissing, "还没有个股估值：选股的市值、PE/PB 与价值因子都不可用", fix
		return d
	case cov.Stocks == 0:
		d.Status, d.Fix = HealthPartial, fix
		d.Detail = fmt.Sprintf("%s 没有 A 股日线，无法统计估值覆盖率", in.RefDate)
		return d
	}
	detail := fmt.Sprintf("%s：%d / %d 只股票有市值、%d 只有 PB、%d 只有 PE(TTM)（其余为亏损或财报不足，PE 留空）",
		in.RefDate, cov.MV, cov.Stocks, cov.PB, cov.PE)
	if cov.FinLatest != "" {
		detail += fmt.Sprintf("；财报最新报告期 %s", cov.FinLatest)
	}
	switch {
	case cov.Latest < in.RefDate:
		d.Status, d.Fix = HealthStale, fix
		d.Detail = fmt.Sprintf("估值停在 %s，日线已到 %s；", cov.Latest, in.RefDate) + detail
	case float64(min(cov.MV, cov.PB)) < HealthValuationCoverageOK*float64(cov.Stocks):
		d.Status, d.Fix = HealthPartial, fix
		d.Detail = detail + fmt.Sprintf("（需要 ≥%.0f%%）", HealthValuationCoverageOK*100)
	default:
		d.Status, d.Detail = HealthOK, detail
	}
	return d
}

// OHLCHealthInput 是“日线开高低与成交量”数据域的输入。
type OHLCHealthInput struct {
	Summary   store.OHLCGapSummary
	Last      *OHLCBackfillResult // 最近一次补齐；nil 表示没跑过
	HasSource bool
	Names     map[string]string // 代码 → 名称（示例里用）
}

// OHLCHealthDomain 找出“只有收盘价”的日线：有收盘价，没有开高低与成交量，K 线上画不出蜡烛和量柱。
// 最近一次补齐后数据源也给不出的（个别日子数据源没有、已退市等）只在说明里提一句，不再算问题。
func OHLCHealthDomain(in OHLCHealthInput) HealthDomain {
	d := HealthDomain{Domain: HealthDomainOHLC, Label: "日线开高低与成交量", Group: HealthGroupStocks,
		Affects: []string{"看盘 K 线的蜡烛与成交量（日 K、周 K、月 K）", "技术指标（KDJ、BOLL 等要用高低价）", "选股（振幅、成交额）"}}
	sum := in.Summary
	if sum.Bars == 0 {
		d.Status, d.Detail = HealthIdle, "还没有日线"
		return d
	}
	var remaining []store.OHLCGapCount
	rest, accepted, acceptedBars := 0, 0, 0
	for _, c := range sum.Codes {
		if in.Last != nil {
			if known, ok := in.Last.Unfillable[c.Code]; ok && c.Missing <= known {
				accepted++
				acceptedBars += c.Missing
				continue
			}
		}
		remaining = append(remaining, c)
		rest += c.Missing
	}
	d.Coverage = ratio(sum.Bars-sum.Missing(), sum.Bars)
	if len(remaining) == 0 {
		d.Status, d.Detail = HealthOK, fmt.Sprintf("%d 根日线都有开高低与成交量", sum.Bars-acceptedBars)
		if accepted > 0 {
			d.Detail += fmt.Sprintf("；另有 %d 只证券共 %d 根日线数据源也没有开高低（多为个别日子数据源没有这根 K 线），K 线上这些日子只画收盘价", accepted, acceptedBars)
		}
		return d
	}
	var sample []string
	for _, c := range remaining[:min(3, len(remaining))] {
		label := c.Code
		if name := in.Names[c.Code]; name != "" {
			label = name + " " + c.Code
		}
		sample = append(sample, fmt.Sprintf("%s（%d 根）", label, c.Missing))
	}
	d.Status = HealthPartial
	d.Detail = fmt.Sprintf("%d 只证券共 %d 根日线只有收盘价（没有开高低和成交量），K 线上这些日子画不出蜡烛和量柱；缺得最多的：%s",
		len(remaining), rest, strings.Join(sample, "、"))
	if in.HasSource {
		d.Fix = &HealthFix{Action: "sync.ohlc", Label: "补齐开高低", Estimate: ohlcFixEstimate(len(remaining))}
	} else {
		d.Detail += "；配置个股数据源（通达信 tdx）后可一键补齐"
	}
	return d
}

// ohlcFixEstimate：实测（2026-12，主实例数据副本）4 路并发合计约每秒 1 只（通达信整段历史）。
func ohlcFixEstimate(codes int) string {
	minutes := (codes + 59) / 60
	if minutes <= 1 {
		return "约 1 分钟（后台进行）"
	}
	return fmt.Sprintf("约 %d 分钟（后台进行）", minutes)
}
