package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"market-thermometer/internal/ai/facts"
	"market-thermometer/internal/ai/insight"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/store"
)

// v4 P2：AI 解读接口（方案 8.2、8.3）。
//   - GET  /api/ai/insight?kind=&subject=  读缓存；没有可用的 AI 版时返回规则版，并在后台排队生成（pending=true）；
//   - POST /api/ai/insight {kind,subject,force}  按需生成；force=true 为“重新生成”，计入当日额度；
//   - GET  /api/ai/usage  今日按位置的次数与上限、本月 token 与估算费用；
//   - PUT  /api/ai/usage/limits {limits:{kind:n}}  调整按位置的每日上限（设置页用）。
//
// 页面包注册自己的解读位置：在 internal/web/insight_<页面>.go 里
//
//	func init() { registerInsightKind(func(s *Server) insight.Kind { … }) }
//
// 事实包构建必须只读；规则模板是纯函数，输出“结论：…”加若干“- …”要点，数字带 [F#] 引用。

// 按位置的默认每日上限（方案 8.3）。页面包注册时用这里的常量，设置页可调。
const (
	InsightLimitTodayBrief   = 6   // 首页今日一句话
	InsightLimitNewsDigest   = 200 // 资讯摘要与影响判断
	InsightLimitStockDiag    = 30  // 个股 AI 诊断
	InsightLimitStockToday   = 100 // 个股“今天发生了什么”
	InsightLimitCloudBrief   = 10  // 云图一句话
	InsightLimitScreenerNL   = 50  // 一句话选股转条件
	InsightLimitBacktestNote = 20  // 回测 / 战绩解释
	// v6-W4a：一句话建策略（规则解析和命中缓存不计次）。
	InsightLimitStrategyDraft = 30
)

// 估算费用用的单价（元 / 百万 token），按国内 OpenAI 兼容服务公开价量级；以服务商账单为准。
const (
	insightPriceIn  = 2.0
	insightPriceOut = 8.0
)

type aiInsightState struct {
	once sync.Once
	svc  *insight.Service
}

var (
	insightKindsMu sync.Mutex
	insightKinds   []func(s *Server) insight.Kind
)

// registerInsightKind 由各页面包的 init() 调用，登记一个解读位置。
func registerInsightKind(fn func(s *Server) insight.Kind) {
	insightKindsMu.Lock()
	insightKinds = append(insightKinds, fn)
	insightKindsMu.Unlock()
}

// insights 返回本服务的解读生成器（懒加载，注册全部位置）。
func (s *Server) insights() *insight.Service {
	s.aiInsight.once.Do(func() {
		svc := insight.New(s.store, s.ai)
		svc.System = aiCopilotSystem
		svc.Now = func() time.Time { return s.now() }
		svc.Background = s.goBackground
		// 核对器作废阈值（删除句子占比，默认 1/3）可用环境变量调整，核对太严时不用改代码。
		if v, err := strconv.ParseFloat(strings.TrimSpace(os.Getenv("MT_AI_CITE_VOID_RATIO")), 64); err == nil && v > 0 && v < 1 {
			svc.CiteOptions.VoidRatio = v
		}
		insightKindsMu.Lock()
		fns := append([]func(s *Server) insight.Kind(nil), insightKinds...)
		insightKindsMu.Unlock()
		for _, fn := range fns {
			if err := svc.Register(fn(s)); err != nil {
				panic(err) // 编程错误：名称重复或缺少模板
			}
		}
		s.aiInsight.svc = svc
	})
	return s.aiInsight.svc
}

func writeInsightErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, insight.ErrUnknownKind), errors.Is(err, insight.ErrBadSubject):
		writeErr(w, http.StatusBadRequest, err.Error())
	default:
		writeInternal(w, http.StatusInternalServerError, err)
	}
}

func (s *Server) aiInsightGet(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	svc := s.insights()
	in, err := svc.Peek(r.Context(), strings.TrimSpace(q.Get("kind")), q.Get("subject"))
	if err != nil {
		writeInsightErr(w, err)
		return
	}
	if in.Pending {
		svc.Enqueue(in.Kind, in.Subject) // 已在生成时返回 false，前端照样轮询
	}
	writeJSON(w, http.StatusOK, in)
}

