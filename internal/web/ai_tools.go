package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"market-thermometer/internal/ai/tools"
	"market-thermometer/internal/backtest"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/datasource/csindex"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/sim"
	"market-thermometer/internal/store"
)

// P10-B2：AI 副驾与 mt mcp 共用的只读工具后端。全部复用现有查询能力，并刻意避开会写库的路径：
//   - 模拟盘用 job.PreviewSim（内存回放，不保存撮合结果），不用 LoadSim；
//   - 估值雷达只读本地缓存序列（readRadarRows），不触发联网刷新落库；
//   - 自定义回测 refresh=false（不联网刷新指数），拒绝外部插件策略与轮动；
//   - 选股器、行业归因复用现有 GET 处理函数（内部调用，不经网络、不带 refresh）。

// AIToolRegistry 返回本服务的只读工具注册表（懒加载、全局共享）。
func (s *Server) AIToolRegistry() *tools.Registry {
	s.aiToolsOnce.Do(func() { s.aiTools = tools.NewReadOnlyRegistry(aiToolBackend{s}) })
	return s.aiTools
}

type aiToolBackend struct{ s *Server }

// externalSafeKeys 是外部结构化数据中可原样输出的结构性键（日期、代码、来源标识）；其余字符串一律按不可信文本包裹。
var externalSafeKeys = []string{"date", "code", "source", "month", "period", "questionTime", "answerTime", "tenors", "prevDate", "id", "asOf", "fetchedAt", "market", "time"}

var _ tools.Backend = aiToolBackend{}

// innerGET 以内部请求调用现有只读 GET 处理函数并解码 JSON；非 200 时返回可展示的错误。
func (s *Server) innerGET(ctx context.Context, handler http.HandlerFunc, target string, path map[string]string, out any) error {
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "http://internal"+target, nil)
	for k, v := range path {
		req.SetPathValue(k, v)
	}
	rec := httptest.NewRecorder()
	handler(rec, req)
	if rec.Code != http.StatusOK {
		var e struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &e)
		if rec.Code >= 500 || e.Error == "" {
			return errors.New("内部查询失败")
		}
		return &tools.UserError{Msg: e.Error}
	}
	return json.NewDecoder(rec.Body).Decode(out)
}

func pick(m map[string]any, keys ...string) map[string]any {
	out := map[string]any{}
	for _, k := range keys {
		if v, ok := m[k]; ok && v != nil {
			out[k] = v
		}
	}
	return out
}

func lastN[T any](items []T, n int) []T {
	if len(items) > n {
		return items[len(items)-n:]
	}
	return items
}

