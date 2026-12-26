package web

import (
	"context"
	"fmt"
	"log"
	"math"
	"net/http"
	"sort"
	"sync"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/datasource/csindex"
	"market-thermometer/internal/job"
	"market-thermometer/internal/plugin/ext"
	"market-thermometer/internal/store"
)

type radarDef struct {
	Code  string
	Name  string
	Style string
	IsTR  bool
}

var radarIndices = []radarDef{
	{Code: "000300", Name: "沪深300", Style: "大盘核心"},
	{Code: "H00300", Name: "沪深300全收益", Style: "含分红再投", IsTR: true},
	{Code: "000905", Name: "中证500", Style: "中盘成长"},
	{Code: "000852", Name: "中证1000", Style: "小盘弹性"},
	{Code: "000922", Name: "中证红利", Style: "高股息防御"},
	{Code: "000688", Name: "科创50", Style: "硬科技成长"},
}

type radarPerfFetcher func(context.Context, string, time.Time, time.Time) ([]csindex.Row, error)
type radarPriceFetcher func(context.Context, string, time.Time, time.Time) (string, []ds.IndexDailyBar, error)

func (s *Server) fetchRadarPerf(ctx context.Context, client *http.Client, code string, from, to time.Time) ([]csindex.Row, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	// 只请求一次：雷达 8 秒就放弃，脱离调用方的重试会占住中证官网的请求闸门，挡住核心指标（V3）。
	return csindex.SharedPerfCache().FetchOnce(ctx, code, from, to, func(ctx context.Context) ([]csindex.Row, error) {
		if p := ext.Get("metric_source/csindex"); p != nil && !p.Status().Disabled {
			return ext.FetchCSIndexPerf(ctx, p, code, from, to)
		}
		return csindex.FetchPerf(ctx, client, code, from, to)
	})
}

type radarRow struct {
	Code       string   `json:"code"`
	Name       string   `json:"name"`
	Style      string   `json:"style"`
	IsTR       bool     `json:"isTR,omitempty"`
	Date       string   `json:"date"`
	Close      float64  `json:"close"`
	PE         *float64 `json:"pe"`
	PEDate     string   `json:"peDate,omitempty"`
	PEDegraded bool     `json:"peDegraded,omitempty"`
	ERP        *float64 `json:"erp"`       // 1/PE - 10Y国债，百分点形式如 5.8
	PEPct5Y    *float64 `json:"pePct5Y"`   // 近 5 年 PE 分位（0–100）
	PEPct10Y   *float64 `json:"pePct10Y"`  // 近 10 年 PE 分位（0–100）
	Ret20D     *float64 `json:"ret20d"`    // 近 20 交易日涨跌幅（小数）
	Ret60D     *float64 `json:"ret60d"`    // 近 60 交易日涨跌幅
	Ret250D    *float64 `json:"ret250d"`   // 近 250 交易日涨跌幅
	MA200Dist  *float64 `json:"ma200Dist"` // (Close/MA200 - 1)
	Tier       string   `json:"tier"`      // cheap / fair / expensive
	Error      string   `json:"error,omitempty"`
	// ETF：模拟盘里对应的场内 ETF（job.IndexETF，没有映射时省略），估值雷达表行多一个链接（v7-W3）。
	ETF     string `json:"etf,omitempty"`
	ETFName string `json:"etfName,omitempty"`
	// Watchable：看盘页能打开这只指数（有日线来源，ds.LookupStrategyIndex 认得）。不认得的点进去是半空页，前端不做成链接（v7-W3 评审第 4 条）。
	Watchable bool `json:"watchable,omitempty"`
}

type radarResp struct {
	AsOf      time.Time  `json:"asOf"`
	Expected  string     `json:"expected,omitempty"` // 点位应到的交易日；早于它的行，页面在点位旁写日期
	Stale     bool       `json:"stale"`
	BondY10   *float64   `json:"bondY10"`
	BondDate  string     `json:"bondDate,omitempty"`
	TRSpread1 *float64   `json:"trSpread1y,omitempty"`
	TRSpread5 *float64   `json:"trSpread5y,omitempty"`
	Items     []radarRow `json:"items"`
	// 写响应时按 Items 现算（见 writeRadar），缓存的快照不保存这个标志。
	store.Sufficiency
}

