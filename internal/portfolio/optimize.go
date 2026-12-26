package portfolio

import (
	"fmt"
	"math"

	"market-thermometer/internal/perf"
	"math/rand"
	"sort"
)

type FrontierPoint struct {
	Vol    float64  `json:"vol"`
	Ret    float64  `json:"ret"`
	Sharpe *float64 `json:"sharpe"`
}

type Allocation struct {
	Method           string             `json:"method"`
	Weights          map[string]float64 `json:"weights"`
	RiskContribution map[string]float64 `json:"riskContribution"`
	FrontierPoint
}

type AllocationAnalysis struct {
	From        string          `json:"from,omitempty"`
	To          string          `json:"to,omitempty"`
	Samples     int             `json:"samples"`
	Assets      []Asset         `json:"assets"`
	Missing     []string        `json:"missing"`
	Corr        [][]*float64    `json:"corr"`
	Allocations []Allocation    `json:"allocations"`
	Cloud       []FrontierPoint `json:"cloud"`
	Frontier    []FrontierPoint `json:"frontier"`
	Note        string          `json:"note,omitempty"`
}

type AdvancedOutput struct {
	Allocation AllocationAnalysis `json:"allocation"`
	Stress     []StressWindow     `json:"stress"`
}

type pricePanel struct {
	assets  []Asset
	missing []string
	dates   []string
	prices  [][]float64 // 按标的排列，与 dates 逐日对齐
	bench   []float64
}

func validPrice(value float64) bool { return value > 0 && !math.IsInf(value, 0) }

func sharedPrices(in Input) pricePanel {
	p := pricePanel{assets: []Asset{}, missing: []string{}}
	for _, asset := range in.Assets {
		found := false
		for _, date := range in.Calendar {
			if validPrice(asset.Prices[date]) {
				found = true
				break
			}
		}
		if found {
			p.assets = append(p.assets, asset)
		} else {
			p.missing = append(p.missing, asset.Key)
		}
	}
	p.prices = make([][]float64, len(p.assets))
	if len(p.assets) == 0 {
		return p
	}
dates:
	for _, date := range in.Calendar {
		base := in.Bench[date]
		for _, asset := range p.assets {
			if !validPrice(asset.Prices[date]) {
				continue dates
			}
		}
		p.dates, p.bench = append(p.dates, date), append(p.bench, base)
		for i, asset := range p.assets {
			p.prices[i] = append(p.prices[i], asset.Prices[date])
		}
	}
	return p
}

// AnalyzeAdvanced uses only shared, observed closing prices for both risk estimation and stress tests.
func AnalyzeAdvanced(in Input, cap float64) (AdvancedOutput, error) {
	p := sharedPrices(in)
	if math.IsNaN(cap) || cap <= 0 || cap > 1 {
		return AdvancedOutput{}, fmt.Errorf("单资产权重上限须大于 0 且不超过 100%%")
	}
	if len(p.assets) > 0 && cap*float64(len(p.assets)) < 1-1e-10 {
		return AdvancedOutput{}, fmt.Errorf("%d 只有数据的资产无法在该上限下合计达到 100%%", len(p.assets))
	}
	return AdvancedOutput{Allocation: optimize(p, in.Start, cap), Stress: testStress(p)}, nil
}

