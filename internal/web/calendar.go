package web

import (
	"context"
	"encoding/csv"
	"fmt"
	"io"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/store"
)

func (s *Server) eventCalendar(w http.ResponseWriter, r *http.Request) {
	from, _ := strconv.ParseInt(r.URL.Query().Get("from"), 10, 64)
	to, _ := strconv.ParseInt(r.URL.Query().Get("to"), 10, 64)
	if from == 0 {
		from = s.now().AddDate(0, 0, -30).Unix()
	}
	if to == 0 {
		to = s.now().AddDate(0, 0, 90).Unix()
	}
	// codes=600519,510300：只看这些证券的公司事件（组合与模拟盘页的“持仓事件”），不含预测市场事件。
	only, scoped := calendarCodes(r.URL.Query().Get("codes"))
	if !scoped && r.URL.Query().Get("scope") == "market" {
		s.marketCalendar(w, r, to)
		return
	}
	items := []map[string]any{}
	if !scoped {
		events, err := s.store.PMEvents(r.Context(), store.PMEventQuery{From: from, To: to, Asc: true, Limit: 500})
		if err != nil {
			writeInternal(w, http.StatusInternalServerError, err)
			return
		}
		for _, event := range events {
			items = append(items, map[string]any{"id": event.ID, "title": event.Title, "series": event.Series, "slug": event.Slug, "start": event.Start.Format(time.RFC3339), "end": event.End.Format(time.RFC3339), "closed": event.Closed, "volume": event.Volume, "liquidity": event.Liquidity})
		}
	}
	codes := only
	checks := map[string]job.EventCalendarCheck{}
	if !scoped {
		// 自选、组合与模拟盘持仓（与“同步最新事件”的自选 + 持仓范围同口径）。
		codes = map[string]string{}
		if watch, hasWatch, watchErr := job.EventWatchScope(r.Context(), s.store); watchErr == nil {
			if hasWatch {
				checks["cn"] = job.CheckCNEvents(r.Context(), s.store, watch)
			}
			for code, kind := range watch {
				codes[kind+":"+code] = kind
			}
		} else {
			writeInternal(w, http.StatusInternalServerError, watchErr)
			return
		}
	}
	fromDate, toDate := calendarDate(from), calendarDate(to)
	var corporate []store.CorporateEvent
	if len(codes) > 0 { // 空 codes 对 CorporateEvents 表示全市场，空自选不能误计全市场命中。
		var err error
		if corporate, err = s.store.CorporateEvents(r.Context(), codes, fromDate, toDate); err != nil {
			writeInternal(w, http.StatusInternalServerError, err)
			return
		}
	}
	syncedAt, err := s.store.CorporateEventsUpdatedAt(r.Context())
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	cal, _ := s.store.TradingCalendar(r.Context(), calendarDate(s.now().AddDate(0, 0, -30).Unix()), toDate)
	eventSecs := make([]store.Security, 0, len(corporate))
	for _, event := range corporate {
		eventSecs = append(eventSecs, store.Security{Kind: event.Kind, Code: event.Code})
	}
	eventNames := s.secNames(r.Context(), eventSecs)
	for _, event := range corporate {
		items = append(items, map[string]any{"id": event.ID, "kind": event.Kind, "code": event.Code, "name": eventNames[event.Kind+":"+event.Code], "dateLabel": eventTradingLabel(cal, s.now(), event), "type": event.Type, "title": event.Title, "date": event.Date, "source": event.Source})
	}
	if !scoped {
		us, check := s.usCalendarItems(r.Context(), fromDate, toDate)
		if check != nil {
			checks["us"] = *check
		}
		items = append(items, us...)
	}
	writeJSON(w, http.StatusOK, map[string]any{"from": fromDate, "to": toDate, "source": "local/csv/eastmoney_events", "syncAvailable": s.opt.Events != nil, "syncedAt": syncedAt, "checks": checks, "fallback": "可点击「同步最新事件」联网拉取财报预约、业绩预告、解禁、增减持、回购与机构调研，也可导入 CSV（kind,code,type,date,title）", "items": items})
}

