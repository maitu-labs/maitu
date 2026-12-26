package web

// v8-G3：美股财报日（方案 v8 4.2 节）。页面只读库（job.USEarnings 每天同步一次），不在页面请求里打上游；
// 从没同步过的个股在后台补取一次（-schedule=false 的评审实例也能取到）。
//
//   - 报价头标签：财报在 14 天以内时出现“N 天后财报 · 预估”，悬停写美东日期与北京时间；
//   - 风险地图：7 天以内加一行提示（只是提示，不改止损与仓位的算法）；
//   - 取不到时（安全类信息，方案 0.4 节）：不隐藏，写“财报日暂时取不到”、几点起失败和上次取到的日期；
//   - 事件日历：自选美股的财报并进 GET /api/calendar/events（类别 us，日期列写美东日期）。
//
// 日期是美东日期；“N 天后”按美东日历日算。盘后（amc）的财报在北京时间是次日清晨，盘前（bmo）是当天晚上。
// 文案都在这里算，前端只显示。

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
)

const (
	usEarningsBadgeDays = 14 // 报价头标签：14 天以内
	usEarningsRiskDays  = 7  // 风险地图提示：7 天以内
	usEarningsTypeCal   = "us_earnings"
)

// usEarningsDay 是一次财报的展示字段。
type usEarningsDay struct {
	Date      string `json:"date"` // 美东日期
	DateEnd   string `json:"dateEnd,omitempty"`
	Timing    string `json:"timing"`
	Estimated *bool  `json:"estimated"`
	DaysUntil int    `json:"daysUntil"` // 距美东今天的日历日（预估区间已开始时为 0）
	// InWindow：预估区间已经开始、还没结束（美东 01-26 至 01-30，今天 01-27）——财报随时可能出，不能当作“近期没有”。
	InWindow  bool   `json:"inWindow,omitempty"`
	ETLabel   string `json:"etLabel"` // 美东 01-28 盘后；区间内为“美东 01-26 至 01-30”
	BJLabel   string `json:"bjLabel,omitempty"`
	Source    string `json:"source,omitempty"`
	FetchedAt string `json:"fetchedAt,omitempty"`
}

// usEarningsView 是 GET /api/us/earnings/{code} 的返回。
type usEarningsView struct {
	Code   string `json:"code"`
	Status string `json:"status"` // ok | none | pending | failed | ""（从没同步过）
	// Next 是美东今天及以后最近的一次财报（库里没有时为空）。
	Next *usEarningsDay `json:"next,omitempty"`
	// Badge 是报价头那一格：14 天以内的财报，或取不到时的一行；为空时那一格不出现。
	Badge  string `json:"badge,omitempty"`
	Tip    string `json:"tip,omitempty"`
	Failed bool   `json:"failed,omitempty"`
	// RiskNote 是风险地图下面的一行提示（7 天以内）。
	RiskNote string `json:"riskNote,omitempty"`
	// Ensuring：从没同步过，已在后台补取，前端稍后再取一次。
	Ensuring bool `json:"ensuring,omitempty"`
	// 同步状态（方案 6.3：接口给出上次成功时间、当前是否失败和原因）。时间是 RFC3339 UTC。
	LastOKAt    string `json:"lastOkAt,omitempty"`
	FailedSince string `json:"failedSince,omitempty"`
	Reason      string `json:"reason,omitempty"`
}

