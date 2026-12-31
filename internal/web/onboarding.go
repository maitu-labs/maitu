package web

import (
	"context"
	"net/http"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"time"

	"market-thermometer/internal/config"
	"market-thermometer/internal/job"
	"market-thermometer/internal/store"
)

// v4 P14：上手清单（方案第 9 节①）与“新功能”已读版本（第 9 节④）。
//
// 7 项：加 1 只自选 → 看一只股票的分时和五档 → 读懂仓位建议 → 打开云图看一次 → 跑一个选股方案 → 设置通知阈值 → 配置 AI（可选）。
// 每项由真实行为自动打勾，不是点“完成”：
//   - 服务端能看到的（自选数量、告警与通知阈值、AI 配置）在 GET 时现算；
//   - 只发生在浏览器里的（看了一只股票、点开仓位建议的 ⓘ、打开云图、点了选股方案）由前端观察到后 PUT mark。
// 打过的勾只增不减（存 done 的时间），已有数据的实例部署后第一次打开也会出现清单，已完成项直接打勾。

const (
	onboardWatchlist = "watchlist"
	onboardQuote     = "quote"
	onboardPosition  = "position"
	onboardCloud     = "cloud"
	onboardScreener  = "screener"
	onboardNotify    = "notify"
	onboardAI        = "ai"

	onboardingWatchTarget = 1
)

// onboardingClientMarks 是只能由前端观察并上报的项；服务端现算的项不接受上报。
var onboardingClientMarks = map[string]bool{onboardQuote: true, onboardPosition: true, onboardCloud: true, onboardScreener: true}

// onboardingMu 串行化上手进度的读-改-写（GET 也可能写入首次时间与新打的勾）。
var onboardingMu sync.Mutex

var reWhatsNewID = regexp.MustCompile(`^[0-9A-Za-z._-]{1,32}$`)

// onboardingFacts 是服务端现算打勾用到的事实，原样返回给前端显示（例如“已有 8 只自选”）。
type onboardingFacts struct {
	WatchCount      int    `json:"watchCount"`
	SearchReady     bool   `json:"searchReady"`
	ScreenerPending bool   `json:"screenerPending"`
	ScreenerNote    string `json:"screenerNote,omitempty"`
	AlertCount      int    `json:"alertCount"`
	NotifyTuned     bool   `json:"notifyTuned"`
	AIConfigured    bool   `json:"aiConfigured"`
}

type onboardingView struct {
	store.Onboarding
	Facts onboardingFacts `json:"facts"`
	// Ready=false：首次初始化还在拉核心数据，首页显示初始化进度，清单等核心数据就绪后再出现。
	Ready bool `json:"ready"`
	// First=true：这是第一次读取清单（刚部署或全新实例）。
	First bool `json:"first,omitempty"`
}

// derivedOnboardingDone 按服务端事实判断哪些项已完成。
func derivedOnboardingDone(f onboardingFacts) []string {
	var out []string
	if f.WatchCount >= onboardingWatchTarget {
		out = append(out, onboardWatchlist)
	}
	if f.AlertCount > 0 || f.NotifyTuned {
		out = append(out, onboardNotify)
	}
	if f.AIConfigured {
		out = append(out, onboardAI)
	}
	return out
}

// notifyTuned：用户调过资讯通知阈值或开了机器人推送（与默认矩阵不同即算设置过）。
func notifyTuned(cfg *config.Config) bool {
	if cfg == nil {
		return false
	}
	if cfg.News.Push.Enabled {
		return true
	}
	return !reflect.DeepEqual(cfg.News.Notify.Normalized(), config.DefaultNewsNotify().Normalized())
}

// onboardingReady：首次初始化的前三个阶段（核心指标、证券名称、自选与核心 ETF）还没跑完时不出清单。
// 全市场日线等后台阶段要跑数小时，不等它们。
func onboardingReady(st job.InitStatus) bool {
	if st.State != job.InitRunning {
		return true
	}
	for _, p := range st.Phases {
		switch p.Key {
		case "core", "names", "watchlist":
			if p.State == job.PhasePending || p.State == job.PhaseRunning {
				return false
			}
		}
	}
	return true
}