type radarState struct {
	mu       sync.Mutex
	snapshot *radarResp
	expires  time.Time
	cooldown time.Time
	refresh  *radarRefresh

	// 对应 ETF 的名称缓存（v7-W3 评审第 5 条）：名称几乎不变，查到一次就留着，不每次输出都查证券名。
	namesMu  sync.Mutex
	etfNames map[string]string
}

// etfName 先读缓存，没有再查；只缓存查到的名称（名称还在同步时下次再查）。
func (c *radarState) etfName(code string, lookup func(string) string) string {
	c.namesMu.Lock()
	name, ok := c.etfNames[code]
	c.namesMu.Unlock()
	if ok {
		return name
	}
	name = lookup(code)
	if name != "" {
		c.namesMu.Lock()
		if c.etfNames == nil {
			c.etfNames = map[string]string{}
		}
		c.etfNames[code] = name
		c.namesMu.Unlock()
	}
	return name
}

type radarRefresh struct {
	done chan struct{}
	resp radarResp
}

type radarUpdate struct {
	resp     radarResp
	ttl      time.Duration
	cooldown time.Duration
}

func (s *Server) radar(w http.ResponseWriter, r *http.Request) {
	primary, fallback := s.radarFetchers()
	s.serveRadar(w, r, primary, fallback)
}

func (s *Server) radarFetchers() (radarPerfFetcher, radarPriceFetcher) {
	client := &http.Client{Timeout: 8 * time.Second}
	primary := func(ctx context.Context, code string, from, to time.Time) ([]csindex.Row, error) {
		return s.fetchRadarPerf(ctx, client, code, from, to)
	}
	fallback := func(ctx context.Context, code string, from, to time.Time) (string, []ds.IndexDailyBar, error) {
		return ds.FetchIndexDailyFallback(ctx, code, false, from, to, s.now())
	}
	return primary, fallback
}

func (s *Server) warmRadar(ctx context.Context) error {
	now := s.now()
	cache := &s.radarState
	cache.mu.Lock()
	previous, refresh := cache.snapshot, cache.refresh
	started := refresh == nil
	if started {
		if now.Before(cache.cooldown) {
			cache.mu.Unlock()
			return fmt.Errorf("估值雷达处于上游失败冷却期")
		}
		refresh = &radarRefresh{done: make(chan struct{})}
		cache.refresh = refresh
	}
	cache.mu.Unlock()
	if started {
		primary, fallback := s.radarFetchers()
		s.refreshRadarSnapshot(ctx, refresh, previous, now, true, primary, fallback)
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-refresh.done:
		if countRadarItems(refresh.resp) == 0 {
			return fmt.Errorf("估值雷达暂无可用快照")
		}
		return nil
	}
}

func (s *Server) serveRadar(w http.ResponseWriter, r *http.Request, primary radarPerfFetcher, fallback radarPriceFetcher) {
	if r.Context().Err() != nil {
		return
	}
	// 对应 ETF 的名称（表里“名称 + 代码”）：先读雷达缓存，查到一次就留着。
	etfName := func(code string) string {
		return s.radarState.etfName(code, func(code string) string { return s.secName(r.Context(), store.SecFund, code) })
	}
	force := r.URL.Query().Get("refresh") == "1"
	now := s.now()
	expected := s.latestCNSession(r.Context(), now)
	write := func(resp radarResp) {
		resp.Expected = expected // 按请求时刻算：缓存的快照可能是前一天的
		writeRadar(w, resp, etfName)
	}
	cache := &s.radarState
	cache.mu.Lock()
	previous := cache.snapshot
	if now.Before(cache.cooldown) {
		cache.mu.Unlock()
		resp := missingRadar(now, "数据源暂不可用，稍后重试")
		if previous != nil {
			resp = *previous
			resp.Stale = true
		}
		write(resp)
		return
	}
	if !force && previous != nil && now.Before(cache.expires) {
		cache.mu.Unlock()
		write(*previous)
		return
	}
	refresh := cache.refresh
	started := refresh == nil
	if started {
		refresh = &radarRefresh{done: make(chan struct{})}
		cache.refresh = refresh
	}
	cache.mu.Unlock()
	if started {
		// 刷新会写库（UpsertPoints），登记到服务生命周期：关停时取消并在关库前等待。
		if !s.goBackground(func(ctx context.Context) {
			s.refreshRadarSnapshot(ctx, refresh, previous, now, force, primary, fallback)
		}) {
			// 正在关停：不再刷新，释放等待者。
			cache.mu.Lock()
			cache.refresh = nil
			cache.mu.Unlock()
			refresh.resp = missingRadar(now, "服务正在关停")
			if previous != nil {
				refresh.resp = *previous
				refresh.resp.Stale = true
			}
			close(refresh.done)
		}
	}
	if previous != nil && (!force || !started) {
		resp := *previous
		resp.Stale = true
		write(resp)
		return
	}
	select {
	case <-r.Context().Done():
	case <-refresh.done:
		write(refresh.resp)
	}
}

