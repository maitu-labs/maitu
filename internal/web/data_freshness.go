package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
)

type freshnessDomain struct {
	Key      string `json:"key"`
	Name     string `json:"name"`
	Latest   string `json:"latest"`
	Expected string `json:"expected"`
	Covered  int    `json:"covered"`
	Current  int    `json:"current"`
	Total    int    `json:"total"`
	Status   string `json:"status"`
	Detail   string `json:"detail,omitempty"`
	// Lagging 列出没有数据或落后的项（加密行情为“交易对 周期”），数据健康据此写明缺的是哪几项。
	Lagging []string `json:"lagging,omitempty"`
}

type freshnessSettings struct {
	PrewarmIndices     bool   `json:"prewarmIndices"`
	WeeklyFundamentals bool   `json:"weeklyFundamentals"`
	FirstBackfill      bool   `json:"firstBackfill"`
	FullStocksMode     string `json:"fullStocksMode"`
}

func (s *Server) getFreshnessSettings(ctx context.Context) (freshnessSettings, error) {
	a, err := s.store.Setting(ctx, job.SettingIndexPrewarm)
	if err != nil {
		return freshnessSettings{}, err
	}
	b, err := s.store.Setting(ctx, job.SettingWeeklyFundamentals)
	if err != nil {
		return freshnessSettings{}, err
	}
	first, err := s.store.Setting(ctx, job.SettingFirstBackfill)
	if err != nil {
		return freshnessSettings{}, err
	}
	mode, err := s.store.Setting(ctx, job.SettingFullStocksMode)
	if mode != job.FullStocksManual {
		mode = job.FullStocksDelayed
	}
	return freshnessSettings{PrewarmIndices: a != "off", WeeklyFundamentals: b != "off", FirstBackfill: first != "off", FullStocksMode: mode}, err
}

func (s *Server) dataFreshness(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	domains, err := s.loadFreshness(ctx, s.now())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "数据新鲜度读取失败")
		return
	}
	settings, err := s.getFreshnessSettings(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "数据维护设置读取失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"domains": domains, "settings": settings})
}

