package backtest

import (
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/perf"
	"market-thermometer/internal/sim"
)

type RotationSpec struct {
	Universe  []string `json:"universe"`
	Lookback  int      `json:"lookback"`
	Factor    string   `json:"factor"`    // roc | sharpe | slope_r2
	Frequency string   `json:"frequency"` // days | weekly | monthly
	Every     int      `json:"every"`
	Top       int      `json:"top"`
	Weighting string   `json:"weighting"` // equal | inverse_vol
	Filter    string   `json:"filter"`    // none | positive | ma
	FilterMA  int      `json:"filterMA"`
	SafeAsset string   `json:"safeAsset"`
	CostBps   float64  `json:"costBps"`
	From      string   `json:"from"`
	To        string   `json:"to"`
	Split     string   `json:"split"`
}

type YearlyStat struct {
	Year      string  `json:"year"`
	Return    float64 `json:"return"`
	Benchmark float64 `json:"benchmark"`
	Excess    float64 `json:"excess"`
	MaxDD     float64 `json:"maxDD"`
}

type RotationResult struct {
	Spec             RotationSpec         `json:"spec"`
	Dates            []string             `json:"dates"`
	Equity           []float64            `json:"equity"`
	BenchEquity      []float64            `json:"benchEquity"`
	Weights          map[string][]float64 `json:"weights"`
	Target           map[string]float64   `json:"target"`
	TargetDate       string               `json:"targetDate"`
	TargetChanged    bool                 `json:"targetChanged"`
	TargetPrices     map[string]float64   `json:"targetPrices"`
	Turnover         float64              `json:"turnover"`
	Rebalances       int                  `json:"rebalances"`
	LimitBlocked     int                  `json:"limitBlocked"` // 调仓日收盘涨停买不进 / 跌停卖不出、本次未调整的次数
	RebalanceIndices []int                `json:"-"`
	Summary          CustomMetrics        `json:"summary"`
	InSample         *CustomMetrics       `json:"inSample,omitempty"`
	OutSample        *CustomMetrics       `json:"outSample,omitempty"`
	Yearly           []YearlyStat         `json:"yearly"`
	Trades           []RotationTrade      `json:"trades"`
}

func validRotationCode(code string) bool {
	return len(code) == 6 && strings.IndexFunc(code, func(r rune) bool { return r < '0' || r > '9' }) < 0
}

func ValidateRotationSpec(s *RotationSpec) error {
	if len(s.Universe) < 2 || len(s.Universe) > 24 {
		return fmt.Errorf("标的池须包含 2–24 个标的")
	}
	seen := map[string]bool{}
	for _, code := range s.Universe {
		if !validRotationCode(code) || seen[code] {
			return fmt.Errorf("标的代码须为互不重复的 6 位数字")
		}
		seen[code] = true
	}
	if s.SafeAsset != "" && (!validRotationCode(s.SafeAsset) || seen[s.SafeAsset]) {
		return fmt.Errorf("避险标的须为标的池之外的 6 位代码")
	}
	if s.Lookback < 2 || s.Lookback > 500 || s.Top < 1 || s.Top > len(s.Universe) {
		return fmt.Errorf("回看周期须为 2–500 日，持有数量须在标的池范围内")
	}
	if !slices.Contains([]string{"roc", "sharpe", "slope_r2"}, s.Factor) ||
		!slices.Contains([]string{"days", "weekly", "monthly"}, s.Frequency) ||
		!slices.Contains([]string{"equal", "inverse_vol"}, s.Weighting) ||
		!slices.Contains([]string{"none", "positive", "ma"}, s.Filter) {
		return fmt.Errorf("未知的动量、调仓、权重或避险类型")
	}
	if (s.Frequency == "days" && (s.Every < 1 || s.Every > 250)) ||
		(s.Filter == "ma" && (s.FilterMA < 2 || s.FilterMA > 500)) || s.CostBps < 0 || s.CostBps > 200 {
		return fmt.Errorf("调仓周期、避险均线或交易成本超出范围")
	}
	for _, d := range []string{s.From, s.To, s.Split} {
		if d != "" {
			if _, err := time.Parse(time.DateOnly, d); err != nil {
				return fmt.Errorf("日期格式应为 YYYY-MM-DD")
			}
		}
	}
	if s.To != "" && s.To < s.From {
		return fmt.Errorf("结束日期须晚于起始日期")
	}
	return nil
}

