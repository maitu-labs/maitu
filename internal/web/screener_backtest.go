package web

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"market-thermometer/internal/backtest"
	"market-thermometer/internal/job"
	"market-thermometer/internal/screen"
	"market-thermometer/internal/store"
)

// v4 P11：选股结果表上方的“这组条件过去 3 年回测”（方案 7.5）。
//
//	POST /api/screener/backtest {filters, sort, desc, factorWeights?, replaces?, force?} → 任务状态
//	GET  /api/screener/backtest/{id}                                        → 任务状态（排队位置、已用时间、结果）
//
// 复用多因子截面回测（job.Runner.RunMultiFactorBacktest）。内置股票方案按页面原列与方向排序，其余用单因子
// 或综合打分取前 10 只等权持有。一次只跑一个，其余排队；条件、数据版本和日历修订号都相同且还没算完的任务接续，算完的重新提交（多因子结果缓存决定要不要真算）。
// 选股页每次改条件都可能发起一个新任务：带上 replaces 时，被取代的任务如果还在排队就撤掉（已在跑的跑完）。

const (
	sbtYears    = 3
	sbtTopN     = 10
	sbtMaxQueue = 4                // 排队中的任务上限（不含正在跑的）
	sbtMaxKept  = 32               // 保留的已完成任务（结果缓存）
	sbtTimeout  = 10 * time.Minute // 计算的上限；轮到之前排队另计，同样长（页面定时来问，等久一点不要紧）
	// sbtEstimate 是界面上写的预计耗时（秒）：测试机临时实例（2 核上限、真实数据）带筛选条件的 3 年月度截面回测首次 11–21 秒，
	// 普通版和 DuckDB 版、内置方案和自定义条件差不多。
	sbtEstimate = 20
	// sbtMinUniverse：有日线的股票少于这么多时（全市场日线还没同步完）不回测。
	sbtMinUniverse = 1000
)

// 排序键 → 多因子回测里最接近的单一因子（仅用于非内置条件）；不在表里的用综合打分。
var sbtSortFactor = map[string]string{
	"divYieldTtm": "dividend", "profitYoY": "growth", "pe": "value", "pePct": "value", "industryPePct": "value",
	"pb": "pb", "pbPct": "pb", "ret20": "momentum", "ret60": "momentum", "distMa200": "momentum",
	"roe": "quality", "debtRatio": "quality",
}

var sbtFactorLabel = map[string]string{
	"value": "估值（PE+PB）", "pb": "低市净率", "quality": "质量（ROE / 低负债）", "dividend": "股息率",
	"growth": "盈利增长", "lowVol": "低波动", "momentum": "动量（20/60 日）",
}

// sbtDefaultWeights 是没有对应因子时的综合打分（与多因子回测页默认方案一致）。
var sbtDefaultWeights = map[string]float64{"value": 30, "quality": 30, "momentum": 20, "lowVol": 20}

// screenerBacktestSummary 是一次条件回测的摘要。
type screenerBacktestSummary struct {
	From       string  `json:"from"`
	To         string  `json:"to"`
	CAGR       float64 `json:"cagr"`
	BenchCAGR  float64 `json:"benchCAGR"`
	ExcessCAGR float64 `json:"excessCAGR"`
	MaxDD      float64 `json:"maxDD"`
	Rebalances int     `json:"rebalances"`
	Picked     int     `json:"picked"`   // 至少选出一只股票的调仓期数
	Eligible   int     `json:"eligible"` // 候选够持股数 2 倍的调仓期数（与回测页、方案战绩同一规则）
	// Usable=false 时不给年化（Reason 写白话原因）。
	Usable   bool                     `json:"usable"`
	Reason   string                   `json:"reason,omitempty"`
	Ranking  string                   `json:"ranking"` // 怎么从候选里挑前 10 只
	Note     string                   `json:"note"`
	Warnings []string                 `json:"warnings,omitempty"`
	Spec     backtest.MultiFactorSpec `json:"spec"` // 原样方案，前端据此提供“在多因子回测里复算”
}

