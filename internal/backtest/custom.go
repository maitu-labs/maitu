package backtest

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"market-thermometer/internal/datasource"
	"market-thermometer/internal/indicator"
	"market-thermometer/internal/perf"
)

// CustomTarget 是自定义策略的回测标的。
type CustomTarget struct {
	Kind   string `json:"kind"` // index | stock | fund | crypto
	Code   string `json:"code"` // 宽基指数、global: 指标、6 位股票/ETF 代码或加密交易对（BTC-USDT）
	Name   string `json:"name"`
	Venue  string `json:"venue,omitempty"`  // 加密：okx | binance，空为按本地读取顺序选首个有数据的交易所
	Market string `json:"market,omitempty"` // 加密：spot（默认）| perp
}

// CustomRule 是一条可视化买卖条件积木。
type CustomRule struct {
	Type   string  `json:"type"`   // ma_cross | price_ma | rsi | macd | boll | roc | bias | kdj | drawdown | breakout | vol_ratio | atr_pct | thermo | valuation | pe | pb
	Op     string  `json:"op"`     // cross_up | cross_down | gt | lt | gte | lte
	Param1 int     `json:"param1"` // 周期 1（如快均线、RSI/BIAS/KDJ/BOLL/突破/回撤/量比天数）
	Param2 int     `json:"param2"` // 周期 2（如慢均线）
	Value  float64 `json:"value"`  // 阈值
}

// CustomSpec 是用户可视化配置的完整策略定义（支持分批建仓、冷却期、逢跌补仓与分批止盈）。
type CustomSpec struct {
	Rotation       *RotationSpec      `json:"rotation,omitempty"`
	Plugin         string             `json:"plugin,omitempty"`
	PluginSettings map[string]float64 `json:"pluginSettings,omitempty"`
	Target         CustomTarget       `json:"target"`
	Benchmark      string             `json:"benchmark,omitempty"` // 空值用标的自身买入持有
	BuyLogic       string             `json:"buyLogic"`            // and | or
	BuyRules       []CustomRule       `json:"buyRules"`
	SellLogic      string             `json:"sellLogic"` // and | or
	SellRules      []CustomRule       `json:"sellRules"`
	PositionPct    float64            `json:"positionPct"`   // 最大目标仓位 0.1~1.0，默认 1.0
	BuyStepPct     float64            `json:"buyStepPct"`    // 单次买入加仓比例 0~1.0（0 表示一次性买满 PositionPct；如 0.3 表示每次买 30%）
	SellStepPct    float64            `json:"sellStepPct"`   // 单次卖出减仓比例 0~1.0（0 表示一次性清仓；如 0.5 表示每次卖 50%）
	CooldownDays   int                `json:"cooldownDays"`  // 连续加仓/减仓最小冷却交易日数（默认 0）
	AddDropPct     float64            `json:"addDropPct"`    // 已有仓位时，较上次买入价再下跌 >= 此百分比才允许加下一批（如 5 表示再跌 5%）
	StopLossPct    float64            `json:"stopLossPct"`   // 固定止损 %（0 关闭，按持仓均价计算，触发清仓）
	TakeProfitPct  float64            `json:"takeProfitPct"` // 固定止盈 %（0 关闭，按持仓均价计算）
	TrailingPct    float64            `json:"trailingPct"`   // 移动回撤止盈 %（0 关闭，自持仓期间最高价回落触发清仓）
	From           string             `json:"from"`
	To             string             `json:"to"`
	Split          string             `json:"split"`   // 样本内 / 样本外分界日
	CostBps        float64            `json:"costBps"` // 单边换手成本（bps）
	ExecLag        int                `json:"execLag"` // 0 信号日收盘，1 下一交易日收盘
	RiskFree       string             `json:"riskFree,omitempty"`
	BondYields     []perf.BondYield   `json:"-"`
	InitialCash    float64            `json:"initialCash,omitempty"` // 股票和场内基金回测初始资金，默认 100 万元
	RoundLots      *bool              `json:"roundLots,omitempty"`   // 默认按 100 股一手
	ExecutionName  string             `json:"-"`                     // 本地证券简称，用于识别 ST
}

// CustomSeriesPoint 是对齐后的每日行情与附加指标点（纯函数输入）。
type CustomSeriesPoint struct {
	Date                                   string
	Open                                   float64
	Close                                  float64 // 指数收盘或股票/ETF 后复权价
	High                                   float64 // 最高价（无扩展数据时回退 Close）
	Low                                    float64 // 最低价（无扩展数据时回退 Close）
	Volume                                 float64 // 成交量（无数据时为 0）
	VolumeKnown                            bool    // 有观测时，0 成交代表该日不可撮合
	OHLCFallback                           bool    // 指数仅有收盘价，用于提示 ATR 口径
	RawClose, Mult                         float64 // 不复权收盘与除权乘数，用于交易约束
	ThermoTS                               float64 // 大盘温度 T_s（NaN 表示无）
	ThermoV                                float64 // 大盘估值分位 V（NaN 表示无）
	PE                                     float64 // 标的 PE(TTM)（NaN 表示无）
	PB                                     float64 // 标的 PB（NaN 表示无）
	BenchmarkClose                         float64 // 截至该交易日可用的自选基准收盘价
	ROE, DivYieldTTM, ProfitYoY, DebtRatio *float64
	Name                                   string `json:"-"` // 本地证券简称，轮动回测判断涨跌停用（深市的创业板 ETF 只能按简称认）
}

// CustomTrade 是一笔完整的建仓→清仓往返交易（或期末未平仓持仓）。
type CustomTrade struct {
	BuyDate    string  `json:"buyDate"`
	BuyPrice   float64 `json:"buyPrice"` // 加权平均建仓成本
	SellDate   string  `json:"sellDate"`
	SellPrice  float64 `json:"sellPrice"`
	HoldDays   int     `json:"holdDays"`
	Ret        float64 `json:"ret"`
	BuyWhy     string  `json:"buyWhy"`
	SellWhy    string  `json:"sellWhy"`
	Tranches   int     `json:"tranches,omitempty"` // 本轮分批买入次数
	Open       bool    `json:"open,omitempty"`
	CrossSplit bool    `json:"crossSplit,omitempty"` // 样本内建仓，样本外平仓
}

