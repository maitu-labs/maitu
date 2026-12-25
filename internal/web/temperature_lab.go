package web

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"sort"
	"strings"
	"time"

	"market-thermometer/internal/backtest"
	"market-thermometer/internal/engine"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
)

// temperatureLabRequest 描述温度计专用参数网格。网格只在内存中运行，结果不会改变生效参数。
type temperatureLabRequest struct {
	From        string             `json:"from"`
	To          string             `json:"to"`
	TrainMonths int                `json:"trainMonths"`
	TestMonths  int                `json:"testMonths"`
	StepMonths  int                `json:"stepMonths"`
	CostBps     float64            `json:"costBps"`
	ExecLag     int                `json:"execLag"`
	Grid        temperatureLabGrid `json:"grid"`
}

type temperatureLabGrid struct {
	BaseCheap      []float64 `json:"baseCheap"`
	BaseFair       []float64 `json:"baseFair"`
	BaseExpensive  []float64 `json:"baseExpensive"`
	Step           []float64 `json:"step"`
	CheapBelow     []float64 `json:"cheapBelow"`
	ExpensiveAbove []float64 `json:"expensiveAbove"`
	EMASpan        []int     `json:"emaSpan"`
	Smoothing      []string  `json:"smoothing"`
}

type temperatureLabCandidate struct {
	Params             engine.Params   `json:"params"`
	Version            string          `json:"version"`
	TrainSharpe        float64         `json:"trainSharpe"`
	TrainReturn        float64         `json:"trainReturn"`
	OutSharpe          float64         `json:"outSharpe"`
	OutReturn          float64         `json:"outReturn"`
	OutDrawdown        float64         `json:"outDrawdown"`
	StabilityPenalty   float64         `json:"stabilityPenalty"`
	Score              float64         `json:"score"`
	Windows            int             `json:"windows"`
	EquivalentCount    int             `json:"equivalentCount,omitempty"`
	EquivalentParams   []engine.Params `json:"equivalentParams"`
	EquivalentVersions []string        `json:"equivalentVersions"`
}

type temperatureLabHeatPoint struct {
	X       float64 `json:"x"`
	Y       float64 `json:"y"`
	Value   float64 `json:"value"`
	Version string  `json:"version"`
}

type temperatureLabCurve struct {
	Dates     []string   `json:"dates"`
	Equity    []float64  `json:"equity"`
	Benchmark []*float64 `json:"benchmark"`
	Breaks    []int      `json:"breaks"`
}

type temperatureLabResponse struct {
	ActiveVersion      string                    `json:"activeVersion"`
	ActiveOutSharpe    float64                   `json:"activeOutSharpe"`
	ActiveOutReturn    float64                   `json:"activeOutReturn"`
	ActiveOutDrawdown  float64                   `json:"activeOutDrawdown"`
	Count              int                       `json:"count"`
	Windows            int                       `json:"windows"`
	TrainMonths        int                       `json:"trainMonths"`
	TestMonths         int                       `json:"testMonths"`
	StepMonths         int                       `json:"stepMonths"`
	Candidates         []temperatureLabCandidate `json:"candidates"`
	InertDims          []string                  `json:"inertDims"`
	Heatmap            []temperatureLabHeatPoint `json:"heatmap"`
	OOSCurve           temperatureLabCurve       `json:"oosCurve"`
	LastCompleteTestTo string                    `json:"lastCompleteTestTo,omitempty"`
	Cancelable         bool                      `json:"cancelable"`
}

type temperatureLabWindow struct {
	trainFrom, trainTo, testFrom, testTo string
}

type temperatureLabWindowBest struct {
	version    string
	trainScore float64
	testResult backtest.Result
	test       backtest.Strategy
}

func buildTemperatureLabWindows(first, last time.Time, trainMonths, testMonths, stepMonths int) ([]temperatureLabWindow, bool) {
	var windows []temperatureLabWindow
	incomplete := false
	for shift := 0; ; shift += stepMonths {
		trainFrom := first.AddDate(0, shift, 0)
		trainTo := first.AddDate(0, shift+trainMonths, 0)
		testTo := first.AddDate(0, shift+trainMonths+testMonths, 0)
		trainToDate := trainTo.AddDate(0, 0, -1)
		testToDate := testTo.AddDate(0, 0, -1)
		if trainTo.After(last) {
			break
		}
		if testToDate.After(last) {
			incomplete = true
			break
		}
		windows = append(windows, temperatureLabWindow{
			trainFrom: trainFrom.Format(time.DateOnly),
			trainTo:   trainToDate.Format(time.DateOnly),
			testFrom:  trainTo.Format(time.DateOnly),
			testTo:    testToDate.Format(time.DateOnly),
		})
	}
	return windows, incomplete
}

