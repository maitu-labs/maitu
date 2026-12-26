package backtest

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/perf"
	"market-thermometer/internal/screen"
	"market-thermometer/internal/sim"
)

// 多股多因子截面组合回测（P9-C4）。
//
// 点时纪律：决策日 T 只用 T 收盘及以前的数据（行情 d ≤ T、财报 published_at < T、分红除权日 ≤ T）打分选股，
// 在下一交易日 T+1 收盘按复权价调仓成交；调仓日停牌的标的买不进 / 卖不出（分别计数，卖不出的继续持有到下次调仓）；
// 成交日收盘涨停的买不进、跌停的卖不出（与自定义回测 custom_execution.go 同口径，按不复权收盘与前收判断，单独计数）；
// 中途退市的持仓在最后交易日之后按最后可用价格清算为现金。
// 因子与打分口径与选股器综合打分一致（store.FactorDefinitions：中位秩百分位，缺失或样本不足记 50 分），另加纯 PB 因子。
// 股票池包含后来退市的股票（由数据源提供）；ST 名称与行业成分只有当前值，结果 warnings 中披露后视风险。
// 可选的选股器筛选条件（spec.screen）在每个决策日 T 的点时截面上应用（与选股页「历史截面 = T」同口径、同一份过滤实现），
// 只用 T 及以前的数据；行业 / 板块成分、自选清单与名称只有当前值，使用时在 warnings 中披露。

// MultiFactorSpec 是多因子截面回测方案。
type MultiFactorSpec struct {
	From           string             `json:"from"`
	To             string             `json:"to"`
	PresetID       string             `json:"presetId,omitempty"` // 内置选股按页面顺序取前 N，不走因子打分
	Weights        map[string]float64 `json:"weights"`            // 因子权重 0–100：value/pb/quality/dividend/growth/lowVol/momentum
	Rebalance      string             `json:"rebalance"`          // monthly | biweekly | weekly
	TopN           int                `json:"topN"`               // 持股数量 3–50，默认 10
	Weighting      string             `json:"weighting"`          // equal | inv_vol
	ExcludeST      bool               `json:"excludeST"`          // 剔除 ST / *ST / 退市整理（按当前简称）
	MinAvgAmount   float64            `json:"minAvgAmount"`       // 近 20 日日均成交额下限（万元），0 不限
	MaxPerIndustry int                `json:"maxPerIndustry"`     // 单一主行业最多持股数，0 不限
	CostBps        float64            `json:"costBps"`            // 单边佣金 + 滑点（基点），买卖都收
	StampDutyBps   float64            `json:"stampDutyBps"`       // 卖出印花税（基点）
	Screen         *screen.Filter     `json:"screen,omitempty"`   // 选股器筛选条件，每个决策日按当日截面过滤股票池；nil 不过滤
}

// MultiFactorKeys 是支持的因子。
var MultiFactorKeys = []string{"value", "pb", "quality", "dividend", "growth", "lowVol", "momentum"}

// 调仓决策次数上限：真实数据约 0.4 秒 / 期，260 期约 100 秒，留足 170 秒请求超时的余量（周频约 5 年、月频约 21 年）。
const maxMultiFactorDecisions = 260

// MaxMultiFactorScreenDecisions 是带选股筛选条件时的调仓决策次数上限：每期还要构建一次全市场选股截面
// （与选股页历史截面同一查询，含 5 年估值分位），单期耗时明显更长（月频约 4 年）。
const MaxMultiFactorScreenDecisions = 48

// Validate 校验并补齐默认值，权重归一化为合计 1。
func (s *MultiFactorSpec) Validate() error {
	for _, d := range []string{s.From, s.To} {
		if d != "" {
			if _, err := time.Parse(time.DateOnly, d); err != nil {
				return errors.New("日期格式应为 YYYY-MM-DD")
			}
		}
	}
	if s.From == "" {
		return errors.New("请指定回测起始日")
	}
	if s.To != "" && s.To < s.From {
		return errors.New("起始日不得晚于结束日")
	}
	for k, v := range s.Weights {
		if !slices.Contains(MultiFactorKeys, k) || math.IsNaN(v) || v < 0 || v > 100 {
			return fmt.Errorf("因子 %q 的权重无效，须为已支持因子的 0–100 权重", k)
		}
	}
	// 按固定顺序相加：直接遍历 map 的话顺序每次不同，合计的末位跟着变，归一化后的权重（也是结果复用的键）就不稳定
	total := 0.0
	for _, k := range MultiFactorKeys {
		total += s.Weights[k]
	}
	if s.PresetID != "" {
		if s.Screen == nil || len(s.Weights) != 0 || s.ExcludeST || s.MinAvgAmount != 0 || s.MaxPerIndustry != 0 || s.Weighting != "equal" {
			return errors.New("内置选股方案只支持原条件、原排序和等权持有")
		}
		if p, ok := screen.StockPresetFor(*s.Screen); !ok || p.ID != s.PresetID {
			return errors.New("内置选股方案与筛选条件不一致")
		}
	} else if total <= 0 {
		return errors.New("至少一个因子权重须大于 0")
	}
	// 合计已经是 1 的不再除：保存过的方案每次运行都会再校验一遍，重复归一化会让末位来回变
	if math.Abs(total-1) <= 1e-12 {
		total = 1
	}
	norm := map[string]float64{}
	for k, v := range s.Weights {
		if v > 0 {
			norm[k] = v / total
		}
	}
	s.Weights = norm
	switch s.Rebalance {
	case "":
		s.Rebalance = "monthly"
	case "monthly", "biweekly", "weekly":
	default:
		return errors.New("调仓频率须为 monthly / biweekly / weekly")
	}
	if s.TopN == 0 {
		s.TopN = 10
	}
	if s.TopN < 3 || s.TopN > 50 {
		return errors.New("持股数量须在 3–50 之间")
	}
	switch s.Weighting {
	case "":
		s.Weighting = "equal"
	case "equal", "inv_vol":
	default:
		return errors.New("加权方式须为 equal 或 inv_vol")
	}
	switch {
	case math.IsNaN(s.MinAvgAmount) || s.MinAvgAmount < 0:
		return errors.New("日均成交额下限须非负")
	case s.MaxPerIndustry < 0 || s.MaxPerIndustry > 50:
		return errors.New("单行业持股上限须在 0–50 之间")
	case math.IsNaN(s.CostBps) || s.CostBps < 0 || s.CostBps > 200, math.IsNaN(s.StampDutyBps) || s.StampDutyBps < 0 || s.StampDutyBps > 100:
		return errors.New("交易成本须在 0–200 基点、印花税须在 0–100 基点之间")
	}
	return s.validateScreen()
}