// screenerBacktestJob 是一个条件回测任务。
type screenerBacktestJob struct {
	ID          string `json:"id"`
	State       string `json:"state"`    // queued | running | done | failed
	Position    int    `json:"position"` // 排队时前面还有几个任务（含正在跑的）
	ElapsedMs   int64  `json:"elapsedMs"`
	EstimateSec int    `json:"estimateSec"`
	// QueuedBehind 非空时已经轮到这个任务，但还在等别的计算让出名额，写的是前面在算什么。
	QueuedBehind string                   `json:"queuedBehind,omitempty"`
	Error        string                   `json:"error,omitempty"`
	Result       *screenerBacktestSummary `json:"result,omitempty"`

	spec        backtest.MultiFactorSpec
	ranking     string
	force       bool // 显式重算：不用存下来的多因子结果
	queuedAt    time.Time
	startedAt   time.Time
	finishedAt  time.Time
	CompletedAt string `json:"completedAt,omitempty"`
	wait        *job.ComputeWait
}

type screenerBacktestQueue struct {
	mu      sync.Mutex
	jobs    map[string]*screenerBacktestJob
	pending []string
	running string
	kept    []string // 已完成任务，按完成先后
}

// 每个 Server 一条队列（不往 Server 结构体里加字段，避免与其他工作包改同一文件）。
var screenerBTQueues sync.Map // *Server → *screenerBacktestQueue

func (s *Server) screenerBTQueue() *screenerBacktestQueue {
	q, _ := screenerBTQueues.LoadOrStore(s, &screenerBacktestQueue{jobs: map[string]*screenerBacktestJob{}})
	return q.(*screenerBacktestQueue)
}

// snapshot 返回任务的对外视图（调用方持有锁）。
func (q *screenerBacktestQueue) snapshot(j *screenerBacktestJob, now time.Time) screenerBacktestJob {
	out := *j
	out.EstimateSec = sbtEstimate
	switch j.State {
	case "queued":
		out.Position = slices.Index(q.pending, j.ID)
		if q.running != "" {
			out.Position++
		}
	case "running":
		out.ElapsedMs = now.Sub(j.startedAt).Milliseconds()
		if j.wait != nil {
			out.QueuedBehind, _ = j.wait.Queued()
		}
	default:
		if !j.startedAt.IsZero() {
			out.ElapsedMs = j.finishedAt.Sub(j.startedAt).Milliseconds()
		}
	}
	return out
}

var errSBTQueueFull = errors.New("回测排队的任务太多了，请过一两分钟再试")

// submit 登记任务；同一 id 的排队或运行中任务接续，已结束的重新提交。force 让这次计算不用留着的多因子结果。
func (q *screenerBacktestQueue) submit(id string, spec backtest.MultiFactorSpec, ranking, replaces string, now time.Time, force bool) (screenerBacktestJob, bool, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if replaces != "" && replaces != id {
		if old, ok := q.jobs[replaces]; ok && old.State == "queued" {
			q.pending = slices.DeleteFunc(q.pending, func(x string) bool { return x == replaces })
			delete(q.jobs, replaces)
		}
	}
	// 只接续还在排队或在算的同一任务。算完的不按任务 id 复用：id 里没有股票清单、简称这些，
	// 重新提交一遍，数据没变的话多因子结果缓存零点几秒就返回（job.multifactor_cache.go）
	if j, ok := q.jobs[id]; ok && (j.State == "queued" || j.State == "running") {
		return q.snapshot(j, now), false, nil
	} else if ok {
		delete(q.jobs, id)
		q.kept = slices.DeleteFunc(q.kept, func(x string) bool { return x == id })
	}
	if len(q.pending) >= sbtMaxQueue {
		return screenerBacktestJob{}, false, errSBTQueueFull
	}
	j := &screenerBacktestJob{ID: id, State: "queued", spec: spec, ranking: ranking, force: force, queuedAt: now}
	q.jobs[id] = j
	q.pending = append(q.pending, id)
	return q.snapshot(j, now), q.running == "", nil
}