func (s *Server) onboardingFacts(ctx context.Context) onboardingFacts {
	var f onboardingFacts
	f.SearchReady, _ = s.store.WatchSearchReady(ctx)
	if n, err := s.store.StockWatchCount(ctx); err == nil {
		f.WatchCount = n
	}
	if list, err := s.store.PriceAlerts(ctx, false); err == nil {
		f.AlertCount += len(list)
	}
	if list, err := s.store.CompositeAlerts(ctx); err == nil {
		f.AlertCount += len(list)
	}
	if cfg, err := s.currentConfig(ctx); err == nil {
		f.NotifyTuned = notifyTuned(cfg)
	}
	if s.ai != nil {
		f.AIConfigured = s.ai.Status().EffectiveConfigured
	}
	return f
}

// 初始化结束也可能是跳过或失败。先核实全市场日线或有效预备截面，再用阶段状态解释缺数。
func (s *Server) onboardingScreenerNote(ctx context.Context, status job.InitStatus) string {
	if day, err := s.store.FullMarketDay(ctx); err == nil && day != "" {
		return ""
	}
	day, err := s.store.PrepScreenerDay(ctx)
	if err != nil {
		return "暂时无法读取选股数据"
	}
	if day != "" {
		if day == s.latestScreenerDay(ctx) {
			return ""
		}
		return "预备数据已过期，需补齐全市场日线"
	}
	if mode, _ := s.store.Setting(ctx, job.SettingFullStocksMode); mode == job.FullStocksManual {
		return "请先手动同步全市场日线"
	}
	note := "等待选股数据"
	for _, p := range status.Phases {
		switch p.Key {
		case "stocks":
			if p.State == job.PhaseFailed {
				return "全市场日线同步失败，请到数据健康中心重试"
			}
			if p.State == job.PhaseSkipped {
				return "已跳过全市场日线，请检查个股数据源"
			}
		case "prep":
			if p.State == job.PhaseSkipped {
				note = "预备已跳过，等待全市场日线"
			} else if p.State == job.PhaseFailed {
				note = "预备失败，等待全市场日线"
			}
		}
	}
	return note
}

// loadOnboarding 读进度、补上首次时间与现算的勾，有变化时写回。调用方持有 onboardingMu。
func (s *Server) loadOnboarding(ctx context.Context) (onboardingView, error) {
	rec, ok, err := s.store.LoadOnboarding(ctx)
	if err != nil {
		return onboardingView{}, err
	}
	now := s.now()
	changed := !ok
	if rec.FirstSeenAt == "" {
		rec.FirstSeenAt = now.UTC().Format(time.RFC3339)
		changed = true
	}
	if rec.Done == nil {
		rec.Done = map[string]string{}
	}
	facts := s.onboardingFacts(ctx)
	for _, key := range derivedOnboardingDone(facts) {
		if rec.Done[key] == "" {
			rec.Done[key] = now.UTC().Format(time.RFC3339)
			changed = true
		}
	}
	if changed {
		if err := s.store.SaveOnboarding(ctx, rec, now); err != nil {
			return onboardingView{}, err
		}
	}
	var status job.InitStatus
	if s.opt.Init != nil {
		status = s.opt.Init.Snapshot(ctx)
	}
	facts.ScreenerNote = s.onboardingScreenerNote(ctx, status)
	facts.ScreenerPending = facts.ScreenerNote != ""
	return onboardingView{Onboarding: rec, Facts: facts, Ready: onboardingReady(status), First: !ok}, nil
}

func (s *Server) onboardingGet(w http.ResponseWriter, r *http.Request) {
	onboardingMu.Lock()
	defer onboardingMu.Unlock()
	view, err := s.loadOnboarding(r.Context())
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

// onboardingPut：上报前端观察到的完成项（mark），收起 / 隐藏清单，记录看过的“新功能”版本。
func (s *Server) onboardingPut(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Mark         []string `json:"mark"`
		Collapsed    *bool    `json:"collapsed"`
		Dismissed    *bool    `json:"dismissed"`
		WhatsNewSeen *string  `json:"whatsNewSeen"`
	}
	if !decodeJSON(w, r, &req, 4<<10) {
		return
	}
	if len(req.Mark) > len(onboardingClientMarks) {
		writeErr(w, http.StatusBadRequest, "上报的完成项过多")
		return
	}
	for _, key := range req.Mark {
		if !onboardingClientMarks[key] {
			writeErr(w, http.StatusBadRequest, "未知的上手清单项")
			return
		}
	}
	if req.WhatsNewSeen != nil && !reWhatsNewID.MatchString(*req.WhatsNewSeen) {
		writeErr(w, http.StatusBadRequest, "新功能版本号格式不对")
		return
	}
	onboardingMu.Lock()
	defer onboardingMu.Unlock()
	ctx := r.Context()
	view, err := s.loadOnboarding(ctx)
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	rec := view.Onboarding
	now := s.now()
	for _, key := range req.Mark {
		if rec.Done[key] == "" {
			rec.Done[key] = now.UTC().Format(time.RFC3339)
		}
	}
	if req.Collapsed != nil {
		rec.Collapsed = *req.Collapsed
	}
	if req.Dismissed != nil {
		rec.Dismissed = *req.Dismissed
		if !rec.Dismissed && req.Collapsed == nil {
			// 从 ? 帮助或 ⌘K 重新打开清单时一并展开首页的上手条。
			rec.Collapsed = false
		}
	}
	if req.WhatsNewSeen != nil {
		rec.WhatsNewSeen = *req.WhatsNewSeen
	}
	if err := s.store.SaveOnboarding(ctx, rec, now); err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	view.Onboarding = rec
	view.First = false
	writeJSON(w, http.StatusOK, view)
}

