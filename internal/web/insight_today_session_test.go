package web

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"market-thermometer/internal/ai"
	"market-thermometer/internal/ai/facts"
	"market-thermometer/internal/ai/insight"
	"market-thermometer/internal/job"
	"market-thermometer/internal/store"
)

// v7 W1（X7）：盘前速览按交易日历判断今天是不是交易日。12-21（周一）08:28 的盘前速览写成“今日休市”：
// 周末扫过一轮，周一盘前的行情快照日期还是周日（12-20），以前由快照日期推出“休市”；现在按交易日历（只读）看今天。
// 注入时钟覆盖 4 个时刻：交易日 08:28、09:26、10:00，周六 10:00。
func TestTodayBriefHolidayFollowsCalendar(t *testing.T) {
	srv, _, _ := newTestServerWithStore(t)
	sunday := at("2026-12-20", 10, 0)
	cases := []struct {
		name     string
		now      time.Time
		snap     *job.HomeMarketSnapshot
		noTrades bool
		phase    string
		holiday  bool
	}{
		{"交易日 08:28（快照停在周日）", at("2026-12-21", 8, 28), &job.HomeMarketSnapshot{AsOf: sunday, Day: "2026-12-20"}, true, briefPhasePre, false},
		{"交易日 09:26（竞价撮合后）", at("2026-12-21", 9, 26), &job.HomeMarketSnapshot{AsOf: at("2026-12-21", 9, 26), Day: "2026-12-21"}, false, briefPhaseLive, false},
		{"交易日 09:26（竞价撮合了、扫描还没扫到成交）", at("2026-12-21", 9, 26), &job.HomeMarketSnapshot{AsOf: at("2026-12-18", 15, 0), Day: "2026-12-18"}, true, briefPhasePre, false},
		{"交易日 10:00", at("2026-12-21", 10, 0), &job.HomeMarketSnapshot{AsOf: at("2026-12-21", 10, 0), Day: "2026-12-21"}, false, briefPhaseLive, false},
		{"周六 10:00", at("2026-12-19", 10, 0), &job.HomeMarketSnapshot{AsOf: at("2026-12-19", 10, 0), Day: "2026-12-19"}, false, briefPhasePost, true},
		{"周六 10:00（服务一直开着，快照还是周五收盘）", at("2026-12-19", 10, 0), &job.HomeMarketSnapshot{AsOf: at("2026-12-18", 15, 6), Day: "2026-12-18"}, false, briefPhasePost, true},
		{"周五 16:00", at("2026-12-18", 16, 0), &job.HomeMarketSnapshot{AsOf: at("2026-12-18", 15, 6), Day: "2026-12-18"}, false, briefPhasePost, false},
		{"周六 10:00（扫描说还没有成交）", at("2026-12-19", 10, 0), &job.HomeMarketSnapshot{AsOf: at("2026-12-19", 10, 0), Day: "2026-12-19"}, true, briefPhasePost, true},
	}
	for _, c := range cases {
		srv.now = func() time.Time { return c.now }
		c.snap.Breadth = job.HomeBreadth{Up: 2000, Down: 1500, AmountSH: 1e11, AmountSZ: 1e11}
		phase := briefPhaseWithTrades(todayBriefPhaseAt(c.now, srv.tradingDayAt(context.Background(), c.now)), c.now, c.noTrades)
		if phase != c.phase {
			t.Fatalf("%s：时段 %s，应为 %s", c.name, phase, c.phase)
		}
		in := todayBriefInput{Phase: phase, HasMarket: true, NoTrades: c.noTrades, AsOf: c.now.Format("2006-01-02 15:04"),
			Up: c.snap.Breadth.Up, Down: c.snap.Breadth.Down}
		srv.briefAmountInput(&in, c.snap, c.noTrades)
		if in.Holiday != c.holiday {
			t.Fatalf("%s：Holiday=%v，应为 %v", c.name, in.Holiday, c.holiday)
		}
		p := todayBriefFacts(in)
		text := todayBriefRule(p) + "\n" + strings.Join(p.Notes, "\n")
		if hasHoliday := strings.Contains(text, "休市"); hasHoliday != c.holiday {
			t.Fatalf("%s：速览里“休市”出现=%v，应为 %v：\n%s", c.name, hasHoliday, c.holiday, text)
		}
		if c.phase == briefPhasePre && !slices.Contains(p.Notes, "今天还没开盘，市场数据是上一交易日收盘") {
			t.Fatalf("%s：盘前要写“还没开盘”：%v", c.name, p.Notes)
		}
		if c.holiday && (!slices.Contains(p.Notes, briefHolidayNote) || slices.Contains(p.Notes, "今天还没开盘，市场数据是上一交易日收盘")) {
			t.Fatalf("%s：休市日写休市，不写“还没开盘”：%v", c.name, p.Notes)
		}
	}
}