func (b aiToolBackend) MarketOverview(ctx context.Context) (any, error) {
	s := b.s
	out := map[string]any{}
	var ov map[string]any
	if err := s.innerGET(ctx, s.overview, "/api/overview", nil, &ov); err == nil {
		thermo := pick(ov, "index", "paramsName", "phase", "raw", "position", "last")
		if prev, ok := ov["prev"].(map[string]any); ok {
			thermo["prev"] = pick(prev, "date", "close", "tS", "v", "tier")
		}
		if events, ok := ov["recentEvents"].([]any); ok {
			thermo["recentEvents"] = events[:min(len(events), 3)]
		}
		out["thermometer"] = thermo
	} else {
		out["thermometer"] = map[string]any{"error": err.Error()}
	}
	now := s.now()
	from := now.In(ds.Shanghai).AddDate(-10, 0, 0)
	to, _ := time.Parse(time.DateOnly, ds.LatestFinalDate(now))
	rows := make([][]csindex.Row, len(radarIndices))
	for i, def := range radarIndices {
		rows[i] = s.readRadarRows(ctx, def, from, to)
	}
	radar := s.radarResponse(ctx, now, rows)
	items := make([]map[string]any, 0, len(radar.Items))
	for _, it := range radar.Items {
		if it.Error != "" || it.Date == "" {
			continue
		}
		items = append(items, map[string]any{
			"name": it.Name, "date": it.Date, "close": round4(it.Close), "pe": roundPtr(it.PE), "pePct5Y": roundPtr(it.PEPct5Y), "pePct10Y": roundPtr(it.PEPct10Y),
			"erp": roundPtr(it.ERP), "tier": it.Tier, "ret20d": roundPtr(it.Ret20D), "ret250d": roundPtr(it.Ret250D), "ma200Dist": roundPtr(it.MA200Dist),
		})
	}
	out["valuationRadar"] = map[string]any{"bondY10": roundPtr(radar.BondY10), "items": items, "note": "本地缓存序列；PE 分位 0–100，ERP 为百分点，涨跌与 ma200Dist 为小数"}
	if breadth, err := s.loadMarketBreadth(ctx); err == nil {
		if breadth.Sufficient {
			out["breadth"] = map[string]any{"asOf": breadth.AsOf, "stockCount": breadth.StockCount, "distribution": breadth.Distribution, "movingAverage": breadth.MovingAverage}
		} else {
			// 样本不足时不给分布数字，避免模型把几只股票的涨跌当成全市场赚钱效应。
			out["breadth"] = map[string]any{"asOf": breadth.AsOf, "sufficient": false, "reason": breadth.Reason}
		}
	} else {
		out["breadth"] = map[string]any{"error": "市场广度暂不可用"}
	}
	if s.tdxMonitor != nil {
		var unusual, top struct {
			Available bool             `json:"available"`
			Warming   bool             `json:"warming"`
			Stale     bool             `json:"stale"`
			Reason    string           `json:"reason"`
			Items     []map[string]any `json:"items"`
		}
		if err := s.innerGET(ctx, s.tdxUnusual, "/api/tdx/unusual?limit=8&mine=1", nil, &unusual); err == nil {
			// 异动描述来自通达信协议文本：每条压成一行并按不可信文本包裹。warming 时列表为空不代表没有异动。
			lines := []tools.Untrusted{}
			for _, it := range unusual.Items {
				lines = append(lines, tools.Untrusted(fmt.Sprintf("%v %v %v：%v", it["time"], it["code"], it["name"], it["text"])))
			}
			out["tdxUnusual"] = map[string]any{"available": unusual.Available, "warming": unusual.Warming, "stale": unusual.Stale, "reason": unusual.Reason, "items": lines}
		}
		if err := s.innerGET(ctx, s.tdxTopBoard, "/api/tdx/top-board?type=rise&limit=8", nil, &top); err == nil {
			lines := []string{}
			for _, it := range top.Items {
				lines = append(lines, tools.SanitizeUntrustedText(fmt.Sprintf("%v %v 价 %v 涨 %v%%", it["code"], it["name"], it["price"], it["value"]), 60))
			}
			out["tdxTopRise"] = map[string]any{"available": top.Available, "reason": top.Reason, "items": lines}
		}
	}
	return out, nil
}

func round4(v float64) float64 { return math.Round(v*1e4) / 1e4 }

func roundPtr(v *float64) any {
	if v == nil || math.IsNaN(*v) || math.IsInf(*v, 0) {
		return nil
	}
	return round4(*v)
}