func (s *Server) aiInsightPost(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Kind    string `json:"kind"`
		Subject string `json:"subject"`
		Force   bool   `json:"force"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "解读请求无效")
		return
	}
	in, err := s.insights().Generate(r.Context(), strings.TrimSpace(req.Kind), req.Subject, req.Force)
	if err != nil {
		writeInsightErr(w, err)
		return
	}
	if req.Force {
		s.audit(r.Context(), "ai.insight.regenerate", in.Kind+":"+in.Subject, map[string]any{"mode": in.Mode, "fallback": in.Fallback})
	}
	writeJSON(w, http.StatusOK, in)
}

type aiUsageKindView struct {
	Kind         string `json:"kind"`
	Label        string `json:"label"`
	Used         int    `json:"used"`
	Limit        int    `json:"limit"`
	DefaultLimit int    `json:"defaultLimit"`
	store.AIInsightUsage
}

type aiUsageView struct {
	Day        string            `json:"day"`
	Month      string            `json:"month"`
	Configured bool              `json:"configured"`
	Model      string            `json:"model,omitempty"`
	Chat       map[string]int    `json:"chat"` // used / limit（对话 token 暂未统计）
	Kinds      []aiUsageKindView `json:"kinds"`
	MonthTotal struct {
		store.AIInsightUsage
		CostYuan float64 `json:"costYuan"`
	} `json:"monthTotal"`
	Pricing map[string]any `json:"pricing"`
	Note    string         `json:"note"`
}

func (s *Server) aiUsage(ctx context.Context) (aiUsageView, error) {
	svc := s.insights()
	now := s.now().In(ds.Shanghai)
	day := now.Format(time.DateOnly)
	monthStart := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, ds.Shanghai)
	st := s.ai.Status()
	view := aiUsageView{Day: day, Month: now.Format("2006-01"), Configured: st.EffectiveConfigured, Model: st.EffectiveModel, Kinds: []aiUsageKindView{}}
	settings, _ := s.ai.Resolve()
	chatUsed, err := s.store.AIUsage(ctx, day, "chat")
	if err != nil {
		return view, err
	}
	chatLimit := settings.DailyLimit
	if chatLimit <= 0 {
		chatLimit = 100
	}
	view.Chat = map[string]int{"used": chatUsed, "limit": chatLimit}
	month, err := s.store.AIInsightUsageSince(ctx, monthStart)
	if err != nil {
		return view, err
	}
	for _, k := range svc.Kinds() {
		used, err := s.store.AIUsage(ctx, day, insight.UsageKey(k.Name))
		if err != nil {
			return view, err
		}
		view.Kinds = append(view.Kinds, aiUsageKindView{Kind: k.Name, Label: k.Label, Used: used, Limit: svc.Limit(ctx, k.Name), DefaultLimit: k.DailyLimit, AIInsightUsage: month[k.Name]})
	}
	kinds := make([]string, 0, len(month))
	for kind := range month {
		kinds = append(kinds, kind)
	}
	sort.Strings(kinds)
	for _, kind := range kinds { // 含已下线位置的历史调用
		u := month[kind]
		view.MonthTotal.Calls += u.Calls
		view.MonthTotal.TokensIn += u.TokensIn
		view.MonthTotal.TokensOut += u.TokensOut
		view.MonthTotal.Estimated = view.MonthTotal.Estimated || u.Estimated
	}
	view.MonthTotal.CostYuan = float64(int((float64(view.MonthTotal.TokensIn)*insightPriceIn+float64(view.MonthTotal.TokensOut)*insightPriceOut)/1e6*100+0.5)) / 100
	view.Pricing = map[string]any{"inputPerMillion": insightPriceIn, "outputPerMillion": insightPriceOut, "currency": "元"}
	view.Note = "费用按输入每百万 token 约 2 元、输出约 8 元估算，以服务商账单为准；estimated=true 表示服务商没有返回用量、按字数估算；对话的 token 暂未统计，只计次数"
	return view, nil
}

func (s *Server) aiUsageGet(w http.ResponseWriter, r *http.Request) {
	view, err := s.aiUsage(r.Context())
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) aiUsageLimitsSave(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Limits map[string]int `json:"limits"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&req); err != nil || len(req.Limits) == 0 {
		writeErr(w, http.StatusBadRequest, "上限设置无效")
		return
	}
	known := map[string]bool{}
	for _, k := range s.insights().Kinds() {
		known[k.Name] = true
	}
	for kind, limit := range req.Limits {
		if !known[kind] {
			writeErr(w, http.StatusBadRequest, "未知的解读位置："+kind)
			return
		}
		if limit < 0 || limit > 1000 {
			writeErr(w, http.StatusBadRequest, "每日上限须为 0–1000（0 表示停用该位置的 AI 解读）")
			return
		}
	}
	if err := s.store.SetAIInsightLimits(r.Context(), req.Limits); err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	detail := map[string]any{}
	for k, v := range req.Limits {
		detail[k] = v
	}
	s.audit(r.Context(), "ai.insight.limits", "ai_insight_limit", detail)
	s.aiUsageGet(w, r)
}