// usEarnings 是 GET /api/us/earnings/{code}。
func (s *Server) usEarnings(w http.ResponseWriter, r *http.Request) {
	code, ok := normalizeUSCode(r.PathValue("code"))
	if !ok {
		writeErr(w, http.StatusBadRequest, "美股代码应为字母，如 AAPL、BRK.B")
		return
	}
	view, err := s.usEarningsFor(r.Context(), code)
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) usEarningsFor(ctx context.Context, code string) (usEarningsView, error) {
	view := usEarningsView{Code: code}
	if !s.usInstalled() {
		return view, nil // 没装插件：本来就没有
	}
	if info := s.usInfos(ctx, []string{code})[code]; info.Type == ds.SecurityIndex || info.Type == ds.SecurityETF {
		view.Status = store.IntlFetchNone // 指数、ETF 没有财报
		return view, nil
	}
	now := s.now()
	today := market.USMeta.LocalDate(now)
	st, found, err := s.store.IntlFetchStateOf(ctx, job.USMarketID, code, store.IntlDatasetEvents)
	if err != nil {
		return view, err
	}
	rows, err := s.store.IntlEarnings(ctx, job.USMarketID, code, today)
	if err != nil {
		return view, err
	}
	if !s.usProvides(ds.MarketCapEvents) {
		return buildUSEarningsOldView(view, rows, now), nil // 插件已不提供：只显示上次取到的，不补取
	}
	// 从没同步过，或最近一次同步已超过 30 小时（不在自选里的个股每日任务不管，打开时顺手刷新）：后台补取一次（同一只 10 分钟最多一次）
	if !found || usEarningsStale(st.CheckedAt, now) {
		view.Ensuring = s.us.Earnings().Ensure(code)
	}
	return buildUSEarningsView(view, st, rows, now), nil
}

// buildUSEarningsView 按同步状态与库里的财报日写展示文案（纯函数，注入时钟测）。
func buildUSEarningsView(view usEarningsView, st store.IntlFetchState, rows []store.IntlEvent, now time.Time) usEarningsView {
	view.Status, view.LastOKAt, view.FailedSince, view.Reason = st.Status, st.LastOKAt, st.FailedSince, st.Reason
	if st.Status == store.IntlFetchNone {
		return view // 本来就没有：整块不出现
	}
	today := market.USMeta.LocalDate(now)
	for _, r := range rows {
		if usEarningsReleased(r, now) {
			continue // 今天盘前 / 盘后的已经发布：标签不等到美东午夜才消失
		}
		d := usEarningsDayOf(r, today)
		view.Next = &d
		break
	}
	n := view.Next
	if st.Status == store.IntlFetchFailed {
		view.Failed = true
		// 报价头那一格要短（长了会把“自选”“设告警”挤到下一行、图表往下跳）：“财报日暂时取不到 · 上次取到 01-28（预估）”；
		// 方案 0.4 节的整句（几点起失败、上次取到的完整日期与取到的时间、来源、原因）放悬停。
		head := "财报日暂时取不到"
		if since := bjStamp(st.FailedSince); since != "" {
			head += "（" + since + " 起失败）"
		}
		var lastTip string
		view.Badge = "财报日暂时取不到"
		switch {
		case n != nil:
			view.Badge += " · 上次取到 " + n.Date[5:] + usEstimatedParen(n.Estimated)
			lastTip = " · 上次取到：" + n.Date + usLastParen(n, true)
		case st.LastOKAt != "":
			lastTip = " · 上次查到时没有未来的财报日（" + bjDay(st.LastOKAt) + " 查）"
		default:
			lastTip = " · 之前没有取到过"
		}
		view.Tip = head + lastTip
		if st.Reason != "" {
			view.Tip += "。原因：" + st.Reason
		}
		if n != nil && n.DaysUntil <= usEarningsRiskDays {
			view.RiskNote = usEarningsRiskNote(n) + "（财报日暂时取不到，这是上次取到的日期。）"
		}
		return view
	}
	if n == nil {
		return view
	}
	if n.DaysUntil <= usEarningsBadgeDays {
		view.Badge = usEarningsBadge(n)
		tip := n.ETLabel
		if n.BJLabel != "" {
			tip += "（" + n.BJLabel + "）"
		}
		if n.DateEnd != "" && !n.InWindow {
			tip += " · 预估区间 " + n.Date[5:] + " 至 " + n.DateEnd[5:]
		}
		// “预估 / 日期待确认”只写一次，后面是来源与取到的日期
		if n.InWindow {
			tip += " · 预估" // 给的是区间，日期一定还没确认
		} else if q := usEstimatedWord(n.Estimated); q != "" {
			tip += " · " + q
		}
		if src := usSourceNote(n); src != "" {
			tip += " · " + src
		}
		view.Tip = tip
	}
	if n.DaysUntil <= usEarningsRiskDays {
		view.RiskNote = usEarningsRiskNote(n)
	}
	return view
}

// usUnsupported 是“库里有旧数据，但现在的插件不提供这一类”的状态（例如从 0.2 回滚到 0.1.1）。
const usUnsupported = "unsupported"

