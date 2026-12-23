package sim

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/numfmt"
)

// RiskRules 是模拟盘的全局核心风控规则（所有账户共用，持久化在 meta 表）。
// 零值表示不限制，保持与旧版本行为一致。规则由 RiskChecker 在 CheckAll 中强制执行，插件与跟单都不能绕过。
//
// 熔断（Halted）开启后：拒绝所有买入委托，以及所有非人工确认来源（策略跟单 strategy）的委托；
// 人工下单（manual）与人工确认的调仓（rebalance）中的卖出仍然允许，方便止损降仓。
type RiskRules struct {
	Halted         bool     `json:"halted"`
	HaltReason     string   `json:"haltReason,omitempty"`
	HaltedAt       string   `json:"haltedAt,omitempty"`
	MaxDailyBuy    float64  `json:"maxDailyBuy"`    // 单账户单日累计买入金额上限（元），0 不限
	MaxPositionPct float64  `json:"maxPositionPct"` // 单标的持仓市值占账户总资产上限（0–100，%），0 不限
	MaxDailyOrders int      `json:"maxDailyOrders"` // 单账户单日委托笔数上限，0 不限
	Whitelist      []string `json:"whitelist"`      // 非空时只允许买入名单内证券
	Blacklist      []string `json:"blacklist"`      // 禁止买入的证券
	RejectST       bool     `json:"rejectST"`       // 禁止买入简称含 ST / *ST / 退 的股票
}

// Normalize 规整名单（去空白、去重、排序），返回副本。
func (r RiskRules) Normalize() RiskRules {
	clean := func(in []string) []string {
		out := []string{}
		for _, c := range in {
			if c = strings.TrimSpace(c); c != "" && !slices.Contains(out, c) {
				out = append(out, c)
			}
		}
		slices.Sort(out)
		return out
	}
	r.Whitelist, r.Blacklist = clean(r.Whitelist), clean(r.Blacklist)
	r.HaltReason = strings.TrimSpace(r.HaltReason)
	return r
}

// Validate 检查规则取值。
func (r RiskRules) Validate() error {
	switch {
	case r.MaxDailyBuy < 0 || math.IsNaN(r.MaxDailyBuy) || math.IsInf(r.MaxDailyBuy, 0):
		return errors.New("单日买入上限须为非负数")
	case r.MaxPositionPct < 0 || r.MaxPositionPct > 100 || math.IsNaN(r.MaxPositionPct):
		return errors.New("单标的持仓占比上限须在 0–100% 之间")
	case r.MaxDailyOrders < 0 || r.MaxDailyOrders > 10000:
		return errors.New("单日委托笔数上限须在 0–10000 之间")
	case len(r.Whitelist) > 500 || len(r.Blacklist) > 500:
		return errors.New("黑白名单最多各 500 个代码")
	}
	for _, c := range append(slices.Clone(r.Whitelist), r.Blacklist...) {
		if len(c) != 6 || strings.Trim(c, "0123456789") != "" {
			return fmt.Errorf("名单中的 %q 不是 6 位证券代码", c)
		}
	}
	return nil
}

// IsSTName 判断证券简称是否为风险警示或退市整理股（ST、*ST、SST、退市）。
func IsSTName(name string) bool {
	n := strings.ToUpper(strings.TrimSpace(name))
	return strings.Contains(n, "ST") || strings.Contains(n, "退")
}

// RiskContext 是风控规则检查所需的当日账户上下文。
type RiskContext struct {
	Rules       RiskRules
	Name        string  // 证券简称（识别 ST，拦截原因里写在代码前面）
	DailyOrders int     // 当日已提交的委托笔数（含同批次排在前面的）
	DailyBuy    float64 // 当日已提交买入的估算金额（含同批次排在前面的；已撤、已拒不计）
	HeldValue   float64 // 该证券现有持仓 + 待成交买入（含同批次）按最新价估算的市值
}