// 自选和持仓日历仅在完整覆盖时显示剩余交易日。缺失日历仍显示原日期。
func eventTradingLabel(cal store.TradingCalendar, now time.Time, event store.CorporateEvent) string {
	now = now.In(datasource.Shanghai)
	if (event.Type != "lockup" && event.Type != "appointment") || event.Source != store.CorporateEventSource || event.Date <= now.Format(time.DateOnly) {
		return ""
	}
	if event.Type == "appointment" {
		day, err := time.ParseInLocation(time.DateOnly, event.Date, datasource.Shanghai)
		if err != nil {
			return ""
		}
		if open, known := cal[event.Date]; day.Weekday() == time.Saturday || day.Weekday() == time.Sunday || known && !open {
			for range 30 {
				day = day.AddDate(0, 0, -1)
				if day.Weekday() == time.Saturday || day.Weekday() == time.Sunday {
					continue
				}
				open, known := cal[day.Format(time.DateOnly)]
				if !known {
					return ""
				}
				if open {
					return event.Date + " · 前一交易日 " + day.Format("01-02")
				}
			}
			return ""
		}
	}
	n := 0
	for d := now.AddDate(0, 0, 1); d.Format(time.DateOnly) <= event.Date; d = d.AddDate(0, 0, 1) {
		if d.Weekday() == time.Saturday || d.Weekday() == time.Sunday {
			continue
		}
		open, ok := cal[d.Format(time.DateOnly)]
		if !ok {
			return ""
		}
		if open {
			n++
		}
	}
	if n == 0 {
		return ""
	}
	return fmt.Sprintf("%s · %d 个交易日后", event.Date, n)
}

// marketCalendarLimit 是资讯页日历“全市场”范围一次最多返回的事件数（按日期从近到远截取）。
const marketCalendarLimit = 500

// marketCalendar 服务资讯页日历的“全市场”范围（v5 W7，scope=market）：全市场公司事件，不含预测市场事件，
// 从今天（北京时间）起到 to，按日期排序，最多 marketCalendarLimit 条；只读本地已同步的事件，不触发联网。
func (s *Server) marketCalendar(w http.ResponseWriter, r *http.Request, to int64) {
	fromDate, toDate := calendarDate(s.now().Unix()), calendarDate(to)
	corporate, err := s.store.CorporateEvents(r.Context(), nil, fromDate, toDate)
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	slices.SortStableFunc(corporate, func(a, b store.CorporateEvent) int {
		return strings.Compare(a.Date+"\x00"+a.Code, b.Date+"\x00"+b.Code)
	})
	truncated := len(corporate) > marketCalendarLimit
	if truncated {
		corporate = corporate[:marketCalendarLimit]
	}
	syncedAt, err := s.store.CorporateEventsUpdatedAt(r.Context())
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	secs := make([]store.Security, 0, len(corporate))
	for _, event := range corporate {
		secs = append(secs, store.Security{Kind: event.Kind, Code: event.Code})
	}
	names := s.secNames(r.Context(), secs)
	now := s.now()
	cal, _ := s.store.TradingCalendar(r.Context(), calendarDate(now.AddDate(0, 0, -30).Unix()), toDate)
	items := make([]map[string]any, 0, len(corporate))
	for _, event := range corporate {
		items = append(items, map[string]any{"id": event.ID, "kind": event.Kind, "code": event.Code, "name": names[event.Kind+":"+event.Code], "dateLabel": eventTradingLabel(cal, now, event), "type": event.Type, "title": event.Title, "date": event.Date, "source": event.Source})
	}
	writeJSON(w, http.StatusOK, map[string]any{"from": fromDate, "to": toDate, "scope": "market", "truncated": truncated, "limit": marketCalendarLimit, "source": "local/csv/eastmoney_events", "syncAvailable": s.opt.Events != nil, "syncedAt": syncedAt, "fallback": "", "items": items})
}