// validateScreen 校验选股筛选条件；没有任何条件时置为 nil，结果与不带条件完全一致。
func (s *MultiFactorSpec) validateScreen() error {
	if !s.Screen.Active() {
		s.Screen = nil
		return nil
	}
	f := *s.Screen
	if err := f.Validate(); err != nil {
		return err
	}
	switch f.Kind {
	case "", "stock", "all":
		f.Kind = "stock" // 多因子回测只覆盖 A 股
	default:
		return errors.New("多因子回测只覆盖 A 股，筛选条件 kind 不能为 fund")
	}
	if f.AmtMin != nil {
		return errors.New("成交额条件请用 minAvgAmount（近 20 日日均成交额，万元），screen 中不支持 amtMin")
	}
	s.Screen = &f
	return nil
}

// maxDecisions 返回本方案允许的调仓决策次数上限。
func (s *MultiFactorSpec) maxDecisions() int {
	if s.Screen != nil {
		return MaxMultiFactorScreenDecisions
	}
	return maxMultiFactorDecisions
}

// MFStock 是决策日一只股票的点时截面数据（指针为 nil 表示缺失）。
type MFStock struct {
	Code      string
	Name      string // 当前简称（用于 ST 识别，非点时）
	Industry  string // 当前通达信主行业（非点时），空为未分类
	Traded    bool   // 决策日有日线（停牌为 false）
	Close     float64
	AvgAmount float64 // 近 20 日日均成交额（元）
	PE, PB    *float64
	ROE       *float64
	DebtRatio *float64
	DivYield  *float64
	ProfitYoY *float64
	Ret20     *float64
	Ret60     *float64
	Vol20     *float64
}

// MFBar 是一根不复权日线与除权乘数（mult 描述前一交易日到当日的除权）。
type MFBar struct {
	Date  string
	Close float64
	Mult  float64
}

// MultiFactorData 是引擎读取的点时数据（实现见 store.MultiFactorSource；测试使用内存夹具）。
type MultiFactorData interface {
	// CrossSection 返回决策日 date 的全市场股票截面（含后来退市的股票）。
	CrossSection(ctx context.Context, date string) ([]MFStock, error)
	// Bars 返回指定股票在 [from, to] 的日线（升序）。
	Bars(ctx context.Context, codes []string, from, to string) (map[string][]MFBar, error)
	// Delistings 返回已退市股票的最后交易日。
	Delistings(ctx context.Context) (map[string]string, error)
}

// MultiFactorPlanner 由能把多期共用的数据一次备好的数据源实现（store.MultiFactorSource）：回测开始前报上全部决策日。
// 只是提速，名单外的日子仍可以取，结果与不报名单相同。
type MultiFactorPlanner interface {
	Plan(dates []string)
}

// MultiFactorScreener 由支持选股筛选条件的数据源实现（store.MultiFactorSource）。
type MultiFactorScreener interface {
	// ScreenCodes 在决策日 date 的点时截面（只用 date 及以前的数据）上应用筛选条件，返回通过的股票代码。
	ScreenCodes(ctx context.Context, date string, f screen.Filter) (map[string]bool, error)
}

