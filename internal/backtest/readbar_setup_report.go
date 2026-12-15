package backtest

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

// 五因子设置回测的汇总报告：样本内 / 样本外（按时间前 70% / 后 30%）、按年份与行情状态分组、随机入场基线、
// 沪深 300 持有、阈值与离场方式的小范围稳健性检查，以及是否达标。

// SetupVariant 是一组参数（阈值 + 离场方式）的结果。
type SetupVariant struct {
	Threshold int          `json:"threshold"`
	Exit      string       `json:"exit"`
	Trades    []SetupTrade `json:"-"`
	Random    []SetupTrade `json:"-"` // 同一离场方式的随机入场
	Blocked   int          `json:"blocked"`
}

// SetupGroup 是一组交易的统计与对照。
type SetupGroup struct {
	Name      string     `json:"name"`
	Stats     SetupStats `json:"stats"`
	Random    SetupStats `json:"random"`
	TVsRandom float64    `json:"tVsRandom"`
	// AvgExcessPct：每笔收益减去同一持有期沪深 300 涨跌的平均值（%）。
	AvgExcessPct float64 `json:"avgExcessPct"`
}

// BenchHold 是沪深 300 持有的结果。
type BenchHold struct {
	From      string  `json:"from"`
	To        string  `json:"to"`
	TotalPct  float64 `json:"totalPct"`
	CAGRPct   float64 `json:"cagrPct"`
	MaxDDPct  float64 `json:"maxDDPct"`
	Available bool    `json:"available"`
}

// SetupReport 是完整报告。
type SetupReport struct {
	Generated string         `json:"generated"`
	Stocks    int            `json:"stocks"`
	From      string         `json:"from"`
	To        string         `json:"to"`
	Cutoff    string         `json:"cutoff"` // 样本外从这天（含）开始
	Main      SetupVariantID `json:"main"`
	Overall   SetupGroup     `json:"overall"`
	InSample  SetupGroup     `json:"inSample"`
	OutSample SetupGroup     `json:"outSample"`
	ByYear    []SetupGroup   `json:"byYear"`
	ByRegime  []SetupGroup   `json:"byRegime"`
	Outcomes  map[string]int `json:"outcomes"`
	Blocked   int            `json:"blocked"` // 涨停买不进的信号数
	Robust    []SetupRobust  `json:"robust"`
	Bench     []BenchHold    `json:"bench"` // 全期、样本内、样本外
	Pass      bool           `json:"pass"`
	Checks    []SetupCheck   `json:"checks"`
}

// SetupVariantID 标识主方案。
type SetupVariantID struct {
	Threshold int    `json:"threshold"`
	Exit      string `json:"exit"`
}

// SetupRobust 是稳健性检查的一行。
type SetupRobust struct {
	Threshold int        `json:"threshold"`
	Exit      string     `json:"exit"`
	All       SetupStats `json:"all"`
	OOS       SetupStats `json:"oos"`
	TVsRandom float64    `json:"tVsRandom"`
}

// SetupCheck 是一条达标标准的结果。
type SetupCheck struct {
	Name string `json:"name"`
	OK   bool   `json:"ok"`
	Note string `json:"note"`
}

// CutoffDate 返回把 [from, to] 按自然日分成前 frac / 后 1−frac 的分界日。
func CutoffDate(from, to string, frac float64) string {
	a, err1 := time.Parse(time.DateOnly, from)
	b, err2 := time.Parse(time.DateOnly, to)
	if err1 != nil || err2 != nil || !b.After(a) {
		return to
	}
	d := time.Duration(float64(b.Sub(a)) * frac)
	return a.Add(d).Truncate(24 * time.Hour).Format(time.DateOnly)
}

func setupSplit(trades []SetupTrade, cutoff string) (in, out []SetupTrade) {
	for _, t := range trades {
		if t.Signal < cutoff {
			in = append(in, t)
		} else {
			out = append(out, t)
		}
	}
	return in, out
}

