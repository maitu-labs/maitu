package web

import (
	"context"
	"errors"
	"sort"
	"strconv"
	"strings"
	"time"

	"market-thermometer/internal/ai/facts"
	"market-thermometer/internal/ai/insight"
	"market-thermometer/internal/backtest"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
)

// v4 P12：策略与信号表现的 AI 解读位置（方案 7.6、8.4）。
//   - track_overview（subject=看几个交易日：5 / 20 / 60）：“AI 解读这张表”。v6-W3（方案 4.6）起按两段结构写：
//     回测跑赢 / 跑输各几类、上线以来满 30 次到期的有几类、还在积累的最多的是哪一类；不再提合成分档。
//   - backtest_explain（subject=温度计回测里的策略名）：回测结论卡下的“为什么赚 / 亏”，事实包是线上生效参数、
//     回测页默认设置下的回测（与信号表现同一份），加按年收益与贡献最大的 3 次调仓（backtest.Decompose）。
// 两个位置共用“回测 / 战绩解释”的每日上限（InsightLimitBacktestNote，各自计数）。

const (
	trackSep        = "｜"
	trackCountAll   = "信号类数"
	trackBtWinAll   = "回测跑赢的信号类数"
	trackBtLoseAll  = "回测跑输的信号类数"
	trackBtNoneAll  = "没有回测的信号类数"
	trackBtUpdating = "回测正在更新"
	trackLiveDone   = "上线以来已有结论的信号类数"
	trackMinLabel   = "上线结论起算次数"
	trackBtExcess   = "回测超额"
	trackLvExcess   = "上线以来平均超额"
	trackLvRecorded = "上线已记录"
	trackLvMatured  = "上线已到期"
	trackLvExcessN  = "上线可比次数"
)

func init() {
	registerInsightKind(func(s *Server) insight.Kind {
		return insight.Kind{
			Name: "track_overview", Label: "信号表现解读", DailyLimit: InsightLimitBacktestNote, Refresh: 0,
			Instruction: "解读这张信号表现表：回测（用过去的数据算）和上线以来（本机开始记录后的真实表现）分开说，不要把两者合成一个评级；" +
				"先说回测跑赢、跑输各几类，再说上线以来哪些已经攒够到期样本、哪些还在积累；我的策略按可比次数判断，命中和超额分开统计，超额为零写持平；没有平均超额时不要下上线结论；不要评价现在该不该买卖。",
			Subject: trackOverviewSubject,
			Build:   s.trackOverviewPack,
			Rule:    trackOverviewRule,
		}
	})
	registerInsightKind(func(s *Server) insight.Kind {
		return insight.Kind{
			Name: "backtest_explain", Label: "回测收益解释", DailyLimit: InsightLimitBacktestNote, Refresh: 0, MaxTokens: 700, Reasoning: true,
			Instruction: "解释这次回测为什么赚或亏：结合按年收益和贡献最大的几次调仓，说清收益主要来自哪几年、哪几次调仓，" +
				"和对照比差在哪里；只解释历史结果，不评价现在该不该买卖，不改回测结论。",
			Subject: backtestExplainSubject,
			Build:   s.backtestExplainPack,
			Rule:    backtestExplainRule,
		}
	})
}

func trackOverviewSubject(v string) (string, error) {
	if v == "" {
		return "20", nil
	}
	h, err := strconv.Atoi(v)
	if err != nil || !job.ValidTrackHorizon(h) {
		return "", errors.New("信号表现解读的 subject 须为 1 / 5 / 20 / 60（看几个交易日后的表现）")
	}
	return strconv.Itoa(h), nil
}

// trackOverviewPack 组“AI 解读这张表”的事实包：回测与上线两段各自的计数和每行的数字。只读。
func (s *Server) trackOverviewPack(ctx context.Context, subject string) (*facts.Pack, error) {
	horizon, _ := strconv.Atoi(subject)
	data, err := s.buildTrackOverview(ctx, horizon)
	if err != nil {
		return nil, err
	}
	return trackOverviewFacts(data, s.now().In(ds.Shanghai).Format(time.DateOnly)), nil
}