type rotationAsset struct {
	code        string
	bars        map[string]float64
	points      map[string]CustomSeriesPoint
	prevRaw     float64 // 上一根已计价日线的不复权收盘（判断涨跌停的前收）
	lastRaw     float64
	history     []float64
	last        float64
	shares      float64
	benchShares float64
	trade       rotationTradeState
}

type rankedRotation struct {
	code       string
	score, vol float64
}

// RunRotation 以当日收盘价评分，下一交易日用可成交的收盘价执行调仓。
func RunRotation(spec RotationSpec, universe map[string][]CustomSeriesPoint) RotationResult {
	res := RotationResult{Spec: spec, Weights: map[string][]float64{}, Target: map[string]float64{}, Trades: []RotationTrade{}}
	if ValidateRotationSpec(&spec) != nil {
		return res
	}
	assets := make([]rotationAsset, 0, len(spec.Universe)+1)
	dates := map[string]bool{}
	codes := slices.Clone(spec.Universe)
	if spec.SafeAsset != "" {
		codes = append(codes, spec.SafeAsset)
	}
	for _, code := range codes {
		asset := rotationAsset{code: code, bars: map[string]float64{}, points: map[string]CustomSeriesPoint{}}
		for _, bar := range universe[code] {
			if _, err := time.Parse(time.DateOnly, bar.Date); err == nil && bar.Close > 0 && !math.IsInf(bar.Close, 0) && (spec.To == "" || bar.Date <= spec.To) {
				asset.bars[bar.Date], asset.points[bar.Date], dates[bar.Date] = bar.Close, bar, true
			}
		}
		assets = append(assets, asset)
	}
	calendar := make([]string, 0, len(dates))
	for d := range dates {
		calendar = append(calendar, d)
	}
	slices.Sort(calendar)
	var pending map[string]float64
	position := []float64{}
	var risk perf.Config
	cash, benchCash := 1.0, 1.0
	benchmarkCount := 0
	benchmarkPending := false
	var lastBucket string
	for _, date := range calendar {
		for i := range assets {
			if close := assets[i].bars[date]; close > 0 {
				assets[i].last = close
				assets[i].history = append(assets[i].history, close)
				assets[i].prevRaw, assets[i].lastRaw = assets[i].lastRaw, assets[i].points[date].RawClose
			}
		}
		if date < spec.From {
			continue
		}
		day := len(res.Dates)
		if day == 0 || pending != nil || benchmarkPending {
			benchCash, benchmarkCount, benchmarkPending = rebalanceRotationBenchmark(assets[:len(spec.Universe)], date, benchCash, benchmarkCount)
		}
		var turnover float64
		if pending != nil {
			var limited int
			cash, turnover, limited = executeRotation(assets, pending, date, day, cash, spec.CostBps/1e4, &res.Trades)
			res.Turnover += turnover
			res.LimitBlocked += limited
			if turnover > 0 {
				res.Rebalances++
				res.RebalanceIndices = append(res.RebalanceIndices, day)
			}
			pending = nil
		}
		nav, benchmark := cash, benchCash
		for _, a := range assets {
			nav += a.shares * a.last
			benchmark += a.benchShares * a.last
		}
		res.Dates = append(res.Dates, date)
		res.Equity = append(res.Equity, nav)
		res.BenchEquity = append(res.BenchEquity, benchmark)
		position = append(position, 1-cash/nav)
		risk.Turnover = append(risk.Turnover, turnover)
		for _, a := range assets {
			res.Weights[a.code] = append(res.Weights[a.code], a.shares*a.last/nav)
		}
		res.Weights["cash"] = append(res.Weights["cash"], cash/nav)
		bucket := rotationBucket(spec, date, day)
		if bucket != lastBucket {
			lastBucket = bucket
			pending = rotationTargets(spec, assets, date)
			res.TargetChanged = rotationAllocationChanged(res.Target, pending)
			res.Target, res.TargetDate = pending, date
			res.TargetPrices = map[string]float64{}
			for _, asset := range assets {
				if pending[asset.code] > 0 {
					res.TargetPrices[asset.code] = asset.last
				}
			}
		}
	}
	n := len(res.Dates)
	if n == 0 {
		return res
	}
	for _, asset := range assets {
		if asset.trade.cost > 0 {
			res.Trades = append(res.Trades, asset.trade.round(asset.code, res.Dates[n-1], n-1, asset.last, asset.shares, true))
		}
	}
	res.Summary = calcCustomMetrics("all", res.Dates, res.Equity, res.BenchEquity, position, nil, 0, n, risk)
	if split := sort.SearchStrings(res.Dates, spec.Split); split > 1 && split < n-1 {
		res.InSample = new(calcCustomMetrics("in", res.Dates, res.Equity, res.BenchEquity, position, nil, 0, split, risk))
		res.OutSample = new(calcCustomMetrics("out", res.Dates, res.Equity, res.BenchEquity, position, nil, split, n, risk))
	}
	res.Yearly = yearlyStats(res.Dates, res.Equity, res.BenchEquity)
	return res
}