// MultiFactorCross 读取决策日 date 的截面，并按 spec.screen（如有）过滤；回测与模拟盘调仓提案共用。
// 方案带筛选条件而数据源不支持时报错，不会静默忽略条件。
func MultiFactorCross(ctx context.Context, data MultiFactorData, spec MultiFactorSpec, date string) ([]MFStock, error) {
	if spec.PresetID != "" {
		src, ok := data.(interface {
			PresetStocks(context.Context, string, screen.Filter) ([]MFStock, error)
		})
		if !ok || spec.Screen == nil {
			return nil, errors.New("当前数据源不支持内置选股方案排序")
		}
		return src.PresetStocks(ctx, date, *spec.Screen)
	}
	cross, err := data.CrossSection(ctx, date)
	if err != nil || spec.Screen == nil {
		return cross, err
	}
	screener, ok := data.(MultiFactorScreener)
	if !ok {
		return nil, errors.New("当前数据源不支持选股筛选条件")
	}
	if date == "" {
		return nil, errors.New("选股筛选缺少决策日")
	}
	allowed, err := screener.ScreenCodes(ctx, date, *spec.Screen)
	if err != nil {
		return nil, fmt.Errorf("按选股条件筛选 %s 截面：%w", date, err)
	}
	out := make([]MFStock, 0, len(allowed))
	for _, s := range cross {
		if allowed[s.Code] {
			out = append(out, s)
		}
	}
	return out, nil
}

// MFPick 是一期入选的股票。
type MFPick struct {
	Code     string             `json:"code"`
	Name     string             `json:"name"`
	Industry string             `json:"industry"`
	Score    float64            `json:"score"`
	Weight   float64            `json:"weight"`
	Factors  map[string]float64 `json:"factors"`
}

// MFRebalance 是一次调仓的明细。
type MFRebalance struct {
	Decision     string   `json:"decision"`          // 决策日 T（用 T 收盘及以前数据）
	Exec         string   `json:"exec"`              // 成交日 T+1（收盘价）
	Universe     int      `json:"universe"`          // 通过过滤的候选数
	Neutral      []string `json:"neutral,omitempty"` // 本期没有可排序数据、全部记 50 分的因子
	Picks        []MFPick `json:"picks"`
	Turnover     float64  `json:"turnover"` // 单边换手（成交额 / 2 / 调仓前净值）
	Cost         float64  `json:"cost"`     // 本次交易成本（占初始净值）
	BlockedBuys  []string `json:"blockedBuys"`
	BlockedSells []string `json:"blockedSells"`
	LimitBuys    []string `json:"limitBuys"`  // 成交日涨停买不进
	LimitSells   []string `json:"limitSells"` // 成交日跌停卖不出（顺延持有）
}

// MFLiquidation 是中途退市按最后价格清算的记录。
type MFLiquidation struct {
	Code     string  `json:"code"`
	LastDate string  `json:"lastDate"`
	Date     string  `json:"date"`
	Value    float64 `json:"value"`
}

// MultiFactorMetrics 是整体绩效。
type MultiFactorMetrics struct {
	TotalRet       float64  `json:"totalRet"`
	CAGR           float64  `json:"cagr"`
	Vol            float64  `json:"vol"`
	MaxDD          float64  `json:"maxDD"`
	Sharpe         *float64 `json:"sharpe"`
	InfoRatio      *float64 `json:"infoRatio"`
	AnnualTurnover float64  `json:"annualTurnover"` // 年化单边换手率
	TotalCost      float64  `json:"totalCost"`      // 累计交易成本（占初始净值）
	BenchRet       float64  `json:"benchRet"`
	BenchCAGR      float64  `json:"benchCAGR"`
	ExcessCAGR     float64  `json:"excessCAGR"`
	BlockedBuys    int      `json:"blockedBuys"`  // 调仓日停牌买不进的次数
	BlockedSells   int      `json:"blockedSells"` // 调仓日停牌卖不出（顺延持有）的次数
	LimitBuys      int      `json:"limitBuys"`    // 成交日涨停买不进的次数
	LimitSells     int      `json:"limitSells"`   // 成交日跌停卖不出（顺延持有）的次数
	Liquidations   int      `json:"liquidations"` // 退市清算次数
}

// MultiFactorResult 是回测结果。
type MultiFactorResult struct {
	Spec         MultiFactorSpec    `json:"spec"`
	Dates        []string           `json:"dates"`
	Equity       []float64          `json:"equity"`
	Bench        []float64          `json:"bench"` // 沪深 300 全收益，起点归一为 1
	Drawdown     []float64          `json:"drawdown"`
	Summary      MultiFactorMetrics `json:"summary"`
	Yearly       []YearlyStat       `json:"yearly"`
	Rebalances   []MFRebalance      `json:"rebalances"`
	Liquidations []MFLiquidation    `json:"liquidations"`
	Warnings     []string           `json:"warnings"`
}

type mfFactorInput struct {
	read         func(MFStock) *float64
	inverse      bool
	positiveOnly bool
	nonnegative  bool
}

// mfFactors 与 store.FactorDefinitions（选股器综合打分）同口径，另加纯 PB 因子。
var mfFactors = []struct {
	key    string
	inputs []mfFactorInput
}{
	{"value", []mfFactorInput{{read: func(s MFStock) *float64 { return s.PE }, inverse: true, positiveOnly: true}, {read: func(s MFStock) *float64 { return s.PB }, inverse: true, positiveOnly: true}}},
	{"pb", []mfFactorInput{{read: func(s MFStock) *float64 { return s.PB }, inverse: true, positiveOnly: true}}},
	{"quality", []mfFactorInput{{read: func(s MFStock) *float64 { return s.ROE }}, {read: func(s MFStock) *float64 { return s.DebtRatio }, inverse: true, nonnegative: true}}},
	{"dividend", []mfFactorInput{{read: func(s MFStock) *float64 { return s.DivYield }, nonnegative: true}}},
	{"growth", []mfFactorInput{{read: func(s MFStock) *float64 { return s.ProfitYoY }}}},
	{"momentum", []mfFactorInput{{read: func(s MFStock) *float64 { return s.Ret20 }}, {read: func(s MFStock) *float64 { return s.Ret60 }}}},
	{"lowVol", []mfFactorInput{{read: func(s MFStock) *float64 { return s.Vol20 }, inverse: true, nonnegative: true}}},
}