// indexReturn 是持有期 [entry 前一交易日收盘, exit 收盘] 的沪深 300 涨跌（%）；缺数据返回 NaN。
type setupIndex struct {
	dates  []string
	closes []float64
}

func (s setupIndex) closeOnOrBefore(date string, strict bool) (float64, bool) {
	i := sort.SearchStrings(s.dates, date) // 第一个 ≥ date
	if !strict && i < len(s.dates) && s.dates[i] == date {
		return s.closes[i], true
	}
	if i == 0 {
		return 0, false
	}
	return s.closes[i-1], true
}

func (s setupIndex) ret(entry, exit string) float64 {
	a, ok1 := s.closeOnOrBefore(entry, true)
	b, ok2 := s.closeOnOrBefore(exit, false)
	if !ok1 || !ok2 || a <= 0 {
		return math.NaN()
	}
	return (b/a - 1) * 100
}

func setupGroup(name string, trades, random []SetupTrade, idx setupIndex) SetupGroup {
	g := SetupGroup{Name: name, Stats: SummarizeSetups(trades), Random: SummarizeSetups(random)}
	g.TVsRandom = WelchT(g.Stats, g.Random)
	var sum float64
	var n int
	for _, t := range trades {
		if r := idx.ret(t.Entry, t.Exit); !math.IsNaN(r) {
			sum += t.RetPct - r
			n++
		}
	}
	if n > 0 {
		g.AvgExcessPct = sum / float64(n)
	}
	return g
}

func setupBenchHold(idx setupIndex, from, to string) BenchHold {
	b := BenchHold{From: from, To: to}
	var first, last float64
	peak, dd := 0.0, 0.0
	var d0, d1 string
	for i, d := range idx.dates {
		if d < from || d > to || idx.closes[i] <= 0 {
			continue
		}
		c := idx.closes[i]
		if first == 0 {
			first, d0 = c, d
		}
		last, d1 = c, d
		peak = math.Max(peak, c)
		dd = math.Max(dd, 1-c/peak)
	}
	if first == 0 {
		return b
	}
	b.Available = true
	b.TotalPct = (last/first - 1) * 100
	if t0, err := time.Parse(time.DateOnly, d0); err == nil {
		if t1, err := time.Parse(time.DateOnly, d1); err == nil && t1.After(t0) {
			years := t1.Sub(t0).Hours() / 24 / 365.25
			b.CAGRPct = (math.Pow(last/first, 1/years) - 1) * 100
		}
	}
	b.MaxDDPct = dd * 100
	return b
}

