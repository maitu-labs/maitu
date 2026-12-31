package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"math"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/datasource/events"
	"market-thermometer/internal/indicator/readbar"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/quote"
	"market-thermometer/internal/sim"
	"market-thermometer/internal/store"
)

// V8“我的今天”：自选与持仓里今天有情况的股票，每只一行写清“名称 代码 涨跌 + 原因”，按严重程度排序。
// 原因在服务端合成：大涨大跌与涨跌停、盘中异动（V2 采集缓冲）、关联资讯与公告、告警触发、均线突破、放量、
// 近几天的解禁与回购等公司事件。没有情况的股票只计数（“另有 N 只今天无异常”），不留白。

const (
	mydayGroupHold  = "hold"
	mydayGroupWatch = "watch"
)

type mydayReason struct {
	Kind   string `json:"kind"` // move | alert | unusual | news | ma | volume | event
	Tone   string `json:"tone"` // up | down | warn | bad | info | ""
	Text   string `json:"text"`
	Detail string `json:"detail,omitempty"`
	Sev    int    `json:"sev"` // 1 留意、2 需要看、3 马上看
	Time   string `json:"time,omitempty"`
	Href   string `json:"href,omitempty"` // 站内链接（资讯详情）
}

type mydayRow struct {
	Kind      string   `json:"kind"`
	Code      string   `json:"code"`
	Name      string   `json:"name"`
	Group     string   `json:"group"` // hold | watch
	Price     *float64 `json:"price"`
	PreClose  *float64 `json:"preClose"`
	Pct       *float64 `json:"pct"` // 小数
	QuoteTime string   `json:"quoteTime,omitempty"`
	// QuoteNote：报价待核等说明（v7 H1）；有说明时 Price 为空，持仓市值按本地收盘估。
	QuoteNote string `json:"quoteNote,omitempty"`
	Daily     bool   `json:"daily,omitempty"`
	Waiting   bool   `json:"waiting,omitempty"`
	// NoTrade：报价那一天没有成交，Price 是前一次收盘；页面写“无成交”，不写 0.00%。
	NoTrade bool          `json:"noTrade,omitempty"`
	Qty     float64       `json:"qty,omitempty"`
	Value   *float64      `json:"value,omitempty"`
	DayPnL  *float64      `json:"dayPnL,omitempty"`
	Sev     int           `json:"sev"`
	Reasons []mydayReason `json:"reasons"`
	// Flagged：今天“有情况”。只有零星大单异动（大盘股天天都有）不算，严重度 ≥2 或有异动以外的原因才算。
	Flagged bool `json:"flagged"`
	// v4 P8：一句话原因（规则合成）：最要紧的原因 + 所属行业涨跌 + 其余原因，标签就是依据。没有情况时为空。
	Summary string `json:"summary,omitempty"`
}

type mydayHoldings struct {
	Pending     bool     `json:"pending,omitempty"` // 账户回放不全，不展示部分账户的合计
	Waiting     int      `json:"waiting,omitempty"`
	Cash        *float64 `json:"cash,omitempty"` // 暂无合计时供随后推送恢复总资产
	Available   bool     `json:"available"`
	Count       int      `json:"count"`
	Accounts    int      `json:"accounts"`
	Value       *float64 `json:"value"`
	DayPnL      *float64 `json:"dayPnL"`
	DayPnLPct   *float64 `json:"dayPnLPct"`
	Equity      *float64 `json:"equity"`
	StockWeight *float64 `json:"stockWeight"` // 持仓市值 ÷ 账户总资产
	Note        string   `json:"note,omitempty"`
}

type mydayResponse struct {
	AsOf     string         `json:"asOf"`
	Counts   map[string]int `json:"counts"` // mine / hold / watch / flagged
	Rows     []mydayRow     `json:"rows"`   // 有情况的在前，没情况的在后
	Holdings mydayHoldings  `json:"holdings"`
	Sources  map[string]any `json:"sources"` // 各原因来源是否可用（异动采集中、报价失败等），前端写进页脚
	// Proposals：等主人处理的调仓提案，最新的在前；没有时不带这个字段。不进缓存，批准或忽略后马上就变。
	Proposals []mydayProposal `json:"proposals,omitempty"`
}

// mydayProposal 是首页提醒用的一份待处理提案；清单在点开预览时再取。
type mydayProposal struct {
	ID          int64  `json:"id"`
	AccountID   int64  `json:"accountId"`
	AccountName string `json:"accountName"`
	Strategy    string `json:"strategy"`
	SignalDate  string `json:"signalDate"`
	Orders      int    `json:"orders"`
}

// mydaySec 是一只“我的”证券。
type mydaySec struct {
	Kind      string
	Code      string
	Group     string
	Qty       float64
	Close     float64
	CloseDate string
}

type mydayBase struct {
	kind    string
	closes  []float64 // 前复权到最近一根日线的收盘（升序，最多 60 根）
	lastDay string
	amounts []float64 // 今天以前最近 20 个交易日的成交额（元），盘中“同一时段”比较用
	// days 是最近约 130 天的不复权日线与扩展字段（与 K 线读盘同一输入），收盘后与休市日按 K 线读盘口径算放量。
	days []readbar.RawDay
}

type mydayCache struct {
	flight   singleflight.Group
	gen      uint64 // 每次失效都换代，旧计算可以返回给原请求，但不能覆盖新缓存。
	mu       sync.Mutex
	resp     *mydayResponse
	at       time.Time
	mine     []mydaySec
	cash     float64
	accounts mydayHoldings
	mineAt   time.Time
	baseDay  string
	base     map[string]mydayBase
	// volFP 记下休市时段（收盘后、休市日、开盘前）每只证券的放量倍数；同一交易日的倍数变了说明数值随时钟漂移，
	// 数据健康“数值一致性”据此报警。
	volFP mydayVolumePrint
	// sims：持仓页盘中接口（v7 W6，holdings_live.go）按账户缓存的回放结果，委托有变化或换日时重算。
	sims map[int64]simLiveBase
}

// mydayVolumePrint：同一个已收盘交易日的放量倍数指纹。
type mydayVolumePrint struct {
	day    string
	ratios map[string]float64
	drifts []volumeDrift
}

type volumeDrift struct {
	Code     string  `json:"code"`
	Day      string  `json:"day"`
	From, To float64 `json:"-"`
	At       string  `json:"at"`
}

// invalidateBase：每日同步写入新日线后，下一次重新读日线基准（否则收盘当天读到的基准缺当天这根）。
func (c *mydayCache) invalidateBase(string) {
	c.mu.Lock()
	c.gen++
	c.base, c.baseDay, c.resp = nil, "", nil
	if c.accounts.Pending {
		c.mine = nil // 核心指标补齐后立即重新回放
	}
	c.sims = nil // 新日线写入后持仓的收盘价变了
	c.mu.Unlock()
}

