package web

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"market-thermometer/internal/backtest"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/engine"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
	"market-thermometer/internal/strategy"
	"market-thermometer/internal/strategy/registry"
)

// v6-W2 策略注册表接口（方案 v6 4.4 节，docs/strategy.md）。
// 一个信封、四种引擎：内置策略只在代码里（registry.Builtins），用户策略分别存在 custom_strategy / multifactor_strategy /
// strategy_thermo + param_set。旧接口 /api/custom-strategies、/api/multifactor/strategies、/api/params 行为不变。

// thermoStatConfig 是温度计策略卡片摘要与 compare 的默认口径：下一交易日收盘成交、单边万 5（与 builtin:ma200 一致）。
const (
	thermoStatCostBps = 5
	thermoStatExecLag = 1
)

// resolvedStrategy 是信封加上跑引擎需要的原始定义。
type resolvedStrategy struct {
	env          registry.Strategy
	benchmarkGap string // 仅真实缺口阻止手动重算，过期提示不阻止。
	specHash     string
	builtin      *registry.Builtin
	custom       *store.CustomStrategyItem
	mf           *store.MultiFactorStrategy
	thermo       *store.ThermoStrategy
	params       *engine.Params // thermo
	line         string         // thermo：backtest.Run 里的持仓线
	since        string         // 版本列表的起点（多因子方案 id 可能复用）
}

func (r *resolvedStrategy) customSpec() *backtest.CustomSpec {
	switch {
	case r.builtin != nil && r.builtin.Custom != nil:
		return r.builtin.Custom
	case r.custom != nil && r.custom.Spec.Rotation == nil:
		return &r.custom.Spec
	}
	return nil
}

func (r *resolvedStrategy) rotationSpec() *backtest.RotationSpec {
	switch {
	case r.builtin != nil && r.builtin.Rotation != nil:
		return r.builtin.Rotation
	case r.custom != nil && r.custom.Spec.Rotation != nil:
		return r.custom.Spec.Rotation
	}
	return nil
}

// specJSON 是对外的 spec：rule → CustomSpec，rotation → RotationSpec，multifactor → MultiFactorSpec，thermo → engine.Params。
func (r *resolvedStrategy) specJSON() json.RawMessage {
	var v any
	switch r.env.Kind {
	case registry.KindRule:
		v = r.customSpec()
	case registry.KindRotation:
		v = r.rotationSpec()
	case registry.KindMultiFactor:
		v = r.mf.Spec
	case registry.KindThermo:
		v = r.params
	}
	b, _ := json.Marshal(v)
	return b
}

type strategyEnv struct {
	homeVersion string
	hidden      map[string]bool
	bindings    map[string][]store.StrategyBinding
	names       map[string]string // 证券代码 → 名称（轮动池与个股标的）
	thermoHist  map[string][]string
}

func decodeOrigin(raw json.RawMessage) *registry.Origin {
	var o registry.Origin
	if len(raw) == 0 || json.Unmarshal(raw, &o) != nil || o.Empty() {
		return nil
	}
	return &o
}

func indexName(code, fallback string) string {
	if fallback != "" {
		return fallback
	}
	if def, ok := ds.LookupStrategyIndex(code); ok {
		return def.Name
	}
	return code
}

func ruleTarget(spec backtest.CustomSpec, names map[string]string) *registry.Target {
	t := spec.Target
	if t.Kind == "" || t.Kind == "index" {
		code := t.Code
		if code == "" {
			code = "000300"
		}
		return &registry.Target{Kind: "index", Code: code, Name: indexName(code, t.Name)}
	}
	name := t.Name
	if name == "" {
		name = names[t.Code]
	}
	return &registry.Target{Kind: t.Kind, Code: t.Code, Name: name}
}

func rotationTarget(spec backtest.RotationSpec) *registry.Target {
	codes := slices.Clone(spec.Universe)
	if spec.SafeAsset != "" {
		codes = append(codes, spec.SafeAsset)
	}
	return &registry.Target{Kind: "pool", Name: fmt.Sprintf("标的池 %d 只", len(spec.Universe)), Codes: codes}
}

var thermoTarget = registry.Target{Kind: "index", Code: "000300", Name: "沪深300"}

// loadStrategies 组装全部策略信封（内置在前、按固定顺序；用户策略按更新时间倒序）。
func (s *Server) loadStrategies(ctx context.Context) ([]*resolvedStrategy, *strategyEnv, error) {
	home, err := s.store.ActiveParamsReadOnly(ctx)
	if err != nil {
		return nil, nil, err
	}
	env := &strategyEnv{homeVersion: home.Version(), names: map[string]string{}, thermoHist: map[string][]string{}}
	if env.hidden, err = s.store.HiddenStrategies(ctx); err != nil {
		return nil, nil, err
	}
	if env.bindings, err = s.store.StrategyBindings(ctx); err != nil {
		return nil, nil, err
	}
	customs, err := s.store.ListCustomStrategies(ctx)
	if err != nil {
		return nil, nil, err
	}
	metas, err := s.store.CustomStrategyMetas(ctx)
	if err != nil {
		return nil, nil, err
	}
	mfs, err := s.store.MultiFactorStrategies(ctx)
	if err != nil {
		return nil, nil, err
	}
	mfMetas, err := s.store.MultiFactorMetas(ctx)
	if err != nil {
		return nil, nil, err
	}
	thermos, err := s.store.ThermoStrategies(ctx)
	if err != nil {
		return nil, nil, err
	}
	builtins := registry.Builtins()

	// 名称：轮动池、个股 / 基金标的（名称 + 代码）。
	var secs []store.Security
	addPool := func(spec *backtest.RotationSpec) {
		for _, code := range append(slices.Clone(spec.Universe), spec.SafeAsset) {
			if code != "" {
				secs = append(secs, store.Security{Kind: store.SecFund, Code: code})
			}
		}
	}
	for i := range builtins {
		if builtins[i].Rotation != nil {
			addPool(builtins[i].Rotation)
		}
	}
	for _, c := range customs {
		if c.Spec.Rotation != nil {
			addPool(c.Spec.Rotation)
		} else if k := c.Spec.Target.Kind; (k == store.SecStock || k == store.SecFund) && c.Spec.Target.Name == "" {
			secs = append(secs, store.Security{Kind: k, Code: c.Spec.Target.Code})
		}
	}
	if len(secs) > 0 {
		if names, err := s.store.SecurityNames(ctx, secs); err == nil {
			for _, sec := range secs {
				if name := names[sec.Kind+":"+sec.Code]; name != "" {
					env.names[sec.Code] = name
				}
			}
		}
	}

	var out []*resolvedStrategy
	for i := range builtins {
		b := builtins[i]
		if b.Kind == registry.KindThermo {
			out = append(out, thermoBuiltin(b, env.homeVersion))
			continue
		}
		r := &resolvedStrategy{builtin: &b}
		e := registry.Strategy{
			Key: b.Key(), Kind: b.Kind, Source: registry.SourceBuiltin, Name: b.Name, Description: b.Description,
			Formula: b.Formula, Copyable: b.Copyable, Homeable: b.Homeable,
		}
		switch b.Kind {
		case registry.KindRule:
			r.specHash = store.CustomSpecVersion(*b.Custom)
			e.Target, e.Summary, e.Execution = ruleTarget(*b.Custom, env.names), registry.RuleSummary(*b.Custom), registry.Execution(b.Custom.ExecLag, b.Custom.CostBps)
		case registry.KindRotation:
			r.specHash = store.CustomSpecVersion(backtest.CustomSpec{Rotation: b.Rotation})
			e.Target, e.Summary, e.Execution = rotationTarget(*b.Rotation), registry.RotationSummary(*b.Rotation, env.names), registry.Execution(1, b.Rotation.CostBps)
		}
		if b.Summary != "" {
			e.Summary = b.Summary
		}
		e.Uses = registry.Uses(b.Kind, b.Custom)
		r.env = e
		out = append(out, r)
	}
	for i := range customs {
		c := customs[i]
		meta := metas[c.ID]
		r := &resolvedStrategy{custom: &c, since: ""}
		e := registry.Strategy{
			Key: registry.KeyPrefixCustom + strconv.FormatInt(c.ID, 10), Source: meta.Source, Name: c.Name, Description: c.Description,
			Editable: true, Copyable: true, Origin: decodeOrigin(meta.Origin), CreatedAt: c.CreatedAt, UpdatedAt: c.UpdatedAt,
		}
		if e.Source != registry.SourceAI {
			e.Source = registry.SourceUser
		}
		r.specHash = store.CustomSpecVersion(c.Spec)
		if c.Spec.Rotation != nil {
			e.Kind = registry.KindRotation
			e.Target, e.Summary, e.Execution = rotationTarget(*c.Spec.Rotation), registry.RotationSummary(*c.Spec.Rotation, env.names), registry.Execution(1, c.Spec.Rotation.CostBps)
			e.Uses = registry.Uses(e.Kind, nil)
		} else {
			e.Kind = registry.KindRule
			e.Target, e.Summary, e.Execution = ruleTarget(c.Spec, env.names), registry.RuleSummary(c.Spec), registry.Execution(c.Spec.ExecLag, c.Spec.CostBps)
			e.Uses = registry.Uses(e.Kind, &c.Spec)
		}
		r.env = e
		out = append(out, r)
	}
	for i := range mfs {
		m := mfs[i]
		meta := mfMetas[m.ID]
		r := &resolvedStrategy{mf: &m, specHash: store.MultiFactorSpecVersion(m.Spec), since: m.CreatedAt}
		e := registry.Strategy{
			Key: registry.KeyPrefixMF + strconv.FormatInt(m.ID, 10), Kind: registry.KindMultiFactor, Source: meta.Source, Name: m.Name,
			PresetID: m.Spec.PresetID,
			Editable: true, Copyable: true, Origin: decodeOrigin(meta.Origin), CreatedAt: m.CreatedAt, UpdatedAt: m.UpdatedAt,
			Target: &registry.Target{Kind: "market", Name: "全市场"}, Summary: registry.MultiFactorSummary(m.Spec),
			Execution: registry.Execution(1, m.Spec.CostBps), Uses: registry.Uses(registry.KindMultiFactor, nil),
		}
		if e.Source != registry.SourceAI {
			e.Source = registry.SourceUser
		}
		r.env = e
		out = append(out, r)
	}
	for i := range thermos {
		r := thermoUser(thermos[i], env.homeVersion)
		if e := &r.env; !e.Home {
			versions, err := s.store.StrategyVersions(ctx, e.Key, "")
			if err != nil {
				return nil, nil, err
			}
			for _, v := range versions {
				if v.SpecVersion == env.homeVersion {
					e.HomeStale = true
				}
			}
		}
		out = append(out, r)
	}
	if err := s.finishStrategies(ctx, out, env); err != nil {
		return nil, nil, err
	}
	return out, env, nil
}