// BuildSetupReport 汇总各参数组合的结果；main 是主方案（阈值 70、一半目标 1 其余目标 2）。
func BuildSetupReport(variants []SetupVariant, main SetupVariantID, stocks int, from, to string, idxDates []string, idxCloses []float64, now time.Time) SetupReport {
	idx := setupIndex{dates: idxDates, closes: idxCloses}
	cutoff := CutoffDate(from, to, 0.7)
	r := SetupReport{Generated: now.Format(time.RFC3339), Stocks: stocks, From: from, To: to, Cutoff: cutoff, Main: main, Outcomes: map[string]int{}}
	var mv *SetupVariant
	for i := range variants {
		v := &variants[i]
		_, out := setupSplit(v.Trades, cutoff)
		r.Robust = append(r.Robust, SetupRobust{Threshold: v.Threshold, Exit: v.Exit, All: SummarizeSetups(v.Trades), OOS: SummarizeSetups(out),
			TVsRandom: WelchT(SummarizeSetups(v.Trades), SummarizeSetups(v.Random))})
		if v.Threshold == main.Threshold && v.Exit == main.Exit {
			mv = v
		}
	}
	sort.SliceStable(r.Robust, func(i, j int) bool {
		if r.Robust[i].Exit != r.Robust[j].Exit {
			return r.Robust[i].Exit > r.Robust[j].Exit
		}
		return r.Robust[i].Threshold < r.Robust[j].Threshold
	})
	r.Bench = []BenchHold{setupBenchHold(idx, from, to), setupBenchHold(idx, from, setupPrevDay(cutoff)), setupBenchHold(idx, cutoff, to)}
	if mv == nil {
		r.Checks = append(r.Checks, SetupCheck{Name: "主方案", Note: "没有主方案的结果"})
		return r
	}
	r.Blocked = mv.Blocked
	in, out := setupSplit(mv.Trades, cutoff)
	rIn, rOut := setupSplit(mv.Random, cutoff)
	r.Overall = setupGroup("全部", mv.Trades, mv.Random, idx)
	r.InSample = setupGroup("样本内（前 70%）", in, rIn, idx)
	r.OutSample = setupGroup("样本外（后 30%）", out, rOut, idx)
	years := map[string][]SetupTrade{}
	ryears := map[string][]SetupTrade{}
	regimes := map[string][]SetupTrade{}
	rregimes := map[string][]SetupTrade{}
	for _, t := range mv.Trades {
		years[t.Signal[:4]] = append(years[t.Signal[:4]], t)
		regimes[t.Regime] = append(regimes[t.Regime], t)
		r.Outcomes[t.Outcome]++
	}
	for _, t := range mv.Random {
		ryears[t.Signal[:4]] = append(ryears[t.Signal[:4]], t)
		rregimes[t.Regime] = append(rregimes[t.Regime], t)
	}
	for _, y := range setupSortedKeys(years) {
		r.ByYear = append(r.ByYear, setupGroup(y, years[y], ryears[y], idx))
	}
	for _, k := range setupSortedKeys(regimes) {
		r.ByRegime = append(r.ByRegime, setupGroup(k, regimes[k], rregimes[k], idx))
	}
	o, s := r.Overall.Stats, r.OutSample.Stats
	r.Checks = []SetupCheck{
		{Name: "扣费后期望为正", OK: o.Trades > 0 && o.AvgR > 0 && o.AvgPct > 0, Note: fmt.Sprintf("全部 %d 笔：平均 %+.3fR、%+.2f%%", o.Trades, o.AvgR, o.AvgPct)},
		{Name: "样本外不翻负", OK: s.Trades > 0 && s.AvgR >= 0 && s.AvgPct >= 0, Note: fmt.Sprintf("样本外 %d 笔：平均 %+.3fR、%+.2f%%", s.Trades, s.AvgR, s.AvgPct)},
		{Name: "显著好于随机入场", OK: r.Overall.TVsRandom >= 2 && o.AvgR > r.Overall.Random.AvgR, Note: fmt.Sprintf("随机入场 %d 笔平均 %+.3fR；Welch t = %.2f（要求 ≥ 2）", r.Overall.Random.Trades, r.Overall.Random.AvgR, r.Overall.TVsRandom)},
	}
	r.Pass = true
	for _, c := range r.Checks {
		r.Pass = r.Pass && c.OK
	}
	return r
}

func setupPrevDay(d string) string {
	t, err := time.Parse(time.DateOnly, d)
	if err != nil {
		return d
	}
	return t.AddDate(0, 0, -1).Format(time.DateOnly)
}

