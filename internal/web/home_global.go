package web

// v8-G6（方案 4.10）：GET /api/home/global，首页“我的”里“美股 · 加密”那一组——只列有情况的美股自选和加密关注。
//
//   - 与 A 股的“我的今天”（home_myday.go）完全分开：不进持仓市值、不进资讯匹配、不和人民币加总；/api/home/my-day 的输出不变。
//   - 进组条件（方案 C5，阈值是下面的常量）：
//     美股：7 天内有财报；上一个常规时段（盘中另看当天）涨跌超过 ±5%；24 小时内有告警触发。
//     加密：过热或冰点信号亮着；24 小时涨跌超过 ±8%；24 小时内有告警触发。
//   - 同一条里原因按“告警触发 > 财报临近 > 过热或冰点 > 大涨跌”排，行也按各自第一个原因排。
//   - 财报日和报价头、事件日历用同一份数据和同一个函数（us_earnings.go）；过热、冰点与告警引擎同一口径
//     （job.ComputePerpMetrics，资金费率、持仓量、基差过期时不算亮着）；加密价格读本地 1 小时线（ai_page_context.go）。
//   - 只有美股报价可能要问插件（宿主缓存 3 秒 / 60 秒），限时 homeGlobalQuoteTimeout，取不到就用本地日线；其余只读本地库。
//     没装美股插件、没配加密时直接返回空数组，不碰插件。
//   - 涨跌幅都是百分数（−6.2 表示 −6.2%）；拿不到的价格不给字段，前端那一格就不出现。

import (
	"cmp"
	"context"
	"fmt"
	"log"
	"math"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
)

const (
	homeGlobalEarningsDays  = 7              // 美股：几天以内的财报算有情况（美东日历日）
	homeGlobalUSMovePct     = 5.0            // 美股：一个常规时段涨跌超过 ±5%
	homeGlobalCryptoMovePct = 8.0            // 加密：24 小时涨跌超过 ±8%
	homeGlobalAlertWindow   = 24 * time.Hour // 告警触发后算多久的“有情况”

	homeGlobalQuoteTimeout = 3 * time.Second // 美股报价最多等这么久，超时用本地日线
	homeGlobalSpotMaxAge   = 3 * time.Hour   // 加密本地 1 小时线晚于这么久就不给价格和涨跌（同步停了，24 小时涨跌已经不是现在的）
	homeGlobalAlertLogs    = 500             // 从最近多少条告警记录里找
)

// 原因的先后（方案 4.10）。
var homeGlobalRank = map[string]int{"alert": 0, "earnings": 1, "signal": 2, "move": 3}

type homeGlobalReason struct {
	Kind   string `json:"kind"` // alert | earnings | signal | move
	Tone   string `json:"tone"` // up | down | warn | bad | info
	Text   string `json:"text"`
	Detail string `json:"detail,omitempty"` // 悬停里的依据：北京时间、来源、取数时间
	Sev    int    `json:"sev"`              // 与 A 股同一档：2 需要看、3 马上看

	days int // 财报：还有几天，排序用
}

type homeGlobalRow struct {
	Kind string `json:"kind"` // us | crypto
	Code string `json:"code"`
	Name string `json:"name,omitempty"`
	Type string `json:"type,omitempty"` // 美股证券类型：index 的点数前不写 $
	// Price、Pct 拿不到时不给；Pct 是百分数。
	Price *float64 `json:"price,omitempty"`
	Pct   *float64 `json:"pct,omitempty"`
	// PriceLabel：美股“盘中”或“美东 12-21 收盘”，加密“24 小时”；PriceTip 是悬停里的数据时间。
	PriceLabel string `json:"priceLabel,omitempty"`
	PriceTip   string `json:"priceTip,omitempty"`
	// Venue：加密信号来自哪个交易所，点开加密页时直接选中它的永续。
	Venue   string             `json:"venue,omitempty"`
	Reasons []homeGlobalReason `json:"reasons"`
}

type homeGlobalResponse struct {
	AsOf   string          `json:"asOf"`
	US     []homeGlobalRow `json:"us"`
	Crypto []homeGlobalRow `json:"crypto"`
	// USNote：有自选美股的财报日取不到、也没有上次取到的日期时写一行（安全类信息，方案 0.4 节：不能和“近期没有财报”长得一样）。
	USNote    string `json:"usNote,omitempty"`
	USNoteTip string `json:"usNoteTip,omitempty"`
}