func (tr CustomTrade) closedBetween(from, to string) bool {
	return !tr.Open && tr.SellDate >= from && tr.SellDate <= to
}

// CustomSignalMark 是图表上的买卖点标注。
type CustomSignalMark struct {
	SignalDate string  `json:"signalDate,omitempty"`
	Date       string  `json:"date"`
	Side       string  `json:"side"` // buy | sell | cancel
	Price      float64 `json:"price"`
	Reason     string  `json:"reason"`
}

// CustomMetrics 是某区间（全区间 / 样本内 / 样本外）的策略与基准对比统计。
type CustomMetrics struct {
	Period       string  `json:"period"` // all | in | out
	From         string  `json:"from"`
	To           string  `json:"to"`
	Days         int     `json:"days"`
	TotalRet     float64 `json:"totalRet"`
	CAGR         float64 `json:"cagr"`
	MaxDD        float64 `json:"maxDD"`
	Sharpe       float64 `json:"sharpe"`
	Exposure     float64 `json:"exposure"`
	Trades       int     `json:"trades"`
	WinRate      float64 `json:"winRate"`
	ProfitFactor float64 `json:"profitFactor"`
	BenchRet     float64 `json:"benchRet"`
	BenchCAGR    float64 `json:"benchCAGR"`
	BenchMaxDD   float64 `json:"benchMaxDD"`
	perf.Ratios
}

const minAnnualDays = 26

// CanAnnualize 判断回测区间是否有足够的净值点计算年化收益。
func CanAnnualize(days int) bool { return days >= minAnnualDays }

// AnnualizedReturns 将短区间与真实零收益区分开，供回测、体检及策略库展示。
func (m *CustomMetrics) AnnualizedReturns() (*float64, *float64) {
	if m == nil || !CanAnnualize(m.Days) {
		return nil, nil
	}
	return ptr(m.CAGR), ptr(m.BenchCAGR)
}

func (m CustomMetrics) MarshalJSON() ([]byte, error) {
	type metrics CustomMetrics
	cagr, bench := m.AnnualizedReturns()
	return json.Marshal(struct {
		metrics
		CAGR      *float64 `json:"cagr"`
		BenchCAGR *float64 `json:"benchCAGR"`
	}{metrics(m), cagr, bench})
}

// CustomResult 是自定义可视化策略的完整回测结果。
type CustomResult struct {
	Spec                CustomSpec         `json:"spec"`
	From                string             `json:"from"`
	To                  string             `json:"to"`
	Days                int                `json:"days"`
	OHLCFallbackDays    int                `json:"ohlcFallbackDays,omitempty"`
	Dates               []string           `json:"dates"`
	Close               []float64          `json:"close"`
	Equity              []float64          `json:"equity"`
	BenchEquity         []float64          `json:"benchEquity"`
	Position            []float64          `json:"position"`
	TargetWeight        float64            `json:"-"` // 最后的策略目标，用于模拟盘跟随。
	PendingTargetWeight float64            `json:"-"` // 最后一个待执行目标，含次日执行和顺延。
	HasPending          bool               `json:"-"` // 期末仍有待执行委托时为 true，目标可以明确为 0。
	Marks               []CustomSignalMark `json:"marks"`
	Trades              []CustomTrade      `json:"trades"`
	Summary             CustomMetrics      `json:"summary"`
	InSample            *CustomMetrics     `json:"inSample,omitempty"`
	OutSample           *CustomMetrics     `json:"outSample,omitempty"`
	Yearly              []YearlyStat       `json:"yearly"`

	closeSignal CustomSignalMark
}

// CloseIntent 返回策略组合在最后收盘的目标和当天新信号。顺延目标仍有效，但不重复告警。
func (r CustomResult) CloseIntent() (float64, CustomSignalMark) {
	weight, mark := r.TargetWeight, r.closeSignal
	if r.HasPending {
		weight = r.PendingTargetWeight
	}
	if r.Spec.ExecLag == 0 && len(r.Marks) > 0 {
		if last := r.Marks[len(r.Marks)-1]; last.Date == r.To && last.Side != "cancel" {
			mark = last
		}
	}
	return weight, mark
}

