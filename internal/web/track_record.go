package web

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"market-thermometer/internal/backtest"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/engine"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/screen"
	"market-thermometer/internal/store"
)

// V6 信号战绩接口：回测战绩与上线后的真实跟踪战绩分开给。
//
// verdict 的口径：有回测时以回测为准（与回测页同一参数、同一默认设置的结果一致）；没有回测的信号类别
// （告警、资讯、异动）在上线样本 ≥30 时按平均超额判断；都没有时为 insufficient。sufficient 只描述上线样本是否充足。

const (
	verdictTie          = "ties_baseline"
	verdictBeats        = "beats_baseline"
	verdictLags         = "lags_baseline"
	verdictInsufficient = "insufficient"
)

// trackStrategy 是一条回测净值曲线的摘要。
type trackStrategy struct {
	Name     string  `json:"name"`
	Label    string  `json:"label"`
	CAGR     float64 `json:"cagr"`
	TotalRet float64 `json:"totalRet"`
	MaxDD    float64 `json:"maxDD"`
}

// trackBacktest 是回测战绩。Kind 区分结构：position（策略对基线）、timing（信号前向收益对无条件收益）、screener（预设对沪深300）。
type trackBacktest struct {
	Kind     string         `json:"kind"`
	From     string         `json:"from"`
	To       string         `json:"to"`
	Strategy *trackStrategy `json:"strategy,omitempty"`
	Baseline *trackStrategy `json:"baseline,omitempty"`
	Hold     *trackStrategy `json:"hold,omitempty"`
	// Excess 是相对基线的年化差（position、screener）或方向化前向收益相对无条件收益的差（timing）。
	Excess float64 `json:"excess"`
	// timing：信号次数、方向命中率与方向化平均前向收益
	Signals int      `json:"signals,omitempty"`
	HitRate *float64 `json:"hitRate,omitempty"`
	AvgRet  *float64 `json:"avgRet,omitempty"`
	BaseRet *float64 `json:"baseRet,omitempty"`
	Horizon int      `json:"horizon,omitempty"`
	Note    string   `json:"note,omitempty"`
	Config  any      `json:"config,omitempty"`
	// screener：调仓次数、其中选出股票的次数，以及可在多因子回测页复算的原样方案。
	Warnings []string                  `json:"warnings,omitempty"`
	Updating bool                      `json:"updating,omitempty"`
	Periods  int                       `json:"periods,omitempty"`
	Picked   int                       `json:"picked,omitempty"`
	Spec     *backtest.MultiFactorSpec `json:"spec,omitempty"`
}

type trackRecordResponse struct {
	Kind       string         `json:"kind"`
	Subject    string         `json:"subject"`
	Horizon    int            `json:"horizon"`
	Backtest   *trackBacktest `json:"backtest"`
	Live       job.TrackLive  `json:"live"`
	Sufficient bool           `json:"sufficient"`
	Verdict    string         `json:"verdict"`
	MinSamples int            `json:"minSamples"`
	Reason     string         `json:"reason,omitempty"` // 回测不可用的原因（白话）
}

// trackBacktestCache 缓存温度计回测（仓位与择时共用一次 backtest.Run），按参数版本与最新收盘日失效。
type trackBacktestCache struct {
	mu    sync.Mutex
	key   string
	at    time.Time
	res   backtest.Result
	err   string
	flock sync.Mutex // 同一时间只算一次
	// readyAt：上次确认核心历史已补齐的时间（补齐后不会再变短，10 分钟内不重复检查）。
	readyAt time.Time
}

// trackHistoryPending 是核心指标历史还没补齐时战绩条上的说法（复评 P2-10）：空库首次初始化时近几天的数据先到，
// 这时按 2014 年起回测会把“历史缺失”算成年化 0.0%，看起来像真的。
const trackHistoryPending = "历史数据补齐后计算"

// trackHistoryReadyTTL：确认过“已补齐”之后多久内不再检查。
const trackHistoryReadyTTL = 10 * time.Minute

// coreHistoryCovers 判断核心指标（不含个股广度与没配置数据源的项）的本地历史是否已补齐：不能缺、不能只有零星几天。
// 不按最早日期卡：用户可以把历史回填起点设得比回测起点晚，那时回测从有数据的那天算起，照常给出数字。
func coreHistoryCovers(inputs []job.CoreInput) bool {
	if len(inputs) == 0 {
		return false
	}
	for _, in := range inputs {
		if in.Role == market.RoleBreadth || in.Status == job.InputDisabled {
			continue
		}
		if in.Status == job.InputMissing || in.Status == job.InputShort {
			return false
		}
	}
	return true
}