func (c *mydayCache) invalidate() {
	c.mu.Lock()
	c.gen++
	c.resp = nil
	c.mu.Unlock()
}

func (c *mydayCache) invalidateQuotes() { c.invalidate() }

// 自选变化要同时撤掉 60 秒的证券名单和页面响应，旧一代的读取不能把它们写回来。
func (c *mydayCache) invalidateMine() {
	c.mu.Lock()
	c.gen++
	c.mine, c.resp = nil, nil
	c.mu.Unlock()
}

// loadMine 读取自选、组合成分与模拟盘持仓（60 秒缓存）。持仓来自模拟盘（只读回放，不写库）。
func (s *Server) loadMine(ctx context.Context) ([]mydaySec, float64, mydayHoldings) {
	c := &s.home.myday
	c.mu.Lock()
	if c.mine != nil && s.now().Sub(c.mineAt) < time.Minute {
		mine, cash, summary := c.mine, c.cash, c.accounts
		c.mu.Unlock()
		return mine, cash, summary
	}
	gen := c.gen
	c.mu.Unlock()
	byKey := map[string]*mydaySec{}
	var order []string
	add := func(kind, code, group string, qty float64) {
		if kind == store.SecOFund || len(code) != 6 {
			return
		}
		key := kind + ":" + code
		if cur, ok := byKey[key]; ok {
			if group == mydayGroupHold {
				cur.Group = mydayGroupHold
				cur.Qty += qty
			}
			return
		}
		byKey[key] = &mydaySec{Kind: kind, Code: code, Group: group, Qty: qty}
		order = append(order, key)
	}
	cash, summary := 0.0, mydayHoldings{}
	if accs, err := s.store.SimAccounts(ctx); err == nil {
		summary.Accounts = len(accs)
		for _, a := range accs {
			v, err := job.PreviewSim(ctx, s.store, s.hub, market.CN, a.ID, s.now())
			if err != nil || v == nil {
				summary.Pending = true
				summary.Note = "模拟账户仍在，暂时无法读取完整持仓"
				if errors.Is(err, job.ErrNeedSync) {
					summary.Note = "模拟账户仍在，核心指标补齐后显示持仓"
				}
				continue
			}
			cash += v.State.Cash
			for _, p := range v.State.Positions {
				if p.Qty > 0 {
					add(p.Kind, p.Code, mydayGroupHold, p.Qty)
					if m := byKey[p.Kind+":"+p.Code]; m != nil {
						m.Close, m.CloseDate = p.Price, p.PriceDate
					}
				}
			}
		}
	} else {
		summary.Pending = true
		summary.Note = "暂时无法读取模拟账户列表"
	}
	if watched, err := s.store.StockWatched(ctx); err == nil {
		for _, w := range watched {
			add(w.Kind, w.Code, mydayGroupWatch, 0)
		}
	}
	if ports, err := s.store.Portfolios(ctx); err == nil {
		for _, p := range ports {
			for _, it := range p.Items {
				add(it.Kind, it.Code, mydayGroupWatch, 0)
			}
		}
	}
	mine := make([]mydaySec, 0, len(order))
	for _, k := range order {
		mine = append(mine, *byKey[k])
	}
	c.mu.Lock()
	if c.gen == gen && ctx.Err() == nil {
		c.mine, c.cash, c.accounts, c.mineAt = mine, cash, summary, s.now()
	}
	c.mu.Unlock()
	return mine, cash, summary
}

// mydayBaseFor 读取均线与成交额基准（每个交易日算一次）。
func (s *Server) mydayBaseFor(ctx context.Context, mine []mydaySec, gen uint64) map[string]mydayBase {
	c := &s.home.myday
	day := s.now().In(ds.Shanghai).Format(time.DateOnly)
	c.mu.Lock()
	if c.baseDay == day && c.base != nil {
		missing := false
		for _, m := range mine {
			if _, ok := c.base[m.Code]; !ok {
				missing = true
				break
			}
		}
		if !missing {
			base := c.base
			c.mu.Unlock()
			return base
		}
	}
	c.mu.Unlock()
	after := s.now().In(ds.Shanghai).AddDate(0, 0, -130).Format(time.DateOnly)
	out := map[string]mydayBase{}
	for _, m := range mine {
		bars, err := s.store.StockBars(ctx, m.Code, after)
		if err != nil || len(bars) == 0 {
			out[m.Code] = mydayBase{kind: m.Kind}
			continue
		}
		// 不复权收盘 + 除权乘数：前复权到最后一根 qfq_t = Close_t ÷ Π_{k>t} Mult_k，均线才不会被除权缺口拉偏。
		closes := make([]float64, len(bars))
		div := 1.0
		for i := len(bars) - 1; i >= 0; i-- {
			closes[i] = bars[i].Close / div
			if bars[i].Mult > 0 {
				div *= bars[i].Mult
			}
		}
		if len(closes) > 60 {
			closes = closes[len(closes)-60:]
		}
		b := mydayBase{kind: m.Kind, closes: closes, lastDay: bars[len(bars)-1].Date}
		if ext, err := s.store.StockExtAfter(ctx, m.Code, after); err == nil {
			b.days = readbarRawDays(bars, ext, "9999-12-31")
			for _, e := range ext {
				if e.Date < day {
					b.amounts = append(b.amounts, e.Amount)
				}
			}
			if len(b.amounts) > 20 {
				b.amounts = b.amounts[len(b.amounts)-20:]
			}
		}
		out[m.Code] = b
	}
	c.mu.Lock()
	if c.gen == gen && ctx.Err() == nil {
		c.base, c.baseDay = out, day
	}
	c.mu.Unlock()
	return out
}

// homeMyDay GET /api/home/my-day
func (s *Server) homeMyDay(w http.ResponseWriter, r *http.Request) {
	s.startHome()
	resp, err := s.loadMyDay(r.Context())
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	out := *resp // 缓存里的那份是共用的，不改它
	if out.Proposals, err = s.mydayProposals(r.Context()); err != nil {
		log.Printf("web: my-day proposals: %v", err)
		out.Sources = maps.Clone(out.Sources)
		out.Sources["proposals"] = map[string]any{"available": false, "reason": "待处理提案暂时读不到，请到持仓页看"}
	}
	writeJSON(w, http.StatusOK, out)
}

