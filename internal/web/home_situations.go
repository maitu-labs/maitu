package web

import (
	"context"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/plugin/ext"
	"market-thermometer/internal/store"
)

// T2 首页“今天哪些股票有情况”：专题数据集（同花顺金融数据插件）的涨停 / 炸板 / 跌停池和连板高度，
// 与通达信盘中异动按股票合并去重，自选和持仓相关的排在前面。
// 没装或没配提供方插件、未授权、还没同步成功或当天一行都没有时只返回 {"available": false}，
// 前端照旧显示原来的“盘中异动”卡片（不出现提供方名称、空表或 0）。
// 涨停原因、异动原因是第三方文本：接口原样给出（已由宿主按 schema 截断、去控制字符），前端纯文本渲染；
// 署名文字由这里给出，前端不写死提供方名称。

const (
	situationsLimit   = 44 // 各类上限之和（自选和持仓另算），见 situationCaps
	situationsUnusual = 200
)

func (s *Server) registerDatasetRoutes(api *http.ServeMux) {
	api.HandleFunc("GET /api/home/situations", s.auth(s.homeSituations))
	api.HandleFunc("GET /api/securities/{kind}/{code}/situations", s.auth(s.securitySituations))
}

type situationTag struct {
	Kind string `json:"kind"` // up | break | down | unusual
	Text string `json:"text"` // 宿主合成的短标签（“涨停 09:31”“炸板 3 次”“异动 ×3”）
	Time string `json:"time,omitempty"`
}

type situationItem struct {
	Code       string         `json:"code"`
	Name       string         `json:"name"`
	Mine       bool           `json:"mine,omitempty"`
	Kind       string         `json:"kind"` // 最要紧的一类：up | break | down | unusual
	Tags       []situationTag `json:"tags"`
	BoardText  string         `json:"boardText,omitempty"`  // 几天几板（第三方文本）
	BoardCount *int64         `json:"boardCount,omitempty"` // 连板数
	SealAmount *float64       `json:"sealAmount,omitempty"` // 封单额（元）
	// T2b：封单峰值（元，数据源给了才有）；ST、未开板新股只在为真时给出（帮助判断这个涨停有没有参考价值）。
	MaxSealAmount *float64 `json:"maxSealAmount,omitempty"`
	ST            bool     `json:"st,omitempty"`
	IsNew         bool     `json:"isNew,omitempty"`
	ChangePct     *float64 `json:"changePct,omitempty"` // %
	Reason        string   `json:"reason,omitempty"`    // 涨停 / 跌停原因（第三方文本）
	Anomaly       string   `json:"anomaly,omitempty"`   // 异动原因（第三方文本）
	Unusual       string   `json:"unusual,omitempty"`   // 通达信异动白话（最新一条）
	Dir           int      `json:"dir,omitempty"`       // 异动方向：1 偏多、-1 偏空
	sortTime      string
}

type situationsSummary struct {
	LimitUp    *int `json:"limitUp,omitempty"`
	LimitBreak *int `json:"limitBreak,omitempty"`
	LimitDown  *int `json:"limitDown,omitempty"`
	MaxBoard   *int `json:"maxBoard,omitempty"`
	Unusual    *int `json:"unusual,omitempty"` // 合并进来的通达信异动股票数
	// T2b：涨停统计（数据源给了才有，缺的项不给，不补 0）。封板率优先用数据源给的，没有时用涨停数 ÷ 触及涨停家数。
	SealRate       *float64 `json:"sealRate,omitempty"`       // 0–1
	Promotion2     *float64 `json:"promotion2,omitempty"`     // 二板晋级率 0–1（首板 → 二板）
	Promotion3     *float64 `json:"promotion3,omitempty"`     // 三板晋级率
	Promotion4     *float64 `json:"promotion4,omitempty"`     // 四板晋级率
	Promotion5Plus *float64 `json:"promotion5Plus,omitempty"` // 五板及以上晋级率
}

type situationsResponse struct {
	Available   bool              `json:"available"`
	Pending     bool              `json:"pending,omitempty"` // 有插件但还没同步过：前端稍后再取一次（不显示任何东西）
	Day         string            `json:"day,omitempty"`
	Today       bool              `json:"today,omitempty"`
	AsOf        string            `json:"asOf,omitempty"` // 数据时间（北京时间 MM-DD HH:MM）
	Summary     situationsSummary `json:"summary"`
	MineCount   int               `json:"mineCount,omitempty"`
	Total       int               `json:"total,omitempty"`
	Items       []situationItem   `json:"items"`
	Attribution string            `json:"attribution,omitempty"`
	// Lagging：最近一次更新没取到（上游限流、504、超时），页面显示的是数据时间那一刻的结果。
	// T3 实测：上游连续 504 时首页卡停在旧数据上，只看“数据时间”察觉不到。
	Lagging bool `json:"lagging,omitempty"`
}