// trackHistoryReady：核心历史是否已覆盖温度计回测区间（补齐后缓存 trackHistoryReadyTTL；没补齐不缓存，补齐后马上生效）。
func (s *Server) trackHistoryReady(ctx context.Context) bool {
	c := &s.trackBacktest
	c.mu.Lock()
	ready := !c.readyAt.IsZero() && time.Since(c.readyAt) < trackHistoryReadyTTL
	c.mu.Unlock()
	if ready {
		return true
	}
	inputs, err := job.CheckCoreInputs(ctx, s.store, s.hub, market.CN, s.now(), s.runner.HasStockSource())
	if err != nil || !coreHistoryCovers(inputs) {
		return false
	}
	c.mu.Lock()
	c.readyAt = time.Now()
	c.mu.Unlock()
	return true
}

// trackRecord GET /api/track-record?kind=&subject=&horizon=
func (s *Server) trackRecord(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	kind := strings.TrimSpace(q.Get("kind"))
	if !job.ValidTrackKind(kind) {
		writeErr(w, http.StatusBadRequest, "kind 须为 "+strings.Join(store.SignalKinds, " / "))
		return
	}
	horizon := 20
	if raw := q.Get("horizon"); raw != "" {
		h, err := strconv.Atoi(raw)
		if err != nil || !job.ValidTrackHorizon(h) {
			writeErr(w, http.StatusBadRequest, "horizon 须为 1 / 5 / 20 / 60")
			return
		}
		horizon = h
	}
	subject := strings.TrimSpace(q.Get("subject"))
	if subject == "" && (kind == store.SignalPosition || kind == store.SignalTiming) {
		subject = market.CN.ID
	}
	if len(subject) > 64 {
		writeErr(w, http.StatusBadRequest, "subject 过长")
		return
	}
	version := ""
	if kind == store.SignalStrategy {
		if subject == "" {
			writeErr(w, http.StatusBadRequest, "请指定策略")
			return
		}
		def, err := job.ResolveStrategy(r.Context(), s.store, subject, s.now())
		if errors.Is(err, job.ErrStrategyGone) {
			writeErr(w, http.StatusNotFound, "策略不存在")
			return
		}
		if err != nil {
			writeInternal(w, http.StatusInternalServerError, err)
			return
		}
		version = def.SpecVersion
	}
	if kind == store.SignalPosition || kind == store.SignalTiming {
		p, err := s.store.ActiveParams(r.Context(), s.now())
		if err != nil {
			writeInternal(w, http.StatusInternalServerError, err)
			return
		}
		version = p.Version() // 上线部分只统计生效参数发出的信号，与回测同一套规则
	}
	live, sufficient, err := job.LiveTrackRecord(r.Context(), s.store, kind, subject, version, horizon)
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	resp := trackRecordResponse{Kind: kind, Subject: subject, Horizon: horizon, Live: live, Sufficient: sufficient, MinSamples: job.TrackMinSamples}
	resp.Backtest, resp.Reason = s.trackBacktestFor(r.Context(), kind, subject, horizon)
	resp.Verdict = trackVerdict(resp.Backtest, live, sufficient)
	// v6-W3（评审第 1 条）：择时上线的平均超额减去和回测同一个随机买入基线，与信号表现表同一口径。
	if kind == store.SignalTiming && resp.Backtest != nil {
		resp.Live = job.TrackLiveAgainst(live, resp.Backtest.BaseRet)
	}
	writeJSON(w, http.StatusOK, resp)
}

func trackVerdict(bt *trackBacktest, live job.TrackLive, sufficient bool) string {
	if bt != nil {
		if bt.Kind == store.SignalScreener && presetTied(bt.Excess) {
			return verdictTie
		}
		if bt.Excess >= 0 {
			return verdictBeats
		}
		return verdictLags
	}
	if live.ExcessN != nil {
		// 我的策略只看当前版本可比的超额，不能用绝对收益补位。
		switch job.TrackLiveVerdict(live) {
		case job.TrackLiveWin:
			return verdictBeats
		case job.TrackLiveLose:
			return verdictLags
		case job.TrackLiveTie:
			return verdictTie
		default:
			return verdictInsufficient
		}
	}
	if sufficient {
		v := live.AvgExcess
		if v == nil {
			v = live.AvgRet
		}
		if v != nil {
			if *v >= 0 {
				return verdictBeats
			}
			return verdictLags
		}
	}
	return verdictInsufficient
}

func (s *Server) trackBacktestFor(ctx context.Context, kind, subject string, horizon int) (*trackBacktest, string) {
	switch kind {
	case store.SignalPosition, store.SignalTiming:
		if subject != market.CN.ID {
			return nil, "只有沪深300 温度计有回测"
		}
		res, reason := s.thermometerBacktest(ctx)
		if reason != "" {
			return nil, reason
		}
		if kind == store.SignalPosition {
			return positionBacktest(res)
		}
		return timingBacktest(res, horizon)
	case store.SignalScreener:
		p, ok := screen.FindPreset(subject)
		if !ok {
			return nil, "只有内置选股方案有回测"
		}
		cached, err := job.CachedPresetBacktest(ctx, s.store, p.ID)
		if err != nil {
			cached = nil
		}
		return presetTrackBacktest(p, cached)
	}
	return nil, "这类信号没有历史回放，战绩从上线开始累计"
}