func (s *Server) temperatureLab(w http.ResponseWriter, r *http.Request) {
	if !s.temperatureLabMu.TryLock() {
		writeErr(w, http.StatusConflict, "参数网格已有任务运行中")
		return
	}
	defer s.temperatureLabMu.Unlock()
	var req temperatureLabRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "参数网格的参数无效")
		return
	}
	if req.TrainMonths == 0 {
		req.TrainMonths = 36
	}
	if req.TestMonths == 0 {
		req.TestMonths = 12
	}
	if req.StepMonths == 0 {
		req.StepMonths = req.TestMonths
	}
	if req.CostBps < 0 || req.CostBps > 200 || req.ExecLag < 0 || req.ExecLag > 1 {
		writeErr(w, http.StatusBadRequest, "成本或执行延迟超出范围")
		return
	}
	active, err := s.store.ActiveParams(r.Context(), s.now())
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	// 温度实验室拿整段温度历史做滚动训练和检验：参数用到市场广度、长历史又没就绪时不做。
	if err := job.BreadthHistoryPending(r.Context(), s.store, active); err != nil {
		writeErr(w, http.StatusConflict, "生效参数用到了市场广度。"+err.Error())
		return
	}
	grid := normalizeTemperatureGrid(req.Grid, active)
	count := gridSize(grid)
	if count == 0 || count > 2000 {
		writeErr(w, http.StatusBadRequest, "参数网格必须包含至少一组且不超过 2,000 组")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	inputs, _, err := job.LoadInputs(ctx, s.store, s.hub, market.CN, active)
	if err != nil {
		writeInternal(w, http.StatusBadRequest, err)
		return
	}
	days := engine.Compute(inputs, active)
	if len(days) == 0 {
		writeErr(w, http.StatusBadRequest, "尚未加载到可用行情")
		return
	}
	cfg := backtest.DefaultConfig()
	cfg.From, cfg.To, cfg.CostBps, cfg.ExecLag = req.From, req.To, req.CostBps, req.ExecLag
	if cfg.From == "" {
		cfg.From = days[0].Date
	}
	if req.TrainMonths <= 0 || req.TestMonths <= 0 || req.StepMonths < req.TestMonths || req.TrainMonths > 120 || req.TestMonths > 120 {
		writeErr(w, http.StatusBadRequest, "滚动训练和测试窗口须为 1–120 个月，步长至少等于测试窗口")
		return
	}
	// 先建立固定的滚动窗。每个测试窗只使用训练窗选出的参数，避免把全样本成绩冒充样本外成绩。
	firstDate := days[0].Date
	if cfg.From != "" && cfg.From > firstDate {
		firstDate = cfg.From
	}
	lastDate := days[len(days)-1].Date
	if cfg.To != "" && cfg.To < lastDate {
		lastDate = cfg.To
	}
	first, parseErr := time.Parse(time.DateOnly, firstDate)
	if parseErr != nil {
		writeErr(w, http.StatusBadRequest, "行情日期无效")
		return
	}
	last, _ := time.Parse(time.DateOnly, lastDate)
	windows, hasIncompleteWindow := buildTemperatureLabWindows(first, last, req.TrainMonths, req.TestMonths, req.StepMonths)
	if len(windows) == 0 {
		writeErr(w, http.StatusBadRequest, "历史行情不足以组成训练 3 年与测试 1 年窗口")
		return
	}
	var candidateParams []engine.Params
	forEachTemperatureParams(grid, active, func(p engine.Params) bool {
		if ctx.Err() != nil {
			return false
		}
		if err := p.Validate(); err != nil {
			return true
		}
		candidateParams = append(candidateParams, p)
		return true
	})
	if err := ctx.Err(); err != nil {
		writeTemperatureLabContextError(w, err)
		return
	}
	sort.Slice(candidateParams, func(i, j int) bool { return candidateParams[i].Version() < candidateParams[j].Version() })
	testStarts := make([]string, len(windows))
	for index, window := range windows {
		testStarts[index] = window.testFrom
		if index == 0 || temperatureLabHasGap(windows[index-1].testTo, window.testFrom) {
			continue
		}
		for dayIndex := len(days) - 1; dayIndex >= 0; dayIndex-- {
			if days[dayIndex].Date < window.testFrom {
				testStarts[index] = days[dayIndex].Date
				break
			}
		}
	}
	results, bestWindows, err := evaluateTemperatureLabCandidates(ctx, cfg, candidateParams, windows, testStarts, func(p engine.Params) ([]engine.Day, []engine.Event) {
		candidateDays := engine.Compute(inputs, p)
		_, events := engine.RunSignals(candidateDays, p.SignalRules())
		return candidateDays, events
	})
	if err != nil {
		writeTemperatureLabContextError(w, err)
		return
	}
	oosCurve := buildTemperatureLabOOSCurve(windows, bestWindows)
	// Candidate rows are finalized by evaluateTemperatureLabCandidates.
	sort.Slice(results, func(i, j int) bool {
		if results[i].Score == results[j].Score {
			return results[i].Version < results[j].Version
		}
		return results[i].Score > results[j].Score
	})
	inertDims := detectInertDimensions(results, grid)
	results, heatmap := prepareTemperatureLabResults(results)
	if inertDims == nil {
		inertDims = []string{}
	}
	if results == nil {
		results = []temperatureLabCandidate{}
	}
	if heatmap == nil {
		heatmap = []temperatureLabHeatPoint{}
	}
	if len(results) > 100 {
		results = results[:100]
	}
	activeEvents := func() []engine.Event { _, ev := engine.RunSignals(days, active.SignalRules()); return ev }()
	activeSharpe, activeReturn, activeDD := 0.0, 0.0, 0.0
	for windowIndex, window := range windows {
		c := cfg
		c.From, c.To, c.Position = testStarts[windowIndex], window.testTo, active.Position
		strategy := findLayered(backtest.Run(days, activeEvents, c))
		activeSharpe += derefFloat(strategy.Sharpe)
		activeReturn += strategy.TotalRet
		activeDD += strategy.MaxDD
	}
	if len(windows) > 0 {
		activeSharpe /= float64(len(windows))
		activeReturn /= float64(len(windows))
		activeDD /= float64(len(windows))
	}
	lastCompleteTestTo := ""
	if hasIncompleteWindow && len(windows) > 0 {
		lastCompleteTestTo = windows[len(windows)-1].testTo
	}
	writeJSON(w, http.StatusOK, temperatureLabResponse{ActiveVersion: active.Version(), ActiveOutSharpe: activeSharpe, ActiveOutReturn: activeReturn, ActiveOutDrawdown: activeDD, Count: count, Windows: len(windows), TrainMonths: req.TrainMonths, TestMonths: req.TestMonths, StepMonths: req.StepMonths, Candidates: results, InertDims: inertDims, Heatmap: heatmap, OOSCurve: oosCurve, LastCompleteTestTo: lastCompleteTestTo, Cancelable: true})
}