// datasetAttribution 是署名：同花顺金融数据插件用官方要求的写法，其他提供方写插件名。
func datasetAttribution(provider string) string {
	if provider == "ths-finance" {
		return "数据由同花顺金融数据 API 提供"
	}
	label := provider
	for _, ph := range ext.HealthSnapshot() {
		if ph.Manifest.Name == provider && ph.Manifest.Label != "" {
			label = ph.Manifest.Label
		}
	}
	return "数据由插件「" + label + "」提供"
}

func asOfText(ms int64, synced time.Time) string {
	t := synced
	if ms > 0 {
		t = time.UnixMilli(ms)
	}
	if t.IsZero() {
		return ""
	}
	return t.In(ds.Shanghai).Format("01-02 15:04")
}

func intPtr(n int) *int { return &n }

// homeSituations GET /api/home/situations
func (s *Server) homeSituations(w http.ResponseWriter, r *http.Request) {
	s.datasets.Wake()
	resp, err := s.loadSituations(r.Context())
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) loadSituations(ctx context.Context) (*situationsResponse, error) {
	off := &situationsResponse{Items: []situationItem{}}
	up, ok := s.datasets.DatasetAvailable(job.DatasetLimitUp)
	if !ok {
		off.Pending = s.datasets.Pending(job.DatasetLimitUp)
		return off, nil
	}
	day := up.Date
	resp := &situationsResponse{Day: day, Today: day == s.now().In(ds.Shanghai).Format(time.DateOnly), Items: []situationItem{}}
	kinds := []string{store.LimitKindUp}
	pools := map[string]bool{job.DatasetLimitUp: true}
	for id, kind := range map[string]string{job.DatasetLimitBreak: store.LimitKindBreak, job.DatasetLimitDown: store.LimitKindDown} {
		if st, ok := s.datasets.DatasetAvailable(id); ok && st.Date == day {
			kinds = append(kinds, kind)
			pools[id] = true
		}
	}
	rows, err := s.store.LimitPool(ctx, day, kinds...)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return off, nil // 当天一行都没有：不显示空卡
	}
	in := situationsInput{Rows: rows, Mine: s.mineStockCodes(ctx)}
	// 通达信盘中异动（同一交易日才合并）。
	if resp.Today && s.tdxMonitor != nil {
		if res := s.tdxMonitor.Unusual(ctx, situationsUnusual, in.Mine, false); res.Available && !res.Warming && res.Day == day {
			in.Unusual, in.UnusualOK = res.Items, true
		}
	}
	// 当日异动原因（第三方文本）。
	if st, ok := s.datasets.DatasetAvailable(job.DatasetAnomaly); ok && st.Date == day {
		if list, err := s.store.AnomaliesOn(ctx, day, nil); err == nil {
			in.Anomalies = list
		}
	}
	out := buildSituations(in)
	resp.Summary.LimitUp = intPtr(out.counts[store.LimitKindUp])
	if pools[job.DatasetLimitBreak] {
		resp.Summary.LimitBreak = intPtr(out.counts[store.LimitKindBreak])
	}
	if pools[job.DatasetLimitDown] {
		resp.Summary.LimitDown = intPtr(out.counts[store.LimitKindDown])
	}
	maxBoard := out.maxBoard
	if st, ok := s.datasets.DatasetAvailable(job.DatasetStats); ok && st.Date == day {
		if stats, ok, _ := s.store.LimitStatsOn(ctx, day); ok {
			if maxBoard == 0 && stats.MaxBoard != nil {
				maxBoard = int(*stats.MaxBoard)
			}
			applyLimitStats(&resp.Summary, stats)
		}
	}
	if maxBoard > 0 {
		resp.Summary.MaxBoard = intPtr(maxBoard)
	}
	if in.UnusualOK {
		resp.Summary.Unusual = intPtr(out.unusualOnly)
	}
	list := out.items
	var missing []store.Security
	for _, it := range list {
		if it.Name == "" {
			missing = append(missing, store.Security{Kind: store.SecStock, Code: it.Code})
		}
		if it.Mine {
			resp.MineCount++
		}
	}
	if len(missing) > 0 {
		names := s.secNames(ctx, missing)
		for i := range list {
			if list[i].Name == "" {
				list[i].Name = names[store.SecStock+":"+list[i].Code]
			}
		}
	}
	resp.Total = len(list)
	resp.Items = capSituations(list)
	resp.Available = true
	resp.AsOf = asOfText(up.AsOf, up.SyncedAt)
	resp.Attribution = datasetAttribution(up.Provider)
	resp.Lagging = s.situationsLagging(up)

	return resp, nil
}