// latestCNSession 是 now 时已经收盘定稿的最近一个 A 股交易日；日历查不到时为空，不猜。
func (s *Server) latestCNSession(ctx context.Context, now time.Time) string {
	day, err := time.Parse(time.DateOnly, ds.LatestFinalDate(now))
	if err != nil {
		return ""
	}
	last, err := s.store.PrevTradingDay(ctx, day.AddDate(0, 0, 1).Format(time.DateOnly))
	if err != nil {
		return ""
	}
	return last
}

// writeRadar 输出估值雷达，并按当前条目给出 sufficient 标志与对应 ETF。
// 条目切片与缓存的快照共用底层数组，先复制再补 ETF，不改缓存。
func writeRadar(w http.ResponseWriter, resp radarResp, etfName func(string) string) {
	resp.Items = radarWithETF(resp.Items, etfName)
	resp.Sufficiency = radarSufficiency(resp.Items)
	writeJSON(w, http.StatusOK, resp)
}

// radarSufficiency：没有一个指数取到 PE 时估值雷达给不出结论；只缺部分指数时照常显示，缺的行各自带 error。
func radarSufficiency(items []radarRow) store.Sufficiency {
	withPE := 0
	for _, item := range items {
		if item.Error == "" && item.PE != nil {
			withPE++
		}
	}
	if withPE > 0 {
		return store.Enough()
	}
	return store.Lacking("%d 个宽基指数都没有取到市盈率（PE），估值分位与股债利差暂时算不出来；常见原因是中证官网未响应或指数行情尚未同步", len(items))
}

func (s *Server) refreshRadarSnapshot(ctx context.Context, refresh *radarRefresh, previous *radarResp, now time.Time, force bool, primary radarPerfFetcher, fallback radarPriceFetcher) {
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	update := s.loadRadarSnapshot(ctx, previous, now, force, primary, fallback)
	cache := &s.radarState
	finished := s.now()
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if update.ttl > 0 {
		cache.snapshot, cache.expires = &update.resp, finished.Add(update.ttl)
	}
	if update.cooldown > 0 {
		cache.cooldown = finished.Add(update.cooldown)
		cache.expires = cache.cooldown
	}
	refresh.resp = update.resp
	cache.refresh = nil
	close(refresh.done)
}