// next 取出下一个排队任务并标为运行中；没有可跑的返回 nil。
func (q *screenerBacktestQueue) next(now time.Time) *screenerBacktestJob {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.running != "" || len(q.pending) == 0 {
		return nil
	}
	id := q.pending[0]
	q.pending = q.pending[1:]
	j := q.jobs[id]
	j.State, j.startedAt = "running", now
	q.running = id
	return j
}

// watch 记下任务的排队情况，供 snapshot 查询。
func (q *screenerBacktestQueue) watch(j *screenerBacktestJob, wait *job.ComputeWait) {
	q.mu.Lock()
	defer q.mu.Unlock()
	j.wait = wait
}

// finish 记录结果并淘汰过旧的已完成任务。
func (q *screenerBacktestQueue) finish(j *screenerBacktestJob, result *screenerBacktestSummary, errText string, now time.Time, keep bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.running = ""
	j.finishedAt = now
	j.CompletedAt = now.UTC().Format(time.RFC3339)
	if !keep { // 服务关停中断：不留缓存，下次再算
		delete(q.jobs, j.ID)
		return
	}
	if errText != "" {
		j.State, j.Error = "failed", errText
	} else {
		j.State, j.Result = "done", result
	}
	q.kept = append(q.kept, j.ID)
	for len(q.kept) > sbtMaxKept {
		delete(q.jobs, q.kept[0])
		q.kept = q.kept[1:]
	}
}

func (q *screenerBacktestQueue) get(id string, now time.Time) (screenerBacktestJob, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	j, ok := q.jobs[id]
	if !ok {
		return screenerBacktestJob{}, false
	}
	return q.snapshot(j, now), true
}

// runScreenerBacktests 依次跑完排队的任务（同一时刻只有一个在跑）。
func (s *Server) runScreenerBacktests() {
	q := s.screenerBTQueue()
	s.goBackground(func(ctx context.Context) {
		for {
			j := q.next(s.now())
			if j == nil {
				return
			}
			bctx, cancel := job.WithComputeLimits(ctx, sbtTimeout, sbtTimeout)
			bctx, wait := job.WatchCompute(bctx)
			q.watch(j, wait)
			if j.force {
				bctx = job.WithFreshMultiFactor(bctx)
			}
			res, err := s.runner.RunMultiFactorBacktest(bctx, j.spec)
			timedOut := errors.Is(context.Cause(bctx), context.DeadlineExceeded)
			cancel()
			switch {
			case err != nil && ctx.Err() != nil:
				q.finish(j, nil, "", s.now(), false)
				return
			case errors.Is(err, job.ErrComputeBusy):
				q.finish(j, nil, err.Error(), s.now(), true)
			case timedOut:
				q.finish(j, nil, "回测超过 10 分钟仍未完成（条件太宽或数据量太大），可以在多因子回测页缩短区间再试", s.now(), true)
			case err != nil:
				q.finish(j, nil, "回测没有算出结果："+err.Error(), s.now(), true)
			default:
				q.finish(j, sbtSummarize(res, j.spec, j.ranking), "", s.now(), true)
			}
		}
	})
}

