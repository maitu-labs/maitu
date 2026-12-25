package sim

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"

	"market-thermometer/internal/numfmt"
)

// CheckInput 是风控检查的输入：委托、账户状态、按最新收盘价估算的价格与待成交委托占用。
type CheckInput struct {
	Order         Order
	State         State
	Price         float64            // 该证券最新收盘价
	PendingBuy    float64            // 待成交买单按最新收盘价估算的金额合计
	PendingSell   map[string]float64 // 各证券待成交卖出数量
	BatchProceeds float64            // 同批次排在当前委托之前的预计卖出净额
	Risk          RiskContext        // 全局风控规则与当日上下文（零值不限制）
}

// NewCheckInput 由待成交委托与最新收盘价组装检查输入。
func NewCheckInput(o Order, st State, pending, accepted []Order, prices map[string]float64, p Params) CheckInput {
	in := CheckInput{Order: o, State: st, Price: prices[o.Code], PendingSell: map[string]float64{}}
	reserve := func(q Order, sameBatch bool) {
		price := prices[q.Code]
		switch q.Side {
		case Buy:
			if price > 0 {
				_, amount, fee := orderAmounts(q, price, p)
				in.PendingBuy += amount + fee
			}
		case Sell:
			in.PendingSell[q.Code] += q.Qty
			if sameBatch && price > 0 {
				_, amount, fee := orderAmounts(q, price, p)
				in.BatchProceeds += amount - fee
			}
		}
	}
	for _, q := range pending {
		reserve(q, false)
	}
	for _, q := range accepted {
		reserve(q, true)
	}
	return in
}

// Checker 是委托提交前的风控检查。核心对每笔委托依次执行全部 Checkers，任何一个返回错误就拒绝提交；
// 插件或配置只能追加检查，不能绕过（设计见 roadmap §3）。
type Checker interface {
	Check(in CheckInput, p Params) error
}

// Checkers 是生效的风控检查：基础检查 + 全局核心风控规则（规则零值时不限制）。
var Checkers = []Checker{BasicChecker{}, RiskChecker{}}

// CheckAll 依次执行全部风控检查。
func CheckAll(in CheckInput, p Params) error {
	for _, c := range Checkers {
		if err := c.Check(in, p); err != nil {
			return err
		}
	}
	return nil
}

// BasicChecker：数量合法、单笔金额上限、可用资金（扣除待成交买单）、可卖数量（扣除待成交卖单）。
// 按最新收盘价估算，实际成交价以撮合日收盘价为准，所以撮合时还会再检查一次资金与可卖数量。
type BasicChecker struct{}

func (BasicChecker) Check(in CheckInput, p Params) error {
	o, price := in.Order, in.Price
	if o.Side != Buy && o.Side != Sell {
		return errors.New("买卖方向须为 buy 或 sell")
	}
	if !(o.Qty > 0) || math.IsInf(o.Qty, 0) {
		return errors.New("数量须为正数")
	}
	if price <= 0 {
		return errors.New("本地没有该证券的日线，无法估算金额")
	}
	amount := o.Qty * price
	if p.MaxOrderAmount > 0 && amount > p.MaxOrderAmount {
		return fmt.Errorf("单笔金额约 %s 元，超过上限 %s 元", numfmt.Thousands(amount, 0), numfmt.Thousands(p.MaxOrderAmount, 0))
	}
	lot := float64(p.LotSize)
	if o.Side == Buy {
		if math.Mod(o.Qty, lot) != 0 {
			return fmt.Errorf("买入数量须为 %d 的整数倍", p.LotSize)
		}
		_, amount, fee := orderAmounts(o, price, p)
		need := amount + fee
		if avail := in.State.Cash + in.BatchProceeds - in.PendingBuy; need > avail+1e-6 {
			return fmt.Errorf("可用资金不足：约需 %s 元，可用 %s 元（已扣除待成交买单）", numfmt.Thousands(need, 2), numfmt.Thousands(avail, 2))
		}
		return nil
	}
	held := 0.0
	for _, ps := range in.State.Positions {
		if ps.Code == o.Code {
			held = ps.Qty
		}
	}
	avail := held - in.PendingSell[o.Code]
	qty := sellQty(o.Qty, avail)
	if orderQty(o.Qty) <= 0 || qty > avail {
		return fmt.Errorf("可卖数量不足：持有 %.0f，待成交卖出 %.0f", held, in.PendingSell[o.Code])
	}
	if math.Mod(o.Qty, lot) != 0 && qty != avail {
		return fmt.Errorf("卖出数量须为 %d 的整数倍，或一次卖出全部可卖数量", p.LotSize)
	}
	return nil
}

// Target 是调仓目标：证券与目标权重（占账户总资产，合计不超过 1，其余为现金）。
type Target struct {
	Code   string
	Kind   string
	Weight float64
}