// homeGlobal 是 GET /api/home/global。
func (s *Server) homeGlobal(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	now := s.now()
	resp := homeGlobalResponse{AsOf: now.In(ds.Shanghai).Format(time.RFC3339), US: []homeGlobalRow{}, Crypto: []homeGlobalRow{}}
	us, crypto := s.usInstalled(), s.opt.Crypto.Configured()
	if us || crypto {
		alerts := s.homeGlobalAlerts(ctx, now)
		var wg sync.WaitGroup
		if us {
			wg.Go(func() { resp.US, resp.USNote, resp.USNoteTip = s.homeGlobalUS(ctx, now, alerts[store.SecUS]) })
		}
		if crypto {
			wg.Go(func() { resp.Crypto = s.homeGlobalCrypto(ctx, now, alerts["crypto"]) })
		}
		wg.Wait()
	}
	writeJSON(w, http.StatusOK, resp)
}

// ---- 告警 ----

// homeGlobalAlerts 返回 24 小时内触发过的美股、加密告警：类别 → 代码 → 最近一次的原因。复合告警算到它条件里的每个美股、加密代码上。
func (s *Server) homeGlobalAlerts(ctx context.Context, now time.Time) map[string]map[string]homeGlobalReason {
	out := map[string]map[string]homeGlobalReason{store.SecUS: {}, "crypto": {}}
	logs, err := s.store.PriceAlertLogs(ctx, homeGlobalAlertLogs) // 新的在前
	if err != nil {
		log.Printf("web: home global alerts: %v", err)
		return out
	}
	since := now.Add(-homeGlobalAlertWindow).UnixMilli()
	var composites map[int64]store.CompositeAlert
	for _, l := range logs {
		if l.TriggeredAt < since {
			continue
		}
		add := func(kind, code string) {
			if byCode := out[kind]; byCode != nil && code != "" {
				if _, seen := byCode[code]; !seen {
					byCode[code] = homeGlobalAlertReason(l, now, kind == store.SecUS)
				}
			}
		}
		if l.Kind != "composite" {
			add(l.Kind, l.Code)
			continue
		}
		if composites == nil {
			composites = map[int64]store.CompositeAlert{}
			rules, err := s.store.CompositeAlerts(ctx)
			if err != nil {
				log.Printf("web: home global composite alerts: %v", err)
			}
			for _, a := range rules {
				composites[a.ID] = a
			}
		}
		for _, c := range composites[-l.AlertID].Conditions { // 复合告警的记录里 alert_id 是规则编号的相反数
			add(c.Kind, c.Code)
		}
	}
	return out
}

// homeGlobalAlertReason：“告警 北京 12-21 23:31 · 价格 $131.20（阈值 $130）”；不是今天（北京）触发的带日期。整句原文放悬停。
// 美股行旁边写着“美东 12-21 收盘”，告警时间要标“北京”；加密行没有别的时区，不标。
func homeGlobalAlertReason(l store.PriceAlertLog, now time.Time, zoned bool) homeGlobalReason {
	at := time.UnixMilli(l.TriggeredAt).In(ds.Shanghai)
	layout := "15:04"
	if at.Format(time.DateOnly) != now.In(ds.Shanghai).Format(time.DateOnly) {
		layout = "01-02 15:04"
	}
	msg := strings.TrimSpace(l.Message)
	// 这一行已经有名称和代码，时间也写在前面：正文只留“价格 …（阈值 …）”。
	body := strings.TrimPrefix(msg, l.Code+" "+l.Name+"，")
	body = strings.TrimPrefix(body, "复合告警：")
	body, _, _ = strings.Cut(body, " · ")
	text := "告警 "
	if zoned {
		text += "北京 "
	}
	text += at.Format(layout)
	if body = strings.TrimSpace(body); body != "" {
		text += " · " + clipRunes(body, 30)
	}
	return homeGlobalReason{Kind: "alert", Tone: "bad", Text: text, Detail: msg, Sev: 3}
}

// ---- 美股 ----

