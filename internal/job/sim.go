package job

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/engine"
	"market-thermometer/internal/market"
	"market-thermometer/internal/numfmt"
	"market-thermometer/internal/perf"
	"market-thermometer/internal/sim"
	"market-thermometer/internal/store"
	"market-thermometer/internal/strategy/registry"
)

// SimStats 是模拟账户的绩效统计指标。
type SimStats struct {
	TotalRet     float64  `json:"totalRet"`
	CAGR         *float64 `json:"cagr"`
	Vol          *float64 `json:"vol"`
	MaxDD        float64  `json:"maxDD"`
	Sharpe       *float64 `json:"sharpe"`
	BenchRet     *float64 `json:"benchRet"`
	ExcessRet    *float64 `json:"excessRet"`
	FilledOrders int      `json:"filledOrders"`
	TradingDays  int      `json:"tradingDays"`
	perf.Ratios
}

// SimView 是一个模拟账户回放后的完整视图。
type SimView struct {
	Account store.SimAccount  `json:"account"`
	State   sim.State         `json:"state"`
	Stats   SimStats          `json:"stats"`
	Orders  []sim.Order       `json:"orders"`
	Bench   []float64         `json:"bench"` // 与 State.Curve 对齐的沪深300 收盘价
	Names   map[string]string `json:"names"`
	Cutoff  string            `json:"cutoff"` // 撮合只用到这一天（不含）之前的日线
	// 账户详情用独立日历核对回放，缺口不参与撮合或净值计算。
	ReplayMissingDays         []string `json:"replayMissingDays,omitempty"`
	ReplayCalendarUnavailable bool     `json:"replayCalendarUnavailable,omitempty"`
	// Holdings 是各策略名下的持股数（策略 key → 证券 → 股数），由带策略标记的已成交委托回放得出，未和当前持仓取小。
	Holdings map[string]map[string]float64 `json:"-"`
	quotes   *simQuotes
}

type simQuotes struct {
	prices map[string]float64
	dates  map[string]string
}

// simInputs 读取回放所需的本地数据：交易日历与基准（沪深300）、委托涉及证券的日线。
func simInputs(ctx context.Context, st *store.Store, hub *ds.Hub, mkt market.Market, acc store.SimAccount, orders []sim.Order, extra []string, now time.Time) (sim.Input, *simQuotes, map[string]float64, string, error) {
	bench, err := loadMetric(ctx, st, hub, mkt.Roles[market.RoleClose])
	if err != nil {
		return sim.Input{}, nil, nil, "", err
	}
	// 只撮合到今天之前：数据源当天的收盘价可能是临时值（stockdb 24:00 校对），成交价一旦记录就不再改写
	cutoff := now.In(ds.Shanghai).Format("2006-01-02")
	final := ds.LatestFinalDate(now)
	in := sim.Input{Start: acc.Start, Cash: acc.Cash, Params: acc.Params, Orders: orders, Bars: map[string][]ds.StockBar{}}
	benchAt := map[string]float64{}
	for _, p := range bench {
		if p.Date < cutoff {
			in.Calendar = append(in.Calendar, p.Date)
			benchAt[p.Date] = p.Value
		}
	}
	quotes := &simQuotes{prices: map[string]float64{}, dates: map[string]string{}}
	codes := append([]string(nil), extra...)
	for _, o := range orders {
		codes = append(codes, o.Code)
	}
	for _, c := range codes {
		if _, ok := in.Bars[c]; ok {
			continue
		}
		bars, err := st.StockBars(ctx, c, "")
		if err != nil {
			return sim.Input{}, nil, nil, "", err
		}
		in.Bars[c] = bars
		for i := len(bars) - 1; i >= 0; i-- {
			if bars[i].Date <= final {
				quotes.prices[c], quotes.dates[c] = bars[i].Close, bars[i].Date
				break
			}
		}
	}
	if in.Params.CheckPriceLimit {
		var items []store.Security
		for code := range in.Bars {
			items = append(items, store.Security{Kind: ds.TradingKind(code), Code: code})
		}
		names, err := st.SecurityNames(ctx, items)
		if err != nil {
			return sim.Input{}, nil, nil, "", err
		}
		in.Names = make(map[string]string, len(items))
		for _, item := range items {
			in.Names[item.Code] = names[item.Kind+":"+item.Code]
		}
	}
	return in, quotes, benchAt, cutoff, nil
}