func (s *Server) importCorporateEvents(w http.ResponseWriter, r *http.Request) {
	reader := csv.NewReader(io.LimitReader(r.Body, 1<<20))
	var events []store.CorporateEvent
	for row := 0; ; row++ {
		fields, err := reader.Read()
		if err == io.EOF {
			break
		}
		if err != nil || len(fields) < 5 {
			writeErr(w, http.StatusBadRequest, "事件 CSV 格式应为 kind,code,type,date,title")
			return
		}
		if row == 0 && strings.EqualFold(strings.TrimSpace(fields[0]), "kind") {
			continue
		}
		event, parseErr := parseCorporateEventCSVRow(fields)
		if parseErr != nil {
			writeErr(w, http.StatusBadRequest, parseErr.Error())
			return
		}
		events = append(events, event)
	}
	imported, err := s.store.ImportCorporateEventsCount(r.Context(), events, s.now())
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"imported": imported})
}

func calendarDate(unix int64) string {
	return time.Unix(unix, 0).In(datasource.Shanghai).Format(time.DateOnly)
}

func parseCorporateEventCSVRow(fields []string) (store.CorporateEvent, error) {
	if len(fields) < 5 {
		return store.CorporateEvent{}, fmt.Errorf("事件 CSV 格式应为 kind,code,type,date,title")
	}
	kind, code, eventType, date := strings.TrimSpace(fields[0]), strings.TrimSpace(fields[1]), strings.TrimSpace(fields[2]), strings.TrimSpace(fields[3])
	if kind != store.SecStock && kind != store.SecFund {
		return store.CorporateEvent{}, fmt.Errorf("事件类别必须为 stock 或 fund")
	}
	if len(code) != 6 || strings.Trim(code, "0123456789") != "" || datasource.KindOf(code) != kind {
		return store.CorporateEvent{}, fmt.Errorf("证券代码必须是与类别匹配的 6 位数字")
	}
	if eventType == "" {
		return store.CorporateEvent{}, fmt.Errorf("事件类型不能为空")
	}
	if _, err := time.Parse(time.DateOnly, date); err != nil {
		return store.CorporateEvent{}, fmt.Errorf("事件日期应为 YYYY-MM-DD")
	}
	return store.CorporateEvent{Kind: kind, Code: code, Type: eventType, Date: date, Title: strings.TrimSpace(fields[4]), Source: "csv"}, nil
}

