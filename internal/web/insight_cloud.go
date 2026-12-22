package web

import (
	"context"
	"errors"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"market-thermometer/internal/ai/facts"
	"market-thermometer/internal/ai/insight"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/store"
)

// v4 P6：云图一句话（kind=cloud_brief，方案 7.1、8.4）。
// 事实包与云图页同源：buildCloudModel（A 股全图、总市值口径）算出的涨平跌家数、成交额、一级行业涨跌与成交额居前的子行业；
// 收盘后再加“一级行业今日成交占比 vs 近 20 个交易日平均占比”，指出成交明显放大的行业（盘中只有半天的成交，不和全天比）。
// 规则版即可写出；配置模型后由 P2 地基生成 AI 版并逐个核对数字。只读：内存快照、本地行业成分、本地日线成交额。
// 只描述资金去向，不给方向判断与买卖建议（方向判断要进信号战绩，这里不做）。

const (
	cloudBriefUp         = "上涨家数"
	cloudBriefFlat       = "平盘家数"
	cloudBriefDown       = "下跌家数"
	cloudBriefAmount     = "A股成交额"
	cloudBriefMore       = "成交额较上一交易日同一时刻放量（沪深两市）"
	cloudBriefLess       = "成交额较上一交易日同一时刻缩量（沪深两市）"
	cloudBriefGainTag    = "（领涨一级行业涨跌幅）"
	cloudBriefLoseTag    = "（领跌一级行业涨跌幅）"
	cloudBriefBusyAmtTag = "（成交额居前子行业成交额）"
	cloudBriefBusyPctTag = "（成交额居前子行业涨跌幅）"
	cloudBriefShareTag   = "（一级行业今日成交占比）"
	cloudBriefAvgTag     = "（一级行业近 20 个交易日平均成交占比）"

	cloudShareDays     = 20
	cloudShareMinRatio = 1.3  // 今日占比 ≥ 近 20 日平均的 1.3 倍才算“明显放大”
	cloudShareMinToday = 0.01 // 今日占比不到 1% 的小行业不报（占比小，倍数容易虚高）
)

func init() {
	registerInsightKind(func(s *Server) insight.Kind {
		return insight.Kind{
			Name: "cloud_brief", Label: "云图一句话", DailyLimit: InsightLimitCloudBrief, Refresh: 30 * time.Minute,
			Instruction: "用一句话说清今天 A 股的钱往哪些行业走（涨跌家数、成交额最集中的子行业、领涨领跌的一级行业），再写 2–3 条要点；" +
				"事实包里有“近 20 个交易日平均成交占比”时，指出哪些一级行业成交占比明显异常。只描述资金去向，不判断后市、不给买卖建议；盘前要说明是上一交易日的数据。" +
				cloudBriefFirstSentence,
			Subject: func(v string) (string, error) {
				if v == "" || v == "cn" {
					return "cn", nil
				}
				return "", errors.New("云图一句话只支持 subject=cn（A 股全图）")
			},
			Build: s.cloudBriefPack,
			Rule:  cloudBriefRule,
		}
	})
}

// cloudBriefFirstSentence（v7 W1）：第一句就是结论。12-21 盘中卡片正文以“截至 2026-12-21 11:20 的盘中数据，……”开头，
// 左栏只露出两三行时看不到结论；时间和来源卡片上已经标了。
const cloudBriefFirstSentence = "第一句直接写结论（钱往哪里去、涨跌是普涨普跌还是分化），不要以“截至……”“根据……数据”“以下为……”这类交代时间或来源的话开头，时间和来源卡片上已经标明。"

// cloudBriefWarmupNote：开盘头 5 分钟不比成交额（与今日页、云图左栏同一个窗口，amountWarmup）。
const cloudBriefWarmupNote = "开盘头 5 分钟，成交额和上一交易日同一时刻对不齐，不比放量缩量"