// ---- 粘贴代码批量加自选（自选为空时的下一步） ----

// pastedCode 是从粘贴文本里认出的一个代码；market 为空表示没写市场。
type pastedCode struct {
	Code   string
	Market string // sh / sz / bj / ""
	Token  string
	Line   int // 所在的行
}

var (
	rePastePrefixed = regexp.MustCompile(`^(?i)(sh|sz|bj|ss)(\d{6})$`)
	rePasteSuffixed = regexp.MustCompile(`^(\d{6})\.(?i)(sh|sz|bj|ss)$`)
	rePasteTDX      = regexp.MustCompile(`^([012])(\d{6})$`)
	rePastePlain    = regexp.MustCompile(`^\d{6}$`)
	rePasteSplit    = regexp.MustCompile(`[\s,，;；、|]+`)
	rePasteHan      = regexp.MustCompile(`\p{Han}`)
	// 自选导出的表头：整行只有这些词时不当成名称。
	rePasteHeader = regexp.MustCompile(`\S*(代码|名称)\S*|最新价?|现价|涨幅%?|涨跌幅?%?|成交[量额]|换手率?%?|市盈率?|所属行业|行业`)
)

// parsePastedCodes 从粘贴的文本里取证券代码，支持：
//   - 纯 6 位代码（600519）；
//   - 带市场前缀或后缀（SH600519、sz000001、600519.SH、600519.SS）——同花顺、东财等自选导出的常见写法；
//   - 通达信自选板块文件（.blk / .EBK）的 7 位写法：首位 1 沪、0 深、2 北（1600519）。
//
// 含汉字的词当作名称放进 names（L14 演练第 18 条：只写名称的一行也要认，认不出要说出来）；
// 表头、日期、价格等其它内容忽略；同一代码只保留第一次出现。
func parsePastedCodes(text string) (out []pastedCode, names []pastedName) {
	seen := map[string]bool{}
	for line, row := range strings.Split(text, "\n") {
		if strings.Contains(row, "代码") || strings.Contains(row, "名称") {
			row = rePasteHeader.ReplaceAllString(row, " ")
		}
		out, names = parsePastedRow(row, line, seen, out, names)
	}
	return out, names
}

// pastedName 是粘贴文本里的一个名称；Line 是它所在的行，Row 是整行文字（名称里带空格的，例如“万 科A”，要按整行查）。
type pastedName struct {
	Text, Row string
	Line      int
}

func parsePastedRow(row string, line int, seen map[string]bool, out []pastedCode, names []pastedName) ([]pastedCode, []pastedName) {
	for _, tok := range rePasteSplit.Split(row, -1) {
		tok = strings.Trim(tok, "\"'()（）[]【】<>《》")
		if tok == "" {
			continue
		}
		var code, market string
		if m := rePastePrefixed.FindStringSubmatch(tok); m != nil {
			code, market = m[2], strings.ToLower(m[1])
		} else if m := rePasteSuffixed.FindStringSubmatch(tok); m != nil {
			code, market = m[1], strings.ToLower(m[2])
		} else if m := rePasteTDX.FindStringSubmatch(tok); m != nil {
			code, market = m[2], map[string]string{"0": "sz", "1": "sh", "2": "bj"}[m[1]]
		} else if rePastePlain.MatchString(tok) {
			code = tok
		} else {
			if rePasteHan.MatchString(tok) {
				names = append(names, pastedName{Text: tok, Row: row, Line: line})
			}
			continue
		}
		if market == "ss" {
			market = "sh"
		}
		if seen[code] {
			continue
		}
		seen[code] = true
		out = append(out, pastedCode{Code: code, Market: market, Token: tok, Line: line})
	}
	return out, names
}