func setupSortedKeys(m map[string][]SetupTrade) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Markdown 把报告写成中文 Markdown 表格（贴进 docs/ux-review 报告）。
func (r SetupReport) Markdown() string {
	var b strings.Builder
	row := func(g SetupGroup) string {
		s := g.Stats
		return fmt.Sprintf("| %s | %d | %.1f%% | %+.3f | %+.2f%% | %+.2f%% | %.2f | %+.1f%% / %.1f%% | %d | %+.3f | %+.2f%% | %.2f | %+.2f%% |\n",
			g.Name, s.Trades, s.WinRate, s.AvgR, s.AvgPct, s.MedianPct, s.ProfitFactor, s.PortCAGR, s.PortMaxDD, g.Random.Trades, g.Random.AvgR, g.Random.AvgPct, g.TVsRandom, g.AvgExcessPct)
	}
	head := "| 分组 | 交易数 | 胜率 | 平均 R | 平均收益 | 收益中位数 | 盈亏比 | 月度等权组合 年化 / 最大回撤 | 随机笔数 | 随机平均 R | 随机平均收益 | t（对随机） | 相对沪深300 |\n|---|---|---|---|---|---|---|---|---|---|---|---|---|\n"
	fmt.Fprintf(&b, "数据：%d 只 A 股（含已退市），%s 至 %s；样本外从 %s 开始。主方案：阈值 %d，离场方式 %s。\n\n", r.Stocks, r.From, r.To, r.Cutoff, r.Main.Threshold, r.Main.Exit)
	b.WriteString("### 主方案\n\n" + head)
	for _, g := range []SetupGroup{r.Overall, r.InSample, r.OutSample} {
		b.WriteString(row(g))
	}
	fmt.Fprintf(&b, "\n涨停买不进的信号：%d 次。离场分布：", r.Blocked)
	keys := make([]string, 0, len(r.Outcomes))
	for k := range r.Outcomes {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for i, k := range keys {
		if i > 0 {
			b.WriteString("，")
		}
		fmt.Fprintf(&b, "%s %d", k, r.Outcomes[k])
	}
	b.WriteString("。\n\n### 按年份\n\n" + head)
	for _, g := range r.ByYear {
		b.WriteString(row(g))
	}
	b.WriteString("\n### 按信号当天的行情状态\n\n" + head)
	for _, g := range r.ByRegime {
		b.WriteString(row(g))
	}
	b.WriteString("\n### 沪深 300 持有\n\n| 区间 | 起 | 止 | 总收益 | 年化 | 最大回撤 |\n|---|---|---|---|---|---|\n")
	for i, h := range r.Bench {
		name := []string{"全期", "样本内", "样本外"}[i]
		if !h.Available {
			fmt.Fprintf(&b, "| %s | %s | %s | 无数据 | | |\n", name, h.From, h.To)
			continue
		}
		fmt.Fprintf(&b, "| %s | %s | %s | %+.1f%% | %+.2f%% | %.1f%% |\n", name, h.From, h.To, h.TotalPct, h.CAGRPct, h.MaxDDPct)
	}
	b.WriteString("\n### 稳健性（阈值 × 离场方式）\n\n| 阈值 | 离场 | 交易数 | 平均 R | 平均收益 | 胜率 | 样本外笔数 | 样本外平均 R | 样本外平均收益 | t（对随机） |\n|---|---|---|---|---|---|---|---|---|---|\n")
	for _, x := range r.Robust {
		fmt.Fprintf(&b, "| %d | %s | %d | %+.3f | %+.2f%% | %.1f%% | %d | %+.3f | %+.2f%% | %.2f |\n", x.Threshold, x.Exit, x.All.Trades, x.All.AvgR, x.All.AvgPct, x.All.WinRate, x.OOS.Trades, x.OOS.AvgR, x.OOS.AvgPct, x.TVsRandom)
	}
	b.WriteString("\n### 达标检查\n\n")
	for _, c := range r.Checks {
		mark := "未达标"
		if c.OK {
			mark = "达标"
		}
		fmt.Fprintf(&b, "- %s：**%s**（%s）\n", c.Name, mark, c.Note)
	}
	verdict := "未达标：五因子分数只作为描述性信息展示，不出买入信号。"
	if r.Pass {
		verdict = "达标：可以作为信号上线（进入信号战绩，看盘页出现）。"
	}
	b.WriteString("\n**结论：" + verdict + "**\n")
	return b.String()
}