// cloudBriefInput 是组事实包的全部输入（纯函数 cloudBriefFacts 的参数，便于单测）。
type cloudBriefInput struct {
	Model    cloudModel
	AsOf     string // 2006-01-02 15:04
	NoTrades bool
	// Warmup：扫描时刻在 9:30–9:35（amountWarmup），不给较上一交易日同一时刻的对比。
	Warmup bool
	// Delta 是沪深两市成交额较上一交易日同一时刻的差（元）；HasDelta=false 表示不可比。
	Delta    float64
	HasDelta bool
	// Shares 是收盘后才有的“今日 vs 近 20 日”成交占比（已按放大倍数筛过、降序）。
	Shares     []cloudShare
	ShareRange string // 近 20 日窗口，写进来源
}

type cloudShare struct {
	Code, Name string
	Today, Avg float64 // 小数
}

const cloudScanSource = "通达信全市场扫描（云图同源）"

// cloudBriefFacts 把云图模型压成事实包（纯函数）。涨跌幅按百分数存（UnitPct：2.09 = 2.09%）。
func cloudBriefFacts(in cloudBriefInput) *facts.Pack {
	p := facts.NewPack("cloud_brief", "cn")
	p.AsOf = in.AsOf
	m := in.Model
	if m.Count == 0 || len(m.Groups) == 0 {
		p.Empty, p.Reason = true, "今天还没有能归到行业的成交"
		return p
	}
	if in.NoTrades {
		p.Note("今天还没开盘，以下是上一交易日收盘的数据")
	}
	src := cloudScanSource
	p.Add(cloudBriefUp, float64(m.Breadth.Up), facts.UnitCount, in.AsOf, src)
	p.Add(cloudBriefFlat, float64(m.Breadth.Flat), facts.UnitCount, in.AsOf, src)
	p.Add(cloudBriefDown, float64(m.Breadth.Down), facts.UnitCount, in.AsOf, src)
	if m.Amount > 0 {
		p.Add(cloudBriefAmount, m.Amount, facts.UnitYuan, in.AsOf, src+"（含北交所）")
	}
	if in.Warmup && !in.NoTrades {
		p.Note(cloudBriefWarmupNote)
	}
	if in.HasDelta && !in.NoTrades && !in.Warmup && in.Delta != 0 {
		label := cloudBriefMore
		if in.Delta < 0 {
			label = cloudBriefLess
		}
		p.Add(label, math.Abs(in.Delta), facts.UnitYuan, in.AsOf, src+"（与上一交易日同一时刻比）")
	}
	groups := make([]*cloudNode, 0, len(m.Groups))
	for _, g := range m.Groups {
		if g.Code != cloudOther && g.Count > 0 {
			groups = append(groups, g)
		}
	}
	sort.SliceStable(groups, func(i, j int) bool { return groups[i].Pct > groups[j].Pct })
	est := false
	for i, g := range groups {
		if i >= 3 || g.Pct <= 0 {
			break
		}
		p.Add(g.Name+cloudBriefGainTag, pct2(g.Pct), facts.UnitPct, in.AsOf, src)
		est = est || g.Est
	}
	for i := 0; i < 3 && i < len(groups); i++ {
		g := groups[len(groups)-1-i]
		if g.Pct >= 0 {
			break
		}
		p.Add(g.Name+cloudBriefLoseTag, pct2(g.Pct), facts.UnitPct, in.AsOf, src)
		est = est || g.Est
	}
	var sectors []*cloudNode
	for _, g := range m.Groups {
		for _, c := range g.Children {
			if c.Code != cloudOther && c.Amount > 0 {
				sectors = append(sectors, c)
			}
		}
	}
	sort.SliceStable(sectors, func(i, j int) bool { return sectors[i].Amount > sectors[j].Amount })
	for i, c := range sectors {
		if i >= 3 {
			break
		}
		p.Add(c.Name+cloudBriefBusyAmtTag, c.Amount, facts.UnitYuan, in.AsOf, src)
		p.Add(c.Name+cloudBriefBusyPctTag, pct2(c.Pct), facts.UnitPct, in.AsOf, src)
		est = est || c.Est
	}
	for _, sh := range in.Shares {
		p.Add(sh.Name+cloudBriefShareTag, pct2(sh.Today), facts.UnitPct, in.AsOf, src)
		p.Add(sh.Name+cloudBriefAvgTag, pct2(sh.Avg), facts.UnitPct, in.ShareRange, "本地日线成交额（"+in.ShareRange+"）")
	}
	if est {
		p.Note("部分行业的涨跌是成分股按流通市值加权估算的（行业指数没取到）")
	}
	if m.NoSize > 0 {
		p.Note("有 " + strconv.Itoa(m.NoSize) + " 只股票缺市值（多为北交所），云图里面积按成交额折算")
	}
	return p
}