// CashBuffer 是调仓时预留的现金比例（覆盖费用与滑点，避免买单因资金不足被拒）。
const CashBuffer = 0.005

// Scope 限定一次按策略生成的调仓（方案 v6 §4.5）。零值表示不限：目标之外的持仓全部卖出（旧行为，
// 只有“按首页建议调整总仓位”这种本来就覆盖全部持仓的调仓使用）。
type Scope struct {
	// Codes 是范围：范围外的持仓这次调仓不生成任何委托。nil 表示不限；目标里的代码总在范围内。
	Codes []string
	// Owned 是范围内归本策略名下的数量（code → 股数，见 StrategyHoldings）。策略只卖名下的数量，
	// 买入也只按“目标市值 − 名下市值”算差额。nil 表示范围内的持仓全部算它的（目标组合、代理 ETF）。
	Owned map[string]float64
	// AllocPct 是资金上限（占账户总资产，0–1]；0 表示 1。目标市值 = 总资产 × 资金上限 × 目标权重。
	AllocPct float64
	// BuyOnly：只买不卖，买入按范围内现有的全部持仓算差额（没有策略标记、无法确定名下数量的调仓用）。
	BuyOnly bool
	// ReservedCash 是同账户里别的待成交买单预计占用的现金，买入时从可用资金里扣掉。
	ReservedCash float64
}

// EstimateCost 按价格 price 估算一笔买单的花费（成交额 + 费用，含滑点），与 BasicChecker 扣待成交买单同口径。
func EstimateCost(o Order, price float64, p Params) float64 {
	_, amount, fee := orderAmounts(o, price, p)
	return amount + fee
}

// Limited 表示范围受限（Codes 非 nil）。
func (s Scope) Limited() bool { return s.Codes != nil }

// Contains 判断证券是否在范围内（不限范围时总为 true）。
func (s Scope) Contains(code string) bool { return s.Codes == nil || slices.Contains(s.Codes, code) }

// OwnedQty 返回范围内证券归本策略名下、且仍在持仓中的数量（不超过当前持仓）。
func (s Scope) OwnedQty(code string, held float64) float64 {
	if s.Codes != nil && !slices.Contains(s.Codes, code) {
		return 0
	}
	if s.Owned == nil {
		return held
	}
	return math.Max(0, math.Min(s.Owned[code], held))
}

// Rebalance 生成把账户调到目标权重的委托：先卖后买，按最新收盘价估算，数量取整手。prices 为最新收盘价。
// scope 为零值时目标中没有的持仓全部卖出（旧行为）；限定范围时只动范围内、归策略名下的数量，
// 买入不超过现金加本批卖出所得，不卖别的持仓来凑。返回的委托未分配 ID、未经风控检查。
func Rebalance(st State, targets []Target, prices map[string]float64, p Params, scope Scope) ([]Order, error) {
	sum := 0.0
	for _, t := range targets {
		if t.Weight < 0 {
			return nil, fmt.Errorf("%s 的目标权重为负", t.Code)
		}
		sum += t.Weight
	}
	if sum > 1+1e-9 {
		return nil, fmt.Errorf("目标权重合计 %.1f%%，超过 100%%", sum*100)
	}
	if !scope.Limited() {
		return rebalanceAll(st, targets, prices, p)
	}
	if scope.AllocPct < 0 || scope.AllocPct > 1+1e-9 {
		return nil, fmt.Errorf("资金上限须在 0–100%% 之间")
	}
	return rebalanceScoped(st, targets, prices, p, scope)
}

func rebalanceAll(st State, targets []Target, prices map[string]float64, p Params) ([]Order, error) {
	want := map[string]Target{}
	for _, t := range targets {
		want[t.Code] = t
	}
	lot := float64(p.LotSize)
	equity := st.Equity * (1 - CashBuffer)
	var sells, buys []Order
	held := map[string]Position{}
	for _, ps := range st.Positions {
		held[ps.Code] = ps
		t, ok := want[ps.Code]
		price := prices[ps.Code]
		if !ok || t.Weight == 0 {
			sells = append(sells, Order{Code: ps.Code, Kind: ps.Kind, Side: Sell, Qty: ps.Qty, Note: "目标中没有，全部卖出"})
			continue
		}
		if price <= 0 {
			continue
		}
		diff := t.Weight*equity - ps.Qty*price
		if q := math.Floor(-diff/price/lot) * lot; diff < 0 && q > 0 {
			sells = append(sells, Order{Code: ps.Code, Kind: ps.Kind, Side: Sell, Qty: math.Min(q, ps.Qty),
				Note: fmt.Sprintf("调到目标 %.1f%%", t.Weight*100)})
		}
	}
	for _, t := range targets {
		price := prices[t.Code]
		if t.Weight == 0 {
			continue
		}
		if price <= 0 {
			return nil, fmt.Errorf("本地没有 %s 的日线，无法估算调仓数量", t.Code)
		}
		diff := t.Weight*equity - held[t.Code].Qty*price
		if q := math.Floor(diff/price/lot) * lot; q > 0 {
			buys = append(buys, Order{Code: t.Code, Kind: t.Kind, Side: Buy, Qty: q, Note: fmt.Sprintf("调到目标 %.1f%%", t.Weight*100)})
		}
	}
	sort.Slice(sells, func(i, j int) bool { return sells[i].Code < sells[j].Code })
	sort.Slice(buys, func(i, j int) bool { return buys[i].Code < buys[j].Code })
	return append(sells, buys...), nil
}

