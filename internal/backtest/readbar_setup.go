package backtest

// 五因子“设置”回测（工作包第 3 步）：分数上穿阈值、且行情不是下降趋势 / 高波动的那根日 K 收盘后发出信号，
// 按 A 股规则模拟只做多的一笔交易，用来判断 readbar 五因子评分能不能作为信号上线。
//
// 口径（全部点时，无未来函数）：
//   - 信号：readbar.Series 第 i 根的分数 ≥ 阈值且第 i−1 根 < 阈值，两根分数都完整，第 i 根行情状态不是 TREND_DOWN / HIGH_VOLATILITY。
//   - 入场：T+1，下一根日 K 开盘价买入（加滑点）；开盘就在涨停价（含一字涨停）买不进，记一次“涨停买不进”；
//     下一根缺开高低或停牌超过 10 个自然日的放弃。
//   - 价位：按风险地图，R = ATRMult × 信号棒 ATR；止损 = 入场 − R，目标 1 = 入场 + T1R×R，目标 2 = 入场 + T2R×R。
//   - 离场（从入场次日起，T+1）：每根先查止损（同一根同时碰到止损和目标按止损算，偏保守）；跳空低开到止损下方按开盘价；
//     全天封在跌停（最高价不高于跌停价）卖不出，顺延；目标价跳空高开按开盘价。默认一半在目标 1 了结、
//     其余在目标 2 / 止损 / 持有满 MaxHold 根后收盘离场；也可全部在目标 1 或目标 2 离场（敏感性检查）。
//   - 费用：买卖各收佣金（默认万 2.5）与滑点（默认万 5），卖出收印花税（2008-04-24 前 0.3%，此后 0.1%，2023-08-28 起 0.05%）。
//     美股（方案 U3）：佣金传负数表示 0，SellTax 换成卖出监管费率，SameDayExit 从入场当天起检查止损与目标（当天可卖）。
//   - 随机入场基线：在同一批股票、同样的行情状态过滤下按固定概率随机抽日子，用同一套入场与离场规则。
//   - 默认每次上穿都算一笔（与看盘页 readbar.Series 的 Setup 口径一致，它不记仓位）。SkipWhileOpen 时，同一只股票上一笔
//     还没离场的新设置忽略（参考规格“与仍开着的跟踪单同向的设置会被忽略”），随机入场同样处理；离场当天收盘出现的设置可以重新入场。
//   - 期末还没离场（数据不够 MaxHold 根）的交易不计入统计。

import (
	"math"
	"math/rand"
	"sort"
	"time"

	"market-thermometer/internal/indicator/readbar"
)

// SetupExit 是离场方式。
const (
	SetupExitSplit = "split" // 一半目标 1，其余目标 2 / 止损 / 超时
	SetupExitT1    = "t1"    // 全部在目标 1 / 止损 / 超时
	SetupExitT2    = "t2"    // 全部在目标 2 / 止损 / 超时
)

// SetupOptions 是回测参数（零值用默认）。
type SetupOptions struct {
	Thresholds []int   // 阈值，默认 [70]；多个时做小范围稳健性检查
	ATRMult    float64 // 1.5
	T1R, T2R   float64 // 1.5 / 3
	MaxHold    int     // 持有满多少根后收盘离场，默认 20
	Exit       string  // split | t1 | t2
	Commission float64 // 单边佣金率，默认 0.00025；负数表示 0
	Slippage   float64 // 单边滑点，默认 0.0005；负数表示 0
	RandomP    float64 // 每个合格日子被抽为随机入场的概率，默认 0.004；≤0 不抽
	NoStampTax bool    // 不收印花税（只用于单测核对价位）
	// SellTax 返回某天卖出时按成交金额收的税费率；nil 时用 A 股印花税（StampTax）。美股传卖出监管费率。
	SellTax func(date string) float64
	// SameDayExit：入场当天就可以卖（美股）。从入场那根起检查止损与目标；false 时按 A 股 T+1 从次日起。
	SameDayExit bool
	// SkipWhileOpen：同一只股票上一笔没离场时忽略新的设置（随机入场同样处理）。
	SkipWhileOpen bool
}

func (o SetupOptions) norm() SetupOptions {
	if len(o.Thresholds) == 0 {
		o.Thresholds = []int{70}
	}
	if o.ATRMult <= 0 {
		o.ATRMult = 1.5
	}
	if o.T1R <= 0 {
		o.T1R = 1.5
	}
	if o.T2R <= 0 {
		o.T2R = 3
	}
	if o.MaxHold <= 0 {
		o.MaxHold = 20
	}
	if o.Exit == "" {
		o.Exit = SetupExitSplit
	}
	if o.Commission < 0 {
		o.Commission = 0
	} else if o.Commission == 0 {
		o.Commission = 0.00025
	}
	if o.Slippage < 0 {
		o.Slippage = 0
	} else if o.Slippage == 0 {
		o.Slippage = 0.0005
	}
	if o.RandomP == 0 {
		o.RandomP = 0.004
	}
	return o
}