// mydayProposals 列出全部模拟账户里待审批的提案。
func (s *Server) mydayProposals(ctx context.Context) ([]mydayProposal, error) {
	items, err := s.store.PendingSimProposals(ctx)
	if err != nil || len(items) == 0 {
		return nil, err
	}
	keys := make([]string, 0, len(items))
	for _, p := range items {
		if p.StrategyKey != "" {
			keys = append(keys, p.StrategyKey)
		}
	}
	names, err := job.StrategyKeyNames(ctx, s.store, keys)
	if err != nil {
		return nil, err
	}
	accounts, err := s.store.SimAccounts(ctx)
	if err != nil {
		return nil, err
	}
	accountNames := map[int64]string{}
	for _, a := range accounts {
		accountNames[a.ID] = a.Name
	}
	out := make([]mydayProposal, 0, len(items))
	for _, p := range items {
		var plan struct {
			Orders []json.RawMessage `json:"orders"`
		}
		if err := json.Unmarshal(p.Plan, &plan); err != nil {
			return nil, fmt.Errorf("提案 %d 的清单读不出来：%w", p.ID, err)
		}
		out = append(out, mydayProposal{ID: p.ID, AccountID: p.AccountID, AccountName: accountNames[p.AccountID], Strategy: names[p.StrategyKey], SignalDate: p.SignalDate, Orders: len(plan.Orders)})
	}
	return out, nil
}