// sellableQty 把想卖的数量规整为可提交的数量：不超过名下数量；没卖光整个持仓时取整手（向下取，宁可少卖）。
func sellableQty(want, owned, held, lot float64) float64 {
	q := math.Min(want, owned)
	if orderQty(q) == orderQty(held) {
		return held
	}
	return math.Floor(q/lot+1e-9) * lot
}

func rebalanceScoped(st State, targets []Target, prices map[string]float64, p Params, scope Scope) ([]Order, error) {
	alloc := scope.AllocPct
	if alloc == 0 {
		alloc = 1
	}
	lot := float64(p.LotSize)
	budget := st.Equity * alloc * (1 - CashBuffer)
	want := map[string]Target{}
	scope.Codes = slices.Clone(scope.Codes)
	for _, t := range targets {
		want[t.Code] = t
		if !slices.Contains(scope.Codes, t.Code) {
			scope.Codes = append(scope.Codes, t.Code) // 目标总在范围内
		}
	}
	var sells, buys []Order
	held := map[string]Position{}
	for _, ps := range st.Positions {
		held[ps.Code] = ps
		if scope.BuyOnly || !scope.Contains(ps.Code) {
			continue // 范围外的持仓不动；只买不卖时也不卖
		}
		owned := scope.OwnedQty(ps.Code, ps.Qty)
		if owned <= 1e-9 {
			continue
		}
		t, ok := want[ps.Code]
		if !ok || t.Weight == 0 {
			if q := sellableQty(owned, owned, ps.Qty, lot); q > 0 {
				note := "策略目标为 0，卖出名下持仓"
				if rest := round(owned-q, 4); rest > 0 {
					// 名下是零股、又没占满整个持仓：零股不能单独卖，留在名下（宁可少卖），写明免得以为没清干净是出错
					note += fmt.Sprintf("（剩余 %s 股不足一手，未卖出）", strconv.FormatFloat(rest, 'f', -1, 64))
				}
				sells = append(sells, Order{Code: ps.Code, Kind: ps.Kind, Side: Sell, Qty: q, Note: note})
			}
			continue
		}
		price := prices[ps.Code]
		if price <= 0 {
			continue
		}
		if diff := t.Weight*budget - owned*price; diff < 0 {
			if q := sellableQty(math.Floor(-diff/price/lot)*lot, owned, ps.Qty, lot); q > 0 {
				sells = append(sells, Order{Code: ps.Code, Kind: ps.Kind, Side: Sell, Qty: q,
					Note: fmt.Sprintf("调到目标 %.1f%%", t.Weight*100)})
			}
		}
	}
	for _, t := range targets {
		price := prices[t.Code]
		if t.Weight == 0 {
			continue
		}
		if price <= 0 {
			return nil, fmt.Errorf("本地没有 %s 的日线，无法估算调仓数量", t.Code)
		}
		base := held[t.Code].Qty
		if !scope.BuyOnly {
			base = scope.OwnedQty(t.Code, base)
		}
		diff := t.Weight*budget - base*price
		if q := math.Floor(diff/price/lot) * lot; q > 0 {
			buys = append(buys, Order{Code: t.Code, Kind: t.Kind, Side: Buy, Qty: q, Note: fmt.Sprintf("调到目标 %.1f%%", t.Weight*100)})
		}
	}
	sort.Slice(sells, func(i, j int) bool { return sells[i].Code < sells[j].Code })
	sort.Slice(buys, func(i, j int) bool { return buys[i].Code < buys[j].Code })
	// 买入不超过现金 + 本批卖出所得（扣费用），再留 CashBuffer 防次日收盘价上涨导致撮合时资金不足；
	// 不够钱就少买，不去卖范围外的持仓来凑。
	avail := st.Cash - scope.ReservedCash
	for _, o := range sells {
		if price := prices[o.Code]; price > 0 {
			_, amount, fee := orderAmounts(o, price, p)
			avail += amount - fee
		}
	}
	avail *= 1 - CashBuffer
	buys = fitBuys(buys, prices, p, avail)
	return append(sells, buys...), nil
}

