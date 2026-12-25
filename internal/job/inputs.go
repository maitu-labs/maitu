package job

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/engine"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
)

// 核心打分输入的完整性状态（V3：打分前检查、极速同步升级与首次初始化共用；数据健康中心可直接复用）。
const (
	InputOK       = "ok"       // 有足够历史且不晚于应有日期
	InputStale    = "stale"    // 有历史，但最新日期落后于应有日期
	InputShort    = "short"    // 只有零星几天（例如极速同步只拿到最近几天），历史不够打分
	InputMissing  = "missing"  // 本地完全没有
	InputDisabled = "disabled" // 没有配置数据源（不算缺失）
)

// coreMaxLag：最新日期落后应有日期超过这么多个交易日，也算“历史不全”（例如长历史只拉到一半就被封）：
// 极速同步的 2.5 秒预算补不了几年的缺口，要升级为完整同步。明显长于最长的节假日。
const coreMaxLag = 60

// coreMinHistory：一项核心指标至少要有这么多个交易日，才算“已有历史”。
// 少于它时同步从 backfill_start 拉起，而不是只回看最近 10 天（否则零星几天的数据会让历史永远补不全）。
const coreMinHistory = 250

// CoreInput 是一项核心打分输入的完整性状态。
type CoreInput struct {
	Role     market.Role `json:"role"`
	Metric   ds.MetricID `json:"metric"`
	Label    string      `json:"label"`
	Status   string      `json:"status"`
	Count    int         `json:"count"`
	First    string      `json:"first,omitempty"`
	Latest   string      `json:"latest,omitempty"`
	Expected string      `json:"expected,omitempty"`
	Source   string      `json:"source,omitempty"`
	Affects  string      `json:"affects"`
	Lag      int         `json:"lag,omitempty"`  // 落后应有日期的交易日数
	Note     string      `json:"note,omitempty"` // 白话说明：缺什么、为什么
}

var coreInputOrder = []market.Role{
	market.RoleClose, market.RolePE, market.RoleBondY10, market.RoleAmount,
	market.RoleFloatMV, market.RoleMarginBuy, market.RoleBreadth,
}

var coreInputLabel = map[market.Role]string{
	market.RoleClose:     "沪深300 收盘价",
	market.RolePE:        "沪深300 市盈率",
	market.RoleBondY10:   "10 年期国债收益率",
	market.RoleAmount:    "全市场成交额",
	market.RoleFloatMV:   "全市场流通市值",
	market.RoleMarginBuy: "融资买入额",
	market.RoleBreadth:   "市场广度",
}

var coreInputAffects = map[market.Role]string{
	market.RoleClose:     "温度、估值、仓位建议",
	market.RolePE:        "估值、仓位建议",
	market.RoleBondY10:   "估值（股债利差）、仓位建议",
	market.RoleAmount:    "温度（成交热度）",
	market.RoleFloatMV:   "温度（换手热度）",
	market.RoleMarginBuy: "温度（两融杠杆）",
	market.RoleBreadth:   "温度（市场广度）",
}

// inputLag：该角色允许比应有日期晚几个交易日（T+1 发布的指标晚 1 天，慢变量按打分允许的前值填充天数）。
func inputLag(role market.Role, p engine.Params) int {
	switch role {
	case market.RoleFloatMV, market.RoleMarginBuy, market.RoleBreadth:
		return 1
	case market.RolePE, market.RoleBondY10:
		return max(1, p.MaxFillDays)
	}
	return 0
}

// HealthCalendar 在一次健康检查中复用同一份交易日历，零值使用内置规则。
type HealthCalendar struct{ store.TradingCalendar }

// Expected 返回截至 now 应有数据的最近交易日（15:30 前为上一交易日）。
func (cal HealthCalendar) Expected(now time.Time) string {
	day, _ := time.Parse(time.DateOnly, ds.LatestFinalDate(now))
	return cal.Previous(day.AddDate(0, 0, 1).Format(time.DateOnly))
}

func tradingDaysAfter(from, to string) int { return HealthCalendar{}.daysAfter(from, to) }

func (cal HealthCalendar) daysAfter(from, to string) int {
	a, err1 := time.Parse(time.DateOnly, from)
	b, err2 := time.Parse(time.DateOnly, to)
	if err1 != nil || err2 != nil || !b.After(a) {
		return 0
	}
	n := 0
	for day := a.AddDate(0, 0, 1); !day.After(b); day = day.AddDate(0, 0, 1) {
		if cal.Open(day) {
			n++
		}
	}
	return n
}

// metricHistory 汇总一项指标的本地历史：条数与起点只算正式来源（沪深300 PE 的成分股估算只补末尾几天，不算历史），
// 最新日期包含估算来源（打分会用它补齐最近几天）。
func metricHistory(cov []store.Coverage, metric ds.MetricID) (count int, first, latest, source string) {
	for _, c := range cov {
		if c.Metric != metric {
			continue
		}
		if c.Last > latest {
			latest = c.Last
		}
		if c.Source == ds.HS300PEFallbackSource || c.Source == ds.HS300TREstimatedSource {
			continue
		}
		if c.Count > count {
			count, source = c.Count, c.Source
		}
		if first == "" || c.First < first {
			first = c.First
		}
	}
	return
}

// CheckCoreInputs 逐项检查打分输入（收盘价、PE、国债、成交额、流通市值、两融、广度）：最新日期、应有日期、来源与状态。
// hasStocks 表示是否配置了个股数据源（广度依赖全市场个股日线）。
func CheckCoreInputs(ctx context.Context, st *store.Store, hub *ds.Hub, mkt market.Market, now time.Time, hasStocks bool) ([]CoreInput, error) {
	cal, err := st.TradingCalendar(ctx, "", ds.LatestFinalDate(now))
	if err != nil {
		return nil, err
	}
	return HealthCalendar{cal}.CheckCoreInputs(ctx, st, hub, mkt, now, hasStocks)
}