func (b aiToolBackend) StockProfile(ctx context.Context, code string, withFlow bool) (any, error) {
	s := b.s
	kind := ds.KindOf(code)
	out := map[string]any{"code": code, "kind": kind}
	if q, err := s.loadSecurityQuote(ctx, kind, code); err == nil {
		out["quote"] = map[string]any{"name": q.Name, "price": q.Price, "preClose": q.PreClose, "changePct": q.ChangePct, "amount": q.Amount, "date": q.Date, "time": q.Time, "source": q.Source}
	} else if bars, err := s.store.StockBars(ctx, code, ""); err == nil && len(bars) > 0 {
		last := bars[len(bars)-1]
		out["quote"] = map[string]any{"price": last.Close, "date": last.Date, "source": "本地日线（实时行情不可用）"}
	}
	var screen struct {
		AsOf  string              `json:"asOf"`
		Items []store.ScreenerRow `json:"items"`
	}
	if err := s.innerGET(ctx, s.screener, "/api/screener?kind=all&limit=10&q="+url.QueryEscape(code), nil, &screen); err == nil {
		for _, row := range screen.Items {
			if row.Code == code {
				row.FactorScores = nil
				out["valuation"] = row
				out["valuationAsOf"] = screen.AsOf
				break
			}
		}
	}
	if _, ok := out["quote"]; !ok && out["valuation"] == nil {
		return nil, &tools.UserError{Msg: "本地没有 " + code + " 的行情数据，请先在数据同步页补齐"}
	}
	if industry, ok, err := s.store.StockPrimaryIndustry(ctx, code); err == nil && ok {
		out["industry"] = industry.Name
	}
	if concepts, err := s.store.StockConcepts(ctx, code); err == nil {
		names := make([]string, 0, len(concepts))
		for _, c := range concepts {
			names = append(names, c.Name)
		}
		out["concepts"] = lastN(names, 15)
	}
	// T2：装了专题数据插件且板块同步成功时，附上第二套概念口径（板块名是第三方文本，清洗后只当标签用）。
	if _, ok := s.datasets.DatasetAvailable(job.DatasetBoardMembs); ok {
		if boards, err := s.store.ThsStockBoards(ctx, code, "concept"); err == nil && len(boards) > 0 {
			names := make([]string, 0, len(boards))
			for _, b := range boards {
				names = append(names, tools.SanitizeUntrustedText(b.Name, 20))
			}
			out["thirdPartyConcepts"] = lastN(names, 15)
		}
	}
	if fins, err := s.store.FundamentalsForStock(ctx, code); err == nil && len(fins) > 0 {
		out["fundamentals"] = lastN(fins, 4)
	}
	if divs, err := s.store.CashDividendsForStock(ctx, code); err == nil && len(divs) > 0 {
		out["dividends"] = lastN(divs, 3)
	}
	if s.opt.Research != nil && kind == ds.KindStock {
		if cyq, err := s.opt.Research.CYQ(ctx, code); err == nil {
			cyq.Buckets = nil
			out["chips"] = cyq
		} else {
			out["chips"] = map[string]any{"error": "筹码分布不可用"}
		}
	}
	if withFlow && s.tdxMonitor != nil && kind == ds.KindStock {
		flow := s.tdxMonitor.CapitalFlow(ctx, code)
		if flow.Available {
			out["capitalFlow"] = map[string]any{"asOf": flow.AsOf, "unit": "元", "flow": flow.Flow}
		} else {
			out["capitalFlow"] = map[string]any{"available": false, "reason": flow.Reason}
		}
	}
	return out, nil
}

type aiNewsItem struct {
	Time       string          `json:"time"`
	Source     string          `json:"source"`
	Importance int             `json:"importance"`
	Title      tools.Untrusted `json:"title"`
	Summary    tools.Untrusted `json:"summary,omitempty"`
	URL        string          `json:"url,omitempty"`
}

func newsForAI(items []store.NewsRecord, sinceMs int64, limit int) []aiNewsItem {
	out := []aiNewsItem{}
	for _, n := range items {
		if n.TS < sinceMs || len(out) >= limit {
			continue
		}
		summary := ""
		if n.Content != "" && n.Content != n.Title {
			summary = tools.SanitizeUntrustedText(n.Content, 160)
		}
		link := ""
		if u, err := url.Parse(n.URL); err == nil && (u.Scheme == "http" || u.Scheme == "https") {
			link = n.URL
		}
		out = append(out, aiNewsItem{
			Time: time.UnixMilli(n.TS).In(ds.Shanghai).Format("2006-01-02 15:04"), Source: n.Source, Importance: n.Importance,
			Title: tools.Untrusted(n.Title), Summary: tools.Untrusted(summary), URL: link,
		})
	}
	return out
}