func (in mfFactorInput) value(s MFStock) (float64, bool) {
	p := in.read(s)
	if p == nil || math.IsNaN(*p) || math.IsInf(*p, 0) || (in.positiveOnly && *p <= 0) || (in.nonnegative && *p < 0) {
		return 0, false
	}
	return *p, true
}

// ScoreMultiFactor 对候选股票按权重计算综合得分（0–100），返回每只的因子分与没有可排序数据（全部记 50 分）的因子。
func ScoreMultiFactor(stocks []MFStock, weights map[string]float64) ([]float64, []map[string]float64, []string) {
	var neutral []string
	scores := make([]float64, len(stocks))
	factors := make([]map[string]float64, len(stocks))
	for i := range factors {
		factors[i] = map[string]float64{}
	}
	for _, f := range mfFactors {
		w := weights[f.key]
		if w <= 0 {
			continue
		}
		sums := make([]float64, len(stocks))
		ranked := false
		for _, input := range f.inputs {
			values := make([]float64, 0, len(stocks))
			for _, s := range stocks {
				if v, ok := input.value(s); ok {
					values = append(values, v)
				}
			}
			sort.Float64s(values)
			ranked = ranked || len(values) > 1
			for i, s := range stocks {
				score := 50.0
				if v, ok := input.value(s); ok && len(values) > 1 {
					lower := sort.SearchFloat64s(values, v)
					upper := sort.Search(len(values), func(j int) bool { return values[j] > v })
					score = 100 * float64(lower+upper-1) / (2 * float64(len(values)-1))
					if input.inverse {
						score = 100 - score
					}
				}
				sums[i] += score
			}
		}
		if !ranked {
			neutral = append(neutral, f.key)
		}
		for i := range stocks {
			fs := sums[i] / float64(len(f.inputs))
			factors[i][f.key] = math.Round(fs*100) / 100
			scores[i] += w * fs
		}
	}
	return scores, factors, neutral
}

// SelectMultiFactor 按过滤条件、综合得分与行业上限选出持仓并计算目标权重；返回入选、候选数与无数据（中性）因子。
func SelectMultiFactor(stocks []MFStock, spec MultiFactorSpec) ([]MFPick, int, []string) {
	// PresetStocks 已按页面条件和原列排序。停牌等成交限制由次日撮合处理，不递补其他股票。
	if spec.PresetID != "" {
		n := min(len(stocks), spec.TopN)
		picks := make([]MFPick, n)
		for i, s := range stocks[:n] {
			picks[i] = MFPick{Code: s.Code, Name: s.Name, Industry: s.Industry, Weight: 1 / float64(n)}
		}
		return picks, len(stocks), nil
	}
	var pool []MFStock
	for _, s := range stocks {
		if !s.Traded || !(s.Close > 0) {
			continue // 决策日停牌或无价
		}
		if spec.ExcludeST && sim.IsSTName(s.Name) {
			continue
		}
		if spec.MinAvgAmount > 0 && s.AvgAmount < spec.MinAvgAmount*1e4 {
			continue
		}
		pool = append(pool, s)
	}
	scores, factors, neutral := ScoreMultiFactor(pool, spec.Weights)
	order := make([]int, len(pool))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool {
		if scores[order[a]] != scores[order[b]] {
			return scores[order[a]] > scores[order[b]]
		}
		return pool[order[a]].Code < pool[order[b]].Code
	})
	perIndustry := map[string]int{}
	picks := []MFPick{} // 空仓期也序列化为 []（前端按数组读取）
	var vols []float64
	for _, i := range order {
		if len(picks) >= spec.TopN {
			break
		}
		s := pool[i]
		if spec.MaxPerIndustry > 0 && s.Industry != "" {
			if perIndustry[s.Industry] >= spec.MaxPerIndustry {
				continue
			}
			perIndustry[s.Industry]++
		}
		picks = append(picks, MFPick{Code: s.Code, Name: s.Name, Industry: s.Industry, Score: math.Round(scores[i]*100) / 100, Factors: factors[i]})
		vol := math.NaN()
		if s.Vol20 != nil && *s.Vol20 > 0 {
			vol = *s.Vol20
		}
		vols = append(vols, vol)
	}
	if len(picks) == 0 {
		return picks, len(pool), neutral
	}
	weights := make([]float64, len(picks))
	if spec.Weighting == "inv_vol" {
		known := []float64{}
		for _, v := range vols {
			if !math.IsNaN(v) {
				known = append(known, v)
			}
		}
		fill := 1.0
		if len(known) > 0 {
			sort.Float64s(known)
			fill = known[len(known)/2]
		}
		total := 0.0
		for i, v := range vols {
			if math.IsNaN(v) {
				v = fill
			}
			weights[i] = 1 / v
			total += weights[i]
		}
		for i := range weights {
			weights[i] /= total
		}
	} else {
		for i := range weights {
			weights[i] = 1 / float64(len(picks))
		}
	}
	for i := range picks {
		picks[i].Weight = weights[i]
	}
	return picks, len(pool), neutral
}