// thermometerBacktest 用生效参数跑一次温度计回测（与回测页默认设置一致：2014-01-01 起、下一交易日收盘成交、单边 5bp）。
func (s *Server) thermometerBacktest(ctx context.Context) (backtest.Result, string) {
	if !s.trackHistoryReady(ctx) {
		return backtest.Result{}, trackHistoryPending
	}
	p, err := s.store.ActiveParams(ctx, s.now())
	if err != nil {
		return backtest.Result{}, "读取生效参数失败"
	}
	latest, _ := s.store.LastDate(ctx, ds.CNHS300Close)
	key := p.Version() + "|" + latest
	c := &s.trackBacktest
	read := func() (backtest.Result, string, bool) {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.key == key && time.Since(c.at) < 6*time.Hour {
			return c.res, c.err, true
		}
		return backtest.Result{}, "", false
	}
	if res, reason, ok := read(); ok {
		return res, reason
	}
	c.flock.Lock()
	defer c.flock.Unlock()
	if res, reason, ok := read(); ok {
		return res, reason
	}
	res, reason := runThermometerBacktest(ctx, s, p)
	if ctx.Err() == nil {
		c.mu.Lock()
		c.key, c.at, c.res, c.err = key, time.Now(), res, reason
		c.mu.Unlock()
	}
	return res, reason
}

// trackBacktestConfig 是仓位与择时回测的设置（与回测页默认值一致）。
func trackBacktestConfig(p engine.Params) backtest.Config {
	cfg := backtest.DefaultConfig()
	cfg.CostBps = 5
	cfg.Horizons = job.TrackHorizons
	cfg.Position = p.Position
	return cfg
}

func runThermometerBacktest(ctx context.Context, s *Server, p engine.Params) (backtest.Result, string) {
	history, _, err := job.Run(ctx, s.store, s.hub, market.CN, p)
	if err != nil || len(history.Days) == 0 {
		return backtest.Result{}, "核心指标历史还没同步完，暂时没有回测"
	}
	res := backtest.Run(history.Days, history.Events, trackBacktestConfig(p))
	if res.Days == 0 {
		return backtest.Result{}, "回测区间内没有数据"
	}
	return res, ""
}

func findStrategy(res backtest.Result, name string) *trackStrategy {
	for _, st := range res.Strategies {
		if st.Name == name {
			return &trackStrategy{Name: st.Name, Label: st.Label, CAGR: st.CAGR, TotalRet: st.TotalRet, MaxDD: st.MaxDD}
		}
	}
	return nil
}

// positionBacktest：仓位建议按生效规则取回测曲线——分层持仓（估值底仓 + 温度加减仓）对照“只看估值”基线；
// 规则已经是“只看估值”（V14b 之后的默认）时对照买入持有，不能拿规则和它自己比。
func positionBacktest(res backtest.Result) (*trackBacktest, string) {
	strategyName, baselineName, baselineLabel := "layered", "valuation", "只看估值"
	if res.Config.Position.Rule == engine.PositionRuleValuation {
		strategyName, baselineName, baselineLabel = "valuation", "hold", "买入持有"
	}
	strategy, baseline := findStrategy(res, strategyName), findStrategy(res, baselineName)
	if strategy == nil || baseline == nil {
		return nil, "回测结果缺少仓位规则或对照基线"
	}
	strategy.Label, baseline.Label = engine.PositionRuleLabel(res.Config.Position.Rule), baselineLabel
	cfg := res.Config
	return &trackBacktest{Kind: store.SignalPosition, From: res.From, To: res.To, Strategy: strategy, Baseline: baseline,
		Hold: findStrategy(res, "hold"), Excess: strategy.CAGR - baseline.CAGR,
		Config: map[string]any{"from": cfg.From, "costBps": cfg.CostBps, "execLag": cfg.ExecLag}}, ""
}

