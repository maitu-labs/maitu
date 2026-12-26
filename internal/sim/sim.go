// Package sim 是模拟交易的纯函数：按本地日线撮合委托、回放账户得到持仓、资金与净值。
//
// 模型与券商无关：账户只记初始资金与交易参数，委托是唯一的事实记录；持仓与资金从委托逐笔回放得到，
// 所以每一笔“委托 → 成交 → 持仓”都可追溯。已成交 / 已拒绝 / 已过期的委托保持记录的结果不变
// （数据源事后修正不会改写历史成交），只有待成交的委托参与撮合。
//
// 默认假设（均为 Params 参数，见 docs/sim.md）：
//   - D 日提交的委托在 D 之后的第一个交易日按该证券当日收盘价（不复权）成交，买入加、卖出减滑点；
//   - 该证券当日没有日线（停牌）则顺延，提交后超过 ExpireDays 个交易日仍未成交则过期；
//   - 买入须为整手（LotSize）；卖出须为整手，或一次卖光全部可卖数量（零股）；
//   - T+1：当日买入成交的数量当日不可卖；
//   - 佣金按成交额 × 费率、不足最低佣金按最低收；印花税只对股票卖出收取；
//   - 持仓期间的分红送转按除权乘数折算持股数（相当于红利再投资，不计红利税）；
//   - 默认按证券板块检查涨跌停，成交量约束不参与模拟盘撮合。
package sim

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"

	ds "market-thermometer/internal/datasource"
)

// Params 是交易参数。
type Params struct {
	CommissionRate  float64 `json:"commissionRate"`  // 佣金费率，0.00025 = 万 2.5
	MinCommission   float64 `json:"minCommission"`   // 最低佣金（元）
	StampDuty       float64 `json:"stampDuty"`       // 印花税（股票卖出），0.0005 = 万 5
	SlippageBps     float64 `json:"slippageBps"`     // 滑点（基点），买入价上浮、卖出价下浮
	LotSize         int     `json:"lotSize"`         // 每手股数
	ExpireDays      int     `json:"expireDays"`      // 委托提交后最多等待的交易日数
	MaxOrderAmount  float64 `json:"maxOrderAmount"`  // 单笔委托金额上限（元），0 为不限（风控）
	CheckPriceLimit bool    `json:"checkPriceLimit"` // 按板块检查涨跌停价
}

// DefaultParams 是常见 A 股零售费率。
func DefaultParams() Params {
	return Params{CommissionRate: 0.00025, MinCommission: 5, StampDuty: 0.0005, SlippageBps: 5, LotSize: 100, ExpireDays: 5, CheckPriceLimit: true}
}

// Validate 检查参数。
func (p Params) Validate() error {
	switch {
	case p.CommissionRate < 0 || p.CommissionRate > 0.01, p.StampDuty < 0 || p.StampDuty > 0.01:
		return errors.New("费率须在 0–1% 之间")
	case p.MinCommission < 0, p.SlippageBps < 0 || p.SlippageBps > 500:
		return errors.New("最低佣金须非负，滑点须在 0–500 基点之间")
	case p.LotSize < 1, p.ExpireDays < 1 || p.ExpireDays > 60:
		return errors.New("每手股数须 ≥1，过期天数须在 1–60 之间")
	case p.MaxOrderAmount < 0:
		return errors.New("单笔上限须非负")
	}
	return nil
}

// 委托状态与方向。
const (
	StatusPending  = "pending"
	StatusFilled   = "filled"
	StatusRejected = "rejected"
	StatusExpired  = "expired"
	StatusCanceled = "canceled"

	Buy  = "buy"
	Sell = "sell"
)