func writeTemperatureLabContextError(w http.ResponseWriter, err error) {
	writeErr(w, http.StatusRequestTimeout, temperatureLabContextMessage(err))
}

func temperatureLabContextMessage(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "参数搜索超出 2 分钟时限，请缩小网格"
	}
	return "参数搜索已取消"
}

type temperatureLabCandidateCompute func(engine.Params) ([]engine.Day, []engine.Event)

func evaluateTemperatureLabCandidates(ctx context.Context, cfg backtest.Config, candidates []engine.Params, windows []temperatureLabWindow, testStarts []string, compute temperatureLabCandidateCompute) ([]temperatureLabCandidate, []temperatureLabWindowBest, error) {
	rows := make(map[string]*temperatureLabCandidate, len(candidates))
	bests := make([]temperatureLabWindowBest, len(windows))
	for _, p := range candidates {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		version := p.Version()
		candidateDays, events := compute(p)
		row := &temperatureLabCandidate{Params: p, Version: version, EquivalentParams: []engine.Params{}, EquivalentVersions: []string{}}
		rows[version] = row
		for index, window := range windows {
			if err := ctx.Err(); err != nil {
				return nil, nil, err
			}
			trainCfg, testCfg := cfg, cfg
			trainCfg.From, trainCfg.To, trainCfg.Position = window.trainFrom, window.trainTo, p.Position
			testCfg.From, testCfg.To, testCfg.Position = testStarts[index], window.testTo, p.Position
			_, train := runTemperatureCandidateBacktest(candidateDays, events, trainCfg)
			score := derefFloat(train.Sharpe) - math.Abs(train.MaxDD)
			testResult, test := runTemperatureCandidateBacktest(candidateDays, events, testCfg)
			row.Windows++
			row.TrainSharpe += derefFloat(train.Sharpe)
			row.TrainReturn += train.TotalRet
			row.OutSharpe += derefFloat(test.Sharpe)
			row.OutReturn += test.TotalRet
			row.OutDrawdown += test.MaxDD
			row.StabilityPenalty += math.Abs(derefFloat(train.Sharpe)-derefFloat(test.Sharpe)) * 0.1
			best := &bests[index]
			if best.version == "" || score > best.trainScore || (score == best.trainScore && version < best.version) {
				best.version, best.trainScore, best.testResult, best.test = version, score, testResult, test
			}
		}
	}
	result := make([]temperatureLabCandidate, 0, len(rows))
	for _, row := range rows {
		if row.Windows == 0 {
			continue
		}
		row.TrainSharpe /= float64(row.Windows)
		row.TrainReturn /= float64(row.Windows)
		row.OutSharpe /= float64(row.Windows)
		row.OutReturn /= float64(row.Windows)
		row.OutDrawdown /= float64(row.Windows)
		row.StabilityPenalty /= float64(row.Windows)
		row.Score = row.OutSharpe - math.Abs(row.OutDrawdown) - row.StabilityPenalty
		result = append(result, *row)
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Score == result[j].Score {
			return result[i].Version < result[j].Version
		}
		return result[i].Score > result[j].Score
	})
	return result, bests, nil
}

