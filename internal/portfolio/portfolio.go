// Package portfolio 是组合分析的纯函数：起始日按目标权重买入后持有或按频率再平衡（可扣除双边交易成本），
// 输出净值、回撤、收益风险指标、各持仓逐期精确贡献、相关矩阵与分年度收益。只读调用方传入的本地数据。
package portfolio

import (
	"math"
	"sort"
	"strconv"

	"market-thermometer/internal/perf"
)

// Asset 是一个持仓。Prices 为复权价格（股票、场内基金用后复权价，场外基金用累计净值），键为 YYYY-MM-DD。
type Asset struct {
	Key     string             `json:"key"` // kind:code
	Label   string             `json:"label"`
	Weight  float64            `json:"weight"`
	Prices  map[string]float64 `json:"-"`
	Blocked map[string]bool    `json:"-"` // 明确零成交量，价格仅供估值
}

// Input 是一次分析的输入。Calendar 为交易日历（升序，通常是沪深300 有数据的日子）。
type Input struct {
	Calendar  []string
	Bench     map[string]float64 // 基准收盘价
	Assets    []Asset
	Start     string  // 可选：起始日，空为所有持仓都有数据的最早日
	Rebalance string  // 再平衡频率："" / "none" 不再平衡 | "monthly" | "quarterly" | "yearly" | "threshold"（偏离 ≥5% 触发）
	DCA       float64 // 每月定投金额（>0 时额外计算定投模拟汇总）
	CostBps   float64 // 再平衡交易成本（基点，按买卖双边成交额收取），0 为不计成本
}

// DCASummary 是按月定投的汇总结果。
type DCASummary struct {
	Monthly    float64  `json:"monthly"`
	Months     int      `json:"months"`
	Invested   float64  `json:"invested"`
	FinalValue float64  `json:"finalValue"`
	TotalRet   float64  `json:"totalRet"`
	BenchValue *float64 `json:"benchValue"`
	BenchRet   *float64 `json:"benchRet"`
}

// Stats 是收益风险指标，使用统一年化和无风险利率口径。
type Stats struct {
	TotalRet float64  `json:"totalRet"`
	CAGR     float64  `json:"cagr"`
	Vol      float64  `json:"vol"` // 年化波动
	MaxDD    float64  `json:"maxDD"`
	Sharpe   *float64 `json:"sharpe"`
	perf.Ratios
}

// AssetStat 是单个持仓的结果。
type AssetStat struct {
	Key          string  `json:"key"`
	Label        string  `json:"label"`
	Weight       float64 `json:"weight"`       // 归一化后的初始权重
	EndWeight    float64 `json:"endWeight"`    // 期末权重（持有不动导致漂移）
	First        string  `json:"first"`        // 本地最早数据日
	Last         string  `json:"last"`         // 本地最新数据日
	Stale        bool    `json:"stale"`        // 本地数据早于区间末日结束（退市、停更或未同步）：之后按最后价格填充
	Contribution float64 `json:"contribution"` // 逐期持仓 × 当期涨跌累计（占初始净值），不含交易成本
	Stats
}

// Year 是一个自然年的收益。
type Year struct {
	Year   string   `json:"year"`
	Ret    float64  `json:"ret"`
	Bench  *float64 `json:"bench"`
	Excess *float64 `json:"excess"`
}

// Output 是分析结果。
type Output struct {
	From       string       `json:"from"`
	To         string       `json:"to"`
	Dates      []string     `json:"dates"`
	NAV        []float64    `json:"nav"`
	BenchNAV   []float64    `json:"benchNav"`
	Drawdown   []float64    `json:"drawdown"`
	Stats      Stats        `json:"stats"`
	BenchGap   string       `json:"benchGap,omitempty"`
	Bench      *Stats       `json:"bench"`
	Beta       *float64     `json:"beta"`
	BenchCorr  *float64     `json:"benchCorr"`
	Assets     []AssetStat  `json:"assets"`
	CorrKeys   []string     `json:"corrKeys"`
	Corr       [][]*float64 `json:"corr"`
	Years      []Year       `json:"years"`
	Missing    []string     `json:"missing"` // 没有数据、未计入的持仓
	Note       string       `json:"note,omitempty"`
	Rebalance  string       `json:"rebalance"`
	Rebalances int          `json:"rebalances"`
	CostBps    float64      `json:"costBps"`
	TotalCost  float64      `json:"totalCost"` // 再平衡累计交易成本（占初始净值）；各持仓贡献之和 − TotalCost = 组合总收益
	Warnings   []string     `json:"warnings"`
	DCA        *DCASummary  `json:"dca,omitempty"`
}

