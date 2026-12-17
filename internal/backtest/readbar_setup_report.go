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
//
// 达标标准（看结果之前写定，三条同时满足；“每次上穿都算”与“持仓中忽略”两种口径都要满足才算上线）：
//  1. 扣费后期望为正：主方案（阈值 70、一半目标 1 其余目标 2）全部交易平均 R > 0 且平均收益 > 0；
//  2. 样本外不翻负：同一离场方式下阈值 65 / 70 / 75 的样本外平均 R ≥ 0 且平均收益 ≥ 0；
//  3. 显著好于随机入场：按信号月份配对（当月信号平均 R − 当月随机入场平均 R），全期与样本外的月度差 t 都 ≥ 2。
//     不用整体 Welch t：几十万笔交易彼此相关（同一天大量股票同时出信号），整体 t 会被样本构成放大。
//
// 美股（方案 U3，docs/ux-review/2026-12-18-us-readbar.md）另加第 4 条（SetupReportConfig.RequireBench）：
//  4. 跑赢基准：主方案每笔相对每个基准（SPY、QQQ）的同持有期平均超额收益，全期与样本外都 > 0。

// SetupBench 是一条基准收盘序列（A 股沪深 300；美股 SPY、QQQ），日期升序。
type SetupBench struct {
	Name   string
	Dates  []string
	Closes []float64
}

// SetupReportConfig 是报告的市场口径。
type SetupReportConfig struct {
	Market       string       // CN / US
	Universe     string       // 股票池的一句话说明（报告第一行）
	Benches      []SetupBench // 第一个是主基准
	RequireBench bool         // 达标标准加“跑赢基准”（美股）
}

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
	// AvgExcessPct：每笔收益减去同一持有期主基准（A 股沪深 300）涨跌的平均值（%）。
	AvgExcessPct float64 `json:"avgExcessPct"`
	// Excess：相对每个基准的同持有期平均超额（%），与 SetupReport.BenchNames 同序；没有可比交易时为 NaN（JSON 里为 null）。
	Excess []jsonFloat `json:"excess"`
	// 按信号月份配对：月份数、月度差（信号平均 R − 随机平均 R）的均值与 t。
	Months     int     `json:"months"`
	MonthDiffR float64 `json:"monthDiffR"`
	MonthT     float64 `json:"monthT"`
}

// BenchHold 是基准持有的结果。
type BenchHold struct {
	Name      string  `json:"name"`
	Period    string  `json:"period"` // 全期 / 样本内 / 样本外
	From      string  `json:"from"`
	To        string  `json:"to"`
	TotalPct  float64 `json:"totalPct"`
	CAGRPct   float64 `json:"cagrPct"`
	MaxDDPct  float64 `json:"maxDDPct"`
	Available bool    `json:"available"`
}

// SetupReport 是完整报告。
type SetupReport struct {
	Generated string `json:"generated"`
	Market    string `json:"market"`
	Universe  string `json:"universe"`
	Stocks    int    `json:"stocks"`
	// SkipWhileOpen：同一只股票上一笔没离场时忽略新设置（false 为每次上穿都算，与看盘页口径一致）。
	SkipWhileOpen bool           `json:"skipWhileOpen"`
	From          string         `json:"from"`
	To            string         `json:"to"`
	Cutoff        string         `json:"cutoff"` // 样本外从这天（含）开始
	Main          SetupVariantID `json:"main"`
	Overall       SetupGroup     `json:"overall"`
	InSample      SetupGroup     `json:"inSample"`
	OutSample     SetupGroup     `json:"outSample"`
	ByYear        []SetupGroup   `json:"byYear"`
	ByRegime      []SetupGroup   `json:"byRegime"`
	Outcomes      map[string]int `json:"outcomes"`
	Blocked       int            `json:"blocked"` // 涨停买不进的信号数
	Robust        []SetupRobust  `json:"robust"`
	BenchNames    []string       `json:"benchNames"`
	Bench         []BenchHold    `json:"bench"` // 每个基准的全期、样本内、样本外
	// Stress 是成本加压（只作描述，不进达标判断）。
	Stress []SetupStress `json:"stress,omitempty"`
	// Excluded 是没有计入的证券与原因（拉不到、历史不足、疑似漏了拆股记录）。
	Excluded []string     `json:"excluded,omitempty"`
	Pass     bool         `json:"pass"`
	Checks   []SetupCheck `json:"checks"`
}