// 首日对有行情的标的等权建仓，之后在调仓日纳入新上市标的。遇停牌整组顺延。
func rebalanceRotationBenchmark(assets []rotationAsset, date string, cash float64, previousCount int) (float64, int, bool) {
	blocked := false
	count, equity := 0, cash
	for _, asset := range assets {
		if asset.last > 0 {
			count++
			blocked = blocked || !asset.tradable(date)
			equity += asset.benchShares * asset.last
		}
	}
	if count <= previousCount {
		return cash, previousCount, false
	}
	if blocked {
		return cash, previousCount, true
	}
	allocation := equity / float64(count)
	for i := range assets {
		if assets[i].last > 0 {
			assets[i].benchShares = allocation / assets[i].last
		}
	}
	return 0, count, false
}

func rotationAllocationChanged(previous, next map[string]float64) bool {
	if len(previous) != len(next) {
		return true
	}
	for code, weight := range next {
		if math.Abs(previous[code]-weight) >= .001 {
			return true
		}
	}
	return false
}

func rotationBucket(spec RotationSpec, date string, index int) string {
	switch spec.Frequency {
	case "monthly":
		return date[:7]
	case "weekly":
		d, _ := time.Parse(time.DateOnly, date)
		y, w := d.ISOWeek()
		return fmt.Sprintf("%d-%d", y, w)
	default:
		return fmt.Sprint(index / spec.Every)
	}
}

func rotationTargets(spec RotationSpec, assets []rotationAsset, date string) map[string]float64 {
	ranks := []rankedRotation{}
	for i := range spec.Universe {
		a := assets[i]
		n := len(a.history)
		if n <= spec.Lookback || a.bars[date] <= 0 {
			continue
		}
		window := a.history[n-spec.Lookback-1:]
		roc := a.last/window[0] - 1
		if spec.Filter == "positive" && roc < 0 {
			continue
		}
		if spec.Filter == "ma" && (n < spec.FilterMA || a.last < averageRotation(a.history[n-spec.FilterMA:])) {
			continue
		}
		vol := rotationVol(window)
		score := roc
		if spec.Factor == "sharpe" {
			score = roc / max(vol, 1e-6)
		}
		if spec.Factor == "slope_r2" {
			score = rotationSlope(window)
		}
		ranks = append(ranks, rankedRotation{a.code, score, vol})
	}
	sort.Slice(ranks, func(i, j int) bool {
		if ranks[i].score == ranks[j].score {
			return ranks[i].code < ranks[j].code
		}
		return ranks[i].score > ranks[j].score
	})
	weights := map[string]float64{}
	if len(ranks) == 0 {
		if spec.SafeAsset != "" && assets[len(assets)-1].bars[date] > 0 {
			weights[spec.SafeAsset] = 1
		}
		return weights
	}
	var total float64
	for _, r := range ranks[:min(spec.Top, len(ranks))] {
		weight := 1.0
		if spec.Weighting == "inverse_vol" {
			weight = 1 / max(r.vol, 1e-6)
		}
		weights[r.code], total = weight, total+weight
	}
	for code, weight := range weights {
		weights[code] = weight / total
	}
	return weights
}

func averageRotation(xs []float64) float64 {
	total := 0.0
	for _, x := range xs {
		total += x
	}
	return total / float64(len(xs))
}

func rotationVol(window []float64) float64 {
	var sum, square float64
	for i := 1; i < len(window); i++ {
		r := window[i]/window[i-1] - 1
		sum += r
		square += r * r
	}
	n := float64(len(window) - 1)
	return math.Sqrt(max(0, square/n-math.Pow(sum/n, 2)))
}