// sbtSummarize 把回测结果压成摘要，并按方案战绩同一规则判断样本够不够给年化。
func sbtSummarize(res backtest.MultiFactorResult, spec backtest.MultiFactorSpec, ranking string) *screenerBacktestSummary {
	eligible, largest := backtest.EligiblePeriods(res)
	picked := 0
	for _, r := range res.Rebalances {
		if len(r.Picks) > 0 {
			picked++
		}
	}
	out := &screenerBacktestSummary{CAGR: res.Summary.CAGR, BenchCAGR: res.Summary.BenchCAGR, ExcessCAGR: res.Summary.ExcessCAGR,
		MaxDD: res.Summary.MaxDD, Rebalances: len(res.Rebalances), Picked: picked, Eligible: eligible, Ranking: ranking,
		Warnings: res.Warnings, Spec: spec}
	if len(res.Dates) > 0 {
		out.From, out.To = res.Dates[0], res.Dates[len(res.Dates)-1]
	}
	out.Note = "多因子截面回测：每个月按当时的数据重新筛选这组条件，" + ranking + "挑前 " + strconv.Itoa(sbtTopN) +
		" 只等权持有，剔除 ST，计佣金滑点 10bp 与印花税 5bp；对照" + backtest.MultiFactorBenchmark
	if spec.PresetID != "" {
		out.Note = "每月按页面条件与原排序取前 10 只等权，次日收盘调仓。单边成本 10bp，卖出另收印花税 5bp，对照" + backtest.MultiFactorBenchmark
	}
	if spec.Screen != nil && spec.Screen.UsesCurrentState() {
		out.Note += "。行业、板块与自选只有当前名单，历史上按当前名单筛选，含后视信息"
	}
	need := sbtTopN * backtest.MFUniverseMultiple
	switch {
	case out.From == "":
		out.Reason = "回测没有算出结果"
		if len(res.Warnings) > 0 {
			out.Reason += "：" + res.Warnings[0]
		}
	case picked == 0:
		out.Reason = "回测期内一只股票也没选出（条件太严，或估值、财报的历史数据还不全）"
	case eligible < backtest.MFMinPeriods:
		out.Reason = strconv.Itoa(out.Rebalances) + " 次调仓里只有 " + strconv.Itoa(eligible) + " 次符合条件的股票够 " + strconv.Itoa(need) +
			" 只（持股数的 2 倍），不到 " + strconv.Itoa(backtest.MFMinPeriods) + " 次，样本不够给出年化"
		if largest < need {
			out.Reason += "。这组条件每期最多只有 " + strconv.Itoa(largest) + " 只候选，可以放宽条件，或在多因子回测里把持股数调小再看"
		}
	default:
		out.Usable = true
	}
	return out
}

// sbtWeights 决定怎么从候选里挑前 10 只：带了综合打分权重就用它，否则按排序键找最接近的因子，都没有时用默认综合打分。
func sbtWeights(factorWeights map[string]float64, sortKey string) (map[string]float64, string) {
	clean := map[string]float64{}
	for k, v := range factorWeights {
		if slices.Contains(backtest.MultiFactorKeys, k) && v > 0 && v <= 100 && !math.IsNaN(v) {
			clean[k] = v
		}
	}
	if len(clean) > 0 {
		keys := make([]string, 0, len(clean))
		for _, k := range backtest.MultiFactorKeys {
			if v, ok := clean[k]; ok {
				keys = append(keys, sbtFactorLabel[k]+" "+strconv.FormatFloat(v, 'f', -1, 64))
			}
		}
		return clean, "按你设的综合打分（" + strings.Join(keys, "、") + "）"
	}
	if f, ok := sbtSortFactor[sortKey]; ok {
		return map[string]float64{f: 100}, "按「" + sbtFactorLabel[f] + "」因子"
	}
	w := map[string]float64{}
	for k, v := range sbtDefaultWeights {
		w[k] = v
	}
	return w, "按综合打分（估值 30、质量 30、动量 20、低波 20；当前排序列没有对应因子）"
}

type screenerBacktestRequest struct {
	Filters       map[string]string  `json:"filters"`
	Sort          string             `json:"sort"`
	Desc          string             `json:"desc"`
	FactorWeights map[string]float64 `json:"factorWeights"`
	Force         bool               `json:"force"`
	Replaces      string             `json:"replaces"`
}