func (s *Server) homeGlobalUS(ctx context.Context, now time.Time, alerts map[string]homeGlobalReason) (rows []homeGlobalRow, note, noteTip string) {
	rows = []homeGlobalRow{}
	watched, err := s.store.IntlWatched(ctx, store.SecUS)
	if err != nil {
		log.Printf("web: home global us watch: %v", err)
	}
	var codes []string
	for _, w := range watched {
		codes = append(codes, w.Code)
	}
	for code := range alerts { // 设了告警但没加自选的：告警触发了也要让人看到
		if _, ok := normalizeUSCode(code); ok && !slices.Contains(codes, code) {
			codes = append(codes, code)
		}
	}
	if len(codes) == 0 {
		return rows, "", ""
	}
	infos := s.usInfos(ctx, codes)
	earnings, failed := s.homeGlobalEarnings(ctx, now, codes)

	qctx, cancel := context.WithTimeout(ctx, homeGlobalQuoteTimeout)
	quotes, _, _ := s.us.Quotes(qctx, codes) // 取不到时用本地日线
	cancel()
	today := market.USMeta.LocalDate(now)
	inSession := s.us.InRegularSession(ctx, now)
	lastDate, lastClose, _ := s.us.LastSession(ctx, now)

	for _, code := range codes {
		row := homeGlobalRow{Kind: store.SecUS, Code: code, Name: infos[code].Name, Type: infos[code].Type, Reasons: []homeGlobalReason{}}
		if r, ok := alerts[code]; ok {
			row.Reasons = append(row.Reasons, r)
		}
		if r, ok := earnings[code]; ok {
			row.Reasons = append(row.Reasons, r)
		}
		q, quoted := quotes[code]
		live := quoted && inSession && q.Session == "regular" && q.Date == today && q.Price > 0
		// 最近一次收盘的涨跌：报价就是那一场时用报价，否则用本地日线（盘中报价已经是今天的）
		last, hasLast := s.usOvernightItem(ctx, code, lastDate, quotes)
		var move *homeGlobalReason
		switch {
		case live:
			row.Price, row.PriceLabel, row.PriceTip = floatPtr(q.Price), "盘中", homeGlobalQuoteTip(q)
			if q.PrevClose > 0 {
				row.Pct = floatPtr(q.Pct)
				move = homeGlobalMove("盘中", q.Pct, homeGlobalUSMovePct, "（美东 "+shortDate(q.Date)+"）")
			}
		case hasLast:
			row.Price, row.Pct = floatPtr(last.Close), floatPtr(last.Pct)
			row.PriceLabel = "美东 " + shortDate(last.Date) + " 收盘"
		case quoted && q.Price > 0 && q.Date != "": // 停牌等：报价停在更早的一天，照实写那天
			row.Price, row.PriceLabel = floatPtr(q.Price), "美东 "+shortDate(q.Date)+" 收盘"
			if q.PrevClose > 0 {
				row.Pct = floatPtr(q.Pct)
			}
		}
		if move == nil && hasLast {
			when := "隔夜"
			if inSession || now.Sub(lastClose) > 24*time.Hour { // 盘中，或周末、假日：说“隔夜”会误以为是昨晚
				when = "上个交易日"
			}
			move = homeGlobalMove(when, last.Pct, homeGlobalUSMovePct, "（美东 "+shortDate(last.Date)+"）")
		}
		if move != nil {
			row.Reasons = append(row.Reasons, *move)
		}
		if len(row.Reasons) > 0 {
			rows = append(rows, row)
		}
	}
	sortHomeGlobal(rows)
	if len(failed) > 0 {
		names := make([]string, 0, len(failed))
		for _, code := range failed {
			names = append(names, cmp.Or(infos[code].Name, code))
		}
		shown := strings.Join(names[:min(2, len(names))], "、")
		if len(names) > 2 {
			shown += fmt.Sprintf(" 等 %d 只", len(names))
		}
		note = "财报日暂时取不到：" + shown
		noteTip = strings.Join(names, "、") + "：财报日取不到，也没有上次取到的日期，不代表近期没有财报。点开个股看原因"
	}
	return rows, note, noteTip
}

// homeGlobalEarnings 批量读财报日：7 天内的写成原因；取不到、又没有上次取到的日期的单独返回。不触发补取（每日任务管自选）。
func (s *Server) homeGlobalEarnings(ctx context.Context, now time.Time, codes []string) (map[string]homeGlobalReason, []string) {
	out := map[string]homeGlobalReason{}
	states, err := s.store.IntlFetchStates(ctx, job.USMarketID, store.IntlDatasetEvents)
	if err != nil {
		log.Printf("web: home global earnings: %v", err)
		return out, nil
	}
	today := market.USMeta.LocalDate(now)
	until := now.AddDate(2, 0, 0).Format(time.DateOnly) // 看得到更远的下一次：有日期就不算“取不到”
	events, err := s.store.IntlEarningsBetween(ctx, job.USMarketID, codes, today, until)
	if err != nil {
		log.Printf("web: home global earnings: %v", err)
		return out, nil
	}
	byCode := map[string][]store.IntlEvent{}
	for _, e := range events {
		byCode[e.Symbol] = append(byCode[e.Symbol], e)
	}
	var failed []string
	for _, code := range codes {
		v := buildUSEarningsView(usEarningsView{Code: code}, states[code], byCode[code], now)
		switch {
		case v.Next == nil && v.Failed:
			failed = append(failed, code)
		case v.Next != nil && v.Next.DaysUntil <= homeGlobalEarningsDays:
			out[code] = homeGlobalEarningsReason(v)
		}
	}
	return out, failed
}