// ValidateCustomSpec 校验并补齐自定义策略默认值。
func ValidateCustomSpec(s *CustomSpec) error {
	if math.IsNaN(s.InitialCash) || math.IsInf(s.InitialCash, 0) || s.InitialCash < 0 {
		return fmt.Errorf("初始资金须为正数")
	}
	if !perf.ValidRiskFree(s.RiskFree) {
		return fmt.Errorf("无风险利率须为固定 2%% 或本地十年期国债")
	}
	if s.ExecLag < 0 || s.ExecLag > 1 {
		return fmt.Errorf("执行延迟仅支持 0 或 1 个交易日")
	}
	if s.Rotation != nil {
		return ValidateRotationSpec(s.Rotation)
	}
	switch {
	case s.Target.isExchangeSecurity():
		s.Target.Code = strings.TrimSpace(s.Target.Code)
		if !validRotationCode(s.Target.Code) || datasource.TradingKind(s.Target.Code) != s.Target.Kind {
			return fmt.Errorf("请输入与标的类型匹配的 6 位股票或场内基金代码")
		}
		// 旧基金策略省略默认资金，写回会改变策略版本和备份去重键。
		if s.Target.Kind == datasource.KindStock {
			s.InitialCash = s.startingCapital()
		}
	case s.Target.IsCrypto():
		if err := validateCryptoTarget(s); err != nil {
			return err
		}
	case s.Target.Kind == "" || s.Target.Kind == "index":
		code := strings.TrimSpace(s.Target.Code)
		if code != "" {
			if _, ok := datasource.LookupStrategyIndex(code); !ok {
				return fmt.Errorf("未知的回测指数：%s", code)
			}
		}
	default:
		return fmt.Errorf("未知的回测标的类型：%s", s.Target.Kind)
	}
	s.Benchmark = strings.TrimSpace(s.Benchmark)
	if s.Benchmark != "" {
		if _, ok := datasource.LookupStrategyIndex(s.Benchmark); !ok {
			return fmt.Errorf("未知的回测基准指数：%s", s.Benchmark)
		}
	}
	if s.Plugin != "" {
		s.CostBps = min(200, max(0, s.CostBps))
		return nil
	}
	if s.BuyLogic != "or" {
		s.BuyLogic = "and"
	}
	if s.SellLogic != "and" {
		s.SellLogic = "or"
	}
	if len(s.BuyRules) == 0 {
		return fmt.Errorf("请至少添加 1 条买入条件")
	}
	if len(s.SellRules) == 0 && s.StopLossPct <= 0 && s.TakeProfitPct <= 0 && s.TrailingPct <= 0 {
		return fmt.Errorf("请至少添加 1 条卖出条件或启用止盈/止损")
	}
	if s.PositionPct <= 0 || s.PositionPct > 1 {
		s.PositionPct = 1.0
	}
	if s.BuyStepPct < 0 || s.BuyStepPct > s.PositionPct {
		s.BuyStepPct = 0
	}
	if s.SellStepPct < 0 || s.SellStepPct > 1 {
		s.SellStepPct = 0
	}
	if s.CooldownDays < 0 {
		s.CooldownDays = 0
	}
	if s.AddDropPct < 0 {
		s.AddDropPct = 0
	}
	if s.CostBps < 0 {
		s.CostBps = 0
	}
	if s.CostBps > 200 {
		s.CostBps = 200
	}
	if s.StopLossPct < 0 {
		s.StopLossPct = 0
	}
	if s.TakeProfitPct < 0 {
		s.TakeProfitPct = 0
	}
	if s.TrailingPct < 0 {
		s.TrailingPct = 0
	}
	if s.From == "" {
		s.From = "2018-01-01"
	}
	return nil
}

type indicatorCache struct {
	pts    []CustomSeriesPoint
	closes []float64
	highs  []float64
	lows   []float64
	vols   []float64
	sma    map[int][]float64
	rsi    map[int][]float64
	roc    map[int][]float64
	bias   map[int][]float64
	dd     map[int][]float64
	rollHi map[int][]float64
	rollLo map[int][]float64
	volRat map[int][]float64
	atrPct map[int][]float64
	kdj    map[int][3][]float64
	boll   map[int][3][]float64
	macdD  []float64
	macdS  []float64
}

func newIndicatorCache(pts []CustomSeriesPoint) *indicatorCache {
	n := len(pts)
	closes, highs, lows, vols := make([]float64, n), make([]float64, n), make([]float64, n), make([]float64, n)
	for i, p := range pts {
		closes[i] = p.Close
		h, l := p.High, p.Low
		if h <= 0 {
			h = p.Close
		}
		if l <= 0 {
			l = p.Close
		}
		highs[i], lows[i], vols[i] = h, l, p.Volume
	}
	return &indicatorCache{
		pts: pts, closes: closes, highs: highs, lows: lows, vols: vols,
		sma: map[int][]float64{}, rsi: map[int][]float64{}, roc: map[int][]float64{},
		bias: map[int][]float64{}, dd: map[int][]float64{},
		rollHi: map[int][]float64{}, rollLo: map[int][]float64{},
		volRat: map[int][]float64{}, atrPct: map[int][]float64{},
		kdj: map[int][3][]float64{}, boll: map[int][3][]float64{},
	}
}

func (c *indicatorCache) getSMA(n int) []float64 {
	if n < 2 {
		n = 2
	}
	if v, ok := c.sma[n]; ok {
		return v
	}
	v := indicator.SMA(c.closes, n)
	c.sma[n] = v
	return v
}

func (c *indicatorCache) getRSI(n int) []float64 {
	if n < 2 {
		n = 14
	}
	if v, ok := c.rsi[n]; ok {
		return v
	}
	v := indicator.RSI(c.closes, n)
	c.rsi[n] = v
	return v
}

func (c *indicatorCache) getROC(n int) []float64 {
	if n < 1 {
		n = 20
	}
	if v, ok := c.roc[n]; ok {
		return v
	}
	out := make([]float64, len(c.closes))
	for i := range out {
		if i < n || c.closes[i-n] <= 0 {
			out[i] = math.NaN()
		} else {
			out[i] = (c.closes[i]/c.closes[i-n] - 1) * 100
		}
	}
	c.roc[n] = out
	return out
}

func (c *indicatorCache) getBIAS(n int) []float64 {
	if n < 2 {
		n = 20
	}
	if v, ok := c.bias[n]; ok {
		return v
	}
	ma := c.getSMA(n)
	out := make([]float64, len(c.closes))
	for i := range out {
		if math.IsNaN(ma[i]) || ma[i] <= 0 {
			out[i] = math.NaN()
		} else {
			out[i] = (c.closes[i]/ma[i] - 1) * 100
		}
	}
	c.bias[n] = out
	return out
}