// situationsLagging：卡片用到的数据集（涨停 / 炸板 / 跌停池、涨停统计、当日异动原因）里，有任何一个最近一次同步失败、
// 正在显示上次的结果。失败时同步器保留上次成功的状态并记下错误（见 job.DatasetSync.recordFailure）；
// 一轮里前面的成功、后面的失败时（T3 实测 09:54:59 那轮卡在炸板池），也要标出来。
func (s *Server) situationsLagging(up job.DatasetStatus) bool {
	if up.Error != "" {
		return true
	}
	for _, id := range []string{job.DatasetLimitBreak, job.DatasetLimitDown, job.DatasetStats, job.DatasetAnomaly} {
		if st, ok := s.datasets.DatasetAvailable(id); ok && st.Error != "" {
			return true
		}
	}
	return false
}

// applyLimitStats 把涨停统计里有值的项写进摘要（缺的不写）。
func applyLimitStats(sum *situationsSummary, st store.LimitStats) {
	valid := func(p *float64) *float64 {
		if p == nil || *p < 0 || *p > 1 {
			return nil
		}
		return p
	}
	sum.SealRate = valid(st.SealRate)
	if sum.SealRate == nil && st.LimitUp != nil && st.TouchedLimitUp != nil && *st.TouchedLimitUp > 0 && *st.LimitUp <= *st.TouchedLimitUp {
		r := float64(*st.LimitUp) / float64(*st.TouchedLimitUp)
		sum.SealRate = &r
	}
	sum.Promotion2, sum.Promotion3, sum.Promotion4, sum.Promotion5Plus = valid(st.Promotion2), valid(st.Promotion3), valid(st.Promotion4), valid(st.Promotion5Plus)
}

// situationsInput 是合并的原料：池子行、通达信异动（UnusualOK 为 false 时没有）、当日异动原因、自选与持仓。
type situationsInput struct {
	Rows      []store.LimitPoolRow
	Unusual   []job.UnusualItem
	UnusualOK bool
	Anomalies []store.Anomaly // 按时间倒序
	Mine      map[string]bool
}

type situationsBuilt struct {
	items       []situationItem // 已排序
	counts      map[string]int  // 各池行数
	maxBoard    int
	unusualOnly int // 只有异动、不在池子里的股票数
}