// homeGlobalEarningsReason：“美东 12-24 盘后财报 · 预估”。日期是美东日期；盘前还是盘后不知道时写“时点未定”。
func homeGlobalEarningsReason(v usEarningsView) homeGlobalReason {
	n := v.Next
	r := homeGlobalReason{Kind: "earnings", Tone: "warn", Sev: 2, days: n.DaysUntil}
	r.Text = n.ETLabel + "财报"
	if n.InWindow {
		r.Text = n.ETLabel + " 财报 · 预估"
	} else {
		if n.Timing != ds.EarningsBeforeOpen && n.Timing != ds.EarningsAfterClose {
			r.Text = n.ETLabel + " 财报（时点未定）"
		}
		if w := usEstimatedWord(n.Estimated); w != "" {
			r.Text += " · " + w
		}
	}
	if v.Failed {
		r.Text += "（上次取到）"
	}
	if !n.InWindow && n.DaysUntil <= 1 {
		r.Sev = 3
	}
	when := "今天"
	switch {
	case n.InWindow:
		when = "已在预估区间内，随时可能公布"
	case n.DaysUntil == 1:
		when = "明天"
	case n.DaysUntil > 1:
		when = fmt.Sprintf("%d 天后", n.DaysUntil)
	}
	if v.Failed {
		r.Detail = when + "。" + v.Tip // 几点起失败、上次取到的日期、原因
		return r
	}
	parts := []string{when}
	if n.BJLabel != "" {
		parts = append(parts, n.BJLabel)
	}
	if n.DateEnd != "" && !n.InWindow {
		parts = append(parts, "预估区间 "+shortDate(n.Date)+" 至 "+shortDate(n.DateEnd))
	}
	if n.Source != "" {
		parts = append(parts, usSourceName(n.Source)+" "+bjDay(n.FetchedAt)+" 取")
	}
	r.Detail = strings.Join(parts, " · ")
	return r
}

// homeGlobalQuoteTip：“美东 12-22 10:31 · 北京 23:31，延迟约 15 分钟”。
func homeGlobalQuoteTip(q job.USQuote) string {
	if q.TS <= 0 {
		return ""
	}
	at := time.UnixMilli(q.TS)
	tip := "美东 " + at.In(market.USMeta.Location()).Format("01-02 15:04") + " · 北京 " + at.In(ds.Shanghai).Format("15:04")
	switch {
	case q.Delayed && q.DelaySec >= 60:
		tip += fmt.Sprintf("，行情延迟约 %d 分钟", q.DelaySec/60)
	case q.Delayed:
		tip += "，行情有延迟"
	}
	return tip
}

// ---- 加密 ----

func (s *Server) homeGlobalCrypto(ctx context.Context, now time.Time, alerts map[string]homeGlobalReason) []homeGlobalRow {
	rows := []homeGlobalRow{}
	perp := s.opt.Crypto.PerpConfig()
	for _, sym := range s.opt.Crypto.Symbols() {
		row := homeGlobalRow{Kind: "crypto", Code: sym, Reasons: []homeGlobalReason{}}
		if r, ok := alerts[sym]; ok {
			row.Reasons = append(row.Reasons, r)
		}
		if perp.Enabled && slices.Contains(perp.Symbols, sym) {
			var signals []homeGlobalReason
			signals, row.Venue = s.homeGlobalSignals(ctx, now, sym, perp.Venues, perp.OIPeriod)
			row.Reasons = append(row.Reasons, signals...)
		}
		if spot, ok := s.cryptoLocalSpot(ctx, sym); ok && now.Sub(spot.at) <= homeGlobalSpotMaxAge {
			row.Price, row.Pct = floatPtr(spot.price), spot.change24h
			row.PriceTip = "北京 " + spot.at.In(ds.Shanghai).Format("01-02 15:04") + " 的 1 小时线收盘价"
			if spot.change24h != nil {
				row.PriceLabel = "24 小时"
				if move := homeGlobalMove("24 小时", *spot.change24h, homeGlobalCryptoMovePct, ""); move != nil {
					row.Reasons = append(row.Reasons, *move)
				}
			}
		}
		if len(row.Reasons) > 0 {
			rows = append(rows, row)
		}
	}
	sortHomeGlobal(rows)
	return rows
}