// Order 是一笔委托（同时记录撮合结果）。
type Order struct {
	ID         int64   `json:"id"`
	Code       string  `json:"code"`
	Kind       string  `json:"kind"` // stock | fund（场内基金）
	Side       string  `json:"side"`
	Qty        float64 `json:"qty"`
	PlacedDate string  `json:"placedDate"` // 提交日（北京时间），在其后的第一个交易日撮合
	Source     string  `json:"source"`     // manual | rebalance | strategy
	Note       string  `json:"note,omitempty"`
	Status     string  `json:"status"`
	FillDate   string  `json:"fillDate,omitempty"`
	FillPrice  float64 `json:"fillPrice,omitempty"`
	Amount     float64 `json:"amount,omitempty"` // 成交金额（不含费用）
	Fee        float64 `json:"fee,omitempty"`
	Reason     string  `json:"reason,omitempty"`     // 拒绝 / 过期原因
	ReviewTags string  `json:"reviewTags,omitempty"` // 逗号分隔
	ReviewNote string  `json:"reviewNote,omitempty"`
	// StrategyKey 是生成这笔委托的策略（cs:<id>、mf:<id> 等），手工与无策略的调仓为空；
	// 策略名下的持仓由带这个标记的已成交委托回放得出（StrategyHoldings）。
	StrategyKey  string `json:"strategyKey,omitempty"`
	StrategyName string `json:"strategyName,omitempty"` // 只在读取时按 StrategyKey 填写，不入库
}

// Position 是一只证券的持仓。
type Position struct {
	Code      string  `json:"code"`
	Kind      string  `json:"kind"`
	Qty       float64 `json:"qty"`
	Cost      float64 `json:"cost"`      // 持仓成本合计（含买入费用）
	Price     float64 `json:"price"`     // 最新收盘价
	PriceDate string  `json:"priceDate"` // 最新收盘价的日期
	Value     float64 `json:"value"`
	PnL       float64 `json:"pnl"` // 浮动盈亏 = 市值 − 成本
}

// Point 是净值曲线的一天。
type Point struct {
	Date   string  `json:"date"`
	Equity float64 `json:"equity"`
	Cash   float64 `json:"cash"`
}

// State 是回放后的账户状态。
type State struct {
	Cash        float64              `json:"cash"`
	Positions   []Position           `json:"positions"`
	Equity      float64              `json:"equity"`
	Realized    float64              `json:"realized"` // 已实现盈亏（卖出所得 − 对应成本 − 卖出费用）
	Fees        float64              `json:"fees"`
	Curve       []Point              `json:"curve"`
	AsOf        string               `json:"asOf"` // 回放到的最后一个交易日
	Attribution []HoldingAttribution `json:"-"`

	AttributionBase float64 `json:"-"` // 区间前最后收盘的总资产；区间内开户则用初始资金
}

// Input 是一次回放的输入。
type Input struct {
	Start    string // 账户起始日：只回放不早于它的交易日
	Cash     float64
	Params   Params
	Calendar []string                 // 交易日历（升序）
	Bars     map[string][]ds.StockBar // 证券 → 本地日线（升序，不复权收盘 + 除权乘数）
	Orders   []Order                  // 按 ID 升序
	Names    map[string]string        // 证券代码 → 本地简称，用于识别 ST 与部分场内基金

	AttributionFrom string // 只限定归因起点，不截断账户回放、撮合或日线
}

type pos struct {
	kind        string
	qty, cost   float64
	boughtToday float64
	lastPrice   float64
	lastDate    string
	entryDay    float64
}

// Replay 回放账户：按交易日处理除权、撮合待成交委托、计算净值。返回更新后的委托（状态可能变化）与账户状态。
func Replay(in Input) ([]Order, State) {
	return replay(in, nil)
}