// ---- 示范位置：AI 工作台“今日市场一句话”（kind=market_brief）----

const (
	briefUp        = "上涨家数"
	briefDown      = "下跌家数"
	briefLimitUp   = "涨停家数"
	briefLimitDown = "跌停家数"
	briefAmount    = "沪深成交额"
	briefAmountChg = "成交额较上一交易日同一时刻"
	briefUpInd     = "上涨行业数"
	briefDownInd   = "下跌行业数"
	briefGainerTag = "（领涨行业）"
	briefLoserTag  = "（领跌行业）"
	briefIndexTag  = "（指数涨跌幅）"
)

func init() {
	registerInsightKind(func(s *Server) insight.Kind {
		return insight.Kind{
			Name: "market_brief", Label: "今日市场一句话", DailyLimit: InsightLimitTodayBrief, Refresh: time.Hour,
			Instruction: "用一句话概括今天 A 股市场（涨跌家数、成交额与较昨日变化、指数与行业强弱），再写 2–3 条要点；盘前要说明是上一交易日的数据。",
			Subject: func(v string) (string, error) {
				if v == "" || v == "cn" {
					return "cn", nil
				}
				return "", errors.New("今日市场一句话只支持 subject=cn")
			},
			Build: s.marketBriefPack,
			Rule:  marketBriefRule,
		}
	})
}

// marketBriefPack 组“今日市场一句话”的事实包：首页全市场扫描（家数、成交额、较昨日同一时刻）、
// 指数报价、行业涨跌（行业热力同源）与数据健康缺口。只读；首页扫描未运行时懒启动（同首页接口）。
func (s *Server) marketBriefPack(ctx context.Context, subject string) (*facts.Pack, error) {
	s.startHome()
	p := facts.NewPack("market_brief", subject)
	st := s.home.market.Status()
	if st.Snapshot == nil {
		s.home.market.Kick()
		p.Empty, p.Reason = true, "正在扫描全市场行情（约 1 分钟），扫完就能写出今日市场一句话"
		if st.LastError != "" {
			p.Reason = "全市场行情暂时取不到（通达信排序行情），稍后自动重试"
		}
		return p, nil
	}
	snap := st.Snapshot
	asOf := snap.AsOf.In(ds.Shanghai).Format("2006-01-02 15:04")
	p.AsOf = asOf
	const scan = "通达信全市场扫描"
	if st.NoTrades {
		p.Note("今天还没开盘，以下是上一交易日收盘的数据")
	}
	b := snap.Breadth
	p.Add(briefUp, float64(b.Up), facts.UnitCount, asOf, scan)
	p.Add(briefDown, float64(b.Down), facts.UnitCount, asOf, scan)
	p.Add(briefLimitUp, float64(b.LimitUp), facts.UnitCount, asOf, scan)
	p.Add(briefLimitDown, float64(b.LimitDown), facts.UnitCount, asOf, scan)
	amount := b.AmountSH + b.AmountSZ
	if amount > 0 {
		p.Add(briefAmount, amount, facts.UnitYuan, asOf, scan)
		if a := s.homeAmountFor(snap); a.Comparable && !st.NoTrades {
			if r, ok := a.Change(); ok {
				p.Add(briefAmountChg, r*100, facts.UnitPct, asOf, scan+"（与上一交易日同一时刻比）")
			}
		}
	}
	maxAge := time.Minute
	if isCNTradingSession(s.now()) {
		maxAge = 10 * time.Second
	}
	indices, idxAt, _ := s.indexQuotes(ctx, maxAge)
	idxAsOf := asOf
	if !idxAt.IsZero() {
		idxAsOf = idxAt.In(ds.Shanghai).Format("2006-01-02 15:04")
	}
	for _, q := range indices {
		if q.Price > 0 && q.PreClose > 0 {
			p.Add(q.Name+briefIndexTag, pct2(q.Pct), facts.UnitPct, idxAsOf, "实时行情（腾讯）")
		}
	}
	if cloud, err := s.marketCloudSummary(ctx, 3); err == nil && cloud.Available {
		const src = "通达信行业板块（全市场扫描汇总）"
		p.Add(briefUpInd, float64(cloud.UpGroups), "个", asOf, src)
		p.Add(briefDownInd, float64(cloud.DownGroups), "个", asOf, src)
		for _, g := range cloud.TopGainers {
			if g.PctPct > 0 {
				p.Add(g.Name+briefGainerTag, g.PctPct, facts.UnitPct, asOf, src)
			}
		}
		for _, g := range cloud.TopLosers {
			if g.PctPct < 0 {
				p.Add(g.Name+briefLoserTag, g.PctPct, facts.UnitPct, asOf, src)
			}
		}
	} else if err == nil && cloud.Reason != "" {
		p.Note("行业数据暂缺：" + cloud.Reason)
	}
	if health := s.cachedDataHealth(ctx); health.Problems > 0 {
		var labels []string
		for _, d := range health.Domains {
			if d.Status != "ok" && !d.Syncing && !d.Minor && len(labels) < 4 {
				labels = append(labels, d.Label)
			}
		}
		if len(labels) > 0 {
			p.Note("数据健康提示：" + strings.Join(labels, "、") + "不完整，相关结论仅供参考")
		}
	}
	return p, nil
}