type temperatureDimension struct {
	label  string
	values int
	value  func(engine.Params) float64
}

func temperatureDimensions(g temperatureLabGrid) []temperatureDimension {
	return []temperatureDimension{
		{label: "便宜底仓", values: len(g.BaseCheap), value: func(p engine.Params) float64 { return p.Position.BaseCheap }},
		{label: "合理底仓", values: len(g.BaseFair), value: func(p engine.Params) float64 { return p.Position.BaseFair }},
		{label: "昂贵底仓", values: len(g.BaseExpensive), value: func(p engine.Params) float64 { return p.Position.BaseExpensive }},
		{label: "加减仓步长", values: len(g.Step), value: func(p engine.Params) float64 { return p.Position.Step }},
		{label: "便宜阈值", values: len(g.CheapBelow), value: func(p engine.Params) float64 { return p.CheapBelow }},
		{label: "昂贵阈值", values: len(g.ExpensiveAbove), value: func(p engine.Params) float64 { return p.ExpensiveAbove }},
		{label: "平滑窗口", values: len(g.EMASpan), value: func(p engine.Params) float64 { return float64(p.EMASpan) }},
	}
}

func temperatureParamGroupKey(p engine.Params, label string) string {
	q := p
	switch label {
	case "便宜底仓":
		q.Position.BaseCheap = 0
	case "合理底仓":
		q.Position.BaseFair = 0
	case "昂贵底仓":
		q.Position.BaseExpensive = 0
	case "加减仓步长":
		q.Position.Step = 0
	case "便宜阈值":
		q.CheapBelow = 0
	case "昂贵阈值":
		q.ExpensiveAbove = 0
	case "平滑窗口":
		q.EMASpan = 0
	}
	return q.Version()
}

type temperatureMetric struct {
	sharpe   float64
	ret      float64
	drawdown float64
}

func detectInertDimensions(rows []temperatureLabCandidate, grid temperatureLabGrid) []string {
	var inert []string
	for _, dimension := range temperatureDimensions(grid) {
		if dimension.values <= 1 {
			continue
		}
		groups := make(map[string]map[float64]temperatureMetric)
		for _, row := range rows {
			groupKey := temperatureParamGroupKey(row.Params, dimension.label)
			values := groups[groupKey]
			if values == nil {
				values = make(map[float64]temperatureMetric)
				groups[groupKey] = values
			}
			values[dimension.value(row.Params)] = temperatureMetric{sharpe: row.OutSharpe, ret: row.OutReturn, drawdown: row.OutDrawdown}
		}
		active := false
		comparable := false
		for _, values := range groups {
			if len(values) < 2 {
				continue
			}
			comparable = true
			var first temperatureMetric
			seen := false
			for _, metric := range values {
				if !seen {
					first, seen = metric, true
					continue
				}
				if metric != first {
					active = true
					break
				}
			}
			if active {
				break
			}
		}
		if comparable && !active {
			inert = append(inert, dimension.label)
		}
	}
	return inert
}