// usProvides 判断现在的美股插件是否提供某项能力（ds.MarketCap*）；没装插件时为 false。
func (s *Server) usProvides(capability string) bool {
	src, _, ok := s.us.Source()
	return ok && ds.MarketHasCapability(src, capability)
}

// buildUSEarningsOldView：插件不再提供财报日，库里还有以前取到的（v8 G7 P2-4）。写明是上次取到的，不当成最新的；
// 从没取到过、或上次取到的都过去了时整块不出现（和从来没有这项能力的实例一样）。报价头仍只在 14 天以内出现，不做常驻提示。
func buildUSEarningsOldView(view usEarningsView, rows []store.IntlEvent, now time.Time) usEarningsView {
	v := buildUSEarningsView(view, store.IntlFetchState{Status: store.IntlFetchOK}, rows, now)
	n := v.Next
	if n == nil {
		return view
	}
	v.Status, v.Failed = usUnsupported, true
	v.Reason = "当前的美股插件不提供财报日，升级后恢复更新"
	v.Tip = v.Reason + " · 上次取到：" + n.Date + usLastParen(n, true)
	if v.Badge != "" {
		v.Badge = "财报日不再更新 · 上次取到 " + n.Date[5:] + usEstimatedParen(n.Estimated)
	}
	if v.RiskNote != "" {
		v.RiskNote += "（插件不再更新财报日，这是上次取到的日期。）"
	}
	return v
}

func usEarningsDayOf(e store.IntlEvent, today string) usEarningsDay {
	d := usEarningsDay{Date: e.Date, DateEnd: e.DateEnd, Timing: e.Timing, Estimated: e.Estimated, Source: e.Source, FetchedAt: e.FetchedAt}
	d.DaysUntil = dayDiff(today, e.Date)
	if e.DateEnd != "" && e.Date < today && e.DateEnd >= today {
		d.DaysUntil, d.InWindow = 0, true
		d.ETLabel = "美东 " + e.Date[5:] + " 至 " + e.DateEnd[5:] + usTimingWord(e.Timing)
		return d // 区间跨好几天，不写北京哪天
	}
	d.ETLabel = "美东 " + e.Date[5:] + usTimingWord(e.Timing)
	d.BJLabel = usBeijingLabel(e.Date, e.Timing)
	return d
}

// usEarningsReleased：美东今天盘前（按 09:30 开盘）或盘后（按 17:00，收盘后 1 小时）的财报，到点就算已发布。
// 预估区间、时点不知道的不判断（照常显示到日期过去）。
func usEarningsReleased(e store.IntlEvent, now time.Time) bool {
	loc := market.USMeta.Location()
	et := now.In(loc)
	if e.DateEnd != "" || e.Date != et.Format(time.DateOnly) {
		return false
	}
	var at time.Time
	switch e.Timing {
	case ds.EarningsBeforeOpen:
		at = time.Date(et.Year(), et.Month(), et.Day(), 9, 30, 0, 0, loc)
	case ds.EarningsAfterClose:
		at = time.Date(et.Year(), et.Month(), et.Day(), 17, 0, 0, 0, loc)
	default:
		return false
	}
	return !et.Before(at)
}

// dayDiff 返回 to − from 的日历日数（日期不合法时为 0）。
func dayDiff(from, to string) int {
	a, err1 := time.Parse(time.DateOnly, from)
	b, err2 := time.Parse(time.DateOnly, to)
	if err1 != nil || err2 != nil {
		return 0
	}
	return int(b.Sub(a).Hours() / 24)
}

func usTimingWord(timing string) string {
	switch timing {
	case ds.EarningsBeforeOpen:
		return " 盘前"
	case ds.EarningsAfterClose:
		return " 盘后"
	}
	return ""
}

// usEarningsClock 是按时点估的美东钟点：盘前按 08:00、盘后按 16:00（只用来说北京时间是哪天、清晨还是晚上）。
func usEarningsClock(date, timing string) (time.Time, bool) {
	d, err := time.Parse(time.DateOnly, date)
	if err != nil {
		return time.Time{}, false
	}
	hour := 0
	switch timing {
	case ds.EarningsBeforeOpen:
		hour = 8
	case ds.EarningsAfterClose:
		hour = 16
	default:
		return time.Time{}, false
	}
	return time.Date(d.Year(), d.Month(), d.Day(), hour, 0, 0, 0, market.USMeta.Location()), true
}