// v7 W1（X7）：开盘头 5 分钟（9:30–9:35）不写较上一交易日同一时刻的放量缩量；9:35 起照常。
func TestTodayBriefAmountWarmup(t *testing.T) {
	srv, _, _ := newTestServerWithStore(t)
	pts := []job.AmountPoint{{Minute: 9*60 + 30, Amount: 5.76e10}, {Minute: 9*60 + 35, Amount: 2e11}, {Minute: 10 * 60, Amount: 4e11}, {Minute: 15 * 60, Amount: 1.6e12}}
	srv.home.market.SeedAmountCurves("", nil, "2026-12-18", pts)
	for _, c := range []struct {
		hh, mm int
		same   bool
	}{{9, 30, false}, {9, 34, false}, {9, 35, true}, {10, 0, true}} {
		now := at("2026-12-21", c.hh, c.mm)
		srv.now = func() time.Time { return now }
		snap := &job.HomeMarketSnapshot{AsOf: now, Day: "2026-12-21", Breadth: job.HomeBreadth{AmountSH: 1.2e10, AmountSZ: 1.19e10}}
		in := todayBriefInput{Phase: briefPhaseLive, HasMarket: true}
		srv.briefAmountInput(&in, snap, false)
		if (in.SameChg != nil) != c.same {
			t.Fatalf("%02d:%02d：较上一交易日同一时刻 %v，应%s", c.hh, c.mm, in.SameChg, map[bool]string{true: "有", false: "没有"}[c.same])
		}
		if !c.same && strings.Contains(todayBriefRule(todayBriefFacts(in)), "缩量") {
			t.Fatalf("%02d:%02d：开盘头 5 分钟不写缩量", c.hh, c.mm)
		}
	}
}

// v7 W1：9:25 起速览按盘中写，但扫描还没扫到今天的成交时仍是盘前（不拿上一交易日收盘写“现在……”）；9:30 以后和其他时段不受影响。
func TestBriefPhaseWithTrades(t *testing.T) {
	for _, c := range []struct {
		hh, mm   int
		phase    string
		noTrades bool
		want     string
	}{
		{9, 25, briefPhaseLive, true, briefPhasePre},
		{9, 29, briefPhaseLive, true, briefPhasePre},
		{9, 26, briefPhaseLive, false, briefPhaseLive},
		{9, 30, briefPhaseLive, true, briefPhaseLive},
		{8, 28, briefPhasePre, true, briefPhasePre},
		{16, 0, briefPhasePost, true, briefPhasePost},
	} {
		if got := briefPhaseWithTrades(c.phase, at("2026-12-21", c.hh, c.mm), c.noTrades); got != c.want {
			t.Errorf("%02d:%02d %s noTrades=%v → %s，应为 %s", c.hh, c.mm, c.phase, c.noTrades, got, c.want)
		}
	}
	in := todayBriefInput{Phase: briefPhaseWithTrades(briefPhaseLive, at("2026-12-21", 9, 26), true), HasMarket: true, NoTrades: true, Up: 2000, Down: 1500, AsOf: "2026-12-18 15:00"}
	if text := todayBriefRule(todayBriefFacts(in)); strings.HasPrefix(text, "结论：现在") {
		t.Fatalf("还没扫到今天的成交时不写“现在……”：\n%s", text)
	}
}