func (c *indicatorCache) getKDJ(n int) (kArr, dArr, jArr []float64) {
	if n < 3 {
		n = 9
	}
	if v, ok := c.kdj[n]; ok {
		return v[0], v[1], v[2]
	}
	m := len(c.closes)
	kArr, dArr, jArr = make([]float64, m), make([]float64, m), make([]float64, m)
	kVal, dVal := 50.0, 50.0
	for i := 0; i < m; i++ {
		if i < n-1 {
			kArr[i], dArr[i], jArr[i] = math.NaN(), math.NaN(), math.NaN()
			continue
		}
		hi, lo := c.highs[i], c.lows[i]
		for j := i - n + 1; j <= i; j++ {
			if c.highs[j] > hi {
				hi = c.highs[j]
			}
			if c.lows[j] < lo {
				lo = c.lows[j]
			}
		}
		rsv := 50.0
		if hi > lo {
			rsv = (c.closes[i] - lo) / (hi - lo) * 100
		}
		kVal = 2.0/3.0*kVal + 1.0/3.0*rsv
		dVal = 2.0/3.0*dVal + 1.0/3.0*kVal
		jVal := 3*kVal - 2*dVal
		kArr[i], dArr[i], jArr[i] = kVal, dVal, jVal
	}
	c.kdj[n] = [3][]float64{kArr, dArr, jArr}
	return kArr, dArr, jArr
}

func (c *indicatorCache) getDrawdown(n int) []float64 {
	if n < 2 {
		n = 60
	}
	if v, ok := c.dd[n]; ok {
		return v
	}
	out := make([]float64, len(c.closes))
	for i := range out {
		if i < n-1 {
			out[i] = math.NaN()
			continue
		}
		peak := 0.0
		for j := i - n + 1; j <= i; j++ {
			if c.highs[j] > peak {
				peak = c.highs[j]
			}
		}
		if peak > 0 {
			out[i] = (c.closes[i]/peak - 1) * 100 // 负数，例如 -15 表示距高点回撤 15%
		} else {
			out[i] = math.NaN()
		}
	}
	c.dd[n] = out
	return out
}

// getPrevHighLow 返回不含当日的前 N 日最高价与最低价（海龟唐奇安通道）。
func (c *indicatorCache) getPrevHighLow(n int) (hiArr, loArr []float64) {
	if n < 2 {
		n = 20
	}
	if h, ok := c.rollHi[n]; ok {
		return h, c.rollLo[n]
	}
	m := len(c.closes)
	hiArr, loArr = make([]float64, m), make([]float64, m)
	for i := 0; i < m; i++ {
		if i < n {
			hiArr[i], loArr[i] = math.NaN(), math.NaN()
			continue
		}
		hi, lo := c.highs[i-n], c.lows[i-n]
		for j := i - n + 1; j < i; j++ {
			if c.highs[j] > hi {
				hi = c.highs[j]
			}
			if c.lows[j] < lo {
				lo = c.lows[j]
			}
		}
		hiArr[i], loArr[i] = hi, lo
	}
	c.rollHi[n], c.rollLo[n] = hiArr, loArr
	return hiArr, loArr
}

func (c *indicatorCache) getVolRatio(n int) []float64 {
	if n < 2 {
		n = 20
	}
	if v, ok := c.volRat[n]; ok {
		return v
	}
	out := make([]float64, len(c.vols))
	for i := range out {
		if i < n || c.vols[i] <= 0 {
			out[i] = math.NaN()
			continue
		}
		sum, cnt := 0.0, 0
		for j := i - n; j < i; j++ {
			if c.vols[j] > 0 {
				sum += c.vols[j]
				cnt++
			}
		}
		if cnt > 0 && sum > 0 {
			out[i] = c.vols[i] / (sum / float64(cnt))
		} else {
			out[i] = math.NaN()
		}
	}
	c.volRat[n] = out
	return out
}

func (c *indicatorCache) getATRPct(n int) []float64 {
	if n < 2 {
		n = 14
	}
	if v, ok := c.atrPct[n]; ok {
		return v
	}
	atr := indicator.ATR(c.highs, c.lows, c.closes, n)
	out := make([]float64, len(c.closes))
	for i := range out {
		if math.IsNaN(atr[i]) || c.closes[i] <= 0 {
			out[i] = math.NaN()
		} else {
			out[i] = atr[i] / c.closes[i] * 100
		}
	}
	c.atrPct[n] = out
	return out
}

func (c *indicatorCache) getMACD() (dif, dea []float64) {
	if c.macdD != nil {
		return c.macdD, c.macdS
	}
	ema12 := indicator.EMA(c.closes, 12)
	ema26 := indicator.EMA(c.closes, 26)
	dif = make([]float64, len(c.closes))
	for i := range dif {
		dif[i] = ema12[i] - ema26[i]
	}
	dea = indicator.EMA(dif, 9)
	c.macdD, c.macdS = dif, dea
	return dif, dea
}

func (c *indicatorCache) getBoll(n int) (mid, upper, lower []float64) {
	if n < 5 {
		n = 20
	}
	if v, ok := c.boll[n]; ok {
		return v[0], v[1], v[2]
	}
	mid = c.getSMA(n)
	upper = make([]float64, len(c.closes))
	lower = make([]float64, len(c.closes))
	for i := range c.closes {
		if i < n-1 || math.IsNaN(mid[i]) {
			upper[i], lower[i] = math.NaN(), math.NaN()
			continue
		}
		m := mid[i]
		var ss float64
		for j := i - n + 1; j <= i; j++ {
			d := c.closes[j] - m
			ss += d * d
		}
		sd := math.Sqrt(ss / float64(n))
		upper[i] = m + 2*sd
		lower[i] = m - 2*sd
	}
	c.boll[n] = [3][]float64{mid, upper, lower}
	return mid, upper, lower
}

func cmpOp(op string, curA, curB, prevA, prevB float64) bool {
	if math.IsNaN(curA) || math.IsNaN(curB) {
		return false
	}
	switch op {
	case "cross_up":
		if math.IsNaN(prevA) || math.IsNaN(prevB) {
			return false
		}
		return prevA <= prevB && curA > curB
	case "cross_down":
		if math.IsNaN(prevA) || math.IsNaN(prevB) {
			return false
		}
		return prevA >= prevB && curA < curB
	case "gt":
		return curA > curB
	case "gte":
		return curA >= curB
	case "lt":
		return curA < curB
	case "lte":
		return curA <= curB
	default:
		return false
	}
}