func optimize(p pricePanel, start string, cap float64) AllocationAnalysis {
	out := AllocationAnalysis{Assets: p.assets, Missing: p.missing}
	first := sort.SearchStrings(p.dates, start)
	if len(p.dates)-first < 3 || len(p.assets) == 0 {
		out.Note = "优化至少需要 3 个共同交易日的收盘价"
		return out
	}
	out.From, out.To, out.Samples = p.dates[first], p.dates[len(p.dates)-1], len(p.dates)-first-1
	n := len(p.assets)
	mu, daily := make([]float64, n), make([][]float64, n)
	for i, px := range p.prices {
		daily[i] = returns(px[first:])
		mu[i] = perf.CNPeriods * mean(daily[i])
	}
	cov := make([][]float64, n)
	out.Corr = make([][]*float64, n)
	var largest float64
	for i := range n {
		cov[i] = make([]float64, n)
		out.Corr[i] = make([]*float64, n)
		for j := range i + 1 {
			cov[i][j] = perf.CNPeriods * covariance(daily[i], daily[j])
			cov[j][i] = cov[i][j]
			if i == j {
				largest = max(largest, cov[i][i])
				out.Corr[i][j] = new(1.0)
			} else {
				correlation := ptr(pearson(daily[i], daily[j]))
				out.Corr[i][j], out.Corr[j][i] = correlation, correlation
			}
		}
	}
	if largest <= 1e-16 {
		out.Note = "共同交易日缺少有效波动，无法估计风险权重"
		return out
	}
	shrinkCovariance(daily, cov)
	for i := range cov {
		cov[i][i] += largest * 1e-9 // 极小对角修正用于稳定共线资产的求解。
	}
	initial := make([]float64, n)
	inverseVol := make([]float64, n)
	for i := range n {
		initial[i] = 1 / float64(n)
		inverseVol[i] = 1 / math.Sqrt(cov[i][i])
	}
	normalizeWeights(inverseVol)
	parity := riskParity(cov, inverseVol)
	projectRiskWeights(inverseVol, inverseVol, cap)
	projectRiskWeights(parity, parity, cap)
	minimum := optimizeWeighted(mu, cov, cap, initial, false)
	maximum := optimizeWeighted(mu, cov, cap, minimum, true)
	cloud, sampledBest := sampleFrontier(mu, cov, cap)
	sampledBest = optimizeWeighted(mu, cov, cap, sampledBest, true)
	if *point(mu, cov, sampledBest).Sharpe > *point(mu, cov, maximum).Sharpe {
		maximum = sampledBest
	}
	for _, option := range []struct {
		method string
		w      []float64
	}{{"inverse_vol", inverseVol}, {"risk_parity", parity}, {"min_variance", minimum}, {"max_sharpe", maximum}} {
		out.Allocations = append(out.Allocations, allocation(p.assets, option.method, option.w, mu, cov))
	}
	out.Cloud = cloud
	out.Frontier = efficientFrontier(out.Cloud, point(mu, cov, minimum), point(mu, cov, maximum))
	return out
}

// shrinkCovariance 用 Ledoit–Wolf 强度将样本协方差收缩到等方差的对角矩阵。
func shrinkCovariance(daily, cov [][]float64) {
	assets, samples := len(daily), len(daily[0])
	populationScale := float64(samples-1) / float64(samples)
	var average, normSquared float64
	for i, row := range cov {
		for j := range row {
			row[j] *= populationScale
			normSquared += row[j] * row[j]
		}
		average += row[i]
	}
	average /= float64(assets)
	var targetDistance float64
	for i, row := range cov {
		for j, value := range row {
			if i == j {
				value -= average
			}
			targetDistance += value * value
		}
	}
	if targetDistance == 0 {
		return
	}
	var outerNormSquared float64
	centers := make([]float64, assets)
	for i, returns := range daily {
		centers[i] = mean(returns)
	}
	for t := range samples {
		var norm float64
		for i, returns := range daily {
			delta := returns[t] - centers[i]
			norm += perf.CNPeriods * delta * delta
		}
		outerNormSquared += norm * norm
	}
	variance := (outerNormSquared/float64(samples) - normSquared) / float64(samples)
	weight := min(1, max(0, variance/targetDistance))
	for i, row := range cov {
		for j := range row {
			row[j] *= 1 - weight
		}
		row[i] += weight * average
	}
}

func normalizeWeights(w []float64) {
	var total float64
	for _, v := range w {
		total += v
	}
	for i := range w {
		w[i] /= total
	}
}

func riskParity(cov [][]float64, seed []float64) []float64 {
	x := append([]float64(nil), seed...)
	target := 1 / float64(len(x))
	for range 750 {
		var change float64
		for i, row := range cov {
			cross := dot(row, x) - row[i]*x[i]
			root := math.Sqrt(cross*cross + 4*row[i]*target)
			next := (root - cross) / (2 * row[i])
			if cross > 0 {
				next = 2 * target / (root + cross)
			}
			change = max(change, math.Abs(next-x[i])/next)
			x[i] = next
		}
		if change < 1e-9 {
			break
		}
	}
	normalizeWeights(x)
	return x
}

func dot(a, b []float64) float64 {
	var total float64
	for i, v := range a {
		total += v * b[i]
	}
	return total
}

func quadratic(cov [][]float64, w []float64, product []float64) float64 {
	for i, row := range cov {
		product[i] = dot(row, w)
	}
	return max(0, dot(w, product))
}

// projectWeights projects onto the capped long-only simplex (sum = 1).
func projectWeights(raw, out []float64, cap float64) {
	lo, hi := raw[0]-cap, raw[0]
	for _, value := range raw {
		lo, hi = min(lo, value-cap), max(hi, value)
	}
	for range 55 {
		mid, sum := (lo+hi)/2, 0.0
		for _, value := range raw {
			sum += min(cap, max(0, value-mid))
		}
		if sum > 1 {
			lo = mid
		} else {
			hi = mid
		}
	}
	for i, value := range raw {
		out[i] = min(cap, max(0, value-(lo+hi)/2))
	}
}