// v7 H3：温度没算出（缺两维及以上）那天，今日速览照常复述规则仓位，并直说今天没有温度、缺哪几维，不编温度数字；规则句能过核对。
// 盘前、盘后的规则句里有仓位这一条（盘中只留前三条要点，仓位在第四条；说明照样进事实包给模型）。
func TestTodayBriefSaysNoTemperature(t *testing.T) {
	for _, phase := range []string{briefPhasePre, briefPhasePost} {
		in := briefInput(phase)
		in.Final, in.NoTrades = phase == briefPhasePost, phase == briefPhasePre
		in.Position.NoTemp, in.Position.NoTempDims = true, []string{"交投热度", "两融杠杆"}
		p := todayBriefFacts(in)
		if !slices.Contains(p.Notes, "今天的温度没算出（缺交投热度、两融杠杆），仓位建议按估值档与已有信号") {
			t.Fatalf("%s：要有说明：%v", phase, p.Notes)
		}
		text := todayBriefRule(p)
		if !strings.Contains(text, "仓位建议（规则）60%") || !strings.Contains(text, "今天的温度没算出（缺交投热度、两融杠杆）") || strings.Contains(text, "°") {
			t.Fatalf("%s：\n%s", phase, text)
		}
		mustCite(t, phase, p, text)
	}
	in := briefInput(briefPhaseLive)
	if text := todayBriefRule(todayBriefFacts(in)); strings.Contains(text, "温度没算出") {
		t.Fatalf("算出来的日子不写：\n%s", text)
	}
}

// v9 L13-A（v7 终审 P2-3）：沿用中的 AI 速览和最新数据方向相反时算过时（10:02 速览“放量 1.48%”、成交额格“缩量 −1.51%”）。
func TestTodayBriefOutdated(t *testing.T) {
	pack := func(same *float64, up, down int) *facts.Pack {
		in := briefInput(briefPhaseLive)
		in.SameChg, in.Up, in.Down = same, up, down
		return todayBriefFacts(in)
	}
	used := pack(fp(1.48), 3120, 1800).Facts
	for _, c := range []struct {
		name string
		now  *facts.Pack
		want bool
	}{
		{"放量变缩量", pack(fp(-1.51), 3120, 1800), true},
		{"仍放量，只是数值变了", pack(fp(3.2), 2900, 2000), false},
		{"涨多跌少变跌多涨少", pack(fp(1.5), 1900, 3000), true},
		{"没有可比的数", pack(nil, 3120, 1800), false},
	} {
		if got := todayBriefOutdated(used, c.now); got != c.want {
			t.Errorf("%s：%v，应为 %v", c.name, got, c.want)
		}
	}
}

// 主实例 2026-12-23 08:57（盘前）：报价还是 12-22 的，持仓盈亏却写成“今日盈亏 +1,393 元”。按报价自己的日期写。
func TestTodayBriefPnLDay(t *testing.T) {
	for _, c := range []struct {
		name, asOf, quote, phase string
		prev                     bool
	}{
		{"盘前，报价是昨天的", "2026-12-23T08:57:35+08:00", "2026-12-22 16:14:21", briefPhasePre, true},
		{"盘中", "2026-12-23T10:00:00+08:00", "2026-12-23 09:59:58", briefPhaseLive, false},
		{"午休", "2026-12-23T12:00:00+08:00", "2026-12-23 11:30:00", briefPhaseLive, false},
		{"收盘后", "2026-12-23T19:00:00+08:00", "2026-12-23 16:14:21", briefPhasePost, false},
		{"周六", "2026-12-26T10:00:00+08:00", "2026-12-25 16:14:21", briefPhasePost, true},
		{"没有报价时间", "2026-12-23T10:00:00+08:00", "", briefPhaseLive, false},
	} {
		md := &mydayResponse{AsOf: c.asOf, Counts: map[string]int{"mine": 2, "hold": 2}, Holdings: mydayHoldings{Available: true, Count: 2, DayPnL: fp(1393)},
			Rows: []mydayRow{{Group: mydayGroupHold, Code: "510300", QuoteTime: c.quote}, {Group: mydayGroupHold, Code: "000333", QuoteTime: ""}}}
		in := briefInput(c.phase)
		in.Mine, _ = briefMineFrom(md)
		p := todayBriefFacts(in)
		text := todayBriefRule(p)
		mustCite(t, c.name, p, text)
		if in.Mine.PnLPrev != c.prev || strings.Contains(text, tbPnL) == c.prev || strings.Contains(text, tbPnLPrev) != c.prev {
			t.Fatalf("%s：prev=%v\n%s", c.name, in.Mine.PnLPrev, text)
		}
	}
}

