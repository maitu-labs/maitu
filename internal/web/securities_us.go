package web

// 证券类别 us（美股，方案 M1 / U2 / 8.7）：
//
//   - 美股自成一路：不走 A 股的 6 位代码校验（reFundCode 等保持不变），也不进 A 股的选股、广度、因子快照；
//   - 数据由外部插件（协议 v2 market_source，markets 含 US）提供，宿主只存 intl_* 与 market_calendar（job.USMarket）；
//   - 没装插件时：GET /api/us/status 返回 installed=false，前端隐藏全部美股入口；直接打开美股地址只显示“还没有安装美股插件”，
//     不返回任何价格字段，不出现一屏 0；
//   - 日线日期一律是美东当地日期；分钟 K 与报价时间是 Unix 毫秒，前端按北京时间显示、悬停附美东时间。

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
)

// reUSCode 是美股统一代码：大写字母打头，最多 10 位字母数字，可带一个点号类股后缀（BRK.B）。与 store.IsIntlSymbol 同口径。
var reUSCode = regexp.MustCompile(`^[A-Z][A-Z0-9]{0,9}(\.[A-Z0-9]{1,4})?$`)

// normalizeUSCode 把用户输入换成统一写法：去空白、转大写、类股分隔符 - / 统一为点号（BRK-B、BRK/B → BRK.B）。
func normalizeUSCode(raw string) (string, bool) {
	code := strings.ToUpper(strings.TrimSpace(raw))
	code = strings.NewReplacer("-", ".", "/", ".").Replace(code)
	return code, reUSCode.MatchString(code)
}

// 美股数据的接入状态。
const (
	usStatePluginMissing  = "plugin_missing"  // 没有任何 market_source 声明提供 US
	usStatePluginDisabled = "plugin_disabled" // 装了提供 US 的插件，但已在插件页停用
	usStateReady          = "ready"           // 已挂载提供 US 的 market_source
)

// usDataLicenseDefault 是插件没给数据授权说明时的默认角标文字（方案 U2：正常显示“非交易所授权数据”）。
const usDataLicenseDefault = "非交易所授权数据"

type usSessionView struct {
	Date       string `json:"date"` // 美东当地日期
	Open       bool   `json:"open"`
	EarlyClose string `json:"earlyClose,omitempty"` // 提前收盘的美东钟点 HH:MM，正常收盘为空
	Reason     string `json:"reason,omitempty"`
	OpenAt     string `json:"openAt,omitempty"`  // 北京时间 "2006-01-02 15:04"
	CloseAt    string `json:"closeAt,omitempty"` // 北京时间
	Trading    bool   `json:"trading"`           // 现在是否在常规交易时段
}

// usMarketDay 返回美东当地日期 date 的开市情况：market_calendar 里有记录（插件同步或手动补的临时休市）以表为准，
// 否则按 NYSE 规则生成（market.NYSEDay）。
func (s *Server) usMarketDay(ctx context.Context, date string) market.Day {
	return s.us.Day(ctx, date)
}

// usSessionToday 返回美东“今天”的开市情况与北京时间的开收盘时刻；dayOf 是日历（见 usMarketDay）。
func usSessionToday(now time.Time, dayOf func(date string) market.Day) usSessionView {
	m := &market.USMeta
	day := dayOf(m.LocalDate(now))
	out := usSessionOn(day)
	out.Trading = m.InRegularSession(now, day)
	return out
}

// usSessionOn 返回某一天的开市情况与北京时间的开收盘时刻。
func usSessionOn(day market.Day) usSessionView {
	m := &market.USMeta
	out := usSessionView{Date: day.Date, Open: day.Open, EarlyClose: day.EarlyClose, Reason: day.Note}
	if ivs := m.SessionsOn(day); len(ivs) > 0 {
		out.OpenAt = ivs[0].Open.In(ds.Shanghai).Format("2006-01-02 15:04")
		out.CloseAt = ivs[len(ivs)-1].Close.In(ds.Shanghai).Format("2006-01-02 15:04")
	}
	return out
}

func (s *Server) usToday(ctx context.Context) usSessionView {
	return usSessionToday(s.now(), func(date string) market.Day { return s.usMarketDay(ctx, date) })
}

// writeUSSessions 写入时段条和规则抽屉要的日子：今天、下一个休市或提前收盘日，今天不开市时再加下一个开市日。
func (s *Server) writeUSSessions(ctx context.Context, out map[string]any) {
	today := s.usToday(ctx)
	out["today"] = today
	if next, ok := s.us.NextSpecialDay(ctx, today.Date); ok {
		out["nextSpecialDay"] = usSessionOn(next)
	}
	if !today.Open {
		if next, ok := s.us.NextOpenDay(ctx, today.Date); ok {
			out["nextOpenDay"] = usSessionOn(next)
		}
	}
}

