package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/plugin/ext"
	"market-thermometer/internal/store"
)

// 美股看盘、自选、搜索与首页“隔夜美股”小卡的接口（方案 U2）。数据都来自 job.USMarket（插件 + intl_* 表）。

// ---- 日线 ----

// usDailyView 是看盘页日 K：日期为美东当地日期；价格按拆股做了前复权（分红不调整），成交量同比例换算。
type usDailyView struct {
	Code     string    `json:"code"`
	Dates    []string  `json:"dates"`
	Open     []float64 `json:"open"`
	High     []float64 `json:"high"`
	Low      []float64 `json:"low"`
	Close    []float64 `json:"close"`
	Volume   []float64 `json:"volume"`
	Adjusted string    `json:"adjusted"` // split：按拆股前复权
	Splits   []usSplit `json:"splits,omitempty"`
	Note     string    `json:"note,omitempty"` // 补数失败等白话说明
}

type usSplit struct {
	Date      string  `json:"date"`
	Ratio     float64 `json:"ratio"`               // 新股数 / 旧股数
	Estimated bool    `json:"estimated,omitempty"` // 当天的拆股插件还没给出，比例按行情源的昨收推算
}

// adjustSplits 按拆股做前复权：除权日之前的价格除以比例、成交量乘以比例（最新价格不变）。缺失的开高低（0）保持 0。
func adjustSplits(bars []store.IntlBar, actions []store.IntlAction) ([]store.IntlBar, []usSplit) {
	var splits []usSplit
	for _, a := range actions {
		if a.SplitRatio > 0 && a.SplitRatio != 1 {
			splits = append(splits, usSplit{Date: a.ExDate, Ratio: a.SplitRatio})
		}
	}
	if len(splits) == 0 {
		return bars, nil
	}
	out := slices.Clone(bars)
	for i := range out {
		f := 1.0
		for _, sp := range splits {
			if out[i].Date < sp.Date {
				f *= sp.Ratio
			}
		}
		if f == 1 {
			continue
		}
		b := &out[i]
		b.Open, b.High, b.Low, b.Close = b.Open/f, b.High/f, b.Low/f, b.Close/f
		b.Volume *= f
	}
	return out, splits
}

// securityUSDaily：GET /api/securities/us/{code}/daily。本地日线落后于美东定稿日时先向插件补（同一只 10 分钟最多一次）。
func (s *Server) securityUSDaily(w http.ResponseWriter, r *http.Request) {
	code, ok := normalizeUSCode(r.PathValue("code"))
	if !ok {
		writeErr(w, http.StatusBadRequest, "美股代码应为字母，如 AAPL、BRK.B")
		return
	}
	ctx := r.Context()
	view := usDailyView{Code: code, Adjusted: "split", Dates: []string{}, Open: []float64{}, High: []float64{}, Low: []float64{}, Close: []float64{}, Volume: []float64{}}
	ectx, cancel := context.WithTimeout(ctx, 40*time.Second)
	ensureErr := s.us.EnsureBars(ectx, code)
	cancel()
	bars, err := s.store.IntlBars(ctx, job.USMarketID, code, "", "")
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	if len(bars) == 0 && ensureErr != nil {
		writeErr(w, http.StatusBadGateway, usErrText(ensureErr, ""))
		return
	}
	if ensureErr != nil {
		view.Note = "最近的日线没补上：" + usErrText(ensureErr, "")
	}
	actions, _ := s.store.IntlActions(ctx, job.USMarketID, code)
	bars, view.Splits = adjustSplits(bars, actions)
	// 除权当天：本地日线只到前一天，拆股记录要等收盘后同步才有。盘中的实时价已经是拆股后的价格，
	// 这里把历史前复权的基准对齐到当天（与之后同步回来的口径相同），收盘前后都不出现假跳空。
	if sp, ok := s.usPendingSplit(ctx, code, bars); ok {
		bars, _ = adjustSplits(bars, []store.IntlAction{{ExDate: sp.Date, SplitRatio: sp.Ratio}})
		view.Splits = append(view.Splits, sp)
		note := fmt.Sprintf("美东 %s 拆股（%s），历史已按它前复权，与盘中价对齐", sp.Date, splitText(sp.Ratio))
		if sp.Estimated {
			note += "；插件还没给出这次拆股，比例按行情源的昨收推算，收盘同步后以插件为准"
		}
		view.Note = strings.TrimPrefix(view.Note+"；"+note, "；")
	}
	for _, b := range bars {
		view.Dates = append(view.Dates, b.Date)
		view.Open = append(view.Open, b.Open)
		view.High = append(view.High, b.High)
		view.Low = append(view.Low, b.Low)
		view.Close = append(view.Close, b.Close)
		view.Volume = append(view.Volume, b.Volume)
	}
	writeJSON(w, http.StatusOK, view)
}