// 09:11 的空报价（今天的日期、涨跌全是 0）：速览不写持仓盈亏。
func TestTodayBriefPnLWaitsForAuction(t *testing.T) {
	for quoteTime, want := range map[string]bool{"2026-12-23 09:11:26": false, "2026-12-23 09:15:03": true, "2026-12-22 16:14:21": true} {
		md := &mydayResponse{AsOf: "2026-12-23T09:16:00+08:00", Counts: map[string]int{"mine": 1, "hold": 1}, Holdings: mydayHoldings{Available: true, Count: 1, DayPnL: fp(0)},
			Rows: []mydayRow{{Group: mydayGroupHold, Code: "510300", QuoteTime: quoteTime}}}
		if m, _ := briefMineFrom(md); (m.PnL != nil) != want {
			t.Errorf("%s：有盈亏=%v，应为 %v", quoteTime, m.PnL != nil, want)
		}
	}
}

// 9:10–9:15 混着两种报价：一只还是昨天的（9:10 前取过），一只已经是今天的空报价。看最新一条，不写盈亏；
// 前端 preOpenQuote.test.mjs、watchModel.test.mjs 有同一个组合。
func TestTodayBriefMixedPreOpenQuotes(t *testing.T) {
	md := &mydayResponse{AsOf: "2026-12-23T09:11:41+08:00", Counts: map[string]int{"mine": 2, "hold": 2}, Holdings: mydayHoldings{Available: true, Count: 2, DayPnL: fp(-660)},
		Rows: []mydayRow{{Group: mydayGroupHold, Code: "510300", QuoteTime: "2026-12-22 16:14:49"}, {Group: mydayGroupHold, Code: "000333", QuoteTime: "2026-12-23 09:11:26"}}}
	if m, _ := briefMineFrom(md); m.PnL != nil {
		t.Fatalf("混着昨天的报价时不写今日盈亏：%v", *m.PnL)
	}
}

// 个股涨跌也按报价自己的日期写：盘前、休市日是上一交易日的，9:11 的空报价不写，盘中、午休、收盘后是今天的。
func TestTodayBriefStockMoveDay(t *testing.T) {
	for _, c := range []struct {
		name, asOf, quote, phase, has, not string
	}{
		{"盘前", "2026-12-23T08:57:35+08:00", "2026-12-22 16:14:21", briefPhasePre, "望变电气 上一交易日 −7.03%", "今日涨跌幅"},
		{"9:11 空报价", "2026-12-23T09:11:41+08:00", "2026-12-23 09:11:26", briefPhasePre, "望变电气（", "涨跌幅"},
		{"盘中", "2026-12-23T10:00:00+08:00", "2026-12-23 09:59:58", briefPhaseLive, "望变电气 −7.03%", briefPrevDay + "大跌"},
		{"午休", "2026-12-23T12:00:00+08:00", "2026-12-23 11:30:00", briefPhaseLive, "望变电气 −7.03%", briefPrevDay + "大跌"},
		{"收盘后", "2026-12-23T19:00:00+08:00", "2026-12-23 16:14:21", briefPhasePost, "望变电气 −7.03%", briefPrevDay + "大跌"},
		{"周六", "2026-12-26T10:00:00+08:00", "2026-12-25 16:14:21", briefPhasePost, "上一交易日大跌", "今日涨跌幅"},
	} {
		md := &mydayResponse{AsOf: c.asOf, Counts: map[string]int{"mine": 1, "flagged": 1}, Rows: []mydayRow{{Group: mydayGroupWatch, Code: "603191", Name: "望变电气", Pct: fp(-0.0703), QuoteTime: c.quote,
			Flagged: true, Reasons: []mydayReason{{Kind: "move", Text: "大跌 7.0%", Sev: 2}}}}}
		in := briefInput(c.phase)
		in.Mine, _ = briefMineFrom(md)
		p := todayBriefFacts(in)
		text := todayBriefRule(p)
		mustCite(t, c.name, p, text)
		for _, f := range p.Facts {
			if strings.HasPrefix(f.Label, "望变电气") {
				text += "\n" + f.Label + f.Text
			}
		}
		if !strings.Contains(strings.ReplaceAll(citeRe.ReplaceAllString(text, ""), "**", ""), c.has) || strings.Contains(text, c.not) {
			t.Errorf("%s：应含 %q、不含 %q：\n%s", c.name, c.has, c.not, text)
		}
		if c.phase == briefPhasePre && strings.Contains(text, "今天有情况") {
			t.Errorf("%s：开盘前不写“今天有情况的”：\n%s", c.name, text)
		}
	}
}