func usRules() map[string]any {
	m := &market.USMeta
	return map[string]any{
		"name":        m.Name,
		"currency":    m.Currency,
		"symbol":      m.Symbol,
		"tz":          m.TZ,
		"session":     "美东 09:30–16:00（北京时间夏令时 21:30–次日 04:00，冬令时 22:30–次日 05:00）",
		"lotSize":     m.LotSize,
		"priceLimit":  m.HasPriceLimit(),
		"sameDaySell": m.SameDaySell,
		"notes":       m.Notes,
	}
}

// usStatus：GET /api/us/status。前端据 installed 决定显示还是隐藏全部美股入口（导航、自选分组、命令面板、首页小卡、配色设置）。
func (s *Server) usStatus(w http.ResponseWriter, r *http.Request) {
	st := s.us.Status(r.Context())
	out := map[string]any{"installed": st.Installed, "pluginState": st.PluginState}
	if st.PluginState == ds.MarketSourceDisabled {
		out["source"] = st.Source // 停用的插件名，前端提示“到插件页启用”
	}
	if st.Installed {
		license := st.DataLicense
		if license == "" {
			license = usDataLicenseDefault
		}
		out["source"], out["dataLicense"], out["lastSync"] = st.Source, license, st.LastSync
		if len(st.MetaDiffs) > 0 {
			out["metaDiffs"] = st.MetaDiffs
		}
		if st.SyncError != "" {
			out["syncError"] = st.SyncError
		}
		s.writeUSSessions(r.Context(), out) // 一直开着的美股页靠这个接口更新时段说明（不调用插件）
	}
	writeJSON(w, http.StatusOK, out)
}

// usSecurityInfo 是一只美股的名称与类型（来自 intl_security；清单还没同步时为空，前端显示“名称同步中”）。
type usSecurityInfo struct {
	Code     string `json:"code"`
	Name     string `json:"name"`   // 中文名，没有时为英文名
	NameEn   string `json:"nameEn"` // 英文名
	Type     string `json:"type,omitempty"`
	Exchange string `json:"exchange,omitempty"`
}

func usInfoFrom(sec store.IntlSecurity) usSecurityInfo {
	name := sec.NameCN
	if name == "" {
		name = sec.NameEN
	}
	return usSecurityInfo{Code: sec.Symbol, Name: name, NameEn: sec.NameEN, Type: sec.Type, Exchange: sec.Exchange}
}

// usInfos 批量补名称；没有记录的代码只带代码。
func (s *Server) usInfos(ctx context.Context, codes []string) map[string]usSecurityInfo {
	out := make(map[string]usSecurityInfo, len(codes))
	secs, _ := s.store.IntlSecuritiesBySymbols(ctx, job.USMarketID, codes)
	for _, c := range codes {
		if sec, ok := secs[c]; ok {
			out[c] = usInfoFrom(sec)
		} else {
			out[c] = usSecurityInfo{Code: c}
		}
	}
	return out
}

// usBadge 是报价旁的数据角标：插件标记延迟时显示“延迟”，其余显示数据授权说明（“非交易所授权数据”）。
// 角标正常时固定写“非交易所授权数据”（插件给的说明可能很长），插件自己的授权说明放进悬停提示。
func usBadge(q *job.USQuote, license string) map[string]any {
	title := "免费公开源，非交易所授权；常规时段接近实时，插件持续比对各源"
	if license != "" && license != usDataLicenseDefault {
		title = "插件说明：" + license + "。" + title
	}
	if q != nil && q.Delayed {
		text := "延迟"
		if q.DelaySec >= 60 {
			text = "延迟约 " + strconv.Itoa(q.DelaySec/60) + " 分钟"
		}
		return map[string]any{"kind": "delayed", "text": text, "title": "插件比对发现这个源落后，报价可能不是最新的"}
	}
	return map[string]any{"kind": "license", "text": usDataLicenseDefault, "title": title}
}