// fitBuys 按比例缩减买单使总花费（含费用）不超过 avail，数量向下取整手；缩到 0 的买单去掉。
func fitBuys(buys []Order, prices map[string]float64, p Params, avail float64) []Order {
	lot := float64(p.LotSize)
	cost := func() float64 {
		total := 0.0
		for _, o := range buys {
			_, amount, fee := orderAmounts(o, prices[o.Code], p)
			total += amount + fee
		}
		return total
	}
	if total := cost(); total > avail && total > 0 {
		f := math.Max(0, avail) / total
		for i := range buys {
			buys[i].Qty = math.Floor(buys[i].Qty*f/lot) * lot
			buys[i].Note += "（可用资金不足，按可用资金买入）"
		}
		buys = slices.DeleteFunc(buys, func(o Order) bool { return o.Qty <= 0 })
		// 最低佣金可能让按比例缩减后仍略超：逐手减掉最大的那笔
		for len(buys) > 0 && cost() > avail+1e-6 {
			k := 0
			for i := range buys {
				if buys[i].Qty*prices[buys[i].Code] > buys[k].Qty*prices[buys[k].Code] {
					k = i
				}
			}
			buys[k].Qty -= lot
			buys = slices.DeleteFunc(buys, func(o Order) bool { return o.Qty <= 0 })
		}
	}
	return buys
}

// StrategyHoldings 回放各策略名下的持股数（策略 key → 证券 → 股数）：带 StrategyKey 的已成交买入减卖出，
// 遇到除权（送转、拆股）按当日乘数折算，与 Replay 同一顺序（先除权、再按 ID 处理当日成交）。
// 同时回放整只证券的持仓（含手工委托）：任何一笔卖出后，各策略名下合计不超过当时的持仓，超出时按比例压缩，
// 并且压缩是持久的——之后手工再买进的数量不会回到策略名下（拿不准就取小，策略宁可少卖）。
// orders 应是回放后的委托（含刚撮合成交的）。
func StrategyHoldings(in Input, orders []Order) map[string]map[string]float64 {
	byDate := map[string][]Order{}
	tagged := false
	for _, o := range orders {
		if o.Status == StatusFilled {
			byDate[o.FillDate] = append(byDate[o.FillDate], o)
			tagged = tagged || o.StrategyKey != ""
		}
	}
	out := map[string]map[string]float64{}
	if !tagged {
		return out
	}
	mult := map[string]map[string]float64{}
	for code, bs := range in.Bars {
		for _, b := range bs {
			if b.Mult > 0 && b.Mult != 1 {
				if mult[code] == nil {
					mult[code] = map[string]float64{}
				}
				mult[code][b.Date] = b.Mult
			}
		}
	}
	held := map[string]float64{}
	for _, d := range in.Calendar {
		if d < in.Start {
			continue
		}
		for code, q := range held {
			if m := mult[code][d]; m > 0 {
				held[code] = q * m
			}
		}
		for _, codes := range out {
			for code, q := range codes {
				if m := mult[code][d]; m > 0 {
					codes[code] = q * m
				}
			}
		}
		fills := byDate[d]
		sort.Slice(fills, func(i, j int) bool { return fills[i].ID < fills[j].ID })
		for _, o := range fills {
			if o.Side == Buy {
				held[o.Code] += o.Qty
			} else {
				held[o.Code] = math.Max(0, held[o.Code]-sellQty(o.Qty, held[o.Code]))
			}
			if o.StrategyKey != "" {
				codes := out[o.StrategyKey]
				if codes == nil {
					codes = map[string]float64{}
					out[o.StrategyKey] = codes
				}
				if o.Side == Buy {
					codes[o.Code] += o.Qty
				} else {
					codes[o.Code] = math.Max(0, codes[o.Code]-sellQty(o.Qty, codes[o.Code]))
				}
			}
			if o.Side == Sell {
				clampOwned(out, o.Code, held[o.Code])
			}
		}
	}
	for key, codes := range out {
		for code, q := range codes {
			if q = orderQty(q); q <= 1e-9 {
				delete(codes, code)
			} else {
				codes[code] = q
			}
		}
		if len(codes) == 0 {
			delete(out, key)
		}
	}
	return out
}

// clampOwned 让各策略名下的同一证券合计不超过当前持仓，超出时按比例压缩。
func clampOwned(out map[string]map[string]float64, code string, held float64) {
	total := 0.0
	for _, codes := range out {
		total += codes[code]
	}
	if total <= held+1e-9 || total <= 0 {
		return
	}
	f := held / total
	for _, codes := range out {
		if q, ok := codes[code]; ok {
			codes[code] = q * f
		}
	}
}
