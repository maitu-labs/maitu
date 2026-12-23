package main

// v8 的四个能力：财报日、一致预期、个股资讯、季度财务。数据按代码和当天日期确定性地生成，覆盖验收要看的几种情况：
//
//	AAPL  3 天后盘前财报（已确认）；有中文名，有资讯；季度财务 8 期，美元，最近一期营收 1,144.77 亿美元
//	NVDA  5 天后盘后财报（预估）
//	TSLA  财报日只有预估区间（2–6 天后）
//	MSFT  6 天后财报，盘前盘后与是否确认都不知道
//	BABA  ADR，人民币报表；财报在 40 天后（报价头不出）
//	TSM   新台币报表，EPS 预期币种不可靠
//	MULN  没有中文名（没有资讯）、没有一致预期、没有季度财务
//	指数、ETF 四样都没有
//
// 设置里的两个开关：
//   - legacy：按 0.1.1 运行，initialize 不报这四个能力（验版本错开、回滚后的旧数据）；
//   - down：逗号分隔的方法名（或 all），这些方法回 -32003（验“取不到”的各种写法）。只对这四个新方法有效，不影响报价。

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
)

var (
	baseCaps = []string{"meta", "calendar", "securities", "search", "quotes", "bars.daily", "bars.intraday", "actions"}
	v8Caps   = []string{"events", "estimates", "news", "financials"}
	v8Method = []string{"events.upcoming", "estimates.snapshot", "news.list", "financials.quarterly"}
)

// settings 是 initialize 收到的配置。
type settings struct {
	delayed map[string]bool
	legacy  bool
	down    map[string]bool
}

func parseSettings(cfg map[string]any) settings {
	list := func(key string) []string {
		v, _ := cfg[key].(string)
		var out []string
		for _, s := range strings.Split(v, ",") {
			if s = strings.TrimSpace(s); s != "" {
				out = append(out, s)
			}
		}
		return out
	}
	st := settings{delayed: map[string]bool{}, down: map[string]bool{}}
	for _, s := range list("delayed") {
		st.delayed[strings.ToUpper(s)] = true
	}
	for _, s := range list("down") {
		st.down[strings.ToLower(s)] = true
	}
	switch v, _ := cfg["legacy"].(string); strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		st.legacy = true
	}
	return st
}

func (st settings) capabilities() []string {
	if st.legacy {
		return baseCaps
	}
	return slices.Concat(baseCaps, v8Caps)
}

// handleV8 处理四个新方法；ok 为 false 表示不是新方法（或按 0.1.1 运行，当作不支持）。
func handleV8(method string, p map[string]any, st settings, now time.Time) (res any, rerr *rpcErr, ok bool) {
	if st.legacy || !slices.Contains(v8Method, method) {
		return nil, nil, false
	}
	if st.down["all"] || st.down[method] {
		return nil, &rpcErr{-32003, "假插件：按设置模拟上游不可用"}, true
	}
	symbol, _ := p["symbol"].(string)
	switch method {
	case "events.upcoming":
		return batch(p, func(s sec) map[string]any { return earnings(s, now) }), nil, true
	case "estimates.snapshot":
		return batch(p, func(s sec) map[string]any { return estimate(s, now) }), nil, true
	case "news.list":
		return map[string]any{"items": news(symbol, now)}, nil, true
	}
	limit := 8
	if v, _ := p["limit"].(float64); v >= 1 {
		limit = min(int(v), 12)
	}
	rows := financials(symbol, now)
	return map[string]any{"items": rows[:min(limit, len(rows))]}, nil, true
}

// batch：请求里的每个代码恰好落在 items 或 none（不认识的代码也算 none）。
func batch(p map[string]any, one func(sec) map[string]any) map[string]any {
	items, none := []map[string]any{}, []string{}
	raw, _ := p["symbols"].([]any)
	for _, r := range raw {
		sym := fmt.Sprint(r)
		if s, ok := find(sym); ok {
			if it := one(s); it != nil {
				items = append(items, it)
				continue
			}
		}
		none = append(none, sym)
	}
	return map[string]any{"items": items, "none": none, "pending": []string{}, "failed": []any{}}
}