func liveConclusive(lv trackOverviewLive) bool {
	return lv.Verdict == job.TrackLiveWin || lv.Verdict == job.TrackLiveLose || lv.Verdict == job.TrackLiveTie
}

// trackOverviewFacts 把总表转成事实包（纯函数，单测覆盖）。回测和上线分开记，不放分档。
func trackOverviewFacts(data trackOverviewResponse, asOf string) *facts.Pack {
	p := facts.NewPack("track_overview", strconv.Itoa(data.Horizon))
	p.AsOf = asOf
	const src = "信号表现总表"
	if len(data.Rows) == 0 {
		p.Empty, p.Reason = true, "还没有可统计的信号"
		return p
	}
	var win, lose, none, updating, done int
	for _, row := range data.Rows {
		switch {
		case row.Backtest.Updating:
			updating++
		case row.Backtest.Verdict == btWin:
			win++
		case row.Backtest.Verdict == btLose:
			lose++
		default:
			none++
		}
		if liveConclusive(row.Live) {
			done++
		}
	}
	p.Add(trackCountAll, float64(len(data.Rows)), "类", asOf, src)
	p.Add(trackBtWinAll, float64(win), "类", asOf, src)
	p.Add(trackBtLoseAll, float64(lose), "类", asOf, src)
	p.Add(trackBtNoneAll, float64(none), "类", asOf, src)
	if updating > 0 {
		p.Add(trackBtUpdating, float64(updating), "类", asOf, src)
	}
	p.Add(trackLiveDone, float64(done), "类", asOf, src)
	p.Add(trackMinLabel, float64(data.MinSamples), facts.UnitTimes, asOf, "我的策略按可比次数，其他信号按到期次数")
	note := "看信号发出后 " + strconv.Itoa(data.Horizon) + " 个交易日的表现；回测是用过去的数据算的，上线是本机开始记录以来的真实表现，两者分开看"
	if data.LiveSince != "" {
		note += "；本机从 " + data.LiveSince + " 开始记录"
	}
	if data.FirstDue != "" && !data.AnyMatured {
		note += "，第一批样本约 " + data.FirstDue + " 到期"
	}
	p.Note(note)
	for _, row := range data.Rows {
		name := "「" + row.Label + "」"
		if bt := row.Backtest; bt.Updating {
			p.Note(name + trackBtUpdating)
		} else if bt.Available && bt.AvgExcess != nil {
			span := ""
			if bt.From != "" && bt.To != "" {
				span = "，" + bt.From + " 至 " + bt.To
			}
			of := "对" + bt.Baseline
			if bt.Annual {
				of = "年化，" + of
			}
			if bt.Approx {
				of += "，近似回测"
			}
			p.Add(name+trackSep+trackBtExcess+"（"+of+"）", pct2(*bt.AvgExcess), facts.UnitPP, asOf, "回测"+span)
		}
		lv := row.Live
		if lv.ExcessN != nil && lv.Recorded > 0 {
			p.Add(name+trackSep+trackLvExcessN, float64(*lv.ExcessN), facts.UnitTimes, asOf, "能与基准比较的到期记录")
			p.Add(name+trackSep+"命中判断次数", float64(lv.HitN), facts.UnitTimes, asOf, lv.HitOf)
			p.Add(name+trackSep+"命中次数", float64(lv.Hits), facts.UnitTimes, asOf, "计入命中率的判断里，方向正确或跑赢基准的次数")
			if lv.Note != "" {
				p.Note(name + lv.Note)
			}
		}
		if liveConclusive(lv) && lv.AvgExcess != nil {
			v := pct2(*lv.AvgExcess)
			if lv.ExcessN != nil {
				v = *lv.AvgExcess * 100 // 先保留正负，不能把微小超额舍入为持平
			}
			p.Add(name+trackSep+trackLvExcess, v, facts.UnitPP, asOf, "上线以来："+lv.ExcessOf)
		}
		if lv.Recorded > 0 {
			p.Add(name+trackSep+trackLvRecorded, float64(lv.Recorded), facts.UnitTimes, asOf, "信号日志（含未到期）")
			p.Add(name+trackSep+trackLvMatured, float64(lv.Matured), facts.UnitTimes, asOf, "已满前瞻期并评估")
		}
	}
	return p
}