func (c *mydayCache) cached(now time.Time) (*mydayResponse, uint64) {
	ttl := time.Minute
	if isCNTradingSession(now) {
		ttl = 10 * time.Second
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.resp != nil && now.Sub(c.at) < ttl {
		return c.resp, c.gen
	}
	return nil, c.gen
}

// 首页、今日一句话和超时后的单项请求共用同一代计算。每个调用者独立取消，待处理提案仍在返回前现查。
func (s *Server) loadMyDay(ctx context.Context) (*mydayResponse, error) {
	c := &s.home.myday
	resp, gen := c.cached(s.now())
	if resp != nil {
		return resp, nil
	}
	return sharedLoad(ctx, s, &c.flight, strconv.FormatUint(gen, 10), 2*time.Minute, func(ctx context.Context) (*mydayResponse, error) {
		// 第一次检查与进入共享计算之间，上一轮可能已完成。
		if hit, _ := c.cached(s.now()); hit != nil {
			return hit, nil
		}
		out := s.buildMyDay(ctx, gen)
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		c.mu.Lock()
		if c.gen == gen {
			c.resp, c.at = out, s.now()
		}
		c.mu.Unlock()
		return out, nil
	})
}

func (s *Server) buildMyDay(ctx context.Context, gen uint64) *mydayResponse {
	now := s.now()
	local := now.In(ds.Shanghai)
	mine, cash, h := s.loadMine(ctx)
	resp := &mydayResponse{AsOf: local.Format(time.RFC3339), Counts: map[string]int{}, Rows: []mydayRow{}, Sources: map[string]any{}}
	if len(mine) == 0 {
		if !h.Pending {
			h.Note = "还没有模拟盘持仓"
		}
		resp.Holdings = h
		return resp
	}
	secs := make([]store.Security, 0, len(mine))
	codes := make([]string, 0, len(mine))
	mineCodes := map[string]bool{}
	for _, m := range mine {
		secs = append(secs, store.Security{Kind: m.Kind, Code: m.Code})
		codes = append(codes, m.Code)
		mineCodes[m.Code] = true
	}
	// 本地日线基准不依赖实时价格，取报价时就能读，合成各行前再汇合。
	var base map[string]mydayBase
	var wg sync.WaitGroup
	wg.Go(func() { base = s.mydayBaseFor(ctx, mine, gen) })
	names := s.secNames(ctx, secs)
	quotes, qerr := s.liveQuotesFor(ctx, secs)
	wg.Wait()
	if qerr != nil {
		resp.Sources["quotes"] = map[string]any{"available": false, "reason": "实时报价暂时取不到，涨跌用最近一轮全市场扫描"}
	}
	var snap *job.HomeMarketSnapshot
	if st := s.home.market.Status(); st.Snapshot != nil {
		snap = st.Snapshot
	}
	industryOf := s.mydayIndustries(ctx, snap)
	funds := map[string]string{}
	for _, m := range mine {
		if m.Kind == store.SecFund {
			funds[m.Code] = names[m.Kind+":"+m.Code]
		}
	}
	reasons := s.mydayReasons(ctx, codes, mineCodes, funds, local, resp.Sources)

	vmode := volumeModeAt(local, func(date string) bool {
		open, err := s.store.IsTradingDay(ctx, date)
		if err != nil {
			t, _ := time.Parse(time.DateOnly, date)
			return t.Weekday() != time.Saturday && t.Weekday() != time.Sunday
		}
		return open
	})
	closedRatios := map[string]float64{}
	var value, pnl, prevValue float64
	held, waiting := 0, 0
	quotedHold := true
	session := s.mydaySession(ctx, now, snap)
	for _, m := range mine {
		row := mydayRow{Kind: m.Kind, Code: m.Code, Name: names[m.Kind+":"+m.Code], Group: m.Group, Qty: m.Qty, Reasons: []mydayReason{}}
		// v7 W6：估值价与持仓页盘中共用一份（holdings_live.go）。
		q, quoted := quotes[m.Kind+":"+m.Code]
		var mark holdingMark
		if m.Group == mydayGroupHold {
			held++
			var reason string
			mark, reason, row.Daily = s.holdingPrice(ctx, session, m, q, quoted)
			row.QuoteNote = holdingNotes[reason]
			row.NoTrade = reason == "" && !row.Daily && quoted && noTradeQuote(q)
			row.Waiting = holdingWaiting(reason)
			if row.Waiting {
				waiting++
			}
			if reason == "" {
				v, d, pv, _ := mark.amounts(m.Qty)
				row.Value, row.DayPnL = floatPtr(v), floatPtr(d)
				value, pnl, prevValue = value+v, pnl+d, prevValue+pv
			} else if m.Close > 0 {
				row.Value = floatPtr(m.Close * m.Qty)
				value += *row.Value
			} else {
				quotedHold = false
			}
		} else {
			mark = markHolding(q, quoted, snap, m.Code, base[m.Code].ref(m.Code, now, session.cal))
			if mark.Suspect {
				row.QuoteNote = "报价待核"
			} else if quoted && q.Halted {
				row.QuoteNote = "停牌"
			} else {
				row.NoTrade = quoted && noTradeQuote(q)
			}
		}
		row.QuoteTime = mark.Time
		price, pre := mark.Price, mark.PreClose
		if price > 0 && row.QuoteNote == "" {
			row.Price = floatPtr(price)
			if pre > 0 {
				row.PreClose = floatPtr(pre)
				row.Pct = floatPtr(price/pre - 1)
			}
		}
		if row.QuoteNote != "" {
			price, pre = 0, 0 // 涨跌、均线等原因不按估值用的收盘价算
		}
		row.Reasons = append(row.Reasons, moveReasons(m.Code, row.Name, mark.Day, price, pre)...)
		row.Reasons = append(row.Reasons, reasons[m.Code]...)
		row.Reasons = append(row.Reasons, maReasons(base[m.Code], price, pre)...)
		vr, ratio, ok := base[m.Code].volume(m.Code, vmode, quotes[m.Kind+":"+m.Code])
		row.Reasons = append(row.Reasons, vr...)
		if ok && !vmode.Intraday {
			closedRatios[m.Code] = ratio
		}
		sortReasons(row.Reasons)
		for _, rs := range row.Reasons {
			row.Sev = max(row.Sev, rs.Sev)
		}
		row.Flagged = mydayFlagged(row)
		if row.Flagged {
			ind := mydayIndustry{}
			if m.Kind == store.SecStock {
				ind = industryOf(m.Code)
			}
			row.Summary = mydaySummary(row, ind)
		}
		resp.Rows = append(resp.Rows, row)
		resp.Counts[m.Group]++
		if row.Flagged {
			resp.Counts["flagged"]++
		}
	}
	resp.Counts["mine"] = len(mine)
	if !vmode.Intraday && !vmode.Warmup {
		s.recordVolumePrint(vmode.Closed, closedRatios, local, gen)
	}
	sortMyDayRows(resp.Rows)
	h.Count, h.Waiting = held, waiting
	switch {
	case h.Pending:
		// 不能把回放成功的部分账户当作全部持仓。
	case h.Accounts == 0:
		h.Note = "还没有模拟盘账户；持仓盈亏和仓位按模拟盘持仓计算"
	case held == 0:
		h.Available = true
		h.Value, h.DayPnL = floatPtr(0), floatPtr(0)
		h.Equity = floatPtr(cash)
		if cash > 0 {
			h.StockWeight = floatPtr(0)
		}
		h.Note = "模拟盘目前空仓"
	case !quotedHold:
		h.Cash = floatPtr(cash)
		h.Note = "部分持仓暂时取不到报价，持仓盈亏稍后再算"
	default:
		h.Available = true
		h.Value = floatPtr(value)
		if prevValue > 0 && waiting == 0 {
			h.DayPnL = floatPtr(pnl)
			h.DayPnLPct = floatPtr(pnl / prevValue)
		}
		if eq := cash + value; eq > 0 {
			h.Equity = floatPtr(eq)
			h.StockWeight = floatPtr(value / eq)
		}
	}
	resp.Holdings = h
	for _, row := range resp.Rows {
		if row.Name == "" {
			if s.names != nil {
				s.names.Request(row.Code)
			}
		}
	}
	return resp
}

func floatPtr(x float64) *float64 {
	if math.IsNaN(x) || math.IsInf(x, 0) {
		return nil
	}
	return &x
}

// dayStartMS 是“今天的消息”的起点：当前（或最近一个）交易日的前一个交易日收盘（15:00）。盘前看昨晚到今晨的公告，
// 收盘后与周末仍保留这个交易日的全部资讯与告警（当日总结），不在 15:00 一刀切掉。只按工作日推算，节假日按工作日处理。
func dayStartMS(local time.Time) int64 {
	weekend := func(t time.Time) bool { return t.Weekday() == time.Saturday || t.Weekday() == time.Sunday }
	anchor := time.Date(local.Year(), local.Month(), local.Day(), 15, 0, 0, 0, ds.Shanghai)
	for weekend(anchor) {
		anchor = anchor.AddDate(0, 0, -1)
	}
	start := anchor.AddDate(0, 0, -1)
	for weekend(start) {
		start = start.AddDate(0, 0, -1)
	}
	return start.UnixMilli()
}

// mydayReasons 合成按代码的原因：盘中异动、资讯与公告、告警触发、近几天的公司事件。
// funds 是自选与持仓里的场内基金（代码 → 名称），资讯只认标题里点了它名字或代码的（newsReasons）。
func (s *Server) mydayReasons(ctx context.Context, codes []string, mine map[string]bool, funds map[string]string, local time.Time, sources map[string]any) map[string][]mydayReason {
	out := map[string][]mydayReason{}
	// 盘中异动（V2 采集缓冲，按代码合并成“14:09 大单卖出 1159 手 等 23 条”）。
	if s.tdxMonitor != nil {
		res, unusual := s.tdxMonitor.UnusualByCode(ctx, mine)
		switch {
		case !res.Available:
			sources["unusual"] = map[string]any{"available": false, "reason": res.Reason}
		case res.Warming:
			sources["unusual"] = map[string]any{"available": false, "reason": fmt.Sprintf("盘中异动采集中（已用 %d 秒）", res.ElapsedSec)}
		default:
			sources["unusual"] = map[string]any{"available": true}
			// 开盘前拿到的还是上一交易日的异动：写上日期，“14:09”才不会被当成今天的。
			day := ""
			if len(res.Day) == 10 && res.Day != local.Format(time.DateOnly) {
				day = res.Day[5:]
			}
			out = mergeReasons(out, unusualReasons(unusual, day))
		}
	}
	since := dayStartMS(local)
	if news, err := s.store.News(ctx, store.NewsQuery{Codes: codes, SinceTS: since, Limit: 200}); err == nil {
		out = mergeReasons(out, newsReasons(news, mine, funds))
	}
	if logs, err := s.store.PriceAlertLogs(ctx, 200); err == nil {
		out = mergeReasons(out, alertReasons(logs, mine, since))
	}
	today := local.Format(time.DateOnly)
	to := local.AddDate(0, 0, 7).Format(time.DateOnly)
	kinds := map[string]string{}
	for _, c := range codes {
		kind := store.SecStock
		if _, ok := funds[c]; ok {
			kind = store.SecFund
		}
		kinds[kind+":"+c] = kind
	}
	if evs, err := s.store.CorporateEvents(ctx, kinds, today, to); err == nil {
		out = mergeReasons(out, eventReasons(evs, local))
	}
	return out
}

func mergeReasons(dst, src map[string][]mydayReason) map[string][]mydayReason {
	for k, v := range src {
		dst[k] = append(dst[k], v...)
	}
	return dst
}

// moveReasons：涨跌停（按 day 这个行情所属交易日的涨跌幅限制）3 级，涨跌 ≥5% 2 级，≥3% 1 级。
func moveReasons(code, name, day string, price, pre float64) []mydayReason {
	if price <= 0 || pre <= 0 {
		return nil
	}
	pct := price/pre - 1
	switch {
	case sim.AtPriceLimit(code, name, day, sim.Buy, pre, price, 1):
		return []mydayReason{{Kind: "move", Tone: "up", Text: "涨停", Sev: 3}}
	case sim.AtPriceLimit(code, name, day, sim.Sell, pre, price, 1):
		return []mydayReason{{Kind: "move", Tone: "down", Text: "跌停", Sev: 3}}
	case pct >= 0.05:
		return []mydayReason{{Kind: "move", Tone: "up", Text: fmt.Sprintf("大涨 %.1f%%", pct*100), Sev: 2}}
	case pct <= -0.05:
		return []mydayReason{{Kind: "move", Tone: "down", Text: fmt.Sprintf("大跌 %.1f%%", -pct*100), Sev: 2}}
	case pct >= 0.03:
		return []mydayReason{{Kind: "move", Tone: "up", Text: fmt.Sprintf("涨 %.1f%%", pct*100), Sev: 1}}
	case pct <= -0.03:
		return []mydayReason{{Kind: "move", Tone: "down", Text: fmt.Sprintf("跌 %.1f%%", -pct*100), Sev: 1}}
	}
	return nil
}

// unusualPrice 是异动白话开头的成交价（“8.98 元大单卖出 1.8 万手”），标签里去掉，悬停里保留。
var unusualPrice = regexp.MustCompile(`^[\d.]+ 元`)

// unusualReasons 把每只股票的异动写成一条：标签写最近一条的时间、内容和总条数（“14:09 大单卖出 1159 手 等 23 条”），
// 带价格的原句放悬停。day 是异动所在的日期（MM-DD），今天的为空。
func unusualReasons(by map[string]job.UnusualCount, day string) map[string][]mydayReason {
	out := map[string][]mydayReason{}
	for code, a := range by {
		text := strings.TrimSpace(a.Latest.Text)
		if text == "" {
			text = strings.TrimSpace(a.Latest.Desc)
		}
		clock := strings.TrimSpace(day + " " + shortClock(a.Latest.Time))
		label := strings.TrimSpace(clock + " " + clipRunes(unusualPrice.ReplaceAllString(text, ""), 20))
		detail := clipRunes(text, 40)
		if a.N > 1 {
			label += fmt.Sprintf(" 等 %d 条", a.N)
			detail += fmt.Sprintf("（共 %d 条盘中异动）", a.N)
		}
		tone := ""
		switch {
		case a.Latest.Dir > 0:
			tone = "up"
		case a.Latest.Dir < 0:
			tone = "down"
		}
		// 大盘股每天都有几条大单异动，10 条以上才算“需要看”。
		sev := 1
		if a.N >= 10 {
			sev = 2
		}
		out[code] = append(out[code], mydayReason{Kind: "unusual", Tone: tone, Text: label, Detail: detail, Sev: sev, Time: clock})
	}
	return out
}

// newsReasons：每只股票取今天重要度最高的一条资讯或公告。重要度 ≥3 为 3 级，2 为 2 级，其余 1 级。
// v7 W1：场内基金（funds，代码 → 名称）按 v6.1 P2-4 的规则只收标题里带它名称或代码的资讯——挂在宽基 ETF 上的
// 大盘新闻（“A 股收盘……”“三大指数……”）不算它今天的情况（12-21 的“我的”列表里 510300 挂满了大盘收盘新闻）。
func newsReasons(news []store.NewsRecord, mine map[string]bool, funds map[string]string) map[string][]mydayReason {
	best := map[string]store.NewsRecord{}
	count := map[string]int{}
	for _, n := range news {
		for _, code := range n.Codes {
			if !mine[code] {
				continue
			}
			if name, fund := funds[code]; fund && !newsMentionsFund(n.Title, code, name) {
				continue
			}
			count[code]++
			cur, ok := best[code]
			if !ok || n.Importance > cur.Importance || (n.Importance == cur.Importance && n.TS > cur.TS) {
				best[code] = n
			}
		}
	}
	out := map[string][]mydayReason{}
	for code, n := range best {
		label := "资讯"
		for _, t := range n.Tags {
			if t == "announcement" {
				label = "公告"
			}
		}
		title := strings.TrimSpace(n.Title)
		if title == "" {
			title = strings.TrimSpace(n.Content)
		}
		// 只有公司自己的重要公告（重要度 ≥3）才是“马上看”；提到多家公司的行业新闻最多“需要看”。
		sev := 1
		switch {
		case n.Importance >= 3 && label == "公告":
			sev = 3
		case n.Importance >= 2:
			sev = 2
		}
		r := mydayReason{Kind: "news", Tone: "info", Text: label + "：" + clipRunes(title, 16), Detail: title, Sev: sev,
			Time: time.UnixMilli(n.TS).In(ds.Shanghai).Format("15:04"), Href: "#/news/" + n.ID + "?category=all"}
		if count[code] > 1 {
			r.Detail = fmt.Sprintf("%s（今天共 %d 条相关资讯）", title, count[code])
		}
		out[code] = append(out[code], r)
	}
	return out
}

// newsMentionsFund（v6.1 P2-4，与持仓页 portfolioModel.ts 的 newsMentionsFund 同一规则）：资讯算不算这只基金的——
// 标题里有它的代码，或有它名称里“××ETF”这一段（“沪深300ETF华泰柏瑞”取“沪深300ETF”）；名称里没有 ETF 的基金要有完整名称
// （至少 4 个字）。只写指数名（“沪深300 收跌”）的大盘新闻不算。
func newsMentionsFund(title, code, name string) bool {
	// v7 N2b：规则挪到 store.NewsMentionsFund，资讯“与我相关”的判定（模拟盘持仓里的场内基金）共用同一份。
	return store.NewsMentionsFund(title, code, name)
}

// alertReasons：今天触发过的告警（3 级）。
func alertReasons(logs []store.PriceAlertLog, mine map[string]bool, sinceMS int64) map[string][]mydayReason {
	out := map[string][]mydayReason{}
	seen := map[string]bool{}
	for _, l := range logs {
		if l.TriggeredAt < sinceMS || !mine[l.Code] || seen[l.Code] {
			continue
		}
		seen[l.Code] = true
		msg := strings.TrimSpace(l.Message)
		if msg == "" {
			msg = "告警已触发"
		}
		var href string
		if l.ID > 0 && l.Kind != "" && ds.TradingKind(l.Code) == l.Kind {
			href = fmt.Sprintf("#/watch?kind=%s&code=%s&alertLog=%d", l.Kind, l.Code, l.ID)
		}
		out[l.Code] = append(out[l.Code], mydayReason{Kind: "alert", Tone: "bad", Text: "告警：" + clipRunes(msg, 20), Sev: 3,
			Time: time.UnixMilli(l.TriggeredAt).In(ds.Shanghai).Format("15:04"), Href: href})
	}
	return out
}

// eventReasons：今天起 7 天内的解禁、回购、业绩预告等公司事件；明天之前的为 2 级。
func eventReasons(evs []store.CorporateEvent, local time.Time) map[string][]mydayReason {
	today := local.Format(time.DateOnly)
	tomorrow := local.AddDate(0, 0, 1).Format(time.DateOnly)
	out := map[string][]mydayReason{}
	seen := map[string]bool{}
	reports := map[string]int{}
	for _, e := range evs {
		key := e.Code + "|" + e.Type
		label := events.Kind(e.Type).Label()
		if e.Type == string(events.KindAppointment) {
			key += "|" + e.Date
			if e.ReportPeriod != "" {
				name := (events.Appointment{Period: e.ReportPeriod, Type: e.ReportType}).Label()
				if idx, ok := reports[key]; ok {
					r := &out[e.Code][idx]
					r.Text += "、" + name
					r.Detail += "；" + strings.TrimSpace(e.Title)
					continue
				}
				reports[key] = len(out[e.Code])
				label += " · " + name
			} else {
				key += "|" + e.Title
			}
		}
		if seen[key] || e.Type == "report_published" || e.Type == string(events.KindSurvey) || e.Type == string(events.KindHolder) {
			continue
		}
		seen[key] = true
		when := e.Date
		switch {
		case e.Date == today:
			when = "今天"
		case e.Date == tomorrow:
			when = "明天"
		case len(e.Date) == 10:
			when = e.Date[5:]
		}
		sev := 1
		if e.Date <= tomorrow {
			sev = 2
		}
		tone := "warn"
		if e.Type == string(events.KindBuyback) {
			tone = "info"
		}
		out[e.Code] = append(out[e.Code], mydayReason{Kind: "event", Tone: tone, Text: when + " " + label, Detail: clipRunes(strings.TrimSpace(e.Title), 40), Sev: sev})
	}
	return out
}

// maReasons：今天由上到下跌破或由下到上站上 20 / 60 日均线（昨收与现价分处均线两侧才算）。
func maReasons(b mydayBase, price, pre float64) []mydayReason {
	if price <= 0 || pre <= 0 {
		return nil
	}
	var out []mydayReason
	for _, n := range []int{60, 20} {
		if len(b.closes) < n {
			continue
		}
		sum := 0.0
		for _, c := range b.closes[len(b.closes)-n:] {
			sum += c
		}
		ma := sum / float64(n)
		switch {
		case pre >= ma && price < ma:
			sev := 1
			if n == 60 {
				sev = 2
			}
			out = append(out, mydayReason{Kind: "ma", Tone: "warn", Text: fmt.Sprintf("跌破 %d 日线", n), Detail: fmt.Sprintf("%d 日均线 %.2f", n, ma), Sev: sev})
		case pre < ma && price >= ma:
			out = append(out, mydayReason{Kind: "ma", Tone: "up", Text: fmt.Sprintf("站上 %d 日线", n), Detail: fmt.Sprintf("%d 日均线 %.2f", n, ma), Sev: 1})
		}
		if len(out) > 0 {
			break // 只报最长的一条，60 日线优先
		}
	}
	return out
}

// sessionFraction 是今天已经过去的连续竞价时间占全天（240 分钟）的比例；开盘后 15 分钟之内为 0（不判盘中放量）。
// 午间休市（11:30–13:00）停在 120/240，15:00 以后为 1。只看时分，调用方负责判断今天是不是交易日。
func sessionFraction(local time.Time) float64 {
	m := local.Hour()*60 + local.Minute()
	var done int
	switch {
	case m < 9*60+30:
		return 0
	case m <= 11*60+30:
		done = m - (9*60 + 30)
	case m < 13*60:
		done = 120
	case m <= 15*60:
		done = 120 + m - 13*60
	default:
		done = 240
	}
	if done < 15 {
		return 0
	}
	return float64(done) / 240
}

// volumeMode 决定首页“放量”看哪一天、怎么比。
type volumeMode struct {
	Intraday bool    // 盘中：今天截至现在的成交额 ÷（近 20 日平均成交额 × Frac）
	Day      string  // 今天（北京时间）
	Frac     float64 // 盘中已交易时间比例
	Closed   string  // 最近一个已收盘的交易日：收盘后、休市日、开盘前与开盘 15 分钟内都看这一天，口径与 K 线读盘相同
	// Warmup：交易日开盘后 15 分钟内（9:30–9:45）。今天的量还不够折算，上一交易日的“放量 x 倍”也不再挂在今天的行上
	// （v7 W1：12-21 09:31 的“我的”列表里 510300 还挂着上周五的“放量 2.2 倍”，看着像今天的异动）。
	Warmup bool
}

// volumeModeAt：交易日 09:45–15:30 为盘中（午休按 11:30 计，15:00 以后比例为 1；15:00–15:30 还有收盘集合竞价成交回报、
// 科创板与创业板盘后固定价格交易，量还会动）；交易日 15:30 以后看今天全天（与 K 线读盘的 15:30 定稿同一时刻）；
// 休市日、开盘前看上一个交易日全天；开盘后 15 分钟内（Warmup）不报放量。只取决于日期与交易日历，休市时段反复刷新结果不变。
func volumeModeAt(local time.Time, isOpen func(date string) bool) volumeMode {
	today := local.Format(time.DateOnly)
	m := volumeMode{Day: today}
	open := isOpen(today)
	if open && local.Hour()*60+local.Minute() >= 15*60+30 {
		m.Closed = today
		return m
	}
	if open {
		if frac := sessionFraction(local); frac > 0 {
			m.Intraday, m.Frac = true, frac
		} else if hm := local.Hour()*60 + local.Minute(); hm >= 9*60+30 {
			m.Warmup = true
		}
	}
	m.Closed = prevOpenDay(today, isOpen)
	return m
}

// prevOpenDay 是 date 之前最近的交易日（最多回看 30 天，找不到时按工作日）。
func prevOpenDay(date string, isOpen func(string) bool) string {
	t, err := time.Parse(time.DateOnly, date)
	if err != nil {
		return ""
	}
	for i := 1; i <= 30; i++ {
		d := t.AddDate(0, 0, -i).Format(time.DateOnly)
		if isOpen(d) {
			return d
		}
	}
	d := t.AddDate(0, 0, -1)
	for d.Weekday() == time.Saturday || d.Weekday() == time.Sunday {
		d = d.AddDate(0, 0, -1)
	}
	return d.Format(time.DateOnly)
}

// volume 返回放量原因与倍数（ok=false 表示算不出）。
//   - 盘中且报价是今天的：成交额是近 20 日同一时段平均的几倍（按已交易时间折算）。
//   - 交易时段（含开盘头 15 分钟）报价不是今天的（停牌、数据源没更新）：不报。v7 W1：交易时段不挂上一交易日的放量。
//   - 其余（开盘前、收盘后、休市日）：最近一个已收盘交易日的全天成交量 ÷ 20 日均量（含当日，前复权），与 K 线读盘的
//     “成交量是 20 日均量的 X 倍”同一算法；本地日线还没同步到那天时，用当天收盘后的报价补上这一根。
func (b mydayBase) volume(code string, mode volumeMode, q LiveQuote) ([]mydayReason, float64, bool) {
	if mode.Warmup || (mode.Intraday && q.Date != mode.Day) {
		return nil, 0, false
	}
	if mode.Intraday {
		ratio, ok := intradayVolumeRatio(b.amounts, q.Amount, mode.Frac)
		if !ok {
			return nil, 0, false
		}
		return volumeReasonText(ratio, "成交额是近 20 日同一时段平均的倍数（按已交易时间折算）"), ratio, true
	}
	day := mode.Closed
	ratio, ok := closedVolumeRatio(b.kind, code, b.days, day, q)
	if !ok {
		return nil, 0, false
	}
	label := day
	if len(day) == 10 {
		label = day[5:]
	}
	return volumeReasonText(ratio, fmt.Sprintf("%s 全天成交量是 20 日均量（含当日）的 %.2f 倍，与 K 线读盘同一口径", label, ratio)), ratio, true
}

// intradayVolumeRatio：今天截至现在的成交额 ÷（近 20 日平均成交额 × 已交易时间比例）。
func intradayVolumeRatio(amounts []float64, amount, frac float64) (float64, bool) {
	if frac <= 0 || amount <= 0 || len(amounts) < 10 {
		return 0, false
	}
	sum := 0.0
	for _, a := range amounts {
		sum += a
	}
	avg := sum / float64(len(amounts))
	if avg <= 0 {
		return 0, false
	}
	return amount / (avg * frac), true
}

// closedVolumeRatio 用 K 线读盘的同一套输入与算法（readbar.AdjustWith + Series 的 RelVol）算 day 这一根的量比。
func closedVolumeRatio(kind, code string, days []readbar.RawDay, day string, q LiveQuote) (float64, bool) {
	if day == "" {
		return 0, false
	}
	n := 0
	for n < len(days) && days[n].Date <= day {
		n++
	}
	in := slices.Clone(days[:n])
	if n == 0 || in[n-1].Date != day {
		// 本地还没有这一根：收盘后报价就是当天全天的量（报价日期必须对得上）。
		if q.Date != day || !(q.Volume > 0) || !(q.Price > 0) {
			return 0, false
		}
		// 除权乘数按读盘口径（前一日收盘 ÷ 除权参考价）由报价的昨收推出，除权日补的这一根才与同步后的日线一致。
		mult := 1.0
		if n > 0 && q.PreClose > 0 && in[n-1].Close > 0 {
			if r := in[n-1].Close / q.PreClose; math.Abs(r-1) > 1e-6 {
				mult = r
			}
		}
		in = append(in, readbar.RawDay{Date: day, Open: q.Open, High: q.High, Low: q.Low, Close: q.Price, Volume: q.Volume, Mult: mult})
	}
	_, digits, limitOn := readbarLimits(kind, code, "")
	bars := readbar.AdjustWith(in, limitOn, digits)
	if len(bars) == 0 || bars[len(bars)-1].Date != day {
		return 0, false
	}
	pts := readbar.Series(bars, readbar.Options{})
	rv := pts[len(pts)-1].Candle.RelVol
	if rv == nil || !(*rv > 0) {
		return 0, false
	}
	return *rv, true
}

// volumeReasonText：2 倍以上算“放量”，3 倍以上升为“需要看”。
func volumeReasonText(ratio float64, detail string) []mydayReason {
	if ratio < 2 {
		return nil
	}
	sev := 1
	if ratio >= 3 {
		sev = 2
	}
	return []mydayReason{{Kind: "volume", Tone: "warn", Text: fmt.Sprintf("放量 %.1f 倍", ratio), Detail: detail, Sev: sev}}
}

// recordVolumePrint 记下休市时段的放量倍数；同一个已收盘交易日里倍数变化超过 2% 记为“随时钟漂移”（最多留 20 条）。
func (s *Server) recordVolumePrint(day string, ratios map[string]float64, local time.Time, gen uint64) {
	c := &s.home.myday
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.gen != gen {
		return
	}
	fp := &c.volFP
	if fp.day != day {
		*fp = mydayVolumePrint{day: day, ratios: map[string]float64{}}
	}
	for code, r := range ratios {
		prev, ok := fp.ratios[code]
		if ok && prev > 0 && math.Abs(r/prev-1) > 0.02 {
			fp.drifts = append(fp.drifts, volumeDrift{Code: code, Day: day, From: prev, To: r, At: local.Format("01-02 15:04")})
			if len(fp.drifts) > 20 {
				fp.drifts = fp.drifts[len(fp.drifts)-20:]
			}
		}
		fp.ratios[code] = r
	}
}

// volumePrint 返回当前指纹的交易日、已记录的证券数与漂移记录（数据健康用）。
func (c *mydayCache) volumePrint() (string, int, []volumeDrift) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.volFP.day, len(c.volFP.ratios), slices.Clone(c.volFP.drifts)
}