func (b aiToolBackend) StockNewsEvents(ctx context.Context, code string, days, limit int) (any, error) {
	s := b.s
	now := s.now().In(ds.Shanghai)
	since := now.AddDate(0, 0, -days).UnixMilli()
	out := map[string]any{"code": code, "days": days}
	news, err := s.store.News(ctx, store.NewsQuery{Codes: []string{code}, Kind: "flash", Limit: limit * 2})
	if err != nil {
		return nil, err
	}
	out["news"] = newsForAI(news, since, limit)
	notices, err := s.store.News(ctx, store.NewsQuery{Codes: []string{code}, Kind: "announcement", Limit: limit * 2})
	if err != nil {
		return nil, err
	}
	out["announcements"] = newsForAI(notices, since, limit)
	from, to := now.AddDate(0, 0, -days).Format(time.DateOnly), now.AddDate(0, 0, 90).Format(time.DateOnly)
	events, err := s.store.CorporateEvents(ctx, map[string]string{"stock:" + code: "stock", "fund:" + code: "fund"}, from, to)
	if err != nil {
		return nil, err
	}
	type aiEvent struct {
		Date   string          `json:"date"`
		Type   string          `json:"type"`
		Title  tools.Untrusted `json:"title"`
		Source string          `json:"source"`
	}
	list := []aiEvent{}
	for _, e := range events {
		if e.Code == code {
			list = append(list, aiEvent{Date: e.Date, Type: e.Type, Title: tools.Untrusted(e.Title), Source: e.Source})
		}
	}
	out["events"] = lastN(list, 30)
	out["eventTypes"] = "earnings_forecast 业绩预告 / lockup 限售解禁 / holder_trade 股东增减持 / buyback 回购 / institution_survey 机构调研 / dividend 分红"
	addAISituations(ctx, s, code, out)
	return out, nil
}

func (b aiToolBackend) StockResearchQA(ctx context.Context, code string, parts []string) (any, error) {
	if b.s.opt.Research == nil {
		return nil, &tools.UserError{Msg: "投研深度信源未启用"}
	}
	if ds.KindOf(code) != ds.KindStock {
		return nil, &tools.UserError{Msg: "研报、问答与龙虎榜仅支持 A 股个股"}
	}
	res := b.s.opt.Research.StockExt(ctx, code, parts)
	out := map[string]any{"code": code}
	for _, part := range parts {
		r, ok := res[part]
		if !ok || !r.Available {
			reason := r.Error
			if reason == "" {
				reason = "暂不可用"
			}
			out[part] = map[string]any{"available": false, "reason": tools.SanitizeUntrustedText(reason, 120)}
			continue
		}
		out[part] = map[string]any{
			"available": true, "fetchedAt": r.FetchedAt,
			"data": tools.ShapeExternal(r.Data, 6, 120, externalSafeKeys...),
		}
	}
	return out, nil
}