type trackFactRow struct {
	name                          string
	bt, live                      *facts.Fact
	btOf                          string
	recorded, matured, comparable *facts.Fact
}

// trackRows 从事实包里按“名称｜字段”还原每一行（规则模板只读事实包，不读接口）。
func trackRows(p *facts.Pack) ([]*trackFactRow, map[string]facts.Fact) {
	var order []*trackFactRow
	byName := map[string]*trackFactRow{}
	plain := map[string]facts.Fact{}
	for i := range p.Facts {
		f := p.Facts[i]
		name, field, ok := strings.Cut(f.Label, trackSep)
		if !ok {
			plain[f.Label] = f
			continue
		}
		row := byName[name]
		if row == nil {
			row = &trackFactRow{name: name}
			byName[name] = row
			order = append(order, row)
		}
		switch {
		case strings.HasPrefix(field, trackBtExcess):
			row.bt, row.btOf = &f, strings.TrimSuffix(strings.TrimPrefix(field, trackBtExcess+"（"), "）")
		case field == trackLvExcess:
			row.live = &f
		case field == trackLvExcessN:
			row.comparable = &f
		case field == trackLvRecorded:
			row.recorded = &f
		case field == trackLvMatured:
			row.matured = &f
		}
	}
	return order, plain
}

func stratCite(f facts.Fact) string { return "[" + f.ID + "]" }

func stratPP(v float64) string { return facts.Signed(v, 1) + " 个百分点" }

// trackOverviewRule 是“AI 解读这张表”的规则模板（纯函数，单测覆盖）：回测一句、上线一句，不出现分档。
func trackOverviewRule(p *facts.Pack) string {
	rows, plain := trackRows(p)
	all, ok := plain[trackCountAll]
	if !ok {
		return "结论：还没有可统计的信号。"
	}
	head := "结论：" + facts.Count(all.Value) + " 类信号" + stratCite(all) + "里"
	var parts []string
	for _, item := range []struct{ label, text string }{{trackBtWinAll, "回测跑赢"}, {trackBtLoseAll, "回测跑输"}, {trackBtNoneAll, "没有回测"}, {trackBtUpdating, trackBtUpdating}} {
		if f, ok := plain[item.label]; ok && f.Value > 0 {
			parts = append(parts, item.text+" "+facts.Count(f.Value)+" 类"+stratCite(f))
		}
	}
	line := head + strings.Join(parts, "、") + "。"
	lines := []string{line}

	// 回测跑赢 / 跑输：按超额排，各最多点名 3 类。
	var beat, lag []*trackFactRow
	for _, row := range rows {
		if row.bt == nil {
			continue
		}
		if row.bt.Value >= 0 {
			beat = append(beat, row)
		} else {
			lag = append(lag, row)
		}
	}
	sort.SliceStable(beat, func(i, j int) bool { return beat[i].bt.Value > beat[j].bt.Value })
	sort.SliceStable(lag, func(i, j int) bool { return lag[i].bt.Value < lag[j].bt.Value })
	name := func(list []*trackFactRow) string {
		var names []string
		for _, row := range list[:min(3, len(list))] {
			names = append(names, row.name+"（"+row.btOf+" "+stratPP(row.bt.Value)+stratCite(*row.bt)+"）")
		}
		out := strings.Join(names, "、")
		if len(list) > 3 {
			out += "等"
		}
		return out
	}
	if len(beat) > 0 {
		lines = append(lines, "- 回测跑赢的："+name(beat)+"。")
	}
	if len(lag) > 0 {
		lines = append(lines, "- 回测跑输的："+name(lag)+"。")
	}
	if len(beat) == 0 && len(lag) == 0 && plain[trackBtUpdating].Value == 0 {
		lines = append(lines, "- 回测：历史数据还没补齐，或这些信号没有历史回放，暂时没有回测可看。")
	}

	// 上线以来：满起算样本的给结论，其余只说进度。
	minN, okMin := plain[trackMinLabel]
	done, okDone := plain[trackLiveDone]
	live := "- 上线以来："
	reading := "上线样本攒够之前，只有回测可看。"
	if okMin {
		unit := " 次到期"
		for _, row := range rows {
			if row.comparable != nil {
				unit = " 次"
				reading = "我的策略只算能与基准比较的次数，其他信号看到期次数。信号收益不等于账户成交损益，观察期可能重叠。"
				break
			}
		}
		live += "满 " + facts.Count(minN.Value) + unit + stratCite(minN) + "才给结论，"
	}
	if okDone && done.Value > 0 {
		live += "目前攒够的有 " + facts.Count(done.Value) + " 类" + stratCite(done)
		var verdicts []string
		for _, row := range rows {
			if row.live != nil {
				word := "跑赢"
				if row.live.Value < 0 {
					word = "跑输"
				} else if row.live.Value == 0 && row.comparable != nil {
					word = "持平"
				}
				verdicts = append(verdicts, row.name+word+"（平均 "+stratPP(row.live.Value)+stratCite(*row.live)+"）")
			}
		}
		if len(verdicts) > 0 {
			live += "：" + strings.Join(verdicts[:min(3, len(verdicts))], "、")
		}
	} else if okDone {
		live += "目前还没有一类攒够" + stratCite(done)
	}
	var most *trackFactRow
	for _, row := range rows {
		if row.comparable != nil && row.matured != nil && row.comparable.Value < row.matured.Value {
			live += "；" + row.name + "到期 " + facts.Count(row.matured.Value) + " 次" + stratCite(*row.matured) +
				"，可比 " + facts.Count(row.comparable.Value) + " 次" + stratCite(*row.comparable)
			continue
		}
		if row.recorded != nil && row.live == nil && (most == nil || row.recorded.Value > most.recorded.Value) {
			most = row
		}
	}
	if most != nil {
		live += "；还在积累的里面记录最多的是" + most.name + "，已记录 " + facts.Count(most.recorded.Value) + " 次" + stratCite(*most.recorded)
		if most.matured != nil {
			live += "、到期 " + facts.Count(most.matured.Value) + " 次" + stratCite(*most.matured)
		}
	}
	lines = append(lines, live+"。")
	lines = append(lines, "- 读法：回测是用过去的数据算的，上线是本机开始记录以来的真实表现。"+reading)
	return strings.Join(lines, "\n")
}