// NewRiskContext 由当日委托历史与同批次已通过的委托计算风控上下文。history 为账户全部委托，today 为提交日。
func NewRiskContext(rules RiskRules, o Order, st State, history, accepted []Order, today string, prices map[string]float64, names map[string]string) RiskContext {
	rc := RiskContext{Rules: rules, Name: names[o.Code]}
	buyAmount := func(q Order) float64 {
		if q.Status == StatusFilled && q.Amount > 0 {
			return q.Amount
		}
		return q.Qty * prices[q.Code]
	}
	for _, q := range history {
		if q.PlacedDate != today {
			continue
		}
		rc.DailyOrders++
		if q.Side == Buy && (q.Status == StatusPending || q.Status == StatusFilled) {
			rc.DailyBuy += buyAmount(q)
		}
	}
	for _, q := range accepted {
		rc.DailyOrders++
		if q.Side == Buy {
			rc.DailyBuy += buyAmount(q)
		}
	}
	price := prices[o.Code]
	for _, ps := range st.Positions {
		if ps.Code == o.Code {
			rc.HeldValue += ps.Qty * price
		}
	}
	for _, q := range history {
		if q.Code == o.Code && q.Side == Buy && q.Status == StatusPending {
			rc.HeldValue += q.Qty * price
		}
	}
	for _, q := range accepted {
		if q.Code == o.Code {
			switch q.Side {
			case Buy:
				rc.HeldValue += q.Qty * price
			case Sell:
				rc.HeldValue -= q.Qty * price
			}
		}
	}
	rc.HeldValue = max(0, rc.HeldValue)
	return rc
}

// RiskChecker 执行全局核心风控规则（熔断、单日买入金额、单日笔数、持仓占比、黑白名单、ST）。
type RiskChecker struct{}

func (RiskChecker) Check(in CheckInput, _ Params) error {
	r, o := in.Risk.Rules, in.Order
	if r.Halted {
		if o.Side == Buy {
			return errors.New("模拟盘已全局熔断：暂停一切买入委托" + haltSuffix(r))
		}
		if o.Source != "manual" && o.Source != "rebalance" {
			return errors.New("模拟盘已全局熔断：暂停自动跟单，只允许人工卖出降仓" + haltSuffix(r))
		}
	}
	if r.MaxDailyOrders > 0 && in.Risk.DailyOrders+1 > r.MaxDailyOrders {
		return fmt.Errorf("当日委托已达 %d 笔，超过单日上限 %d 笔", in.Risk.DailyOrders, r.MaxDailyOrders)
	}
	if o.Side != Buy {
		return nil
	}
	if slices.Contains(r.Blacklist, o.Code) {
		return fmt.Errorf("%s 在风控黑名单中，禁止买入", in.Risk.label(o.Code))
	}
	if len(r.Whitelist) > 0 && !slices.Contains(r.Whitelist, o.Code) {
		return fmt.Errorf("%s 不在风控白名单中，禁止买入", in.Risk.label(o.Code))
	}
	if r.RejectST && o.Kind != ds.KindFund && IsSTName(in.Risk.Name) {
		return fmt.Errorf("%s 为风险警示或退市整理股，风控禁止买入", in.Risk.label(o.Code))
	}
	amount := o.Qty * in.Price
	if r.MaxDailyBuy > 0 && in.Risk.DailyBuy+amount > r.MaxDailyBuy+1e-6 {
		return fmt.Errorf("当日累计买入约 %s 元，加上本笔 %s 元超过单日上限 %s 元",
			numfmt.Thousands(in.Risk.DailyBuy, 0), numfmt.Thousands(amount, 0), numfmt.Thousands(r.MaxDailyBuy, 0))
	}
	if r.MaxPositionPct > 0 && in.State.Equity > 0 {
		pct := (in.Risk.HeldValue + amount) / in.State.Equity * 100
		if pct > r.MaxPositionPct+1e-9 {
			return fmt.Errorf("买入后 %s 持仓约占总资产 %.1f%%，超过单标的上限 %.1f%%", in.Risk.label(o.Code), pct, r.MaxPositionPct)
		}
	}
	return nil
}

// label 是拦截原因里的证券写法：“贵州茅台 600519”；取不到简称时只写代码。
func (rc RiskContext) label(code string) string { return SecLabel(rc.Name, code) }

// SecLabel 名称在前、代码在后；没有名称时只写代码。
func SecLabel(name, code string) string {
	if name == "" || name == code {
		return code
	}
	return name + " " + code
}

func haltSuffix(r RiskRules) string {
	if r.HaltReason == "" {
		return ""
	}
	return "（" + r.HaltReason + "）"
}
