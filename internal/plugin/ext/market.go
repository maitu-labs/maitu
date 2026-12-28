package ext

import (
	"context"
	"fmt"
	"log"
	"maps"
	"math"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	_ "time/tzdata" // market.meta 校验 IANA 时区（发布镜像是 distroless，没有系统时区库）

	ds "market-thermometer/internal/datasource"
)

// ---- 海外市场包 (market_source，协议 v2) ----
//
// 每个方法：市场必须是插件声明的市场；能力没声明的方法不调用、直接返回 ds.ErrNotSupported；
// 返回值按不可信输入校验：数值有限、价格为正、时间按升序且不重复、代码必须是请求过的、条数不超过上限。

const (
	maxSecuritiesPage = 20000
	maxSearchResults  = 100
	maxDailyBars      = 20000
	maxIntradayBars   = 50000
	maxCalendarDays   = 1200
	maxActions        = 2000
	minPollHintSec    = 3
	maxPollHintSec    = 300
)

var (
	symbolRE   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._^=-]{0,31}$`) // 与 market_source.schema.json 一致
	currencyRE = regexp.MustCompile(`^[A-Z]{3}$`)
	hhmmRE     = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)
)

type marketSource struct {
	p *Process
}

func (s *marketSource) Name() string      { return s.p.manifest.Name }
func (s *marketSource) Markets() []string { return s.p.Markets() }

// Disabled 实现 ds.Disabler：停用的插件按“没有在运行”处理（ds.MarketSourceFor 跳过它，美股入口随之隐藏）。
func (s *marketSource) Disabled() bool { return s.p.Disabled() }

// HasCapability 供 ds.MarketHasCapability 用：不启动插件，没协商过时按清单声明的能力。
func (s *marketSource) HasCapability(c string) bool { return s.p.HasCapability(c) }

// prepare 校验市场与能力（按协商后的结果：插件还没启动过时先完成握手）。
func (s *marketSource) prepare(ctx context.Context, market, capability string) error {
	if err := s.p.ensureNegotiated(ctx); err != nil {
		return unwrapRPC(err)
	}
	if !slices.Contains(s.p.Markets(), market) {
		return fmt.Errorf("插件 %s 不提供市场 %q", s.Name(), truncate(market, 10))
	}
	if !s.p.HasCapability(capability) {
		return ds.ErrNotSupported
	}
	return nil
}

func (s *marketSource) call(ctx context.Context, market, capability, method string, params, result any) error {
	if err := s.prepare(ctx, market, capability); err != nil {
		return err
	}
	if err := s.p.Call(ctx, method, params, result); err != nil {
		if code, ok := ErrorCode(err); ok && (code == CodeNotSupported || code == CodeMethodNotFound) {
			return ds.ErrNotSupported
		}
		return unwrapRPC(err)
	}
	return nil
}

// callIsolated 同 call，但按方法单独冷却、不重试（v8-G0 新方法用；见 protocol.go 的 Process.callIsolated）。
func (s *marketSource) callIsolated(ctx context.Context, market, capability, method string, params, result any) error {
	if err := s.prepare(ctx, market, capability); err != nil {
		return err
	}
	if err := s.p.callIsolated(ctx, method, params, result); err != nil {
		if code, ok := ErrorCode(err); ok && (code == CodeNotSupported || code == CodeMethodNotFound) {
			return ds.ErrNotSupported
		}
		return unwrapRPC(err)
	}
	return nil
}

func (s *marketSource) invalid(method string, err error) error {
	return fmt.Errorf("插件 %s 的 %s 返回的数据不合法：%w", s.Name(), method, err)
}

func (s *marketSource) Meta(ctx context.Context, market string) (ds.MarketMeta, error) {
	var res ds.MarketMeta
	if err := s.call(ctx, market, ds.MarketCapMeta, "market.meta", map[string]any{"market": market}, &res); err != nil {
		return ds.MarketMeta{}, err
	}
	if err := cleanMeta(market, &res); err != nil {
		return ds.MarketMeta{}, s.invalid("market.meta", err)
	}
	return res, nil
}

func cleanMeta(market string, m *ds.MarketMeta) error {
	if m.Market != market {
		return fmt.Errorf("market %q 与请求的 %q 不一致", truncate(m.Market, 10), market)
	}
	if _, err := time.LoadLocation(m.Timezone); err != nil || m.Timezone == "" || m.Timezone == "Local" {
		return fmt.Errorf("时区 %q 不是 IANA 时区", truncate(m.Timezone, 40))
	}
	if !currencyRE.MatchString(m.Currency) {
		return fmt.Errorf("币种 %q 不合法", truncate(m.Currency, 10))
	}
	if len(m.Sessions) == 0 || len(m.Sessions) > 10 {
		return fmt.Errorf("交易时段数量 %d 不合法", len(m.Sessions))
	}
	for i, ses := range m.Sessions {
		if !hhmmRE.MatchString(ses.Open) || !hhmmRE.MatchString(ses.Close) {
			return fmt.Errorf("第 %d 个交易时段的时间应为 HH:MM", i+1)
		}
		m.Sessions[i].Name = truncate(cleanText(ses.Name), 20)
	}
	if m.LotSize < 1 {
		return fmt.Errorf("lotSize %d 应不小于 1", m.LotSize)
	}
	if len(m.PriceTicks) > 20 {
		return fmt.Errorf("priceTicks 过多")
	}
	for _, t := range m.PriceTicks {
		if !positive(t.Tick) || t.Below != nil && !positive(*t.Below) {
			return fmt.Errorf("最小价位必须是正的有限数")
		}
	}
	switch m.LimitRule {
	case "none":
		m.LimitPct = 0
	case "percent":
		if !finite(m.LimitPct) || m.LimitPct <= 0 || m.LimitPct > 1 {
			return fmt.Errorf("limitPct %v 应在 (0, 1] 之间", m.LimitPct)
		}
	default:
		return fmt.Errorf("limitRule %q 不合法", truncate(m.LimitRule, 20))
	}
	if m.ColorConvention != "red_up" && m.ColorConvention != "green_up" {
		return fmt.Errorf("colorConvention %q 不合法", truncate(m.ColorConvention, 20))
	}
	m.Note = truncate(cleanText(m.Note), 500)
	m.DataLicense = truncate(cleanText(m.DataLicense), 200)
	return nil
}

func (s *marketSource) Calendar(ctx context.Context, market, from, to string) ([]ds.MarketDay, error) {
	if !validDate(from) || !validDate(to) || from > to {
		return nil, fmt.Errorf("日历区间 %s–%s 不合法", truncate(from, 20), truncate(to, 20))
	}
	var res struct {
		Days []ds.MarketDay `json:"days"`
	}
	if err := s.call(ctx, market, ds.MarketCapCalendar, "market.calendar", map[string]any{"market": market, "from": from, "to": to}, &res); err != nil {
		return nil, err
	}
	if len(res.Days) > maxCalendarDays {
		return nil, s.invalid("market.calendar", fmt.Errorf("%d 天超过上限 %d", len(res.Days), maxCalendarDays))
	}
	out := make([]ds.MarketDay, 0, len(res.Days))
	for _, d := range res.Days {
		if !validDate(d.Date) {
			return nil, s.invalid("market.calendar", fmt.Errorf("日期 %q 格式应为 YYYY-MM-DD", truncate(d.Date, 20)))
		}
		if d.EarlyClose != "" && !hhmmRE.MatchString(d.EarlyClose) {
			return nil, s.invalid("market.calendar", fmt.Errorf("%s 的 earlyClose 应为 HH:MM", d.Date))
		}
		if d.Date < from || d.Date > to {
			continue
		}
		d.Note = truncate(cleanText(d.Note), 100)
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Date < out[j].Date })
	for i := 1; i < len(out); i++ {
		if out[i].Date == out[i-1].Date {
			return nil, s.invalid("market.calendar", fmt.Errorf("日期 %s 重复", out[i].Date))
		}
	}
	return out, nil
}

type securityPage struct {
	Items      []ds.Security `json:"items"`
	NextCursor string        `json:"nextCursor,omitempty"`
}

func (s *marketSource) ListSecurities(ctx context.Context, market, cursor string) ([]ds.Security, string, error) {
	params := map[string]any{"market": market}
	if cursor != "" {
		params["cursor"] = cursor
	}
	var res securityPage
	if err := s.call(ctx, market, ds.MarketCapSecurities, "securities.list", params, &res); err != nil {
		return nil, "", err
	}
	items, err := cleanSecurities(res.Items, maxSecuritiesPage)
	if err != nil {
		return nil, "", s.invalid("securities.list", err)
	}
	return items, truncate(res.NextCursor, 500), nil
}

func (s *marketSource) SearchSecurities(ctx context.Context, market, q string, limit int) ([]ds.Security, error) {
	q = strings.TrimSpace(q)
	if q == "" || len([]rune(q)) > 50 {
		return nil, fmt.Errorf("搜索词须为 1–50 个字符")
	}
	if limit <= 0 {
		limit = 20
	}
	limit = min(limit, maxSearchResults)
	var res securityPage
	if err := s.call(ctx, market, ds.MarketCapSearch, "securities.search", map[string]any{"market": market, "q": q, "limit": limit}, &res); err != nil {
		return nil, err
	}
	items, err := cleanSecurities(res.Items, maxSearchResults)
	if err != nil {
		return nil, s.invalid("securities.search", err)
	}
	if len(items) > limit {
		items = items[:limit]
	}
	return items, nil
}

func cleanSecurities(in []ds.Security, limit int) ([]ds.Security, error) {
	if len(in) > limit {
		return nil, fmt.Errorf("%d 条超过上限 %d", len(in), limit)
	}
	out := make([]ds.Security, 0, len(in))
	seen := map[string]bool{}
	for _, sec := range in {
		if !symbolRE.MatchString(sec.Symbol) {
			return nil, fmt.Errorf("代码 %q 不合法", truncate(sec.Symbol, 40))
		}
		if seen[sec.Symbol] {
			continue
		}
		seen[sec.Symbol] = true
		switch sec.Type {
		case ds.SecurityStock, ds.SecurityETF, ds.SecurityIndex, ds.SecurityADR, ds.SecurityFund, ds.SecurityOther:
		default:
			sec.Type = ds.SecurityOther
		}
		if sec.Currency != "" && !currencyRE.MatchString(sec.Currency) {
			sec.Currency = ""
		}
		sec.Exchange = truncate(cleanText(sec.Exchange), 40)
		sec.NameCn = truncate(cleanText(sec.NameCn), 100)
		sec.NameEn = truncate(cleanText(sec.NameEn), 200)
		sec.Lot = max(sec.Lot, 0)
		out = append(out, sec)
	}
	return out, nil
}

// requestSymbols 校验并去重请求的代码，数量不超过插件声明的 maxBatch。
func (s *marketSource) requestSymbols(symbols []string) ([]string, error) {
	out := make([]string, 0, len(symbols))
	for _, sym := range symbols {
		if !symbolRE.MatchString(sym) {
			return nil, fmt.Errorf("代码 %q 不合法", truncate(sym, 40))
		}
		if !slices.Contains(out, sym) {
			out = append(out, sym)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("没有要查询的代码")
	}
	if n := s.p.manifest.Batch(); len(out) > n {
		return nil, fmt.Errorf("一次最多查询 %d 只（插件 %s 的 maxBatch），本次 %d 只", n, s.Name(), len(out))
	}
	return out, nil
}

func (s *marketSource) Quotes(ctx context.Context, market string, symbols []string) (ds.QuoteSnapshot, error) {
	if err := s.prepare(ctx, market, ds.MarketCapQuotes); err != nil {
		return ds.QuoteSnapshot{}, err
	}
	req, err := s.requestSymbols(symbols)
	if err != nil {
		return ds.QuoteSnapshot{}, err
	}
	var res ds.QuoteSnapshot
	if err := s.call(ctx, market, ds.MarketCapQuotes, "quotes.snapshot", map[string]any{"market": market, "symbols": req}, &res); err != nil {
		return ds.QuoteSnapshot{}, err
	}
	if err := cleanQuotes(req, &res); err != nil {
		return ds.QuoteSnapshot{}, s.invalid("quotes.snapshot", err)
	}
	return res, nil
}

func cleanQuotes(requested []string, snap *ds.QuoteSnapshot) error {
	if snap.AsOf < 0 {
		return fmt.Errorf("asOf 不合法")
	}
	if snap.PollHintSec != 0 {
		snap.PollHintSec = min(max(snap.PollHintSec, minPollHintSec), maxPollHintSec)
	}
	if len(snap.Items) > len(requested) {
		return fmt.Errorf("返回 %d 条，多于请求的 %d 只", len(snap.Items), len(requested))
	}
	seen := map[string]bool{}
	for i := range snap.Items {
		q := &snap.Items[i]
		if !slices.Contains(requested, q.Symbol) {
			return fmt.Errorf("返回了没有请求的代码 %q", truncate(q.Symbol, 40))
		}
		if seen[q.Symbol] {
			return fmt.Errorf("代码 %s 重复", q.Symbol)
		}
		seen[q.Symbol] = true
		if !positive(q.Price) {
			return fmt.Errorf("%s 的价格必须是正的有限数", q.Symbol)
		}
		for _, v := range []float64{q.PrevClose, q.Open, q.High, q.Low, q.Volume, q.Amount} {
			if !finite(v) || v < 0 {
				return fmt.Errorf("%s 的数值必须是非负有限数", q.Symbol)
			}
		}
		if q.TS <= 0 {
			return fmt.Errorf("%s 的 ts 不合法", q.Symbol)
		}
		if q.DelaySec < 0 || q.DelaySec > 7*86400 {
			return fmt.Errorf("%s 的 delaySec 不合法", q.Symbol)
		}
		switch q.Session {
		case "", "pre", "regular", "post", "closed":
		default:
			return fmt.Errorf("%s 的 session %q 不合法", q.Symbol, truncate(q.Session, 20))
		}
		if q.High > 0 {
			q.High = max(q.High, q.Price, q.Open)
		}
		if q.Low > 0 {
			q.Low = min(q.Low, q.Price)
			if q.Open > 0 {
				q.Low = min(q.Low, q.Open)
			}
		}
		q.Source = truncate(cleanText(q.Source), 40)
	}
	return nil
}

func (s *marketSource) DailyBars(ctx context.Context, market, symbol, from, to, adjust string) ([]ds.MarketDailyBar, error) {
	if !symbolRE.MatchString(symbol) || !validDate(from) || !validDate(to) || from > to {
		return nil, fmt.Errorf("日线请求参数不合法")
	}
	switch adjust {
	case "":
		adjust = "none"
	case "none", "forward", "backward":
	default:
		return nil, fmt.Errorf("复权方式 %q 不合法", truncate(adjust, 20))
	}
	var res struct {
		Bars []ds.MarketDailyBar `json:"bars"`
	}
	params := map[string]any{"market": market, "symbol": symbol, "from": from, "to": to, "adjust": adjust}
	if err := s.call(ctx, market, ds.MarketCapDaily, "bars.daily", params, &res); err != nil {
		return nil, err
	}
	if len(res.Bars) > maxDailyBars {
		return nil, s.invalid("bars.daily", fmt.Errorf("%d 根超过上限 %d", len(res.Bars), maxDailyBars))
	}
	out := make([]ds.MarketDailyBar, 0, len(res.Bars))
	for _, b := range res.Bars {
		if !validDate(b.Date) {
			return nil, s.invalid("bars.daily", fmt.Errorf("日期 %q 格式应为 YYYY-MM-DD", truncate(b.Date, 20)))
		}
		if err := cleanOHLC(&b.Open, &b.High, &b.Low, &b.Close, b.Volume, b.Amount); err != nil {
			return nil, s.invalid("bars.daily", fmt.Errorf("%s：%w", b.Date, err))
		}
		if b.Date >= from && b.Date <= to {
			out = append(out, b)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Date < out[j].Date })
	for i := 1; i < len(out); i++ {
		if out[i].Date == out[i-1].Date {
			return nil, s.invalid("bars.daily", fmt.Errorf("日期 %s 重复", out[i].Date))
		}
	}
	return out, nil
}

func (s *marketSource) IntradayBars(ctx context.Context, market, symbol, period string, fromMs, toMs int64) ([]ds.IntradayBar, error) {
	if !symbolRE.MatchString(symbol) || !slices.Contains(ds.IntradayPeriods, period) || fromMs <= 0 || toMs < fromMs {
		return nil, fmt.Errorf("分钟 K 请求参数不合法")
	}
	var res struct {
		Bars []ds.IntradayBar `json:"bars"`
	}
	params := map[string]any{"market": market, "symbol": symbol, "period": period, "from": fromMs, "to": toMs}
	call := s.call
	if market == "US" {
		call = s.callIsolated // 分钟线限流不能连带冷却报价和日 K。
	}
	if err := call(ctx, market, ds.MarketCapIntraday, "bars.intraday", params, &res); err != nil {
		return nil, err
	}
	if len(res.Bars) > maxIntradayBars {
		return nil, s.invalid("bars.intraday", fmt.Errorf("%d 根超过上限 %d", len(res.Bars), maxIntradayBars))
	}
	out := make([]ds.IntradayBar, 0, len(res.Bars))
	for _, b := range res.Bars {
		if b.T <= 0 {
			return nil, s.invalid("bars.intraday", fmt.Errorf("时间 %d 不合法", b.T))
		}
		if err := cleanOHLC(&b.Open, &b.High, &b.Low, &b.Close, b.Volume, b.Amount); err != nil {
			return nil, s.invalid("bars.intraday", fmt.Errorf("%d：%w", b.T, err))
		}
		if b.T >= fromMs && b.T <= toMs {
			out = append(out, b)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].T < out[j].T })
	for i := 1; i < len(out); i++ {
		if out[i].T == out[i-1].T {
			return nil, s.invalid("bars.intraday", fmt.Errorf("时间 %d 重复", out[i].T))
		}
	}
	return out, nil
}

func (s *marketSource) Actions(ctx context.Context, market, symbol, from string) ([]ds.CorporateAction, error) {
	if !symbolRE.MatchString(symbol) || !validDate(from) {
		return nil, fmt.Errorf("公司行动请求参数不合法")
	}
	var res struct {
		Items []ds.CorporateAction `json:"items"`
	}
	if err := s.call(ctx, market, ds.MarketCapActions, "corporate.actions", map[string]any{"market": market, "symbol": symbol, "from": from}, &res); err != nil {
		return nil, err
	}
	if len(res.Items) > maxActions {
		return nil, s.invalid("corporate.actions", fmt.Errorf("%d 条超过上限 %d", len(res.Items), maxActions))
	}
	out := make([]ds.CorporateAction, 0, len(res.Items))
	for _, a := range res.Items {
		if !validDate(a.ExDate) {
			return nil, s.invalid("corporate.actions", fmt.Errorf("日期 %q 格式应为 YYYY-MM-DD", truncate(a.ExDate, 20)))
		}
		if !finite(a.Split) || a.Split < 0 || !finite(a.CashDiv) || a.CashDiv < 0 || a.Split == 0 && a.CashDiv == 0 {
			return nil, s.invalid("corporate.actions", fmt.Errorf("%s 的拆股或分红数值不合法", a.ExDate))
		}
		if a.ExDate >= from {
			out = append(out, a)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].ExDate < out[j].ExDate })
	return out, nil
}

func (s *marketSource) Fundamentals(ctx context.Context, market string, symbols []string) ([]ds.MarketFundamental, error) {
	if err := s.prepare(ctx, market, ds.MarketCapFundamentals); err != nil {
		return nil, err
	}
	req, err := s.requestSymbols(symbols)
	if err != nil {
		return nil, err
	}
	var res struct {
		Items []ds.MarketFundamental `json:"items"`
	}
	if err := s.call(ctx, market, ds.MarketCapFundamentals, "fundamentals.snapshot", map[string]any{"market": market, "symbols": req}, &res); err != nil {
		return nil, err
	}
	if len(res.Items) > len(req) {
		return nil, s.invalid("fundamentals.snapshot", fmt.Errorf("返回 %d 条，多于请求的 %d 只", len(res.Items), len(req)))
	}
	seen := map[string]bool{}
	for i := range res.Items {
		f := &res.Items[i]
		if !slices.Contains(req, f.Symbol) || seen[f.Symbol] {
			return nil, s.invalid("fundamentals.snapshot", fmt.Errorf("代码 %q 没有请求或重复", truncate(f.Symbol, 40)))
		}
		seen[f.Symbol] = true
		for _, v := range []**float64{&f.MarketCap, &f.PeTTM, &f.PB, &f.DividendYield} {
			if *v != nil && !finite(**v) {
				*v = nil
			}
		}
		if f.AsOf != "" && !validDate(f.AsOf) {
			f.AsOf = ""
		}
	}
	return res.Items, nil
}

// ---- v8-G0：财报日、一致预期、个股资讯、季度财务 ----
//
// 只扩不改：协议版本仍是 2，能力没声明时不调用（老插件 0.1.1 → ds.ErrNotSupported，老主程序不认识新能力名 → 不调用）。
// 校验口径同上：数值必须有限，日期 YYYY-MM-DD，timing / periodType 只收枚举值（其余丢掉这一条），
// 标题截到 200 字、链接只收 http/https，条数有上限，回来的代码必须是请求过的。

const (
	maxEventsPerSymbol   = 4
	maxMarketNews        = 30
	defaultMarketNews    = 20
	maxMarketNewsTitle   = 200
	maxFinancialRows     = 12
	defaultFinancialRows = 8
	maxRatingCount       = 100000
	maxMentions          = 20
)

var langRE = regexp.MustCompile(`^[a-z]{2,3}$`)

func (s *marketSource) Events(ctx context.Context, market string, symbols []string) (ds.MarketEvents, error) {
	if err := s.prepare(ctx, market, ds.MarketCapEvents); err != nil {
		return ds.MarketEvents{}, err
	}
	req, err := s.requestSymbols(symbols)
	if err != nil {
		return ds.MarketEvents{}, err
	}
	var res ds.MarketEvents
	if err := s.callIsolated(ctx, market, ds.MarketCapEvents, "events.upcoming", map[string]any{"market": market, "symbols": req}, &res); err != nil {
		return ds.MarketEvents{}, err
	}
	drops, err := cleanEvents(req, &res, clock())
	if err != nil {
		return ds.MarketEvents{}, s.invalid("events.upcoming", err)
	}
	for sym, reason := range drops { // v8-G3：丢掉的条目留痕（同一只还有合法条目时，宿主别处看不到）
		logDroppedItem(s.Name(), "events.upcoming", sym, reason)
	}
	res.Dropped = drops // 调用方（每日同步）据此在同步状态里留一笔
	return res, nil
}

// cleanEvents 逐条校验财报日：不合法的条目只丢那一条，同一代码其余合法的保留；一条不剩的代码记进 failed（不能悄悄变成“没有财报”）。
// 返回丢过条目的代码与原因（v8-G3：调用方据此打日志留痕，不论这只还有没有合法条目）。
func cleanEvents(requested []string, res *ds.MarketEvents, now time.Time) (map[string]string, error) {
	if len(res.Items) > maxEventsPerSymbol*len(requested) {
		return nil, fmt.Errorf("返回 %d 条，超过上限（每只 %d 条）", len(res.Items), maxEventsPerSymbol)
	}
	raw := map[string]bool{}       // items 里出现过的代码（清洗前）
	dropped := map[string]string{} // 代码 → 丢掉的原因
	count := map[string]int{}
	seen := map[string]bool{}
	out := make([]ds.MarketEvent, 0, len(res.Items))
	for _, e := range res.Items {
		if !slices.Contains(requested, e.Symbol) {
			return nil, fmt.Errorf("返回了没有请求的代码 %q", truncate(e.Symbol, 40))
		}
		raw[e.Symbol] = true
		if count[e.Symbol]++; count[e.Symbol] > maxEventsPerSymbol {
			return nil, fmt.Errorf("%s 返回超过 %d 条", e.Symbol, maxEventsPerSymbol)
		}
		if reason := cleanEvent(&e); reason != "" {
			dropped[e.Symbol] = reason
			continue
		}
		key := e.Symbol + "|" + e.Type + "|" + e.Date
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, e)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Date != out[j].Date {
			return out[i].Date < out[j].Date
		}
		return out[i].Symbol < out[j].Symbol
	})
	res.Items = out
	drops := maps.Clone(dropped)
	for _, e := range out {
		delete(dropped, e.Symbol) // 还有合法条目的，不算失败
	}
	return drops, cleanBatchStatus(requested, &res.MarketBatchStatus, raw, dropped, now)
}

// v8-G3：插件返回的条目被宿主丢掉时打一行日志（插件名、方法、代码、原因）；同一插件、方法、代码、原因一小时最多一次。
var (
	dropLogf  = log.Printf
	dropMu    sync.Mutex
	dropSeen  = map[string]time.Time{}
	dropEvery = time.Hour
)

func logDroppedItem(plugin, method, symbol, reason string) {
	key := plugin + "|" + method + "|" + symbol + "|" + reason
	now := clock()
	dropMu.Lock()
	if last, ok := dropSeen[key]; ok && now.Sub(last) < dropEvery {
		dropMu.Unlock()
		return
	}
	if len(dropSeen) > 1000 {
		clear(dropSeen)
	}
	dropSeen[key] = now
	logf := dropLogf
	dropMu.Unlock()
	logf("插件 %s 的 %s：%s 有条目不合法，已丢掉：%s", plugin, method, symbol, reason)
}

// cleanEvent 校验并清洗一条事件，返回丢弃原因（空串表示保留）。
func cleanEvent(e *ds.MarketEvent) string {
	if e.Type != ds.MarketEventEarnings {
		return fmt.Sprintf("事件类型 %q 不认识", truncate(e.Type, 20))
	}
	if !validDate(e.Date) {
		return fmt.Sprintf("日期 %q 格式应为 YYYY-MM-DD", truncate(e.Date, 20))
	}
	switch {
	case e.DateEnd == "" || e.DateEnd == e.Date:
		e.DateEnd = ""
	case !validDate(e.DateEnd) || e.DateEnd < e.Date:
		return fmt.Sprintf("预估区间 %s–%s 不合法", e.Date, truncate(e.DateEnd, 20))
	default:
		yes := true
		e.Estimated = &yes // 给的是区间，日期一定还没确认
	}
	switch e.Timing {
	case "", ds.EarningsBeforeOpen, ds.EarningsAfterClose:
	default:
		return fmt.Sprintf("timing %q 不合法", truncate(e.Timing, 20))
	}
	e.AsOf = cleanRFC3339(e.AsOf)
	e.Source = truncate(cleanText(e.Source), 40)
	return ""
}

func (s *marketSource) Estimates(ctx context.Context, market string, symbols []string) (ds.MarketEstimates, error) {
	if err := s.prepare(ctx, market, ds.MarketCapEstimates); err != nil {
		return ds.MarketEstimates{}, err
	}
	req, err := s.requestSymbols(symbols)
	if err != nil {
		return ds.MarketEstimates{}, err
	}
	var res ds.MarketEstimates
	if err := s.callIsolated(ctx, market, ds.MarketCapEstimates, "estimates.snapshot", map[string]any{"market": market, "symbols": req}, &res); err != nil {
		return ds.MarketEstimates{}, err
	}
	if err := cleanEstimates(req, &res, clock()); err != nil {
		return ds.MarketEstimates{}, s.invalid("estimates.snapshot", err)
	}
	return res, nil
}

func cleanEstimates(requested []string, res *ds.MarketEstimates, now time.Time) error {
	if len(res.Items) > len(requested) {
		return fmt.Errorf("返回 %d 条，多于请求的 %d 只", len(res.Items), len(requested))
	}
	raw := map[string]bool{}
	for i := range res.Items {
		e := &res.Items[i]
		if !slices.Contains(requested, e.Symbol) || raw[e.Symbol] {
			return fmt.Errorf("代码 %q 没有请求或重复", truncate(e.Symbol, 40))
		}
		raw[e.Symbol] = true
		if e.Period != "" && !validDate(e.Period) {
			e.Period = ""
		}
		for _, v := range []**float64{&e.EpsEstimate, &e.RevenueEstimate} {
			if *v != nil && !finite(**v) {
				*v = nil
			}
		}
		for _, v := range []**float64{&e.TargetMean, &e.TargetHigh, &e.TargetLow} {
			if *v != nil && !positive(**v) {
				*v = nil
			}
		}
		if e.Currency != "" && !currencyRE.MatchString(e.Currency) {
			e.Currency = ""
		}
		if e.TargetCurrency != "" && !currencyRE.MatchString(e.TargetCurrency) {
			e.TargetCurrency = ""
		}
		if r := e.Ratings; r != nil {
			total, bad := 0, false
			for _, n := range []int{r.StrongBuy, r.Buy, r.Hold, r.Sell, r.StrongSell} {
				bad = bad || n < 0 || n > maxRatingCount
				total += n
			}
			if bad || total == 0 {
				e.Ratings = nil
			}
		}
		e.AsOf = cleanRFC3339(e.AsOf)
		e.Source = truncate(cleanText(e.Source), 40)
	}
	return cleanBatchStatus(requested, &res.MarketBatchStatus, raw, nil, now)
}

// cleanBatchStatus 校验 none / pending / failed，保证请求里的每个代码恰好落在 items、none、pending、failed 四者之一：
// 没请求过的代码、同一代码出现在两处 → 整批拒绝；哪儿都没有的、或在 items 里的条目全被丢掉的 → 宿主记进 failed。
// raw 是 items 里出现过的代码（清洗前），dropped 是条目全被丢掉的代码和原因。
func cleanBatchStatus(requested []string, st *ds.MarketBatchStatus, raw map[string]bool, dropped map[string]string, now time.Time) error {
	where := map[string]string{}
	for sym := range raw {
		where[sym] = "items"
	}
	claim := func(sym, list string) error {
		if !slices.Contains(requested, sym) {
			return fmt.Errorf("%s 里有没有请求的代码 %q", list, truncate(sym, 40))
		}
		if prev, ok := where[sym]; ok {
			return fmt.Errorf("代码 %s 同时出现在 %s 和 %s", sym, prev, list)
		}
		where[sym] = list
		return nil
	}
	for _, sym := range st.None {
		if err := claim(sym, "none"); err != nil {
			return err
		}
	}
	for _, sym := range st.Pending {
		if err := claim(sym, "pending"); err != nil {
			return err
		}
	}
	for i := range st.Failed {
		f := &st.Failed[i]
		if err := claim(f.Symbol, "failed"); err != nil {
			return err
		}
		f.Reason = truncate(orDefault(cleanText(f.Reason), "插件没有说明原因"), 200)
		f.At = cleanRFC3339(f.At)
	}
	for _, sym := range requested {
		switch {
		case dropped[sym] != "":
			st.Failed = append(st.Failed, ds.MarketFetchFailure{Symbol: sym, Reason: truncate("插件返回的数据不合法："+dropped[sym], 200), At: now.UTC().Format(time.RFC3339)})
		case where[sym] == "":
			st.Failed = append(st.Failed, ds.MarketFetchFailure{Symbol: sym, Reason: "插件没有回报这只", At: now.UTC().Format(time.RFC3339)})
		}
	}
	return nil
}

func (s *marketSource) News(ctx context.Context, market, symbol string, limit int) (ds.MarketNews, error) {
	if !symbolRE.MatchString(symbol) {
		return ds.MarketNews{}, fmt.Errorf("代码 %q 不合法", truncate(symbol, 40))
	}
	if limit <= 0 {
		limit = defaultMarketNews
	}
	limit = min(limit, maxMarketNews)
	var res ds.MarketNews
	if err := s.callIsolated(ctx, market, ds.MarketCapNews, "news.list", map[string]any{"market": market, "symbol": symbol, "limit": limit}, &res); err != nil {
		return ds.MarketNews{}, err
	}
	if err := cleanMarketNews(symbol, limit, &res); err != nil {
		return ds.MarketNews{}, s.invalid("news.list", err)
	}
	return res, nil
}

// cleanMarketNews 把资讯当不可信内容清洗：去控制字符、标题截到 200 字、链接只收 http/https、按 id 去重、按发布时间从新到旧，最多 limit 条。
func cleanMarketNews(symbol string, limit int, res *ds.MarketNews) error {
	if len(res.Items) > maxMarketNews {
		return fmt.Errorf("返回 %d 条，超过上限 %d", len(res.Items), maxMarketNews)
	}
	if q := res.Query.Symbol; q != "" && q != symbol {
		return fmt.Errorf("query 里的代码 %q 不是请求的 %s", truncate(q, 40), symbol)
	}
	res.Query.NameCn = truncate(cleanText(res.Query.NameCn), 100)
	out := make([]ds.MarketNewsItem, 0, len(res.Items))
	seen := map[string]bool{}
	for _, n := range res.Items {
		n.ID = truncate(cleanText(n.ID), 200)
		n.Title = truncate(cleanText(n.Title), maxMarketNewsTitle)
		if n.ID == "" || n.Title == "" || seen[n.ID] {
			continue
		}
		if n.PublishedAt > 0 && n.PublishedAt < 1e12 { // 秒级时间戳按秒换算（与 news_source 一致）
			n.PublishedAt *= 1000
		}
		if n.PublishedAt <= 0 {
			continue
		}
		seen[n.ID] = true
		n.URL = safeHTTPURL(n.URL)
		n.Source = truncate(cleanText(n.Source), 40)
		if n.Lang = strings.ToLower(strings.TrimSpace(n.Lang)); !langRE.MatchString(n.Lang) {
			n.Lang = ""
		}
		n.Mentions = cleanMentions(n.Mentions)
		out = append(out, n)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].PublishedAt > out[j].PublishedAt })
	if len(out) > limit {
		out = out[:limit]
	}
	res.Items = out
	return nil
}

// cleanMentions 只留格式合法的代码，去重，最多 maxMentions 个。
func cleanMentions(in []string) []string {
	var out []string
	for _, m := range in {
		if m = strings.TrimSpace(m); symbolRE.MatchString(m) && !slices.Contains(out, m) && len(out) < maxMentions {
			out = append(out, m)
		}
	}
	return out
}

// cleanRFC3339 把时间统一成 RFC3339 UTC；不合法的清空（不当作“刚刚”）。
func cleanRFC3339(s string) string {
	t, err := time.Parse(time.RFC3339, strings.TrimSpace(s))
	if err != nil {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func (s *marketSource) Financials(ctx context.Context, market, symbol string, limit int) ([]ds.MarketFinancial, error) {
	if !symbolRE.MatchString(symbol) {
		return nil, fmt.Errorf("代码 %q 不合法", truncate(symbol, 40))
	}
	if limit <= 0 {
		limit = defaultFinancialRows
	}
	limit = min(limit, maxFinancialRows)
	var res struct {
		Items []ds.MarketFinancial `json:"items"`
	}
	if err := s.callIsolated(ctx, market, ds.MarketCapFinancials, "financials.quarterly", map[string]any{"market": market, "symbol": symbol, "limit": limit}, &res); err != nil {
		return nil, err
	}
	out, err := cleanFinancials(limit, res.Items)
	if err != nil {
		return nil, s.invalid("financials.quarterly", err)
	}
	return out, nil
}

// cleanFinancials 丢掉日期不对或分不清单季 / 全年的行；同一报告期、同一类型出现两行（多半是单季和累计混了）时两行都丢，不猜。
// 按报告期从新到旧（同期单季在前），最多 limit 行。
func cleanFinancials(limit int, in []ds.MarketFinancial) ([]ds.MarketFinancial, error) {
	if len(in) > maxFinancialRows {
		return nil, fmt.Errorf("返回 %d 行，超过上限 %d", len(in), maxFinancialRows)
	}
	count := map[string]int{}
	for _, f := range in {
		count[f.PeriodEnd+"|"+f.PeriodType]++
	}
	out := make([]ds.MarketFinancial, 0, len(in))
	for _, f := range in {
		if !validDate(f.PeriodEnd) || f.PeriodType != ds.PeriodQuarter && f.PeriodType != ds.PeriodFY || count[f.PeriodEnd+"|"+f.PeriodType] > 1 {
			continue
		}
		for _, v := range []**float64{&f.Revenue, &f.RevenueYoY, &f.NetIncome, &f.NetIncomeYoY, &f.EPS, &f.ROE, &f.GrossMargin} {
			if *v != nil && !finite(**v) {
				*v = nil
			}
		}
		if f.Currency != "" && !currencyRE.MatchString(f.Currency) {
			f.Currency = ""
		}
		f.Source = truncate(cleanText(f.Source), 40)
		out = append(out, f)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].PeriodEnd != out[j].PeriodEnd {
			return out[i].PeriodEnd > out[j].PeriodEnd
		}
		return out[i].PeriodType == ds.PeriodQuarter && out[j].PeriodType == ds.PeriodFY
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// cleanOHLC 要求开高低收为正的有限数、量额为非负有限数，并防御性夹紧高低价（high ≥ max(open, close)，low ≤ min(open, close)）。
func cleanOHLC(o, h, l, c *float64, v, amount float64) error {
	for _, x := range []float64{*o, *h, *l, *c} {
		if !positive(x) {
			return fmt.Errorf("开高低收必须是正的有限数")
		}
	}
	if !finite(v) || v < 0 || !finite(amount) || amount < 0 {
		return fmt.Errorf("成交量或成交额必须是非负有限数")
	}
	*h = max(*h, *o, *c)
	*l = min(*l, *o, *c)
	return nil
}

func finite(x float64) bool   { return !math.IsNaN(x) && !math.IsInf(x, 0) }
func positive(x float64) bool { return finite(x) && x > 0 }

func validDate(s string) bool {
	_, err := time.Parse(time.DateOnly, s)
	return err == nil
}

// MaxBatch 是清单声明的 maxBatch（ds.BatchLimiter）：宿主按它给 quotes.snapshot、fundamentals.snapshot 分批。
func (s *marketSource) MaxBatch() int { return s.p.manifest.Batch() }