// Analyze 计算组合表现。没有数据的持仓列入 Missing，其余持仓权重重新归一化。
func Analyze(in Input) Output {
	out := Output{Missing: []string{}, Assets: []AssetStat{}, Years: []Year{}, Warnings: []string{}, CostBps: max(0, in.CostBps)}
	var assets []Asset
	firsts, lasts := map[string]string{}, map[string]string{}
	for _, a := range in.Assets {
		if len(a.Prices) == 0 || a.Weight <= 0 {
			out.Missing = append(out.Missing, a.Key)
			continue
		}
		first, last := "", ""
		for d := range a.Prices {
			if first == "" || d < first {
				first = d
			}
			last = max(last, d)
		}
		firsts[a.Key], lasts[a.Key] = first, last
		assets = append(assets, a)
	}
	if len(assets) == 0 {
		out.Note = "没有可计算的持仓"
		return out
	}
	// 起始日：所有持仓都已有数据的最早交易日（不早于请求的起始日）
	start := in.Start
	for _, f := range firsts {
		start = max(start, f)
	}
	var cal []string
	for _, d := range in.Calendar {
		if d >= start {
			cal = append(cal, d)
		}
	}
	// 前值只用于估值。建仓和整组再平衡必须等每个持仓都有当日价格。
	canTrade := func(date string) bool {
		for _, a := range assets {
			if !(a.Prices[date] > 0) || a.Blocked[date] {
				return false
			}
		}
		return true
	}
	for len(cal) > 0 && !canTrade(cal[0]) {
		cal = cal[1:]
	}
	if len(cal) < 2 {
		out.Note = "可比较的交易日不足"
		return out
	}
	n := len(cal)
	out.From, out.To, out.Dates = cal[0], cal[n-1], cal

	// 前值填充到日历上：停牌日价格不变（收益为 0）
	series := func(m map[string]float64) []float64 {
		var keys []string
		for d, p := range m {
			if p > 0 {
				keys = append(keys, d)
			}
		}
		sort.Strings(keys)
		s := make([]float64, n)
		j, last := 0, math.NaN()
		for i, d := range cal {
			for j < len(keys) && keys[j] <= d {
				last = m[keys[j]]
				j++
			}
			s[i] = last
		}
		return s
	}
	totalW := 0.0
	for _, a := range assets {
		totalW += a.Weight
	}
	px := make([][]float64, len(assets))
	weights := make([]float64, len(assets))
	units := make([]float64, len(assets))
	for k, a := range assets {
		px[k] = series(a.Prices)
		weights[k] = a.Weight / totalW
		units[k] = weights[k] / px[k][0]
	}
	rebal := in.Rebalance
	if rebal == "" {
		rebal = "none"
	}
	out.Rebalance = rebal
	out.NAV = make([]float64, n)
	turnover := make([]float64, n)
	contrib := make([]float64, len(assets))
	costRate := out.CostBps / 10000
	pending := false
	for i := range cal {
		val := 0.0
		for k := range assets {
			val += units[k] * px[k][i]
			if i > 0 {
				// 精确归因：上一交易日收盘持有的份额 × 当日价格变动，逐日累加（初始净值为 1）
				contrib[k] += units[k] * (px[k][i] - px[k][i-1])
			}
		}
		out.NAV[i] = val
		if i > 0 && val > 0 && shouldRebalance(rebal, cal[i-1], cal[i], units, px, weights, i, val) {
			pending = true
		}
		if pending && canTrade(cal[i]) {
			pending = false
			post, cost := rebalanceValue(val, units, px, weights, i, costRate)
			for k := range assets {
				if px[k][i] > 0 {
					turnover[i] += perf.TradeFraction(weights[k]*post-units[k]*px[k][i], val)
					units[k] = weights[k] * post / px[k][i]
				}
			}
			out.NAV[i] = post
			out.TotalCost += cost
			out.Rebalances++
		}
	}
	out.Warnings = assetWarnings(assets, lasts, cal)
	// 对照缺一天也不前填或截短组合区间，仍返回组合自身的表现。
	for _, d := range cal {
		if !validPrice(in.Bench[d]) {
			out.BenchGap = d
			out.BenchNAV = nil
			break
		}
		out.BenchNAV = append(out.BenchNAV, in.Bench[d]/in.Bench[cal[0]])
	}
	if in.DCA > 0 {
		out.DCA = simulateDCA(cal, out.NAV, out.BenchNAV, in.DCA, canTrade)
	}
	out.Drawdown = drawdown(out.NAV)
	out.Stats = stats(out.NAV, out.BenchNAV, turnover)
	if out.BenchNAV != nil {
		out.Bench = new(stats(out.BenchNAV, nil, nil))
		rp, rb := returns(out.NAV), returns(out.BenchNAV)
		if v := variance(rb); v > 0 {
			out.Beta = ptr(covariance(rp, rb) / v)
		}
		out.BenchCorr = ptr(pearson(rp, rb))
	}

	rets := make([][]float64, len(assets))
	for k, a := range assets {
		nav := make([]float64, n)
		for i := range nav {
			nav[i] = px[k][i] / px[k][0]
		}
		rets[k] = returns(nav)
		st := AssetStat{Key: a.Key, Label: a.Label, Weight: a.Weight / totalW, First: firsts[a.Key], Last: lasts[a.Key], Stats: stats(nav, out.BenchNAV, nil)}
		st.Stale = st.Last < cal[n-1]
		st.Contribution = contrib[k] / out.NAV[0] // 买入持有时等于初始权重 × 区间收益；再平衡时为逐期加权累计
		st.EndWeight = units[k] * px[k][n-1] / out.NAV[n-1]
		out.Assets = append(out.Assets, st)
		out.CorrKeys = append(out.CorrKeys, a.Key)
	}
	out.Corr = make([][]*float64, len(assets))
	for a := range assets {
		out.Corr[a] = make([]*float64, len(assets))
		for b := range assets {
			out.Corr[a][b] = ptr(pearson(rets[a], rets[b]))
		}
	}
	out.Years = years(cal, out.NAV, out.BenchNAV)
	return out
}