// timingBacktest：择时信号（底部 / 顶部）在 horizon 日后的方向化收益，对比同期任意一天的无条件收益。
func timingBacktest(res backtest.Result, horizon int) (*trackBacktest, string) {
	hi := -1
	for i, h := range res.Config.Horizons {
		if h == horizon {
			hi = i
		}
	}
	if hi < 0 || hi >= len(res.BaseRate) || res.BaseRate[hi].Mean == nil {
		return nil, "回测区间太短，无法统计该期限"
	}
	base := *res.BaseRate[hi].Mean
	var n, hitN int
	var ret, hits float64
	for _, g := range res.Groups {
		if g.Source != "thermometer" || g.Period != "all" || hi >= len(g.Horizons) {
			continue
		}
		st := g.Horizons[hi]
		if st.N == 0 || st.Mean == nil {
			continue
		}
		side := float64(g.Side)
		n += st.N
		ret += side * *st.Mean * float64(st.N)
		if st.WinRate != nil {
			hits += *st.WinRate * float64(st.N)
			hitN += st.N
		}
	}
	if n == 0 {
		return nil, "回测区间内没有正式择时信号"
	}
	avg := ret / float64(n)
	out := &trackBacktest{Kind: store.SignalTiming, From: res.From, To: res.To, Signals: n, AvgRet: &avg, BaseRet: &base,
		Excess: job.TimingExcess(avg, base), Horizon: horizon, Note: "方向化收益：底部信号看涨、顶部信号看跌；对比同期任意一天买入的无条件收益"}
	if hitN > 0 {
		v := hits / float64(hitN)
		out.HitRate = &v
	}
	return out, ""
}

func presetTrackBacktest(p screen.Preset, cached *job.PresetBacktest) (*trackBacktest, string) {
	if p.Factor == "" {
		return nil, "回测只覆盖 A 股，场内基金不在回测范围内"
	}
	cached, updating := cached.ForDisplay()
	if ok, reason := cached.Usable(); !ok {
		return nil, reason
	}
	return &trackBacktest{Kind: store.SignalScreener, From: cached.From, To: cached.To, Updating: updating,
		Strategy: &trackStrategy{Name: p.ID, Label: p.Label, CAGR: cached.CAGR, MaxDD: cached.MaxDD},
		Baseline: &trackStrategy{Name: "hs300tr", Label: backtest.MultiFactorBenchmark, CAGR: cached.BenchCAGR},
		Excess:   cached.ExcessCAGR, Note: cached.Note, Warnings: cached.Warnings, Periods: cached.Rebalances, Picked: cached.Picked, Spec: cached.Spec}, ""
}

type presetTrack struct {
	HistoryStatus string                    `json:"historyStatus,omitempty"`
	Benchmark     string                    `json:"benchmark,omitempty"`
	History       *backtest.RelativeHistory `json:"history,omitempty"`
	trackRecordResponse
	Status string `json:"status"`
	From   string `json:"from,omitempty"`
	To     string `json:"to,omitempty"`
}

// presetTracks 只读缓存，不在选股页触发回测。所有方案共用一次上线汇总和一次摘要读取。
func (s *Server) presetTracks(w http.ResponseWriter, r *http.Request) {
	const horizon = 20
	stats, err := s.store.ScreenerSignalStats(r.Context(), horizon)
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	all, err := job.CachedPresetBacktests(r.Context(), s.store)
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	out := map[string]presetTrack{}
	progress, err := s.runner.BacktestBenchmark(r.Context())
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	for _, p := range screen.Presets {
		live, sufficient := job.LiveFromStats(stats[p.ID], horizon)
		row := presetTrack{trackRecordResponse: trackRecordResponse{Kind: store.SignalScreener, Subject: p.ID, Horizon: horizon,
			Live: live, Sufficient: sufficient, MinSamples: job.TrackMinSamples, Verdict: verdictInsufficient}}
		b := all[p.ID]
		row.Backtest, row.Reason = presetTrackBacktest(p, b)
		switch {
		case p.Factor == "":
			row.Status = "unsupported"
		case row.Backtest != nil:
			row.Status = "matched"
			row.Verdict = trackVerdict(row.Backtest, live, sufficient)
		case b == nil || b.Version < job.PresetBacktestVersion:
			row.Status = "pending"
		case b.From == "":
			row.Status = "error"
		case b.Picked > 0 && b.Eligible >= backtest.MFMinPeriods && !b.MatchesPreset():
			row.Status, row.From, row.To = "mismatch", b.From, b.To
		default:
			row.Status, row.From, row.To = "insufficient", b.From, b.To
		}
		window, err := progress.ForMarket(r.Context(), s.store, backtest.MultiFactorSpec{PresetID: p.ID})
		if err != nil {
			writeInternal(w, http.StatusInternalServerError, err)
			return
		}
		if p.Factor != "" && window.Screener != "" {
			row.Benchmark = window.Screener
			if bt := row.Backtest; bt != nil && window.For(bt.From, bt.To) == "" {
				bt.Updating = true // 缺的是新一天，上一段的基准仍完整
			} else {
				row.Status, row.Backtest, row.Verdict = "pending", nil, verdictInsufficient
			}
		}
		if row.Status == "matched" && !row.Backtest.Updating {
			row.HistoryStatus = s.runner.PresetHistoryStatus(b)
			if row.HistoryStatus == "ready" {
				row.History = b.History
			}
		}
		out[p.ID] = row
	}
	writeJSON(w, http.StatusOK, out)
}