// cloudBriefRule 是云图一句话的规则模板（纯函数，单测覆盖；输出能过 facts.Cite 核对）。
func cloudBriefRule(p *facts.Pack) string {
	find := func(label string) (facts.Fact, bool) {
		for _, f := range p.Facts {
			if f.Label == label {
				return f, true
			}
		}
		return facts.Fact{}, false
	}
	cite := func(f facts.Fact) string { return "[" + f.ID + "]" }
	tagged := func(tag string) []facts.Fact {
		var out []facts.Fact
		for _, f := range p.Facts {
			if strings.HasSuffix(f.Label, tag) {
				out = append(out, f)
			}
		}
		return out
	}
	name := func(f facts.Fact, tag string) string { return strings.TrimSuffix(f.Label, tag) }

	var head strings.Builder
	head.WriteString("结论：")
	for _, n := range p.Notes {
		if strings.HasPrefix(n, "今天还没开盘") {
			head.WriteString("上一交易日")
			break
		}
	}
	up, okUp := find(cloudBriefUp)
	down, okDown := find(cloudBriefDown)
	if okUp && okDown {
		tone := "涨跌各半"
		switch {
		case up.Value >= 1.5*down.Value && up.Value > 0:
			tone = "普涨"
		case down.Value >= 1.5*up.Value && down.Value > 0:
			tone = "普跌"
		case up.Value > down.Value:
			tone = "涨的多"
		case down.Value > up.Value:
			tone = "跌的多"
		}
		flat := ""
		if f, ok := find(cloudBriefFlat); ok {
			flat = "、平盘 " + facts.Count(f.Value) + " 家" + cite(f)
		}
		head.WriteString(tone + "（上涨 " + facts.Count(up.Value) + " 家" + cite(up) + flat + "、下跌 " + facts.Count(down.Value) + " 家" + cite(down) + "）")
	}
	busyAmt := tagged(cloudBriefBusyAmtTag)
	busyPct := tagged(cloudBriefBusyPctTag)
	if len(busyAmt) > 0 {
		if okUp && okDown {
			head.WriteString("，")
		}
		var parts []string
		for i, f := range busyAmt {
			if i >= 2 {
				break
			}
			parts = append(parts, name(f, cloudBriefBusyAmtTag))
		}
		head.WriteString("成交最集中在" + strings.Join(parts, "、"))
		top := busyAmt[0]
		if len(busyPct) > 0 {
			top1 := busyPct[0]
			word := "涨"
			if top1.Value < 0 {
				word = "跌"
			}
			if math.Abs(top1.Value) < 0.005 {
				head.WriteString("；" + name(top, cloudBriefBusyAmtTag) + "成交最大（" + facts.Money(top.Value) + cite(top) + "），基本持平" + cite(top1))
			} else {
				head.WriteString("；" + name(top, cloudBriefBusyAmtTag) + "成交最大（" + facts.Money(top.Value) + cite(top) + "），" + word + " " + strings.TrimLeft(facts.Pct(top1.Value), "+−") + cite(top1))
			}
		}
	}
	head.WriteString("。")
	lines := []string{head.String()}

	var gain, lose []string
	for _, f := range tagged(cloudBriefGainTag) {
		gain = append(gain, name(f, cloudBriefGainTag)+" "+facts.Pct(f.Value)+cite(f))
	}
	for _, f := range tagged(cloudBriefLoseTag) {
		lose = append(lose, name(f, cloudBriefLoseTag)+" "+facts.Pct(f.Value)+cite(f))
	}
	if len(gain) > 0 || len(lose) > 0 {
		var parts []string
		if len(gain) > 0 {
			parts = append(parts, "领涨 "+strings.Join(gain, "、"))
		}
		if len(lose) > 0 {
			parts = append(parts, "领跌 "+strings.Join(lose, "、"))
		}
		lines = append(lines, "- 一级行业："+strings.Join(parts, "；")+"。")
	}
	if amount, ok := find(cloudBriefAmount); ok {
		line := "- A 股成交额 " + facts.Money(amount.Value) + cite(amount)
		if more, ok := find(cloudBriefMore); ok {
			line += "，较上一交易日同一时刻放量 " + facts.Money(more.Value) + cite(more)
		} else if less, ok := find(cloudBriefLess); ok {
			line += "，较上一交易日同一时刻缩量 " + facts.Money(less.Value) + cite(less)
		}
		lines = append(lines, line+"。")
	}
	if len(busyAmt) > 0 {
		var parts []string
		for i, f := range busyAmt {
			part := name(f, cloudBriefBusyAmtTag) + " " + facts.Money(f.Value) + cite(f)
			if i < len(busyPct) {
				part += "（" + facts.Pct(busyPct[i].Value) + cite(busyPct[i]) + "）"
			}
			parts = append(parts, part)
		}
		lines = append(lines, "- 成交额居前的子行业："+strings.Join(parts, "、")+"。")
	}
	shares := tagged(cloudBriefShareTag)
	avgs := tagged(cloudBriefAvgTag)
	if len(shares) > 0 && len(shares) == len(avgs) {
		var parts []string
		for i, f := range shares {
			parts = append(parts, name(f, cloudBriefShareTag)+" "+strings.TrimLeft(facts.Pct(f.Value), "+")+cite(f)+"（近 20 个交易日平均 "+strings.TrimLeft(facts.Pct(avgs[i].Value), "+")+cite(avgs[i])+"）")
		}
		lines = append(lines, "- 成交占比明显高于近 20 个交易日："+strings.Join(parts, "、")+"。")
	}
	return strings.Join(lines, "\n")
}