// securityUS：GET /api/securities/us/{code}。已装插件时返回名称、报价（取不到时写原因，不返回 0）、角标与今天的开市情况。
func (s *Server) securityUS(w http.ResponseWriter, r *http.Request) {
	code, ok := normalizeUSCode(r.PathValue("code"))
	if !ok {
		writeErr(w, http.StatusBadRequest, "美股代码应为字母，如 AAPL、BRK.B")
		return
	}
	m := &market.USMeta
	ctx := r.Context()
	out := map[string]any{
		"kind":   m.Kind,
		"code":   code,
		"market": m.ID,
		"rules":  usRules(),
	}
	s.writeUSSessions(ctx, out)
	st := s.us.Status(ctx)
	if !st.Installed {
		out["state"], out["available"] = usStatePluginMissing, false
		out["title"] = "还没有安装美股插件"
		out["message"] = "美股的报价、K 线和读盘由“美股行情”插件提供。到“系统 → 插件”页安装后，这里会显示 " + code + " 的名称、报价和走势。"
		if st.PluginState == ds.MarketSourceDisabled {
			out["state"] = usStatePluginDisabled
			out["title"] = "美股插件已停用"
			out["message"] = "美股插件「" + st.Source + "」已安装，但在插件页停用了。到“系统 → 插件”页启用后，这里会显示 " + code + " 的名称、报价和走势。"
		}
		writeJSON(w, http.StatusOK, out)
		return
	}
	out["state"], out["source"] = usStateReady, st.Source
	// 新代码可能需要向插件补名称。让查名、查自选和取报价同时进行，最后统一写响应。
	var wg sync.WaitGroup
	var info usSecurityInfo
	var watched bool
	wg.Go(func() { info = s.usEnsureInfo(ctx, code) })
	wg.Go(func() {
		items, _ := s.store.IntlWatched(ctx, store.SecUS)
		for _, item := range items {
			if item.Code == code {
				watched = true
				break
			}
		}
	})
	qctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	quotes, hint, err := s.us.Quotes(qctx, []string{code})
	cancel()
	wg.Wait()
	out["security"], out["watched"] = info, watched
	var q *job.USQuote
	if v, ok := quotes[code]; ok {
		q = &v
		out["quote"] = v
		out["available"] = true
	} else {
		out["available"] = false
		out["quoteError"] = usErrText(err, "插件没有返回 "+code+" 的报价（代码可能不存在或已退市）")
	}
	if hint > 0 {
		out["pollHintSec"] = hint
	}
	out["badge"] = usBadge(q, st.DataLicense)
	// 插件的授权说明、同步问题、规则差异：页面右侧“数据”一栏显示，不藏在接口里
	if st.DataLicense != "" {
		out["dataLicense"] = st.DataLicense
	}
	if st.SyncError != "" {
		out["syncError"] = st.SyncError
	}
	if len(st.MetaDiffs) > 0 {
		out["metaDiffs"] = st.MetaDiffs
	}
	writeJSON(w, http.StatusOK, out)
}

// usErrText 把插件错误换成白话；err 为空时用 fallback。
func usErrText(err error, fallback string) string {
	switch {
	case err == nil:
		return fallback
	case errors.Is(err, job.ErrUSEnsuring):
		return err.Error()
	case errors.Is(err, job.ErrUSNotInstalled):
		return "还没有安装美股插件"
	case errors.Is(err, ds.ErrNotSupported):
		return "美股插件不提供这项数据"
	case errors.Is(err, context.DeadlineExceeded):
		return "美股插件响应超时，稍后重试"
	}
	return "美股插件暂时取不到：" + err.Error()
}

// usInstalled 判断是否装了提供美股数据的插件（只读挂载清单）。
func (s *Server) usInstalled() bool {
	_, _, ok := s.us.Source()
	return ok
}

// usEnsureInfo 返回一只美股的名称；清单里还没有（每日清单同步之前、或不在清单里的代码）时问一次插件的 securities.search，
// 代码完全相同的结果补进清单。插件不提供搜索或取不到时只带代码（前端显示“名称同步中”）。
func (s *Server) usEnsureInfo(ctx context.Context, code string) usSecurityInfo {
	if info := s.usInfos(ctx, []string{code})[code]; info.Name != "" {
		return info
	}
	src, _, ok := s.us.Source()
	if !ok {
		return usSecurityInfo{Code: code}
	}
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	found, err := src.SearchSecurities(cctx, job.USMarketID, code, 5)
	cancel()
	if err != nil {
		return usSecurityInfo{Code: code}
	}
	for _, f := range found {
		if f.Symbol != code {
			continue
		}
		sec := store.IntlSecurity{Market: job.USMarketID, Symbol: code, Exchange: f.Exchange, NameCN: f.NameCn, NameEN: f.NameEn, Type: f.Type, Currency: f.Currency, Lot: f.Lot}
		_, _ = s.store.UpsertIntlSecurities(ctx, []store.IntlSecurity{sec}, s.now())
		return usInfoFrom(sec)
	}
	return usSecurityInfo{Code: code}
}