// splitText 把拆股比例写成白话：1 拆 4、10 合 1（比例取两位小数）。
func splitText(r float64) string {
	f := func(x float64) string { return strconv.FormatFloat(math.Round(x*100)/100, 'f', -1, 64) }
	if r >= 1 {
		return "1 拆 " + f(r)
	}
	return f(1/r) + " 合 1"
}

// pendingSplitRatio 判断本地还不知道的当天拆股：本地日线最后一根（已按已知拆股前复权）在 lastDate、收 lastClose，
// 报价是其后的交易日 q.Date、昨收 q.PrevClose（行情源已按拆股调整）。只有 lastDate 正好是 q.Date 的上一个开市日时才比较
// （隔了几天的话，昨收与本地收盘本来就不同）；两者相差超过 10% 视为拆股（常见最小的 5 拆 4 也有 25%），返回 lastClose / prevClose。
func pendingSplitRatio(lastDate string, lastClose float64, q job.USQuote, prevOpen func() string) (float64, bool) {
	if q.Date <= lastDate || !(q.PrevClose > 0) || !(lastClose > 0) {
		return 0, false
	}
	r := lastClose / q.PrevClose
	if (r > 1.1 || r < 0.9) && lastDate == prevOpen() {
		return r, true
	}
	return 0, false
}

// usPrevOpenDay 返回美东日期 date 之前最近的开市日（最多回看 10 天）。
func (s *Server) usPrevOpenDay(ctx context.Context, date string) string {
	d, err := time.Parse(time.DateOnly, date)
	if err != nil {
		return ""
	}
	for range 10 {
		d = d.AddDate(0, 0, -1)
		if key := d.Format(time.DateOnly); s.us.Day(ctx, key).Open {
			return key
		}
	}
	return ""
}

// usPendingSplit 找当天本地还没有的拆股：先用报价的昨收与本地最后一根比（不额外请求插件）；对不上时再问一次插件的
// corporate.actions（同一只同一天 10 分钟最多一次），插件给了就用插件的比例并落库，没给就用推算的比例（只用于这次显示）。
func (s *Server) usPendingSplit(ctx context.Context, code string, bars []store.IntlBar) (usSplit, bool) {
	if len(bars) == 0 {
		return usSplit{}, false
	}
	last := bars[len(bars)-1]
	qctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	quotes, _, _ := s.us.Quotes(qctx, []string{code})
	cancel()
	q, ok := quotes[code]
	if !ok {
		return usSplit{}, false
	}
	ratio, ok := pendingSplitRatio(last.Date, last.Close, q, func() string { return s.usPrevOpenDay(ctx, q.Date) })
	if !ok {
		return usSplit{}, false
	}
	out := usSplit{Date: q.Date, Ratio: ratio, Estimated: true}
	key := code + "|" + q.Date
	s.usSearchMu.Lock()
	if s.usSplitChecked == nil {
		s.usSplitChecked = map[string]time.Time{}
	}
	at, checked := s.usSplitChecked[key]
	recent := checked && s.now().Sub(at) < 10*time.Minute
	if !recent {
		s.usSplitChecked[key] = s.now()
	}
	s.usSearchMu.Unlock()
	src, name, installed := s.us.Source()
	if recent || !installed {
		return out, true
	}
	actx, cancel := context.WithTimeout(ctx, 10*time.Second)
	actions, err := src.Actions(actx, job.USMarketID, code, last.Date)
	cancel()
	if err != nil {
		return out, true
	}
	for _, a := range actions {
		if a.Split > 0 && a.ExDate > last.Date && a.ExDate <= q.Date {
			_, _ = s.store.UpsertIntlActions(ctx, job.USMarketID, code, "plugin:"+name, []store.IntlAction{{ExDate: a.ExDate, SplitRatio: a.Split}})
			return usSplit{Date: a.ExDate, Ratio: a.Split}, true
		}
	}
	return out, true
}