// sbtSpec 把选股页条件换成多因子回测方案；返回 http 状态与白话错误。
func sbtSpec(req screenerBacktestRequest, last string) (backtest.MultiFactorSpec, string, int, string) {
	q := url.Values{}
	for k, v := range req.Filters {
		if _, ok := nlNumberKeys[k]; ok || nlTextKeys[k] || k == "q" {
			q.Set(k, v)
		}
	}
	f := screen.FromQuery(q)
	if f.Kind == "fund" {
		return backtest.MultiFactorSpec{}, "", http.StatusBadRequest, "场内基金没有估值和财报数据，多因子回测只覆盖股票"
	}
	preset, matched := screen.StockPresetFor(f)
	f.Kind = ""
	minAmt := 0.0
	if f.AmtMin != nil { // 成交额下限按近 20 日日均带入（与“带入多因子回测”一致），不再按单日成交额过滤
		minAmt = max(0, *f.AmtMin)
		f.AmtMin = nil
	}
	if err := f.Validate(); err != nil {
		return backtest.MultiFactorSpec{}, "", http.StatusBadRequest, err.Error()
	}
	to, err := time.Parse(time.DateOnly, last)
	if err != nil {
		return backtest.MultiFactorSpec{}, "", http.StatusConflict, "还没有全市场日线，暂时不能回测"
	}
	if matched && req.Sort == preset.Query.Get("sort") && req.Desc == preset.Query.Get("desc") && len(req.FactorWeights) == 0 {
		spec, _ := job.PresetBacktestSpec(preset, to.AddDate(-sbtYears, 0, 0).Format(time.DateOnly), last)
		return spec, "按「" + preset.Label + "」原排序", 0, ""
	}
	weights, ranking := sbtWeights(req.FactorWeights, req.Sort)
	spec := backtest.MultiFactorSpec{From: to.AddDate(-sbtYears, 0, 0).Format(time.DateOnly), To: last, Weights: weights,
		Rebalance: "monthly", TopN: sbtTopN, Weighting: "equal", ExcludeST: true, MinAvgAmount: minAmt, CostBps: 10, StampDutyBps: 5}
	if f.Active() {
		spec.Screen = &f
	}
	check := spec
	check.Weights = map[string]float64{}
	for k, v := range spec.Weights {
		check.Weights[k] = v
	}
	if spec.Screen != nil {
		sc := *spec.Screen
		check.Screen = &sc
	}
	if err := check.Validate(); err != nil {
		return backtest.MultiFactorSpec{}, "", http.StatusBadRequest, err.Error()
	}
	return spec, ranking, 0, ""
}

func sbtID(spec backtest.MultiFactorSpec, revision int64, version string) string {
	raw, _ := json.Marshal(struct {
		Spec             backtest.MultiFactorSpec
		CalendarRevision int64
		DataVersion      string
		Version          int
	}{spec, revision, version, job.PresetBacktestVersion})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:10])
}

func (s *Server) screenerBacktestStart(w http.ResponseWriter, r *http.Request) {
	var req screenerBacktestRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "回测请求格式无效")
		return
	}
	stats, err := s.store.StockStats(r.Context())
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	if stats.WithBars < sbtMinUniverse || stats.Last == "" {
		writeErr(w, http.StatusConflict, "全市场日线还没同步完（有日线的股票 "+strconv.Itoa(stats.WithBars)+" 只），暂时不能回测")
		return
	}
	spec, ranking, code, msg := sbtSpec(req, stats.Last)
	if code != 0 {
		writeErr(w, code, msg)
		return
	}
	to, err := job.BacktestMarketDay(r.Context(), s.store, spec)
	if err != nil {
		if errors.Is(err, store.ErrMarketFilling) {
			writeErr(w, http.StatusConflict, err.Error())
		} else {
			writeInternal(w, http.StatusInternalServerError, err)
		}
		return
	}
	if to != "" && to != spec.To {
		spec, ranking, _, _ = sbtSpec(req, to)
	}
	v, err := s.store.ScreenerBacktestVersion(r.Context())
	if errors.Is(err, store.ErrMarketChanging) {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	rev, err := s.store.HS300CalendarRevision(r.Context())
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	q := s.screenerBTQueue()
	job, start, err := q.submit(sbtID(spec, rev, v), spec, ranking, strings.TrimSpace(req.Replaces), s.now(), req.Force)
	if err != nil {
		writeErr(w, http.StatusTooManyRequests, err.Error())
		return
	}
	if start {
		s.runScreenerBacktests()
		if j, ok := q.get(job.ID, s.now()); ok {
			job = j
		}
	}
	writeJSON(w, http.StatusOK, job)
}

func (s *Server) screenerBacktestGet(w http.ResponseWriter, r *http.Request) {
	job, ok := s.screenerBTQueue().get(r.PathValue("id"), s.now())
	if !ok {
		writeErr(w, http.StatusNotFound, "回测任务已过期，请重新发起")
		return
	}
	writeJSON(w, http.StatusOK, job)
}