func (b aiToolBackend) QueryScreener(ctx context.Context, q tools.ScreenerQuery) (any, error) {
	values := url.Values{}
	values.Set("kind", q.Kind)
	values.Set("limit", strconv.Itoa(q.Limit))
	set := func(key string, v *float64) {
		if v != nil {
			values.Set(key, strconv.FormatFloat(*v, 'f', -1, 64))
		}
	}
	set("peMin", q.PEMin)
	set("peMax", q.PEMax)
	set("pbMin", q.PBMin)
	set("pbMax", q.PBMax)
	set("pePctMax", q.PEPctMax)
	set("pbPctMax", q.PBPctMax)
	set("industryPePctMax", q.IndustryPEPctMax)
	set("roeMin", q.ROEMin)
	set("divYieldMin", q.DivYieldMin)
	set("profitYoYMin", q.ProfitYoYMin)
	set("debtRatioMax", q.DebtRatioMax)
	set("mvMin", q.MVMin)
	set("mvMax", q.MVMax)
	set("ret20Min", q.Ret20Min)
	set("ret20Max", q.Ret20Max)
	if q.Keyword != "" {
		values.Set("q", q.Keyword)
	}
	if q.Industry != "" {
		values.Set("industry", q.Industry)
	}
	if q.Concept != "" {
		values.Set("board", q.Concept)
	}
	if q.AboveMA200 != nil {
		values.Set("aboveMa200", map[bool]string{true: "1", false: "0"}[*q.AboveMA200])
	}
	if q.WatchedOnly {
		values.Set("watched", "1")
	}
	if q.Sort != "" {
		values.Set("sort", q.Sort)
	}
	if q.Asc {
		values.Set("desc", "0")
	}
	var resp struct {
		AsOf     string              `json:"asOf"`
		Universe int                 `json:"universe"`
		Total    int                 `json:"total"`
		Items    []store.ScreenerRow `json:"items"`
		Industry any                 `json:"industry"`
		Board    any                 `json:"board"`
	}
	if err := b.s.innerGET(ctx, b.s.screener, "/api/screener?"+values.Encode(), nil, &resp); err != nil {
		return nil, err
	}
	for i := range resp.Items {
		resp.Items[i].FactorScores = nil
	}
	return map[string]any{
		"asOf": resp.AsOf, "universe": resp.Universe, "matched": resp.Total, "items": resp.Items,
		"industry": resp.Industry, "concept": resp.Board,
		"units": "totalMv 亿元；amount 万元；ret20/ret60/distMa200 为小数；pePct5Y/pbPct5Y/industryPePct 为 0–100 分位；roe/divYieldTtm/profitYoY/debtRatio 为 %",
	}, nil
}

func (b aiToolBackend) PortfolioSim(ctx context.Context, q tools.PortfolioQuery) (any, error) {
	s := b.s
	out := map[string]any{}
	portfolios, err := s.store.Portfolios(ctx)
	if err != nil {
		return nil, err
	}
	list := make([]map[string]any, 0, len(portfolios))
	for _, p := range portfolios {
		list = append(list, map[string]any{"id": p.ID, "name": p.Name, "start": p.Start, "holdings": len(p.Items)})
	}
	out["portfolios"] = list
	accounts, err := s.store.SimAccounts(ctx)
	if err != nil {
		return nil, err
	}
	accs := make([]map[string]any, 0, len(accounts))
	for _, a := range accounts {
		accs = append(accs, map[string]any{"id": a.ID, "name": a.Name, "initialCash": a.Cash, "start": a.Start, "followStrategyId": a.FollowStrategyID})
	}
	out["simAccounts"] = accs
	if q.PortfolioID > 0 {
		p, err := s.store.Portfolio(ctx, q.PortfolioID)
		if err != nil {
			return nil, &tools.UserError{Msg: fmt.Sprintf("组合 %d 不存在", q.PortfolioID)}
		}
		detail := map[string]any{"id": p.ID, "name": p.Name, "start": p.Start, "items": p.Items}
		var attr map[string]any
		if err := s.innerGET(ctx, s.industryAttribution, "/api/industry/attribution?portfolio="+strconv.FormatInt(p.ID, 10), nil, &attr); err == nil {
			detail["brinson"] = pick(attr, "asOf", "benchmark", "benchmarkLabel", "items", "holdings", "warning")
		}
		out["portfolio"] = detail
	}
	if q.AccountID > 0 {
		v, err := job.PreviewSim(ctx, s.store, s.hub, market.CN, q.AccountID, s.now())
		if err != nil {
			if errors.Is(err, job.ErrNeedSync) {
				return nil, &tools.UserError{Msg: "模拟账户回放缺少本地行情，请先同步数据"}
			}
			return nil, &tools.UserError{Msg: fmt.Sprintf("模拟账户 %d 不存在或无法回放", q.AccountID)}
		}
		positions := slices.Clone(v.State.Positions)
		slices.SortFunc(positions, func(a, b sim.Position) int {
			switch {
			case a.Value > b.Value:
				return -1
			case a.Value < b.Value:
				return 1
			}
			return 0
		})
		type holding struct {
			sim.Position
			Name   string  `json:"name"`
			Weight float64 `json:"weight"`
		}
		holdings := []holding{}
		for _, p := range positions[:min(len(positions), 20)] {
			w := 0.0
			if v.State.Equity > 0 {
				w = p.Value / v.State.Equity
			}
			holdings = append(holdings, holding{Position: p, Name: v.Names[p.Code], Weight: w})
		}
		var filled []map[string]any
		for i := len(v.Orders) - 1; i >= 0 && len(filled) < 10; i-- {
			o := v.Orders[i]
			filled = append(filled, map[string]any{"code": o.Code, "name": v.Names[o.Code], "side": o.Side, "qty": o.Qty, "status": o.Status, "placed": o.PlacedDate, "filled": o.FillDate, "price": o.FillPrice, "source": o.Source, "reason": tools.SanitizeUntrustedText(o.Reason, 80)})
		}
		account := map[string]any{
			"id": v.Account.ID, "name": v.Account.Name, "asOf": v.State.AsOf, "cash": v.State.Cash, "equity": v.State.Equity,
			"realized": v.State.Realized, "fees": v.State.Fees, "stats": v.Stats, "positions": holdings, "recentOrders": filled,
			"note": "内存回放预览（不撮合入库）；pending 委托以页面实际撮合为准",
		}
		if journal, err := job.LoadSimJournal(ctx, s.store, s.hub, market.CN, q.AccountID, s.now()); err == nil {
			account["journal"] = journal
		}
		out["account"] = account
	}
	if rules, err := s.store.SimRiskRules(ctx); err == nil {
		out["risk"] = rules
	}
	return out, nil
}