func (s *Server) industryAttribution(w http.ResponseWriter, r *http.Request) {
	items, asOf, err := s.store.SectorETFRadar(r.Context())
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	portfolioID, _ := strconv.ParseInt(r.URL.Query().Get("portfolio"), 10, 64)
	var portfolio *store.Portfolio
	if portfolioID > 0 {
		loaded, loadErr := s.store.Portfolio(r.Context(), portfolioID)
		if loadErr == nil {
			portfolio = &loaded
		}
	}
	holdings := []store.PortfolioItem(nil)
	if portfolio != nil {
		holdings = portfolio.Items
	}
	tdxBoards := s.tdxIndustryMap(r.Context(), holdings)
	tdxIndustry := make(map[string]string, len(tdxBoards))
	for code, b := range tdxBoards {
		tdxIndustry[code] = b.Name
	}
	stockRet20 := s.stockReturns20D(r.Context(), holdings)
	boardRet20 := s.boardReturns20D(r.Context(), tdxBoards)
	rows, benchmark := computeBrinson(items, holdings, tdxIndustry, stockRet20, boardRet20)
	byCode := make(map[string]store.SectorETFRow, len(items))
	for _, item := range items {
		byCode[item.Code] = item
	}
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		out = append(out, map[string]any{
			"category":              row.Category,
			"portfolioWeight":       row.PortfolioWeight,
			"benchmarkWeight":       row.BenchmarkWeight,
			"portfolioReturn":       row.PortfolioReturn,
			"benchmarkReturn":       row.BenchmarkReturn,
			"benchmarkReturnSource": row.BenchmarkReturnSource,
			"allocationEffect":      row.AllocationEffect,
			"selectionEffect":       row.SelectionEffect,
			"interactionEffect":     row.InteractionEffect,
			"activeContribution":    row.ActiveContribution,
		})
	}
	warnings := []string{}
	if portfolio != nil {
		total := 0.0
		for _, holding := range holdings {
			if holding.Weight > 0 {
				total += holding.Weight
			}
		}
		if warning := portfolioWeightWarning(total, holdings); warning != "" {
			warnings = append(warnings, warning)
		}
		for _, holding := range holdings {
			if holding.Kind == store.SecStock && holding.Weight > 0 {
				if _, source, _ := resolveHoldingIndustry(holding, tdxIndustry, byCode); source == "none" {
					warnings = append(warnings, "个股未映射行业，已计入其他")
					break
				}
			}
		}
		missing := []string{}
		for _, holding := range holdings {
			if holding.Kind == store.SecStock && holding.Weight > 0 {
				if _, ok := stockRet20[holding.Code]; !ok {
					missing = append(missing, holding.Code)
				}
			}
		}
		if len(missing) > 0 {
			warnings = append(warnings, "个股 "+strings.Join(missing, "、")+" 缺少本地 20 日收益，已按所属类别基准收益计算")
		}
		seenIndustry := map[string]bool{}
		for _, holding := range holdings {
			if holding.Kind != store.SecStock || holding.Weight <= 0 {
				continue
			}
			b, ok := tdxBoards[holding.Code]
			if !ok || seenIndustry[b.Name] {
				continue
			}
			seenIndustry[b.Name] = true
			if _, ok := boardRet20[b.Name]; !ok {
				warnings = append(warnings, "行业「"+b.Name+"」无有效成分收益，基准按整体基准收益计算")
			}
		}
	}
	holdingOut := make([]map[string]any, 0, len(holdings))
	holdingSecs := make([]store.Security, 0, len(holdings))
	for _, holding := range holdings {
		holdingSecs = append(holdingSecs, store.Security{Kind: holding.Kind, Code: holding.Code})
	}
	holdingNames := s.secNames(r.Context(), holdingSecs)
	for _, holding := range holdings {
		if holding.Weight <= 0 {
			continue
		}
		category, source, _ := resolveHoldingIndustry(holding, tdxIndustry, byCode)
		holdingOut = append(holdingOut, map[string]any{"code": holding.Code, "kind": holding.Kind, "name": holdingNames[holding.Kind+":"+holding.Code], "weight": holding.Weight, "industry": category, "industrySource": source})
	}
	payload := map[string]any{"asOf": asOf, "benchmark": benchmark, "benchmarkLabel": "行业 ETF 等权基准", "portfolio": portfolioID, "items": out, "holdings": holdingOut}
	if len(warnings) > 0 {
		payload["warning"] = strings.Join(warnings, "；")
	}
	writeJSON(w, http.StatusOK, payload)
}

func portfolioWeightWarning(total float64, holdings []store.PortfolioItem) string {
	if total == 0 && len(holdings) > 0 {
		return "组合总权重为 0，暂无可计算的归因"
	}
	return ""
}

// tdxIndustryMap 取持仓个股的 T1 主行业（TDX MAC board/board_member）；
// 查询失败降级为空 map，归因回退现有来源，不阻塞接口。
func (s *Server) tdxIndustryMap(ctx context.Context, holdings []store.PortfolioItem) map[string]store.Board {
	out := map[string]store.Board{}
	codes := make([]string, 0, len(holdings))
	for _, h := range holdings {
		if h.Kind == store.SecStock && h.Weight > 0 {
			codes = append(codes, h.Code)
		}
	}
	if len(codes) == 0 {
		return out
	}
	m, err := s.store.StockPrimaryIndustries(ctx, codes)
	if err != nil {
		log.Printf("industry: TDX 主行业查询失败，回退现有来源：%v", err)
		return out
	}
	for code, b := range m {
		out[code] = b
	}
	return out
}

// stockReturns20D 取持仓个股自身近 20 交易日复权收益（RT1，本地日线）；
// 查询失败降级为空 map，个股收益退回所属类别基准收益并在 warnings 说明，不阻塞接口。
func (s *Server) stockReturns20D(ctx context.Context, holdings []store.PortfolioItem) map[string]float64 {
	codes := make([]string, 0, len(holdings))
	for _, h := range holdings {
		if h.Kind == store.SecStock && h.Weight > 0 {
			codes = append(codes, h.Code)
		}
	}
	if len(codes) == 0 {
		return map[string]float64{}
	}
	m, err := s.store.StockReturns20D(ctx, codes)
	if err != nil {
		log.Printf("industry: 个股 20 日收益查询失败，回退类别基准收益：%v", err)
		return map[string]float64{}
	}
	return m
}