// SetupTrade 是一笔模拟交易。
type SetupTrade struct {
	Code      string  `json:"code"`
	Threshold int     `json:"threshold,omitempty"` // 0 = 随机入场
	Signal    string  `json:"signal"`              // 信号日
	Entry     string  `json:"entry"`
	Exit      string  `json:"exit"`
	Regime    string  `json:"regime"`
	Score     int     `json:"score"`
	EntryPx   float64 `json:"entryPx"` // 前复权价（含滑点）
	RiskPct   float64 `json:"riskPct"` // R / 入场价
	RetPct    float64 `json:"retPct"`  // 扣费后收益率，%
	RetR      float64 `json:"retR"`    // 扣费后收益，以 R 计
	Outcome   string  `json:"outcome"` // stop | t1_stop | t1_t2 | t2 | t1 | timeout | t1_timeout
	Hold      int     `json:"hold"`    // 持有根数
	Random    bool    `json:"random,omitempty"`
}

// SetupSimResult 是一只股票的模拟结果。
type SetupSimResult struct {
	Trades       []SetupTrade
	Random       []SetupTrade
	LimitBlocked map[int]int // 阈值 → 涨停买不进次数
	FirstDate    string      // 分数完整的第一天
	LastDate     string
}

// StampTax 返回卖出印花税率。
func StampTax(date string) float64 {
	switch {
	case date < "2008-04-24":
		return 0.003
	case date < "2023-08-28":
		return 0.001
	default:
		return 0.0005
	}
}

func regimeOK(r string) bool {
	return r != "" && r != readbar.RegimeTrendDown && r != readbar.RegimeHighVol
}

// SimulateSetups 对一只股票逐根找信号并模拟交易。bars 与 pts 须一一对应（readbar.Adjust + readbar.Series）。
func SimulateSetups(code string, bars []readbar.Bar, pts []readbar.Point, opt SetupOptions, rng *rand.Rand) SetupSimResult {
	o := opt.norm()
	res := SetupSimResult{LimitBlocked: map[int]int{}}
	n := min(len(bars), len(pts))
	busy := map[int]int{} // 阈值 → 上一笔离场的 K 线下标（还没离场为 n）
	randomBusy := 0
	for i := 1; i < n; i++ {
		cur, prev := pts[i].Score, pts[i-1].Score
		if cur.Complete {
			if res.FirstDate == "" {
				res.FirstDate = bars[i].Date
			}
			res.LastDate = bars[i].Date
		}
		if !cur.Complete || !regimeOK(pts[i].Regime) {
			continue
		}
		for _, th := range o.Thresholds {
			if !prev.Complete || cur.Total < th || prev.Total >= th || (o.SkipWhileOpen && i < busy[th]) {
				continue
			}
			tr, exitIdx, blocked, ok := simulateOne(code, bars, pts, i, o)
			if blocked {
				res.LimitBlocked[th]++
			}
			if exitIdx > 0 {
				busy[th] = exitIdx
			}
			if ok {
				tr.Threshold = th
				res.Trades = append(res.Trades, tr)
			}
		}
		if rng != nil && o.RandomP > 0 && rng.Float64() < o.RandomP && !(o.SkipWhileOpen && i < randomBusy) {
			tr, exitIdx, _, ok := simulateOne(code, bars, pts, i, o)
			if exitIdx > 0 {
				randomBusy = exitIdx
			}
			if ok {
				tr.Random = true
				res.Random = append(res.Random, tr)
			}
		}
	}
	return res
}

func dayGap(a, b string) int {
	ta, err1 := time.Parse(time.DateOnly, a)
	tb, err2 := time.Parse(time.DateOnly, b)
	if err1 != nil || err2 != nil {
		return 0
	}
	return int(tb.Sub(ta).Hours() / 24)
}

