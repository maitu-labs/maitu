package web

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"market-thermometer/internal/backtest"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/engine"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/perf"
	"market-thermometer/internal/store"
)

// signals：生效参数下的全部状态机事件 + 当前阶段。
func (s *Server) signals(w http.ResponseWriter, r *http.Request) {
	p, err := s.store.ActiveParams(r.Context(), s.now())
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	evs, err := s.store.Events(r.Context(), market.CN.ID, p.Version())
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	date, phase, err := s.store.LatestPhase(r.Context(), market.CN.ID, p.Version())
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"paramsVersion": p.Version(), "events": evs, "phase": phase, "phaseDate": date,
	})
}

// params：已保存的参数集 + 默认参数。
func (s *Server) params(w http.ResponseWriter, r *http.Request) {
	if _, err := s.store.ActiveParams(r.Context(), s.now()); err != nil { // 确保至少有默认参数集
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	sets, err := s.store.ListParams(r.Context())
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"sets": sets, "defaults": engine.DefaultParams(),
		"defaultsVersion": engine.DefaultParams().Version()})
}

// saveParams：保存参数集；activate=true 时设为生效并立即重算得分与信号。
func (s *Server) saveParams(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name     string        `json:"name"`
		Params   engine.Params `json:"params"`
		Activate bool          `json:"activate"`
	}
	req.Params = engine.DefaultParams()
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad request")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || len([]rune(req.Name)) > 40 {
		writeErr(w, http.StatusBadRequest, "参数集名称须为 1–40 个字符")
		return
	}
	if err := req.Params.Validate(); err != nil {
		writeInternal(w, http.StatusBadRequest, err)
		return
	}
	if err := s.store.SaveParams(r.Context(), req.Name, req.Params, req.Activate, s.now()); err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	out := map[string]any{"version": req.Params.Version()}
	if req.Activate {
		res, err := job.Score(r.Context(), s.store, s.hub, market.CN, s.now())
		if err != nil {
			writeInternal(w, http.StatusInternalServerError, fmt.Errorf("已保存，但重算失败：%w", err))
			return
		}
		out["events"], out["days"] = res.Events, res.Days
		s.invalidateModelHealth()
	}
	s.audit(r.Context(), "params.save", req.Params.Version(), map[string]any{"name": req.Name, "activate": req.Activate})
	writeJSON(w, http.StatusOK, out)
}

// deleteParams：删除指定的自定义参数风格模板（当前生效方案不可删）。
func (s *Server) deleteParams(w http.ResponseWriter, r *http.Request) {
	version := strings.TrimSpace(r.PathValue("version"))
	if version == "" {
		writeErr(w, http.StatusBadRequest, "缺少版本号")
		return
	}
	err := s.store.DeleteParams(r.Context(), version)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		writeErr(w, http.StatusNotFound, "方案不存在")
	case err != nil && strings.Contains(err.Error(), "不可删除"):
		writeInternal(w, http.StatusBadRequest, err)
	case err != nil:
		writeInternal(w, http.StatusInternalServerError, err)
	default:
		s.audit(r.Context(), "params.delete", version, nil)
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}
}

// backtestConfigRequest 是回测请求的 config 字段。ExecLag 用指针区分“未提供”（沿用 DefaultConfig 的 1，
// 下一交易日收盘成交）与显式传 0（信号日收盘成交）。外层字段优先于内嵌 backtest.Config 的同名字段。
type backtestConfigRequest struct {
	backtest.Config
	ExecLag *int `json:"execLag"`
}