func mergeEquivalentCandidates(rows []temperatureLabCandidate) []temperatureLabCandidate {
	type metricKey struct {
		sharpe   float64
		ret      float64
		drawdown float64
	}
	groups := make(map[metricKey]int, len(rows))
	merged := make([]temperatureLabCandidate, 0, len(rows))
	for _, row := range rows {
		key := metricKey{sharpe: row.OutSharpe, ret: row.OutReturn, drawdown: row.OutDrawdown}
		if index, ok := groups[key]; ok {
			merged[index].EquivalentParams = append(merged[index].EquivalentParams, row.Params)
			merged[index].EquivalentVersions = append(merged[index].EquivalentVersions, row.Version)
			merged[index].EquivalentCount++
			continue
		}
		groups[key] = len(merged)
		merged = append(merged, row)
	}
	for i := range merged {
		if merged[i].EquivalentCount > 0 {
			merged[i].EquivalentParams = append([]engine.Params{merged[i].Params}, merged[i].EquivalentParams...)
			merged[i].EquivalentVersions = append([]string{merged[i].Version}, merged[i].EquivalentVersions...)
			merged[i].EquivalentCount++
		}
	}
	return merged
}

func prepareTemperatureLabResults(results []temperatureLabCandidate) ([]temperatureLabCandidate, []temperatureLabHeatPoint) {
	heatmap := buildTemperatureHeatmap(results)
	return mergeEquivalentCandidates(results), heatmap
}

func buildTemperatureHeatmap(results []temperatureLabCandidate) []temperatureLabHeatPoint {
	best := make(map[[2]float64]temperatureLabHeatPoint)
	for _, row := range results {
		point := temperatureLabHeatPoint{X: row.Params.Position.BaseCheap, Y: row.Params.Position.BaseFair, Value: row.Score, Version: row.Version}
		key := [2]float64{point.X, point.Y}
		current, ok := best[key]
		if !ok || point.Value > current.Value || (point.Value == current.Value && point.Version < current.Version) {
			best[key] = point
		}
	}
	points := make([]temperatureLabHeatPoint, 0, len(best))
	for _, point := range best {
		points = append(points, point)
	}
	sort.Slice(points, func(i, j int) bool {
		if points[i].X == points[j].X {
			if points[i].Y == points[j].Y {
				return points[i].Version < points[j].Version
			}
			return points[i].Y < points[j].Y
		}
		return points[i].X < points[j].X
	})
	return points
}

func appendTemperatureCurve(curve *temperatureLabCurve, result backtest.Result, strategy backtest.Strategy) {
	if len(strategy.Equity) == 0 || len(result.Dates) != len(strategy.Equity) {
		appendTemperatureGap(curve)
		return
	}
	benchmark := normalizedTemperatureBenchmark(result)
	// The strategy equity is already aligned to the test window. Rebase each
	// window to the prior endpoint so the returned series is a continuous OOS path.
	scale := 1.0
	if len(curve.Equity) > 0 && strategy.Equity[0] != 0 {
		scale = curve.Equity[len(curve.Equity)-1] / strategy.Equity[0]
	}
	benchmarkScale := 1.0
	if previous, ok := lastTemperatureBenchmark(curve.Benchmark); ok && len(benchmark) == len(result.Dates) {
		benchmarkScale = previous
	}
	start := 0
	if len(curve.Dates) > 0 && curve.Dates[len(curve.Dates)-1] == result.Dates[0] {
		start = 1
	}
	for i := start; i < len(strategy.Equity); i++ {
		date := result.Dates[i]
		value := strategy.Equity[i]
		curve.Dates = append(curve.Dates, date)
		curve.Equity = append(curve.Equity, value*scale)
		var benchmarkValue *float64
		if len(benchmark) == len(result.Dates) {
			normalized := benchmark[i] * benchmarkScale
			benchmarkValue = &normalized
		}
		curve.Benchmark = append(curve.Benchmark, benchmarkValue)
	}
}

func lastTemperatureBenchmark(values []*float64) (float64, bool) {
	for index := len(values) - 1; index >= 0; index-- {
		if values[index] != nil {
			return *values[index], true
		}
	}
	return 0, false
}

func buildTemperatureLabOOSCurve(windows []temperatureLabWindow, bestWindows []temperatureLabWindowBest) temperatureLabCurve {
	curve := temperatureLabCurve{Dates: []string{}, Equity: []float64{}, Benchmark: []*float64{}, Breaks: []int{}}
	for index, best := range bestWindows {
		if best.version == "" {
			appendTemperatureGap(&curve)
			continue
		}
		if index > 0 && temperatureLabHasGap(windows[index-1].testTo, windows[index].testFrom) {
			appendTemperatureGap(&curve)
		}
		appendTemperatureCurve(&curve, best.testResult, best.test)
	}
	return curve
}