// thermoBuiltin 是一条内置大盘择时的信封。能设为首页在用的按参数版本认“首页在用”；温度计信号持仓只作参照。
func thermoBuiltin(b registry.Builtin, homeVersion string) *resolvedStrategy {
	r := &resolvedStrategy{builtin: &b, params: b.Params, line: b.Line, specHash: b.Params.Version()}
	r.env = registry.Strategy{
		Key: b.Key(), Kind: b.Kind, Source: registry.SourceBuiltin, Name: b.Name, Description: b.Description,
		Formula: b.Formula, Copyable: b.Copyable, Homeable: b.Homeable, Home: b.Homeable && r.specHash == homeVersion,
		Target: &thermoTarget, Summary: registry.ThermoSummary(*b.Params), Execution: registry.Execution(thermoStatExecLag, thermoStatCostBps),
		Uses: registry.Uses(b.Kind, nil),
	}
	if b.Summary != "" {
		r.env.Summary = b.Summary
	}
	return r
}

// thermoUser 是一条用户大盘择时的信封。
func thermoUser(t store.ThermoStrategy, homeVersion string) *resolvedStrategy {
	r := &resolvedStrategy{thermo: &t, params: &t.Params, specHash: t.Version, line: registry.LineLayered}
	if t.Params.Position.Rule == engine.PositionRuleValuation {
		r.line = registry.LineValuation
	}
	r.env = registry.Strategy{
		Key: registry.KeyPrefixThermo + t.SID, Kind: registry.KindThermo, Source: registry.SourceUser, Name: t.Name, Editable: true, Copyable: true, Homeable: true,
		Target: &thermoTarget, Summary: registry.ThermoSummary(t.Params), Execution: registry.Execution(thermoStatExecLag, thermoStatCostBps),
		Uses: registry.Uses(registry.KindThermo, nil), Home: t.Version == homeVersion, CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt,
	}
	return r
}

// finishStrategies 补上各类策略共有的字段：版本、隐藏、绑定和上线记录。
func (s *Server) finishStrategies(ctx context.Context, rs []*resolvedStrategy, env *strategyEnv) error {
	// v6-W1b：上线记录（按当前版本统计 strategy 信号，20 日口径）。没绑模拟盘、也没有记录时保持 null（界面写“未跟踪”）。
	cal := job.NewTrackCalendar(s.store)
	for _, r := range rs {
		e := &r.env
		e.KindLabel = registry.KindLabel(e.Kind)
		e.SpecVersion = registry.SpecVersion(e.Kind, r.specHash, e.Uses, env.homeVersion)
		e.Hidden = env.hidden[e.Key]
		e.Bindings = []registry.Binding{}
		for _, b := range env.bindings[e.Key] {
			e.Bindings = append(e.Bindings, registry.Binding{AccountID: b.AccountID, AccountName: b.AccountName, AllocPct: b.AllocPct, Mode: b.Mode})
		}
		live, err := job.LiveStrategyRecord(ctx, s.store, cal, e.Key, e.SpecVersion, len(e.Bindings) > 0, job.TrackDefaultHorizon)
		if err != nil {
			return err
		}
		if live.Tracking || live.Recorded > 0 {
			if e.Live, err = json.Marshal(live); err != nil {
				return err
			}
		}
	}
	return nil
}

// loadHomeStrategy 只组装首页在用的那条策略（首屏用，不去查别的策略）；内置的优先，和策略库的先后一致。没有对应的返回 errStrategyNotFound。
func (s *Server) loadHomeStrategy(ctx context.Context) (*resolvedStrategy, error) {
	home, err := s.store.ActiveParams(ctx, s.now())
	if err != nil {
		return nil, err
	}
	env := &strategyEnv{homeVersion: home.Version()}
	var found *resolvedStrategy
	for _, b := range registry.Builtins() {
		if b.Kind == registry.KindThermo && b.Homeable && b.Params.Version() == env.homeVersion {
			found = thermoBuiltin(b, env.homeVersion)
			break
		}
	}
	if found == nil {
		thermos, err := s.store.ThermoStrategies(ctx)
		if err != nil {
			return nil, err
		}
		i := slices.IndexFunc(thermos, func(t store.ThermoStrategy) bool { return t.Version == env.homeVersion })
		if i < 0 {
			return nil, errStrategyNotFound
		}
		found = thermoUser(thermos[i], env.homeVersion)
	}
	if env.hidden, err = s.store.HiddenStrategies(ctx); err != nil {
		return nil, err
	}
	if env.bindings, err = s.store.StrategyBindings(ctx); err != nil {
		return nil, err
	}
	return found, s.finishStrategies(ctx, []*resolvedStrategy{found}, env)
}

var errStrategyNotFound = errors.New("策略不存在")

