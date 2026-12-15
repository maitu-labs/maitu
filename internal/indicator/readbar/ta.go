package readbar

import "math"

// 本文件是读盘用到的技术指标，口径对齐 TradingView Pine 内置函数（ta.ema / ta.rma / ta.dmi / ta.percentrank），
// 便于和参考规格逐项核对。全部逐根计算、只用当根及以前的数据；暖机不足或输入缺失时输出 NaN。

var nan = math.NaN()

func ok(x float64) bool { return !math.IsNaN(x) && !math.IsInf(x, 0) }

// emaSMA 是 Pine 的 ta.ema：前 n 个有效值的简单平均作种子，之后 alpha = 2/(n+1)。
// 遇到缺失值重新暖机（缺失通常只出现在序列开头）。
func emaSMA(xs []float64, n int) []float64 {
	return smoothed(xs, n, 2/float64(n+1))
}

// rma 是 Pine 的 ta.rma（Wilder 平滑）：前 n 个有效值的简单平均作种子，之后 alpha = 1/n。
func rma(xs []float64, n int) []float64 {
	return smoothed(xs, n, 1/float64(n))
}

func smoothed(xs []float64, n int, alpha float64) []float64 {
	out := make([]float64, len(xs))
	var prev, sum float64
	seen := 0
	for i, x := range xs {
		out[i] = nan
		if n <= 0 {
			continue
		}
		if !ok(x) {
			seen, sum = 0, 0
			continue
		}
		if seen < n {
			seen++
			sum += x
			if seen < n {
				continue
			}
			prev = sum / float64(n)
		} else {
			prev = alpha*x + (1-alpha)*prev
		}
		out[i] = prev
	}
	return out
}

// sma 是简单移动平均；窗口内有任一缺失则为 NaN。
func sma(xs []float64, n int) []float64 {
	out := make([]float64, len(xs))
	for i := range xs {
		out[i] = nan
		if n <= 0 || i+1 < n {
			continue
		}
		sum := 0.0
		good := true
		for _, v := range xs[i+1-n : i+1] {
			if !ok(v) {
				good = false
				break
			}
			sum += v
		}
		if good {
			out[i] = sum / float64(n)
		}
	}
	return out
}

// trueRange 是真实波幅：首根为 high − low，之后取 high − low、|high − 前收|、|low − 前收| 的最大值。
func trueRange(high, low, close []float64) []float64 {
	out := make([]float64, len(close))
	for i := range close {
		out[i] = nan
		if !ok(high[i]) || !ok(low[i]) {
			continue
		}
		tr := high[i] - low[i]
		if i > 0 && ok(close[i-1]) {
			tr = math.Max(tr, math.Max(math.Abs(high[i]-close[i-1]), math.Abs(low[i]-close[i-1])))
		}
		out[i] = tr
	}
	return out
}

// dmi 是 Pine 的 ta.dmi(n, n)：返回 DI+、DI−、ADX。
func dmi(high, low, close []float64, n int) (plus, minus, adx []float64) {
	m := len(close)
	plusDM, minusDM := make([]float64, m), make([]float64, m)
	for i := range close {
		plusDM[i], minusDM[i] = nan, nan
		if i == 0 || !ok(high[i]) || !ok(low[i]) || !ok(high[i-1]) || !ok(low[i-1]) {
			continue
		}
		up, down := high[i]-high[i-1], low[i-1]-low[i]
		plusDM[i], minusDM[i] = 0, 0
		if up > down && up > 0 {
			plusDM[i] = up
		}
		if down > up && down > 0 {
			minusDM[i] = down
		}
	}
	tr := trueRange(high, low, close)
	tr[0] = nan // 与 DM 对齐：从第二根开始
	trur := rma(tr, n)
	sp, sm := rma(plusDM, n), rma(minusDM, n)
	plus, minus = make([]float64, m), make([]float64, m)
	dx := make([]float64, m)
	for i := range close {
		plus[i], minus[i], dx[i] = nan, nan, nan
		if !ok(trur[i]) || !ok(sp[i]) || !ok(sm[i]) || trur[i] <= 0 {
			continue
		}
		plus[i] = 100 * sp[i] / trur[i]
		minus[i] = 100 * sm[i] / trur[i]
		sum := plus[i] + minus[i]
		if sum == 0 {
			sum = 1
		}
		dx[i] = math.Abs(plus[i]-minus[i]) / sum
	}
	adx = rma(dx, n)
	for i := range adx {
		if ok(adx[i]) {
			adx[i] *= 100
		}
	}
	return plus, minus, adx
}

// percentRank 是 Pine 的 ta.percentrank(src, n)：前 n 根里小于等于当前值的比例（0–100）。
// 需要当前值和前 n 根全部有效。
func percentRank(xs []float64, n int) []float64 {
	out := make([]float64, len(xs))
	for i := range xs {
		out[i] = nan
		if n <= 0 || i < n || !ok(xs[i]) {
			continue
		}
		cnt := 0
		good := true
		for k := i - n; k < i; k++ {
			if !ok(xs[k]) {
				good = false
				break
			}
			if xs[k] <= xs[i] {
				cnt++
			}
		}
		if good {
			out[i] = float64(cnt) / float64(n) * 100
		}
	}
	return out
}

// rsi 是 Wilder RSI（Pine 的 ta.rsi）：涨跌幅各自 rma 平滑。
func rsi(close []float64, n int) []float64 {
	m := len(close)
	gain, loss := make([]float64, m), make([]float64, m)
	for i := range close {
		gain[i], loss[i] = nan, nan
		if i == 0 || !ok(close[i]) || !ok(close[i-1]) {
			continue
		}
		ch := close[i] - close[i-1]
		gain[i], loss[i] = math.Max(ch, 0), math.Max(-ch, 0)
	}
	g, l := rma(gain, n), rma(loss, n)
	out := make([]float64, m)
	for i := range out {
		out[i] = nan
		if !ok(g[i]) || !ok(l[i]) {
			continue
		}
		switch {
		case l[i] == 0 && g[i] == 0:
			out[i] = 50
		case l[i] == 0:
			out[i] = 100
		default:
			out[i] = 100 - 100/(1+g[i]/l[i])
		}
	}
	return out
}

// macdHist 是 Pine 的 ta.macd(close, 12, 26, 9) 的柱子（MACD 线 − 信号线）。
func macdHist(close []float64) []float64 {
	fast, slow := emaSMA(close, 12), emaSMA(close, 26)
	line := make([]float64, len(close))
	for i := range close {
		line[i] = nan
		if ok(fast[i]) && ok(slow[i]) {
			line[i] = fast[i] - slow[i]
		}
	}
	signal := emaSMA(line, 9)
	out := make([]float64, len(close))
	for i := range close {
		out[i] = nan
		if ok(line[i]) && ok(signal[i]) {
			out[i] = line[i] - signal[i]
		}
	}
	return out
}