// ---- 回测收益解释 ----

var backtestExplainStrategies = map[string]bool{"thermometer": true, "layered": true, "valuation": true, "ma200": true, "hold": true}

func backtestExplainSubject(v string) (string, error) {
	if v == "" {
		return "layered", nil
	}
	if !backtestExplainStrategies[v] {
		return "", errors.New("回测收益解释的 subject 须为温度计回测里的策略名（thermometer / layered / valuation / ma200 / hold）")
	}
	return v, nil
}

// backtestBaseline 与前端 thermoBaseline 一致：只看估值对照买入持有，买入持有没有对照，其余对照只看估值。
func backtestBaseline(name string) string {
	switch name {
	case "hold":
		return ""
	case "valuation":
		return "hold"
	default:
		return "valuation"
	}
}

var backtestShortName = map[string]string{"thermometer": "纯温度计", "layered": "分层持仓", "valuation": "纯估值档", "ma200": "200日均线", "hold": "买入持有"}

const btDefaultBenchName = "沪深300价格指数"

// backtestBreakdowns 给温度计回测的每个策略算收益拆解（/api/backtest 返回，回测页结论卡下展示）。
// 基准优先用接口对齐的基准序列（全收益指数），否则用“买入持有”的净值（沪深300 价格指数）。
func backtestBreakdowns(res backtest.Result) map[string]backtest.Breakdown {
	bench, name := btBenchSeries(res)
	out := make(map[string]backtest.Breakdown, len(res.Strategies))
	for _, st := range res.Strategies {
		b := backtest.Decompose(res.Dates, st.Equity, st.FilledTargets, bench)
		b.BenchName = name
		out[st.Name] = b
	}
	return out
}

func btBenchSeries(res backtest.Result) ([]float64, string) {
	if len(res.Benchmark) == len(res.Dates) && len(res.Dates) > 0 {
		name := res.BenchmarkName
		if name == "" {
			name = btDefaultBenchName
		}
		return res.Benchmark, name
	}
	for _, st := range res.Strategies {
		if st.Name == "hold" {
			return st.Equity, btDefaultBenchName
		}
	}
	return nil, ""
}