func (s *Server) loadRadarSnapshot(ctx context.Context, previous *radarResp, now time.Time, force bool, primary radarPerfFetcher, fallback radarPriceFetcher) radarUpdate {
	from := now.In(ds.Shanghai).AddDate(-10, 0, 0)
	to, _ := time.Parse(time.DateOnly, ds.LatestFinalDate(now))
	local := make([][]csindex.Row, len(radarIndices))
	if previous == nil {
		for i, def := range radarIndices {
			local[i] = s.readRadarRows(ctx, def, from, to)
		}
		if !force {
			resp := s.radarResponse(ctx, now, local)
			if countRadarItems(resp) > 0 {
				resp.Stale = true
				return radarUpdate{resp: resp, ttl: 30 * time.Second}
			}
		}
	}

	rows := make([][]csindex.Row, len(radarIndices))
	primaryOK := make([]bool, len(radarIndices))
	updated := make([]bool, len(radarIndices))
	var wg sync.WaitGroup
	for worker := range 2 {
		wg.Go(func() {
			for i := worker; i < len(radarIndices); i += 2 {
				def := radarIndices[i]
				rows[i], primaryOK[i], updated[i] = s.refreshRadarRows(ctx, def, from, to, local[i], primary, fallback)
			}
		})
	}
	wg.Wait()
	resp := s.radarResponse(ctx, now, rows)
	const retryDelay = 2 * time.Minute
	if countRadarItems(resp) == 0 {
		if previous != nil {
			resp = *previous
		}
		resp.Stale = true
		return radarUpdate{resp: resp, cooldown: retryDelay}
	}

	fetched := false
	ttl := time.Hour
	for i, fresh := range primaryOK {
		fetched = fetched || updated[i]
		if !fresh {
			resp.Stale = true
			ttl = 5 * time.Minute
		}
		if previous != nil && resp.Items[i].Error != "" && previous.Items[i].Error == "" {
			resp.Items[i] = previous.Items[i]
		}
	}
	if !fetched {
		if previous != nil {
			resp = *previous
			resp.Stale = true
			return radarUpdate{resp: resp, cooldown: retryDelay}
		}
		return radarUpdate{resp: resp, ttl: retryDelay, cooldown: retryDelay}
	}
	if previous != nil {
		if resp.TRSpread1 == nil {
			resp.TRSpread1 = previous.TRSpread1
		}
		if resp.TRSpread5 == nil {
			resp.TRSpread5 = previous.TRSpread5
		}
	}
	return radarUpdate{resp: resp, ttl: ttl}
}

func (s *Server) radarResponse(ctx context.Context, now time.Time, rows [][]csindex.Row) radarResp {
	resp := radarResp{AsOf: now, Items: make([]radarRow, len(radarIndices))}
	if pt, ok, err := s.store.LatestPoint(ctx, ds.CNBondY10); err == nil && ok {
		resp.BondY10, resp.BondDate = &pt.Value, pt.Date
	}
	for i, def := range radarIndices {
		resp.Items[i] = summarizeRadar(def, rows[i], resp.BondY10)
		if def.Code == "000300" {
			item := &resp.Items[i]
			latest := ds.LatestFinalDate(now)
			if item.Date == latest && item.PEDate != latest {
				if pt, degraded, err := s.store.LatestHS300PEForDisplay(ctx, latest); err == nil && degraded {
					item.PE, item.PEDate, item.PEDegraded = &pt.Value, pt.Date, true
					item.PEPct5Y, item.PEPct10Y, item.Tier, item.ERP = nil, nil, "", nil
					if resp.BondY10 != nil {
						erp := 100/pt.Value - *resp.BondY10
						item.ERP = &erp
					}
				}
			}
		}
	}
	resp.TRSpread1 = trSpread(rows[0], rows[1], 250, 1)
	resp.TRSpread5 = trSpread(rows[0], rows[1], 1250, 5)
	return resp
}

func missingRadar(now time.Time, message string) radarResp {
	resp := radarResp{AsOf: now, Stale: true, Items: make([]radarRow, len(radarIndices))}
	for i, def := range radarIndices {
		resp.Items[i] = radarRow{Code: def.Code, Name: def.Name, Style: def.Style, IsTR: def.IsTR, Error: message}
	}
	return resp
}

func countRadarItems(resp radarResp) int {
	n := 0
	for _, item := range resp.Items {
		if item.Error == "" {
			n++
		}
	}
	return n
}

func radarMetric(code, field string) ds.MetricID {
	return ds.MetricID("radar." + code + "." + field)
}

func (s *Server) persistRadarRows(ctx context.Context, code, source string, rows []csindex.Row) {
	for _, field := range []struct {
		name string
		pick func(csindex.Row) *float64
	}{
		{"close", func(row csindex.Row) *float64 { return row.Close }},
		{"pe", func(row csindex.Row) *float64 { return row.PE }},
	} {
		pts := csindex.Points(rows, field.pick)
		if _, err := s.store.UpsertPoints(ctx, radarMetric(code, field.name), source, pts, s.now()); err != nil {
			log.Printf("雷达缓存写入 %s.%s: %v", code, field.name, err)
		}
	}
}