// backtestRequest 解析回测请求：参数以生效参数为底合并（只提交改动的字段即可），区间设置可选。
func (s *Server) backtestRequest(w http.ResponseWriter, r *http.Request) (p, active engine.Params, cfg backtest.Config, ok bool) {
	active, err := s.store.ActiveParams(r.Context(), s.now())
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	p = active
	req := struct {
		Params *engine.Params         `json:"params"`
		Config *backtestConfigRequest `json:"config"`
	}{Params: &p}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad request")
		return
	}
	if err := p.Validate(); err != nil {
		writeInternal(w, http.StatusBadRequest, err)
		return
	}
	cfg = backtest.DefaultConfig()
	if req.Config != nil {
		cfg.From, cfg.To, cfg.Split = req.Config.From, req.Config.To, req.Config.Split
		if req.Config.ExecLag != nil {
			cfg.ExecLag = *req.Config.ExecLag
		}
		cfg.RiskFree = req.Config.RiskFree
		cfg.CashYield = req.Config.CashYield
		cfg.CashRate = req.Config.CashRate
		cfg.Benchmark = req.Config.Benchmark
		if cfg.CashYield == "" {
			cfg.CashYield = "none"
		}
		if cfg.Benchmark == "" {
			cfg.Benchmark = "price"
		}
		if cfg.CashYield != "none" && cfg.CashYield != "fixed" && cfg.CashYield != "bond10y" {
			writeErr(w, http.StatusBadRequest, "现金收益须为 none、fixed 或 bond10y")
			return
		}
		if cfg.CashRate < 0 || cfg.CashRate > 0.2 {
			writeErr(w, http.StatusBadRequest, "现金年化收益率须在 0–20% 之间")
			return
		}
		if cfg.Benchmark != "price" && cfg.Benchmark != "total_return" {
			writeErr(w, http.StatusBadRequest, "基准须为 price 或 total_return")
			return
		}
		if !perf.ValidRiskFree(cfg.RiskFree) {
			writeErr(w, http.StatusBadRequest, "无风险利率须为固定 2% 或本地十年期国债")
			return
		}
		if cfg.RiskFree == perf.RiskFreeBond {
			cfg.BondYields, err = job.LoadBondRiskFree(r.Context(), s.store, s.hub)
			if err != nil {
				writeErr(w, http.StatusInternalServerError, "读取本地国债收益率失败")
				return
			}
		}
		if cfg.CashYield == "bond10y" {
			cfg.CashBonds, err = job.LoadBondRiskFree(r.Context(), s.store, s.hub)
			if err != nil {
				writeErr(w, http.StatusInternalServerError, "读取本地国债收益率失败")
				return
			}
		}
		if cfg.ExecLag < 0 || cfg.ExecLag > 1 {
			writeErr(w, http.StatusBadRequest, "执行延迟仅支持 0 或 1 个交易日")
			return
		}
		if req.Config.CostBps > 0 {
			cfg.CostBps = min(req.Config.CostBps, 200)
		}
		if _, err := time.Parse("2006-01-02", cfg.From); err != nil {
			writeErr(w, http.StatusBadRequest, "回测起点日期格式应为 YYYY-MM-DD")
			return
		}
	}
	cfg.Position = p.Position
	// 参数用到市场广度、长历史又没就绪：温度历史里一天广度都没有，回测、稳健性、消融都不给（见 job.LoadDaysHistory）。
	if err := job.BreadthHistoryPending(r.Context(), s.store, p); err != nil {
		writeErr(w, http.StatusConflict, "这套参数用到了市场广度。"+err.Error())
		return p, active, cfg, false
	}
	return p, active, cfg, true
}