// multiFactorDecisions 返回决策日下标：首日建仓，此后按频率取周期最后一个交易日；须留有下一交易日成交。
func multiFactorDecisions(cal []string, freq string) []int {
	key := func(d string) string {
		if freq == "monthly" {
			return d[:7]
		}
		t, _ := time.Parse(time.DateOnly, d)
		y, w := t.ISOWeek()
		return fmt.Sprintf("%d-%02d", y, w)
	}
	out := []int{0}
	weeks := 0
	for i := 1; i+1 < len(cal); i++ {
		if key(cal[i]) == key(cal[i+1]) {
			continue
		}
		if freq == "biweekly" {
			weeks++
			if weeks%2 == 1 {
				continue
			}
		}
		out = append(out, i)
	}
	if len(cal) < 2 {
		return nil
	}
	return out
}

func sessionDays(spec MultiFactorSpec, cal []string, bench map[string]float64) []string {
	var days []string
	for _, d := range cal {
		if d >= spec.From && (spec.To == "" || d <= spec.To) && bench[d] > 0 {
			days = append(days, d)
		}
	}
	return days
}

// DecisionDays 返回回测会选股的决策日，供调用方提前把逐期截面算好（决策日休市时回测会顺延一天，那一期仍在回测里算）。
func DecisionDays(spec MultiFactorSpec, cal []string, bench map[string]float64) []string {
	days := sessionDays(spec, cal, bench)
	var out []string
	for _, i := range multiFactorDecisions(days, spec.Rebalance) {
		out = append(out, days[i])
	}
	return out
}

type mfHolding struct {
	value     float64
	lastClose float64
	lastDate  string // 最后一根已计价日线的日期（长期停牌 / 数据截断提示用）
}

// heldCodes 返回持仓代码（升序）。市值求和与退市清算都按这个顺序做：直接遍历 map 的话顺序每次不同，
// 浮点加法的末位跟着变，同一份数据两次回测的净值就不逐位相同。
func heldCodes(holdings map[string]*mfHolding) []string {
	codes := make([]string, 0, len(holdings))
	for code := range holdings {
		codes = append(codes, code)
	}
	sort.Strings(codes)
	return codes
}

const MultiFactorBenchmark = "沪深300 全收益（含分红）"

// RunMultiFactor 运行多因子截面回测。cal 为交易日历（升序），bench 为基准收盘价。
func RunMultiFactor(ctx context.Context, data MultiFactorData, spec MultiFactorSpec, cal []string, bench map[string]float64) (MultiFactorResult, error) {
	return runMultiFactor(ctx, data, spec, cal, bench, false)
}

// RunPreparedPreset 仅用于后台已逐期准备好筛选名单的内置月度方案。交互回测仍受 48 期限制。
func RunPreparedPreset(ctx context.Context, data MultiFactorData, spec MultiFactorSpec, cal []string, bench map[string]float64) (MultiFactorResult, error) {
	return runMultiFactor(ctx, data, spec, cal, bench, spec.PresetID != "" && spec.Rebalance == "monthly")
}