const (
	btCAGR      = "年化收益"
	btTotal     = "累计收益"
	btMaxDD     = "最大回撤"
	btExposure  = "平均仓位"
	btSwitches  = "目标仓位变动次数"
	btBaseCAGR  = "对照年化收益"
	btBaseDiff  = "比对照年化多（负数为少）"
	btBeatYears = "跑赢基准的年数"
	btLagYears  = "跑输基准的年数"
	btYearSep   = "｜"
	btYearRet   = "策略收益"
	btYearBench = "基准收益"
	btRebPrefix = "调仓"
	btWorst     = "拖累最大的调仓"
	btPosFrom   = "调整前仓位"
	btPosTo     = "调整后仓位"
	btSegRet    = "之后策略收益"
	btSegBench  = "同期基准"
)

// backtestExplainPack 组“回测收益解释”的事实包：线上生效参数、回测页默认设置下的温度计回测（与信号战绩同一份）。只读。
func (s *Server) backtestExplainPack(ctx context.Context, subject string) (*facts.Pack, error) {
	res, reason := s.thermometerBacktest(ctx)
	p := facts.NewPack("backtest_explain", subject)
	if reason != "" {
		p.Empty, p.Reason = true, reason
		return p, nil
	}
	if res.Days < backtestMinDays {
		p.Empty, p.Reason = true, "回测区间不足一年，收益拆解没有意义；先在「数据同步」补齐核心指数与市场指标"
		return p, nil
	}
	return backtestExplainFacts(res, backtestBreakdowns(res), subject), nil
}

// backtestExplainFacts 把回测结果与拆解转成事实包（纯函数，单测覆盖）。
func backtestExplainFacts(res backtest.Result, br map[string]backtest.Breakdown, name string) *facts.Pack {
	p := facts.NewPack("backtest_explain", name)
	p.AsOf = res.To
	find := func(n string) *backtest.Strategy {
		for i := range res.Strategies {
			if res.Strategies[i].Name == n {
				return &res.Strategies[i]
			}
		}
		return nil
	}
	st := find(name)
	if st == nil {
		p.Empty, p.Reason = true, "这次回测里没有这个策略"
		return p
	}
	short := "「" + backtestShortName[name] + "」"
	src := "温度计回测（首页在用的参数，" + res.From + " 至 " + res.To + "）"
	p.AddText("策略", short+st.Label, res.To, src)
	p.AddText("回测区间", res.From+" 至 "+res.To, res.To, src)
	p.Add(btCAGR, pct2(st.CAGR), facts.UnitPct, res.To, src)
	p.Add(btTotal, pct2(st.TotalRet), facts.UnitPct, res.To, src)
	p.Add(btMaxDD, pct2(st.MaxDD), facts.UnitPct, res.To, src)
	p.Add(btExposure, pct2(st.Exposure), facts.UnitPct, res.To, src)
	b := br[name]
	p.Add(btSwitches, float64(b.Rebalances), facts.UnitTimes, res.To, src+"，目标仓位相对上次调仓变动 ≥5 个百分点才算，含首日建仓；与对比表的“调仓次数”（开平仓）口径不同")
	if baseName := backtestBaseline(name); baseName != "" {
		if base := find(baseName); base != nil {
			p.AddText("对照", "「"+backtestShortName[baseName]+"」"+base.Label, res.To, src)
			p.Add(btBaseCAGR, pct2(base.CAGR), facts.UnitPct, res.To, src)
			p.Add(btBaseDiff, pct2(st.CAGR-base.CAGR), facts.UnitPP, res.To, src)
		}
	}
	benchName := b.BenchName
	if benchName == "" {
		benchName = btDefaultBenchName
	}
	beat, lag := 0, 0
	for _, y := range b.Years {
		if y.Bench == nil {
			continue
		}
		if y.Ret > *y.Bench {
			beat++
		} else if y.Ret < *y.Bench {
			lag++
		}
	}
	if beat+lag > 0 {
		p.Add(btBeatYears, float64(beat), "年", res.To, "按自然年对比"+benchName)
		p.Add(btLagYears, float64(lag), "年", res.To, "按自然年对比"+benchName)
	}
	for _, y := range b.Years {
		label := y.Year + " 年"
		if y.Partial {
			label += "（不满一年）"
		}
		p.Add(label+btYearSep+btYearRet, pct2(y.Ret), facts.UnitPct, res.To, src)
		if y.Bench != nil {
			p.Add(label+btYearSep+btYearBench, pct2(*y.Bench), facts.UnitPct, res.To, benchName)
		}
	}
	addReb := func(prefix string, r backtest.Rebalance) {
		head := prefix + "（" + r.Date + " 至 " + r.Until + "）" + btYearSep
		p.Add(head+btPosFrom, pct2(r.From), facts.UnitPct, r.Date, src)
		p.Add(head+btPosTo, pct2(r.To), facts.UnitPct, r.Date, src)
		p.Add(head+btSegRet, pct2(r.Ret), facts.UnitPct, r.Until, src)
		if r.Bench != nil {
			p.Add(head+btSegBench, pct2(*r.Bench), facts.UnitPct, r.Until, benchName)
		}
	}
	for i, r := range b.Top {
		addReb(btRebPrefix+strconv.Itoa(i+1), r)
	}
	if b.Worst != nil {
		addReb(btWorst, *b.Worst)
	}
	p.Note("口径：首页在用的参数、默认回测设置（交易费率 5 个基点、下一交易日收盘成交、空仓不计息、基准为" + benchName + "）；调仓指目标仓位相对上次调仓变动 ≥5 个百分点，“之后策略收益”是到下一次调仓为止这段持有期的净值涨跌")
	return p
}