func sortReasons(rs []mydayReason) {
	sort.SliceStable(rs, func(i, j int) bool { return rs[i].Sev > rs[j].Sev })
}

// atLimit 报告这一行现在是不是涨停或跌停（moveReasons 只给涨跌停 3 级）。
func atLimit(row mydayRow) bool {
	return slices.ContainsFunc(row.Reasons, func(r mydayReason) bool { return r.Kind == "move" && r.Sev >= 3 })
}

// sortMyDayRows：涨停、跌停的在最前；其余严重度高的在前，同级按原因条数、涨跌幅绝对值，持仓先于自选。
func sortMyDayRows(rows []mydayRow) {
	abs := func(p *float64) float64 {
		if p == nil {
			return 0
		}
		return math.Abs(*p)
	}
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if la, lb := atLimit(a), atLimit(b); la != lb {
			return la
		}
		if a.Sev != b.Sev {
			return a.Sev > b.Sev
		}
		if len(a.Reasons) != len(b.Reasons) {
			return len(a.Reasons) > len(b.Reasons)
		}
		if a.Group != b.Group {
			return a.Group == mydayGroupHold
		}
		return abs(a.Pct) > abs(b.Pct)
	})
}

func clipRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

func shortClock(t string) string {
	if len(t) >= 5 {
		return t[:5]
	}
	return t
}