func runMultiFactor(ctx context.Context, data MultiFactorData, spec MultiFactorSpec, cal []string, bench map[string]float64, prepared bool) (MultiFactorResult, error) {
	if err := spec.Validate(); err != nil {
		return MultiFactorResult{}, err
	}
	days := sessionDays(spec, cal, bench)
	if len(days) < 3 {
		return MultiFactorResult{}, errors.New("回测区间内的交易日不足")
	}
	decisions := multiFactorDecisions(days, spec.Rebalance)
	limit := spec.maxDecisions()
	if prepared {
		limit = maxMultiFactorDecisions
	}
	if len(decisions) > limit {
		if spec.Screen != nil {
			return MultiFactorResult{}, fmt.Errorf("带选股筛选条件时调仓次数 %d 超过上限 %d（每期需重建选股截面），请缩短区间或降低调仓频率", len(decisions), limit)
		}
		return MultiFactorResult{}, fmt.Errorf("调仓次数 %d 超过上限 %d，请缩短区间或降低调仓频率", len(decisions), limit)
	}
	if spec.Screen != nil {
		if _, ok := data.(MultiFactorScreener); !ok {
			return MultiFactorResult{}, errors.New("当前数据源不支持选股筛选条件")
		}
	}
	if planner, ok := data.(MultiFactorPlanner); ok {
		planned := make([]string, len(decisions))
		for k, i := range decisions {
			planned[k] = days[i]
		}
		planner.Plan(planned)
	}
	delisted, err := data.Delistings(ctx)
	if err != nil {
		return MultiFactorResult{}, err
	}
	n := len(days)
	res := MultiFactorResult{Spec: spec, Dates: days, Equity: make([]float64, n), Bench: make([]float64, n), Drawdown: make([]float64, n),
		Rebalances: []MFRebalance{}, Liquidations: []MFLiquidation{}, Yearly: []YearlyStat{}}
	execAt := map[int]int{} // 成交日下标 → 决策序号
	for k, i := range decisions {
		execAt[i+1] = k
	}
	cash := 1.0
	holdings := map[string]*mfHolding{}
	bars := map[string]map[string]MFBar{}
	names := map[string]string{} // 截面中的当前简称，用于 ST 涨跌幅判断
	var pending []MFPick
	var prevClose map[string]float64
	pendingRebalance := -1
	turnover := make([]float64, n)
	costRate, stampRate := spec.CostBps/1e4, spec.StampDutyBps/1e4
	peak := 0.0
	deferred := -1 // 顺延的决策序号：原决策日是休市日（见第 5 步）
	for i, d := range days {
		if err := ctx.Err(); err != nil {
			return MultiFactorResult{}, err
		}
		// 1. 按复权涨跌更新持仓市值（停牌日不变）
		for code, h := range holdings {
			if b, ok := bars[code][d]; ok && b.Close > 0 && h.lastClose > 0 {
				mult := b.Mult
				if !(mult > 0) {
					mult = 1
				}
				h.value *= b.Close * mult / h.lastClose
				h.lastClose, h.lastDate = b.Close, d
			}
		}
		// 2. 退市清算：最后交易日之后按最后可用价格转为现金
		for _, code := range heldCodes(holdings) {
			h := holdings[code]
			if last, ok := delisted[code]; ok && d > last {
				cash += h.value
				res.Liquidations = append(res.Liquidations, MFLiquidation{Code: code, LastDate: last, Date: d, Value: h.value})
				delete(holdings, code)
			}
		}
		// 3. 成交日按决策日目标调仓（收盘价）
		if k, ok := execAt[i]; ok && pendingRebalance == k {
			reb := &res.Rebalances[len(res.Rebalances)-1]
			equity := cash
			for _, code := range heldCodes(holdings) {
				equity += holdings[code].value
			}
			target := map[string]float64{}
			for _, p := range pending {
				target[p.Code] = p.Weight
			}
			tradable := func(code string) bool { b, ok := bars[code][d]; return ok && b.Close > 0 }
			// atLimit：成交日收盘涨停（买）或跌停（卖）。收盘在涨停价时最高价必然等于收盘，与 custom_execution.go 同口径。
			atLimit := func(code, side string) bool {
				if ds.TradingKind(code) == "" {
					return false
				}
				prev := prevClose[code]
				b := bars[code][d]
				return sim.AtPriceLimit(code, names[code], d, side, prev, b.Close, b.Mult)
			}
			traded, cost := 0.0, 0.0
			for _, code := range heldCodes(holdings) {
				h := holdings[code]
				tv := target[code] * equity
				if h.value <= tv+1e-12 {
					continue
				}
				if !tradable(code) {
					reb.BlockedSells = append(reb.BlockedSells, code)
					continue
				}
				if atLimit(code, sim.Sell) {
					reb.LimitSells = append(reb.LimitSells, code)
					continue
				}
				amount := h.value - tv
				if tv == 0 {
					amount = h.value
				}
				fee := amount * (costRate + stampRate)
				cash += amount - fee
				h.value -= amount
				traded += amount
				cost += fee
				if h.value <= 1e-12 {
					delete(holdings, code)
				}
			}
			type need struct {
				code   string
				amount float64
			}
			var needs []need
			totalNeed := 0.0
			for _, p := range pending {
				h := holdings[p.Code]
				have := 0.0
				if h != nil {
					have = h.value
				}
				amount := p.Weight*equity - have
				if amount <= 1e-12 {
					continue
				}
				if !tradable(p.Code) || !(prevClose[p.Code] > 0) {
					reb.BlockedBuys = append(reb.BlockedBuys, p.Code)
					continue
				}
				if atLimit(p.Code, sim.Buy) {
					reb.LimitBuys = append(reb.LimitBuys, p.Code)
					continue
				}
				needs = append(needs, need{p.Code, amount})
				totalNeed += amount
			}
			scale := 1.0
			if totalNeed*(1+costRate) > cash {
				scale = max(0, cash/(totalNeed*(1+costRate)))
			}
			for _, nd := range needs {
				amount := nd.amount * scale
				if amount <= 0 {
					continue
				}
				fee := amount * costRate
				cash -= amount + fee
				traded += amount
				cost += fee
				h := holdings[nd.code]
				if h == nil {
					h = &mfHolding{}
					holdings[nd.code] = h
				}
				h.value += amount
				h.lastClose, h.lastDate = bars[nd.code][d].Close, d
			}
			cash = max(cash, 0)
			if equity > 0 {
				reb.Turnover = traded / 2 / equity
				turnover[i] = traded / equity
			}
			reb.Cost = cost
			res.Summary.TotalCost += cost
			res.Summary.BlockedBuys += len(reb.BlockedBuys)
			res.Summary.BlockedSells += len(reb.BlockedSells)
			res.Summary.LimitBuys += len(reb.LimitBuys)
			res.Summary.LimitSells += len(reb.LimitSells)
			pendingRebalance = -1
		}
		// 4. 净值
		equity := cash
		for _, code := range heldCodes(holdings) {
			equity += holdings[code].value
		}
		res.Equity[i] = equity
		res.Bench[i] = bench[d] / bench[days[0]]
		peak = max(peak, equity)
		if peak > 0 {
			res.Drawdown[i] = equity/peak - 1
		}
		// 5. 决策日：用当日收盘及以前数据选股，下一交易日成交
		// 顺延的旧决策撞上新的正常决策日时丢掉旧的：两期都做会先调新一期、第二天又按旧一期调回去。
		k := slices.Index(decisions, i)
		if k >= 0 {
			deferred = -1
		} else if deferred >= 0 {
			k, deferred = deferred, -1
		}
		if k >= 0 {
			cross, err := MultiFactorCross(ctx, data, spec, d)
			if err != nil {
				return MultiFactorResult{}, fmt.Errorf("读取 %s 截面：%w", d, err)
			}
			// 基准序列里偶尔混进节假日（例如 2021-01-01 有沪深300 点位，但没有任何股票日线）：截面里没有一只当天有日线，
			// 当作休市，决策顺延到下一天，免得这一期整期空仓（v6.1 P2-8 核对时发现）。
			if spec.PresetID == "" && i+2 < n && len(cross) > 0 && !slices.ContainsFunc(cross, func(s MFStock) bool { return s.Traded }) {
				// 原来那条“明天成交第 k 期”作废（这天没选股，明天不会有第 k 期可成交）；顺延后的决策会重新登记成交日。
				if v, ok := execAt[i+1]; ok && v == k {
					delete(execAt, i+1)
				}
				deferred = k
				continue
			}
			execAt[i+1] = k
			for _, s := range cross {
				names[s.Code] = s.Name
			}
			picks, universe, neutral := SelectMultiFactor(cross, spec)
			pending, pendingRebalance = picks, k
			res.Rebalances = append(res.Rebalances, MFRebalance{Decision: d, Exec: days[i+1], Universe: universe, Picks: picks, Neutral: neutral,
				BlockedBuys: []string{}, BlockedSells: []string{}, LimitBuys: []string{}, LimitSells: []string{}})
			need := map[string]bool{}
			for code := range holdings {
				need[code] = true
			}
			for _, p := range picks {
				need[p.Code] = true
			}
			codes := make([]string, 0, len(need))
			for code := range need {
				codes = append(codes, code)
			}
			sort.Strings(codes)
			end := days[n-1]
			if k+1 < len(decisions) {
				end = days[decisions[k+1]+1]
			}
			// 从决策日加载：决策日收盘是成交日判断涨跌停的前收
			loaded, err := data.Bars(ctx, codes, d, end)
			if err != nil {
				return MultiFactorResult{}, err
			}
			bars = make(map[string]map[string]MFBar, len(loaded))
			for code, list := range loaded {
				m := make(map[string]MFBar, len(list))
				for _, b := range list {
					m[b.Date] = b
				}
				bars[code] = m
			}
			// 新目标可能在决策日停牌。只为次日有行情、又没有持仓前收的目标补读，不用固定天数截断长期停牌。
			prevClose = make(map[string]float64, len(codes))
			var missing []string
			for _, code := range codes {
				if prev := bars[code][d].Close; prev > 0 {
					prevClose[code] = prev
				} else if h := holdings[code]; h != nil {
					prevClose[code] = h.lastClose
				} else if bars[code][days[i+1]].Close > 0 {
					missing = append(missing, code)
				}
			}
			if len(missing) > 0 {
				history, err := data.Bars(ctx, missing, "1990-01-01", d)
				if err != nil {
					return MultiFactorResult{}, err
				}
				for _, code := range missing {
					latest := ""
					for _, b := range history[code] {
						if b.Date <= d && b.Date > latest && b.Close > 0 {
							latest, prevClose[code] = b.Date, b.Close
						}
					}
				}
			}
		}
	}
	res.Summary.Liquidations = len(res.Liquidations)
	summarizeMultiFactor(&res, turnover)
	// 区分「退市清算」与「数据截断 / 长期停牌」：期末仍持有、但 20 个交易日以上没有日线的标的按最后价格平推
	var stale []string
	for code, h := range holdings {
		if i := slices.Index(days, h.lastDate); i >= 0 && n-1-i >= 20 {
			stale = append(stale, code+"（止于 "+h.lastDate+"）")
		}
	}
	if len(stale) > 0 {
		sort.Strings(stale)
		res.Warnings = append(res.Warnings, "期末持仓中以下标的 20 个交易日以上没有日线（长期停牌或本地数据截断，未标记退市），按最后价格平推："+strings.Join(stale, "、"))
	}
	return res, nil
}