// ---- 分钟 K ----

type usIntradayCache struct {
	mu    sync.Mutex
	items map[string]usIntradayEntry
}

type usIntradayEntry struct {
	at    time.Time
	close time.Time // 最后一个时段的收盘时刻
	body  map[string]any
}

// usIntradaySettle：收盘后上游要过几分钟才补齐最后一分钟和官方收盘价，这段时间里取到的分钟 K 可能还差一截。
const usIntradaySettle = 15 * time.Minute

// ttl 返回这份缓存能用多久：盘中 10 秒；收盘前和收盘后 15 分钟内取的 30 秒（可能缺最后一分钟）；其余 10 分钟。
func (e usIntradayEntry) ttl(trading bool) time.Duration {
	switch {
	case trading:
		return 10 * time.Second
	case e.at.Before(e.close.Add(usIntradaySettle)):
		return 30 * time.Second
	}
	return 10 * time.Minute
}

// usSessionDays 返回不晚于 now 的最近 n 个已开盘的常规时段（按时间升序；当天还没开盘的不算）。
func (s *Server) usSessionDays(ctx context.Context, now time.Time, n int) []market.Interval {
	m := &market.USMeta
	d := now.In(m.Location())
	var out []market.Interval
	for range n*3 + 10 {
		if len(out) >= n {
			break
		}
		ivs := m.SessionsOn(s.us.Day(ctx, d.Format(time.DateOnly)))
		if len(ivs) > 0 && !ivs[0].Open.After(now) {
			out = append(out, market.Interval{Open: ivs[0].Open, Close: ivs[len(ivs)-1].Close})
		}
		d = d.AddDate(0, 0, -1)
	}
	slices.Reverse(out)
	return out
}

func usIntradayRetry(err error) int {
	if seconds := ext.LocalRetrySeconds(err); seconds > 0 {
		return seconds
	}
	if code, coded := ext.ErrorCode(err); coded && code != ext.CodeServerError {
		return 0
	}
	if !errors.Is(err, ext.ErrRateLimited) && strings.Contains(err.Error(), "正在等 Yahoo 的额度") {
		return 3
	}
	return 0
}