// rebalanceValue 求再平衡后的组合市值：成本 = 费率 × 双边成交额，成交额又依赖扣费后的市值，迭代到收敛。
func rebalanceValue(val float64, units []float64, px [][]float64, weights []float64, i int, costRate float64) (post, cost float64) {
	post = val
	if costRate <= 0 {
		return val, 0
	}
	for range 50 {
		traded := 0.0
		for k := range units {
			if px[k][i] > 0 {
				traded += math.Abs(weights[k]*post - units[k]*px[k][i])
			}
		}
		next := val - costRate*traded
		if math.Abs(next-post) < 1e-15*val {
			post = next
			break
		}
		post = next
	}
	return post, val - post
}

// assetWarnings 提示区间内提前截断（退市、停更或未同步）与长时间停牌的持仓：之后按最后价格平推，收益为 0。
func assetWarnings(assets []Asset, lasts map[string]string, cal []string) []string {
	out := []string{}
	end := cal[len(cal)-1]
	for _, a := range assets {
		if last := lasts[a.Key]; last < end {
			out = append(out, a.Label+"（"+a.Key+"）本地数据止于 "+last+"，早于区间末日 "+end+
				"：可能已退市、长期停牌或未同步，之后按最后价格平推，组合收益可能高估退市风险")
			continue
		}
		run, longest, longestEnd := 0, 0, ""
		for _, d := range cal {
			if _, ok := a.Prices[d]; ok {
				run = 0
				continue
			}
			run++
			if run > longest {
				longest, longestEnd = run, d
			}
		}
		if longest >= 20 {
			out = append(out, a.Label+"（"+a.Key+"）区间内最长连续 "+strconv.Itoa(longest)+" 个交易日无数据（截至 "+longestEnd+"），期间按停牌前价格平推")
		}
	}
	return out
}

func returns(nav []float64) []float64 {
	r := make([]float64, 0, len(nav)-1)
	for i := 1; i < len(nav); i++ {
		r = append(r, nav[i]/nav[i-1]-1)
	}
	return r
}

func drawdown(nav []float64) []float64 {
	dd := make([]float64, len(nav))
	peak := nav[0]
	for i, v := range nav {
		peak = math.Max(peak, v)
		dd[i] = v/peak - 1
	}
	return dd
}

func stats(nav, benchmark, turnover []float64) Stats {
	result := perf.Analyze(nav, benchmark, perf.Config{Turnover: turnover})
	return Stats{TotalRet: nav[len(nav)-1]/nav[0] - 1, CAGR: result.CAGR, Vol: result.Vol, MaxDD: result.MaxDD, Sharpe: result.Sharpe, Ratios: result.Ratios}
}