// usBeijingLabel：盘后 → “北京 01-29 清晨”；盘前 → “北京 01-28 晚上”；时点不知道时不写。
func usBeijingLabel(date, timing string) string {
	t, ok := usEarningsClock(date, timing)
	if !ok {
		return ""
	}
	bj := t.In(ds.Shanghai)
	part := "晚上"
	if bj.Hour() < 12 {
		part = "清晨"
	}
	return "北京 " + bj.Format("01-02") + " " + part
}

// usCalendarDay 是事件日历按北京日期排序、过滤用的日期：盘后与时点不知道的按次日（北京清晨），盘前按当天。
// 这样美东当天盘后的财报在北京次日凌晨不会被“今天以后”提前滤掉。
func usCalendarDay(date, timing string) string {
	if t, ok := usEarningsClock(date, timing); ok {
		return t.In(ds.Shanghai).Format(time.DateOnly)
	}
	d, err := time.Parse(time.DateOnly, date)
	if err != nil {
		return date
	}
	return d.AddDate(0, 0, 1).Format(time.DateOnly)
}

// usEstimatedWord：预估 → “预估”；插件没说 → “日期待确认”；已确认 → 空。
func usEstimatedWord(est *bool) string {
	switch {
	case est == nil:
		return "日期待确认"
	case *est:
		return "预估"
	}
	return ""
}

func usEstimatedParen(est *bool) string {
	if w := usEstimatedWord(est); w != "" {
		return "（" + w + "）"
	}
	return ""
}

// usLastParen：“（预估，Yahoo，12-20 取）”；withSource 为 false 时不写来源。
func usLastParen(n *usEarningsDay, withSource bool) string {
	var parts []string
	if w := usEstimatedWord(n.Estimated); w != "" {
		parts = append(parts, w)
	}
	if withSource && n.Source != "" {
		parts = append(parts, usSourceName(n.Source))
	}
	if at := bjDay(n.FetchedAt); at != "" {
		parts = append(parts, at+" 取")
	}
	if len(parts) == 0 {
		return ""
	}
	return "（" + strings.Join(parts, "，") + "）"
}

// usSourceNote：“Yahoo，12-20 取”（不带“预估”）。
func usSourceNote(n *usEarningsDay) string {
	var parts []string
	if n.Source != "" {
		parts = append(parts, usSourceName(n.Source))
	}
	if at := bjDay(n.FetchedAt); at != "" {
		parts = append(parts, at+" 取")
	}
	return strings.Join(parts, "，")
}

func usSourceName(src string) string {
	switch strings.ToLower(src) {
	case "yahoo":
		return "Yahoo"
	case "nasdaq":
		return "Nasdaq"
	}
	return src
}

// usEarningsBadge：“今天盘后财报”“5 天后财报 · 预估”；预估区间已开始时“财报在预估区间内 · 预估”。
func usEarningsBadge(n *usEarningsDay) string {
	if n.InWindow {
		return "财报在预估区间内 · 预估"
	}
	var b string
	if n.DaysUntil <= 0 {
		b = "今天" + strings.TrimSpace(usTimingWord(n.Timing)) + "财报"
	} else {
		b = fmt.Sprintf("%d 天后财报", n.DaysUntil)
	}
	if w := usEstimatedWord(n.Estimated); w != "" {
		b += " · " + w
	}
	return b
}

// usEarningsRiskNote：“财报在 3 天后（美东 01-28 盘后，预估）。财报日可能跳空越过止损价，止损不保证按止损价成交。”
func usEarningsRiskNote(n *usEarningsDay) string {
	when := "财报在今天"
	if n.InWindow {
		return "财报在预估区间内（" + n.ETLabel + "，预估），随时可能公布。财报日可能跳空越过止损价，止损不保证按止损价成交。"
	}
	if n.DaysUntil > 0 {
		when = fmt.Sprintf("财报在 %d 天后", n.DaysUntil)
	}
	detail := n.ETLabel
	if w := usEstimatedWord(n.Estimated); w != "" {
		detail += "，" + w
	}
	return when + "（" + detail + "）。财报日可能跳空越过止损价，止损不保证按止损价成交。"
}