// securityUSIntraday：GET /api/securities/us/{code}/intraday?period=1m|5m。
// 1 分钟：当前（或最近一个）常规时段；5 分钟：最近 5 个交易日。t 为 Unix 毫秒，前端按北京时间显示、悬停附美东时间。
func (s *Server) securityUSIntraday(w http.ResponseWriter, r *http.Request) {
	code, ok := normalizeUSCode(r.PathValue("code"))
	if !ok {
		writeErr(w, http.StatusBadRequest, "美股代码应为字母，如 AAPL、BRK.B")
		return
	}
	period := r.URL.Query().Get("period")
	if period == "" {
		period = "1m"
	}
	days := map[string]int{"1m": 1, "5m": 5, "15m": 10, "30m": 20, "60m": 40}[period]
	if days == 0 {
		writeErr(w, http.StatusBadRequest, "分钟 K 周期应为 1m、5m、15m、30m、60m")
		return
	}
	ctx := r.Context()
	src, _, installed := s.us.Source()
	if !installed {
		writeErr(w, http.StatusConflict, "还没有安装美股插件")
		return
	}
	now := s.now()
	trading := s.us.InRegularSession(ctx, now)
	key := code + "|" + period
	s.usIntraday.mu.Lock()
	if e, hit := s.usIntraday.items[key]; hit && now.Sub(e.at) < e.ttl(trading) && now.Sub(e.at) >= 0 {
		s.usIntraday.mu.Unlock()
		writeJSON(w, http.StatusOK, e.body)
		return
	}
	s.usIntraday.mu.Unlock()
	sessions := s.usSessionDays(ctx, now, days)
	if len(sessions) == 0 {
		writeErr(w, http.StatusNotFound, "最近没有美股交易时段")
		return
	}
	last := sessions[len(sessions)-1]
	toMs := min(last.Close.UnixMilli(), now.UnixMilli())
	// 插件单次预算 5 秒，给进程通信留半秒，避免旧插件或协议退避拖住分时。
	cctx, cancel := context.WithTimeout(ctx, 5500*time.Millisecond)
	bars, err := src.IntradayBars(cctx, job.USMarketID, code, period, sessions[0].Open.UnixMilli(), toMs)
	cancel()
	if err != nil {
		// 仅本地令牌排队。旧版插件只有说明；真正的上游 429 仍遵守插件冷却。
		if after := usIntradayRetry(err); after > 0 {
			w.Header().Set("Retry-After", strconv.Itoa(after))
			writeJSON(w, http.StatusAccepted, map[string]any{
				"code": code, "period": period, "date": market.USMeta.LocalDate(last.Open), "trading": trading,
				"bars": []ds.IntradayBar{}, "sessions": []any{}, "retryAfterSec": after,
				"settling": !trading && now.Before(last.Close.Add(usIntradaySettle)),
			})
			return
		}
		writeErr(w, http.StatusBadGateway, usErrText(err, ""))
		return
	}
	if bars == nil {
		bars = []ds.IntradayBar{}
	}
	sess := make([]map[string]int64, 0, len(sessions))
	for _, iv := range sessions {
		sess = append(sess, map[string]int64{"open": iv.Open.UnixMilli(), "close": iv.Close.UnixMilli()})
	}
	body := map[string]any{"code": code, "period": period, "bars": bars, "sessions": sess, "trading": trading,
		"settling": !trading && now.Before(last.Close.Add(usIntradaySettle)), // 刚收盘，最后一分钟可能还没补齐：前端接着轮询
		"date":     market.USMeta.LocalDate(last.Open)}
	s.usIntraday.mu.Lock()
	if len(s.usIntraday.items) > 200 {
		clear(s.usIntraday.items)
	}
	s.usIntraday.items[key] = usIntradayEntry{at: now, close: last.Close, body: body}
	s.usIntraday.mu.Unlock()
	writeJSON(w, http.StatusOK, body)
}

// ---- 搜索 ----

type usHit struct {
	Kind string `json:"kind"` // 固定 us
	usSecurityInfo
}

