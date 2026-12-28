package job

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"

	"market-thermometer/internal/backtest"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/screen"
	"market-thermometer/internal/store"
)

// ---------- 盘中异动 ----------

// UnusualSignalRecorder 把自选与持仓相关的盘中异动记为信号（同股、同类型、同分钟只记一次）。
// 由 TDXMonitor 每轮采集后回调；“与我相关”的代码由调用方注入，每分钟刷新一次。
type UnusualSignalRecorder struct {
	st   *store.Store
	mine func(context.Context) map[string]bool
	now  func() time.Time

	mu      sync.Mutex
	day     string
	seen    map[string]bool
	mineSet map[string]bool
	mineAt  time.Time
}

func NewUnusualSignalRecorder(st *store.Store, mine func(context.Context) map[string]bool) *UnusualSignalRecorder {
	return &UnusualSignalRecorder{st: st, mine: mine, now: time.Now, seen: map[string]bool{}}
}

// Record 处理一轮异动缓冲（时间倒序的当日全量视图）。
func (r *UnusualSignalRecorder) Record(ctx context.Context, day string, items []UnusualItem) {
	if r == nil || r.st == nil || r.mine == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	if r.day != day {
		r.day, r.seen = day, map[string]bool{}
	}
	if r.mineSet == nil || now.Sub(r.mineAt) >= time.Minute {
		r.mineSet, r.mineAt = r.mine(ctx), now
	}
	if len(r.mineSet) == 0 {
		return
	}
	for _, it := range items {
		if ctx.Err() != nil {
			return
		}
		if !r.mineSet[it.Code] || !isAShareCode(it.Code) {
			continue
		}
		minute := it.Time
		if len(minute) >= 5 {
			minute = minute[:5]
		}
		key := it.Code + ":" + strconv.Itoa(int(it.Type)) + ":" + minute
		if r.seen[key] {
			continue
		}
		emitted, err := time.ParseInLocation("2006-01-02 15:04:05", day+" "+it.Time, ds.Shanghai)
		if err != nil {
			emitted = now
		}
		_, err = appendSignalResult(ctx, r.st, store.SignalRecord{Kind: store.SignalUnusual, Subject: it.Code, EmittedAt: emitted, TradeDate: day,
			DedupKey: "unusual:" + day + ":" + key}, map[string]any{
			"type": it.Type, "dir": it.Dir, "text": it.Text, "desc": it.Desc, "value": it.Value, "time": it.Time,
		})
		if err == nil {
			r.seen[key] = true
		}
	}
}

// ---------- 每日任务：选股预设留档、前向评估、预设回测 ----------

const (
	settingTrackScreenerDone = "track.screener_done" // 最近一次记录选股预设的交易日
	settingTrackBacktestPre  = "track.backtest."     // + kind + "." + subject：缓存的回测摘要（JSON）
	trackScreenerTopN        = 10                    // 每个预设每天留档的前 N 只
	trackBacktestYears       = 3                     // 预设回测区间（年）
	trackBacktestMaxAge      = 7 * 24 * time.Hour    // 预设回测缓存的有效期
	trackTickEvery           = 15 * time.Minute
	trackBacktestBudget      = 10 * time.Minute // 每轮用在预设回测上的时间上限；没算完的下一轮接着算
)

// TrackRecorder 是信号战绩的后台任务：收盘且全市场日线到齐后记录选股预设前 N 只、评估到期信号、按周刷新预设回测。
type TrackRecorder struct {
	runner *Runner
	now    func() time.Time
	logf   func(string, ...any)
	every  time.Duration

	// 预设回测连续几轮一期都没算出来时，拉长到下次尝试的间隔（只在内存里，重启后从头计）。
	stalls  int
	retryAt time.Time
	reached map[string]int // 预设 → 上次没算完时算到第几期
}

func NewTrackRecorder(r *Runner) *TrackRecorder {
	return &TrackRecorder{runner: r, now: time.Now, logf: log.Printf, every: trackTickEvery}
}

// Run 启动后先跑一次，之后每 15 分钟一次，直到 ctx 结束。
func (t *TrackRecorder) Run(ctx context.Context) {
	ctx = BackgroundCompute(ctx)        // 预设回测给用户点的计算让路
	timer := time.NewTimer(time.Minute) // 让启动时的初始化与打分先跑
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		case <-t.runner.tr.changed:
			t.retryAt, t.stalls = time.Time{}, 0
		}
		t.Tick(ctx)
		timer.Reset(t.every)
	}
}