// usEarningsStale：最近一次同步早于 30 小时前（时间不合法也按过期）。
func usEarningsStale(checkedAt string, now time.Time) bool {
	t, err := time.Parse(time.RFC3339, checkedAt)
	return err != nil || now.Sub(t) > 30*time.Hour
}

// bjStamp 把 RFC3339 时间写成北京时间“12-21 21:05”；不合法时为空。
func bjStamp(rfc string) string {
	t, err := time.Parse(time.RFC3339, rfc)
	if err != nil {
		return ""
	}
	return t.In(ds.Shanghai).Format("01-02 15:04")
}

// bjDay 把 RFC3339 时间写成北京日期“12-20”；不合法时为空。
func bjDay(rfc string) string {
	t, err := time.Parse(time.RFC3339, rfc)
	if err != nil {
		return ""
	}
	return t.In(ds.Shanghai).Format("01-02")
}

// usCalendarItems 是事件日历（自选 + 持仓范围）里并进的自选美股财报：日期按北京日期（见 usCalendarDay），
// dateLabel 写美东日期；fromDate / toDate 是北京日期。插件没装或没有自选美股时返回空。
func (s *Server) usCalendarItems(ctx context.Context, fromDate, toDate string) ([]map[string]any, *job.EventCalendarCheck) {
	out := []map[string]any{}
	if s.us == nil || s.store == nil || !s.usInstalled() { // 插件卸载或停用后不显示库里的旧行（链接进不去美股页）
		return out, nil
	}
	watched, err := s.store.IntlWatched(ctx, store.SecUS)
	if err != nil {
		return out, &job.EventCalendarCheck{}
	}
	if len(watched) == 0 {
		return out, nil
	}
	codes := make([]string, 0, len(watched))
	for _, w := range watched {
		codes = append(codes, w.Code)
	}
	// 美东日期比北京日期早一天以内：查询区间向前放一天，再按北京日期裁剪。
	etFrom := fromDate
	if t, err := time.Parse(time.DateOnly, fromDate); err == nil {
		etFrom = t.AddDate(0, 0, -1).Format(time.DateOnly)
	}
	rows, err := s.store.IntlEarningsBetween(ctx, job.USMarketID, codes, etFrom, toDate)
	if err != nil {
		return out, &job.EventCalendarCheck{}
	}
	check := job.CheckUSEvents(ctx, s.store, codes)
	current := s.usProvides(ds.MarketCapEvents)
	check.Verified = check.Verified && current
	if len(rows) == 0 {
		return out, &check
	}
	infos := s.usInfos(ctx, codes)
	todayBJ := calendarDate(s.now().Unix())
	for _, e := range rows {
		day := usCalendarDay(e.Date, e.Timing)
		label := "美东 " + e.Date[5:]
		title := "财报 · 美东 " + e.Date[5:] + usTimingWord(e.Timing)
		if bj := usBeijingLabel(e.Date, e.Timing); bj != "" {
			title += "（" + bj + "）"
		}
		if e.DateEnd != "" {
			// 预估区间：日期列写整个区间；区间已开始、还没结束时排在今天（“今天以后”不把它滤掉）。
			label = "美东 " + e.Date[5:] + " 至 " + e.DateEnd[5:]
			title = "财报 · 预估在美东 " + e.Date[5:] + " 至 " + e.DateEnd[5:] + " 之间"
			if end := usCalendarDay(e.DateEnd, e.Timing); day < todayBJ && end >= todayBJ {
				day = todayBJ
			}
		}
		if day < fromDate || day > toDate {
			continue
		}
		if w := usEstimatedWord(e.Estimated); w != "" && e.DateEnd == "" { // 区间那句开头已经写了“预估”
			title += " · " + w
		}
		if !current {
			title += " · 上次取到（插件不再更新）"
		}
		out = append(out, map[string]any{"id": "us:" + e.Symbol + ":" + e.Date, "kind": store.SecUS, "code": e.Symbol, "name": infos[e.Symbol].Name,
			"type": usEarningsTypeCal, "title": title, "date": day, "dateLabel": label, "source": usSourceName(e.Source)})
	}
	return out, &check
}