// simulateOne 模拟第 i 根收盘发出信号的一笔交易。返回交易、离场 K 线下标（入场了但期末还没离场为 len(bars)，
// 没有入场为 0）、是否因涨停买不进、是否形成了一笔已完成的交易。
func simulateOne(code string, bars []readbar.Bar, pts []readbar.Point, i int, o SetupOptions) (SetupTrade, int, bool, bool) {
	tr := SetupTrade{Code: code, Signal: bars[i].Date, Regime: pts[i].Regime, Score: pts[i].Score.Total}
	j := i + 1
	if j >= len(bars) || pts[i].Ind.ATR == nil {
		return tr, 0, false, false
	}
	eb := bars[j]
	if !(eb.Open > 0 && eb.High > 0 && eb.Low > 0) || dayGap(bars[i].Date, eb.Date) > 10 {
		return tr, 0, false, false
	}
	if eb.OpenLimitUp {
		return tr, 0, true, false
	}
	entry := eb.Open * (1 + o.Slippage)
	r := o.ATRMult * *pts[i].Ind.ATR
	if !(r > 0) || r >= entry {
		return tr, 0, false, false
	}
	exitIdx := len(bars)
	stop, t1, t2 := entry-r, entry+o.T1R*r, entry+o.T2R*r
	tr.Entry, tr.EntryPx, tr.RiskPct = eb.Date, entry, r/entry*100
	remaining := 1.0
	proceeds := 0.0 // 卖出所得（未扣费），按 1 股计
	fees := 0.0
	hitT1 := false
	sell := func(frac, px float64, date string) {
		px *= 1 - o.Slippage
		v := frac * px
		proceeds += v
		tax := 0.0
		switch {
		case o.NoStampTax:
		case o.SellTax != nil:
			tax = o.SellTax(date)
		default:
			tax = StampTax(date)
		}
		fees += v * (o.Commission + tax)
		remaining -= frac
	}
	first := j + 1
	if o.SameDayExit {
		first = j
	}
	for k := first; k < len(bars); k++ {
		b := bars[k]
		op, hi, lo, cl := b.Open, b.High, b.Low, b.Close
		if !(op > 0 && hi > 0 && lo > 0) {
			op, hi, lo = cl, cl, cl
		}
		tr.Hold = k - j
		if b.LockedLimitDown {
			continue // 全天封在跌停，卖不出
		}
		if lo <= stop {
			sell(remaining, math.Min(op, stop), b.Date)
			tr.Outcome = "stop"
			if hitT1 {
				tr.Outcome = "t1_stop"
			}
			tr.Exit, exitIdx = b.Date, k
			break
		}
		if o.Exit != SetupExitT2 && !hitT1 && hi >= t1 {
			frac := 0.5
			if o.Exit == SetupExitT1 {
				frac = remaining
			}
			sell(frac, math.Max(op, t1), b.Date)
			hitT1 = true
			if remaining <= 1e-9 {
				tr.Outcome, tr.Exit, exitIdx = "t1", b.Date, k
				break
			}
		}
		if hi >= t2 && remaining > 1e-9 && (o.Exit != SetupExitT1) {
			sell(remaining, math.Max(op, t2), b.Date)
			tr.Outcome, tr.Exit, exitIdx = "t2", b.Date, k
			if hitT1 {
				tr.Outcome = "t1_t2"
			}
			break
		}
		if k-j >= o.MaxHold {
			sell(remaining, cl, b.Date)
			tr.Outcome, tr.Exit, exitIdx = "timeout", b.Date, k
			if hitT1 {
				tr.Outcome = "t1_timeout"
			}
			break
		}
	}
	if tr.Exit == "" {
		return tr, exitIdx, false, false // 期末还没离场
	}
	cost := entry * (1 + o.Commission)
	tr.RetPct = ((proceeds-fees)/cost - 1) * 100
	tr.RetR = tr.RetPct / tr.RiskPct
	return tr, exitIdx, false, true
}

// SetupStats 是一组交易的统计。
type SetupStats struct {
	Trades       int     `json:"trades"`
	WinRate      float64 `json:"winRate"` // %
	AvgR         float64 `json:"avgR"`
	MedianR      float64 `json:"medianR"`
	StdR         float64 `json:"stdR"`
	AvgPct       float64 `json:"avgPct"`
	MedianPct    float64 `json:"medianPct"`
	SumR         float64 `json:"sumR"`
	MaxDDR       float64 `json:"maxDDR"` // 按离场日顺序累加 R 的最大回撤（R）
	ProfitFactor float64 `json:"profitFactor"`
	AvgHold      float64 `json:"avgHold"`
	// 月度等权组合：每个离场月份取当月全部交易的平均收益复利，近似“每个信号等额参与、满仓滚动”的组合。
	PortCAGR  float64 `json:"portCagr"`  // 年化，%
	PortMaxDD float64 `json:"portMaxDD"` // 最大回撤，%
}

