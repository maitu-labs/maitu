package web

// 证券类别 us（美股）的路由骨架（方案 M1 / 8.7）：GET /api/securities/us/{code}。
//
//   - 美股自成一路：不走 A 股的 6 位代码校验（reFundCode 等保持不变），也不进 A 股的选股、广度、因子快照；
//   - 美股数据由外部插件 us-market 提供（协议 v2 market_source）。页面接入（U2）之前，这里只返回白话状态
//     （没装插件：“还没有安装美股插件”；已装：“看盘页还在接入中”）和市场规则（交易时段、今天是否开市），
//     不返回任何价格字段，前端不会显示一屏 0；
//   - 接入插件后（U2），同一路由返回名称、报价等，state 改为 ready。

import (
	"context"
	"net/http"
	"regexp"
	"strings"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/market"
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
	usStatePluginMissing   = "plugin_missing"   // 没有任何 market_source 声明提供 US
	usStatePluginInstalled = "plugin_installed" // 已挂载提供 US 的 market_source，看盘接入在 U2
)

// usMarketSource 返回已挂载、声明提供美股（markets 含 US）的 market_source 名称；没有时返回空串。
// 只读清单与协商结果（ext 插件的 Markets() 不发起请求），不调用任何数据方法。
func usMarketSource() string {
	for _, name := range ds.RegisteredMarkets() {
		src, err := ds.BuildMarket(name, ds.Env{})
		if err != nil || src == nil {
			continue
		}
		for _, mk := range src.Markets() {
			if strings.EqualFold(mk, market.USMeta.ID) {
				return name
			}
		}
	}
	return ""
}

type usSessionView struct {
	Date       string `json:"date"` // 美东当地日期
	Open       bool   `json:"open"`
	EarlyClose bool   `json:"earlyClose"`
	Reason     string `json:"reason,omitempty"`
	OpenAt     string `json:"openAt,omitempty"`  // 北京时间 "2006-01-02 15:04"
	CloseAt    string `json:"closeAt,omitempty"` // 北京时间
}

// usMarketDay 返回美东当地日期 date 的开市情况：market_calendar 里有记录（插件同步或手动补的临时休市）以表为准，
// 否则按 NYSE 规则生成（market.NYSEDay）。
func (s *Server) usMarketDay(ctx context.Context, date string) market.Day {
	if row, ok, err := s.store.MarketCalendarDay(ctx, market.USMeta.ID, date); err == nil && ok {
		return market.Day{Date: date, Open: row.Open, EarlyClose: row.Open && row.EarlyClose != "", Reason: row.Reason}
	}
	day, err := market.NYSEDay(date)
	if err != nil {
		return market.Day{Date: date}
	}
	return day
}

// usSessionToday 返回美东“今天”的开市情况与北京时间的开收盘时刻；dayOf 是日历（见 usMarketDay）。
func usSessionToday(now time.Time, dayOf func(date string) market.Day) usSessionView {
	m := &market.USMeta
	day := dayOf(m.LocalDate(now))
	out := usSessionView{Date: day.Date, Open: day.Open, EarlyClose: day.EarlyClose, Reason: day.Reason}
	if ivs := m.SessionsOn(day); len(ivs) > 0 {
		out.OpenAt = ivs[0].Open.In(ds.Shanghai).Format("2006-01-02 15:04")
		out.CloseAt = ivs[len(ivs)-1].Close.In(ds.Shanghai).Format("2006-01-02 15:04")
	}
	return out
}

// securityUS：GET /api/securities/us/{code}。
func (s *Server) securityUS(w http.ResponseWriter, r *http.Request) {
	code, ok := normalizeUSCode(r.PathValue("code"))
	if !ok {
		writeErr(w, http.StatusBadRequest, "美股代码应为字母，如 AAPL、BRK.B")
		return
	}
	m := &market.USMeta
	state, title := usStatePluginMissing, "还没有安装美股插件"
	message := "美股的报价、K 线和读盘由“美股行情”插件提供。到“系统 → 插件”页安装后，这里会显示 " + code + " 的名称、报价和走势。"
	if src := usMarketSource(); src != "" {
		state, title = usStatePluginInstalled, "美股插件已安装，看盘页还在接入中"
		message = "已检测到提供美股数据的插件（" + src + "）。美股报价、K 线和读盘的页面接入完成后，这里会显示 " + code + " 的名称、报价和走势。"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"kind":      m.Kind,
		"code":      code,
		"market":    m.ID,
		"state":     state,
		"available": false,
		"title":     title,
		"message":   message,
		"rules": map[string]any{
			"name":        m.Name,
			"currency":    m.Currency,
			"tz":          m.TZ,
			"session":     "美东 09:30–16:00（北京时间夏令时 21:30–次日 04:00，冬令时 22:30–次日 05:00）",
			"lotSize":     m.LotSize,
			"priceLimit":  m.HasPriceLimit(),
			"sameDaySell": m.SameDaySell,
			"notes":       m.Notes,
		},
		"today": usSessionToday(s.now(), func(date string) market.Day { return s.usMarketDay(r.Context(), date) }),
	})
}