func summarizeMultiFactor(res *MultiFactorResult, turnover []float64) {
	n := len(res.Equity)
	stats := perf.Analyze(res.Equity, res.Bench, perf.Config{Turnover: turnover})
	s := &res.Summary
	s.TotalRet = res.Equity[n-1]/res.Equity[0] - 1
	s.CAGR, s.Vol, s.MaxDD, s.Sharpe, s.InfoRatio = stats.CAGR, stats.Vol, stats.MaxDD, stats.Sharpe, stats.InformationRatio
	bench := perf.Analyze(res.Bench, nil, perf.Config{})
	s.BenchRet, s.BenchCAGR = res.Bench[n-1]-1, bench.CAGR
	s.ExcessCAGR = s.CAGR - s.BenchCAGR
	years := float64(n-1) / perf.CNPeriods
	if years > 0 {
		sum := 0.0
		for _, r := range res.Rebalances {
			sum += r.Turnover
		}
		s.AnnualTurnover = sum / years
	}
	res.Yearly = yearlyStats(res.Dates, res.Equity, res.Bench)
	res.Warnings = append(res.Warnings,
		"库里可能缺少已退市股票，财报用的是更正后的数，历史 ST 按现在的名称判断，实际结果可能更差。行业按当前成分划分。",
		"成交按调仓次日收盘价与复权价格计算，成交日收盘涨停不买、跌停不卖，未模拟整手与成交量约束")
	if s.BlockedBuys+s.BlockedSells > 0 {
		res.Warnings = append(res.Warnings, fmt.Sprintf("调仓日停牌或缺少有效前收：%d 次买不进（资金留作现金）、%d 次卖不出（顺延持有）", s.BlockedBuys, s.BlockedSells))
	}
	if s.LimitBuys+s.LimitSells > 0 {
		res.Warnings = append(res.Warnings, fmt.Sprintf("受涨跌停影响未成交 %d 次：涨停买不进 %d 次（资金留作现金）、跌停卖不出 %d 次（顺延持有）", s.LimitBuys+s.LimitSells, s.LimitBuys, s.LimitSells))
	}
	neutralCount := map[string]int{}
	for _, r := range res.Rebalances {
		for _, k := range r.Neutral {
			neutralCount[k]++
		}
	}
	for _, k := range MultiFactorKeys {
		if c := neutralCount[k]; c > 0 {
			res.Warnings = append(res.Warnings, fmt.Sprintf("因子 %s 在 %d/%d 期截面没有可用数据，按中性 50 分处理（请先同步财报 / 行情扩展数据）", k, c, len(res.Rebalances)))
		}
	}
	if res.Spec.Screen != nil {
		empty := 0
		for _, r := range res.Rebalances {
			if r.Universe == 0 {
				empty++
			}
		}
		res.Warnings = append(res.Warnings, "每个决策日先按选股条件在当日截面上过滤股票池（与选股页「历史截面」同口径，财报按发布日期筛选，更正值可能覆盖原值）")
		if res.Spec.Screen.UsesCurrentState() {
			res.Warnings = append(res.Warnings, "行业 / 板块成分、自选清单与名称关键字只有当前值，历史各期按当前值筛选，存在后视偏差")
		}
		if empty > 0 {
			res.Warnings = append(res.Warnings, fmt.Sprintf("%d/%d 期按选股条件筛选后没有候选股票，该期空仓", empty, len(res.Rebalances)))
		}
	}
	if s.Liquidations > 0 {
		codes := make([]string, 0, len(res.Liquidations))
		for _, l := range res.Liquidations {
			codes = append(codes, l.Code)
		}
		res.Warnings = append(res.Warnings, fmt.Sprintf("%d 只持仓中途退市，已按最后交易日价格清算：%s", s.Liquidations, strings.Join(codes, "、")))
	}
}