func rotationSlope(window []float64) float64 {
	dx := float64(len(window)-1) / 2
	var mean, cov, varX, varY float64
	for _, p := range window {
		mean += math.Log(p) / float64(len(window))
	}
	for i, p := range window {
		x, y := float64(i)-dx, math.Log(p)-mean
		cov, varX, varY = cov+x*y, varX+x*x, varY+y*y
	}
	if varY == 0 {
		return 0
	}
	return cov / varX * cov * cov / (varX * varY)
}

func (a *rotationAsset) tradable(date string) bool {
	p := a.points[date]
	return a.bars[date] > 0 && (!p.VolumeKnown || p.Volume > 0)
}

// limitBlocked 判断场内标的在 date 收盘是否涨停（买）/ 跌停（卖）。只对带不复权收盘的 A 股 / 场内基金生效，
// 指数等不受涨跌停约束；与自定义回测同口径。
func (a *rotationAsset) limitBlocked(date, side string) bool {
	p, ok := a.points[date]
	if !ok || p.RawClose <= 0 || a.prevRaw <= 0 || ds.TradingKind(a.code) == "" {
		return false
	}
	return priceLimitBlocked(a.code, p.Name, side, CustomSeriesPoint{RawClose: a.prevRaw}, p)
}

// executeRotation 以 date 收盘调仓到目标权重。停牌，或需要加仓却涨停、需要减仓却跌停的标的本次不调整（保持原持仓），
// 其目标权重对应的资金留作现金；返回现金、换手率与受涨跌停影响未调整的标的数。
func executeRotation(assets []rotationAsset, target map[string]float64, date string, day int, cash, cost float64, trades *[]RotationTrade) (float64, float64, int) {
	// 先按完整净值固定方向。停牌和封板只影响能否成交，不改变其他标的的目标金额。
	equity := cash
	for _, a := range assets {
		equity += a.shares * a.last
	}
	if equity <= 0 {
		return cash, 0, 0
	}
	var traded, buyTotal float64
	var limited int
	buys := make([]float64, len(assets))
	fill := func(a *rotationAsset, delta float64) {
		fee := math.Abs(delta) * cost
		// 卖单可按原目标足额成交，清仓时直接归零，避免金额相减留下碎份。
		shares := equity * target[a.code] / a.last
		if delta > 0 {
			shares = a.shares + delta/a.last
		}
		if closed := a.recordTrade(date, day, shares, fee); closed != nil {
			*trades = append(*trades, *closed)
		}
		a.shares = shares
		cash -= delta + fee
		traded += math.Abs(delta)
	}
	for i := range assets {
		a := &assets[i]
		if !a.tradable(date) {
			continue
		}
		delta := equity*target[a.code] - a.shares*a.last
		if math.Abs(delta) <= 1e-12*equity && !(delta < 0 && target[a.code] == 0) {
			continue
		}
		if (delta > 0 && a.limitBlocked(date, sim.Buy)) || (delta < 0 && a.limitBlocked(date, sim.Sell)) {
			limited++
			continue
		}
		if delta < 0 {
			fill(a, delta)
		} else {
			buys[i] = delta
			buyTotal += delta
		}
	}
	// 先卖出，再按可用现金（含买入费用）等比例缩减所有可买的增量。
	if buyTotal > 0 && cash > 0 {
		scale := min(1, cash/(buyTotal*(1+cost)))
		for i, buy := range buys {
			if buy > 0 {
				fill(&assets[i], buy*scale)
			}
		}
	}
	return max(0, cash), traded / equity, limited
}

func yearlyStats(dates []string, eq, bench []float64) []YearlyStat {
	out := []YearlyStat{}
	for i := 0; i < len(dates); {
		year := dates[i][:4]
		j := i + 1
		for j < len(dates) && strings.HasPrefix(dates[j], year) {
			j++
		}
		base := max(0, i-1)
		peak, dd := eq[base], 0.0
		for _, value := range eq[i:j] {
			peak = max(peak, value)
			dd = min(dd, value/peak-1)
		}
		ret, b := eq[j-1]/eq[base]-1, bench[j-1]/bench[base]-1
		out = append(out, YearlyStat{Year: year, Return: ret, Benchmark: b, Excess: ret - b, MaxDD: dd})
		i = j
	}
	return out
}