// earnings 是一只的下一次财报；日期是美东日期。
func earnings(s sec, now time.Time) map[string]any {
	day := func(n int) string { return now.In(us.Location()).AddDate(0, 0, n).Format(time.DateOnly) }
	it := map[string]any{"symbol": s.Symbol, "type": "earnings", "source": "fake", "asOf": now.UTC().Format(time.RFC3339)}
	set := func(date, timing string, estimated any) map[string]any {
		it["date"], it["timing"], it["estimated"] = date, timing, estimated
		return it
	}
	switch s.Symbol {
	case "AAPL":
		return set(day(3), "bmo", false)
	case "NVDA":
		return set(day(5), "amc", true)
	case "TSLA":
		it["dateEnd"] = day(6)
		return set(day(2), "", true)
	case "MSFT":
		return set(day(6), "", nil)
	case "BABA", "TSM":
		return set(day(40), "bmo", true)
	}
	return nil
}

// reportCurrency 是财报币种；空串表示没有财报数据（指数、ETF、MULN）。
func reportCurrency(s sec) string {
	switch {
	case s.Type == "index" || s.Type == "etf" || s.Symbol == "MULN":
		return ""
	case s.Symbol == "TSM":
		return "TWD"
	case s.Type == "adr":
		return "CNY"
	}
	return "USD"
}

func estimate(s sec, now time.Time) map[string]any {
	cur := reportCurrency(s)
	if cur == "" {
		return nil
	}
	return map[string]any{"symbol": s.Symbol, "period": quarterEnds(now, 1)[0], "epsEstimate": round2(s.Base / 90), "revenueEstimate": revenue(s, 0) * 1.05,
		"currency": cur, "ratings": map[string]any{"strongBuy": 6, "buy": 20, "hold": 12, "sell": 4, "strongSell": 2},
		"targetMean": round2(s.Base * 1.12), "targetHigh": round2(s.Base * 1.4), "targetLow": round2(s.Base * 0.8), "targetCurrency": "USD",
		"asOf": now.UTC().Format(time.RFC3339), "source": "fake"}
}

func news(symbol string, now time.Time) []map[string]any {
	s, ok := find(symbol)
	if !ok || s.NameCn == "" || reportCurrency(s) == "" {
		return []map[string]any{}
	}
	titles := []string{s.NameCn + "发布新一季业绩指引（假资讯）", "分析师上调" + s.NameCn + "目标价（假资讯）", "某公司澄清与同业的合作传闻（假资讯，不相关）"}
	out := make([]map[string]any, 0, len(titles))
	for i, t := range titles {
		out = append(out, map[string]any{"id": fmt.Sprintf("fake-%s-%d", s.Symbol, i), "title": t, "url": "https://example.com/" + strings.ToLower(s.Symbol),
			"source": "假媒体", "publishedAt": now.Add(-time.Duration(i+1) * 3 * time.Hour).UnixMilli(), "lang": "zh"})
	}
	return out
}

// quarterEnds 返回早于 now 的最近 n 个季末，从新到旧（留 30 天给公司出财报）。
func quarterEnds(now time.Time, n int) []string {
	d := now.AddDate(0, 0, -30)
	first := time.Date(d.Year(), (d.Month()-1)/3*3+1, 1, 0, 0, 0, 0, time.UTC)
	out := make([]string, 0, n)
	for range n {
		out = append(out, first.AddDate(0, 0, -1).Format(time.DateOnly))
		first = first.AddDate(0, -3, 0)
	}
	return out
}

// revenue 是往前数第 back 个单季的营收；AAPL 最近一季固定为 1,144.77 亿美元，和真实数据、Y6 脚本对得上。
func revenue(s sec, back int) float64 {
	base := 1e9 * math.Max(s.Base, 1)
	if s.Symbol == "AAPL" {
		base = 114_477_000_000
	}
	return math.Round(base * math.Pow(0.97, float64(back)))
}

func financials(symbol string, now time.Time) []map[string]any {
	s, ok := find(symbol)
	cur := ""
	if ok {
		cur = reportCurrency(s)
	}
	if cur == "" {
		return []map[string]any{}
	}
	out := []map[string]any{}
	for i, end := range quarterEnds(now, 8) {
		rev := revenue(s, i)
		out = append(out, map[string]any{"periodEnd": end, "periodType": "Q", "revenue": rev, "revenueYoY": 11.7 - float64(i), "netIncome": math.Round(rev * 0.24),
			"netIncomeYoY": 8.4 - float64(i)*1.5, "eps": round2(s.Base / 100), "roe": 12.5, "grossMargin": 46.2, "currency": cur, "source": "fake"})
	}
	return out
}

func round2(v float64) float64 { return math.Round(v*100) / 100 }