func replay(in Input, journal *journalAccumulator) ([]Order, State) {
	orders := append([]Order(nil), in.Orders...)
	sort.Slice(orders, func(i, j int) bool { return orders[i].ID < orders[j].ID })
	bar := map[string]map[string]ds.StockBar{}
	prevClose := map[string]map[string]float64{}
	for code, bs := range in.Bars {
		m := make(map[string]ds.StockBar, len(bs))
		pm := make(map[string]float64, len(bs))
		for idx, b := range bs {
			m[b.Date] = b
			if idx > 0 {
				pm[b.Date] = bs[idx-1].Close
			}
		}
		bar[code] = m
		prevClose[code] = pm
	}
	cash := in.Cash
	ps := map[string]*pos{}
	st := State{AttributionBase: in.Cash}
	contributions := map[string]*holdingStats{}
	from := in.AttributionFrom
	waited := map[int]int{} // 委托下标 → 已等待的交易日数

	for day, d := range in.Calendar {
		if d < in.Start {
			continue
		}
		if from != "" && d >= from {
			// 先取前收，再处理区间首日分红送转。保留原持仓和成本，只结转期初浮盈的相反数。
			if n := len(st.Curve); n > 0 {
				st.AttributionBase = st.Curve[n-1].Equity
				contributions = openingAttribution(ps)
			}
			from = ""
		}
		// 1. 除权：持股数 × 乘数
		for code, p := range ps {
			p.boughtToday = 0
			if b := bar[code][d]; b.Mult > 0 && b.Mult != 1 {
				p.qty *= b.Mult
			}
		}
		// 2. 委托：已成交的按记录回放；待成交的撮合
		for i := range orders {
			o := &orders[i]
			switch {
			case o.Status == StatusFilled && o.FillDate == d:
				dc, dr := tallySimFill(ps, contributions, o, day, in.Params, journal)
				cash, st.Realized = cash+dc, st.Realized+dr
			case o.Status == StatusPending && o.PlacedDate < d:
				b, ok := bar[o.Code][d]
				if !ok {
					waited[i]++
					if waited[i] >= in.Params.ExpireDays {
						o.Status, o.Reason = StatusExpired, fmt.Sprintf("提交后 %d 个交易日没有该证券的日线（停牌或本地缺数），已过期", waited[i])
					}
					continue
				}
				if in.Params.CheckPriceLimit && AtPriceLimit(o.Code, in.Names[o.Code], d, o.Side, prevClose[o.Code][d], b.Close, b.Mult) {
					waited[i]++
					if waited[i] >= in.Params.ExpireDays {
						dirText := "涨停无法买入"
						if o.Side == Sell {
							dirText = "跌停无法卖出"
						}
						o.Status, o.Reason = StatusExpired, fmt.Sprintf("连续 %d 个交易日%s，已过期", waited[i], dirText)
					}
					continue
				}
				if reason := match(o, b, d, cash, ps, in.Params); reason != "" {
					o.Status, o.Reason, o.FillDate = StatusRejected, reason, d
					continue
				}
				dc, dr := tallySimFill(ps, contributions, o, day, in.Params, nil)
				cash, st.Realized = cash+dc, st.Realized+dr
			}
		}
		// 3. 成交后统一按不含滑点的收盘价估值，含当天新建仓的证券。
		eq := cash
		for code, p := range ps {
			if b := bar[code][d]; b.Close > 0 {
				p.lastPrice, p.lastDate = b.Close, d
			}
			eq += p.qty * p.lastPrice
		}
		st.Curve = append(st.Curve, Point{Date: d, Equity: eq, Cash: cash})
		st.AsOf = d
	}

	st.Cash, st.Equity = cash, cash
	for _, o := range orders {
		if o.Status == StatusFilled {
			st.Fees += o.Fee
		}
	}
	codes := make([]string, 0, len(ps))
	for c := range ps {
		codes = append(codes, c)
	}
	sort.Strings(codes)
	for _, c := range codes {
		p := ps[c]
		if p.qty <= 1e-9 {
			continue
		}
		v := p.qty * p.lastPrice
		st.Equity += v
		st.Positions = append(st.Positions, Position{Code: c, Kind: p.kind, Qty: orderQty(p.qty), Cost: p.cost, Price: p.lastPrice,
			PriceDate: p.lastDate, Value: v, PnL: v - p.cost})
		contributions[c].Unrealized += v - p.cost
	}
	if from != "" { // 区间内还没有收盘
		st.AttributionBase = st.Equity
		contributions = nil
	}
	st.Attribution = holdingAttributions(contributions, st.Equity-st.AttributionBase)
	return orders, st
}

func orderAmounts(o Order, close float64, p Params) (price, amount, fee float64) {
	slip := p.SlippageBps / 10000
	price = close * (1 + slip)
	if o.Side == Sell {
		price = close * (1 - slip)
	}
	amount = price * o.Qty
	fee = math.Max(amount*p.CommissionRate, p.MinCommission)
	if o.Side == Sell && o.Kind == "stock" {
		fee += amount * p.StampDuty
	}
	return price, amount, fee
}