// codeMarket 按 A 股代码段判断交易所（股票与场内基金）：6/5/9 沪，0/1/2/3 深，4/8/92 北。
func codeMarket(code string) string {
	switch {
	case strings.HasPrefix(code, "92"), code[0] == '4', code[0] == '8':
		return "bj"
	case code[0] == '6', code[0] == '5', code[0] == '9':
		return "sh"
	default:
		return "sz"
	}
}

type watchPreviewItem struct {
	Kind    string `json:"kind"`
	Code    string `json:"code"`
	Name    string `json:"name"`
	Watched bool   `json:"watched,omitempty"`
}

type watchPreviewSkip struct {
	Token  string `json:"token"`
	Reason string `json:"reason"`
}

// onboardingWatchPreview：解析粘贴的代码并对照本地证券清单，返回能加入的证券（带名称）与认不出的代码。
// 只预览不写入；用户确认后前端调 POST /api/stocks/watch/bulk。
func (s *Server) onboardingWatchPreview(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Text string `json:"text"`
	}
	if !decodeJSON(w, r, &req, 64<<10) {
		return
	}
	codes, names := parsePastedCodes(req.Text)
	const maxItems = 100
	truncated := false
	if len(codes) > maxItems*2 {
		codes, truncated = codes[:maxItems*2], true
	}
	list := make([]string, len(codes))
	for i, c := range codes {
		list[i] = c.Code
	}
	ctx := r.Context()
	found, err := s.store.ListedSecurities(ctx, list)
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	watched := map[string]bool{}
	if cur, err := s.store.StockWatched(ctx); err == nil {
		for _, it := range cur {
			watched[it.Kind+":"+it.Code] = true
		}
	}
	items := []watchPreviewItem{}
	skipped := []watchPreviewSkip{}
	for _, c := range codes {
		sec, ok := found[c.Code]
		switch {
		case c.Market != "" && c.Market != codeMarket(c.Code):
			// 例如 SH000001 是上证指数，而 000001 在证券清单里是深市的平安银行：不能张冠李戴。
			skipped = append(skipped, watchPreviewSkip{Token: c.Token, Reason: "指数或其他市场的代码，暂不支持加自选"})
		case !ok:
			skipped = append(skipped, watchPreviewSkip{Token: c.Token, Reason: "本地证券清单里没有这个代码"})
		case sec.Delisted:
			skipped = append(skipped, watchPreviewSkip{Token: c.Token, Reason: "已退市"})
		case sec.Kind != store.SecStock && sec.Kind != store.SecFund:
			skipped = append(skipped, watchPreviewSkip{Token: c.Token, Reason: "暂不支持这类证券"})
		case len(items) >= maxItems:
			truncated = true
		default:
			items = append(items, watchPreviewItem{Kind: sec.Kind, Code: sec.Code, Name: sec.Name, Watched: watched[sec.Kind+":"+sec.Code]})
		}
	}
	// 名称：已经按代码认出来的那一行里，名称只是说明，不重复加；其余的按名称查，查不到就列进“没有加入”。
	added, lines := map[string]bool{}, map[int]bool{}
	for _, it := range items {
		added[it.Code] = true
	}
	for _, c := range codes {
		lines[c.Line] = true
	}
	if len(names) > maxItems*2 {
		names, truncated = names[:maxItems*2], true
	}
	texts := make([]string, 0, len(names)*2)
	for _, n := range names {
		texts = append(texts, n.Text, n.Row)
	}
	byName, err := s.store.ListedByName(ctx, texts)
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	for _, n := range names {
		match := byName[store.NormalizeSecurityName(n.Text)]
		if whole := byName[store.NormalizeSecurityName(n.Row)]; len(whole) == 1 {
			match = whole
		}
		switch {
		case len(match) == 1 && added[match[0].Code]:
		case len(match) == 1 && len(items) >= maxItems:
			truncated = true
		case len(match) == 1:
			sec := match[0]
			added[sec.Code] = true
			items = append(items, watchPreviewItem{Kind: sec.Kind, Code: sec.Code, Name: sec.Name, Watched: watched[sec.Kind+":"+sec.Code]})
		case lines[n.Line]:
		case len(match) > 1:
			skipped = append(skipped, watchPreviewSkip{Token: n.Text, Reason: "有几只同名的证券，请改用代码"})
		default:
			skipped = append(skipped, watchPreviewSkip{Token: n.Text, Reason: "没有叫这个名字的股票或场内基金，请核对名称或改用代码"})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "skipped": skipped, "truncated": truncated})
}