func (b aiToolBackend) CryptoDerivatives(ctx context.Context, symbol, venue string, days int) (any, error) {
	s := b.s
	now := s.now()
	out := map[string]any{"symbol": symbol}
	hour := time.Hour.Milliseconds()
	if bars, err := s.store.KlinesBefore(ctx, symbol, "1h", now.UnixMilli()-hour+1, 26); err == nil && len(bars) > 0 {
		last := bars[len(bars)-1]
		spot := map[string]any{"price": last.Close, "time": time.UnixMilli(last.T + hour).In(ds.Shanghai).Format("2006-01-02 15:04"), "source": "本地 1h K 线"}
		for _, bar := range bars {
			if bar.T == last.T-24*hour && bar.Close > 0 {
				spot["change24hPct"] = 100 * (last.Close/bar.Close - 1)
			}
		}
		out["spot"] = spot
	}
	oiPeriod := "1H"
	if s.opt.Crypto != nil {
		if p := s.opt.Crypto.PerpConfig(); p.OIPeriod != "" {
			oiPeriod = p.OIPeriod
		}
	}
	if d, err := job.LoadCryptoDerivatives(ctx, s.store, venue, symbol, oiPeriod, days, now); err == nil {
		out["perp"] = map[string]any{
			"venue": d.Venue, "days": d.Days, "asOf": d.AsOf, "signals": d.Signals,
			"funding": lastN(d.Funding, 3), "oi": lastN(d.OI, 3), "basis": lastN(d.Basis, 3), "longShort": lastN(d.LSR, 3),
			"note": "funding.rate 为单期费率、annualized 为年化；basisPct 未年化；OIUSD 为美元名义持仓",
		}
	} else {
		out["perp"] = map[string]any{"available": false, "reason": "本地无该永续品种数据（需在设置中启用永续合约同步）"}
	}
	if r, err := job.LoadCryptoResonance(ctx, s.store, symbol, now); err == nil {
		out["trendResonance"] = map[string]any{"up": r.Up, "down": r.Down, "ready": r.Ready, "periods": r.Periods}
	}
	if out["spot"] == nil && out["trendResonance"] == nil {
		if p, ok := out["perp"].(map[string]any); ok && p["available"] == false {
			return nil, &tools.UserError{Msg: "本地没有 " + symbol + " 的行情数据"}
		}
	}
	return out, nil
}

