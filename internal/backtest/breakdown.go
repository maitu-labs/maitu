package backtest

import (
	"math"
	"sort"
)

// v4 P12：回测收益拆解（方案 7.6“这段收益主要来自哪几年 / 哪几次调仓”）。纯函数，只读回测输出。
// 规则版拆解和 AI 解释用同一份结果：页面直接展示，AI 事实包（internal/web/insight_strategy.go）按它组事实。

// YearReturn 是某个自然年的收益；区间首末两年按区间内实际交易日计算。
type YearReturn struct {
	Year    string   `json:"year"`
	Ret     float64  `json:"ret"`
	Bench   *float64 `json:"bench"`
	Days    int      `json:"days"`
	Partial bool     `json:"partial"` // 区间首年或末年且交易日不满约一整年
}

// Rebalance 是一次调仓（目标仓位变化）以及之后持有到下一次调仓的表现。
type Rebalance struct {
	Date  string   `json:"date"`  // 调仓成交日
	Until string   `json:"until"` // 这段持有期的结束日（下一次调仓生效或区间末）
	From  float64  `json:"from"`  // 调整前仓位（0–1）
	To    float64  `json:"to"`    // 调整后仓位（0–1）
	Ret   float64  `json:"ret"`   // 这段持有期策略净值涨跌
	Bench *float64 `json:"bench"` // 同期基准涨跌
}

// Breakdown 是一个策略的收益拆解。
type Breakdown struct {
	BenchName  string       `json:"benchName,omitempty"`
	Years      []YearReturn `json:"years"`
	Rebalances int          `json:"rebalances"` // 区间内调仓次数（含首日建仓）
	Top        []Rebalance  `json:"top"`        // 贡献最大的（这段收益为正）最多 3 次，按收益从高到低
	Worst      *Rebalance   `json:"worst"`      // 拖累最大的一次（这段收益为负），没有则为 nil
}

// 交易日少于这个数的首末年标“不满一年”。
const fullYearDays = 220

// minStep：目标仓位相对上一次调仓变动不到 5 个百分点不算调仓（分层持仓的仓位随温度每天微调，逐日都算会切出上千段）；
// 从空仓建仓、清仓到空仓总算调仓。posEps 是浮点误差。
const (
	minStep = 0.05
	posEps  = 1e-6
)

// Decompose 把策略净值按年拆收益，并找出贡献最大的 3 次调仓与拖累最大的 1 次。
// position 为已成交目标，按生效日期与净值对齐。bench 与 dates 不等长时不给同期基准。
func Decompose(dates []string, equity, position, bench []float64) Breakdown {
	out := Breakdown{Years: []YearReturn{}, Top: []Rebalance{}}
	n := len(dates)
	if n == 0 || len(equity) != n {
		return out
	}
	if len(bench) != n {
		bench = nil
	}

	ratio := func(xs []float64, a, b int) (float64, bool) {
		if xs == nil || a < 0 || b >= len(xs) || !(xs[a] > 0) || math.IsNaN(xs[b]) || math.IsInf(xs[b], 0) {
			return 0, false
		}
		return xs[b]/xs[a] - 1, true
	}

	// 按年：每年的起点是上一年最后一个交易日（首年是区间第一天）。
	year := func(i int) string {
		if len(dates[i]) < 4 {
			return ""
		}
		return dates[i][:4]
	}
	start := 0
	for i := 0; i < n; i++ {
		if i+1 < n && year(i+1) == year(i) {
			continue
		}
		if year(i) == "" {
			start = i
			continue
		}
		if ret, ok := ratio(equity, start, i); ok {
			y := YearReturn{Year: dates[i][:4], Ret: ret, Days: i - start}
			if start == 0 {
				y.Days = i + 1
			}
			if b, ok := ratio(bench, start, i); ok {
				y.Bench = &b
			}
			y.Partial = (start == 0 || i == n-1) && y.Days < fullYearDays
			out.Years = append(out.Years, y)
		}
		start = i
	}

	// 调仓：目标仓位变化的交易日（首日从空仓建仓也算）。
	if len(position) != n {
		return out
	}
	var changes []int
	last := 0.0 // 上一次调仓后的目标仓位
	from := make([]float64, 0)
	for i := 0; i < n; i++ {
		p := position[i]
		d := math.Abs(p - last)
		if d >= minStep-posEps || (d > posEps && (p <= posEps || last <= posEps)) {
			changes = append(changes, i)
			from = append(from, last)
			last = p
		}
	}
	out.Rebalances = len(changes)
	segs := make([]Rebalance, 0, len(changes))
	for k, i := range changes {
		next := n - 1
		if k+1 < len(changes) {
			next = changes[k+1]
		}
		a, b := i, next
		if b <= a {
			continue
		}
		ret, ok := ratio(equity, a, b)
		if !ok {
			continue
		}
		seg := Rebalance{Date: dates[i], Until: dates[b], From: from[k], To: position[i], Ret: ret}
		if r, ok := ratio(bench, a, b); ok {
			seg.Bench = &r
		}
		segs = append(segs, seg)
	}
	sort.SliceStable(segs, func(x, y int) bool { return segs[x].Ret > segs[y].Ret })
	for _, s := range segs {
		if s.Ret <= 0 || len(out.Top) == 3 {
			break
		}
		out.Top = append(out.Top, s)
	}
	if len(segs) > 0 && segs[len(segs)-1].Ret < 0 {
		w := segs[len(segs)-1]
		out.Worst = &w
	}
	return out
}