func (s *Server) findStrategy(ctx context.Context, key string) (*resolvedStrategy, *strategyEnv, []*resolvedStrategy, error) {
	if _, err := registry.ParseKey(key); err != nil {
		return nil, nil, nil, errStrategyNotFound
	}
	all, env, err := s.loadStrategies(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	for _, r := range all {
		if r.env.Key == key {
			return r, env, all, nil
		}
	}
	return nil, nil, nil, errStrategyNotFound
}

func (s *Server) writeStrategyLookupErr(w http.ResponseWriter, err error) {
	if errors.Is(err, errStrategyNotFound) {
		writeErr(w, http.StatusNotFound, "策略不存在")
		return
	}
	writeInternal(w, http.StatusInternalServerError, err)
}

func (r *resolvedStrategy) autoBound() bool {
	return slices.ContainsFunc(r.env.Bindings, func(b registry.Binding) bool { return b.Mode == store.SimFollowAuto })
}

// 自动模拟还要拿到体检结论。温度计无需体检，其他策略保留原有摘要缓存规则。
func (r *resolvedStrategy) statFresh(date string) bool {
	return !r.env.Pending && r.env.Backtest != nil && (r.mf != nil || r.env.Backtest.DataTo == date) &&
		(!r.autoBound() || r.env.Kind == registry.KindThermo || len(r.env.Check) > 0)
}

// 补齐全收益后优先更新自动模拟。其他方案在打开策略库时按版本排队。
func (s *Server) totalReturnUpdated(ctx context.Context) {
	s.invalidateDataHealth()
	items, _, err := s.loadStrategies(ctx)
	if err != nil {
		log.Printf("补齐对照后读取多因子策略失败：%v", err)
		return
	}
	date, err := s.store.StrategyDataDate(ctx)
	if err != nil {
		log.Printf("补齐对照后读取行情日期失败：%v", err)
		return
	}
	var jobs []strategyStatJob
	for _, it := range items {
		if it.mf != nil && it.autoBound() {
			jobs = append(jobs, strategyStatJob{key: it.env.Key, specVersion: it.env.SpecVersion, dataDate: date, kind: it.env.Kind, auto: true, wake: true})
		}
	}
	s.enqueueStrategyStats(jobs)
}

// 自动模拟在收盘时必须有有效体检，升级后不能依赖用户打开策略库才重算。
func (s *Server) refreshAutoStrategyStats(ctx context.Context) {
	bindings, err := s.store.AllSimBindings(ctx)
	if err != nil {
		log.Printf("读取自动跟踪绑定失败：%v", err)
		return
	}
	if !slices.ContainsFunc(bindings, func(b store.SimBinding) bool { return b.Mode == store.SimFollowAuto }) {
		return
	}
	date, err := s.store.StrategyDataDate(ctx)
	if err != nil {
		log.Printf("读取自动跟踪数据日期失败：%v", err)
		return
	}
	var jobs []strategyStatJob
	for _, b := range bindings {
		if b.Mode != store.SimFollowAuto {
			continue
		}
		def, err := job.ResolveStrategy(ctx, s.store, b.StrategyKey, s.now())
		if err != nil {
			log.Printf("自动跟踪策略 %s 重算排队失败：%v", b.StrategyKey, err)
			continue
		}
		if def.Check == job.CheckUpdating || def.Check == job.CheckNone || def.Kind == registry.KindMultiFactor && !s.strategyStatFresh(ctx, def.Key, date) {
			jobs = append(jobs, strategyStatJob{key: def.Key, specVersion: def.SpecVersion, dataDate: date, kind: def.Kind, auto: true})
		}
	}
	s.enqueueStrategyStats(jobs)
}

// attachStrategyStats 把 strategy_stat 里当前版本、当前数据日期的摘要挂到信封上；没有或过期的放进后台队列，字段保持 null。
func (s *Server) attachStrategyStats(ctx context.Context, rs []*resolvedStrategy, enqueue bool) (string, error) {
	dataDate, err := s.store.StrategyDataDate(ctx)
	if err != nil {
		return "", err
	}
	versions := make(map[string]string, len(rs))
	for _, r := range rs {
		versions[r.env.Key] = r.env.SpecVersion
	}
	stats, err := s.store.CurrentStrategyStats(ctx, versions)
	if err != nil {
		return "", err
	}
	var progress job.TotalReturnProgress
	if s.runner != nil && slices.ContainsFunc(rs, func(r *resolvedStrategy) bool { return r.mf != nil }) {
		progress, err = s.runner.BacktestBenchmark(ctx)
		if err != nil {
			return "", err
		}
	}
	var jobs []strategyStatJob
	for _, r := range rs {
		st, ok := stats[r.env.Key]
		if ok && !st.Outdated {
			if r.mf != nil && (st.Refresh || st.Stale || st.DataTo != dataDate) {
				r.env.Pending = true
				if st.Stale {
					r.env.PendingNote = "数据有更正，正在重算"
				}
			}
			// v7-W5：同一版本、旧数据日期的摘要也先挂上（卡片写“数据截至 mm-dd · 正在更新”），不让卡片在重算期间空着；
			// 回测摘要里的 dataTo 就是它的数据日期，页面据此区分。
			var bt registry.BacktestSummary
			if string(st.Backtest) != "null" && json.Unmarshal(st.Backtest, &bt) == nil {
				if bt.DataTo == "" && r.mf == nil {
					bt.DataTo = st.DataTo
				}
				// 旧版大盘择时摘要缺少同次回测的基准回撤。样本不足的结果无需重算。
				if r.env.Kind == registry.KindThermo && bt.Available && bt.BenchMaxDD == nil {
					st.Outdated = true
				} else {
					r.env.Backtest = &bt
				}
				if spec := r.customSpec(); spec != nil && spec.Benchmark != "" {
					// 旧版失败摘要没有基准字段。提前入库的行情也须等市场定稿才能用于回测。
					if len(bt.IndexRows) == 0 {
						r.env.Backtest = nil
					}
					computed, _ := time.Parse(time.RFC3339, bt.ComputedAt)
					for code := range bt.IndexRows {
						prev := job.StrategyFinalDate(code, computed)
						if (spec.To == "" || spec.To > prev) && prev < job.StrategyFinalDate(code, s.now()) {
							r.env.Backtest = nil
							break
						}
					}
				}
			}
			if !st.Outdated && !st.CheckStale && string(st.Check) != "null" && len(st.Check) > 0 {
				r.env.Check = st.Check
			}
		}
		if r.mf != nil {
			window, err := progress.ForMarket(ctx, s.store, r.mf.Spec)
			if err != nil {
				return "", err
			}
			r.benchmarkGap = window.For(r.mf.Spec.From, r.mf.Spec.To)
			if msg := r.benchmarkGap; msg != "" {
				r.env.Backtest, r.env.Check = nil, nil
				r.env.Pending, r.env.PendingNote = true, msg
				continue
			}
		}
		if enqueue && !r.statFresh(dataDate) {
			r.env.Pending = true
			if st.Outdated {
				r.env.PendingNote = job.StrategyUpdatingText
			}
			jobs = append(jobs, strategyStatJob{auto: r.autoBound(), key: r.env.Key, specVersion: r.env.SpecVersion, dataDate: dataDate, kind: r.env.Kind})
		}
	}
	s.enqueueStrategyStats(jobs)
	if len(jobs) > 0 {
		if note := s.strategyStatPendingNote(); note != "" {
			for _, r := range rs {
				if r.env.Pending && r.env.PendingNote == "" {
					r.env.PendingNote = note
				}
			}
		}
	}
	return dataDate, nil
}

// strategyStatPendingNote 是排队时的一句说明：数据同步或收盘打分正在跑时，摘要要等它结束（见 waitForIdleJobs）。
func (s *Server) strategyStatPendingNote() string {
	if s.runner == nil {
		return ""
	}
	if c := s.runner.Current(); c != nil && c.State == "running" {
		return "数据同步进行中，同步完自动计算"
	}
	return ""
}

// GET /api/strategies?hidden=0|1：列表。默认不含已隐藏的；hidden=1 时一并返回（每项带 hidden 标记）。不同步跑回测。
func (s *Server) listStrategies(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	forBinding := r.URL.Query().Get("forBinding") == "1"
	if !forBinding {
		if err := s.store.SyncStrategyRegistryIfChanged(ctx); err != nil {
			log.Printf("web: strategy registry sync: %v", err)
		}
	}
	all, env, err := s.loadStrategies(ctx)
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	includeHidden := r.URL.Query().Get("hidden") == "1"
	items := make([]*resolvedStrategy, 0, len(all))
	hidden := 0
	for _, it := range all {
		if it.env.Hidden {
			hidden++
			if !includeHidden {
				continue
			}
		}
		items = append(items, it)
	}
	dataDate, err := s.attachStrategyStats(ctx, items, !forBinding)
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	out := make([]registry.Strategy, len(items))
	for i, it := range items {
		out[i] = it.env
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out, "hiddenCount": hidden, "dataDate": dataDate, "homeVersion": env.homeVersion})
}

// GET /api/strategies/home：首页在用的那条策略。首页仓位建议的依据用它，和策略库卡片是同一份数据；没有对应的策略时 404。
func (s *Server) homeStrategy(w http.ResponseWriter, r *http.Request) {
	it, err := s.loadHomeStrategy(r.Context())
	if errors.Is(err, errStrategyNotFound) {
		writeErr(w, http.StatusNotFound, "首页在用的参数没有对应的策略")
		return
	}
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	s.writeStrategy(w, r, it)
}

// GET /api/strategies/{key}：单条，含完整 spec、formula、uses。
func (s *Server) getStrategy(w http.ResponseWriter, r *http.Request) {
	it, _, _, err := s.findStrategy(r.Context(), r.PathValue("key"))
	if err != nil {
		s.writeStrategyLookupErr(w, err)
		return
	}
	if it.mf != nil && r.URL.Query().Get("check") == "1" {
		if _, err := s.attachStrategyStats(r.Context(), []*resolvedStrategy{it}, false); err != nil {
			writeInternal(w, http.StatusInternalServerError, err)
			return
		}
		state, reason := s.multiFactorCheckState(it)
		writeJSON(w, http.StatusOK, map[string]any{"state": state, "reason": reason, "check": it.env.Check, "specVersion": it.env.SpecVersion})
		return
	}
	s.writeStrategy(w, r, it)
}

func (s *Server) writeStrategy(w http.ResponseWriter, r *http.Request, it *resolvedStrategy) {
	if _, err := s.attachStrategyStats(r.Context(), []*resolvedStrategy{it}, true); err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	it.env.Spec = it.specJSON()
	writeJSON(w, http.StatusOK, it.env)
}

func validStrategyName(name string) (string, bool) {
	name = strings.TrimSpace(name)
	return name, name != "" && len([]rune(name)) <= 40
}

// copyName 是“原名（副本）”，超过 40 个字时截短原名。
func copyName(name string) string {
	const suffix = "（副本）"
	runes := []rune(name)
	if limit := 40 - len([]rune(suffix)); len(runes) > limit {
		runes = runes[:limit]
	}
	return string(runes) + suffix
}

type strategyWriteRequest struct {
	Kind        string           `json:"kind"`
	Name        *string          `json:"name"`
	Description *string          `json:"description"`
	Spec        json.RawMessage  `json:"spec"`
	Note        string           `json:"note"`
	Origin      *registry.Origin `json:"origin"`
}

func decodeStrategyWrite(w http.ResponseWriter, r *http.Request) (strategyWriteRequest, bool) {
	var req strategyWriteRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "策略格式无效")
		return req, false
	}
	if len([]rune(req.Note)) > 200 {
		writeErr(w, http.StatusBadRequest, "版本备注不能超过 200 个字")
		return req, false
	}
	return req, true
}

// strategySpecError 是 spec 校验失败（400）。
type strategySpecError struct{ msg string }

func (e strategySpecError) Error() string { return e.msg }

func specErr(format string, args ...any) error {
	return strategySpecError{fmt.Sprintf(format, args...)}
}

// parseRuleSpec 按 kind=rule 校验 spec：不含轮动；AI 来源不得带插件或加密标的。
func parseRuleSpec(raw json.RawMessage, source string) (backtest.CustomSpec, error) {
	var spec backtest.CustomSpec
	if err := json.Unmarshal(raw, &spec); err != nil {
		return spec, specErr("条件择时规则格式无效")
	}
	if spec.Rotation != nil {
		return spec, specErr("条件择时策略不能包含轮动配置，请用 kind=rotation")
	}
	if source == registry.SourceAI && (spec.Plugin != "" || spec.Target.IsCrypto()) {
		return spec, specErr("AI 生成的策略不能使用外部插件或加密标的")
	}
	if err := backtest.ValidateCustomSpec(&spec); err != nil {
		return spec, specErr("%s", err.Error())
	}
	return spec, nil
}

func parseRotationSpec(raw json.RawMessage) (backtest.RotationSpec, error) {
	var spec backtest.RotationSpec
	if err := json.Unmarshal(raw, &spec); err != nil {
		return spec, specErr("轮动策略参数格式无效")
	}
	if err := backtest.ValidateRotationSpec(&spec); err != nil {
		return spec, specErr("%s", err.Error())
	}
	return spec, nil
}

func parseMultiFactorSpec(raw json.RawMessage) (backtest.MultiFactorSpec, error) {
	var spec backtest.MultiFactorSpec
	if err := json.Unmarshal(raw, &spec); err != nil {
		return spec, specErr("多因子方案格式无效")
	}
	if err := spec.Validate(); err != nil {
		return spec, specErr("%s", err.Error())
	}
	return spec, nil
}