// Tick 执行一轮：每一步失败只记日志。
func (t *TrackRecorder) Tick(ctx context.Context) {
	st := t.runner.store
	if n, err := t.recordScreener(ctx); err != nil {
		t.logf("信号表现：选股预设留档失败：%v", err)
	} else if n > 0 {
		t.logf("信号表现：记录 %d 个选股预设的前 %d 只", n, trackScreenerTopN)
	}
	if n, err := EvaluateTrackRecord(ctx, st, t.runner.runtime(ctx).hub, t.now()); err != nil {
		t.logf("信号表现：评估失败：%v", err)
	} else if n > 0 {
		t.logf("信号表现：评估 %d 条到期结果", n)
	}
	if err := t.refreshPresetBacktests(ctx); err != nil && ctx.Err() == nil {
		t.logf("信号表现：选股预设回测失败：%v", err)
	}
}

// recordScreener 在最近一个已收盘交易日的全市场截面到齐后，记录每个内置预设的前 N 只（每个交易日一次）。
func (t *TrackRecorder) recordScreener(ctx context.Context) (int, error) {
	st := t.runner.store
	now := t.now()
	date := latestFinalTradingDay(ctx, st, now)
	if date == "" {
		return 0, nil
	}
	if done, err := st.Setting(ctx, settingTrackScreenerDone); err != nil || done >= date {
		return 0, err
	}
	version, err := st.AnalyticsVersion(ctx)
	if err != nil || version == "" {
		return 0, err
	}
	// 先核对各方案的字段，再共用一次快照。取数期间行情变化时，下一轮从头核对。
	ready := make(map[store.MarketNeeds]bool)
	var presets []screen.Preset
	for _, p := range screen.Presets {
		needs := MarketNeeds(backtest.MultiFactorSpec{PresetID: p.ID})
		if _, checked := ready[needs]; !checked {
			_, err := st.FormalMarketDay(ctx, needs, date)
			if err != nil && !errors.Is(err, store.ErrMarketFilling) {
				return 0, err
			}
			ready[needs] = err == nil
		}
		if ready[needs] {
			presets = append(presets, p)
		}
	}
	if len(presets) == 0 {
		return 0, nil
	}
	rows, asOf, err := st.BuildScreenerSnapshot(ctx)
	if err != nil || asOf != date {
		return 0, err
	}
	if after, err := st.AnalyticsVersion(ctx); err != nil || after != version {
		return 0, err
	}
	n := 0
	for _, p := range presets {
		top, err := PresetTop(ctx, st, p, rows, trackScreenerTopN)
		if err != nil {
			return n, err
		}
		if len(top) == 0 {
			continue
		}
		codes := make([]string, 0, len(top))
		values := make([]*float64, 0, len(top))
		key, _ := p.Sort()
		for _, r := range top {
			codes = append(codes, r.Code)
			if v, ok := store.ScreenerSortValue(r, key); ok {
				values = append(values, &v)
			} else {
				values = append(values, nil)
			}
		}
		payload, err := json.Marshal(map[string]any{
			"preset": p.ID, "label": p.Label, "codes": codes, "sort": key, "values": values, "asOf": asOf,
		})
		if err != nil {
			return n, err
		}
		_, inserted, err := st.AppendSignal(ctx, store.SignalRecord{Kind: store.SignalScreener, Subject: p.ID, EmittedAt: now, TradeDate: date,
			DedupKey: "screener:" + p.ID + ":" + date, Payload: payload})
		if err != nil {
			return n, err // 不能标完成；已成功的预设下次按去重键跳过
		}
		if inserted {
			n++
		}
	}
	// 其他方案照常留档，缺数据的当日再试，跨日不补。
	if len(presets) != len(screen.Presets) {
		return n, nil
	}
	return n, st.SetSetting(ctx, settingTrackScreenerDone, date)
}