func (s *Server) readRadarRows(ctx context.Context, def radarDef, from, to time.Time) []csindex.Row {
	read := func(metric ds.MetricID, source string) []ds.Point {
		pts, err := s.store.Series(ctx, metric, source, from.Format(time.DateOnly), to.Format(time.DateOnly))
		if err != nil && ctx.Err() == nil {
			log.Printf("雷达缓存读取 %s/%s: %v", metric, source, err)
		}
		return pts
	}
	var rows []csindex.Row
	merge := func(closes, pes []ds.Point) {
		points := make([]csindex.Row, 0, len(closes)+len(pes))
		for _, pt := range closes {
			points = append(points, csindex.Row{Date: pt.Date, Close: &pt.Value})
		}
		for _, pt := range pes {
			points = append(points, csindex.Row{Date: pt.Date, PE: &pt.Value})
		}
		rows = mergeRadarRows(rows, points)
	}
	if def.Code == "000300" || def.IsTR {
		metric := ds.CNHS300Close
		if def.IsTR {
			metric = ds.CNHS300TRClose
		}
		for _, src := range []string{ds.HS300TREstimatedSource, "eastmoney", "tdx", "tencent", "csindex"} {
			merge(read(metric, src), nil)
		}
		if !def.IsTR {
			merge(nil, read(ds.CNHS300PE, "csindex"))
		}
	}
	for _, src := range []string{"tdx", "tencent", "csindex"} {
		var pes []ds.Point
		if src == "csindex" {
			pes = read(radarMetric(def.Code, "pe"), src)
		}
		merge(read(radarMetric(def.Code, "close"), src), pes)
	}
	return rows
}

func (s *Server) refreshRadarRows(ctx context.Context, def radarDef, from, to time.Time, local []csindex.Row, primary radarPerfFetcher, fallback radarPriceFetcher) (rows []csindex.Row, primaryOK, updated bool) {
	if local == nil {
		local = s.readRadarRows(ctx, def, from, to)
	}
	rows, err := primary(ctx, def.Code, from, to)
	if err == nil {
		valid := make([]csindex.Row, 0, len(rows))
		for _, row := range rows {
			if _, err := time.Parse(time.DateOnly, row.Date); err == nil && row.Date >= from.Format(time.DateOnly) && row.Date <= to.Format(time.DateOnly) {
				valid = append(valid, row)
			}
		}
		s.persistRadarRows(ctx, def.Code, "csindex", valid)
		local = mergeRadarRows(local, valid)
		for _, row := range valid {
			if row.Close != nil && *row.Close > 0 {
				return local, true, true
			}
		}
	}
	if def.IsTR || ctx.Err() != nil {
		return local, false, false
	}
	priceFrom := from
	closes := csindex.Points(local, func(row csindex.Row) *float64 { return row.Close })
	if len(closes) >= 251 {
		last, _ := time.Parse(time.DateOnly, closes[len(closes)-1].Date)
		priceFrom = last.AddDate(0, 0, 1)
	}
	if priceFrom.After(to) {
		return local, false, false
	}
	priceCtx, cancel := context.WithTimeout(ctx, 7*time.Second)
	defer cancel()
	source, bars, err := fallback(priceCtx, def.Code, priceFrom, to)
	if err != nil || len(bars) == 0 {
		return local, false, false
	}
	prices := make([]csindex.Row, 0, len(bars))
	for _, bar := range bars {
		prices = append(prices, csindex.Row{Date: bar.Date, Close: &bar.Close})
	}
	s.persistRadarRows(ctx, def.Code, source, prices)
	// 同日中证收盘价优先，备用行情补齐尾部或缺失日期。
	return mergeRadarRows(prices, local), false, true
}

