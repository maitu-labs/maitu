package web

// v8-G2（方案 4.6）：美股与加密的“概况”。数字全在服务端算，两个市场共用 computeOverview：
//
//   - 近 5、20、60 根按根数：需要 N+1 根才算得出近 N 根的涨跌（美股页写“近 20 日”，加密页写“近 20 天”）；
//   - “近 1 年”和“52 周”按自然日往回数 365 天，不按根数（美股一年约 250 根，加密 365 根）：
//     从最后一根的日期往回 365 天得到分界日，基准是不晚于分界日的最后一根；本地最早一根晚于分界日时，
//     近 1 年涨跌、52 周高低与位置、最大回撤都不出，note 写“本地日线从 mm-dd 起，不足 1 年”；
//   - 52 周高低用最高价、最低价（缺高低价的那根用收盘价），窗口从基准那根到最后一根；最大回撤按收盘价算；
//   - 只算已定稿的日线：美股只取不晚于美东定稿日（17:00 之后）的，加密只取已收完的 UTC 日线。日期都是交易所口径
//     （美股美东日期、加密 UTC 日期），不换算成北京日期。

import (
	"context"
	"math"
	"net/http"
	"strings"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
)

// ovBar 是参与概况计算的一根日线（价格已按需复权）。High / Low 缺失时为 0。
type ovBar struct {
	Date             string
	High, Low, Close float64
}

// overviewView 是 GET …/overview 的返回。百分数与报价的 pct 同口径（3.2 表示 3.2%）；算不出的字段为 null。
type overviewView struct {
	Bars      int    `json:"bars"`      // 本地已定稿的日线根数
	FirstDate string `json:"firstDate"` // 本地最早一根的日期（交易所口径）
	AsOf      string `json:"asOf"`      // 最后一根已定稿日线的日期（交易所口径）

	Last  *float64 `json:"last"`
	Chg5  *float64 `json:"chg5"`
	Chg20 *float64 `json:"chg20"`
	Chg60 *float64 `json:"chg60"`

	YearFrom   string   `json:"yearFrom,omitempty"` // 近 1 年的基准那根的日期
	Chg1y      *float64 `json:"chg1y"`
	High52     *float64 `json:"high52"`
	High52Date string   `json:"high52Date,omitempty"`
	Low52      *float64 `json:"low52"`
	Low52Date  string   `json:"low52Date,omitempty"`
	RangePos   *float64 `json:"rangePos"` // 现价在 52 周区间里的位置，0–100
	FromHigh   *float64 `json:"fromHigh"` // 距 52 周高点（≤ 0）
	MaxDD      *float64 `json:"maxDrawdown"`
	MaxDDFrom  string   `json:"maxDrawdownFrom,omitempty"` // 回撤开始的高点日期
	MaxDDTo    string   `json:"maxDrawdownTo,omitempty"`   // 回撤到底的日期

	Note string `json:"note,omitempty"` // 不足 1 年等白话说明

	// 以下由各市场的接口填写
	Venue string `json:"venue,omitempty"` // 加密：实际读的是哪个交易所的日线
}

func ovPtr(v float64) *float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return nil
	}
	return &v
}

// ovChange 返回 a → b 的涨跌幅（%）；基准不是正数时算不出。
func ovChange(from, to float64) *float64 {
	if !(from > 0) || !(to > 0) {
		return nil
	}
	return ovPtr((to/from - 1) * 100)
}

// shortDate 把 YYYY-MM-DD 写成 mm-dd。
func shortDate(d string) string {
	if len(d) == len(time.DateOnly) {
		return d[5:]
	}
	return d
}