// PresetTop 按预设条件筛选并排序，返回前 n 只（与选股页同一份过滤与排序实现）。
func PresetTop(ctx context.Context, st *store.Store, p screen.Preset, rows []store.ScreenerRow, n int) ([]store.ScreenerRow, error) {
	filter := p.Filter()
	matcher, err := st.NewScreenerMatcher(ctx, filter, nil)
	if err != nil {
		return nil, err
	}
	// 按二级行业的“只要”“排除”与行业内分位都靠主行业判断，少了它排除会悄悄不生效。
	var primary map[string]store.Board
	if filter.Industry != "" || filter.Exclude != "" || filter.IndustryPEPctMax != nil {
		if primary, err = st.AllPrimaryIndustries(ctx); err != nil {
			return nil, err
		}
	}
	matched, _ := matcher.Apply(rows, primary)
	key, desc := p.Sort()
	store.SortScreenerRows(matched, key, desc)
	if len(matched) > n {
		matched = matched[:n]
	}
	return matched, nil
}

// PresetBacktest 是选股预设回测摘要（与页面同条件、同排序）。
type PresetBacktest struct {
	Preset     string  `json:"preset"`
	Factor     string  `json:"factor"`
	From       string  `json:"from"`
	To         string  `json:"to"`
	CAGR       float64 `json:"cagr"`
	BenchCAGR  float64 `json:"benchCAGR"`
	ExcessCAGR float64 `json:"excessCAGR"`
	MaxDD      float64 `json:"maxDD"`
	Rebalances int     `json:"rebalances"`
	// Picked 是至少选出一只股票的调仓期数：为 0 时回测从头到尾空仓，年化 0% 不是方案的真实表现。
	Picked int `json:"picked"`
	// Eligible 是候选股达到持股数 2 倍的调仓期数（与多因子回测页的样本判定同一规则，见 backtest.EligiblePeriods）。
	Eligible int `json:"eligible"`
	Days     int `json:"days,omitempty"`
	// Universe 是计算时有日线的股票数：全市场日线回填期间算出的结果，回填完成后要重算。
	Universe         int    `json:"universe"`
	DataVersion      string `json:"dataVersion"`
	CalendarRevision int64  `json:"calendarRevision"`
	// Spec 保留计算前的原始参数，读取时与当前预设核对。
	Spec       *backtest.MultiFactorSpec `json:"spec,omitempty"`
	Version    int                       `json:"version"`
	Warnings   []string                  `json:"warnings,omitempty"`
	Note       string                    `json:"note"`
	ComputedAt string                    `json:"computedAt"`
	History    *backtest.RelativeHistory `json:"history,omitempty"`
	previous   *PresetBacktest           // 仅供页面展示，不参与缓存命中、复算或长历史写回
}

// PresetBacktestVersion 是预设回测摘要的口径版本；低于它的缓存视为没算过。
// v2 加 Picked、Universe；v3 加 Spec、Eligible，并按多因子回测页同一规则判断样本是否足够
// （v2 缓存多是估值、财报历史回填前算出的空仓结果，升版本后立即重算）。
// v4 纳入北交所涨跌停成交限制，按清理后的沪深 300 交易日历重算，避免在休市日调仓。
// v5 按选股页原始列排序，不再用单因子近似或额外剔除 ST。
// v6 复牌前收判限，基准改为中证全收益实值，并校验选股数据版本。
// v7 与看盘共用五年估值分位口径，随选股快照一起换版。
const PresetBacktestVersion = 7

// MatchesPreset 防止把近似排序、额外剔除 ST 或已改条件的摘要当作当前方案展示。
func (b *PresetBacktest) MatchesPreset() bool {
	if b == nil || b.Spec == nil {
		return false
	}
	p, ok := screen.FindPreset(b.Preset)
	if !ok {
		return false
	}
	want, supported := PresetBacktestSpec(p, b.Spec.From, b.Spec.To)
	return supported && reflect.DeepEqual(*b.Spec, want)
}

// Usable 判断摘要能否作为方案战绩展示；不能时给出白话原因。
func (b *PresetBacktest) Usable() (bool, string) {
	switch {
	case b == nil:
		return false, "回测在后台计算中（收盘后全市场日线到齐时自动开始）"
	case b.Note == store.ErrMarketChanging.Error():
		return false, b.Note
	case b.Version < PresetBacktestVersion:
		return false, "规则更新，正在重算"
	case b.From == "":
		reason := "回测没有算出结果"
		if len(b.Warnings) > 0 {
			reason += "：" + b.Warnings[0]
		}
		return false, reason
	case b.Picked == 0:
		return false, "回测期内一只股票也没选出（全市场日线、估值或财报还不全），数据补齐后自动重算"
	}
	if reason := backtest.MultiFactorSampleReason(trackScreenerTopN, b.Eligible, -1, b.Days); reason != "" {
		return false, reason
	}
	if !b.MatchesPreset() {
		return false, "回测与当前方案的选股口径不同，等待重算"
	}
	return true, ""
}