var citeRe = regexp.MustCompile(`\[F\d+\]`)

func TestTodayBriefRejectsCachedPnL(t *testing.T) {
	pack := func(pnl *float64, prev bool) *facts.Pack {
		in := briefInput(briefPhasePost)
		in.Mine = briefMine{Total: 2, PnL: pnl, PnLPrev: prev}
		return todayBriefFacts(in)
	}
	for _, prev := range []bool{true, false} {
		full, waiting := pack(fp(800), prev), pack(nil, prev)
		if !todayBriefOutdated(full.Facts, waiting) || !todayBriefOutdated(waiting.Facts, full) {
			t.Error("待报价状态变化后不能沿用旧的持仓盈亏事实")
		}
		if !todayBriefOutdated(full.Facts, pack(fp(700), prev)) {
			t.Error("盘后日线订正了金额，不能再引用旧盈利")
		}
		if !todayBriefOutdated(full.Facts, pack(fp(800), !prev)) || todayBriefOutdated(full.Facts, full) {
			t.Error("持仓盈亏还要区分今日和上一交易日")
		}
	}
}

// Peek 只读缓存。只提供配置状态，任何模型调用都会使测试失败。
type briefCacheModel struct{ insight.Model }

func (briefCacheModel) Status() ai.Status { return ai.Status{EffectiveConfigured: true} }

func TestTodayBriefCacheLosesQuote(t *testing.T) {
	srv, _, st := newTestServerWithStore(t)
	now := time.Now()
	svc := insight.New(st, briefCacheModel{})
	svc.Now = func() time.Time { return now }
	in := briefInput(briefPhasePost)
	in.Mine = briefMine{Total: 2, PnL: fp(800)}
	for _, k := range srv.insights().Kinds() {
		if k.Name == todayBriefKind {
			k.Build = func(context.Context, string) (*facts.Pack, error) { return todayBriefFacts(in), nil }
			if err := svc.Register(k); err != nil {
				t.Fatal(err)
			}
		}
	}
	full := todayBriefFacts(in)
	snapshot, err := json.Marshal(full)
	if err != nil {
		t.Fatal(err)
	}
	_, err = st.SaveAIInsight(t.Context(), store.AIInsightRecord{Kind: todayBriefKind, Subject: briefPhasePost,
		FactsHash: full.Hash(), Mode: insight.ModeAI, Facts: string(snapshot), Text: todayBriefRule(full), CreatedAt: now.UnixMilli()})
	if err != nil {
		t.Fatal(err)
	}
	peek := func() insight.Insight {
		t.Helper()
		got, err := svc.Peek(t.Context(), todayBriefKind, briefPhasePost)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := peek(); got.Mode != insight.ModeAI || !strings.Contains(got.Text, tbPnL) {
		t.Fatalf("未命中完整报价的解读：%s", got.Text)
	}
	in.Mine.PnL = nil
	if got := peek(); got.Mode != insight.ModeRule || got.Fallback != insight.FallbackOutdated || strings.Contains(got.Text, tbPnL) {
		t.Fatalf("缺报不能复用旧金额：%s %s", got.Mode, got.Text)
	}
}