// homeGlobalSignals 返回亮着的过热、冰点（同一种信号多个交易所都亮时合成一条），venue 是第一个亮着的交易所。
// 亮不亮以告警引擎的口径为准（数据过期不算）；理由文字取合约指标面板的同一份。
func (s *Server) homeGlobalSignals(ctx context.Context, now time.Time, sym string, venues []string, oiPeriod string) (out []homeGlobalReason, venue string) {
	at := map[string]int{} // 信号种类 → out 里的下标
	for _, v := range venues {
		m, err := job.ComputePerpMetrics(ctx, s.store, v, sym, oiPeriod, now)
		if err != nil {
			log.Printf("web: home global perp %s %s: %v", v, sym, err)
			continue
		}
		if m.Signal == nil || *m.Signal == 0 {
			continue
		}
		kind, label, tone := "overheat", "杠杆过热", "bad"
		if *m.Signal < 0 {
			kind, label, tone = "freeze", "冰点", "info"
		}
		signals, err := job.LoadCryptoDerivativesSignals(ctx, s.store, []string{v}, sym, oiPeriod, cryptoDerivDays, now)
		if err != nil {
			log.Printf("web: home global perp %s %s: %v", v, sym, err)
			continue
		}
		for _, sig := range signals {
			if sig.Kind != kind || sig.Status != "triggered" || len(sig.Reasons) == 0 {
				continue
			}
			detail := homeGlobalVenueName(v) + "：" + strings.Join(sig.Reasons, "；") + "。数据到北京 " + time.UnixMilli(sig.AsOf).In(ds.Shanghai).Format("01-02 15:04")
			if venue == "" {
				venue = v
			}
			if i, seen := at[kind]; seen {
				out[i].Detail += "\n" + detail
				continue
			}
			at[kind] = len(out)
			out = append(out, homeGlobalReason{Kind: "signal", Tone: tone, Text: label + " · " + sig.Reasons[0], Detail: detail, Sev: 2})
		}
	}
	return out, venue
}

func homeGlobalVenueName(v string) string {
	switch v {
	case "okx":
		return "OKX"
	case "binance":
		return "币安"
	}
	return v
}

// ---- 共用 ----

// homeGlobalMove：涨跌超过 ±limit%（正好等于不算）时写成原因：“隔夜 −6.2%（美东 12-21）”。
func homeGlobalMove(when string, pct, limit float64, suffix string) *homeGlobalReason {
	if math.IsNaN(pct) || math.IsInf(pct, 0) {
		return nil
	}
	if pct = round2(pct); math.Abs(pct) <= limit { // 按页面上看到的两位小数比，浮点误差不会让 8.00% 算成超过
		return nil
	}
	sign, tone := "+", "up"
	if pct < 0 {
		sign, tone = "−", "down"
	}
	return &homeGlobalReason{Kind: "move", Tone: tone, Text: fmt.Sprintf("%s %s%.1f%%%s", when, sign, math.Abs(pct), suffix), Sev: 2}
}

// sortHomeGlobal：每行的原因按 homeGlobalRank 排；行按第一个原因排，同一种里财报近的在前、其余涨跌大的在前。
func sortHomeGlobal(rows []homeGlobalRow) {
	for i := range rows {
		slices.SortStableFunc(rows[i].Reasons, func(a, b homeGlobalReason) int { return cmp.Compare(homeGlobalRank[a.Kind], homeGlobalRank[b.Kind]) })
	}
	abs := func(p *float64) float64 {
		if p == nil {
			return 0
		}
		return math.Abs(*p)
	}
	slices.SortStableFunc(rows, func(a, b homeGlobalRow) int {
		x, y := a.Reasons[0], b.Reasons[0]
		return cmp.Or(cmp.Compare(homeGlobalRank[x.Kind], homeGlobalRank[y.Kind]), cmp.Compare(x.days, y.days),
			cmp.Compare(abs(b.Pct), abs(a.Pct)), strings.Compare(a.Code, b.Code))
	})
}