// SummarizeSetups 统计一组交易。
func SummarizeSetups(trades []SetupTrade) SetupStats {
	s := SetupStats{Trades: len(trades)}
	if len(trades) == 0 {
		return s
	}
	rs := make([]float64, len(trades))
	ps := make([]float64, len(trades))
	wins, gain, loss, hold := 0, 0.0, 0.0, 0
	for i, t := range trades {
		rs[i], ps[i] = t.RetR, t.RetPct
		s.SumR += t.RetR
		s.AvgPct += t.RetPct
		hold += t.Hold
		if t.RetPct > 0 {
			wins++
			gain += t.RetR
		} else {
			loss -= t.RetR
		}
	}
	nf := float64(len(trades))
	s.AvgR, s.AvgPct, s.AvgHold = s.SumR/nf, s.AvgPct/nf, float64(hold)/nf
	s.WinRate = float64(wins) / nf * 100
	if loss > 0 {
		s.ProfitFactor = gain / loss
	}
	var ss float64
	for _, r := range rs {
		ss += (r - s.AvgR) * (r - s.AvgR)
	}
	if len(rs) > 1 {
		s.StdR = math.Sqrt(ss / (nf - 1))
	}
	s.MedianR, s.MedianPct = setupMedian(rs), setupMedian(ps)
	sorted := append([]SetupTrade(nil), trades...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Exit < sorted[j].Exit })
	cum, peak := 0.0, 0.0
	for _, t := range sorted {
		cum += t.RetR
		peak = math.Max(peak, cum)
		s.MaxDDR = math.Max(s.MaxDDR, peak-cum)
	}
	s.PortCAGR, s.PortMaxDD = monthlyPortfolio(sorted)
	return s
}

// monthlyPortfolio 按离场月份等权复利（sorted 已按离场日升序）。没有交易的月份视为空仓。
func monthlyPortfolio(sorted []SetupTrade) (cagr, maxDD float64) {
	if len(sorted) == 0 || len(sorted[0].Exit) < 7 {
		return 0, 0
	}
	equity, peak := 1.0, 1.0
	month, sum, cnt := "", 0.0, 0
	flush := func() {
		if cnt > 0 {
			equity *= 1 + sum/float64(cnt)/100
			peak = math.Max(peak, equity)
			maxDD = math.Max(maxDD, 1-equity/peak)
		}
	}
	for _, t := range sorted {
		if m := t.Exit[:7]; m != month {
			flush()
			month, sum, cnt = m, 0, 0
		}
		sum += t.RetPct
		cnt++
	}
	flush()
	first, err1 := time.Parse("2006-01", sorted[0].Exit[:7])
	last, err2 := time.Parse("2006-01", sorted[len(sorted)-1].Exit[:7])
	if err1 == nil && err2 == nil {
		years := (last.Sub(first).Hours()/24 + 30) / 365.25
		if years > 0 && equity > 0 {
			cagr = (math.Pow(equity, 1/years) - 1) * 100
		}
	}
	return cagr, maxDD * 100
}

func setupMedian(xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	c := append([]float64(nil), xs...)
	sort.Float64s(c)
	m := len(c) / 2
	if len(c)%2 == 1 {
		return c[m]
	}
	return (c[m-1] + c[m]) / 2
}

// WelchT 是两组样本均值差的 Welch t 统计量（a − b）。
func WelchT(a, b SetupStats) float64 {
	if a.Trades < 2 || b.Trades < 2 {
		return 0
	}
	se := math.Sqrt(a.StdR*a.StdR/float64(a.Trades) + b.StdR*b.StdR/float64(b.Trades))
	if se == 0 {
		return 0
	}
	return (a.AvgR - b.AvgR) / se
}

// usualSplitRatios 是常见的拆股、缩股比例（新股数 / 旧股数，用于“漏了拆股记录”的检查）。
var usualSplitRatios = []float64{2, 3, 1.5, 4, 5, 10, 20, 1.0 / 2, 1.0 / 3, 2.0 / 3, 1.0 / 4, 1.0 / 5, 1.0 / 10, 1.0 / 20}

// SuspectSplits 找前复权之后仍像“漏了拆股记录”的跳变：某天收盘相对前一天收盘的比例落在常见拆股比例
// （1/2、1/3、2/3、1/4、1/5、1/10、1/20 及其倒数）的 2% 以内。返回这些日期（美股回测按事先写定的规则整只剔除）。
func SuspectSplits(bars []readbar.Bar) []string {
	var out []string
	for i := 1; i < len(bars); i++ {
		prev, cur := bars[i-1].Close, bars[i].Close
		if !(prev > 0 && cur > 0) {
			continue
		}
		x := cur / prev
		for _, r := range usualSplitRatios {
			if math.Abs(x/r-1) <= 0.02 {
				out = append(out, bars[i].Date)
				break
			}
		}
	}
	return out
}