func (s *Server) saveFreshnessSettings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		PrewarmIndices     *bool   `json:"prewarmIndices"`
		WeeklyFundamentals *bool   `json:"weeklyFundamentals"`
		FirstBackfill      *bool   `json:"firstBackfill"`
		FullStocksMode     *string `json:"fullStocksMode"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&req); err != nil || (req.PrewarmIndices == nil && req.WeeklyFundamentals == nil && req.FirstBackfill == nil && req.FullStocksMode == nil) {
		writeErr(w, http.StatusBadRequest, "请指定数据维护开关")
		return
	}
	if req.FullStocksMode != nil && *req.FullStocksMode != job.FullStocksDelayed && *req.FullStocksMode != job.FullStocksManual {
		writeErr(w, http.StatusBadRequest, "全市场同步模式须为 delayed 或 manual")
		return
	}
	changes := map[string]any{}
	for _, field := range []struct {
		key   string
		value *bool
	}{
		{job.SettingIndexPrewarm, req.PrewarmIndices}, {job.SettingWeeklyFundamentals, req.WeeklyFundamentals},
		{job.SettingFirstBackfill, req.FirstBackfill},
	} {
		if field.value == nil {
			continue
		}
		value := "off"
		if *field.value {
			value = "on"
		}
		if err := s.store.SetSetting(r.Context(), field.key, value); err != nil {
			writeErr(w, http.StatusInternalServerError, "数据维护设置保存失败")
			return
		}
		changes[field.key] = *field.value
	}
	if req.FirstBackfill != nil {
		if err := job.ResetFirstBackfillFailures(r.Context(), s.store, "fundamentals", "global-indices"); err != nil {
			writeErr(w, http.StatusInternalServerError, "首次回填重试状态清理失败")
			return
		}
	}
	if req.FullStocksMode != nil {
		if err := s.store.SetSetting(r.Context(), job.SettingFullStocksMode, *req.FullStocksMode); err != nil {
			writeErr(w, http.StatusInternalServerError, "全市场同步模式保存失败")
			return
		}
		changes[job.SettingFullStocksMode] = *req.FullStocksMode
	}
	s.audit(r.Context(), "data.freshness.settings", "settings", changes)
	settings, err := s.getFreshnessSettings(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "数据维护设置读取失败")
		return
	}
	writeJSON(w, http.StatusOK, settings)
}

func (s *Server) startIndexWarmup(w http.ResponseWriter, r *http.Request) {
	scope := r.PathValue("scope")
	if scope != "cn-indices" && scope != "global-indices" {
		writeErr(w, http.StatusBadRequest, "未知的指数同步范围")
		return
	}
	if s.indexWarmup == nil {
		writeErr(w, http.StatusServiceUnavailable, "数据同步暂不可用")
		return
	}
	if scope == "global-indices" {
		if err := job.ResetFirstBackfillFailures(r.Context(), s.store, "global-indices"); err != nil {
			writeErr(w, http.StatusInternalServerError, "首次回填重试状态清理失败")
			return
		}
	}
	status, err := s.indexWarmup.Start(scope == "global-indices")
	if errors.Is(err, job.ErrBusy) {
		writeInternal(w, http.StatusConflict, err)
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "指数同步启动失败")
		return
	}
	writeJSON(w, http.StatusAccepted, status)
}

func (s *Server) loadFreshness(ctx context.Context, now time.Time) ([]freshnessDomain, error) {
	days, err := s.store.TradingCalendar(ctx, "", ds.LatestFinalDate(now))
	if err != nil {
		return nil, err
	}
	cal := job.HealthCalendar{TradingCalendar: days}
	expected := cal.Expected(now)
	prior := cal.Previous(expected)
	coverage, err := s.store.Coverage(ctx)
	if err != nil {
		return nil, err
	}
	last := map[ds.MetricID]string{}
	for _, item := range coverage {
		last[item.Metric] = max(last[item.Metric], item.Last)
	}
	core := freshnessDomain{Key: "core", Name: "大盘核心指标", Latest: last[ds.CNHS300Close], Expected: expected, Detail: "两融与市场流通市值按 T+1 口径检查。"}
	for role, metric := range market.CN.Roles {
		if role == market.RoleBreadth {
			continue
		}
		due := expected
		if role == market.RoleFloatMV || role == market.RoleMarginBuy {
			due = prior
		}
		core.countDate(last[metric], due)
	}
	stocks, err := s.store.FreshStockCoverage(ctx, expected)
	if err != nil {
		return nil, err
	}
	stock := freshnessDomain{Key: "stocks", Name: "全市场个股日线", Latest: stocks.Latest, Expected: expected,
		Covered: stocks.Covered, Current: stocks.Current, Total: stocks.Total}
	quarter := latestRequiredReport(now.In(ds.Shanghai))
	reports, err := s.store.FreshFundamentalCoverage(ctx, quarter)
	if err != nil {
		return nil, err
	}
	fundamental := freshnessDomain{Key: "fundamentals", Name: "财报与现金分红", Latest: reports.Report, Expected: quarter,
		Covered: reports.Covered, Current: reports.Current, Total: max(stocks.Total, reports.Covered), Detail: "财报按已过披露期限的报告期检查。"}
	if reports.Dividend != "" {
		fundamental.Detail += fmt.Sprintf(" 分红除权截至 %s。", reports.Dividend)
	}
	if reports.Dividend == "" {
		fundamental.Detail += " 暂无分红记录。"
	}
	s.appendBackfillFailure(ctx, &fundamental, "fundamentals")
	index, err := s.store.LatestIndexDates(ctx)
	if err != nil {
		return nil, err
	}
	index["000300"] = max(index["000300"], last[ds.CNHS300Close])
	cn := s.indexFreshness(ctx, now, index, false, expected)
	overseas := s.indexFreshness(ctx, now, index, true, "")
	s.appendBackfillFailure(ctx, &overseas, "global-indices")
	crypto, err := s.cryptoFreshness(ctx, now)
	if err != nil {
		return nil, err
	}
	domains := []freshnessDomain{core, stock, fundamental, cn, overseas, crypto}
	for i := range domains {
		domains[i].classify()
	}
	return domains, nil
}

// 数据健康和新鲜度共用逐项判断。各市场收盘日不同就不显示一个全组通用的应有日期。
func (s *Server) indexFreshness(ctx context.Context, now time.Time, dates map[string]string, global bool, cnDate string) freshnessDomain {
	f := freshnessDomain{Key: "cn-indices", Name: "境内宽基指数"}
	var due map[string]string
	if global {
		f.Key, f.Name = "global-indices", "海外与宏观指数"
		due = job.GlobalIndexDue(ctx, s.store, now, dates)
	}
	for _, def := range ds.StrategyIndices() {
		if (def.Global != nil) != global {
			continue
		}
		last, expected := dates[def.Code], cnDate
		if global {
			expected = due[def.Code]
		}
		if f.Total == 0 {
			f.Expected = expected
		} else if expected != f.Expected {
			f.Expected = ""
		}
		f.Latest = max(f.Latest, last)
		f.countDate(last, expected)
		switch {
		case last == "":
			f.Lagging = append(f.Lagging, def.Name+"（没有日线）")
		case last < expected && !global:
			f.Lagging = append(f.Lagging, def.Name+"（停在 "+last+"）")
		case last < expected:
			f.Lagging = append(f.Lagging, def.Name+"（停在 "+last+"，应有 "+expected+"）")
		}
	}
	if global && len(f.Lagging) > 0 {
		f.Detail = fmt.Sprintf("%d / %d 个指数已更新，待补 %s", f.Current, f.Total, strings.Join(f.Lagging, "、"))
	}
	return f
}

func (s *Server) appendBackfillFailure(ctx context.Context, domain *freshnessDomain, name string) {
	key := job.SettingFirstBackfill + "." + name + ".done.failures"
	value, err := s.store.Setting(ctx, key)
	if err != nil {
		return
	}
	failures, _ := strconv.Atoi(value)
	if failures >= 3 {
		domain.Detail += fmt.Sprintf(" 自动回填已暂停（连续失败 %d 次），点击“补齐数据”手动重试。", failures)
	}
}

func latestRequiredReport(now time.Time) string {
	quarterStart := time.Date(now.Year(), (now.Month()-1)/3*3+1, 1, 0, 0, 0, 0, now.Location())
	for i := range 3 {
		quarter := quarterStart.AddDate(0, -3*i, -1)
		lag := 1
		switch quarter.Month() {
		case time.June:
			lag = 2
		case time.December:
			lag = 4
		}
		endOfDisclosure := time.Date(quarter.Year(), quarter.Month()+time.Month(lag)+1, 1, 0, 0, 0, 0, now.Location())
		if !now.Before(endOfDisclosure) {
			return quarter.Format(time.DateOnly)
		}
	}
	return ""
}

func (m *freshnessDomain) countDate(latest, expected string) {
	m.Total++
	if latest != "" {
		m.Covered++
	}
	if latest != "" && latest >= expected {
		m.Current++
	}
}

func (m *freshnessDomain) classify() {
	if m.Status != "" {
		return
	}
	switch {
	case m.Covered == 0:
		m.Status = "missing"
	case m.Current == 0:
		m.Status = "lagging"
	case m.Current < m.Total:
		m.Status = "partial"
	default:
		m.Status = "fresh"
	}
}

// cryptoSyncGrace：下一根 K 线收盘后，要等下一轮同步（间隔见 CryptoSyncer.Every）才取得到，再给这一轮留出取数的时间。
// 超过“一个周期 + 同步间隔 + 这段时间”还没有新的一根才算停更；只按一个周期算的话，每到整点都会误报几分钟。
const cryptoSyncGrace = 5 * time.Minute

func (s *Server) cryptoFreshness(ctx context.Context, now time.Time) (freshnessDomain, error) {
	m := freshnessDomain{Key: "crypto", Name: "加密行情"}
	c := s.opt.Crypto
	if !c.Configured() {
		m.Status = "disabled"
		m.Detail = "加密行情数据源未启用。"
		return m, nil
	}
	if !s.opt.Modules.Crypto(ctx) {
		m.Status = "disabled"
		m.Detail = "加密行情模块没有打开，后台不采集；已有数据保留。"
		return m, nil
	}
	symbols, intervals, grace := c.Symbols(), c.Intervals(), c.Every()+cryptoSyncGrace
	venues := c.Venues()
	m.Total, m.Detail = len(symbols)*len(intervals), "按已配置交易对和归档周期统计。"
	rows, err := s.store.KlineCoverages(ctx)
	if err != nil {
		return m, err
	}
	// 其他数据域计算期间，后台可能又写入了一根已收盘的 K 线。
	// 只用读取后的时刻核实它已收盘，落后阈值仍相对本次检查的起点。
	readAt := s.now()
	latest := map[string]int64{}
	for _, item := range rows {
		if item.Market != "spot" {
			continue
		}
		if !slices.Contains(symbols, item.Symbol) || !slices.Contains(intervals, item.Interval) {
			continue
		}
		key := item.Symbol + "\x00" + item.Interval
		if len(venues) > 0 && !slices.Contains(venues, item.Venue) {
			continue
		}
		latest[key] = max(latest[key], item.Last)
	}
	for _, symbol := range symbols {
		for _, interval := range intervals {
			last, ok := latest[symbol+"\x00"+interval]
			if !ok {
				m.Lagging = append(m.Lagging, symbol+" "+interval+" 没有数据")
				continue
			}
			m.Covered++
			duration := ds.KlineIntervals[interval]
			closed := time.UnixMilli(last).Add(duration)
			at := closed.In(ds.Shanghai).Format("2006-01-02 15:04")
			m.Latest = max(m.Latest, at)
			if (!closed.After(now) || !closed.After(readAt)) && now.Sub(closed) <= max(duration+grace, 30*time.Minute) {
				m.Current++
			} else {
				m.Lagging = append(m.Lagging, symbol+" "+interval+" 停在 "+at)
			}
		}
	}
	return m, nil
}