// 有效调仓期：一期候选股少于持股数的 MFUniverseMultiple 倍时排序没有意义；这样的“有效期”至少要 MFMinPeriods 期，
// 年化收益与回撤才算结论。回测页（样本判定）与选股方案战绩（预设回测）共用同一条规则。
const (
	MFUniverseMultiple = 2
	MFMinPeriods       = 12
	MFMinDays          = 250
)

// EligiblePeriods 返回候选股达到持股数 MFUniverseMultiple 倍的调仓期数，以及单期最多的候选数。
func EligiblePeriods(res MultiFactorResult) (eligible, largest int) {
	need := max(1, res.Spec.TopN) * MFUniverseMultiple
	for _, rb := range res.Rebalances {
		largest = max(largest, rb.Universe)
		if rb.Universe >= need {
			eligible++
		}
	}
	return eligible, largest
}

// MultiFactorSampleReason 是选股、策略摘要和信号表现共用的有效样本门槛。
// 已存的预设摘要没有单期最大候选数，largest 传 -1。
func MultiFactorSampleReason(topN, eligible, largest, days int) string {
	need := max(1, topN) * MFUniverseMultiple
	if eligible < MFMinPeriods {
		if largest == 0 {
			return fmt.Sprintf("每期都没有通过过滤的候选股，需要至少 %d 期、每期不少于 %d 只候选", MFMinPeriods, need)
		}
		reason := fmt.Sprintf("样本不够，只有 %d 期调仓的候选股达到 %d 只（持股数的 %d 倍），至少需要 %d 期", eligible, need, MFUniverseMultiple, MFMinPeriods)
		if largest > 0 && largest < need {
			reason += fmt.Sprintf("。单期最多 %d 只，可以放宽条件或调小持股数", largest)
		}
		return reason
	}
	if days < MFMinDays {
		return fmt.Sprintf("回测区间只有 %d 个交易日，至少需要 %d 个（约 1 年）才给出年化与回撤", days, MFMinDays)
	}
	return ""
}