func LoadSimJournal(ctx context.Context, st *store.Store, hub *ds.Hub, mkt market.Market, id int64, now time.Time) (sim.JournalStats, error) {
	acc, err := st.SimAccount(ctx, id)
	if err != nil {
		return sim.JournalStats{}, err
	}
	orders, err := st.SimOrders(ctx, id)
	if err != nil {
		return sim.JournalStats{}, err
	}
	orders = slices.DeleteFunc(orders, func(o sim.Order) bool { return o.Status != sim.StatusFilled })
	if len(orders) == 0 {
		return sim.TradeJournal(sim.Input{}), nil
	}
	in, _, bench, cutoff, err := simInputs(ctx, st, hub, mkt, acc, orders, nil, now)
	if err != nil {
		return sim.JournalStats{}, err
	}
	stats := sim.TradeJournal(in)
	if len(stats.Sales) == 0 {
		return stats, nil
	}
	// 回放日历来自沪深300序列。不能把缺一条指数记录当作休市，另用本地市场日历核对。
	cal, err := st.TradingCalendar(ctx, acc.Start, cutoff)
	if err != nil {
		return stats, nil // 日历不可用也保留已实现净额，前端单独提示缺少走势。
	}
	for _, order := range orders {
		if sale, ok := stats.Sales[order.ID]; ok {
			move := saleWindow(order.FillDate, in.Bars[order.Code], bench, cal, cutoff)
			sale.Move = &move
			stats.Sales[order.ID] = sale
		}
	}
	return stats, nil
}

// LoadSim 回放账户，保存新产生的撮合结果，返回视图。extra 为额外需要最新价的证券（下单、调仓时用）。
func LoadSim(ctx context.Context, st *store.Store, hub *ds.Hub, mkt market.Market, id int64, extra []string, now time.Time) (*SimView, map[string]float64, error) {
	v, prices, err := loadSim(ctx, st, hub, mkt, id, extra, now, true)
	if err == nil {
		v.checkReplayCalendar(ctx, st)
	}
	return v, prices, err
}

// 回放和基准都按沪深300的点位排日子。整天缺点时两列仍然等长，除权和已成交委托却可能被跳过。
func (v *SimView) checkReplayCalendar(ctx context.Context, st *store.Store) {
	start, err := time.Parse(time.DateOnly, v.Account.Start)
	end, endErr := time.Parse(time.DateOnly, v.Cutoff)
	cal, calErr := st.TradingCalendar(ctx, v.Account.Start, v.Cutoff)
	if err != nil || endErr != nil || calErr != nil {
		v.ReplayCalendarUnavailable = true
		return
	}
	seen := make(map[string]bool, len(v.State.Curve))
	for _, p := range v.State.Curve {
		seen[p.Date] = true
	}
	for day := start; day.Before(end); day = day.AddDate(0, 0, 1) {
		if d := day.Format(time.DateOnly); !seen[d] && cal.Open(day) {
			v.ReplayMissingDays = append(v.ReplayMissingDays, d)
		}
	}
}

// PreviewSim 与 LoadSim 相同地在内存中回放账户，但不保存撮合结果（供 AI 只读工具使用，绝不写库）。
func PreviewSim(ctx context.Context, st *store.Store, hub *ds.Hub, mkt market.Market, id int64, now time.Time) (*SimView, error) {
	v, _, err := loadSim(ctx, st, hub, mkt, id, nil, now, false)
	return v, err
}