// parseThermoSpec 以 base 为底合并 spec（只提交改动的字段即可）并校验。
//
// engine.Params 里有两个 omitempty 字段的空值是有含义的：position.rule 为空 = 分层持仓，valuationMode 为空 = ERP。
// 完整序列化出来的参数（比如复制、或把 GET 到的 spec 改完再提交）缺这两个键表示“空”，不能从合并底继承（与 #121 同一类问题）。
// 判断“完整”：position 对象里带 baseCheap 就视为完整的仓位参数，缺 rule 即分层；顶层带 valuationWindow 就视为完整参数，
// 缺 valuationMode 即 ERP。只提交个别字段（如 {"cheapBelow":25}）时这两个字段沿用合并底。
func parseThermoSpec(raw json.RawMessage, base engine.Params) (engine.Params, error) {
	p := base
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &p); err != nil {
			return p, specErr("温度计参数格式无效")
		}
		var probe struct {
			ValuationMode   *string `json:"valuationMode"`
			ValuationWindow *int    `json:"valuationWindow"`
			Position        *struct {
				BaseCheap *float64 `json:"baseCheap"`
				Rule      *string  `json:"rule"`
			} `json:"position"`
		}
		if err := json.Unmarshal(raw, &probe); err != nil {
			return p, specErr("温度计参数格式无效")
		}
		if probe.ValuationWindow != nil && probe.ValuationMode == nil {
			p.ValuationMode = ""
		}
		if probe.Position != nil && probe.Position.BaseCheap != nil && probe.Position.Rule == nil {
			p.Position.Rule = engine.PositionRuleLayered
		}
	}
	if err := p.Validate(); err != nil {
		return p, specErr("%s", err.Error())
	}
	return p, nil
}

func originJSON(o *registry.Origin) json.RawMessage {
	if o == nil || o.Empty() {
		return nil
	}
	b, _ := json.Marshal(o)
	return b
}

// createStrategyOf 按 kind 新建一条用户策略并返回 key。
func (s *Server) createStrategyOf(ctx context.Context, kind, name, description string, raw json.RawMessage, origin *registry.Origin, source string) (string, error) {
	if source == registry.SourceAI && kind != registry.KindRule && kind != registry.KindRotation {
		return "", specErr("AI 只能生成条件择时和轮动两类策略")
	}
	now := s.now()
	switch kind {
	case registry.KindRule:
		spec, err := parseRuleSpec(raw, source)
		if err != nil {
			return "", err
		}
		id, err := s.store.CreateCustomStrategy(ctx, store.CustomStrategyItem{Name: name, Description: description, Spec: spec}, source, originJSON(origin), now)
		return registry.KeyPrefixCustom + strconv.FormatInt(id, 10), err
	case registry.KindRotation:
		spec, err := parseRotationSpec(raw)
		if err != nil {
			return "", err
		}
		id, err := s.store.CreateCustomStrategy(ctx, store.CustomStrategyItem{Name: name, Description: description, Spec: backtest.CustomSpec{Rotation: &spec}}, source, originJSON(origin), now)
		return registry.KeyPrefixCustom + strconv.FormatInt(id, 10), err
	case registry.KindMultiFactor:
		spec, err := parseMultiFactorSpec(raw)
		if err != nil {
			return "", err
		}
		saved, err := s.store.SaveMultiFactorStrategy(ctx, store.MultiFactorStrategy{Name: name, Spec: spec}, now)
		if err != nil {
			return "", err
		}
		if err := s.store.SetMultiFactorOrigin(ctx, saved, source, originJSON(origin), "", now); err != nil {
			return "", err
		}
		return registry.KeyPrefixMF + strconv.FormatInt(saved.ID, 10), nil
	case registry.KindThermo:
		p, err := parseThermoSpec(raw, engine.CalibratedParams())
		if err != nil {
			return "", err
		}
		sid, err := s.store.CreateThermoStrategy(ctx, name, p, originJSON(origin), now)
		return registry.KeyPrefixThermo + sid, err
	}
	return "", specErr("未知的策略类型：%s", kind)
}

func (s *Server) writeStrategyWriteErr(w http.ResponseWriter, err error) {
	var se strategySpecError
	switch {
	case errors.As(err, &se):
		writeErr(w, http.StatusBadRequest, se.msg)
	case errors.Is(err, sql.ErrNoRows), errors.Is(err, errStrategyNotFound):
		writeErr(w, http.StatusNotFound, "策略不存在")
	default:
		writeInternal(w, http.StatusInternalServerError, err)
	}
}

func (s *Server) respondStrategy(w http.ResponseWriter, r *http.Request, code int, key string) {
	it, _, _, err := s.findStrategy(r.Context(), key)
	if err != nil {
		s.writeStrategyLookupErr(w, err)
		return
	}
	if _, err := s.attachStrategyStats(r.Context(), []*resolvedStrategy{it}, true); err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	it.env.Spec = it.specJSON()
	writeJSON(w, code, map[string]any{"key": key, "strategy": it.env})
}

// POST /api/strategies：新建用户策略 {kind, name, spec, origin?}。服务端按 kind 校验 spec。
func (s *Server) createStrategy(w http.ResponseWriter, r *http.Request) {
	req, ok := decodeStrategyWrite(w, r)
	if !ok {
		return
	}
	if !slices.Contains(registry.Kinds, req.Kind) {
		writeErr(w, http.StatusBadRequest, "策略类型须为 thermo、rule、rotation 或 multifactor")
		return
	}
	var name string
	if req.Name != nil {
		name, ok = validStrategyName(*req.Name)
	} else {
		ok = false
	}
	if !ok {
		writeErr(w, http.StatusBadRequest, "策略名称须为 1–40 个字符")
		return
	}
	source := registry.SourceUser
	if req.Origin != nil {
		switch req.Origin.Type {
		case "", "template", "copy":
		case "ai":
			source = registry.SourceAI
		default:
			writeErr(w, http.StatusBadRequest, "来历类型须为 template、copy 或 ai")
			return
		}
		if len([]rune(req.Origin.Text)) > 500 {
			writeErr(w, http.StatusBadRequest, "生成策略的原话不能超过 500 个字")
			return
		}
	}
	// v7-W5：规则是模型产出的（草稿接口记过指纹），不管请求里写的来源是什么，一律记为 AI。
	origin := req.Origin
	if source != registry.SourceAI {
		if model, ok := s.aiDraftSpecModel(r.Context(), specFingerprintFor(req.Kind, req.Spec)); ok {
			source = registry.SourceAI
			forced := registry.Origin{Type: "ai", Model: model}
			if origin != nil {
				forced.Text = origin.Text
			}
			origin = &forced
		}
	}
	description := ""
	if req.Description != nil {
		description = strings.TrimSpace(*req.Description)
	}
	key, err := s.createStrategyOf(r.Context(), req.Kind, name, description, req.Spec, origin, source)
	if err != nil {
		s.writeStrategyWriteErr(w, err)
		return
	}
	s.audit(r.Context(), "strategy.create", key, map[string]any{"kind": req.Kind, "name": name, "source": source})
	s.respondStrategy(w, r, http.StatusCreated, key)
}

// PUT /api/strategies/{key}：修改名称或 spec。内置返回 403；spec 变了就写一行 strategy_version。
func (s *Server) updateStrategy(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("key")
	it, _, _, err := s.findStrategy(r.Context(), key)
	if err != nil {
		s.writeStrategyLookupErr(w, err)
		return
	}
	if it.builtin != nil {
		writeErr(w, http.StatusForbidden, "内置策略只读：请先“复制并修改”，在副本上改")
		return
	}
	req, ok := decodeStrategyWrite(w, r)
	if !ok {
		return
	}
	if req.Kind != "" && req.Kind != it.env.Kind {
		writeErr(w, http.StatusBadRequest, "不能修改策略类型")
		return
	}
	name := it.env.Name
	if req.Name != nil {
		if name, ok = validStrategyName(*req.Name); !ok {
			writeErr(w, http.StatusBadRequest, "策略名称须为 1–40 个字符")
			return
		}
	}
	hasSpec := len(req.Spec) > 0 && string(req.Spec) != "null"
	ctx, now := r.Context(), s.now()
	// v7-W5：“我的”策略的新一版不能是模型原样产出的规则（改来源会牵动已有的模拟盘绑定，所以拒绝，让用户另存为 AI 策略）。
	// 规则没变（只改名称、说明或回测区间，或者库里这条本来就和某次模型产出一样）不算“存成 AI 规则”。
	if fp := specFingerprintFor(it.env.Kind, req.Spec); hasSpec && it.env.Source != registry.SourceAI && fp != specFingerprintFor(it.env.Kind, it.specJSON()) {
		if _, ok := s.aiDraftSpecModel(ctx, fp); ok {
			writeErr(w, http.StatusConflict, errAIDraftSpecUpdate)
			return
		}
	}
	switch {
	case it.custom != nil:
		item := *it.custom
		item.Name = name
		if req.Description != nil {
			item.Description = strings.TrimSpace(*req.Description)
		}
		if hasSpec {
			if it.env.Kind == registry.KindRotation {
				spec, err := parseRotationSpec(req.Spec)
				if err != nil {
					s.writeStrategyWriteErr(w, err)
					return
				}
				item.Spec = backtest.CustomSpec{Rotation: &spec}
			} else {
				spec, err := parseRuleSpec(req.Spec, it.env.Source)
				if err != nil {
					s.writeStrategyWriteErr(w, err)
					return
				}
				item.Spec = spec
			}
		}
		_, err = s.store.SaveCustomStrategyNote(ctx, item, req.Note, now)
	case it.mf != nil:
		item := *it.mf
		item.Name = name
		if hasSpec {
			spec, perr := parseMultiFactorSpec(req.Spec)
			if perr != nil {
				s.writeStrategyWriteErr(w, perr)
				return
			}
			item.Spec = spec
		}
		var saved store.MultiFactorStrategy
		if saved, err = s.store.SaveMultiFactorStrategy(ctx, item, now); err == nil {
			_, err = s.store.AppendMultiFactorVersion(ctx, saved, req.Note, now)
		}
	case it.thermo != nil:
		var p *engine.Params
		if hasSpec {
			next, perr := parseThermoSpec(req.Spec, it.thermo.Params)
			if perr != nil {
				s.writeStrategyWriteErr(w, perr)
				return
			}
			p = &next
		}
		_, err = s.store.UpdateThermoStrategy(ctx, it.thermo.SID, &name, p, req.Note, now)
	}
	if err != nil {
		s.writeStrategyWriteErr(w, err)
		return
	}
	s.audit(ctx, "strategy.update", key, map[string]any{"name": name, "spec": hasSpec})
	s.respondStrategy(w, r, http.StatusOK, key)
}