// boardReturns20D 取持仓涉及的 TDX 行业板块成分等权 20 日收益（RT1）。
// 只读持仓涉及的板块；单板块查询失败或有效成分不足 5 只时该行业缺席，
// 归因基准退回整体基准收益，不阻塞接口。
func (s *Server) boardReturns20D(ctx context.Context, tdxBoards map[string]store.Board) map[string]float64 {
	out := map[string]float64{}
	seen := map[string]bool{}
	for _, b := range tdxBoards {
		if seen[b.Code] {
			continue
		}
		seen[b.Code] = true
		ret, _, ok, err := s.store.BoardEqualWeightReturn20D(ctx, b.Code)
		if err != nil {
			log.Printf("industry: 板块 %s 成分收益查询失败，基准回退整体基准：%v", b.Code, err)
			continue
		}
		if ok {
			out[b.Name] = ret
		}
	}
	return out
}

// resolveHoldingIndustry 三级回退（T1）：个股优先 TDX MAC 主行业（tdx），
// 其次行业 ETF 雷达代码匹配（etf，原有来源），最后归入「其他」（none）。
// TDX 行业没有对应 ETF 收益序列，ret 返回 nil，调用方优先用个股自身 20 日收益，
// 缺数据时按类别基准收益计算。
func resolveHoldingIndustry(holding store.PortfolioItem, tdxIndustry map[string]string, byCode map[string]store.SectorETFRow) (category, source string, ret *float64) {
	if holding.Kind == store.SecStock {
		if name, ok := tdxIndustry[holding.Code]; ok && name != "" {
			return name, "tdx", nil
		}
	}
	if sector, ok := byCode[holding.Code]; ok {
		return sector.Category, "etf", sector.Ret20D
	}
	return "其他", "none", nil
}

type brinsonRow struct {
	Category              string
	PortfolioWeight       float64
	BenchmarkWeight       float64
	PortfolioReturn       float64
	BenchmarkReturn       float64
	BenchmarkReturnSource string // etf | tdx_members | benchmark（RT1：基准收益来源）
	AllocationEffect      float64
	SelectionEffect       float64
	InteractionEffect     float64
	ActiveContribution    float64
}