// marketBriefRule 是“今日市场一句话”的规则模板（纯函数，单测覆盖）。
func marketBriefRule(p *facts.Pack) string {
	find := func(label string) (facts.Fact, bool) {
		for _, f := range p.Facts {
			if f.Label == label {
				return f, true
			}
		}
		return facts.Fact{}, false
	}
	cite := func(f facts.Fact) string { return "[" + f.ID + "]" }
	var head strings.Builder
	head.WriteString("结论：")
	for _, n := range p.Notes {
		if strings.HasPrefix(n, "今天还没开盘") {
			head.WriteString("上一交易日")
			break
		}
	}
	up, okUp := find(briefUp)
	down, okDown := find(briefDown)
	wroteBreadth := okUp && okDown
	if wroteBreadth {
		tone := "涨跌互现"
		switch {
		case up.Value >= 1.5*down.Value && up.Value > 0:
			tone = "普涨"
		case down.Value >= 1.5*up.Value && down.Value > 0:
			tone = "普跌"
		case up.Value > down.Value:
			tone = "涨多跌少"
		case down.Value > up.Value:
			tone = "跌多涨少"
		}
		head.WriteString("上涨 " + facts.Count(up.Value) + " 家" + cite(up) + "、下跌 " + facts.Count(down.Value) + " 家" + cite(down) + "，" + tone)
	}
	if amount, ok := find(briefAmount); ok {
		if wroteBreadth {
			head.WriteString("；")
		}
		head.WriteString("沪深成交额 " + facts.Money(amount.Value) + cite(amount))
		if chg, ok := find(briefAmountChg); ok {
			word := "放量"
			if chg.Value < 0 {
				word = "缩量"
			}
			head.WriteString("，较上一交易日同一时刻" + word + " " + strings.TrimLeft(facts.Pct(chg.Value), "+−") + cite(chg))
		}
	}
	head.WriteString("。")
	lines := []string{head.String()}

	var idx []string
	for _, f := range p.Facts {
		if name, ok := strings.CutSuffix(f.Label, briefIndexTag); ok && len(idx) < 4 {
			idx = append(idx, name+" "+facts.Pct(f.Value)+cite(f))
		}
	}
	if len(idx) > 0 {
		lines = append(lines, "- 指数："+strings.Join(idx, "，")+"。")
	}
	limitUp, ok1 := find(briefLimitUp)
	limitDown, ok2 := find(briefLimitDown)
	if ok1 && ok2 {
		lines = append(lines, "- 涨停 "+facts.Count(limitUp.Value)+" 家"+cite(limitUp)+"，跌停 "+facts.Count(limitDown.Value)+" 家"+cite(limitDown)+"。")
	}
	var gain, lose []string
	for _, f := range p.Facts {
		if name, ok := strings.CutSuffix(f.Label, briefGainerTag); ok {
			gain = append(gain, name+" "+facts.Pct(f.Value)+cite(f))
		}
		if name, ok := strings.CutSuffix(f.Label, briefLoserTag); ok {
			lose = append(lose, name+" "+facts.Pct(f.Value)+cite(f))
		}
	}
	if len(gain) > 0 || len(lose) > 0 {
		parts := []string{}
		if len(gain) > 0 {
			parts = append(parts, "领涨 "+strings.Join(gain, "、"))
		}
		if len(lose) > 0 {
			parts = append(parts, "领跌 "+strings.Join(lose, "、"))
		}
		line := "- 行业：" + strings.Join(parts, "；")
		upInd, okA := find(briefUpInd)
		downInd, okB := find(briefDownInd)
		if okA && okB {
			line += "；上涨行业 " + facts.Count(upInd.Value) + " 个" + cite(upInd) + "、下跌 " + facts.Count(downInd.Value) + " 个" + cite(downInd)
		}
		lines = append(lines, line+"。")
	}
	for _, n := range p.Notes {
		if strings.HasPrefix(n, "数据健康提示") || strings.HasPrefix(n, "行业数据暂缺") {
			lines = append(lines, "- 部分数据不完整，结论仅供参考，详见“依据”。")
			break
		}
	}
	return strings.Join(lines, "\n")
}