func (cal HealthCalendar) CheckCoreInputs(ctx context.Context, st *store.Store, hub *ds.Hub, mkt market.Market, now time.Time, hasStocks bool) ([]CoreInput, error) {
	cov, err := st.Coverage(ctx)
	if err != nil {
		return nil, err
	}
	p, err := st.ActiveParams(ctx, now)
	if err != nil {
		return nil, err
	}
	return cal.coreInputs(cov, hub, mkt, p, now, hasStocks), nil
}

func (cal HealthCalendar) coreInputs(cov []store.Coverage, hub *ds.Hub, mkt market.Market, p engine.Params, now time.Time, hasStocks bool) []CoreInput {
	expected := cal.Expected(now)
	out := make([]CoreInput, 0, len(mkt.Roles))
	for _, role := range coreInputOrder {
		metric, ok := mkt.Roles[role]
		if !ok {
			continue
		}
		in := CoreInput{Role: role, Metric: metric, Label: coreInputLabel[role], Affects: coreInputAffects[role], Expected: expected}
		if in.Label == "" {
			in.Label = string(metric)
		}
		in.Count, in.First, in.Latest, in.Source = metricHistory(cov, metric)
		if expected != "" && in.Latest != "" {
			in.Lag = cal.daysAfter(in.Latest, expected)
		}
		configured := hub != nil && len(hub.Route(metric)) > 0
		if role == market.RoleBreadth {
			configured = hasStocks
		}
		switch {
		case in.Count == 0 && in.Latest == "" && !configured:
			in.Status = InputDisabled
			if role == market.RoleBreadth {
				in.Note = "未配置个股数据源，温度按其余维度计算"
			} else {
				in.Note = "未配置数据源"
			}
		case in.Count == 0 && in.Latest == "":
			in.Status = InputMissing
			in.Note = "本地还没有这项数据"
			if role == market.RoleBreadth {
				in.Note = "需要先回填全市场个股日线，再计算广度"
			}
		case in.Count < coreMinHistory && role != market.RoleBreadth:
			in.Status = InputShort
			in.Note = fmt.Sprintf("只有 %d 个交易日，历史不够（至少需要 %d 个）", in.Count, coreMinHistory)
		case expected != "" && in.Lag > inputLag(role, p):
			in.Status = InputStale
			in.Note = fmt.Sprintf("最新 %s，应有 %s", in.Latest, expected)
		default:
			in.Status = InputOK
		}
		out = append(out, in)
	}
	return out
}

// CoreHistoryReady 表示除广度外的每项已配置核心指标都有足够历史，且没有落后太久（不要求是最新）。
// 极速同步只在满足它时使用；否则自动升级为完整同步，首次初始化也据此判断是否需要拉取核心历史。
func CoreHistoryReady(inputs []CoreInput) bool {
	for _, in := range inputs {
		if in.Role == market.RoleBreadth || in.Status == InputDisabled {
			continue
		}
		if in.Status == InputMissing || in.Status == InputShort || (in.Status == InputStale && in.Lag > coreMaxLag) {
			return false
		}
	}
	return len(inputs) > 0
}

// ValuationBlock 说明估值档未知时缺了什么，供首页显示“缺什么 → 补齐”。估值中性模式不依赖估值输入。
func ValuationBlock(inputs []CoreInput, p engine.Params) (reason string, missing []string) {
	need := []market.Role{market.RolePE, market.RoleBondY10}
	switch p.ValuationMode {
	case engine.ValuationPE:
		need = []market.Role{market.RolePE}
	case engine.ValuationNeutral:
		need = nil
	}
	var pe *CoreInput
	for i, in := range inputs {
		if in.Role == market.RolePE {
			pe = &inputs[i]
		}
		if !slices.Contains(need, in.Role) {
			continue
		}
		switch in.Status {
		case InputMissing, InputShort, InputStale, InputDisabled:
			missing = append(missing, in.Label)
		}
	}
	if len(missing) > 0 {
		return "缺" + strings.Join(missing, "、") + "，无法给出仓位建议", missing
	}
	if pe != nil && p.ValuationMinW > 0 && pe.Count < p.ValuationMinW {
		return fmt.Sprintf("沪深300 市盈率只有 %d 个交易日，估值分位至少需要 %d 个，无法给出仓位建议", pe.Count, p.ValuationMinW), []string{pe.Label}
	}
	return "估值档暂不可用，无法给出仓位建议", nil
}

// TemperatureBlock 说明最新交易日温度为空时缺了什么（成交额、流通市值、两融、收盘价；广度缺失时引擎按其余维度计算，不算缺）。
func TemperatureBlock(inputs []CoreInput) (reason string, missing []string) {
	for _, in := range inputs {
		switch in.Role {
		case market.RoleClose, market.RoleAmount, market.RoleFloatMV, market.RoleMarginBuy:
		default:
			continue
		}
		switch in.Status {
		case InputMissing, InputShort, InputStale:
			missing = append(missing, in.Label)
		}
	}
	if len(missing) > 0 {
		return "缺" + strings.Join(missing, "、") + "，今日温度暂时算不出", missing
	}
	return "今日有指标尚未发布，温度暂时算不出（发布后自动补上）", nil
}

// inputSummary 把不完整的输入写成一行日志。
func inputSummary(inputs []CoreInput) string {
	var parts []string
	for _, in := range inputs {
		switch in.Status {
		case InputMissing, InputShort, InputStale:
			parts = append(parts, in.Label+"（"+in.Note+"）")
		}
	}
	return strings.Join(parts, "；")
}