// noTradeQuote 报告报价那一天 9:30 之后一笔都没成交：没有开盘价、成交量为 0，“现价”就是前一次收盘。停牌另有标记，指数不算。
// 前端同一条规则：web/src/quoteChange.ts 的 noTrade，改一处要一起改。
func noTradeQuote(q LiveQuote) bool {
	return !q.Halted && q.Kind != quote.KindIndex && q.Price > 0 && q.Open == 0 && q.Volume == 0 && len(q.Time) >= 16 && q.Time[11:16] >= "09:30"
}

var holdingNotes = map[string]string{
	"exrights": "今日除权", "halted": "停牌", "stale": "待报价", "suspect": "报价待核", "missing": "暂无报价",
}

func (s *Server) mydaySession(ctx context.Context, now time.Time, snap *job.HomeMarketSnapshot) holdingSession {
	phase := marketPhase(now, s.cnTradingDay(ctx, now.In(ds.Shanghai).Format(time.DateOnly))).Phase
	return s.holdingSession(ctx, now, phase, snap)
}

// mydayQuotes 推送自选报价与持仓估值。实时源不可用时，持仓仍要推送正式日线或待报价状态。
func (s *Server) mydayQuotes(ctx context.Context) []map[string]any {
	mine, _, _ := s.loadMine(ctx)
	prev := s.home.speeds
	s.home.speeds = make(map[quote.Key]speedSeries, len(mine))
	if len(mine) == 0 {
		return nil
	}
	secs := make([]store.Security, 0, len(mine))
	for _, m := range mine {
		secs = append(secs, store.Security{Kind: m.Kind, Code: m.Code})
	}
	quotes, _ := s.liveQuotesFor(ctx, secs)
	session := s.mydaySession(ctx, s.now(), s.home.market.Status().Snapshot)
	stamped := s.speedSamples(mine, session)
	s.home.myday.mu.Lock()
	base := s.home.myday.base
	s.home.myday.mu.Unlock()
	out := make([]map[string]any, 0, len(mine)) // 整批缺报也发空帧，撤掉上次涨速。
	today := session.now.In(ds.Shanghai).Format(time.DateOnly)
	for _, m := range mine {
		q, ok := quotes[m.Kind+":"+m.Code]
		key := quote.Key{Kind: m.Kind, Code: m.Code}
		points := prev[key]
		// 缺报时不推旧涨速，保留当日样本。恢复后由 change 分别判断两个参考点是否够新。
		if !ok && len(points) > 0 && points[0].at().Format(time.DateOnly) == today {
			s.home.speeds[key] = points
		}
		sample := q
		if !sample.ExchangeTime {
			sample = liveQuoteFromEngine(stamped[key])
		}
		item := map[string]any{"kind": m.Kind, "code": m.Code}
		noTrade := ok && noTradeQuote(q)
		if m.Group == mydayGroupHold {
			mark, reason, daily := s.holdingPrice(ctx, session, m, q, ok)
			item["quoteNote"] = holdingNotes[reason]
			item["daily"], item["waiting"] = daily, holdingWaiting(reason)
			q.Price, q.PreClose, q.Time = mark.Price, mark.PreClose, mark.Time
			if reason != "" {
				q.Price, q.PreClose = 0, 0
				item["close"] = m.Close
			}
			noTrade = noTrade && reason == "" && !daily
		} else if !ok || q.Price <= 0 || q.Halted {
			continue
		}
		if ok && !noTrade && !q.Suspect && !q.Halted && q.Price > 0 && session.day == today {
			ref := base[m.Code].ref(m.Code, session.now, session.cal)
			if m.Group == mydayGroupHold {
				ref = holdingRefFor(m.Kind, m.Code, m.Close, m.CloseDate, session.now, session.cal)
			}
			if !markHolding(sample, true, nil, m.Code, ref).Suspect {
				if speed := points.add(session.now, sample); speed != nil {
					item["speed"] = speed
				}
				s.home.speeds[key] = points
			}
		}
		item["price"], item["preClose"], item["time"] = q.Price, q.PreClose, q.Time
		if q.PreClose > 0 {
			item["pct"] = q.Price/q.PreClose - 1
		}
		if noTrade {
			item["noTrade"] = true
		}
		out = append(out, item)
	}
	return out
}