// projectRiskWeights caps risk-derived weights while preserving the original
// proportions among assets that are still below the cap.
func projectRiskWeights(raw, out []float64, cap float64) {
	source := append([]float64(nil), raw...)
	for i := range out {
		out[i] = 0
	}
	active := make([]int, 0, len(source))
	for i, value := range source {
		if value > 0 {
			active = append(active, i)
		}
	}
	remaining := 1.0
	for len(active) > 0 && remaining > 1e-12 {
		var total float64
		for _, i := range active {
			total += source[i]
		}
		if total <= 0 {
			break
		}
		next := active[:0]
		capped := false
		for _, i := range active {
			weight := remaining * source[i] / total
			if weight > cap {
				out[i] += cap
				remaining -= cap
				capped = true
			} else {
				next = append(next, i)
			}
		}
		if !capped {
			for _, i := range next {
				out[i] += remaining * source[i] / total
			}
			remaining = 0
			break
		}
		active = next
	}
}

func optimizeWeighted(mu []float64, cov [][]float64, cap float64, seed []float64, sharpe bool) []float64 {
	n := len(seed)
	w, trial, raw, g, product := make([]float64, n), make([]float64, n), make([]float64, n), make([]float64, n), make([]float64, n)
	projectWeights(seed, w, cap)
	objective := func(weights []float64) float64 {
		v := quadratic(cov, weights, product)
		if sharpe {
			return (dot(weights, mu) - perf.DefaultRiskFree) / math.Sqrt(v)
		}
		return -v
	}
	for range 280 {
		current := objective(w)
		varW, reward := dot(w, product), dot(w, mu)-perf.DefaultRiskFree
		var scale float64
		for i := range n {
			g[i] = -2 * product[i]
			if sharpe {
				g[i] = (mu[i] - perf.DefaultRiskFree - reward*product[i]/varW) / math.Sqrt(varW)
			}
			scale = max(scale, math.Abs(g[i]))
		}
		if scale <= 1e-14 {
			break
		}
		improved := false
		for step := .5 / scale; step*scale > 1e-7; step *= .5 {
			for i := range n {
				raw[i] = w[i] + step*g[i]
			}
			projectWeights(raw, trial, cap)
			if objective(trial) > current+1e-12 {
				copy(w, trial)
				improved = true
				break
			}
		}
		if !improved {
			break
		}
	}
	return w
}

func point(mu []float64, cov [][]float64, w []float64) FrontierPoint {
	vol := math.Sqrt(quadratic(cov, w, make([]float64, len(w))))
	ret := dot(mu, w)
	return FrontierPoint{Vol: vol, Ret: ret, Sharpe: ptr((ret - perf.DefaultRiskFree) / vol)}
}

func allocation(assets []Asset, name string, w, mu []float64, cov [][]float64) Allocation {
	out := Allocation{Method: name, Weights: map[string]float64{}, RiskContribution: map[string]float64{}, FrontierPoint: point(mu, cov, w)}
	variance := out.Vol * out.Vol
	for i, asset := range assets {
		out.Weights[asset.Key] = w[i]
		out.RiskContribution[asset.Key] = w[i] * dot(cov[i], w) / variance
	}
	return out
}

func sampleFrontier(mu []float64, cov [][]float64, cap float64) ([]FrontierPoint, []float64) {
	rng := rand.New(rand.NewSource(6))
	x, w := make([]float64, len(mu)), make([]float64, len(mu))
	points := make([]FrontierPoint, 300)
	best := make([]float64, len(mu))
	var bestSharpe = math.Inf(-1)
	for i := range points {
		for k := range x {
			x[k] = rng.ExpFloat64()
		}
		normalizeWeights(x)
		projectWeights(x, w, cap)
		points[i] = point(mu, cov, w)
		if points[i].Sharpe != nil && *points[i].Sharpe > bestSharpe {
			bestSharpe = *points[i].Sharpe
			copy(best, w)
		}
	}
	return points, best
}

func efficientFrontier(points []FrontierPoint, solutions ...FrontierPoint) []FrontierPoint {
	all := append(append([]FrontierPoint(nil), points...), solutions...)
	sort.Slice(all, func(i, j int) bool {
		if all[i].Vol == all[j].Vol {
			return all[i].Ret > all[j].Ret
		}
		return all[i].Vol < all[j].Vol
	})
	var out []FrontierPoint
	var lastRet = math.Inf(-1)
	for _, p := range all {
		if p.Ret > lastRet+1e-12 {
			out = append(out, p)
			lastRet = p.Ret
		}
	}
	return out
}