func mergeRadarRows(base, updates []csindex.Row) []csindex.Row {
	byDate := make(map[string]csindex.Row, len(base)+len(updates))
	for _, series := range [][]csindex.Row{base, updates} {
		for _, row := range series {
			merged := byDate[row.Date]
			merged.Date = row.Date
			if row.Close != nil && *row.Close > 0 {
				merged.Close = row.Close
			}
			if row.PE != nil && *row.PE > 0 {
				merged.PE = row.PE
			}
			if merged.Close != nil || merged.PE != nil {
				byDate[row.Date] = merged
			}
		}
	}
	rows := make([]csindex.Row, 0, len(byDate))
	for _, row := range byDate {
		rows = append(rows, row)
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Date < rows[j].Date })
	return rows
}

func summarizeRadar(d radarDef, rows []csindex.Row, bondY10 *float64) radarRow {
	out := radarRow{Code: d.Code, Name: d.Name, Style: d.Style, IsTR: d.IsTR}
	var closes []float64
	var pes []float64
	var lastDate string
	var lastPE float64
	for _, r := range rows {
		if r.Close != nil && *r.Close > 0 {
			closes = append(closes, *r.Close)
			lastDate = r.Date
		}
		if r.PE != nil && *r.PE > 0 {
			pes = append(pes, *r.PE)
			lastPE = *r.PE
			out.PEDate = r.Date
		}
	}
	if len(closes) == 0 {
		out.Error = "无行情数据"
		return out
	}
	n := len(closes)
	last := closes[n-1]
	out.Date, out.Close = lastDate, last

	retOf := func(back int) *float64 {
		if n <= back {
			return nil
		}
		v := last/closes[n-1-back] - 1
		return &v
	}
	out.Ret20D = retOf(20)
	out.Ret60D = retOf(60)
	out.Ret250D = retOf(250)
	if n >= 200 {
		sum := 0.0
		for _, c := range closes[n-200:] {
			sum += c
		}
		ma := sum / 200
		if ma > 0 {
			v := last/ma - 1
			out.MA200Dist = &v
		}
	}
	if lastPE > 0 {
		pe := lastPE
		out.PE = &pe
		if bondY10 != nil {
			erp := 100.0/pe - *bondY10
			out.ERP = &erp
		}
		if len(pes) >= 60 {
			p10 := pctRank(pes, lastPE)
			out.PEPct10Y = &p10
			if p10 <= 25 {
				out.Tier = "cheap"
			} else if p10 >= 75 {
				out.Tier = "expensive"
			} else {
				out.Tier = "fair"
			}
		}
		if len(pes) >= 250 {
			win := pes
			if len(win) > 1250 {
				win = win[len(win)-1250:]
			}
			p5 := pctRank(win, lastPE)
			out.PEPct5Y = &p5
		}
	}
	return out
}

func pctRank(xs []float64, cur float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	le := 0
	for _, x := range xs {
		if x <= cur {
			le++
		}
	}
	return math.Round(float64(le)/float64(len(xs))*1000) / 10
}

func trSpread(px, tr []csindex.Row, days int, years float64) *float64 {
	var pClose, tClose []float64
	for i, j := 0, 0; i < len(px) && j < len(tr); {
		switch {
		case px[i].Date < tr[j].Date:
			i++
		case px[i].Date > tr[j].Date:
			j++
		default:
			if px[i].Close != nil && tr[j].Close != nil {
				pClose = append(pClose, *px[i].Close)
				tClose = append(tClose, *tr[j].Close)
			}
			i++
			j++
		}
	}
	if len(pClose) <= days {
		return nil
	}
	pr := pClose[len(pClose)-1] / pClose[len(pClose)-1-days]
	trr := tClose[len(tClose)-1] / tClose[len(tClose)-1-days]
	if pr <= 0 || trr <= 0 {
		return nil
	}
	sp := math.Pow(trr, 1/years) - math.Pow(pr, 1/years)
	return &sp
}

// radarWithETF 返回补上对应 ETF、能否进看盘页的条目副本（全收益指数两样都没有）。
func radarWithETF(items []radarRow, etfName func(string) string) []radarRow {
	out := make([]radarRow, len(items))
	for i, item := range items {
		if !item.IsTR {
			_, item.Watchable = ds.LookupStrategyIndex(item.Code)
			item.ETF = job.IndexETF(item.Code)
			if item.ETF != "" && etfName != nil {
				item.ETFName = etfName(item.ETF)
			}
		}
		out[i] = item
	}
	return out
}