func computeBrinson(items []store.SectorETFRow, holdings []store.PortfolioItem, tdxIndustry map[string]string, stockRet20, boardRet20 map[string]float64) ([]brinsonRow, float64) {
	byCode := make(map[string]store.SectorETFRow, len(items))
	benchmarkWeight := map[string]float64{}
	benchmarkReturnSum := map[string]float64{}
	benchmarkCount := map[string]int{}
	categoryCount := map[string]int{}
	validItems := 0
	for _, item := range items {
		byCode[item.Code] = item
		categoryCount[item.Category]++
		if item.Ret20D == nil {
			continue
		}
		validItems++
		benchmarkReturnSum[item.Category] += *item.Ret20D
		benchmarkCount[item.Category]++
	}
	if len(items) > 0 {
		for category, count := range categoryCount {
			benchmarkWeight[category] = float64(count) / float64(len(items))
		}
	}
	benchmarkReturn := 0.0
	if validItems > 0 {
		// A category contributes with the count of all ETFs in that category,
		// while the category return itself uses only rows with a known return.
		var weightedSum float64
		var weightedCount int
		for category, count := range benchmarkCount {
			weightedSum += benchmarkReturnSum[category] / float64(count) * float64(categoryCount[category])
			weightedCount += categoryCount[category]
		}
		if weightedCount > 0 {
			benchmarkReturn = weightedSum / float64(weightedCount)
		}
	}
	benchmarkReturnByCategory := map[string]float64{}
	benchmarkReturnSource := map[string]string{}
	for category := range categoryCount {
		if count := benchmarkCount[category]; count > 0 {
			benchmarkReturnByCategory[category] = benchmarkReturnSum[category] / float64(count)
			benchmarkReturnSource[category] = "etf"
		} else {
			benchmarkReturnByCategory[category] = benchmarkReturn
			benchmarkReturnSource[category] = "benchmark"
		}
	}

	portfolioWeight := map[string]float64{}
	portfolioReturnSum := map[string]float64{}
	if len(holdings) == 0 {
		for category, weight := range benchmarkWeight {
			portfolioWeight[category] = weight
			portfolioReturnSum[category] = weight * benchmarkReturnByCategory[category]
		}
	} else {
		total := 0.0
		for _, holding := range holdings {
			if holding.Weight > 0 {
				total += holding.Weight
			}
		}
		if total > 0 {
			for _, holding := range holdings {
				if holding.Weight <= 0 {
					continue
				}
				weight := holding.Weight / total
				category, _, retPtr := resolveHoldingIndustry(holding, tdxIndustry, byCode)
				ret := benchmarkReturn
				if retPtr != nil {
					ret = *retPtr
				}
				if holding.Kind == store.SecStock {
					// RT1：个股持仓收益用自身近 20 交易日复权收益；缺数据时退回所属类别
					// 基准收益（TDX 行业为成分等权收益，无效或缺席时为整体基准收益）。
					if r, ok := stockRet20[holding.Code]; ok {
						ret = r
					} else if r, ok := boardRet20[category]; ok {
						ret = r
					} else {
						ret = benchmarkReturn
					}
				}
				portfolioWeight[category] += weight
				portfolioReturnSum[category] += weight * ret
			}
		} else {
			return nil, benchmarkReturn
		}
	}
	// RT1：基准权重为 0 的类别（TDX 行业、其他）不允许 br=0 默认值：
	// 有有效成分等权收益时用之（tdx_members），否则一律用整体基准收益（benchmark）。
	for category := range portfolioWeight {
		if _, ok := benchmarkReturnByCategory[category]; ok {
			continue
		}
		if r, ok := boardRet20[category]; ok {
			benchmarkReturnByCategory[category] = r
			benchmarkReturnSource[category] = "tdx_members"
		} else {
			benchmarkReturnByCategory[category] = benchmarkReturn
			benchmarkReturnSource[category] = "benchmark"
		}
	}
	categories := make(map[string]bool, len(benchmarkWeight)+len(portfolioWeight))
	for category := range benchmarkWeight {
		categories[category] = true
	}
	for category := range portfolioWeight {
		categories[category] = true
	}
	ordered := make([]string, 0, len(categories))
	for category := range categories {
		ordered = append(ordered, category)
	}
	slices.Sort(ordered)
	out := make([]brinsonRow, 0, len(ordered))
	for _, category := range ordered {
		pw, bw := portfolioWeight[category], benchmarkWeight[category]
		pr := 0.0
		if pw > 0 {
			pr = portfolioReturnSum[category] / pw
		}
		br := benchmarkReturnByCategory[category]
		brSource := benchmarkReturnSource[category]
		allocation := (pw - bw) * (br - benchmarkReturn)
		selection, interaction := 0.0, 0.0
		if pw > 0 {
			selection = bw * (pr - br)
			interaction = (pw - bw) * (pr - br)
		}
		out = append(out, brinsonRow{Category: category, PortfolioWeight: pw, BenchmarkWeight: bw, PortfolioReturn: pr, BenchmarkReturn: br, BenchmarkReturnSource: brSource, AllocationEffect: allocation, SelectionEffect: selection, InteractionEffect: interaction, ActiveContribution: allocation + selection + interaction})
	}
	return out, benchmarkReturn
}

func equalSectorWeight(count int) float64 {
	if count <= 0 {
		return 0
	}
	return 1 / float64(count)
}

// calendarCodes 解析 codes 查询参数（逗号分隔的 6 位代码，最多 200 个）。第二个返回值表示调用方是否限定了范围；
// 限定了但没有一个有效代码时返回空 map（结果为空），不会退化成“看全部”。
func calendarCodes(raw string) (map[string]string, bool) {
	if strings.TrimSpace(raw) == "" {
		return nil, false
	}
	out := map[string]string{}
	for _, code := range strings.Split(raw, ",") {
		code = strings.TrimSpace(code)
		kind := datasource.KindOf(code)
		if datasource.IsBeijingShare(code) {
			kind = datasource.KindStock
		}
		if kind == "" || len(out) >= 200 {
			continue
		}
		out[kind+":"+code] = kind
	}
	return out, true
}