// AddStress 记一行成本加压结果（按报告的样本外分界切分）。
func (r *SetupReport) AddStress(name string, trades []SetupTrade) {
	_, out := setupSplit(trades, r.Cutoff)
	r.Stress = append(r.Stress, SetupStress{Name: name, All: SummarizeSetups(trades), OOS: SummarizeSetups(out)})
}

// SetupStress 是一行成本加压结果。
type SetupStress struct {
	Name string     `json:"name"`
	All  SetupStats `json:"all"`
	OOS  SetupStats `json:"oos"`
}

// jsonFloat 在 JSON 里把 NaN 写成 null。
type jsonFloat float64

func (f jsonFloat) MarshalJSON() ([]byte, error) {
	if math.IsNaN(float64(f)) || math.IsInf(float64(f), 0) {
		return []byte("null"), nil
	}
	return []byte(fmt.Sprintf("%g", float64(f))), nil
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

// setupIndex 是一条基准；ret 是持有期 [entry 前一交易日收盘, exit 收盘] 的涨跌（%），缺数据返回 NaN。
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

func setupGroup(name string, trades, random []SetupTrade, idxs []setupIndex) SetupGroup {
	g := SetupGroup{Name: name, Stats: SummarizeSetups(trades), Random: SummarizeSetups(random), Excess: []jsonFloat{}}
	g.TVsRandom = WelchT(g.Stats, g.Random)
	for i, idx := range idxs {
		var sum float64
		var n int
		for _, t := range trades {
			if r := idx.ret(t.Entry, t.Exit); !math.IsNaN(r) {
				sum += t.RetPct - r
				n++
			}
		}
		ex := math.NaN()
		if n > 0 {
			ex = sum / float64(n)
		}
		g.Excess = append(g.Excess, jsonFloat(ex))
		if i == 0 && n > 0 {
			g.AvgExcessPct = ex
		}
	}
	g.Months, g.MonthDiffR, g.MonthT = monthMatched(trades, random)
	return g
}

// monthMatched 按信号月份配对：只用两边都有交易（随机至少 3 笔）的月份。
func monthMatched(trades, random []SetupTrade) (int, float64, float64) {
	type acc struct {
		sum float64
		n   int
	}
	sig, rnd := map[string]*acc{}, map[string]*acc{}
	add := func(m map[string]*acc, t SetupTrade) {
		k := t.Signal[:7]
		if m[k] == nil {
			m[k] = &acc{}
		}
		m[k].sum += t.RetR
		m[k].n++
	}
	for _, t := range trades {
		add(sig, t)
	}
	for _, t := range random {
		add(rnd, t)
	}
	var diffs []float64
	for k, s := range sig {
		if r := rnd[k]; r != nil && r.n >= 3 && s.n > 0 {
			diffs = append(diffs, s.sum/float64(s.n)-r.sum/float64(r.n))
		}
	}
	m := len(diffs)
	if m < 2 {
		return m, 0, 0
	}
	var mean, ss float64
	for _, d := range diffs {
		mean += d
	}
	mean /= float64(m)
	for _, d := range diffs {
		ss += (d - mean) * (d - mean)
	}
	sd := math.Sqrt(ss / float64(m-1))
	if sd == 0 {
		return m, mean, 0
	}
	return m, mean, mean / (sd / math.Sqrt(float64(m)))
}

func setupBenchHold(idx setupIndex, name, period, from, to string) BenchHold {
	b := BenchHold{Name: name, Period: period, From: from, To: to}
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
func BuildSetupReport(variants []SetupVariant, main SetupVariantID, stocks int, from, to string, cfg SetupReportConfig, now time.Time) SetupReport {
	idxs := make([]setupIndex, 0, len(cfg.Benches))
	cutoff := CutoffDate(from, to, 0.7)
	r := SetupReport{Generated: now.Format(time.RFC3339), Market: cfg.Market, Universe: cfg.Universe, Stocks: stocks, From: from, To: to, Cutoff: cutoff,
		Main: main, Outcomes: map[string]int{}, BenchNames: []string{}}
	for _, b := range cfg.Benches {
		idx := setupIndex{dates: b.Dates, closes: b.Closes}
		idxs = append(idxs, idx)
		r.BenchNames = append(r.BenchNames, b.Name)
		r.Bench = append(r.Bench, setupBenchHold(idx, b.Name, "全期", from, to), setupBenchHold(idx, b.Name, "样本内", from, setupPrevDay(cutoff)),
			setupBenchHold(idx, b.Name, "样本外", cutoff, to))
	}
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
	if mv == nil {
		r.Checks = append(r.Checks, SetupCheck{Name: "主方案", Note: "没有主方案的结果"})
		return r
	}
	r.Blocked = mv.Blocked
	in, out := setupSplit(mv.Trades, cutoff)
	rIn, rOut := setupSplit(mv.Random, cutoff)
	r.Overall = setupGroup("全部", mv.Trades, mv.Random, idxs)
	r.InSample = setupGroup("样本内（前 70%）", in, rIn, idxs)
	r.OutSample = setupGroup("样本外（后 30%）", out, rOut, idxs)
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
		r.ByYear = append(r.ByYear, setupGroup(y, years[y], ryears[y], idxs))
	}
	for _, k := range setupSortedKeys(regimes) {
		r.ByRegime = append(r.ByRegime, setupGroup(k, regimes[k], rregimes[k], idxs))
	}
	o := r.Overall.Stats
	oosOK, oosNotes := true, []string{}
	for _, x := range r.Robust {
		if x.Exit != main.Exit {
			continue
		}
		ok := x.OOS.Trades > 0 && x.OOS.AvgR >= 0 && x.OOS.AvgPct >= 0
		oosOK = oosOK && ok
		oosNotes = append(oosNotes, fmt.Sprintf("阈值 %d：%d 笔 %+.3fR、%+.2f%%", x.Threshold, x.OOS.Trades, x.OOS.AvgR, x.OOS.AvgPct))
	}
	r.Checks = []SetupCheck{
		{Name: "扣费后期望为正", OK: o.Trades > 0 && o.AvgR > 0 && o.AvgPct > 0, Note: fmt.Sprintf("全部 %d 笔：平均 %+.3fR、%+.2f%%", o.Trades, o.AvgR, o.AvgPct)},
		{Name: "样本外不翻负（阈值 65 / 70 / 75）", OK: oosOK && len(oosNotes) > 0, Note: "样本外 " + strings.Join(oosNotes, "；")},
		{Name: "显著好于随机入场（按月配对）", OK: r.Overall.MonthT >= 2 && r.OutSample.MonthT >= 2,
			Note: fmt.Sprintf("全期 %d 个月，月度差 %+.3fR，t = %.2f；样本外 %d 个月，月度差 %+.3fR，t = %.2f（都要求 ≥ 2）",
				r.Overall.Months, r.Overall.MonthDiffR, r.Overall.MonthT, r.OutSample.Months, r.OutSample.MonthDiffR, r.OutSample.MonthT)},
	}
	if cfg.RequireBench {
		ok := len(r.BenchNames) > 0
		var notes []string
		for i, name := range r.BenchNames {
			all, oos := excessAt(r.Overall, i), excessAt(r.OutSample, i)
			ok = ok && all > 0 && oos > 0 // NaN 比较为 false：没有基准数据算不达标
			notes = append(notes, fmt.Sprintf("相对 %s：全期 %s、样本外 %s", name, pctOrNA(all), pctOrNA(oos)))
		}
		if len(notes) == 0 {
			notes = append(notes, "没有读到基准收盘")
		}
		r.Checks = append(r.Checks, SetupCheck{Name: "跑赢基准（同持有期平均超额）", OK: ok, Note: strings.Join(notes, "；") + "（都要求 > 0）"})
	}
	r.Pass = true
	for _, c := range r.Checks {
		r.Pass = r.Pass && c.OK
	}
	return r
}

func excessAt(g SetupGroup, i int) float64 {
	if i < len(g.Excess) {
		return float64(g.Excess[i])
	}
	return math.NaN()
}

func pctOrNA(v float64) string {
	if math.IsNaN(v) {
		return "无数据"
	}
	return fmt.Sprintf("%+.2f%%", v)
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
		line := fmt.Sprintf("| %s | %d | %.1f%% | %+.3f | %+.2f%% | %+.2f%% | %.2f | %+.1f%% / %.1f%% | %d | %+.3f | %+.2f%% | %+.3f（%d 月，t %.2f） |",
			g.Name, s.Trades, s.WinRate, s.AvgR, s.AvgPct, s.MedianPct, s.ProfitFactor, s.PortCAGR, s.PortMaxDD, g.Random.Trades, g.Random.AvgR, g.Random.AvgPct, g.MonthDiffR, g.Months, g.MonthT)
		for i := range r.BenchNames {
			v := excessAt(g, i)
			if math.IsNaN(v) {
				line += "  |"
				continue
			}
			line += fmt.Sprintf(" %+.2f%% |", v)
		}
		return line + "\n"
	}
	head := "| 分组 | 交易数 | 胜率 | 平均 R | 平均收益 | 收益中位数 | 盈亏比 | 月度等权组合（近似）年化 / 最大回撤 | 随机笔数 | 随机平均 R | 随机平均收益 | 按月配对差 R |"
	sep := "|---|---|---|---|---|---|---|---|---|---|---|---|"
	for _, n := range r.BenchNames {
		head += " 相对" + n + "（同持有期） |"
		sep += "---|"
	}
	head += "\n" + sep + "\n"
	mode := "每次上穿都算一笔（与看盘页口径一致）"
	if r.SkipWhileOpen {
		mode = "同一只股票持仓中的新设置忽略"
	}
	universe := r.Universe
	if universe == "" {
		universe = "A 股（日线不少于 260 根，含已退市）"
	}
	fmt.Fprintf(&b, "数据：%d 只%s，%s 至 %s；样本外从 %s 开始。主方案：阈值 %d，离场方式 %s；%s。\n\n", r.Stocks, universe, r.From, r.To, r.Cutoff, r.Main.Threshold, r.Main.Exit, mode)
	b.WriteString("### 主方案\n\n" + head)
	for _, g := range []SetupGroup{r.Overall, r.InSample, r.OutSample} {
		b.WriteString(row(g))
	}
	b.WriteString("\n")
	if r.Market != "US" {
		fmt.Fprintf(&b, "涨停买不进的信号：%d 次。", r.Blocked)
	}
	b.WriteString("离场分布：")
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
	b.WriteString("\n### 基准持有\n\n| 基准 | 区间 | 起 | 止 | 总收益 | 年化 | 最大回撤 |\n|---|---|---|---|---|---|---|\n")
	for _, h := range r.Bench {
		if !h.Available {
			fmt.Fprintf(&b, "| %s | %s | %s | %s | 无数据 | | |\n", h.Name, h.Period, h.From, h.To)
			continue
		}
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %+.1f%% | %+.2f%% | %.1f%% |\n", h.Name, h.Period, h.From, h.To, h.TotalPct, h.CAGRPct, h.MaxDDPct)
	}
	b.WriteString("\n### 稳健性（阈值 × 离场方式）\n\n| 阈值 | 离场 | 交易数 | 平均 R | 平均收益 | 胜率 | 样本外笔数 | 样本外平均 R | 样本外平均收益 |\n|---|---|---|---|---|---|---|---|---|\n")
	for _, x := range r.Robust {
		fmt.Fprintf(&b, "| %d | %s | %d | %+.3f | %+.2f%% | %.1f%% | %d | %+.3f | %+.2f%% |\n", x.Threshold, x.Exit, x.All.Trades, x.All.AvgR, x.All.AvgPct, x.All.WinRate, x.OOS.Trades, x.OOS.AvgR, x.OOS.AvgPct)
	}
	if len(r.Stress) > 0 {
		b.WriteString("\n### 成本加压（只作描述）\n\n| 方案 | 交易数 | 平均 R | 平均收益 | 胜率 | 样本外笔数 | 样本外平均 R | 样本外平均收益 |\n|---|---|---|---|---|---|---|---|\n")
		for _, x := range r.Stress {
			fmt.Fprintf(&b, "| %s | %d | %+.3f | %+.2f%% | %.1f%% | %d | %+.3f | %+.2f%% |\n", x.Name, x.All.Trades, x.All.AvgR, x.All.AvgPct, x.All.WinRate, x.OOS.Trades, x.OOS.AvgR, x.OOS.AvgPct)
		}
	}
	if len(r.Excluded) > 0 {
		fmt.Fprintf(&b, "\n### 没有计入的证券（%d 只）\n\n", len(r.Excluded))
		for _, x := range r.Excluded {
			b.WriteString("- " + x + "\n")
		}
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
	switch {
	case r.Pass && r.Market == "US":
		verdict = "达标：证据见上；页面仍只作描述，是否放开“可买”由主人决定。"
	case r.Pass:
		verdict = "达标：可以作为信号上线（进入信号战绩，看盘页出现）。"
	}
	b.WriteString("\n**结论：" + verdict + "**\n")
	return b.String()
}