// cloudBriefPack 组“云图一句话”的事实包（只读）。首页扫描未运行时懒启动（同云图接口）。
func (s *Server) cloudBriefPack(ctx context.Context, subject string) (*facts.Pack, error) {
	s.startHome()
	p := facts.NewPack("cloud_brief", subject)
	st := s.home.market.Status()
	if st.Snapshot == nil {
		s.home.market.Kick()
		p.Empty, p.Reason = true, "正在扫描全市场行情（约 1 分钟），扫完就能写出云图一句话"
		if st.LastError != "" {
			p.Reason = "全市场行情暂时取不到（通达信排序行情），稍后自动重试"
		}
		return p, nil
	}
	snap := st.Snapshot
	cs := s.cloudState()
	primary, parent, l1Names, err := s.cloudIndustry(ctx, cs)
	if err != nil {
		return nil, err
	}
	if len(primary) == 0 {
		p.Empty, p.Reason = true, "缺行业分类：通达信行业板块成分还没有同步过，同步后才能按行业写云图一句话"
		return p, nil
	}
	model := buildCloudModel(cloudModelInput{Stocks: snap.Stocks, Primary: primary, Parent: parent, L1Names: l1Names,
		L2Pct: boardPctMap(snap.Boards), L1Pct: boardPctMap(snap.BoardsL1), Size: "mv"})
	in := cloudBriefInput{Model: model, AsOf: snap.AsOf.In(ds.Shanghai).Format("2006-01-02 15:04"), NoTrades: st.NoTrades, Warmup: amountWarmup(snap.AsOf)}
	if !st.NoTrades && !in.Warmup {
		if a := s.homeAmountFor(snap); a.Comparable && a.Today > 0 {
			in.Delta, in.HasDelta = a.Today-a.PrevSame, true
		}
	}
	// 盘中只有半天的成交，和近 20 个交易日的全天占比不可比：只在收盘后（或非交易时段）给。
	if cloudPhase(s.now(), snap) != "trading" && !st.NoTrades {
		if avg, rng := s.cloudShareBase(ctx, snap, primary, parent); len(avg) > 0 {
			in.Shares, in.ShareRange = pickCloudShares(model, avg), rng
		}
	}
	return cloudBriefFacts(in), nil
}