func loadSim(ctx context.Context, st *store.Store, hub *ds.Hub, mkt market.Market, id int64, extra []string, now time.Time, persist bool) (*SimView, map[string]float64, error) {
	acc, err := st.SimAccount(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	orders, err := st.SimOrders(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	in, quotes, benchAt, cutoff, err := simInputs(ctx, st, hub, mkt, acc, orders, extra, now)
	if err != nil {
		return nil, nil, err
	}
	updated, state := sim.Replay(in)
	var changed []sim.Order
	for i, o := range updated {
		if orders[i].Status == sim.StatusPending && o.Status != sim.StatusPending {
			changed = append(changed, o)
		}
	}
	if persist {
		if err := st.UpdateSimOrders(ctx, changed, now); err != nil {
			return nil, nil, err
		}
	}
	if updated == nil {
		updated = []sim.Order{} // JSON 输出 [] 而不是 null
	}
	v := &SimView{Account: acc, State: state, Orders: updated, Cutoff: cutoff, Bench: []float64{}, Holdings: sim.StrategyHoldings(in, updated)}
	for _, p := range state.Curve {
		v.Bench = append(v.Bench, benchAt[p.Date])
	}
	v.Stats = computeSimStats(acc.Cash, state.Equity, state.Curve, v.Bench, updated)
	var items []store.Security
	seen := map[string]bool{}
	for _, o := range updated {
		if !seen[o.Code] {
			seen[o.Code] = true
			items = append(items, store.Security{Kind: o.Kind, Code: o.Code})
		}
	}
	names, err := st.SecurityNames(ctx, items)
	if err != nil {
		return nil, nil, err
	}
	v.Names = map[string]string{}
	for k, n := range names {
		_, code, _ := strings.Cut(k, ":")
		v.Names[code] = n
	}
	var keys []string
	for _, o := range updated {
		if o.StrategyKey != "" && !slices.Contains(keys, o.StrategyKey) {
			keys = append(keys, o.StrategyKey)
		}
	}
	if len(keys) > 0 {
		strategyNames, err := StrategyKeyNames(ctx, st, keys)
		if err != nil {
			return nil, nil, err
		}
		for i := range v.Orders {
			if k := v.Orders[i].StrategyKey; k != "" {
				v.Orders[i].StrategyName = strategyNames[k]
			}
		}
	}
	v.quotes = quotes
	return v, quotes.prices, nil
}

// HoldingOwner 是一只持仓里归某条策略名下的数量；持仓数量减去各策略名下合计就是手工部分。
type HoldingOwner struct {
	StrategyKey  string  `json:"strategyKey"`
	StrategyName string  `json:"strategyName"`
	Qty          float64 `json:"qty"`
}

// HoldingOwners 按策略拆分每只持仓的名下数量（code → 各策略名下），与调仓用的名下数量同一口径
// （sim.StrategyHoldings 回放，不超过当前持仓）；没有策略名下部分的持仓不出现在结果里（全部算手工）。
func HoldingOwners(ctx context.Context, st *store.Store, v *SimView) (map[string][]HoldingOwner, error) {
	out := map[string][]HoldingOwner{}
	if len(v.Holdings) == 0 {
		return out, nil
	}
	held := map[string]float64{}
	for _, ps := range v.State.Positions {
		held[ps.Code] = ps.Qty
	}
	keys := make([]string, 0, len(v.Holdings))
	for key := range v.Holdings {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	names, err := StrategyKeyNames(ctx, st, keys)
	if err != nil {
		return nil, err
	}
	for _, key := range keys {
		for code, qty := range v.Holdings[key] {
			if q := math.Min(qty, held[code]); q > 1e-9 {
				out[code] = append(out[code], HoldingOwner{StrategyKey: key, StrategyName: names[key], Qty: q})
			}
		}
	}
	return out, nil
}

// StrategyKeyNames 把委托上的策略 key 换成名称：cs:<id> 取已保存策略，mf:<id> 取多因子方案，builtin、thermo 取注册表；
// 已删除或暂不认识的 key 写“已删除的策略”，界面仍能看出这笔委托来自策略。
func StrategyKeyNames(ctx context.Context, st *store.Store, keys []string) (map[string]string, error) {
	out := make(map[string]string, len(keys))
	var custom map[int64]string
	for _, key := range keys {
		kind, raw, _ := strings.Cut(key, ":")
		id, _ := strconv.ParseInt(raw, 10, 64)
		switch kind {
		case "cs":
			if custom == nil {
				items, err := st.ListCustomStrategies(ctx)
				if err != nil {
					return nil, err
				}
				custom = make(map[int64]string, len(items))
				for _, it := range items {
					custom[it.ID] = it.Name
				}
			}
			out[key] = custom[id]
		case "mf":
			item, err := st.MultiFactorStrategy(ctx, id)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return nil, err
			}
			out[key] = item.Name
		case "builtin":
			if b, ok := registry.LookupBuiltin(key); ok {
				out[key] = b.Name
			}
		case "thermo":
			list, err := st.ThermoStrategies(ctx)
			if err != nil {
				return nil, err
			}
			for _, t := range list {
				if t.SID == raw {
					out[key] = t.Name
				}
			}
		}
		if out[key] == "" {
			out[key] = "已删除的策略"
		}
	}
	return out, nil
}

// settleSims 回放全部模拟账户，保存撮合结果（每日同步后调用）。
func (r *Runner) settleSims(ctx context.Context) {
	accs, err := r.store.SimAccounts(ctx)
	if err != nil || len(accs) == 0 {
		return
	}
	for _, a := range accs {
		unlock := r.store.LockSimOrders()
		if _, _, err := LoadSim(ctx, r.store, r.runtime(ctx).hub, r.mkt, a.ID, nil, r.now()); err != nil {
			r.logf("✗ 模拟账户 %s 撮合：%v", a.Name, err)
		}
		unlock()
	}
	r.logf("✓ 模拟账户撮合：%d 个账户", len(accs))
}

// PlaceSimOrders 校验并提交一批委托：任何一笔未通过风控检查则整批不提交，返回全部错误。
func PlaceSimOrders(ctx context.Context, st *store.Store, hub *ds.Hub, mkt market.Market, id int64, orders []sim.Order, source string, now time.Time) ([]int64, error) {
	unlock := st.LockSimOrders()
	defer unlock()
	// 手工与页面确认的委托不带策略标记：策略名下的数量只能由服务端按策略生成的委托记下，客户端不能自报。
	return placeSimOrders(ctx, st, hub, mkt, id, orders, source, now, 0, "", "")
}

// placeSimOrders 校验并提交；strategyKey 非空时给每笔委托记下策略（策略名下的持仓据此回放）。
func placeSimOrders(ctx context.Context, st *store.Store, hub *ds.Hub, mkt market.Market, id int64, orders []sim.Order, source string, now time.Time, proposalID int64, strategyVersion, strategyKey string) ([]int64, error) {
	orders = slices.Clone(orders)
	for i := range orders {
		orders[i].StrategyKey, orders[i].StrategyName = strategyKey, ""
	}
	if err := validateSimOrders(ctx, st, hub, mkt, id, orders, source, now); err != nil {
		if errors.Is(err, ErrSimRiskRejected) {
			// 风控拦截一律留痕（含熔断期间被拒的跟单与买入），写失败不影响拒绝结果。
			_ = st.AddAudit(context.WithoutCancel(ctx), "risk", "sim.risk.reject", strconv.FormatInt(id, 10),
				map[string]any{"source": source, "count": len(orders), "proposalId": proposalID, "reason": truncateText(err.Error(), 500)}, now)
		}
		return nil, err
	}
	if proposalID > 0 {
		return st.SubmitSimProposal(ctx, id, proposalID, strategyVersion, orders, now)
	}
	return st.InsertSimOrders(ctx, id, orders, now)
}

var ErrSimRiskRejected = errors.New("模拟委托未通过风控")

// checkSimOrders 规整委托字段（就地修改 orders）并逐笔执行 sim.Checkers，返回与 orders 对齐的拒绝原因（通过为 nil）。
// 第二个返回值是委托里证券的简称（代码 → 简称，取不到的没有）；第三个是无法开始检查的错误（数量不合法、代码无效、读库失败）。
func checkSimOrders(ctx context.Context, st *store.Store, hub *ds.Hub, mkt market.Market, id int64, orders []sim.Order, source string, now time.Time, persist bool, v *SimView) ([]error, map[string]string, error) {
	if len(orders) == 0 || len(orders) > 100 {
		return nil, nil, errors.New("一次须提交 1–100 笔委托")
	}
	var codes []string
	for i := range orders {
		o := &orders[i]
		o.Code = strings.TrimSpace(o.Code)
		o.Kind = ds.TradingKind(o.Code)
		if o.Kind == "" {
			return nil, nil, fmt.Errorf("%q 不是沪深京 A 股或场内基金代码（场外基金不支持模拟交易）", o.Code)
		}
		o.Source, o.PlacedDate, o.Status = source, now.In(ds.Shanghai).Format("2006-01-02"), sim.StatusPending
		o.Qty = math.Round(o.Qty*10000) / 10000
		codes = append(codes, o.Code)
	}
	// 只有只读预检能复用生成计划的回放，正式提交始终在委托锁内重新加载。
	if persist || v == nil {
		var err error
		v, _, err = loadSim(ctx, st, hub, mkt, id, codes, now, persist)
		if err != nil {
			return nil, nil, err
		}
	}
	prices := v.quotes.prices
	var pending []sim.Order
	for _, o := range v.Orders {
		if o.Status == sim.StatusPending {
			pending = append(pending, o)
		}
	}
	rules, err := st.SimRiskRules(ctx)
	if err != nil {
		return nil, nil, err
	}
	names, err := simRiskNames(ctx, st, orders, rules)
	if err != nil {
		return nil, nil, err
	}
	today := now.In(ds.Shanghai).Format("2006-01-02")
	errs := make([]error, len(orders))
	var accepted []sim.Order
	for i, o := range orders {
		in := sim.NewCheckInput(o, v.State, pending, accepted, prices, v.Account.Params)
		in.Risk = sim.NewRiskContext(rules, o, v.State, v.Orders, accepted, today, prices, names)
		if err := sim.CheckAll(in, v.Account.Params); err != nil {
			errs[i] = err
			continue
		}
		accepted = append(accepted, o)
	}
	return errs, names, nil
}

// validateSimOrders 校验一批委托：任何一笔未通过 sim.Checkers 就返回包含全部拒绝原因的错误（整批不提交）。
func validateSimOrders(ctx context.Context, st *store.Store, hub *ds.Hub, mkt market.Market, id int64, orders []sim.Order, source string, now time.Time) error {
	errs, names, err := checkSimOrders(ctx, st, hub, mkt, id, orders, source, now, true, nil)
	if err != nil {
		return err
	}
	var rejected []error
	for i, e := range errs {
		if e != nil {
			o := orders[i]
			rejected = append(rejected, fmt.Errorf("第 %d 笔（%s %s %s 股）：%w", i+1, sideText(o.Side), sim.SecLabel(names[o.Code], o.Code), numfmt.Thousands(o.Qty, -1), e))
		}
	}
	if len(rejected) > 0 {
		return fmt.Errorf("%w：%w", ErrSimRiskRejected, errors.Join(rejected...))
	}
	return nil
}

// PreviewSimOrderChecks 预检一批委托能否通过风控：与 PlaceSimOrders 用同一个 checkSimOrders（同一套 sim.Checkers、
// 同一时点的价格与当日统计），但不提交、不写审计。返回与 orders 对齐的拒绝原因，通过为空串。
// 只用于调仓预览逐笔提示；真正提交时 PlaceSimOrders 会重新完整校验，预检结果不能替代它。
func PreviewSimOrderChecks(ctx context.Context, st *store.Store, hub *ds.Hub, mkt market.Market, id int64, orders []sim.Order, source string, now time.Time) ([]string, error) {
	return previewSimOrderChecks(ctx, st, hub, mkt, id, orders, source, now, nil)
}

func previewSimOrderChecks(ctx context.Context, st *store.Store, hub *ds.Hub, mkt market.Market, id int64, orders []sim.Order, source string, now time.Time, v *SimView) ([]string, error) {
	errs, _, err := checkSimOrders(ctx, st, hub, mkt, id, slices.Clone(orders), source, now, false, v)
	if err != nil {
		return nil, err
	}
	out := make([]string, len(errs))
	for i, e := range errs {
		if e != nil {
			out[i] = e.Error()
		}
	}
	return out, nil
}

// AdviceTargets 把“按建议仓位调仓”换成调仓目标：有持仓时按现有持仓的市值比例整体缩放到建议总仓位，
// 不替用户换股（这条路径不限范围，sim.Rebalance 会卖掉目标里没有的持仓，所以不能只给一只代理 ETF）；空仓时由代理 ETF 承接建议仓位。
func AdviceTargets(st sim.State, weight float64, proxy string) []sim.Target {
	weight = math.Max(0, math.Min(1, weight))
	total := 0.0
	for _, ps := range st.Positions {
		if ps.Value > 0 {
			total += ps.Value
		}
	}
	if total <= 0 {
		return []sim.Target{{Code: proxy, Weight: weight}}
	}
	out := make([]sim.Target, 0, len(st.Positions))
	for _, ps := range st.Positions {
		if ps.Value > 0 {
			out = append(out, sim.Target{Code: ps.Code, Kind: ps.Kind, Weight: ps.Value / total * weight})
		}
	}
	return out
}

// simRiskNames 读取委托里证券的本地简称：禁买 ST 的判断与拦截原因里的“名称 代码”都用它。
func simRiskNames(ctx context.Context, st *store.Store, orders []sim.Order, rules sim.RiskRules) (map[string]string, error) {
	out := map[string]string{}
	items := make([]store.Security, 0, len(orders))
	for _, o := range orders {
		items = append(items, store.Security{Kind: o.Kind, Code: o.Code})
	}
	names, err := st.SecurityNames(ctx, items)
	if err != nil {
		if !rules.RejectST {
			return out, nil // 只是拦截原因里少个名称，不影响检查
		}
		return nil, err // 禁买 ST 要靠简称判断，读不到就不能放行
	}
	for _, it := range items {
		out[it.Code] = names[it.Kind+":"+it.Code]
	}
	return out, nil
}

func truncateText(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

func sideText(s string) string {
	if s == sim.Buy {
		return "买入"
	}
	return "卖出"
}

// RebalancePlan 是调仓预览：目标与生成的委托（未提交），以及这次调仓的范围与资金上限（方案 v6 §4.5）。
type RebalancePlan struct {
	Targets []sim.Target `json:"targets"`
	Orders  []sim.Order  `json:"orders"`
	Note    string       `json:"note"`

	Scope        *PlanScope `json:"scope,omitempty"`        // 范围；没有表示不限（只有“按首页建议”）
	AllocPct     float64    `json:"allocPct,omitempty"`     // 资金上限（占总资产）
	Budget       float64    `json:"budget,omitempty"`       // 总资产 × 资金上限
	TargetWeight float64    `json:"targetWeight,omitempty"` // 策略目标仓位（目标权重合计，相对资金上限）
	StrategyKey  string     `json:"strategyKey,omitempty"`
	StrategyName string     `json:"strategyName,omitempty"`
	// BuyOnly：没有策略标记（未保存的回测策略），只会买入、不会卖出。
	BuyOnly bool `json:"buyOnly,omitempty"`
	// Protected 是这次调仓不会动的持仓：范围外的整只持仓，以及范围内不归本策略的部分（InScope=true，例如手工买的）。
	Protected []PlanHolding `json:"protected,omitempty"`
	// OutOfTarget 是目标组合之外的持仓：不带 confirmSellOthers 时不卖；带了则已并入委托清单。
	OutOfTarget []PlanHolding `json:"outOfTarget,omitempty"`
	// Prices 是委托证券的最新收盘价（预览估算金额用；实际成交价以撮合日收盘价为准）。
	Prices map[string]float64 `json:"prices,omitempty"`
	// 试算和提案保留实际取价日，停牌等情况下可能早于信号日。
	PriceDates map[string]string `json:"priceDates,omitempty"`
	// 仅跟踪试算使用，正式委托不接受预检结论。
	PreviewChecks []string `json:"-"`
	// ReservedCash 是同账户里别的策略或手工待成交买单预计占用的现金（按策略调仓时从可用资金里扣掉）。
	ReservedCash float64 `json:"reservedCash,omitempty"`
	EmptyReason  string  `json:"emptyReason,omitempty"` // 试算无委托时能确定的原因
}

// PlanScope 是调仓范围（证券代码）。
type PlanScope struct {
	Codes []string `json:"codes"`
}

// PlanHolding 是预览里列出的一只持仓。
type PlanHolding struct {
	Code    string  `json:"code"`
	Name    string  `json:"name"`
	Qty     float64 `json:"qty"`
	Value   float64 `json:"value"`
	InScope bool    `json:"inScope,omitempty"`
}

// Confirmation 是预览的确认码：账户、日期与预览内容（不含证券简称，简称后台补全时不应让确认失效）一致才能提交。
func (p *RebalancePlan) Confirmation(id int64, date string) string {
	c := *p
	c.Protected = stripHoldingNames(p.Protected)
	c.OutOfTarget = stripHoldingNames(p.OutOfTarget)
	encoded, _ := json.Marshal(&c)
	prefix := []byte(strconv.FormatInt(id, 10) + "/" + date + "/")
	digest := sha256.Sum256(append(prefix, encoded...))
	return hex.EncodeToString(digest[:])
}

func stripHoldingNames(list []PlanHolding) []PlanHolding {
	out := slices.Clone(list)
	for i := range out {
		out[i].Name = ""
	}
	return out
}

// 调仓预览的三种范围。
const (
	PlanAll       = ""          // 不限范围：目标之外的持仓全部卖出（只有“按首页建议调整总仓位”）
	PlanPortfolio = "portfolio" // 目标组合、代理 ETF：范围 = 目标；目标之外的持仓列入 OutOfTarget，SellOthers 时才卖
	PlanStrategy  = "strategy"  // 按策略：范围 + 名下数量 + 资金上限
)

// PlanOptions 描述一次调仓的范围与资金上限。零值为 PlanAll。
type PlanOptions struct {
	previewOnly bool // 跟踪试算不把旧挂单的回放结果写回账户
	proposal    bool // 保存提案时记录取价日
	Mode        string
	// SellOthers：目标组合方式下同时卖出目标之外的持仓（用户在预览里勾选确认）。
	SellOthers bool
	// 以下只用于 PlanStrategy。
	Codes        []string // 范围（目标代码总在范围内）
	OwnedInScope bool     // 名下的全部持仓都纳入范围（多因子：换掉的旧持仓要卖）
	StrategyKey  string   // 空表示没有策略标记：只买不卖
	StrategyName string
	AllocPct     float64 // 资金上限 (0, 1]
}

// PlanRebalance 按目标权重生成调仓委托预览。
func PlanRebalance(ctx context.Context, st *store.Store, hub *ds.Hub, mkt market.Market, id int64, targets []sim.Target, note string, now time.Time, opt PlanOptions) (*RebalancePlan, error) {
	var codes []string
	for i := range targets {
		targets[i].Kind = ds.TradingKind(targets[i].Code)
		if targets[i].Kind == "" {
			return nil, fmt.Errorf("%s 不是沪深京 A 股或场内基金（场外基金不支持模拟交易）", targets[i].Code)
		}
		codes = append(codes, targets[i].Code)
	}
	v, prices, err := loadSim(ctx, st, hub, mkt, id, codes, now, !opt.previewOnly)
	if err != nil {
		return nil, err
	}
	plan := &RebalancePlan{Targets: targets, Note: note}
	scope := sim.Scope{}
	// 待成交委托会让预览失真：要求先等它们成交或撤单。按策略调仓只看这条策略自己的、以及范围内未标记的待成交委托；
	// 同账户别的策略的待成交买单不挡，但它们预计占用的现金从可用资金里扣掉（与提交时 BasicChecker 扣待成交买单同口径）。
	for _, o := range v.Orders {
		if o.Status != sim.StatusPending {
			continue
		}
		if opt.Mode != PlanStrategy || (opt.StrategyKey != "" && o.StrategyKey == opt.StrategyKey) ||
			(o.StrategyKey == "" && (slices.Contains(opt.Codes, o.Code) || slices.Contains(codes, o.Code))) {
			return nil, errors.New("还有待成交的委托，等它们成交或撤单后再调仓")
		}
		if o.Side == sim.Buy && prices[o.Code] > 0 {
			plan.ReservedCash += sim.EstimateCost(o, prices[o.Code], v.Account.Params)
		}
	}
	scope.ReservedCash = plan.ReservedCash
	switch opt.Mode {
	case PlanAll:
	case PlanPortfolio:
		for _, ps := range v.State.Positions {
			if !slices.Contains(codes, ps.Code) {
				plan.OutOfTarget = append(plan.OutOfTarget, PlanHolding{Code: ps.Code, Name: v.Names[ps.Code], Qty: ps.Qty, Value: ps.Value})
			}
		}
		if !opt.SellOthers {
			scope.Codes = slices.Clone(codes)
			plan.Scope = &PlanScope{Codes: scope.Codes}
		}
	case PlanStrategy:
		if !(opt.AllocPct > 0 && opt.AllocPct <= 1) {
			return nil, errors.New("资金上限须在 1%–100% 之间")
		}
		scope.AllocPct, scope.Codes = opt.AllocPct, slices.Clone(opt.Codes)
		if opt.StrategyKey == "" {
			scope.BuyOnly = true
		} else {
			scope.Owned = map[string]float64{}
			for code, qty := range v.Holdings[opt.StrategyKey] {
				scope.Owned[code] = qty
				if opt.OwnedInScope && !slices.Contains(scope.Codes, code) {
					scope.Codes = append(scope.Codes, code)
				}
			}
		}
		for _, code := range codes {
			if !slices.Contains(scope.Codes, code) {
				scope.Codes = append(scope.Codes, code)
			}
		}
		slices.Sort(scope.Codes)
		if scope.Codes == nil {
			scope.Codes = []string{}
		}
		plan.Scope = &PlanScope{Codes: scope.Codes}
		plan.AllocPct, plan.Budget = opt.AllocPct, math.Round(v.State.Equity*opt.AllocPct*100)/100
		plan.StrategyKey, plan.StrategyName, plan.BuyOnly = opt.StrategyKey, opt.StrategyName, scope.BuyOnly
		for _, t := range targets {
			plan.TargetWeight += t.Weight
		}
		for _, ps := range v.State.Positions {
			if !scope.Contains(ps.Code) {
				plan.Protected = append(plan.Protected, PlanHolding{Code: ps.Code, Name: v.Names[ps.Code], Qty: ps.Qty, Value: ps.Value})
			} else if !scope.BuyOnly {
				if rest := ps.Qty - scope.OwnedQty(ps.Code, ps.Qty); rest > 1e-6 {
					plan.Protected = append(plan.Protected, PlanHolding{Code: ps.Code, Name: v.Names[ps.Code], Qty: rest, Value: math.Round(rest*ps.Price*100) / 100, InScope: true})
				}
			}
		}
	default:
		return nil, fmt.Errorf("未知的调仓范围 %q", opt.Mode)
	}
	if plan.Orders, err = sim.Rebalance(v.State, targets, prices, v.Account.Params, scope); err != nil {
		return nil, err
	}
	if opt.previewOnly {
		if len(plan.Orders) == 0 {
			plan.EmptyReason = emptyBindingReason(v, plan, scope, prices)
			plan.PreviewChecks = []string{}
		} else {
			plan.PreviewChecks, err = previewSimOrderChecks(ctx, st, hub, mkt, id, plan.Orders, "strategy", now, v)
			if err != nil {
				return nil, err
			}
		}
	}
	if opt.previewOnly || opt.proposal {
		plan.PriceDates = make(map[string]string, len(plan.Orders))
	}
	for _, o := range plan.Orders {
		if plan.PriceDates != nil {
			plan.PriceDates[o.Code] = v.quotes.dates[o.Code]
		}
		if prices[o.Code] > 0 {
			if plan.Prices == nil {
				plan.Prices = map[string]float64{}
			}
			plan.Prices[o.Code] = prices[o.Code]
		}
	}
	return plan, nil
}

// 只给出能按名下数量和整手约束核实的原因。现金不足、停牌或未能清掉的零股不算达标。
func emptyBindingReason(v *SimView, plan *RebalancePlan, scope sim.Scope, prices map[string]float64) string {
	owned := map[string]float64{}
	for _, pos := range v.State.Positions {
		if q := scope.OwnedQty(pos.Code, pos.Qty); scope.Contains(pos.Code) && q > 0 {
			owned[pos.Code] = q
		}
	}
	if plan.TargetWeight == 0 && len(owned) == 0 {
		return "目标空仓，名下没有需要卖出的持仓"
	}
	budget := v.State.Equity * plan.AllocPct * (1 - sim.CashBuffer)
	held := len(owned) > 0
	for _, t := range plan.Targets {
		if t.Weight == 0 {
			continue
		}
		price := prices[t.Code]
		if price <= 0 || math.Abs(t.Weight*budget/price-owned[t.Code]) >= float64(v.Account.Params.LotSize) {
			return ""
		}
		delete(owned, t.Code)
	}
	if len(owned) > 0 {
		return ""
	}
	if held {
		return "名下持仓与目标的差额均不足一手"
	}
	return "各标的分到的预算均不足一手"
}

// PortfolioTargets 把组合的权重归一化为调仓目标（场外基金不支持）。
func PortfolioTargets(p store.Portfolio) ([]sim.Target, error) {
	total := 0.0
	for _, it := range p.Items {
		if it.Kind == store.SecOFund {
			return nil, fmt.Errorf("组合中的场外基金 %s 不能用于模拟交易", it.Code)
		}
		total += it.Weight
	}
	if total <= 0 {
		return nil, errors.New("组合没有持仓")
	}
	out := make([]sim.Target, 0, len(p.Items))
	for _, it := range p.Items {
		out = append(out, sim.Target{Code: it.Code, Weight: it.Weight / total})
	}
	return out, nil
}

// StrategyPosition 是温度计策略在最新交易日的分层仓位：估值档底仓 ± 最近一次信号的加减仓（与回测“估值底仓 + 温度计加减仓”同口径）。
type StrategyPosition struct {
	Date       string  `json:"date"`
	Tier       string  `json:"tier"`
	Base       float64 `json:"base"`
	Overlay    float64 `json:"overlay"`
	Weight     float64 `json:"weight"`
	LastSignal string  `json:"lastSignal,omitempty"`
}

// ErrValuationUnknown 表示最新交易日的估值档未知（通常是缺沪深300 PE 或国债收益率），不能给出仓位建议。
var ErrValuationUnknown = errors.New("估值档未知（缺沪深300 市盈率或国债收益率历史），暂不能给出仓位建议，请先补齐核心指标")

// ThermometerPosition 按生效参数计算最新的分层仓位。
func ThermometerPosition(ctx context.Context, st *store.Store, hub *ds.Hub, mkt market.Market, now time.Time) (StrategyPosition, error) {
	p, err := st.ActiveParams(ctx, now)
	if err != nil {
		return StrategyPosition{}, err
	}
	res, _, err := Run(ctx, st, hub, mkt, p)
	if err != nil {
		return StrategyPosition{}, err
	}
	if len(res.Days) == 0 {
		return StrategyPosition{}, errors.New("还没有得分数据")
	}
	// 与首页仓位建议同一规则（engine.CurrentAdvice）。估值档未知时不按“合理”档的底仓驱动调仓。
	advice, ok := engine.CurrentAdvice(res.Days, res.Events, p.Position)
	if !ok {
		return StrategyPosition{}, ErrValuationUnknown
	}
	last := res.Days[len(res.Days)-1]
	return StrategyPosition{Date: last.Date, Tier: advice.Tier, Base: advice.Base, Overlay: advice.Overlay, Weight: advice.Weight, LastSignal: advice.LastSignal}, nil
}

func computeSimStats(initCash, equity float64, curve []sim.Point, bench []float64, orders []sim.Order) SimStats {
	st := SimStats{TradingDays: len(curve)}
	if initCash > 0 {
		st.TotalRet = equity/initCash - 1
	}
	traded := map[string]float64{}
	for _, o := range orders {
		if o.Status == sim.StatusFilled {
			st.FilledOrders++
			traded[o.FillDate] += o.Amount
		}
	}
	if len(curve) < 2 {
		return st
	}
	nav, turnover := make([]float64, len(curve)), make([]float64, len(curve))
	for i, point := range curve {
		previous := initCash
		if i > 0 {
			previous = curve[i-1].Equity
		}
		nav[i], turnover[i] = point.Equity, perf.TradeFraction(traded[point.Date], previous)
	}
	result := perf.Analyze(nav, bench, perf.Config{Turnover: turnover})
	st.MaxDD, st.Ratios = result.MaxDD, result.Ratios
	if len(nav) >= 6 && initCash > 0 && equity > 0 {
		st.CAGR = new(perf.Annualized(initCash, equity, len(nav)-1, perf.CNPeriods))
		if result.Vol > 0 {
			st.Vol, st.Sharpe = &result.Vol, result.Sharpe
		}
	}

	if len(bench) == len(curve) && bench[0] > 0 && bench[len(bench)-1] > 0 {
		br := bench[len(bench)-1]/bench[0] - 1
		ex := st.TotalRet - br
		st.BenchRet = &br
		st.ExcessRet = &ex
	}
	return st
}