func evalRule(c *indicatorCache, r CustomRule, i int) bool {
	if i <= 0 {
		return false
	}
	switch r.Type {
	case "ma_cross":
		p1, p2 := r.Param1, r.Param2
		if p1 <= 0 {
			p1 = 20
		}
		if p2 <= 0 {
			p2 = 60
		}
		a, b := c.getSMA(p1), c.getSMA(p2)
		return cmpOp(r.Op, a[i], b[i], a[i-1], b[i-1])
	case "price_ma":
		p1 := r.Param1
		if p1 <= 0 {
			p1 = 200
		}
		ma := c.getSMA(p1)
		return cmpOp(r.Op, c.closes[i], ma[i], c.closes[i-1], ma[i-1])
	case "rsi":
		p1 := r.Param1
		if p1 <= 0 {
			p1 = 14
		}
		rsi := c.getRSI(p1)
		return cmpOp(r.Op, rsi[i], r.Value, rsi[i-1], r.Value)
	case "macd":
		dif, dea := c.getMACD()
		return cmpOp(r.Op, dif[i], dea[i], dif[i-1], dea[i-1])
	case "boll":
		p1 := r.Param1
		if p1 <= 0 {
			p1 = 20
		}
		mid, up, lo := c.getBoll(p1)
		switch r.Op {
		case "lt", "lte":
			return cmpOp(r.Op, c.closes[i], lo[i], c.closes[i-1], lo[i-1])
		case "gt", "gte":
			return cmpOp(r.Op, c.closes[i], up[i], c.closes[i-1], up[i-1])
		case "cross_up", "cross_down":
			return cmpOp(r.Op, c.closes[i], mid[i], c.closes[i-1], mid[i-1])
		}
		return false
	case "roc":
		p1 := r.Param1
		if p1 <= 0 {
			p1 = 20
		}
		roc := c.getROC(p1)
		return cmpOp(r.Op, roc[i], r.Value, roc[i-1], r.Value)
	case "bias":
		p1 := r.Param1
		if p1 <= 0 {
			p1 = 20
		}
		b := c.getBIAS(p1)
		return cmpOp(r.Op, b[i], r.Value, b[i-1], r.Value)
	case "kdj":
		p1 := r.Param1
		if p1 <= 0 {
			p1 = 9
		}
		k, d, j := c.getKDJ(p1)
		if r.Op == "cross_up" || r.Op == "cross_down" {
			return cmpOp(r.Op, k[i], d[i], k[i-1], d[i-1])
		}
		return cmpOp(r.Op, j[i], r.Value, j[i-1], r.Value)
	case "drawdown":
		p1 := r.Param1
		if p1 <= 0 {
			p1 = 60
		}
		dd := c.getDrawdown(p1)
		// 用户输入正数或负数均兼容（例如填 15 或 -15 都表示距高点回撤 15%）
		th := r.Value
		if th > 0 {
			th = -th
		}
		return cmpOp(r.Op, dd[i], th, dd[i-1], th)
	case "breakout":
		p1 := r.Param1
		if p1 <= 0 {
			p1 = 20
		}
		hi, lo := c.getPrevHighLow(p1)
		if r.Op == "gt" || r.Op == "gte" || r.Op == "cross_up" {
			return cmpOp("gt", c.closes[i], hi[i], c.closes[i-1], hi[i-1])
		}
		return cmpOp("lt", c.closes[i], lo[i], c.closes[i-1], lo[i-1])
	case "vol_ratio":
		p1 := r.Param1
		if p1 <= 0 {
			p1 = 20
		}
		vr := c.getVolRatio(p1)
		return cmpOp(r.Op, vr[i], r.Value, vr[i-1], r.Value)
	case "atr_pct":
		p1 := r.Param1
		if p1 <= 0 {
			p1 = 14
		}
		ap := c.getATRPct(p1)
		return cmpOp(r.Op, ap[i], r.Value, ap[i-1], r.Value)
	case "thermo":
		return cmpOp(r.Op, c.pts[i].ThermoTS, r.Value, c.pts[i-1].ThermoTS, r.Value)
	case "valuation":
		return cmpOp(r.Op, c.pts[i].ThermoV, r.Value, c.pts[i-1].ThermoV, r.Value)
	case "pe":
		return cmpOp(r.Op, c.pts[i].PE, r.Value, c.pts[i-1].PE, r.Value)
	case "pb":
		return cmpOp(r.Op, c.pts[i].PB, r.Value, c.pts[i-1].PB, r.Value)
	case "roe", "div_yield", "profit_yoy", "debt_ratio":
		return cmpOp(r.Op, fundamentalValue(c.pts[i], r.Type), r.Value, fundamentalValue(c.pts[i-1], r.Type), r.Value)
	default:
		return false
	}
}

func fundamentalValue(p CustomSeriesPoint, kind string) float64 {
	var value *float64
	switch kind {
	case "roe":
		value = p.ROE
	case "div_yield":
		value = p.DivYieldTTM
	case "profit_yoy":
		value = p.ProfitYoY
	case "debt_ratio":
		value = p.DebtRatio
	}
	if value == nil {
		return math.NaN()
	}
	return *value
}

// drawdown 在引擎里比较带符号的跌幅，展示正数回撤幅度时方向相反。
func ruleOpText(r CustomRule) string {
	if r.Type == "drawdown" {
		return map[string]string{"cross_up": "下穿", "cross_down": "上穿", "gt": "<", "gte": "≤", "lt": ">", "lte": "≥"}[r.Op]
	}
	return map[string]string{
		"cross_up": "上穿", "cross_down": "下穿", "gt": ">", "gte": "≥", "lt": "<", "lte": "≤",
	}[r.Op]
}