// usSearch：GET /api/us/search?q=。先查本地清单（intl_security），命中少于 8 条再问插件（中文名模糊搜索），结果补进清单。
func (s *Server) usSearch(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" || len([]rune(q)) > 50 {
		writeJSON(w, http.StatusOK, map[string]any{"items": []usHit{}})
		return
	}
	src, _, installed := s.us.Source()
	if !installed {
		writeJSON(w, http.StatusOK, map[string]any{"items": []usHit{}, "installed": false})
		return
	}
	ctx := r.Context()
	local, err := s.store.SearchIntlSecurities(ctx, job.USMarketID, q, 12)
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	items := make([]usHit, 0, 12)
	seen := map[string]bool{}
	for _, sec := range local {
		seen[sec.Symbol] = true
		items = append(items, usHit{Kind: store.SecUS, usSecurityInfo: usInfoFrom(sec)})
	}
	// 纯数字是 A 股代码，不问插件；插件结果按查询词缓存 5 分钟（空结果也缓存）：插件进程串行处理请求，别让搜索挤占盘中报价
	if len(items) < 8 && !isDigits(q) {
		found, err := s.usPluginSearch(ctx, src, q)
		if err == nil {
			var fresh []store.IntlSecurity
			for _, f := range found {
				code, ok := normalizeUSCode(f.Symbol)
				if !ok || code != f.Symbol || seen[code] || f.Delisted {
					continue
				}
				seen[code] = true
				sec := store.IntlSecurity{Market: job.USMarketID, Symbol: code, Exchange: f.Exchange, NameCN: f.NameCn, NameEN: f.NameEn, Type: f.Type, Currency: f.Currency, Lot: f.Lot}
				fresh = append(fresh, sec)
				if len(items) < 12 {
					items = append(items, usHit{Kind: store.SecUS, usSecurityInfo: usInfoFrom(sec)})
				}
			}
			if len(fresh) > 0 {
				_, _ = s.store.UpsertIntlSecurities(ctx, fresh, s.now())
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "installed": true})
}

func isDigits(q string) bool {
	for _, r := range q {
		if r < '0' || r > '9' {
			return false
		}
	}
	return q != ""
}

type usSearchEntry struct {
	at    time.Time
	items []ds.Security
}

// usPluginSearch 调插件的 securities.search，按查询词（大写）缓存 5 分钟；出错不缓存。
func (s *Server) usPluginSearch(ctx context.Context, src ds.MarketSource, q string) ([]ds.Security, error) {
	key := strings.ToUpper(q)
	now := s.now()
	s.usSearchMu.Lock()
	if e, ok := s.usSearchCache[key]; ok && now.Sub(e.at) < 5*time.Minute && now.Sub(e.at) >= 0 {
		s.usSearchMu.Unlock()
		return e.items, nil
	}
	s.usSearchMu.Unlock()
	cctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	found, err := src.SearchSecurities(cctx, job.USMarketID, q, 12)
	cancel()
	if err != nil {
		return nil, err
	}
	s.usSearchMu.Lock()
	if s.usSearchCache == nil || len(s.usSearchCache) > 500 {
		s.usSearchCache = map[string]usSearchEntry{}
	}
	s.usSearchCache[key] = usSearchEntry{at: now, items: found}
	s.usSearchMu.Unlock()
	return found, nil
}

// ---- 自选 ----

// usWatchList：GET /api/us/watch。美股自选（kind=us），名称来自清单。没装插件时返回空列表与 installed=false。
func (s *Server) usWatchList(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if _, _, installed := s.us.Source(); !installed {
		writeJSON(w, http.StatusOK, map[string]any{"items": []any{}, "installed": false})
		return
	}
	list, err := s.store.IntlWatched(ctx, store.SecUS)
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	codes := make([]string, 0, len(list))
	for _, it := range list {
		codes = append(codes, it.Code)
	}
	infos := s.usInfos(ctx, codes)
	items := make([]map[string]any, 0, len(list))
	for _, it := range list {
		info := infos[it.Code]
		items = append(items, map[string]any{"kind": store.SecUS, "code": it.Code, "name": info.Name, "nameEn": info.NameEn, "type": info.Type, "addedAt": it.AddedAt})
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "installed": true})
}