// buildSituations 按股票合并池子与通达信异动并排序（纯函数，单测覆盖）。
func buildSituations(in situationsInput) situationsBuilt {
	out := situationsBuilt{counts: map[string]int{}}
	items := map[string]*situationItem{}
	get := func(code, name string) *situationItem {
		it := items[code]
		if it == nil {
			it = &situationItem{Code: code, Name: name, Mine: in.Mine[code], Tags: []situationTag{}}
			items[code] = it
		}
		if it.Name == "" {
			it.Name = name
		}
		return it
	}
	for _, row := range in.Rows {
		out.counts[row.Kind]++
		it := get(row.Code, row.Name)
		tag := situationTag{Kind: row.Kind, Time: shortClock(row.FirstTime)}
		switch row.Kind {
		case store.LimitKindUp:
			tag.Text = "涨停"
			it.BoardText, it.BoardCount, it.SealAmount, it.MaxSealAmount = row.BoardText, row.BoardCount, row.SealAmount, row.MaxSealAmount
			if row.BoardCount != nil {
				out.maxBoard = max(out.maxBoard, int(*row.BoardCount))
			}
		case store.LimitKindBreak:
			tag.Text = "炸板"
			if row.OpenCount != nil && *row.OpenCount > 1 {
				tag.Text = "炸板 " + strconv.Itoa(int(*row.OpenCount)) + " 次"
			}
		case store.LimitKindDown:
			tag.Text = "跌停"
			if row.SealAmount != nil && it.SealAmount == nil {
				it.SealAmount = row.SealAmount
			}
		default:
			continue
		}
		if tag.Time != "" {
			tag.Text += " " + tag.Time
		}
		it.Tags = append(it.Tags, tag)
		if it.Reason == "" {
			it.Reason = row.Reason
		}
		if it.ChangePct == nil {
			it.ChangePct = row.ChangePct
		}
		it.ST = it.ST || row.IsST != nil && *row.IsST
		it.IsNew = it.IsNew || row.IsNew != nil && *row.IsNew
		it.sortTime = max(it.sortTime, row.FirstTime)
	}
	if in.UnusualOK {
		type agg struct {
			n      int
			latest job.UnusualItem
		}
		by := map[string]*agg{}
		var order []string
		for _, u := range in.Unusual {
			a := by[u.Code]
			if a == nil {
				a = &agg{latest: u}
				by[u.Code] = a
				order = append(order, u.Code)
			}
			a.n++
			if u.Time > a.latest.Time {
				a.latest = u
			}
		}
		for _, code := range order {
			a := by[code]
			if _, inPool := items[code]; !inPool {
				out.unusualOnly++
			}
			it := get(code, "")
			text := "异动"
			if a.n > 1 {
				text = "异动 ×" + strconv.Itoa(a.n)
			}
			it.Tags = append(it.Tags, situationTag{Kind: "unusual", Text: text, Time: shortClock(a.latest.Time)})
			it.Unusual = strings.TrimSpace(firstNonEmpty(a.latest.Text, a.latest.Desc))
			it.Dir = a.latest.Dir
			it.sortTime = max(it.sortTime, a.latest.Time)
		}
	}
	for _, a := range in.Anomalies { // 按时间倒序：每只取最新一条
		if it := items[a.Code]; it != nil && it.Anomaly == "" {
			it.Anomaly = a.Reason
		}
	}
	out.items = make([]situationItem, 0, len(items))
	for _, it := range items {
		it.Kind = situationKind(it.Tags)
		out.items = append(out.items, *it)
	}
	sortSituations(out.items)
	return out
}

// situationCaps 是接口每类最多返回的股票数（自选和持仓不限）：涨停多的日子里炸板、跌停和异动也能列出来。
var situationCaps = map[string]int{store.LimitKindUp: 20, store.LimitKindDown: 8, store.LimitKindBreak: 8, "unusual": 8}

// capSituations 按类别截断（保持原有顺序）。
func capSituations(list []situationItem) []situationItem {
	n := map[string]int{}
	out := make([]situationItem, 0, min(len(list), situationsLimit))
	for _, it := range list {
		if !it.Mine {
			if n[it.Kind] >= situationCaps[it.Kind] {
				continue
			}
			n[it.Kind]++
		}
		out = append(out, it)
	}
	return out
}

var situationRank = map[string]int{store.LimitKindUp: 0, store.LimitKindDown: 1, store.LimitKindBreak: 2, "unusual": 3}

func situationKind(tags []situationTag) string {
	kind := "unusual"
	for _, t := range tags {
		if situationRank[t.Kind] < situationRank[kind] {
			kind = t.Kind
		}
	}
	return kind
}

// sortSituations：自选和持仓在前；同组按类别（涨停 → 跌停 → 炸板 → 只有异动），涨停按连板数从高到低，其余按时间从新到旧。
func sortSituations(list []situationItem) {
	boards := func(it situationItem) int64 {
		if it.BoardCount == nil {
			return 0
		}
		return *it.BoardCount
	}
	sort.SliceStable(list, func(i, j int) bool {
		a, b := list[i], list[j]
		if a.Mine != b.Mine {
			return a.Mine
		}
		if ra, rb := situationRank[a.Kind], situationRank[b.Kind]; ra != rb {
			return ra < rb
		}
		if a.Kind == store.LimitKindUp && boards(a) != boards(b) {
			return boards(a) > boards(b)
		}
		if a.sortTime != b.sortTime {
			return a.sortTime > b.sortTime
		}
		return a.Code < b.Code
	})
}

// ---- 个股：近 30 天上过的池子与异动原因（看盘页“异动原因”与 K 线标记）----

type stockSituationDay struct {
	Date       string   `json:"date"`
	Kind       string   `json:"kind"` // up | break | down
	Text       string   `json:"text"` // 宿主合成的短标签
	BoardText  string   `json:"boardText,omitempty"`
	SealAmount *float64 `json:"sealAmount,omitempty"`
	Reason     string   `json:"reason,omitempty"` // 第三方文本
}