// 逐期名单和已存的预设摘要不用重新回测，按实际起止日从本地交易日历补天数。
// 一次读多个预设时，相同区间只查一次。
func (b *PresetBacktest) fillDays(ctx context.Context, st *store.Store, counts map[[2]string]int) error {
	if b.Days != 0 || b.From == "" || b.To == "" || b.Eligible < backtest.MFMinPeriods {
		return nil
	}
	key := [2]string{b.From, b.To}
	if n, ok := counts[key]; ok {
		b.Days = n
		return nil
	}
	c, err := st.HS300TotalReturnRange(ctx, b.From, b.To)
	if err == nil {
		b.Days = c.Required
		counts[key] = b.Days
	}
	return err
}

// PresetBacktestSpec 返回预设对应的多因子截面回测方案；不支持的预设（ETF）返回 false。
func PresetBacktestSpec(p screen.Preset, from, to string) (backtest.MultiFactorSpec, bool) {
	if p.Factor == "" {
		return backtest.MultiFactorSpec{}, false
	}
	f := p.Filter()
	return backtest.MultiFactorSpec{From: from, To: to, PresetID: p.ID, Rebalance: "monthly",
		TopN: trackScreenerTopN, Weighting: "equal", CostBps: 10, StampDutyBps: 5, Screen: &f}, true
}

// ForDisplay 只允许展示同一规则的上次成绩。调用方必须标出截止日和更新状态。
func (b *PresetBacktest) ForDisplay() (summary *PresetBacktest, updating bool) {
	if b != nil && b.previous != nil {
		return b.previous, true
	}
	return b, false
}

// 指数收盘晚到时，旧版可能把提前结束的回测存成目标日的成绩。纯失败记录没有区间。
func (b *PresetBacktest) incomplete() bool {
	return b.From != "" && b.Spec != nil && b.To != b.Spec.To
}

func (b *PresetBacktest) checked(ctx context.Context, st *store.Store, version string, counts map[[2]string]int) (*PresetBacktest, error) {
	// 旧摘要的版本尾部还带有全收益行数和抓取时间。
	v, _, _ := strings.Cut(b.DataVersion, "|")
	if b.Version < PresetBacktestVersion || !store.CurrentScreenerAlgo(v) {
		return &PresetBacktest{}, nil
	}
	if err := b.fillDays(ctx, st, counts); err != nil {
		return nil, err
	}
	if v == version && !b.incomplete() {
		return b, nil
	}
	if b.From != "" && !b.MatchesPreset() {
		return &PresetBacktest{}, nil
	}
	pending := &PresetBacktest{Note: store.ErrMarketChanging.Error()}
	if ok, _ := b.Usable(); ok && b.To != "" {
		pending.previous = b
	}
	return pending, nil
}

// CachedPresetBacktest 读取缓存的预设回测摘要。
func CachedPresetBacktest(ctx context.Context, st *store.Store, presetID string) (*PresetBacktest, error) {
	raw, err := st.Setting(ctx, settingTrackBacktestPre+store.SignalScreener+"."+presetID)
	if err != nil || raw == "" {
		return nil, err
	}
	var out PresetBacktest
	if err := json.Unmarshal([]byte(raw), &out); err != nil || (out.Preset != "" && out.Preset != presetID) {
		return nil, nil
	}
	rev, err := st.HS300CalendarRevision(ctx)
	if err != nil || rev != out.CalendarRevision {
		return nil, err
	}
	v, err := st.AnalyticsVersion(ctx)
	if err != nil {
		return nil, err
	}
	return out.checked(ctx, st, v, map[[2]string]int{})
}