func years(cal []string, nav, bench []float64) []Year {
	var out []Year
	startIdx := 0
	for i := 1; i <= len(cal); i++ {
		if i < len(cal) && cal[i][:4] == cal[startIdx][:4] {
			continue
		}
		// 年度收益：上一年末（或区间起点）到本年最后一个交易日
		base := max(startIdx-1, 0)
		y := Year{Year: cal[startIdx][:4], Ret: nav[i-1]/nav[base] - 1}
		if base == 0 && startIdx == 0 && cal[0][5:] > "01-10" {
			y.Year += "（不完整）"
		}
		if i == len(cal) && cal[i-1][5:] < "12-20" {
			y.Year += "（不完整）"
		}
		if bench != nil {
			y.Bench = ptr(bench[i-1]/bench[base] - 1)
			y.Excess = ptr(y.Ret - *y.Bench)
		}
		out = append(out, y)
		startIdx = i
	}
	return out
}

func mean(x []float64) float64 {
	if len(x) == 0 {
		return 0
	}
	s := 0.0
	for _, v := range x {
		s += v
	}
	return s / float64(len(x))
}

func variance(x []float64) float64 { return covariance(x, x) }

func covariance(x, y []float64) float64 {
	if len(x) < 2 {
		return 0
	}
	mx, my := mean(x), mean(y)
	s := 0.0
	for i := range x {
		s += (x[i] - mx) * (y[i] - my)
	}
	return s / float64(len(x)-1)
}

func pearson(x, y []float64) float64 {
	vx, vy := variance(x), variance(y)
	if vx == 0 || vy == 0 {
		return math.NaN()
	}
	return covariance(x, y) / math.Sqrt(vx*vy)
}

func ptr(x float64) *float64 {
	if math.IsNaN(x) || math.IsInf(x, 0) {
		return nil
	}
	return &x
}

// HFQ 由不复权收盘价与除权乘数链式计算后复权价：hfq_t = hfq_{t-1} × close_t × mult_t / close_{t-1}，首日为 close。
func HFQ(dates []string, close, mult []float64) map[string]float64 {
	out := make(map[string]float64, len(dates))
	var h float64
	for i := range dates {
		if i == 0 {
			h = close[0]
		} else {
			h = h * close[i] * mult[i] / close[i-1]
		}
		out[dates[i]] = h
	}
	return out
}

func shouldRebalance(mode, prevD, curD string, units []float64, px [][]float64, targetW []float64, i int, val float64) bool {
	switch mode {
	case "monthly":
		return prevD[:7] != curD[:7]
	case "quarterly":
		return prevD[:4] != curD[:4] || quarterOf(prevD) != quarterOf(curD)
	case "yearly":
		return prevD[:4] != curD[:4]
	case "threshold":
		for k := range units {
			w := units[k] * px[k][i] / val
			if math.Abs(w-targetW[k]) >= 0.05 {
				return true
			}
		}
	}
	return false
}

func quarterOf(d string) int {
	if len(d) < 7 {
		return 0
	}
	m := int(d[5]-'0')*10 + int(d[6]-'0')
	return (m - 1) / 3
}

// simulateDCA 每月首个交易日定投固定金额，对比组合与基准的期末市值与累计收益。
func simulateDCA(cal []string, nav, bench []float64, monthly float64, canTrade func(string) bool) *DCASummary {
	var pfUnits, bmUnits, pending float64
	months := 0
	lastYM := ""
	for i, d := range cal {
		ym := d[:7]
		if ym != lastYM && nav[i] > 0 {
			pending += monthly
			if bench != nil {
				bmUnits += monthly / bench[i]
			}
			months++
			lastYM = ym
		}
		// 每月照常入金，停牌期间保留现金，复牌后按当天组合净值一次买入。
		if pending > 0 && canTrade(d) && nav[i] > 0 {
			pfUnits += pending / nav[i]
			pending = 0
		}
	}
	if months == 0 {
		return nil
	}
	invested := float64(months) * monthly
	finalVal := pending + pfUnits*nav[len(nav)-1]
	out := &DCASummary{
		Monthly:    monthly,
		Months:     months,
		Invested:   math.Round(invested*100) / 100,
		FinalValue: math.Round(finalVal*100) / 100,
		TotalRet:   finalVal/invested - 1,
	}
	if bench != nil {
		benchVal := bmUnits * bench[len(bench)-1]
		out.BenchValue = ptr(math.Round(benchVal*100) / 100)
		out.BenchRet = ptr(benchVal/invested - 1)
	}
	return out
}
