package ext

import (
	"context"
	"fmt"
	"math"
	"regexp"
	"slices"
	"sort"
	"strings"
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
	if err := s.call(ctx, market, ds.MarketCapIntraday, "bars.intraday", params, &res); err != nil {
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