func normalizedTemperatureBenchmark(result backtest.Result) []float64 {
	benchmark := result.Benchmark
	if len(benchmark) != len(result.Dates) && len(result.Close) == len(result.Dates) {
		benchmark = result.Close
	}
	if len(benchmark) != len(result.Dates) || len(benchmark) == 0 || benchmark[0] == 0 || math.IsNaN(benchmark[0]) || math.IsInf(benchmark[0], 0) {
		return nil
	}
	base := benchmark[0]
	normalized := make([]float64, len(benchmark))
	for i, value := range benchmark {
		if math.IsNaN(value) || math.IsInf(value, 0) {
			return nil
		}
		normalized[i] = value / base
	}
	return normalized
}

func appendTemperatureGap(curve *temperatureLabCurve) {
	if len(curve.Dates) == 0 || (len(curve.Breaks) > 0 && curve.Breaks[len(curve.Breaks)-1] == len(curve.Dates)) {
		return
	}
	curve.Breaks = append(curve.Breaks, len(curve.Dates))
}

func temperatureLabHasGap(previousEnd, nextStart string) bool {
	previous, previousErr := time.Parse(time.DateOnly, previousEnd)
	next, nextErr := time.Parse(time.DateOnly, nextStart)
	return previousErr == nil && nextErr == nil && next.Sub(previous) > 7*24*time.Hour
}

func findLayered(result backtest.Result) backtest.Strategy {
	for _, strategy := range result.Strategies {
		if strategy.Name == "layered" {
			return strategy
		}
	}
	return backtest.Strategy{}
}

func runTemperatureCandidateBacktest(days []engine.Day, events []engine.Event, cfg backtest.Config) (backtest.Result, backtest.Strategy) {
	result := backtest.Run(days, events, cfg)
	return result, findLayered(result)
}

func derefFloat(v *float64) float64 {
	if v == nil || math.IsNaN(*v) || math.IsInf(*v, 0) {
		return 0
	}
	return *v
}

func normalizeTemperatureGrid(g temperatureLabGrid, p engine.Params) temperatureLabGrid {
	if len(g.BaseCheap) == 0 {
		g.BaseCheap = []float64{p.Position.BaseCheap}
	}
	if len(g.BaseFair) == 0 {
		g.BaseFair = []float64{p.Position.BaseFair}
	}
	if len(g.BaseExpensive) == 0 {
		g.BaseExpensive = []float64{p.Position.BaseExpensive}
	}
	if len(g.Step) == 0 {
		g.Step = []float64{p.Position.Step}
	}
	if len(g.CheapBelow) == 0 {
		g.CheapBelow = []float64{p.CheapBelow}
	}
	if len(g.ExpensiveAbove) == 0 {
		g.ExpensiveAbove = []float64{p.ExpensiveAbove}
	}
	if len(g.EMASpan) == 0 {
		g.EMASpan = []int{p.EMASpan}
	}
	if len(g.Smoothing) == 0 {
		g.Smoothing = []string{"ema"}
	}
	return g
}
func gridSize(g temperatureLabGrid) int {
	return len(g.BaseCheap) * len(g.BaseFair) * len(g.BaseExpensive) * len(g.Step) * len(g.CheapBelow) * len(g.ExpensiveAbove) * len(g.EMASpan) * len(g.Smoothing)
}
func forEachTemperatureParams(g temperatureLabGrid, base engine.Params, fn func(engine.Params) bool) {
	for _, cheap := range g.BaseCheap {
		for _, fair := range g.BaseFair {
			for _, expensive := range g.BaseExpensive {
				for _, step := range g.Step {
					for _, low := range g.CheapBelow {
						for _, high := range g.ExpensiveAbove {
							for _, ema := range g.EMASpan {
								for _, smoothing := range g.Smoothing {
									p := base
									p.Position = engine.PositionParams{BaseCheap: cheap, BaseFair: fair, BaseExpensive: expensive, Step: step}
									p.CheapBelow, p.ExpensiveAbove, p.EMASpan = low, high, ema
									if strings.EqualFold(smoothing, "none") {
										p.EMASpan = 1
									}
									if !fn(p) {
										return
									}
								}
							}
						}
					}
				}
			}
		}
	}
}