// presetBacktestFresh：缓存在有效期内且覆盖到最近一周（成功），或在有效期内失败过（一周后再试），都不重算。
// 口径版本过旧、或计算后有日线的股票数又增加了 10% 以上（全市场日线回填期间算的），立即重算。
func presetBacktestFresh(cached *PresetBacktest, last string, withBars int, now time.Time) bool {
	if cached == nil || cached.Version < PresetBacktestVersion || cached.incomplete() || withBars*10 > cached.Universe*11 {
		return false
	}
	if cached.Preset != "" && cached.From != "" && !cached.MatchesPreset() {
		return false
	}
	at, err := time.Parse(time.RFC3339, cached.ComputedAt)
	if err != nil || now.Sub(at) >= trackBacktestMaxAge {
		return false
	}
	if cached.From != "" && cached.Eligible < backtest.MFMinPeriods && now.Sub(at) >= 24*time.Hour {
		return false // 空仓期太多（估值、财报等还没补齐）：每天重试一次，数据补上后自动出战绩
	}
	return cached.From == "" || cached.To >= shiftDate(last, -7)
}

// pickedPeriods 统计至少选出一只股票的调仓期数。
func pickedPeriods(rebalances []backtest.MFRebalance) int {
	n := 0
	for _, r := range rebalances {
		if len(r.Picks) > 0 {
			n++
		}
	}
	return n
}

// refreshPresetBacktests 刷新过期（或从未算过）的预设回测，每轮最多用 trackBacktestBudget，没算完的下一轮接着算：
// 逐期的筛选结果已经落库（store.SaveScreens），不会从头再来。全程按后台任务取数，用户在等结果时让路。
// 只在全市场日线覆盖充分时运行。
func (t *TrackRecorder) refreshPresetBacktests(ctx context.Context) error {
	st := t.runner.store
	now := t.now()
	if now.Before(t.retryAt) {
		return nil
	}
	ctx, _ = store.WithBackgroundScan(ctx)
	bctx, cancel := context.WithTimeout(ctx, trackBacktestBudget)
	defer cancel()
	stats, err := st.StockStats(ctx)
	if err != nil || stats.Last == "" {
		return err
	}
	closeDay, err := st.LastDate(ctx, ds.CNHS300Close)
	if err != nil {
		return err
	}
	for _, p := range screen.Presets {
		if p.Factor == "" {
			continue
		}
		to, err := st.FormalMarketDay(bctx, MarketNeeds(backtest.MultiFactorSpec{PresetID: p.ID}), "")
		if errors.Is(err, store.ErrMarketFilling) {
			continue
		}
		if err != nil {
			return err
		}
		cached, err := CachedPresetBacktest(ctx, st, p.ID)
		if err != nil {
			return err
		}
		if presetBacktestFresh(cached, to, stats.WithBars, now) {
			continue
		}
		// 指数和正式截面都要到目标日，不能把旧区间重发成新版。
		if closeDay < to {
			continue
		}
		last, _ := cached.ForDisplay()
		haveResult, _ := last.Usable()
		if haveResult && (to < last.To || to < max(closeDay, stats.Last)) {
			continue
		}
		// 在读取交易日历之前取版本，避免清理时正在计算的旧结果覆盖新版。
		rev, err := st.HS300CalendarRevision(bctx)
		if err != nil {
			return err
		}
		v, err := st.ScreenerBacktestVersion(bctx)
		if errors.Is(err, store.ErrMarketChanging) {
			return nil
		}
		if err != nil {
			return err
		}

		day, _ := time.Parse(time.DateOnly, to)
		from := day.AddDate(-trackBacktestYears, 0, 0).Format(time.DateOnly)
		spec, _ := PresetBacktestSpec(p, from, to)
		done, total, err := t.runner.preparePresetScreens(bctx, spec)
		var res backtest.MultiFactorResult
		if err == nil {
			res, err = t.runner.runMultiFactor(bctx, spec, presetScreenFilters())
			if err == nil && (len(res.Dates) == 0 || res.Dates[len(res.Dates)-1] != to) {
				continue // 最终以实际回测区间为准，等下一轮重算
			}
		}
		if errors.Is(err, store.ErrMarketChanging) || errors.Is(err, store.ErrMarketFilling) {
			return nil
		}
		if err != nil {
			if ctx.Err() != nil {
				return err // 服务关停：下次启动接着算
			}
			if bctx.Err() != nil {
				t.backoff(p.ID, done, now)
				t.logf("信号表现：选股预设 %s 回测这一轮没算完（逐期截面 %d / %d），已算好的留着，约 %v 之后接着算", p.ID, done, total, max(t.every, t.retryAt.Sub(now)))
				return nil
			}
			t.logf("信号表现：选股预设 %s 回测失败：%v", p.ID, err)
			if haveResult {
				continue // 全收益实值可能晚到，不能用失败记录覆盖上次成绩
			}
			res = backtest.MultiFactorResult{Warnings: []string{err.Error()}}
		}
		eligible, _ := backtest.EligiblePeriods(res)
		summary := PresetBacktest{Preset: p.ID, Factor: p.Factor, CAGR: res.Summary.CAGR, BenchCAGR: res.Summary.BenchCAGR,
			ExcessCAGR: res.Summary.ExcessCAGR, MaxDD: res.Summary.MaxDD, Rebalances: len(res.Rebalances), Picked: pickedPeriods(res.Rebalances),
			Eligible: eligible, Days: len(res.Dates),
			Universe: stats.WithBars, Spec: &spec, Version: PresetBacktestVersion, DataVersion: v, CalendarRevision: rev, Warnings: res.Warnings,
			Note:       "按选股页条件与排序取前 10 只等权，首日和月末选股，次日收盘调仓。单边成本 10bp，卖出另收印花税 5bp，对照" + backtest.MultiFactorBenchmark,
			ComputedAt: now.UTC().Format(time.RFC3339)}
		if len(res.Dates) > 0 {
			summary.From, summary.To = res.Dates[0], res.Dates[len(res.Dates)-1]
		}
		raw, _ := json.Marshal(summary)
		if err := st.SetSetting(ctx, settingTrackBacktestPre+store.SignalScreener+"."+p.ID, string(raw)); err != nil {
			return err
		}
		t.stalls, t.retryAt = 0, time.Time{}
		delete(t.reached, p.ID)
		if err == nil {
			t.logf("信号表现：选股预设 %s 回测完成（%s ~ %s）", p.ID, summary.From, summary.To)
		}
	}
	// 先让所有近三年卡片可用，余下的时间才准备长历史。沿用同一个预算与断点。
	return t.refreshPresetHistory(bctx, now)
}