func describeRule(r CustomRule) string {
	opText := ruleOpText(r)
	switch r.Type {
	case "ma_cross":
		return fmt.Sprintf("MA%d %s MA%d", r.Param1, opText, r.Param2)
	case "price_ma":
		return fmt.Sprintf("收盘价 %s MA%d", opText, r.Param1)
	case "rsi":
		return fmt.Sprintf("RSI(%d) %s %.0f", r.Param1, opText, r.Value)
	case "macd":
		if r.Op == "cross_up" {
			return "MACD 金叉"
		}
		if r.Op == "cross_down" {
			return "MACD 死叉"
		}
		return "MACD DIF " + opText + " DEA"
	case "boll":
		if r.Op == "lt" || r.Op == "lte" {
			return fmt.Sprintf("跌破 BOLL(%d) 下轨", r.Param1)
		}
		if r.Op == "gt" || r.Op == "gte" {
			return fmt.Sprintf("突破 BOLL(%d) 上轨", r.Param1)
		}
		return fmt.Sprintf("收盘价 %s BOLL(%d) 中轨", opText, r.Param1)
	case "roc":
		return fmt.Sprintf("%d日涨跌幅 %s %.1f%%", r.Param1, opText, r.Value)
	case "bias":
		return fmt.Sprintf("BIAS(%d) %s %.1f%%", r.Param1, opText, r.Value)
	case "kdj":
		if r.Op == "cross_up" {
			return fmt.Sprintf("KDJ(%d) 金叉", r.Param1)
		}
		if r.Op == "cross_down" {
			return fmt.Sprintf("KDJ(%d) 死叉", r.Param1)
		}
		return fmt.Sprintf("KDJ(%d) J %s %.0f", r.Param1, opText, r.Value)
	case "drawdown":
		return fmt.Sprintf("距%d日高点回撤 %s %s%%", RuleWithEngineDefaults(r).Param1, opText, strconv.FormatFloat(math.Abs(r.Value), 'f', -1, 64))
	case "breakout":
		if r.Op == "gt" || r.Op == "gte" || r.Op == "cross_up" {
			return fmt.Sprintf("突破%d日新高", r.Param1)
		}
		return fmt.Sprintf("跌破%d日新低", r.Param1)
	case "vol_ratio":
		return fmt.Sprintf("%d日量比 %s %.1f", r.Param1, opText, r.Value)
	case "atr_pct":
		return fmt.Sprintf("ATR(%d)波动率 %s %.1f%%", r.Param1, opText, r.Value)
	case "thermo":
		return fmt.Sprintf("大盘温度 %s %.0f°", opText, r.Value)
	case "valuation":
		return fmt.Sprintf("大盘估值分位 %s %.0f°", opText, r.Value)
	case "pe":
		return fmt.Sprintf("PE(TTM) %s %.1f", opText, r.Value)
	case "pb":
		return fmt.Sprintf("PB %s %.2f", opText, r.Value)
	case "roe", "div_yield", "profit_yoy", "debt_ratio":
		name := map[string]string{"roe": "净资产收益率", "div_yield": "滚动股息率", "profit_yoy": "净利润同比", "debt_ratio": "资产负债率"}[r.Type]
		return fmt.Sprintf("%s %s %.1f%%", name, opText, r.Value)
	default:
		return r.Type
	}
}

func evalGroup(c *indicatorCache, rules []CustomRule, logic string, i int) (bool, string) {
	if len(rules) == 0 {
		return false, ""
	}
	var matched []string
	if logic == "or" {
		for _, r := range rules {
			if evalRule(c, r, i) {
				matched = append(matched, describeRule(r))
			}
		}
		return len(matched) > 0, strings.Join(matched, " / ")
	}
	for _, r := range rules {
		if !evalRule(c, r, i) {
			return false, ""
		}
		matched = append(matched, describeRule(r))
	}
	return true, strings.Join(matched, " 且 ")
}