// mydaySignature 是“我的今天”原因来源的指纹（每只股票的异动条数和最近一条、最新相关资讯、最新告警、待处理提案），变化时通知前端重取。
func (s *Server) mydaySignature(ctx context.Context) string {
	mine, _, _ := s.loadMine(ctx)
	codes := make([]string, 0, len(mine))
	mineCodes := map[string]bool{}
	for _, m := range mine {
		codes = append(codes, m.Code)
		mineCodes[m.Code] = true
	}
	var b strings.Builder
	fmt.Fprintf(&b, "n%d", len(mine))
	if s.tdxMonitor != nil && len(mineCodes) > 0 {
		res, unusual := s.tdxMonitor.UnusualByCode(ctx, mineCodes)
		fmt.Fprintf(&b, "|u%s", res.Day)
		for _, code := range slices.Sorted(maps.Keys(unusual)) {
			c := unusual[code]
			fmt.Fprintf(&b, ";%s:%d:%s:%s", code, c.N, c.Latest.Time, c.Latest.Text)
		}
	}
	if len(codes) > 0 {
		if news, err := s.store.News(ctx, store.NewsQuery{Codes: codes, SinceTS: dayStartMS(s.now().In(ds.Shanghai)), Limit: 1}); err == nil && len(news) > 0 {
			fmt.Fprintf(&b, "|n%s", news[0].ID)
		}
	}
	if logs, err := s.store.PriceAlertLogs(ctx, 1); err == nil && len(logs) > 0 {
		fmt.Fprintf(&b, "|a%d", logs[0].ID)
	}
	if items, err := s.store.PendingSimProposals(ctx); err == nil {
		for _, p := range items {
			fmt.Fprintf(&b, "|p%d", p.ID)
		}
	}
	return b.String()
}

// mydayFlagged：严重度 ≥2，或有异动以外的原因（涨跌、资讯、告警、均线、放量、事件）。
func mydayFlagged(row mydayRow) bool {
	if row.Sev >= 2 {
		return true
	}
	for _, r := range row.Reasons {
		if r.Kind != "unusual" {
			return true
		}
	}
	return false
}