// usWatchAdd：POST /api/us/watch {code}。没装插件时拒绝（入口本来就隐藏）。
func (s *Server) usWatchAdd(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Code string `json:"code"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad request")
		return
	}
	code, ok := normalizeUSCode(req.Code)
	if !ok {
		writeErr(w, http.StatusBadRequest, "美股代码应为字母，如 AAPL、BRK.B")
		return
	}
	if _, _, installed := s.us.Source(); !installed {
		writeErr(w, http.StatusConflict, "还没有安装美股插件")
		return
	}
	// 插件清单、搜索或报价里至少有一处认得这只，才加进自选（免得一只插件不认的代码让日线同步天天重试）
	info := s.usEnsureInfo(r.Context(), code)
	if info.Name == "" && info.Type == "" {
		qctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		quotes, _, _ := s.us.Quotes(qctx, []string{code})
		cancel()
		if _, ok := quotes[code]; !ok {
			writeErr(w, http.StatusNotFound, "美股插件里找不到 "+code+"，请检查代码")
			return
		}
	}
	if err := s.store.WatchStock(r.Context(), store.SecUS, code, s.now()); err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	s.us.Earnings().Ensure(code) // v8-G3：新加自选补取一次财报日与一致预期（后台，不阻塞）
	s.usFinancialsOnWatch(code)  // v8-G3b：新加自选时补取一次季度财务（后台，见 us_research.go）
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "code": code})
}

// usWatchDelete：DELETE /api/us/watch/{code}（卸载插件后也能删）。
func (s *Server) usWatchDelete(w http.ResponseWriter, r *http.Request) {
	code, ok := normalizeUSCode(r.PathValue("code"))
	if !ok {
		writeErr(w, http.StatusBadRequest, "美股代码应为字母，如 AAPL、BRK.B")
		return
	}
	if err := s.store.UnwatchStock(r.Context(), store.SecUS, code); err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// ---- 首页“隔夜美股”小卡 ----

type usOvernightItem struct {
	Code      string  `json:"code"`
	Name      string  `json:"name"`
	Type      string  `json:"type,omitempty"`
	Close     float64 `json:"close"`
	PrevClose float64 `json:"prevClose"`
	Pct       float64 `json:"pct"`
	Date      string  `json:"date"` // 美东日期
}

type usOvernightGroup struct {
	Key   string            `json:"key"`
	Label string            `json:"label"`
	Items []usOvernightItem `json:"items"`
}

// usOvernightWindow 判断“隔夜美股”小卡该不该显示：从最近一次美股收盘起，到其后第一个 A 股交易日 09:30 开盘前。
// 周末与长假期间一直显示到 A 股复市开盘。返回美东日期与北京时间收盘时刻。
func (s *Server) usOvernightWindow(ctx context.Context, now time.Time) (date string, closeAt time.Time, show bool) {
	date, closeAt, ok := s.us.LastSession(ctx, now)
	if !ok {
		return "", time.Time{}, false
	}
	cnOpen, ok := s.nextCNOpenAfter(ctx, closeAt)
	return date, closeAt, ok && !now.Before(closeAt) && now.Before(cnOpen)
}

// nextCNOpenAfter 返回 t 之后第一个 A 股交易日的 09:30（北京时间），最多看 20 天；日历查询失败按交易日处理。
func (s *Server) nextCNOpenAfter(ctx context.Context, t time.Time) (time.Time, bool) {
	bj := t.In(ds.Shanghai)
	d := time.Date(bj.Year(), bj.Month(), bj.Day(), 9, 30, 0, 0, ds.Shanghai)
	for range 20 {
		if d.After(t) && d.Weekday() != time.Saturday && d.Weekday() != time.Sunday {
			open, err := s.store.IsTradingDay(ctx, d.Format(time.DateOnly))
			if err != nil || open {
				return d, true
			}
		}
		d = d.AddDate(0, 0, 1)
	}
	return time.Time{}, false
}

// usOvernight：GET /api/us/overnight。美股收盘后到 A 股开盘前，给主要指数、中概股、ETF、自选美股的收盘涨跌；
// 其余时间、没装插件、取不到任何数据时 show=false（首页不渲染这张卡，不留空面板）。
func (s *Server) usOvernight(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if _, _, installed := s.us.Source(); !installed {
		writeJSON(w, http.StatusOK, map[string]any{"show": false, "installed": false})
		return
	}
	now := s.now()
	date, closeAt, show := s.usOvernightWindow(ctx, now)
	if !show {
		writeJSON(w, http.StatusOK, map[string]any{"show": false, "installed": true})
		return
	}
	watched, _ := s.store.IntlWatched(ctx, store.SecUS)
	var watch []string
	defaults := job.USOvernightSymbols()
	for _, it := range watched {
		if !slices.Contains(defaults, it.Code) { // 已经在指数、中概股、ETF 里的不再重复列
			watch = append(watch, it.Code)
		}
	}
	groups := []usOvernightGroup{
		{Key: "index", Label: "主要指数", Items: nil},
		{Key: "china", Label: "中概股"},
		{Key: "etf", Label: "ETF"},
		{Key: "watch", Label: "自选美股"},
	}
	lists := [][]string{job.USOvernightIndices, job.USOvernightChina, job.USOvernightETFs, watch}
	all := slices.Concat(lists...)
	slices.Sort(all)
	all = slices.Compact(all)
	qctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	quotes, _, qerr := s.us.Quotes(qctx, all)
	cancel()
	infos := s.usInfos(ctx, all)
	total := 0
	for i, list := range lists {
		for _, code := range list {
			item, ok := s.usOvernightItem(ctx, code, date, quotes)
			if !ok {
				continue
			}
			item.Name, item.Type = infos[code].Name, infos[code].Type
			groups[i].Items = append(groups[i].Items, item)
			total++
		}
	}
	if total == 0 {
		out := map[string]any{"show": false, "installed": true}
		if qerr != nil {
			out["error"] = usErrText(qerr, "")
		}
		writeJSON(w, http.StatusOK, out)
		return
	}
	groups = slices.DeleteFunc(groups, func(g usOvernightGroup) bool { return len(g.Items) == 0 })
	st := s.us.Status(ctx)
	writeJSON(w, http.StatusOK, map[string]any{
		"show": true, "installed": true, "date": date,
		"closeAt": closeAt.In(ds.Shanghai).Format("2006-01-02 15:04"), "groups": groups,
		"dataLicense": usDataLicenseDefault, "dataNote": st.DataLicense,
	})
}

// usOvernightItem 优先用报价（休市时是最近一次常规时段的收盘），报价不是这一场的再用本地日线的最后两根。
func (s *Server) usOvernightItem(ctx context.Context, code, date string, quotes map[string]job.USQuote) (usOvernightItem, bool) {
	if q, ok := quotes[code]; ok && q.Date == date && q.PrevClose > 0 {
		return usOvernightItem{Code: code, Close: q.Price, PrevClose: q.PrevClose, Pct: q.Pct, Date: q.Date}, true
	}
	bars, err := s.store.IntlLastTwoBars(ctx, job.USMarketID, code, date)
	if err != nil || len(bars) < 2 || bars[len(bars)-1].Date != date {
		return usOvernightItem{}, false
	}
	item, err := s.usCloseChange(ctx, code, bars)
	return item, err == nil
}

// usCloseChange 将最后两根本地日线换到最后一日的股本基准。调用者保证至少有两根。
// 查询公司行动失败时仍可展示收盘价，不能用未复权价格推算涨跌。
func (s *Server) usCloseChange(ctx context.Context, code string, bars []store.IntlBar) (usOvernightItem, error) {
	last := bars[len(bars)-1]
	item := usOvernightItem{Code: code, Date: last.Date, Close: last.Close}
	actions, err := s.store.IntlActions(ctx, job.USMarketID, code)
	if err != nil {
		return item, err
	}
	// IntlActions 按除权日升序返回；之后的拆股不能改变这两日的比较基准。
	for len(actions) > 0 && actions[len(actions)-1].ExDate > last.Date {
		actions = actions[:len(actions)-1]
	}
	adj, _ := adjustSplits(bars[len(bars)-2:], actions)
	item.PrevClose = adj[0].Close
	if item.PrevClose <= 0 {
		return item, errors.New("缺少有效昨收")
	}
	item.Pct = (last.Close/item.PrevClose - 1) * 100
	return item, nil
}