// backoff 在一轮没算完时决定下次什么时候再试：比上次多算出几期就照常下一轮接着算；没有往前走（单期太慢，或历史数据一直在变、
// 存下的结果反复作废）就把间隔从半小时起翻倍，最长一天。
func (t *TrackRecorder) backoff(preset string, done int, now time.Time) {
	if t.reached == nil {
		t.reached = map[string]int{}
	}
	progressed := done > t.reached[preset]
	t.reached[preset] = done
	if progressed {
		t.stalls, t.retryAt = 0, time.Time{}
		return
	}
	t.stalls++
	t.retryAt = now.Add(min(24*time.Hour, trackTickEvery<<min(t.stalls, 7)))
}

// presetScreenFilters 是支持回测的内置预设的筛选条件：同一天的截面一次把它们都筛好。
func presetScreenFilters() []screen.Filter {
	var out []screen.Filter
	for _, p := range screen.Presets {
		if p.Factor != "" {
			out = append(out, p.Filter())
		}
	}
	return out
}

// CachedPresetBacktests 一次取回所有摘要并核对同一个日历修订号。单条损坏不影响其他方案。
func CachedPresetBacktests(ctx context.Context, st *store.Store) (map[string]*PresetBacktest, error) {
	const prefix = settingTrackBacktestPre + store.SignalScreener + "."
	raw, err := st.SettingsByPrefix(ctx, prefix)
	if err != nil {
		return nil, err
	}
	rev, err := st.HS300CalendarRevision(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]*PresetBacktest{}
	v, err := st.AnalyticsVersion(ctx)
	if err != nil {
		return nil, err
	}
	counts := map[[2]string]int{}
	for _, p := range screen.Presets {
		value := raw[prefix+p.ID]
		if value == "" {
			if v == "" {
				out[p.ID] = &PresetBacktest{Note: store.ErrMarketChanging.Error()}
			}
			continue
		}
		var b PresetBacktest
		if json.Unmarshal([]byte(value), &b) != nil || b.Preset != p.ID {
			out[p.ID] = &PresetBacktest{Version: PresetBacktestVersion, Warnings: []string{"摘要损坏，等待重算"}}
		} else if b.CalendarRevision == rev {
			out[p.ID], err = b.checked(ctx, st, v, counts)
			if err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}