// orderQty 是账户、策略和委托共用的数量精度。除权和成本分摊保留完整精度。
func orderQty(q float64) float64 { return round(q, 4) }

// sellQty 在委托精度下卖光时结清实际余量，不改写委托数量。
func sellQty(q, available float64) float64 {
	if available > 0 && orderQty(available) > 0 && orderQty(q) == orderQty(available) {
		return available
	}
	return q
}

// match 按当日收盘价撮合一笔待成交委托；成交时填写成交字段并返回 ""，否则返回拒绝原因。
func match(o *Order, b ds.StockBar, d string, cash float64, ps map[string]*pos, p Params) string {
	lot := float64(p.LotSize)
	execution := *o
	switch o.Side {
	case Buy:
		if o.Qty <= 0 || math.Mod(o.Qty, lot) != 0 {
			return fmt.Sprintf("买入数量须为 %d 的整数倍", p.LotSize)
		}
	case Sell:
		avail := 0.0
		if q := ps[o.Code]; q != nil {
			avail = q.qty - q.boughtToday
		}
		qty := sellQty(o.Qty, avail)
		if orderQty(o.Qty) <= 0 || qty > avail {
			return fmt.Sprintf("可卖数量不足：委托 %.0f，可卖 %.0f", o.Qty, avail)
		}
		if math.Mod(o.Qty, lot) != 0 && qty != avail {
			return fmt.Sprintf("卖出数量须为 %d 的整数倍，或一次卖出全部可卖数量", p.LotSize)
		}
		execution.Qty = qty
	default:
		return "未知的买卖方向"
	}
	price, amount, fee := orderAmounts(execution, b.Close, p)
	if o.Side == Buy && amount+fee > cash+1e-6 {
		return fmt.Sprintf("资金不足：需要 %.2f，可用 %.2f", amount+fee, cash)
	}
	o.Status, o.FillDate, o.FillPrice, o.Amount, o.Fee, o.Reason = StatusFilled, d, round(price, 4), round(amount, 2), round(fee, 2), ""
	return ""
}

// applyFill 把一笔已成交委托计入持仓，返回资金变化与已实现盈亏（平均成本法，成本随除权折算的持股数分摊）。
func applyFill(ps map[string]*pos, o *Order) (cashDelta, realized float64) {
	p := ps[o.Code]
	if p == nil {
		p = &pos{kind: o.Kind}
		ps[o.Code] = p
	}
	if o.Side == Buy {
		if p.qty == 0 {
			p.lastPrice, p.lastDate = o.FillPrice, o.FillDate
		}
		p.qty += o.Qty
		p.boughtToday += o.Qty
		p.cost += o.Amount + o.Fee
		return -(o.Amount + o.Fee), 0
	}
	qty := sellQty(o.Qty, p.qty-p.boughtToday)
	part := 0.0
	if p.qty > 0 {
		part = p.cost * math.Min(qty/p.qty, 1)
	}
	p.cost -= part
	p.qty -= qty
	if p.qty < 1e-6 {
		p.qty, p.cost = 0, 0
	}
	return o.Amount - o.Fee, o.Amount - o.Fee - part
}

func round(x float64, digits int) float64 {
	f := math.Pow(10, float64(digits))
	return math.Round(x*f) / f
}

// 涨跌幅限制的历次变化（生效日为首个交易日）。规则只写在 PriceLimitRateOn 一处。
const (
	// ChiNextRegistrationDate：创业板改革并试点注册制，涨跌幅由 10%（ST 5%）放宽到 20%，
	// 创业板、科创板相关基金同时由 10% 放宽到 20%。
	ChiNextRegistrationDate = "2020-08-24"
	// MainBoardSTLimitDate：沪深主板 ST、*ST 由 5% 放宽到 10%，与主板其他股票一致。
	// 来源：沪深交易所 2026 年修订的交易规则，见 https://www.stcn.com/article/detail/3998201.html 。
	// 创业板、科创板、北交所的 ST 这次没有变，仍按各自板块的幅度。
	MainBoardSTLimitDate = "2026-07-06"
)