// RunCustom 按收盘信号回测，ExecLag 选择信号日或下一交易日收盘成交。
func RunCustom(pts []CustomSeriesPoint, spec CustomSpec) CustomResult {
	res := CustomResult{Spec: spec}
	if len(pts) == 0 {
		return res
	}
	lo := sort.Search(len(pts), func(i int) bool { return pts[i].Date >= spec.From })
	hi := len(pts)
	if spec.To != "" {
		hi = sort.Search(len(pts), func(i int) bool { return pts[i].Date > spec.To })
	}
	if lo >= hi {
		return res
	}
	cache := newIndicatorCache(pts)
	n := hi - lo
	res.From, res.To, res.Days = pts[lo].Date, pts[hi-1].Date, n
	res.Dates = make([]string, n)
	res.Close = make([]float64, n)
	res.Equity = make([]float64, n)
	res.BenchEquity = make([]float64, n)
	res.Position = make([]float64, n)
	risk := perf.Config{BondYields: spec.BondYields, Turnover: make([]float64, n), Periods: spec.Periods()}

	buyStep := spec.BuyStepPct
	if buyStep <= 0 || buyStep > spec.PositionPct {
		buyStep = spec.PositionPct
	}
	sellStep := spec.SellStepPct
	if sellStep <= 0 {
		sellStep = 1.0
	}

	costRate := max(0, spec.CostBps) / 1e4
	capital := spec.startingCapital()
	ledger := positionLedger{cash: capital}
	lag := min(1, max(0, spec.ExecLag))
	bench := 1.0
	// pos 是最近一次成交对应的目标。未满一手的减仓只累计目标，不触发冷却或跟随。
	pos, sellTarget := 0.0, 0.0
	entryIdx, entryPeak := -1, 0.0
	lastBuyIdx, lastBuyPrice, lastSellIdx := -999999, 0.0, -999999
	tranches := 0
	entryWhy := ""
	// 逐轮按账本的实际现金变化统计，包含双边费用。剩余持仓成本仍只用于止盈止损和显示均价。
	var spent, received float64
	roundReturn := func() float64 {
		return round4((received+ledger.markedValue)/spent - 1)
	}
	var pending *customOrder

	// i 是下一次可执行的下标。最后一次仅评估收盘信号，不虚构下一根行情或成交。
	orderFor := func(i int, p CustomSeriesPoint) *customOrder {
		order := pending
		if signalIdx := i - lag; signalIdx >= lo {
			signal := pts[signalIdx]
			if ledger.units > 0 {
				entryPeak = max(entryPeak, signal.Close)
				gain := (signal.Close/ledger.avgCost() - 1) * 100
				drawdown := (1 - signal.Close/entryPeak) * 100
				reason, target := "", max(0, sellTarget-sellStep*spec.PositionPct)
				switch {
				case spec.StopLossPct > 0 && gain <= -spec.StopLossPct:
					reason, target = fmt.Sprintf("触发止损（%.1f%%）", gain), 0
				case spec.TakeProfitPct > 0 && gain >= spec.TakeProfitPct:
					reason, target = fmt.Sprintf("触发止盈（+%.1f%%）", gain), 0
				case spec.TrailingPct > 0 && drawdown >= spec.TrailingPct:
					reason, target = fmt.Sprintf("移动止盈回撤（-%.1f%%）", drawdown), 0
				case i-lastSellIdx >= spec.CooldownDays:
					_, reason = evalGroup(cache, spec.SellRules, spec.SellLogic, signalIdx)
				}
				if reason != "" {
					if sellStep >= .999 || target <= .02 {
						target = 0
					}
					if pending != nil && pending.side == "buy" {
						res.Marks = append(res.Marks, CustomSignalMark{Date: p.Date, Side: "cancel", Price: round4(p.Close), Reason: pending.reason + "（作废：止损/卖出优先）"})
					}
					pending = nil
					order = &customOrder{side: "sell", target: target, reason: reason, placedIdx: signalIdx}
				}
			}
			if pending != nil && pending.side == "buy" {
				if order != nil && order.side == "sell" {
					res.Marks = append(res.Marks, CustomSignalMark{Date: p.Date, Side: "cancel", Price: round4(p.Close), Reason: pending.reason + "（作废：止损/卖出优先）"})
					pending = nil
				} else if i-pending.placedIdx >= 5 {
					res.Marks = append(res.Marks, CustomSignalMark{Date: p.Date, Side: "cancel", Price: round4(p.Close), Reason: pending.reason + "（作废：顺延超过 5 根）"})
					pending = nil
					order = nil
				} else if hit, _ := evalGroup(cache, spec.BuyRules, spec.BuyLogic, signalIdx); !hit {
					res.Marks = append(res.Marks, CustomSignalMark{Date: p.Date, Side: "cancel", Price: round4(p.Close), Reason: pending.reason + "（作废：买入条件已失效）"})
					pending = nil
					order = nil
				}
			}
			if order == nil && pending == nil && pos < spec.PositionPct-1e-4 {
				canAdd := i-lastSellIdx >= spec.CooldownDays
				if pos > 1e-6 {
					canAdd = i-lastBuyIdx >= spec.CooldownDays && (spec.AddDropPct <= 0 || lastBuyPrice <= 0 || (1-signal.Close/lastBuyPrice)*100 >= spec.AddDropPct)
				}
				if canAdd {
					if hit, why := evalGroup(cache, spec.BuyRules, spec.BuyLogic, signalIdx); hit {
						order = &customOrder{side: "buy", target: min(pos+buyStep, spec.PositionPct), reason: why, placedIdx: signalIdx}
					}
				}
			}
		}
		// 不足整手只累计减仓目标。历史成交与末日意图都不能向跟随账户发布这种待卖单。
		if order != nil && order.side == "sell" && ledger.belowSellLot(p.Close, order.target, costRate, spec.executionLot(p)) {
			sellTarget, pending = order.target, nil
			return nil
		}
		return order
	}

	for k := 0; k < n; k++ {
		i := lo + k
		p := pts[i]
		if p.OHLCFallback {
			res.OHLCFallbackDays++
		}
		ledger.mark(p.Close)
		preTrade, oldUnits := ledger.equity(p.Close), ledger.units
		res.Dates[k] = p.Date
		res.Close[k] = round4(p.Close)
		if k > 0 && pts[i-1].Close > 0 {
			dayRet := p.Close/pts[i-1].Close - 1
			bench *= 1 + dayRet
		}
		if spec.Benchmark != "" && pts[lo].BenchmarkClose > 0 {
			bench = p.BenchmarkClose / pts[lo].BenchmarkClose
		}

		order := orderFor(i, p)
		if order != nil {
			pending = nil
			if spec.stockOrderBlocked(pts, i, order.side) {
				if order.side == "buy" && !strings.Contains(order.reason, "顺延") {
					order.reason += "（顺延）"
				}
				pending = order
			} else {
				weight := ledger.position(p.Close)
				lot := spec.executionLot(p)
				cashBefore := ledger.cash
				switch {
				case order.side == "sell" && order.target < weight:
					cost := ledger.avgCost()
					if ledger.rebalanceLots(p.Close, order.target, costRate, lot) < 0 {
						received += ledger.cash - cashBefore
						pos, sellTarget, lastSellIdx = order.target, order.target, i
						label := order.reason
						if pos > 1e-6 {
							label = fmt.Sprintf("减仓至 %.0f%%（%s）", pos*100, order.reason)
						}
						res.Marks = append(res.Marks, CustomSignalMark{Date: p.Date, SignalDate: pts[order.placedIdx].Date, Side: "sell", Price: round4(p.Close), Reason: label})
						if ledger.units == 0 {
							res.Trades = append(res.Trades, CustomTrade{BuyDate: pts[entryIdx].Date, BuyPrice: round4(cost), SellDate: p.Date, SellPrice: round4(p.Close),
								HoldDays: i - entryIdx, Ret: roundReturn(), CrossSplit: pts[entryIdx].Date < spec.Split && p.Date >= spec.Split, BuyWhy: entryWhy, SellWhy: order.reason, Tranches: tranches})
							entryIdx, entryPeak, entryWhy, tranches = -1, 0, "", 0
							spent, received, lastBuyPrice = 0, 0, 0
						}
					}
				case order.side == "buy" && order.target > weight:
					if ledger.rebalanceLots(p.Close, order.target, costRate, lot) > 0 {
						spent += cashBefore - ledger.cash
						pos, sellTarget = order.target, order.target
						if entryIdx < 0 {
							entryIdx, entryPeak, entryWhy, tranches = i, p.Close, order.reason, 1
						} else {
							entryPeak = max(entryPeak, p.Close)
							tranches++
						}
						lastBuyIdx, lastBuyPrice = i, p.Close
						label := order.reason
						if tranches > 1 || pos < spec.PositionPct-1e-4 {
							label = fmt.Sprintf("第%d批建仓至 %.0f%%（%s）", tranches, pos*100, order.reason)
						}
						res.Marks = append(res.Marks, CustomSignalMark{Date: p.Date, SignalDate: pts[order.placedIdx].Date, Side: "buy", Price: round4(p.Close), Reason: label})
					}
				}
			}
		}
		risk.Turnover[k] = perf.TradeFraction((ledger.units-oldUnits)*p.Close, preTrade)
		res.Equity[k] = round4(ledger.equity(p.Close) / capital)
		res.BenchEquity[k] = round4(bench)
		res.Position[k] = round4(ledger.position(p.Close))
	}

	if ledger.units > 0 && entryIdx >= 0 {
		last := pts[hi-1]
		avgCost := ledger.avgCost()
		res.Trades = append(res.Trades, CustomTrade{
			BuyDate:   pts[entryIdx].Date,
			BuyPrice:  round4(avgCost),
			SellDate:  last.Date,
			SellPrice: round4(last.Close),
			HoldDays:  hi - 1 - entryIdx,
			Ret:       roundReturn(),
			BuyWhy:    entryWhy,
			SellWhy:   fmt.Sprintf("期末持仓 %.0f%%", ledger.position(last.Close)*100),
			Tranches:  tranches,
			Open:      true,
		})
	}
	res.TargetWeight = pos
	if lag == 1 {
		// 尚未到执行日，买单作废等标记也不能写入历史成交序列。
		marks := res.Marks
		pending = orderFor(hi, pts[hi-1])
		res.Marks = marks
		if pending != nil && pending.placedIdx == hi-1 {
			res.closeSignal = CustomSignalMark{Date: res.To, Side: pending.side, Price: res.Close[n-1], Reason: pending.reason}
		}
	}
	if pending != nil {
		res.HasPending = true
		res.PendingTargetWeight = pending.target
	}

	res.Summary = calcCustomMetrics("all", res.Dates, res.Equity, res.BenchEquity, res.Position, res.Trades, 0, n, risk)
	res.Yearly = yearlyStats(res.Dates, res.Equity, res.BenchEquity)
	if spec.Split != "" {
		sp := sort.Search(n, func(k int) bool { return res.Dates[k] >= spec.Split })
		if sp > 1 && sp < n-1 {
			inM := calcCustomMetrics("in", res.Dates, res.Equity, res.BenchEquity, res.Position, res.Trades, 0, sp, risk)
			outM := calcCustomMetrics("out", res.Dates, res.Equity, res.BenchEquity, res.Position, res.Trades, sp, n, risk)
			res.InSample = &inM
			res.OutSample = &outM
		}
	}
	return res
}