type btSeg struct {
	label                string
	from, to, ret, bench *facts.Fact
	date, until          string
}

// backtestExplainRule 是“回测收益解释”的规则模板（纯函数，单测覆盖）：结论 + 按年 + 贡献最大的调仓 + 拖累最大的一次。
func backtestExplainRule(p *facts.Pack) string {
	plain := map[string]facts.Fact{}
	type yearRow struct {
		year       string
		partial    bool
		ret, bench *facts.Fact
	}
	var years []*yearRow
	yearIdx := map[string]*yearRow{}
	var segs []*btSeg
	segIdx := map[string]*btSeg{}
	for i := range p.Facts {
		f := p.Facts[i]
		head, field, ok := strings.Cut(f.Label, btYearSep)
		if !ok {
			plain[f.Label] = f
			continue
		}
		if strings.HasPrefix(head, btRebPrefix) || strings.HasPrefix(head, btWorst) {
			seg := segIdx[head]
			if seg == nil {
				seg = &btSeg{label: head}
				if l, rest, ok := strings.Cut(head, "（"); ok {
					seg.label = l
					seg.date, seg.until, _ = strings.Cut(strings.TrimSuffix(rest, "）"), " 至 ")
				}
				segIdx[head] = seg
				segs = append(segs, seg)
			}
			switch field {
			case btPosFrom:
				seg.from = &f
			case btPosTo:
				seg.to = &f
			case btSegRet:
				seg.ret = &f
			case btSegBench:
				seg.bench = &f
			}
			continue
		}
		y := yearIdx[head]
		if y == nil {
			y = &yearRow{year: strings.TrimSuffix(strings.TrimSuffix(head, "（不满一年）"), " 年"), partial: strings.HasSuffix(head, "（不满一年）")}
			yearIdx[head] = y
			years = append(years, y)
		}
		switch field {
		case btYearRet:
			y.ret = &f
		case btYearBench:
			y.bench = &f
		}
	}
	strat, ok := plain["策略"]
	cagr, okC := plain[btCAGR]
	if !ok || !okC {
		return "结论：这次回测还没有可解释的结果。"
	}
	name := strat.Text
	if i := strings.Index(name, "」"); i >= 0 {
		name = name[:i+len("」")]
	}
	var head strings.Builder
	head.WriteString("结论：" + name)
	if span, ok := plain["回测区间"]; ok {
		from, to, _ := strings.Cut(span.Text, " 至 ")
		if len(from) >= 4 && len(to) >= 4 {
			head.WriteString(" " + from[:4] + " 年至 " + to[:4] + " 年，")
		}
	}
	head.WriteString("年化 " + facts.Pct(cagr.Value) + stratCite(cagr))
	if diff, ok := plain[btBaseDiff]; ok {
		base := "对照"
		if b, ok := plain["对照"]; ok {
			if i := strings.Index(b.Text, "」"); i >= 0 {
				base = b.Text[:i+len("」")]
			}
		}
		switch {
		case diff.Value >= 0.05:
			head.WriteString("，比" + base + "多 " + facts.Signed(diff.Value, 1)[1:] + " 个百分点" + stratCite(diff))
		case diff.Value <= -0.05:
			head.WriteString("，比" + base + "少 " + facts.Signed(diff.Value, 1)[len("−"):] + " 个百分点" + stratCite(diff))
		default:
			head.WriteString("，和" + base + "差不多" + stratCite(diff))
		}
	}
	if dd, ok := plain[btMaxDD]; ok {
		head.WriteString("，最大回撤 " + facts.Pct(dd.Value) + stratCite(dd))
	}
	head.WriteString("。")
	lines := []string{head.String()}

	// 按年：最好与最差的一年（只比整年），以及跑赢 / 跑输基准的年数。
	var best, worst *yearRow
	for _, y := range years {
		if y.ret == nil || y.partial {
			continue
		}
		if best == nil || y.ret.Value > best.ret.Value {
			best = y
		}
		if worst == nil || y.ret.Value < worst.ret.Value {
			worst = y
		}
	}
	if best != nil {
		yearText := func(y *yearRow) string {
			s := y.year + " 年 " + facts.Pct(y.ret.Value) + stratCite(*y.ret)
			if y.bench != nil {
				s += "（基准 " + facts.Pct(y.bench.Value) + stratCite(*y.bench) + "）"
			}
			return s
		}
		line := "- 按年看：最好的是 " + yearText(best)
		if worst != nil && worst != best {
			line += "，最差的是 " + yearText(worst)
		}
		beat, ok1 := plain[btBeatYears]
		lag, ok2 := plain[btLagYears]
		if ok1 && ok2 {
			line += "；跑赢基准 " + facts.Count(beat.Value) + " 年" + stratCite(beat) + "、跑输 " + facts.Count(lag.Value) + " 年" + stratCite(lag)
		}
		lines = append(lines, line+"。")
	}

	segText := func(s *btSeg) string {
		out := s.date + " "
		if s.from != nil && s.to != nil {
			out += "仓位 " + facts.Count(s.from.Value) + "%" + stratCite(*s.from) + " → " + facts.Count(s.to.Value) + "%" + stratCite(*s.to) + "，"
		}
		out += "持有到 " + s.until + " 策略 " + facts.Pct(s.ret.Value) + stratCite(*s.ret)
		if s.bench != nil {
			out += "（同期基准 " + facts.Pct(s.bench.Value) + stratCite(*s.bench) + "）"
		}
		return out
	}
	var top []string
	var drag *btSeg
	for _, s := range segs {
		if s.ret == nil {
			continue
		}
		if s.label == btWorst {
			drag = s
			continue
		}
		top = append(top, segText(s))
	}
	if len(top) > 0 {
		lines = append(lines, "- 贡献最大的调仓："+strings.Join(top, "；")+"。")
	} else if sw, ok := plain[btSwitches]; ok && sw.Value <= 1 {
		lines = append(lines, "- 整段只建仓一次、没有再调仓"+stratCite(sw)+"，收益完全跟着指数走。")
	}
	if drag != nil {
		lines = append(lines, "- 拖累最大的一次："+segText(drag)+"。")
	}
	if exp, ok := plain[btExposure]; ok {
		line := "- 平均仓位 " + facts.Count(exp.Value) + "%" + stratCite(exp)
		if sw, ok := plain[btSwitches]; ok {
			line += "，目标仓位变动 " + facts.Count(sw.Value) + " 次" + stratCite(sw)
		}
		lines = append(lines, line+"。")
	}
	return strings.Join(lines, "\n")
}