// isWideLimitFund 判断场内基金的涨跌幅限制是不是 20%。交易所的规则：跟踪指数的成份股只有创业板、科创板股票的 ETF 和指数 LOF，
// 以及合同约定这类股票不低于非现金资产 80% 的 LOF 是 20%，其余基金 10%；名单由交易所公布。
// 来源：深交所交易规则（2026 年修订）3.3.13、上交所“科创板相关基金”（https://www.sse.com.cn/assortment/fund/star/ ）。
//   - 沪市有专用号段：588、589（科创板、科创创业 ETF），506（科创板封闭与定开基金）。其余号段里名称带“科创”的
//     （科创主题 LOF、科创债 ETF 等）是 10%，所以沪市不看名称。
//   - 深市没有专用号段，按简称认：带“创业”“双创”，或以“创50”等创业板指数的缩写开头。“科创债”“创新药”“信创”都不算。
//
// 2026-12-24 用全部 2,263 只有涨跌停价的场内基金核对过，和当天的实际涨跌停价全部一致。深市基金没有名称时按 10%。
func isWideLimitFund(code, name string) bool {
	if !ds.IsExchangeFund(code) {
		return false
	}
	switch code[:3] {
	case "588", "589", "506":
		return true
	}
	if code[0] != '1' || strings.Contains(name, "债") {
		return false
	}
	if strings.Contains(name, "创业") || strings.Contains(name, "双创") {
		return true
	}
	for _, prefix := range []string{"创50", "创100", "创中盘", "创科技"} {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}

// PriceLimitRate 返回现行规则下的涨跌幅限制，只用在还没到的交易日（读盘风险地图算下一交易日的涨跌停价）。
// 判断已有的行情一律用 PriceLimitRateOn，传行情所属的交易日。
func PriceLimitRate(code, name string) float64 { return PriceLimitRateOn(code, name, "") }

// PriceLimitRateOn 返回证券在 date（YYYY-MM-DD，行情所属的交易日）的涨跌幅限制：北交所 30%，科创板 20%，
// 创业板 20%，沪深主板 10%，场内基金见 isWideLimitFund；创业板（含相关基金）与主板 ST 更早的规则见上面两个生效日。date 为空表示现行规则。
// ST 状态只能按现在的简称判断（历史上戴帽摘帽的日期不在本地库里）。
func PriceLimitRateOn(code, name, date string) float64 {
	before := func(day string) bool { return date != "" && date < day }
	// 板块幅度优先于简称中的 ST：创业板、科创板和北交所的 ST 按板块规则。
	switch {
	case ds.IsBeijingShare(code):
		return .30
	case strings.HasPrefix(code, "688"), strings.HasPrefix(code, "689"):
		return .20
	case (ds.IsChiNext(code) || isWideLimitFund(code, name)) && !before(ChiNextRegistrationDate):
		return .20
	}
	if before(MainBoardSTLimitDate) {
		name = strings.TrimSpace(strings.ToUpper(name))
		for _, prefix := range []string{"ST", "*ST", "SST", "S*ST"} {
			if strings.HasPrefix(name, prefix) {
				return .05
			}
		}
	}
	return .10
}

// AtPriceLimit 判断 date（行情所属的交易日，不是当前时间）的不复权收盘价是否触及对应方向的涨跌停价格。
func AtPriceLimit(code, name, date, side string, previous, close, mult float64) bool {
	if !(previous > 0 && close > 0) {
		return false
	}
	if !(mult > 0) {
		mult = 1
	}
	rate := PriceLimitRateOn(code, name, date)
	base := previous / mult
	precision := 2
	if ds.IsExchangeFund(code) {
		precision = 3
	}
	scale := math.Pow10(precision)
	prevUnits := int64(math.Round(base * scale))
	pct := int64(math.Round(rate * 100))
	limitUnits := func(delta int64) int64 {
		return (prevUnits*(100+delta) + 50) / 100
	}
	closeUnits := int64(math.Round(close * scale))
	switch side {
	case Buy:
		return closeUnits >= limitUnits(pct)
	case Sell:
		return closeUnits <= limitUnits(-pct)
	}
	return false
}