type stockSituationsResponse struct {
	Available   bool                `json:"available"`
	Code        string              `json:"code,omitempty"`
	Pools       []stockSituationDay `json:"pools"`
	Anomalies   []store.Anomaly     `json:"anomalies"`
	Attribution string              `json:"attribution,omitempty"`
	// Pending：后台正在补取这只股票近 30 天的异动原因，看盘页过几秒再取（次数有限）。
	Pending bool `json:"pending,omitempty"`
}

// securitySituations GET /api/securities/stock/{code}/situations
func (s *Server) securitySituations(w http.ResponseWriter, r *http.Request) {
	s.datasets.Wake()
	off := stockSituationsResponse{Pools: []stockSituationDay{}, Anomalies: []store.Anomaly{}}
	code := r.PathValue("code")
	if r.PathValue("kind") != store.SecStock || !validCode6(code) {
		writeJSON(w, http.StatusOK, off)
		return
	}
	resp, err := s.loadStockSituations(r.Context(), code, true)
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// loadStockSituations 读个股近 30 天的池子与异动原因；fetch 为 true 时（看盘页打开）在后台补取区间异动原因。
func (s *Server) loadStockSituations(ctx context.Context, code string, fetch bool) (stockSituationsResponse, error) {
	resp := stockSituationsResponse{Code: code, Pools: []stockSituationDay{}, Anomalies: []store.Anomaly{}}
	from := s.now().In(ds.Shanghai).AddDate(0, 0, -30).Format(time.DateOnly)
	provider := ""
	if up, ok := s.datasets.DatasetAvailable(job.DatasetLimitUp); ok {
		provider = up.Provider
		kinds := map[string]bool{store.LimitKindUp: true}
		for id, kind := range map[string]string{job.DatasetLimitBreak: store.LimitKindBreak, job.DatasetLimitDown: store.LimitKindDown} {
			if _, ok := s.datasets.DatasetAvailable(id); ok {
				kinds[kind] = true
			}
		}
		rows, err := s.store.LimitPoolForStock(ctx, code, from)
		if err != nil {
			return resp, err
		}
		for _, row := range rows {
			if !kinds[row.Kind] {
				continue
			}
			text := map[string]string{store.LimitKindUp: "涨停", store.LimitKindBreak: "炸板", store.LimitKindDown: "跌停"}[row.Kind]
			resp.Pools = append(resp.Pools, stockSituationDay{Date: row.Date, Kind: row.Kind, Text: text, BoardText: row.BoardText, SealAmount: row.SealAmount, Reason: row.Reason})
		}
	}
	if st, ok := s.datasets.DatasetAvailable(job.DatasetAnomaly); ok {
		provider = firstNonEmpty(provider, st.Provider)
		if fetch {
			resp.Pending = s.datasets.RequestStockHistory(code)
		}
		list, err := s.store.AnomaliesForStock(ctx, code, from, 30)
		if err != nil {
			return resp, err
		}
		resp.Anomalies = list
	}
	if len(resp.Pools) == 0 && len(resp.Anomalies) == 0 {
		return stockSituationsResponse{Pools: []stockSituationDay{}, Anomalies: []store.Anomaly{}, Pending: resp.Pending}, nil
	}
	resp.Available = true
	resp.Attribution = datasetAttribution(provider)
	return resp, nil
}

func validCode6(code string) bool {
	if len(code) != 6 {
		return false
	}
	for _, c := range code {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// stockSituationTexts 把个股的池子与异动原因写成外部文本行（第三方文本，只进 facts.Pack.External，
// 进模型前包不可信分隔块；不进事实文本与一句话摘要）。since 非空时只要这天及以后的；最多 max 行。
func (s *Server) stockSituationTexts(ctx context.Context, code, since string, max int) []string {
	res, err := s.loadStockSituations(ctx, code, false)
	if err != nil || !res.Available {
		return nil
	}
	var out []string
	for i := len(res.Pools) - 1; i >= 0 && len(out) < max; i-- { // 池子按日期升序，倒着取最近的
		p := res.Pools[i]
		if p.Date < since || p.Reason == "" && p.BoardText == "" {
			continue
		}
		line := p.Text + " " + p.Date
		if p.BoardText != "" {
			line += "（" + p.BoardText + "）"
		}
		if p.Reason != "" {
			line += "：" + p.Reason
		}
		out = append(out, clipRunes(line, 120))
	}
	for _, a := range res.Anomalies { // 已按日期倒序
		if len(out) >= max || a.Date < since {
			break
		}
		line := "异动原因 " + a.Date
		if a.Time != "" {
			line += " " + shortClock(a.Time)
		}
		out = append(out, clipRunes(line+"："+a.Reason, 120))
	}
	return out
}