// DELETE /api/strategies/{key}：内置返回 403；有模拟盘绑定或是首页在用的返回 409。
func (s *Server) deleteStrategy(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("key")
	it, _, _, err := s.findStrategy(r.Context(), key)
	if err != nil {
		s.writeStrategyLookupErr(w, err)
		return
	}
	if it.builtin != nil {
		writeErr(w, http.StatusForbidden, "内置策略不能删除；不想看到它可以隐藏")
		return
	}
	if len(it.env.Bindings) > 0 {
		names := make([]string, len(it.env.Bindings))
		for i, b := range it.env.Bindings {
			names[i] = "「" + b.AccountName + "」"
		}
		writeErr(w, http.StatusConflict, "模拟盘账户"+strings.Join(names, "、")+"正在跟踪这条策略，请先解除绑定再删除")
		return
	}
	if it.env.Home {
		writeErr(w, http.StatusConflict, store.ErrStrategyHome.Error())
		return
	}
	ctx := r.Context()
	switch {
	case it.custom != nil:
		err = s.store.DeleteCustomStrategy(ctx, it.custom.ID)
	case it.mf != nil:
		if err = s.store.DeleteMultiFactorStrategy(ctx, it.mf.ID); err == nil {
			err = s.store.ForgetStrategy(ctx, key)
		}
	case it.thermo != nil:
		err = s.store.DeleteThermoStrategy(ctx, it.thermo.SID)
	}
	var inUse *store.StrategyInUseError
	if errors.Is(err, store.ErrStrategyHome) || errors.As(err, &inUse) {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	if err != nil {
		s.writeStrategyWriteErr(w, err)
		return
	}
	s.audit(ctx, "strategy.delete", key, map[string]any{"name": it.env.Name})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// POST /api/strategies/{key}/copy：复制成用户策略（AI 来源的副本仍标为 AI），origin={type:copy, from:key}。返回新 key。
func (s *Server) copyStrategy(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("key")
	it, _, _, err := s.findStrategy(r.Context(), key)
	if err != nil {
		s.writeStrategyLookupErr(w, err)
		return
	}
	if !it.env.Copyable {
		writeErr(w, http.StatusForbidden, "这条内置策略只作参照，不能复制")
		return
	}
	var req struct {
		Name string `json:"name"`
	}
	if r.ContentLength != 0 {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, "复制请求格式无效")
			return
		}
	}
	name := copyName(it.env.Name)
	if strings.TrimSpace(req.Name) != "" {
		var ok bool
		if name, ok = validStrategyName(req.Name); !ok {
			writeErr(w, http.StatusBadRequest, "策略名称须为 1–40 个字符")
			return
		}
	}
	source := registry.SourceUser
	if it.env.Source == registry.SourceAI {
		source = registry.SourceAI
	}
	origin := &registry.Origin{Type: "copy", From: key}
	if it.env.Origin != nil && it.env.Origin.Type == "ai" {
		// 保留生成时的原话与模型，便于追溯；来历类型记为 copy。
		origin.Text, origin.Model, origin.GeneratedAt, origin.DataTo = it.env.Origin.Text, it.env.Origin.Model, it.env.Origin.GeneratedAt, it.env.Origin.DataTo
	}
	var newKey string
	if it.env.Kind == registry.KindThermo {
		// 温度计副本直接用源策略的参数，不经任何合并：副本与原策略逐字段相同，回测也相同。
		p := *it.params
		if err := p.Validate(); err != nil {
			s.writeStrategyWriteErr(w, specErr("%s", err.Error()))
			return
		}
		var sid string
		sid, err = s.store.CreateThermoStrategy(r.Context(), name, p, originJSON(origin), s.now())
		newKey = registry.KeyPrefixThermo + sid
	} else {
		newKey, err = s.createStrategyOf(r.Context(), it.env.Kind, name, it.env.Description, it.specJSON(), origin, source)
	}
	if err != nil {
		s.writeStrategyWriteErr(w, err)
		return
	}
	s.audit(r.Context(), "strategy.copy", newKey, map[string]any{"from": key, "name": name})
	s.respondStrategy(w, r, http.StatusCreated, newKey)
}