// runBacktest：用请求中的参数（缺省为生效参数）在内存中重算并回测，不写库。
func (s *Server) runBacktest(w http.ResponseWriter, r *http.Request) {
	p, active, cfg, ok := s.backtestRequest(w, r)
	if !ok {
		return
	}
	start := time.Now()
	days, _, err := job.LoadDaysHistory(r.Context(), s.store, s.hub, market.CN, p)
	if err != nil {
		if job.IsHistoryPending(err) {
			writeErr(w, http.StatusConflict, "这套参数用到了市场广度。"+err.Error())
			return
		}
		if strings.Contains(err.Error(), "尚未同步") {
			empty := backtest.Run(nil, nil, cfg)
			sufficiency := backtestSufficiency(empty.Days, 0)
			writeJSON(w, http.StatusOK, map[string]any{
				"paramsVersion": p.Version(), "activeVersion": active.Version(), "params": p,
				"elapsedMs": time.Since(start).Milliseconds(), "result": empty,
				"sufficient": sufficiency.Sufficient, "reason": sufficiency.Reason,
			})
			return
		}
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	_, events := engine.RunSignals(days, p.SignalRules())
	res := backtest.Run(days, events, cfg)
	if cfg.Benchmark == "total_return" {
		coverage, coverageErr := s.store.Coverage(r.Context())
		if points, _, err := job.LoadMetricRange(r.Context(), s.store, ds.CNHS300TRClose, s.hub.Route(ds.CNHS300TRClose), coverage, res.From, res.To); coverageErr == nil && err == nil {
			res.Benchmark, res.BenchmarkName = alignBenchmark(res.Dates, points)
		}
	}
	sufficiency := backtestSufficiency(res.Days, countTiered(days, res.From, res.To))
	writeJSON(w, http.StatusOK, map[string]any{
		"paramsVersion": p.Version(), "activeVersion": active.Version(), "params": p,
		"elapsedMs": time.Since(start).Milliseconds(), "result": res,
		"breakdown":  backtestBreakdowns(res), // v4 P12：按年收益与贡献最大的调仓（结论卡下的规则拆解）
		"sufficient": sufficiency.Sufficient, "reason": sufficiency.Reason,
	})
}

// backtestMinDays：少于约一年的交易日，年化收益、回撤与夏普都只是噪声。
const backtestMinDays = 250

// countTiered 统计回测区间内估值档已知的交易日数（缺 PE 时估值档为空）。
func countTiered(days []engine.Day, from, to string) int {
	n := 0
	for _, d := range days {
		if d.Date >= from && d.Date <= to && d.Tier != "" {
			n++
		}
	}
	return n
}

// backtestSufficiency 判断温度计回测区间的样本是否足够得出结论（方案 11.4）。
// tiered 是区间内估值档已知的天数：一天都没有时，估值底仓与纯估值基线全是 0，不能当结论。
func backtestSufficiency(days, tiered int) store.Sufficiency {
	switch {
	case days >= backtestMinDays && tiered > 0:
		return store.Enough()
	case days >= backtestMinDays:
		return store.Lacking("所选区间缺沪深300 市盈率（PE），估值档全部未知：估值底仓、估值基线和温度计信号持仓都算不出来，显示的 0%% 不是真实结果")
	case days == 0:
		return store.Lacking("所选区间没有可回测的温度数据：核心指数与市场指标尚未同步")
	default:
		return store.Lacking("所选区间只有 %d 个交易日的温度数据，至少需要 %d 个（约 1 年）才能得出可靠的收益与回撤统计", days, backtestMinDays)
	}
}

func alignBenchmark(dates []string, points []ds.Point) ([]float64, string) {
	values := make(map[string]float64, len(points))
	for _, point := range points {
		if point.Value > 0 {
			values[point.Date] = point.Value
		}
	}
	base := 0.0
	for _, date := range dates {
		if values[date] > 0 {
			base = values[date]
			break
		}
	}
	if base == 0 {
		return nil, ""
	}
	benchmark := make([]float64, len(dates))
	for i, date := range dates {
		if values[date] > 0 {
			benchmark[i] = values[date] / base
		}
	}
	if slices.Contains(benchmark, 0) {
		return nil, ""
	}
	return benchmark, "沪深300全收益"
}

// robustRow 是一个扰动变体的结果。
type robustRow struct {
	backtest.Variant
	Outcome *backtest.Outcome `json:"outcome,omitempty"`
}

// runRobust：稳健性检验。以请求参数为基准，逐组做 ±20% 单参数扰动，并按自然年分段统计；只展示，不挑选参数、不写库。
func (s *Server) runRobust(w http.ResponseWriter, r *http.Request) {
	p, _, cfg, ok := s.backtestRequest(w, r)
	if !ok {
		return
	}
	start := time.Now()
	ctx := r.Context()
	cache := map[string][]engine.Day{} // 只改信号 / 仓位参数的变体复用同一份打分结果
	load := func(q engine.Params) ([]engine.Day, error) {
		k := q
		k.Signal, k.Position = engine.SignalParams{}, engine.PositionParams{}
		if d, ok := cache[k.Version()]; ok {
			return d, nil
		}
		d, _, err := job.LoadDaysHistory(ctx, s.store, s.hub, market.CN, q)
		if err == nil {
			cache[k.Version()] = d
		}
		return d, err
	}
	var runErr error
	run := func(q engine.Params) backtest.Outcome {
		days, err := load(q)
		if err != nil {
			runErr = err
			return backtest.Outcome{Error: err.Error()}
		}
		_, events := engine.RunSignals(days, q.SignalRules())
		c := cfg
		c.Position = q.Position
		return backtest.Summarize(backtest.Run(days, events, c))
	}
	base := run(p)
	if base.Error != "" {
		if runErr == nil {
			runErr = errors.New(base.Error)
		}
		writeInternal(w, http.StatusInternalServerError, runErr)
		return
	}
	var rows []robustRow
	for _, v := range backtest.Perturb(p) {
		row := robustRow{Variant: v}
		if v.Skip == "" {
			o := run(v.Params)
			row.Outcome = &o
		}
		rows = append(rows, row)
	}
	days, _ := load(p)
	_, events := engine.RunSignals(days, p.SignalRules())
	writeJSON(w, http.StatusOK, map[string]any{
		"paramsVersion": p.Version(), "ratio": backtest.PerturbRatio, "from": cfg.From,
		"base": base, "rows": rows, "years": backtest.Years(days, events, cfg),
		"elapsedMs": time.Since(start).Milliseconds(),
	})
}

// runAblation：维度与规则开关消融诊断（全区间 / 样本内 / 样本外），定位各维度真实贡献与失效因子。
func (s *Server) runAblation(w http.ResponseWriter, r *http.Request) {
	p, _, cfg, ok := s.backtestRequest(w, r)
	if !ok {
		return
	}
	start := time.Now()
	ctx := r.Context()
	cases := backtest.AblationCases(p)
	rows := make([]backtest.AblationRow, 0, len(cases))
	for _, cs := range cases {
		if err := cs.Params.Validate(); err != nil {
			continue
		}
		days, _, err := job.LoadDaysHistory(ctx, s.store, s.hub, market.CN, cs.Params)
		if err != nil {
			continue
		}
		_, events := engine.RunSignals(days, cs.Params.SignalRules())
		cAll := cfg
		cAll.Position = cs.Params.Position
		cIn := cAll
		cIn.To = cfg.Split
		cOut := cAll
		cOut.From = cfg.Split
		rows = append(rows, backtest.AblationRow{
			Key:    cs.Key,
			Label:  cs.Label,
			Desc:   cs.Desc,
			Params: cs.Params,
			All:    backtest.SummarizeAblation(backtest.Run(days, events, cAll)),
			In:     backtest.SummarizeAblation(backtest.Run(days, events, cIn)),
			Out:    backtest.SummarizeAblation(backtest.Run(days, events, cOut)),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"from":      cfg.From,
		"split":     cfg.Split,
		"costBps":   cfg.CostBps,
		"execLag":   cfg.ExecLag,
		"rows":      rows,
		"elapsedMs": time.Since(start).Milliseconds(),
	})
}