// pickCloudShares 挑出成交占比明显放大的一级行业（今日 ≥ 平均 × 1.3 且今日占比 ≥ 1%），按放大倍数降序取前 2 个。
func pickCloudShares(m cloudModel, avg map[string]float64) []cloudShare {
	if m.Amount <= 0 {
		return nil
	}
	var out []cloudShare
	for _, g := range m.Groups {
		base := avg[g.Code]
		if g.Code == cloudOther || base <= 0 {
			continue
		}
		today := g.Amount / m.Amount
		if today >= cloudShareMinToday && today >= base*cloudShareMinRatio {
			out = append(out, cloudShare{Code: g.Code, Name: g.Name, Today: today, Avg: base})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Today/out[i].Avg > out[j].Today/out[j].Avg })
	if len(out) > 2 {
		out = out[:2]
	}
	return out
}

// cloudShareBase 是一级行业近 20 个交易日的平均成交占比（行业合计 ÷ 全市场合计），按交易日缓存（一天只查一次库）。
func (s *Server) cloudShareBase(ctx context.Context, snap *job.HomeMarketSnapshot, primary map[string]store.Board, parent map[string]string) (map[string]float64, string) {
	day := snap.Day
	if v, ok := cloudShareCache.Load(s); ok {
		c := v.(*cloudShareEntry)
		c.mu.Lock()
		hit := c.day == day
		avg, rng := c.avg, c.rng
		c.mu.Unlock()
		if hit {
			return avg, rng
		}
	}
	before, _ := strconv.Atoi(strings.ReplaceAll(day, "-", ""))
	totals, from, to, err := s.store.RecentAmountTotals(ctx, before, cloudShareDays)
	if err != nil || from == 0 {
		return nil, ""
	}
	sums := map[string]float64{}
	var all float64
	covered := 0
	for code, amount := range totals {
		if _, ok := snap.Stocks[code]; !ok {
			continue // 场内基金等不在全市场扫描里的不算进分母，与今天的占比同一口径
		}
		covered++
		all += amount
		if ind, ok := primary[code]; ok {
			if l1 := parent[ind.Code]; l1 != "" {
				sums[l1] += amount
			}
		}
	}
	// v9 L13-C：全市场日线补齐前只有一部分股票，平均占比不能代表全市场：不给，也不缓存。
	if float64(covered) < job.HealthStockCoverageOK*float64(len(snap.Stocks)) {
		return nil, ""
	}
	avg := map[string]float64{}
	if all > 0 {
		for code, sum := range sums {
			avg[code] = sum / all
		}
	}
	rng := "近 20 个交易日 " + formatDayInt(from) + " 至 " + formatDayInt(to)
	v, _ := cloudShareCache.LoadOrStore(s, &cloudShareEntry{})
	c := v.(*cloudShareEntry)
	c.mu.Lock()
	c.day, c.avg, c.rng = day, avg, rng
	c.mu.Unlock()
	return avg, rng
}

type cloudShareEntry struct {
	mu  sync.Mutex
	day string
	avg map[string]float64
	rng string
}

// cloudShareCache 挂在包级表上（按 *Server 区分），与 cloudStates 同样的做法：不改 server.go。
var cloudShareCache sync.Map