// computeOverview 由按日期升序、已定稿的日线算概况。不读时钟：近 1 年的分界日从最后一根的日期往回 365 天。
func computeOverview(bars []ovBar) overviewView {
	clean := make([]ovBar, 0, len(bars))
	for _, b := range bars {
		if _, err := time.Parse(time.DateOnly, b.Date); err != nil || !(b.Close > 0) || math.IsInf(b.Close, 0) {
			continue
		}
		if len(clean) > 0 && b.Date <= clean[len(clean)-1].Date {
			continue // 防御：日期必须严格递增
		}
		clean = append(clean, b)
	}
	out := overviewView{Bars: len(clean)}
	if len(clean) == 0 {
		return out
	}
	n := len(clean)
	last := clean[n-1]
	out.FirstDate, out.AsOf, out.Last = clean[0].Date, last.Date, ovPtr(last.Close)
	for _, p := range []struct {
		k   int
		dst **float64
	}{{5, &out.Chg5}, {20, &out.Chg20}, {60, &out.Chg60}} {
		if n > p.k {
			*p.dst = ovChange(clean[n-1-p.k].Close, last.Close)
		}
	}

	lastDay, _ := time.Parse(time.DateOnly, last.Date)
	cutoff := lastDay.AddDate(0, 0, -365).Format(time.DateOnly)
	if clean[0].Date > cutoff {
		out.Note = "本地日线从 " + shortDate(clean[0].Date) + " 起，不足 1 年"
		return out
	}
	base := 0
	for i, b := range clean {
		if b.Date > cutoff {
			break
		}
		base = i
	}
	out.YearFrom = clean[base].Date
	out.Chg1y = ovChange(clean[base].Close, last.Close)

	hi, lo := math.Inf(-1), math.Inf(1)
	var hiDate, loDate string
	peak, peakDate := 0.0, ""
	dd, ddFrom, ddTo := 0.0, "", ""
	for _, b := range clean[base:] {
		h, l := b.High, b.Low
		if !(h > 0) || math.IsInf(h, 0) {
			h = b.Close
		}
		if !(l > 0) || math.IsInf(l, 0) {
			l = b.Close
		}
		h, l = math.Max(h, b.Close), math.Min(l, b.Close)
		if h > hi {
			hi, hiDate = h, b.Date
		}
		if l < lo {
			lo, loDate = l, b.Date
		}
		if b.Close > peak {
			peak, peakDate = b.Close, b.Date
		}
		if d := (b.Close/peak - 1) * 100; d < dd {
			dd, ddFrom, ddTo = d, peakDate, b.Date
		}
	}
	out.High52, out.High52Date = ovPtr(hi), hiDate
	out.Low52, out.Low52Date = ovPtr(lo), loDate
	if hi > lo {
		pos := (last.Close - lo) / (hi - lo) * 100
		out.RangePos = ovPtr(math.Max(0, math.Min(100, pos)))
	}
	out.FromHigh = ovChange(hi, last.Close)
	if dd < 0 {
		out.MaxDD, out.MaxDDFrom, out.MaxDDTo = ovPtr(dd), ddFrom, ddTo
	}
	return out
}

// securityUSOverview：GET /api/securities/us/{code}/overview。日线与日 K 接口同一条路径：先按需补（同一只 10 分钟最多一次），
// 再按拆股前复权；只用不晚于美东定稿日的日线。没装插件且本地也没有日线时 bars=0（前端不出“概况”标签）。
func (s *Server) securityUSOverview(w http.ResponseWriter, r *http.Request) {
	code, ok := normalizeUSCode(r.PathValue("code"))
	if !ok {
		writeErr(w, http.StatusBadRequest, "美股代码应为字母，如 AAPL、BRK.B")
		return
	}
	ctx := r.Context()
	if s.usInstalled() {
		ectx, cancel := context.WithTimeout(ctx, 20*time.Second)
		_ = s.us.EnsureBars(ectx, code)
		cancel()
	}
	final := market.USMeta.LatestFinalDate(s.now())
	bars, err := s.store.IntlBars(ctx, job.USMarketID, code, "", final)
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	actions, _ := s.store.IntlActions(ctx, job.USMarketID, code)
	bars, _ = adjustSplits(bars, actions)
	in := make([]ovBar, 0, len(bars))
	for _, b := range bars {
		in = append(in, ovBar{Date: b.Date, High: b.High, Low: b.Low, Close: b.Close})
	}
	writeJSON(w, http.StatusOK, computeOverview(in))
}

// cryptoOverviewBars 是概况读的日线根数：覆盖 365 天加上余量。
const cryptoOverviewBars = 420