func (b aiToolBackend) MacroSnapshot(ctx context.Context) (any, error) {
	s := b.s
	out := map[string]any{}
	if s.opt.Research != nil {
		macro := map[string]any{}
		for key, part := range s.opt.Research.Macro(ctx) {
			if part.Available {
				macro[key] = tools.ShapeExternal(part.Data, 24, 80, externalSafeKeys...)
			} else {
				macro[key] = map[string]any{"available": false, "reason": tools.SanitizeUntrustedText(part.Error, 120)}
			}
		}
		out["china"] = macro
	} else {
		out["china"] = map[string]any{"available": false, "reason": "宏观信源未启用"}
	}
	now := s.now()
	from, to := now.AddDate(0, 0, -20).Format(time.DateOnly), now.Format(time.DateOnly)
	global := []map[string]any{}
	for _, def := range ds.GlobalMarkets {
		bars, _, err := s.store.IndexBars(ctx, "global:"+def.Code, from, to)
		if err != nil || len(bars) == 0 {
			continue
		}
		last := bars[len(bars)-1]
		row := map[string]any{"code": def.Code, "name": def.Name, "unit": def.Unit, "date": last.Date, "close": last.Close}
		if len(bars) > 1 && bars[len(bars)-2].Close > 0 {
			row["changePct"] = 100 * (last.Close/bars[len(bars)-2].Close - 1)
		}
		if len(bars) > 5 && bars[len(bars)-6].Close > 0 {
			row["change5dPct"] = 100 * (last.Close/bars[len(bars)-6].Close - 1)
		}
		global = append(global, row)
	}
	out["global"] = global
	if pt, ok, err := s.store.LatestPoint(ctx, ds.CNBondY10); err == nil && ok {
		out["cn10y"] = map[string]any{"value": pt.Value, "date": pt.Date}
	}
	return out, nil
}

func (b aiToolBackend) CustomBacktestPreview(ctx context.Context, spec backtest.CustomSpec) (any, error) {
	if b.s.runner == nil {
		return nil, &tools.UserError{Msg: "回测引擎不可用"}
	}
	if spec.Plugin != "" || spec.Rotation != nil {
		return nil, &tools.UserError{Msg: "只读试算不支持外部插件策略与轮动"}
	}
	res, err := b.s.runner.RunCustomBacktest(ctx, spec, false)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, &tools.UserError{Msg: "回测失败：" + tools.SanitizeUntrustedText(err.Error(), 160)}
	}
	trades := lastN(res.Trades, 10)
	return map[string]any{
		"target": res.Spec.Target, "from": res.From, "to": res.To, "days": res.Days,
		"summary": res.Summary, "inSample": res.InSample, "outSample": res.OutSample, "yearly": res.Yearly,
		"recentTrades": trades, "totalTrades": len(res.Trades),
		"note": "收益与回撤为小数；仅本地数据试算，未保存",
	}, nil
}

func (b aiToolBackend) MultiFactorPreview(ctx context.Context, spec backtest.MultiFactorSpec) (any, error) {
	if b.s.runner == nil {
		return nil, &tools.UserError{Msg: "回测引擎不可用"}
	}
	res, err := b.s.runner.RunMultiFactorBacktest(ctx, spec)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, &tools.UserError{Msg: "多因子回测失败：" + tools.SanitizeUntrustedText(err.Error(), 160)}
	}
	return map[string]any{
		"spec": res.Spec, "summary": res.Summary, "yearly": res.Yearly, "warnings": res.Warnings,
		"recentRebalances": lastN(res.Rebalances, 2), "rebalanceCount": len(res.Rebalances), "liquidations": len(res.Liquidations),
		"note": "收益与回撤为小数；仅本地数据试算，未保存",
	}, nil
}