// PATCH /api/strategies/{key}/pref：{hidden}。隐藏状态存在服务端，换浏览器也不再出现。
func (s *Server) setStrategyPref(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("key")
	if _, _, _, err := s.findStrategy(r.Context(), key); err != nil {
		s.writeStrategyLookupErr(w, err)
		return
	}
	var req struct {
		Hidden *bool `json:"hidden"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil || req.Hidden == nil {
		writeErr(w, http.StatusBadRequest, "请指定是否隐藏")
		return
	}
	if err := s.store.SetStrategyHidden(r.Context(), key, *req.Hidden, s.now()); err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	s.audit(r.Context(), "strategy.pref", key, map[string]any{"hidden": *req.Hidden})
	writeJSON(w, http.StatusOK, map[string]any{"key": key, "hidden": *req.Hidden})
}

type strategyVersionView struct {
	SpecVersion string                    `json:"specVersion"`
	Current     bool                      `json:"current"`
	Note        string                    `json:"note"`
	Origin      *registry.Origin          `json:"origin"`
	CreatedAt   string                    `json:"createdAt"`
	Spec        json.RawMessage           `json:"spec"`
	Backtest    *registry.BacktestSummary `json:"backtest"`
	// Stale：这一版的摘要是按旧数据日期算的（backtest.dataTo 不是当前数据日期），不要和当前版直接比数字。
	Stale bool `json:"stale"`
}

// GET /api/strategies/{key}/versions：版本列表（旧的在前），每版的回测摘要取自 strategy_stat（可能是旧数据日期算的，见 backtest.dataTo）。
func (s *Server) strategyVersions(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("key")
	it, _, _, err := s.findStrategy(r.Context(), key)
	if err != nil {
		s.writeStrategyLookupErr(w, err)
		return
	}
	var versions []store.StrategyVersion
	if it.builtin != nil {
		versions = []store.StrategyVersion{{Key: key, SpecVersion: it.specHash, Spec: it.specJSON(), Note: "内置"}}
	} else if versions, err = s.store.StrategyVersions(r.Context(), key, it.since); err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	stats, err := s.store.StrategyStats(r.Context(), []string{key})
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	dataDate, err := s.store.StrategyDataDate(r.Context())
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	out := make([]strategyVersionView, len(versions))
	for i, v := range versions {
		view := strategyVersionView{SpecVersion: v.SpecVersion, Current: v.SpecVersion == it.specHash, Note: v.Note,
			Origin: decodeOrigin(v.Origin), CreatedAt: v.CreatedAt, Spec: v.Spec}
		for _, st := range stats[key] { // 新的在前：取这一版最近算过的摘要
			if registry.SpecHashOf(st.SpecVersion) != v.SpecVersion || string(st.Backtest) == "null" {
				continue
			}
			var bt registry.BacktestSummary
			if json.Unmarshal(st.Backtest, &bt) == nil {
				view.Backtest, view.Stale = &bt, st.Stale || st.DataTo != dataDate
				break
			}
		}
		out[i] = view
	}
	writeJSON(w, http.StatusOK, map[string]any{"key": key, "specVersion": it.env.SpecVersion, "dataDate": dataDate, "versions": out})
}

// ---- activate（仅 thermo） ----

type strategyImpact struct {
	ID    string   `json:"id"`
	Text  string   `json:"text"`
	Items []string `json:"items,omitempty"`
}

// strategyImpacts 是“设为首页在用”的影响清单（5 项）。“用到大盘温度”的计数与信封的 uses 同一个函数，内置策略也算。
func strategyImpacts(all []*resolvedStrategy) []strategyImpact {
	var names []string
	for _, r := range all {
		if r.env.Kind != registry.KindThermo && slices.Contains(r.env.Uses, registry.UsesThermo) {
			names = append(names, r.env.Name)
		}
	}
	return []strategyImpact{
		{ID: "home", Text: "首页仓位建议按这套参数算"},
		{ID: "portfolio", Text: "持仓页“按首页建议调整总仓位”按这套参数算"},
		{ID: "push", Text: "收盘后的底部、顶部信号、估值档推送，以及带温度条件的告警，按这套参数算"},
		{ID: "strategies", Text: fmt.Sprintf("有 %d 条策略用到大盘温度，会跟着变", len(names)), Items: names},
		{ID: "live", Text: "信号表现里仓位、择时两行的上线记录按新版本另计；现有记录保留，切回来接着累计"},
	}
}

// POST /api/strategies/{key}/activate：不带 confirm 时只返回影响清单；带 confirm=true 才设为首页在用并重算得分与信号。
func (s *Server) activateStrategy(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("key")
	it, env, all, err := s.findStrategy(r.Context(), key)
	if err != nil {
		s.writeStrategyLookupErr(w, err)
		return
	}
	if it.env.Kind != registry.KindThermo {
		writeErr(w, http.StatusBadRequest, "只有大盘择时策略能设为首页在用")
		return
	}
	if !it.env.Homeable {
		writeErr(w, http.StatusForbidden, "这条内置策略只作参照，不能设为首页在用")
		return
	}
	var req struct {
		Confirm bool `json:"confirm"`
	}
	if r.ContentLength != 0 {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, "请求格式无效")
			return
		}
	}
	out := map[string]any{
		"key": key, "name": it.env.Name, "version": it.specHash, "homeVersion": env.homeVersion,
		"alreadyHome": it.env.Home, "impacts": strategyImpacts(all), "activated": false,
	}
	if !req.Confirm || it.env.Home {
		writeJSON(w, http.StatusOK, out)
		return
	}
	if err := s.store.SaveParams(r.Context(), it.env.Name, *it.params, true, s.now()); err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	if _, err := job.Score(r.Context(), s.store, s.hub, market.CN, s.now()); err != nil {
		writeInternal(w, http.StatusInternalServerError, fmt.Errorf("已设为首页在用，但重算失败：%w", err))
		return
	}
	s.invalidateModelHealth()
	s.audit(r.Context(), "strategy.activate", key, map[string]any{"version": it.specHash, "from": env.homeVersion})
	out["activated"], out["homeVersion"] = true, it.specHash
	writeJSON(w, http.StatusOK, out)
}

// ---- 卡片摘要：后台排队计算（列表接口不同步跑回测） ----

// strategyStatJob 是一条摘要任务；kind 只用来排序（多因子一条要几分钟，排在其余之后，v7-W5）。
type strategyStatJob struct {
	key, specVersion, dataDate, kind string
	auto                             bool
	retries                          int
	wake                             bool
	lastFailure                      statFailure
}

// slow 报告这条任务是不是慢的那一类（多因子：每期要读全市场截面）。
func (j strategyStatJob) slow() bool { return j.kind == registry.KindMultiFactor }

// 自动跟踪优先，同组内把快的排在多因子之前。
func orderStrategyStatJobs(jobs []strategyStatJob) {
	slices.SortStableFunc(jobs, func(a, b strategyStatJob) int {
		switch {
		case a.auto != b.auto:
			if a.auto {
				return -1
			}
			return 1
		case a.slow() == b.slow():
			return 0
		case b.slow():
			return -1
		}
		return 1
	})
}

func (j strategyStatJob) id() string {
	id := j.key + "|" + j.specVersion
	if j.slow() {
		return id
	}
	return id + "|" + j.dataDate
}

type strategyStatQueue struct {
	mu      sync.Mutex
	pending []strategyStatJob
	queued  map[string]bool
	wake    map[string]chan struct{}
	failed  map[string]statFailure
	running bool
	// current 是后台工作者正在算的任务 id（v7-W5：“立即计算”遇到同一条正在算时不再另开一份）。
	current string
}

type statFailure struct{ version, reason string }

var strategyStatQueues sync.Map // *Server → *strategyStatQueue

const strategyStatQueueMax = 200

func (s *Server) strategyStatQueue() *strategyStatQueue {
	q, _ := strategyStatQueues.LoadOrStore(s, &strategyStatQueue{queued: map[string]bool{}, wake: map[string]chan struct{}{}, failed: map[string]statFailure{}})
	return q.(*strategyStatQueue)
}

// 返回每个任务是否已在队列中，显式请求体检时只有确实排上队才回 202。
func (s *Server) enqueueStrategyStats(jobs []strategyStatJob) bool {
	if len(jobs) == 0 {
		return false
	}
	q := s.strategyStatQueue()
	q.mu.Lock()
	var versions map[string]string
	if len(q.failed) > 0 && slices.ContainsFunc(jobs, strategyStatJob.slow) {
		q.mu.Unlock()
		keys := make([]string, 0, len(jobs))
		for _, j := range jobs {
			keys = append(keys, j.key)
		}
		versions, _ = s.store.MultiFactorCheckVersions(context.Background(), keys...)
		q.mu.Lock()
	}
	accepted := true
	for _, j := range jobs {
		id := j.id()
		if f, ok := q.failed[id]; ok {
			if f.version == versions[j.key] && !j.wake {
				accepted = false
				continue
			}
			delete(q.failed, id)
		}
		if wake := q.wake[id]; j.wake && wake != nil {
			close(wake)
			delete(q.wake, id)
		}
		if !q.queued[j.id()] && len(q.pending) < strategyStatQueueMax {
			q.queued[j.id()] = true
			q.pending = append(q.pending, j)
		}
		accepted = accepted && q.queued[j.id()]
	}
	orderStrategyStatJobs(q.pending)
	start := !q.running && len(q.pending) > 0
	if start {
		q.running = true
	}
	q.mu.Unlock()
	if start && !s.goBackground(s.runStrategyStats) {
		q.mu.Lock()
		q.running = false
		for _, j := range q.pending {
			delete(q.queued, j.id())
		}
		q.pending = nil
		q.mu.Unlock()
		return false
	}
	return accepted
}

// runStrategyStats 是单个后台工作者：逐条算摘要并写入 strategy_stat。算不出来的也写一条 available=false 的摘要（带原因），
// 自动跟踪缺少有效体检时另行安排重试，等待期间不占用队列工作者。
func (s *Server) runStrategyStats(ctx context.Context) {
	q := s.strategyStatQueue()
	for {
		q.mu.Lock()
		if len(q.pending) == 0 || ctx.Err() != nil {
			q.running = false
			q.mu.Unlock()
			return
		}
		j := q.pending[0]
		q.pending = q.pending[1:]
		q.mu.Unlock()
		if !s.waitForIdleJobs(ctx) {
			q.mu.Lock()
			q.running = false
			delete(q.queued, j.id())
			q.current = ""
			q.mu.Unlock()
			return
		}
		q.mu.Lock()
		q.current = j.id()
		q.mu.Unlock()
		var version string
		if j.slow() {
			versions, _ := s.store.MultiFactorCheckVersions(ctx, j.key)
			version = versions[j.key]
		}
		reason := s.computeStrategyStat(job.BackgroundCompute(ctx), j)
		failure := statFailure{version, reason}
		q.mu.Lock()
		q.current = ""
		switch {
		case reason == "" || !j.auto && !j.slow():
			delete(q.queued, j.id())
		case j.slow() && j.lastFailure == failure:
			q.failed[j.id()] = failure
			delete(q.queued, j.id())
		default:
			j.lastFailure = failure
			wake := make(chan struct{})
			q.wake[j.id()] = wake
			if !s.goBackground(func(ctx context.Context) { s.retryAutoStat(ctx, j, wake) }) {
				delete(q.wake, j.id())
				delete(q.queued, j.id())
			}
		}
		q.mu.Unlock()
	}
}

// 首次失败后短暂退避两次，仍失败则等到交易日 14:30 补试，给收盘前留出计算时间。
func (s *Server) autoStatRetryDelay(ctx context.Context, now time.Time, retries int) time.Duration {
	switch retries {
	case 0:
		return 2 * time.Second
	case 1:
		return 30 * time.Second
	}
	local := now.In(ds.Shanghai)
	next := time.Date(local.Year(), local.Month(), local.Day(), 14, 30, 0, 0, ds.Shanghai)
	for !next.After(local) || !s.tradingDayAt(ctx, next) {
		if ctx.Err() != nil {
			return 0
		}
		next = next.AddDate(0, 0, 1)
	}
	return next.Sub(local)
}

func (s *Server) retryAutoStat(ctx context.Context, j strategyStatJob, wake <-chan struct{}) {
	// 退避期间保留 queued 标记，页面轮询不会触发另一轮重试。
	timer := time.NewTimer(s.autoStatRetryDelay(ctx, s.now(), j.retries))
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	case <-wake:
	}
	q := s.strategyStatQueue()
	q.mu.Lock()
	delete(q.wake, j.id())
	delete(q.queued, j.id())
	q.mu.Unlock()
	if ctx.Err() != nil {
		return
	}
	j.retries++
	s.enqueueStrategyStats([]strategyStatJob{j})
}

// strategyStatIdlePoll 是同步 / 打分任务进行中时，后台摘要队列再看一次的间隔。
var strategyStatIdlePoll = 15 * time.Second

// waitForIdleJobs 在数据同步或收盘打分任务运行时等它结束：摘要只是缓存，不和同步抢分析库连接
// （CGO=0 时分析库回退为只有 1 个连接的 SQLite）。进程关停时 ctx 取消，返回 false。
func (s *Server) waitForIdleJobs(ctx context.Context) bool {
	for {
		if s.runner == nil {
			return ctx.Err() == nil
		}
		if c := s.runner.Current(); c == nil || c.State != "running" {
			return ctx.Err() == nil
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(strategyStatIdlePoll):
		}
	}
}

// computeStrategyStat 返回需要重试的原因。
func (s *Server) computeStrategyStat(ctx context.Context, j strategyStatJob) string {
	it, _, _, err := s.findStrategy(ctx, j.key)
	if err != nil || it.env.SpecVersion != j.specVersion {
		return "" // 已删除或已改过：下一次列表会按新版本排队
	}
	if j.retries > 0 && j.auto && !j.slow() && (!it.autoBound() || len(s.previousStrategyCheck(ctx, j.key, j.specVersion)) > 0) {
		return "" // 等待期间已解绑或手工补齐体检。
	}
	// v6-W4a：排队期间数据日期已经变了的旧任务不再按旧日期写入，免得把新日期的摘要和体检覆盖回旧日期。
	// v7-W5：改成按新日期重新排队，不再悄悄丢掉（原来要等下一次打开策略库才会补算，页面停止轮询后就一直空着）。
	if cur, err := s.store.StrategyDataDate(ctx); err == nil && cur != j.dataDate {
		j.dataDate = cur
		if !j.slow() {
			s.enqueueStrategyStats([]strategyStatJob{j})
			return ""
		}
	}
	// 在回测前记录本地覆盖。计算中途补齐时，本轮结果在下次读取即失效。
	var indexRows map[string]int
	if spec := it.customSpec(); spec != nil && spec.Benchmark != "" {
		indexRows = map[string]int{spec.Benchmark: 0}
		if spec.Target.Kind == "index" || spec.Target.Kind == "" {
			code := spec.Target.Code
			if code == "" {
				code = "000300"
			}
			indexRows[code] = 0
		}
		for code := range indexRows {
			n, err := s.store.IndexRowCount(ctx, code)
			if err != nil {
				return "读取行情失败"
			}
			indexRows[code] = n
		}
	}
	var summary registry.BacktestSummary
	var check json.RawMessage
	if it.env.Kind == registry.KindMultiFactor {
		// v7-W5b：多因子的摘要和体检共用原方案那次回测，体检只多跑一次成本加倍。
		versions, e := s.store.MultiFactorCheckVersions(ctx, j.key)
		version := versions[j.key]
		if e != nil {
			return "行情正在更新"
		}
		summary, check, err = s.multiFactorStatAndCheck(ctx, it, version)
		if current, e := s.store.MultiFactorCheckVersions(ctx, j.key); e != nil || current[j.key] != version || errors.Is(err, store.ErrMarketChanging) {
			return "行情正在更新"
		}
		if errors.Is(err, store.ErrMarketFilling) {
			return err.Error()
		}
		summary.DataVersion = version
	} else {
		summary, err = s.strategyBacktestSummary(ctx, it)
	}
	if ctx.Err() != nil {
		return ""
	}
	if errors.Is(err, job.ErrComputeBusy) {
		log.Printf("web: strategy stat %s: %v", j.key, err)
		return "排队超时，请稍后重新体检"
	}
	if err != nil {
		summary = registry.BacktestSummary{DataVersion: summary.DataVersion, Available: false, Reason: "回测没有算出结果：" + err.Error()}
		if it.mf != nil {
			summary.CheckError = "上次原方案回测失败：" + err.Error()
			if errors.Is(err, context.DeadlineExceeded) {
				summary.CheckError = "上次原方案回测超时"
			}
		}
	}
	summary.IndexRows = indexRows
	summary.DataTo, summary.ComputedAt = j.dataDate, s.now().UTC().Format(time.RFC3339)
	if it.mf != nil {
		summary.DataTo = summary.To // 指数可能先到，卡片和体检只写实际跑到的日期。
	}
	b, _ := json.Marshal(summary)
	// v6-W4a：同一个任务里把体检也算了，和回测摘要按同一个数据日期一起写入（体检一次 0.1–0.3 秒）。
	// 温度计、插件策略得到的是结构化的 unsupported；体检出错时这一项留空，不影响回测摘要。
	if it.env.Kind != registry.KindMultiFactor {
		check = s.strategyStatCheck(ctx, it, j.dataDate)
	}
	if ctx.Err() != nil {
		return ""
	}
	// v7-W5b：这次体检没算出来（回测超时、引擎出错）时保留同一版本上一次的体检结论，不用空值覆盖：
	// 自动模拟按体检结论拦，一次偶发超时不该把通过的结论抹成“未体检”。
	// 保留的那份里带着它自己的数据日期（dataTo），卡片和体检接口能看出它是旧的。
	missing := len(check) == 0
	if missing {
		stats, _ := s.store.StrategyStats(ctx, []string{j.key})
		for _, prev := range stats[j.key] {
			if prev.SpecVersion == j.specVersion {
				check = prev.Check
				break
			}
		}
	}
	if err := s.store.SaveStrategyStat(ctx, j.key, j.specVersion, j.dataDate, b, check, s.now()); err != nil && ctx.Err() == nil {
		log.Printf("web: strategy stat %s: %v", j.key, err)
		return "保存体检失败"
	}
	if missing {
		if summary.CheckError != "" {
			return summary.CheckError
		}
		return "体检未完成"
	}
	return ""
}

// previousStrategyCheck 读同一版本上一次落库的体检结果；没有时返回 nil。
func (s *Server) previousStrategyCheck(ctx context.Context, key, specVersion string) json.RawMessage {
	stats, err := s.store.StrategyStats(ctx, []string{key})
	if err != nil {
		return nil
	}
	for _, st := range stats[key] {
		if st.SpecVersion == specVersion && !st.CheckStale && len(st.Check) > 0 && string(st.Check) != "null" {
			return st.Check
		}
	}
	return nil
}

// strategyStatComputing 报告后台队列此刻是不是正在算这个任务。
func (s *Server) strategyStatComputing(id string) bool {
	q := s.strategyStatQueue()
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.current == id
}

// strategyStatFresh 报告这条策略当前版本在 dataDate 上是否已经有摘要。
func (s *Server) strategyStatFresh(ctx context.Context, key, dataDate string) bool {
	it, _, _, err := s.findStrategy(ctx, key)
	if err != nil {
		return false
	}
	if _, err := s.attachStrategyStats(ctx, []*resolvedStrategy{it}, false); err != nil {
		return false
	}
	return it.statFresh(dataDate)
}

// strategyStatNowSlot 限制“立即计算”同时只跑一条（全进程共享），连点或多个标签页不会把回测叠起来。
var strategyStatNowSlot = make(chan struct{}, 1)

// strategyStatNowRunning 记着正在“立即计算”的任务（按任务 id），重复点只等同一份。
var strategyStatNowRunning sync.Map // id → chan struct{}

// strategyStatNowWait 是“立即计算”请求最多等多久：规则、轮动、温度计一两秒就算完，直接带结果返回；
// 多因子要几分钟，到点先回 202，计算在后台接着跑，页面照常轮询。
var strategyStatNowWait = 20 * time.Second

// POST /api/strategies/{key}/stat：多因子唤醒同一个后台任务，其他策略立即计算当前数据日期的
// 回测摘要和体检并落库。已经是最新的、或在等待时间内算完的，返回 200 和更新后的信封；没算完回 202 {key, running:true}。
// 只读本地数据，不联网补数。
func (s *Server) computeStrategyStatNow(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	key := r.PathValue("key")
	it, _, _, err := s.findStrategy(ctx, key)
	if err != nil {
		s.writeStrategyLookupErr(w, err)
		return
	}
	if _, err := s.attachStrategyStats(ctx, []*resolvedStrategy{it}, false); err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	dataDate, err := s.store.StrategyDataDate(ctx)
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	fresh := it.statFresh(dataDate)
	if it.mf != nil {
		state, _ := s.multiFactorCheckState(it)
		fresh = fresh && state == "done"
	}
	if !fresh {
		j := strategyStatJob{key: key, specVersion: it.env.SpecVersion, dataDate: dataDate, kind: it.env.Kind}
		// 后台队列正在算同一条（多因子一条要几分钟）：不再另开一份，回 202 让页面照常轮询（Fable 评审 #148 建议）。
		if j.slow() {
			if it.benchmarkGap != "" {
				writeErr(w, http.StatusConflict, it.benchmarkGap)
				return
			}
			j.auto, j.wake = it.autoBound(), true
			if !s.enqueueStrategyStats([]strategyStatJob{j}) {
				writeErr(w, http.StatusConflict, "体检队列已满或服务正在关闭，请稍后重新体检")
				return
			}
		}
		if j.slow() || s.strategyStatComputing(j.id()) {
			writeJSON(w, http.StatusAccepted, map[string]any{"key": key, "running": true})
			return
		}
		done := make(chan struct{})
		if prev, loaded := strategyStatNowRunning.LoadOrStore(j.id(), done); loaded {
			done = prev.(chan struct{})
		} else if !s.goBackground(func(bctx context.Context) {
			defer func() { strategyStatNowRunning.Delete(j.id()); close(done) }()
			select {
			case strategyStatNowSlot <- struct{}{}:
			case <-bctx.Done():
				return
			}
			defer func() { <-strategyStatNowSlot }()
			// 等槽期间后台队列可能已经算完或正在算这一条：再看一次，算过的不重复算。
			if s.strategyStatComputing(j.id()) || s.strategyStatFresh(bctx, key, j.dataDate) {
				return
			}
			s.computeStrategyStat(bctx, j)
		}) {
			strategyStatNowRunning.Delete(j.id())
			writeErr(w, http.StatusServiceUnavailable, "服务正在关闭")
			return
		}
		select {
		case <-done:
		case <-time.After(strategyStatNowWait):
			writeJSON(w, http.StatusAccepted, map[string]any{"key": key, "running": true})
			return
		case <-ctx.Done():
			return
		}
	}
	s.respondStrategy(w, r, http.StatusOK, key)
}

// strategyBacktestSummary 用策略自己的引擎跑一次默认区间的回测并压成摘要（只读本地数据，不联网补数）。
func (s *Server) strategyBacktestSummary(ctx context.Context, it *resolvedStrategy) (registry.BacktestSummary, error) {
	timeout := 3 * time.Minute
	if it.env.Kind == registry.KindMultiFactor {
		timeout = 10 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	run, err := s.runStrategyEngine(ctx, it, compareOverrides{}, true)
	if err != nil {
		return registry.BacktestSummary{}, err
	}
	return run.summary, nil
}

// ---- compare ----

type thermoHistory func(engine.Params) (strategy.Result, error)

// 同一份对比请求内，已保存参数和数据代次相同的策略共用打分和信号。
// 请求结束即释放，费用、执行滞后、区间与策略线仍分别交给回测处理。
func shareThermoHistory(generation func() uint64, run thermoHistory) thermoHistory {
	type key struct {
		params engine.Params
		gen    uint64
	}
	var histories sync.Map
	return func(p engine.Params) (strategy.Result, error) {
		load := sync.OnceValues(func() (strategy.Result, error) { return run(p) })
		k := key{p, generation()}
		fn, _ := histories.LoadOrStore(k, load)
		history, err := fn.(func() (strategy.Result, error))()
		if err != nil {
			histories.Delete(k)
		}
		return history, err
	}
}

type compareOverrides struct {
	history  thermoHistory
	From, To string
	CostBps  *float64
	ExecLag  *int
}

type strategyRun struct {
	curve   registry.Curve
	bench   registry.Curve
	summary registry.BacktestSummary
}

// runStrategyEngine 用策略自己的引擎跑回测，区间与成本可被 compare 覆盖。不改任何引擎的计算。
func (s *Server) runStrategyEngine(ctx context.Context, it *resolvedStrategy, ov compareOverrides, background bool) (strategyRun, error) {
	out := strategyRun{curve: registry.Curve{Key: it.env.Key, Name: it.env.Name, Kind: it.env.Kind}}
	switch it.env.Kind {
	case registry.KindRule:
		spec := *it.customSpec()
		if spec.Plugin != "" && background {
			return out, errors.New("外部插件策略不在后台自动回测，请打开策略手动回测")
		}
		if ov.From != "" {
			spec.From = ov.From
		}
		if ov.To != "" {
			spec.To = ov.To
		}
		if ov.CostBps != nil {
			spec.CostBps = *ov.CostBps
		}
		if ov.ExecLag != nil {
			spec.ExecLag = *ov.ExecLag
		}
		res, err := s.runner.RunCustomBacktest(ctx, spec, false)
		if err != nil {
			return out, err
		}
		out.curve.Dates, out.curve.Equity = res.Dates, res.Equity
		out.curve.Periods = spec.Periods()
		out.bench = registry.Curve{Periods: out.curve.Periods, Name: it.env.Target.Name + " 买入持有", Dates: res.Dates, Equity: res.BenchEquity}
		out.summary = registry.FromCustomResult(res)
	case registry.KindRotation:
		spec := *it.rotationSpec()
		if ov.From != "" {
			spec.From = ov.From
		}
		if ov.To != "" {
			spec.To = ov.To
		}
		if ov.CostBps != nil {
			spec.CostBps = *ov.CostBps
		}
		res, err := s.runner.RunRotationBacktest(ctx, spec, false)
		if err != nil {
			return out, err
		}
		out.curve.Dates, out.curve.Equity = res.Dates, res.Equity
		out.bench = registry.Curve{Name: "标的池等权买入持有", Dates: res.Dates, Equity: res.BenchEquity}
		out.summary = registry.FromRotationResult(res)
	case registry.KindMultiFactor:
		spec := it.mf.Spec
		if ov.From != "" {
			spec.From = ov.From
		}
		if ov.To != "" {
			spec.To = ov.To
		}
		if ov.CostBps != nil {
			spec.CostBps = *ov.CostBps
		}
		res, err := s.runner.RunMultiFactorBacktest(ctx, spec)
		if err != nil {
			return out, err
		}
		out.curve.Dates, out.curve.Equity = res.Dates, res.Equity
		out.bench = registry.Curve{Name: backtest.MultiFactorBenchmark, Dates: res.Dates, Equity: res.Bench}
		out.summary = registry.FromMultiFactorResult(res, "")
	case registry.KindThermo:
		var history strategy.Result
		var err error
		if ov.history != nil {
			history, err = ov.history(*it.params)
		} else {
			history, _, err = job.Run(ctx, s.store, s.hub, market.CN, *it.params)
		}
		if err != nil {
			return out, err
		}
		cfg := backtest.DefaultConfig()
		cfg.CostBps, cfg.ExecLag, cfg.Position = thermoStatCostBps, thermoStatExecLag, it.params.Position
		if ov.From != "" {
			cfg.From = ov.From
		}
		cfg.To = ov.To
		if ov.CostBps != nil {
			cfg.CostBps = *ov.CostBps
		}
		if ov.ExecLag != nil {
			cfg.ExecLag = *ov.ExecLag
		}
		res := backtest.Run(history.Days, history.Events, cfg)
		for _, st := range res.Strategies {
			switch st.Name {
			case it.line:
				out.curve.Dates, out.curve.Equity = res.Dates, st.Equity
			case "hold":
				out.bench = registry.Curve{Name: "沪深300 买入持有", Dates: res.Dates, Equity: st.Equity}
			}
		}
		out.summary = registry.FromThermoResult(res, it.line)
	}
	return out, nil
}

// compareSlots 是 compare 同时跑引擎的上限（全进程共享）：多因子单次可能要一两分钟，不能被并发请求放大。
var compareSlots = make(chan struct{}, 2)

const compareMaxKeys = 6

// POST /api/strategies/compare：{keys[], benchmark, from, to, costBps, execLag} → 按共同日期区间对齐、起点归一的净值和指标。
func (s *Server) compareStrategies(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Keys      []string `json:"keys"`
		Benchmark string   `json:"benchmark"`
		From      string   `json:"from"`
		To        string   `json:"to"`
		CostBps   *float64 `json:"costBps"`
		ExecLag   *int     `json:"execLag"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "对比请求格式无效")
		return
	}
	if len(req.Keys) == 0 || len(req.Keys) > compareMaxKeys {
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("请选择 1–%d 条策略对比", compareMaxKeys))
		return
	}
	for _, d := range []string{req.From, req.To} {
		if d != "" {
			if _, err := time.Parse(time.DateOnly, d); err != nil {
				writeErr(w, http.StatusBadRequest, "日期格式应为 YYYY-MM-DD")
				return
			}
		}
	}
	if req.CostBps != nil && (*req.CostBps < 0 || *req.CostBps > 200) {
		writeErr(w, http.StatusBadRequest, "交易成本须在 0–200 个基点之间")
		return
	}
	if req.ExecLag != nil && (*req.ExecLag < 0 || *req.ExecLag > 1) {
		writeErr(w, http.StatusBadRequest, "执行延迟仅支持 0 或 1 个交易日")
		return
	}
	var benchDef ds.StrategyIndex
	if req.Benchmark != "" {
		def, ok := ds.LookupStrategyIndex(req.Benchmark)
		if !ok {
			writeErr(w, http.StatusBadRequest, "未知的基准指数："+req.Benchmark)
			return
		}
		benchDef = def
	}
	all, _, err := s.loadStrategies(r.Context())
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	byKey := map[string]*resolvedStrategy{}
	for _, it := range all {
		byKey[it.env.Key] = it
	}
	targets := make([]*resolvedStrategy, len(req.Keys))
	heavy := false
	for i, key := range req.Keys {
		it, ok := byKey[key]
		if !ok || slices.Contains(req.Keys[:i], key) {
			writeErr(w, http.StatusBadRequest, "对比列表里有不存在或重复的策略："+key)
			return
		}
		targets[i] = it
		heavy = heavy || it.env.Kind == registry.KindMultiFactor
	}
	var ctx context.Context
	var cancel context.CancelFunc
	if heavy {
		ctx, cancel = job.WithComputeLimits(r.Context(), multiFactorQueueLimit, multiFactorRunLimit)
	} else {
		ctx, cancel = context.WithTimeout(r.Context(), 90*time.Second)
	}
	defer cancel()
	const tooSlow = "回测超时，请缩短区间或减少对比的策略"
	ov := compareOverrides{From: req.From, To: req.To, CostBps: req.CostBps, ExecLag: req.ExecLag}
	hub := s.hub.Snapshot()
	ov.history = shareThermoHistory(s.store.DataGeneration, func(p engine.Params) (strategy.Result, error) {
		history, _, err := job.Run(ctx, s.store, hub, market.CN, p)
		return history, err
	})
	runs := make([]strategyRun, len(targets))
	var wg sync.WaitGroup
	for i, it := range targets {
		wg.Add(1)
		go func() {
			defer wg.Done()
			runs[i].curve = registry.Curve{Key: it.env.Key, Name: it.env.Name, Kind: it.env.Kind}
			select {
			case compareSlots <- struct{}{}:
			case <-ctx.Done():
				runs[i].curve.Err = tooSlow
				if cause := context.Cause(ctx); errors.Is(cause, job.ErrComputeBusy) {
					runs[i].curve.Err = cause.Error()
				}
				return
			}
			defer func() { <-compareSlots }()
			run, err := s.runStrategyEngine(ctx, it, ov, false)
			switch {
			case errors.Is(context.Cause(ctx), context.DeadlineExceeded):
				run.curve.Err = tooSlow
			case err != nil:
				run.curve.Err = err.Error()
			}
			runs[i] = run
		}()
	}
	wg.Wait()
	curves := make([]registry.Curve, len(runs))
	var bench *registry.Curve
	for i, run := range runs {
		curves[i] = run.curve
		if bench == nil && run.curve.Err == "" && len(run.bench.Dates) > 1 {
			b := run.bench
			bench = &b
		}
	}
	benchLabel := "第一条策略的标的买入持有"
	if bench != nil && bench.Name == backtest.MultiFactorBenchmark {
		benchLabel = bench.Name
	}
	if req.Benchmark != "" {
		bench, benchLabel = nil, benchDef.Name+"（不含分红）"
		bars, err := s.runner.LoadStrategyIndex(r.Context(), benchDef.Code, req.From, req.To, false)
		if err == nil && len(bars) > 1 {
			b := registry.Curve{Key: benchDef.Code, Name: benchLabel, Dates: make([]string, len(bars)), Equity: make([]float64, len(bars))}
			for i, bar := range bars {
				b.Dates[i], b.Equity[i] = bar.Date, bar.Close
			}
			bench = &b
		}
	}
	res := registry.Align(curves, bench)
	writeJSON(w, http.StatusOK, map[string]any{
		"from": res.From, "to": res.To, "dates": res.Dates, "series": res.Series, "benchmark": res.Benchmark,
		"benchmarkLabel": benchLabel, "note": res.Note,
	})
}