// cryptoOverview：GET /api/crypto/overview?symbol=&venue=&market=。读本地 1d K 线（venue 规则与 K 线接口一致：
// 选定交易所一根都没有时回退 auto），只算已收完的 UTC 日线。本地没有或最新一根已收完的日线落后时，
// 和 K 线接口同一把 singleflight 向交易所补（最多等首屏预算，超时先用本地已有的）。
func (s *Server) cryptoOverview(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	sym := q.Get("symbol")
	mkt := q.Get("market")
	if mkt == "" {
		mkt = "spot"
	}
	if mkt != "spot" && mkt != "perp" {
		writeErr(w, http.StatusBadRequest, "market 须为 spot 或 perp")
		return
	}
	venue := q.Get("venue")
	if venue == "" {
		venue = "auto"
	}
	if venue != "auto" && venue != "okx" && venue != "binance" {
		writeErr(w, http.StatusBadRequest, "venue 须为 auto、okx 或 binance")
		return
	}
	if mkt == "perp" {
		if !s.cryptoPerpSymbol(w, sym) {
			return
		}
	} else if !s.cryptoSymbol(w, sym) {
		return
	}
	ctx := r.Context()
	const iv = "1d"
	dayMs := (24 * time.Hour).Milliseconds()
	if venue != "auto" {
		if last, err := s.store.KlineLastForVenue(ctx, venue, mkt, sym, iv); err == nil && last == 0 {
			venue = "auto"
		}
	}
	read := func() ([]ds.Kline, string, error) {
		if venue != "auto" {
			ks, err := s.store.KlinesBeforeVenue(ctx, venue, mkt, sym, iv, 0, cryptoOverviewBars)
			return ks, venue, err
		}
		return s.store.KlinesBeforeMarketWithSource(ctx, mkt, sym, iv, 0, cryptoOverviewBars)
	}
	nowMs := s.now().UnixMilli()
	var last int64
	if venue != "auto" {
		last, _ = s.store.KlineLastForVenue(ctx, venue, mkt, sym, iv)
	} else {
		last, _ = s.store.KlineLastMarket(ctx, mkt, sym, iv)
	}
	// 最新一根已收完的日线是“今天 UTC 0 点 − 1 天”开盘的那根；本地比它旧就补
	wantLast := nowMs - nowMs%dayMs - dayMs
	if last < wantLast {
		fetchFrom := nowMs - cryptoOverviewBars*dayMs
		if last > 0 {
			fetchFrom = last - 2*dayMs
		}
		fetch := func(fctx context.Context) {
			switch {
			case venue != "auto" && mkt == "perp":
				_, _ = s.opt.Crypto.FetchPerpRangeVenue(fctx, venue, sym, iv, fetchFrom, nowMs)
			case venue != "auto":
				_, _ = s.opt.Crypto.FetchRangeVenue(fctx, venue, sym, iv, fetchFrom, nowMs)
			case mkt == "perp":
				_, _, _ = s.opt.Crypto.FetchPerpRange(fctx, sym, iv, fetchFrom, nowMs)
			default:
				_, _, _ = s.opt.Crypto.FetchRange(fctx, sym, iv, fetchFrom, nowMs)
			}
		}
		key := venue + ":" + mkt + ":" + sym + ":" + iv
		done := s.cryptoFetchGroup.DoChan(key, func() (any, error) {
			s.doBackground(func(life context.Context) {
				bctx, cancel := context.WithTimeout(life, 30*time.Second)
				defer cancel()
				fetch(bctx)
			})
			return nil, nil
		})
		select {
		case <-done:
		case <-time.After(cryptoFirstScreenBudget):
		case <-ctx.Done():
			return
		}
	}
	ks, source, err := read()
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	in := make([]ovBar, 0, len(ks))
	for _, k := range ks {
		if k.T+dayMs > nowMs {
			continue // 还没收完的当天那根不算
		}
		in = append(in, ovBar{Date: time.UnixMilli(k.T).UTC().Format(time.DateOnly), High: k.High, Low: k.Low, Close: k.Close})
	}
	out := computeOverview(in)
	out.Venue = strings.TrimSpace(source)
	writeJSON(w, http.StatusOK, out)
}