func calcCustomMetrics(period string, dates []string, eq, bench, pos []float64, trades []CustomTrade, lo, hi int, cfg perf.Config) CustomMetrics {
	m := CustomMetrics{Period: period}
	if lo >= hi || hi-lo < 2 {
		return m
	}
	m.From, m.To, m.Days = dates[lo], dates[hi-1], hi-lo
	cfg.Dates = dates[lo:hi]
	if len(cfg.Turnover) == len(eq) {
		cfg.Turnover = cfg.Turnover[lo:hi]
	}
	stats := perf.Analyze(eq[lo:hi], bench[lo:hi], cfg)
	baseline := perf.Analyze(bench[lo:hi], nil, perf.Config{Periods: cfg.Periods})
	m.TotalRet = round4(eq[hi-1]/eq[lo] - 1)
	m.BenchRet = round4(bench[hi-1]/bench[lo] - 1)
	if CanAnnualize(m.Days) {
		m.CAGR, m.BenchCAGR = round4(stats.CAGR), round4(baseline.CAGR)
	}
	m.MaxDD, m.BenchMaxDD = round4(stats.MaxDD), round4(baseline.MaxDD)
	if stats.Sharpe != nil {
		m.Sharpe = round4(*stats.Sharpe)
	}
	m.Ratios = stats.Ratios
	var expSum float64
	for _, weight := range pos[lo:hi] {
		expSum += weight
	}
	m.Exposure = round4(expSum / float64(hi-lo))

	var wins int
	var gainSum, lossSum float64
	for _, tr := range trades {
		if !tr.closedBetween(m.From, m.To) {
			continue
		}
		m.Trades++
		if tr.Ret > 0 {
			wins++
			gainSum += tr.Ret
		} else if tr.Ret < 0 {
			lossSum += -tr.Ret
		}
	}
	if m.Trades > 0 {
		m.WinRate = round4(float64(wins) / float64(m.Trades))
	}
	if lossSum > 1e-9 {
		m.ProfitFactor = round4(gainSum / lossSum)
	} else if gainSum > 0 {
		m.ProfitFactor = 99
	}
	return m
}

func round4(x float64) float64 {
	if math.IsNaN(x) || math.IsInf(x, 0) {
		return 0
	}
	return math.Round(x*1e4) / 1e4
}