func (b aiToolBackend) SearchNotes(ctx context.Context, keyword, target string, limit int) (any, error) {
	notes, err := b.s.store.SearchNotes(ctx, keyword, target, limit)
	if err != nil {
		return nil, err
	}
	type note struct {
		ID        int64  `json:"id"`
		Target    string `json:"target"`
		Title     string `json:"title"`
		Excerpt   string `json:"excerpt"`
		Tags      string `json:"tags,omitempty"`
		UpdatedAt string `json:"updatedAt"`
	}
	out := make([]note, 0, len(notes))
	for _, n := range notes {
		excerpt := []rune(strings.TrimSpace(n.Content))
		if len(excerpt) > 300 {
			excerpt = append(excerpt[:300], '…')
		}
		out = append(out, note{ID: n.ID, Target: n.Target, Title: n.Title, Excerpt: string(excerpt), Tags: n.Tags, UpdatedAt: n.UpdatedAt})
	}
	return map[string]any{"count": len(out), "notes": out}, nil
}

// aiToolsList GET /api/ai/tools：当前暴露的只读工具清单与 mt mcp 接入参数（P10-B3）。
func (s *Server) aiToolsList(w http.ResponseWriter, r *http.Request) {
	infos := s.AIToolRegistry().Infos()
	list := make([]map[string]string, 0, len(infos))
	for _, info := range infos {
		list = append(list, map[string]string{"name": info.Name, "description": info.Description})
	}
	command := "mt"
	if exe, err := os.Executable(); err == nil {
		command = exe
	}
	dbPath, _ := s.store.Paths()
	if abs, err := filepath.Abs(dbPath); err == nil {
		dbPath = abs
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"serverName": "market-thermometer",
		"tools":      list,
		"command":    command,
		"args":       []string{"mcp", "-db", dbPath},
		"note":       "mt mcp 以 stdio 运行、只读；与正在运行的 mt serve 共用同一数据库时可能因 DuckDB 独占锁无法启动，可改用数据库副本。",
	})
}

// addAISituations（T2）：装了专题数据插件时附上近 30 天上过的涨跌停池与异动原因；原因与几天几板是第三方文本，包不可信分隔块。
func addAISituations(ctx context.Context, s *Server, code string, out map[string]any) {
	res, err := s.loadStockSituations(ctx, code, false)
	if err != nil || !res.Available {
		return
	}
	type pool struct {
		Date      string          `json:"date"`
		Kind      string          `json:"kind"`
		BoardText tools.Untrusted `json:"boardText,omitempty"`
		Reason    tools.Untrusted `json:"reason,omitempty"`
	}
	type anomaly struct {
		Date   string          `json:"date"`
		Time   string          `json:"time,omitempty"`
		Tag    tools.Untrusted `json:"tag,omitempty"`
		Reason tools.Untrusted `json:"reason"`
	}
	pools := make([]pool, 0, len(res.Pools))
	for _, p := range res.Pools {
		pools = append(pools, pool{Date: p.Date, Kind: p.Kind, BoardText: tools.Untrusted(p.BoardText), Reason: tools.Untrusted(p.Reason)})
	}
	anomalies := make([]anomaly, 0, len(res.Anomalies))
	for _, a := range res.Anomalies {
		anomalies = append(anomalies, anomaly{Date: a.Date, Time: a.Time, Tag: tools.Untrusted(a.Tag), Reason: tools.Untrusted(a.Reason)})
	}
	out["limitPools"] = lastN(pools, 20)
	out["anomalyReasons"] = anomalies
	out["situationsNote"] = "kind：up 涨停 / down 跌停 / break 炸板；" + res.Attribution + "，原因来自第三方，只作参考"
}
