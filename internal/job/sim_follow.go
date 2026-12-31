package job

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"market-thermometer/internal/backtest"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/engine"
	"market-thermometer/internal/market"
	"market-thermometer/internal/sim"
	"market-thermometer/internal/store"
	"market-thermometer/internal/strategy/registry"
)

// v6-W1b 多策略跟踪：一个账户可以绑定至多 4 条策略（任意引擎），每条一个资金上限和一种方式
// （只记录 / 提案审批 / 自动模拟）。收盘同步后按绑定逐条出提案；所有委托仍经 sim.Checkers。

// SetSimFollow 是旧接口 PUT /follow 的兼容层：用一条 cs:<id> 绑定（资金上限 100%）替换账户的全部绑定。
func (r *Runner) SetSimFollow(ctx context.Context, accountID, strategyID int64, mode string, now time.Time) error {
	switch mode {
	case store.SimFollowOff:
		strategyID = 0
	case store.SimFollowProposal, store.SimFollowAuto:
		def, err := r.ResolveStrategy(ctx, CustomStrategyKey(strategyID), now)
		if err != nil {
			return err
		}
		if err := bindable(def); err != nil {
			return err
		}
		if mode == store.SimFollowAuto {
			if reason := AutoSimBlock(def); reason != "" {
				return fmt.Errorf("%w：%s", store.ErrSimBindingInvalid, reason)
			}
		}
	default:
		return fmt.Errorf("跟随模式须为关闭、提案审批或自动模拟")
	}
	return r.store.SetSimFollow(ctx, accountID, strategyID, mode, now)
}

func validateFollowTarget(spec backtest.CustomSpec) error {
	if spec.Rotation == nil && spec.Target.IsCrypto() {
		return ErrCryptoNotTradable
	}
	if spec.Rotation != nil {
		for _, code := range append(slices.Clone(spec.Rotation.Universe), spec.Rotation.SafeAsset) {
			if code != "" && ds.TradingKind(code) != ds.KindFund {
				return fmt.Errorf("轮动标的 %s 须使用对应的场内 ETF 才能跟随", code)
			}
		}
	} else if spec.Target.Kind == "" || spec.Target.Kind == "index" {
		code := strings.TrimSpace(spec.Target.Code)
		if code != "" && strategyIndexETFs[code] == "" {
			return fmt.Errorf("指数 %s 未配置模拟盘映射，请使用对应的场内 ETF", code)
		}
	} else if (spec.Target.Kind != "stock" && spec.Target.Kind != "fund") || ds.TradingKind(spec.Target.Code) != spec.Target.Kind {
		return fmt.Errorf("跟随标的须为模拟盘支持的股票或场内 ETF")
	}
	return nil
}

func (r *Runner) simFollowStrategy(ctx context.Context, id int64) (store.CustomStrategyItem, error) {
	items, err := r.store.ListCustomStrategies(ctx)
	if err != nil {
		return store.CustomStrategyItem{}, err
	}
	for _, item := range items {
		if item.ID == id {
			return item, nil
		}
	}
	return store.CustomStrategyItem{}, fmt.Errorf("所选跟随策略不存在")
}

// ---------- 策略解析（只读） ----------

// ErrStrategyGone 表示绑定的策略已不存在（被删除）。
var ErrStrategyGone = errors.New("策略不存在或已删除")

// 体检结论（W4a 写进 strategy_stat.check_json；none 表示当前版本还没有体检）。
const (
	CheckPass            = "pass"
	CheckCaution         = "caution"
	CheckFail            = "fail"
	CheckUnsupported     = "unsupported"
	CheckNone            = "none"
	CheckUpdating        = "updating"
	StrategyUpdatingText = "规则更新，正在重算"
)

// StrategyDef 是按 key 解析出的可执行策略。与 /api/strategies 的信封同一口径（key、kind、source、specVersion），
// 但只取跑引擎需要的定义；web 层的解析在 internal/web/strategies.go，这里不依赖它。
type StrategyDef struct {
	Key         string
	Kind        string
	Name        string
	Source      string
	SpecVersion string
	Check       string               // 当前版本的体检结论
	Custom      *backtest.CustomSpec // rule；rotation 时 Rotation 非空
	MF          *backtest.MultiFactorSpec
	Params      *engine.Params // thermo
	Reference   bool           // 只作参照的内置策略（温度计信号持仓），不能上模拟盘

	selectionVersion string // 选股依赖的行业和 ST 名单，不改策略身份
}

// ResolveStrategy 按 key 解析策略（builtin:<slug> / cs:<id> / mf:<id> / thermo:<sid>）。
func (r *Runner) ResolveStrategy(ctx context.Context, key string, now time.Time) (StrategyDef, error) {
	return ResolveStrategy(ctx, r.store, key, now)
}

// ResolveStrategy 见 Runner.ResolveStrategy。
func ResolveStrategy(ctx context.Context, st *store.Store, key string, now time.Time) (StrategyDef, error) {
	pk, err := registry.ParseKey(key)
	if err != nil {
		return StrategyDef{}, ErrStrategyGone
	}
	home, err := st.ActiveParamsReadOnly(ctx)
	if err != nil {
		return StrategyDef{}, err
	}
	def := StrategyDef{Key: key, Source: registry.SourceUser}
	var hash string
	switch pk.Prefix {
	case registry.KeyPrefixBuiltin:
		b, ok := registry.LookupBuiltin(key)
		if !ok {
			return StrategyDef{}, ErrStrategyGone
		}
		def.Kind, def.Name, def.Source = b.Kind, b.Name, registry.SourceBuiltin
		switch b.Kind {
		case registry.KindThermo:
			p := *b.Params
			def.Params, hash, def.Reference = &p, p.Version(), b.Line == registry.LineSignal
		case registry.KindRule:
			spec := *b.Custom
			def.Custom, hash = &spec, store.CustomSpecVersion(spec)
		case registry.KindRotation:
			rot := *b.Rotation
			def.Custom = &backtest.CustomSpec{Rotation: &rot}
			hash = store.CustomSpecVersion(*def.Custom)
		}
	case registry.KeyPrefixCustom:
		items, err := st.ListCustomStrategies(ctx)
		if err != nil {
			return StrategyDef{}, err
		}
		i := slices.IndexFunc(items, func(it store.CustomStrategyItem) bool { return it.ID == pk.ID })
		if i < 0 {
			return StrategyDef{}, ErrStrategyGone
		}
		metas, err := st.CustomStrategyMetas(ctx)
		if err != nil {
			return StrategyDef{}, err
		}
		spec := items[i].Spec
		def.Name, def.Custom, hash = items[i].Name, &spec, store.CustomSpecVersion(spec)
		def.Kind = registry.KindRule
		if spec.Rotation != nil {
			def.Kind = registry.KindRotation
		}
		if metas[pk.ID].Source == registry.SourceAI {
			def.Source = registry.SourceAI
		}
	case registry.KeyPrefixMF:
		item, err := st.MultiFactorStrategy(ctx, pk.ID)
		if errors.Is(err, sql.ErrNoRows) {
			return StrategyDef{}, ErrStrategyGone
		} else if err != nil {
			return StrategyDef{}, err
		}
		metas, err := st.MultiFactorMetas(ctx)
		if err != nil {
			return StrategyDef{}, err
		}
		spec := item.Spec
		def.Kind, def.Name, def.MF, hash = registry.KindMultiFactor, item.Name, &spec, store.MultiFactorSpecVersion(spec)
		if metas[pk.ID].Source == registry.SourceAI {
			def.Source = registry.SourceAI
		}
	case registry.KeyPrefixThermo:
		list, err := st.ThermoStrategies(ctx)
		if err != nil {
			return StrategyDef{}, err
		}
		i := slices.IndexFunc(list, func(t store.ThermoStrategy) bool { return t.SID == pk.Slug })
		if i < 0 {
			return StrategyDef{}, ErrStrategyGone
		}
		p := list[i].Params
		def.Kind, def.Name, def.Params, hash = registry.KindThermo, list[i].Name, &p, list[i].Version
	default:
		return StrategyDef{}, ErrStrategyGone
	}
	var rule *backtest.CustomSpec
	if def.Kind == registry.KindRule {
		rule = def.Custom
	}
	def.SpecVersion = registry.SpecVersion(def.Kind, hash, registry.Uses(def.Kind, rule), home.Version())
	if def.Check, err = strategyCheckStatus(ctx, st, &def, now); err != nil {
		return StrategyDef{}, err
	}
	return def, nil
}

// strategyCheckStatus 读当前版本的体检结论（strategy_stat.check_json，W4a 写入）。温度计不做体检（附录 C：unsupported 不拦自动模拟）；
// 用了外部插件的条件择时也不能体检，按“未体检”处理。v7-W5b：多因子有了 3 项体检（随策略库卡片摘要在后台算），和规则策略一样读结论。
func strategyCheckStatus(ctx context.Context, st *store.Store, def *StrategyDef, now time.Time) (string, error) {
	if def.Kind == registry.KindThermo {
		return CheckUnsupported, nil
	}
	stats, err := st.CurrentStrategyStats(ctx, map[string]string{def.Key: def.SpecVersion})
	if err != nil {
		return "", err
	}
	s := stats[def.Key]
	def.selectionVersion = s.SelectionVersion
	if s.Outdated || s.CheckStale {
		return CheckUpdating, nil
	}
	if len(s.Check) > 0 && string(s.Check) != "null" {
		var c struct {
			Status     string `json:"status"`
			ComputedAt string `json:"computedAt"`
		}
		if json.Unmarshal(s.Check, &c) == nil {
			if def.Kind == registry.KindMultiFactor {
				if c.Status == CheckUnsupported {
					return CheckUnsupported, nil
				}
				at, err := time.Parse(time.RFC3339, c.ComputedAt)
				if err != nil {
					return CheckUpdating, nil
				}
				today := now.In(ds.Shanghai)
				checked := at.In(ds.Shanghai).Format(time.DateOnly)
				cal, err := st.TradingCalendar(ctx, checked, today.Format(time.DateOnly))
				if err != nil {
					return "", err
				}
				open := 0
				for d := today; d.Format(time.DateOnly) > checked; d = d.AddDate(0, 0, -1) {
					if cal.Open(d) {
						open++
						if open > 10 {
							return CheckUpdating, nil
						}
					}
				}
			}
			switch c.Status {
			case CheckPass, CheckCaution, CheckFail:
				return c.Status, nil
			}
		}
	}
	return CheckNone, nil
}

// AutoSimBlock 返回这条策略不能“自动模拟”的原因（空串表示可以）。绑定时和收盘时用同一个函数（方案 D7、0.5 C3、附录 C）。
func AutoSimBlock(def StrategyDef) string {
	switch {
	case def.Source == registry.SourceAI:
		return "AI 生成的策略（含它的副本）在 v6 只开放“只记录”和“提案审批”"
	case def.Kind == registry.KindThermo:
		return ""
	case def.Check == CheckUpdating:
		if def.Kind == registry.KindMultiFactor {
			return "数据有更正或体检已过期，正在重算"
		}
		return StrategyUpdatingText
	case def.Kind == registry.KindMultiFactor && def.Check == CheckUnsupported:
		return "样本不足，不评，不能自动模拟"
	case def.Check == CheckFail:
		return "这条策略体检未通过，不能无人值守地自动下单"
	case def.Check == CheckPass || def.Check == CheckCaution:
		return ""
	}
	if def.Kind == registry.KindMultiFactor {
		// v7-W5b：多因子体检随策略库卡片在后台算（要跑两次全市场回测），没有“重新体检”按钮。
		return "这条多因子方案的当前版本还没有体检结果，打开策略库等它算完（约几分钟）"
	}
	return "这条策略的当前版本还没有体检，请先在策略页做一次体检"
}

// bindable 校验策略能否上模拟盘（与模拟盘交易标的无关的策略、参照用策略、加密标的、未映射的指数都不行）。
func bindable(def StrategyDef) error {
	if def.Reference {
		return fmt.Errorf("%w：「%s」只作参照，不能上模拟盘", store.ErrSimBindingInvalid, def.Name)
	}
	if def.Custom != nil {
		if def.Custom.Plugin != "" {
			return fmt.Errorf("%w：用了外部插件的策略暂不能上模拟盘", store.ErrSimBindingInvalid)
		}
		if err := validateFollowTarget(*def.Custom); err != nil {
			return fmt.Errorf("%w：%w", store.ErrSimBindingInvalid, err)
		}
	}
	return nil
}

// thermoProxy 是温度计类策略在模拟盘上的标的（沪深300 ETF）。
const thermoProxy = "510300"

// strategyTargetOf 计算一条策略在最近一个收盘的目标。
func (r *Runner) strategyTargetOf(ctx context.Context, def StrategyDef, now time.Time) (strategyTarget, error) {
	switch def.Kind {
	case registry.KindRule, registry.KindRotation:
		return r.customTarget(ctx, *def.Custom)
	case registry.KindMultiFactor:
		t, _, _, err := r.mfTarget(ctx, *def.MF, now)
		return t, err
	case registry.KindThermo:
		res, _, err := Run(ctx, r.store, r.runtime(ctx).hub, r.mkt, *def.Params)
		if err != nil {
			return strategyTarget{}, err
		}
		if len(res.Days) == 0 {
			return strategyTarget{}, errors.New("还没有得分数据")
		}
		advice, ok := engine.CurrentAdvice(res.Days, res.Events, def.Params.Position)
		if !ok {
			return strategyTarget{}, ErrValuationUnknown
		}
		date := res.Days[len(res.Days)-1].Date
		return strategyTarget{Date: date, Targets: []sim.Target{{Code: thermoProxy, Weight: advice.Weight}}, Scope: []string{thermoProxy},
			Note: fmt.Sprintf("按大盘择时策略的目标仓位 %.0f%% 调仓（%s）", advice.Weight*100, date)}, nil
	}
	return strategyTarget{}, fmt.Errorf("不支持的策略类型 %s", def.Kind)
}

// ---------- 绑定 ----------

// SimBindingInput 是设置绑定的一条请求。
type SimBindingInput struct {
	StrategyKey string  `json:"strategyKey"`
	SpecVersion string  `json:"specVersion,omitempty"` // 弹窗打开时的版本；旧调用方可不传
	AllocPct    float64 `json:"allocPct"`
	Mode        string  `json:"mode"`
}

// SetSimBindings 整体替换账户的绑定：每条都要能上模拟盘；请求“自动模拟”的策略必须通过 AutoSimBlock（新加或改成自动模拟时检查）。
func (r *Runner) SetSimBindings(ctx context.Context, accountID int64, in []SimBindingInput, now time.Time) ([]store.SimBinding, error) {
	return r.SetSimBindingsIfCurrent(ctx, accountID, in, now, nil)
}

// SetSimBindingsIfCurrent 仍做完整校验，最终写入时再比对页面快照。
func (r *Runner) SetSimBindingsIfCurrent(ctx context.Context, accountID int64, in []SimBindingInput, now time.Time, expected []store.SimBinding) ([]store.SimBinding, error) {
	old, err := r.store.SimBindings(ctx, accountID)
	if err != nil {
		return nil, err
	}
	list, _, err := r.validateSimBindings(ctx, old, in, now)
	if err != nil {
		return nil, err
	}
	if expected == nil {
		expected = old
	}
	return r.store.ReplaceSimBindingsIfCurrent(ctx, accountID, list, now, expected)
}

// 试算和确认共用完整校验。返回已校验的定义，避免试算时又读到另一个版本。
func (r *Runner) validateSimBindings(ctx context.Context, old []store.SimBinding, in []SimBindingInput, now time.Time) ([]store.SimBinding, map[string]StrategyDef, error) {
	defs := make(map[string]StrategyDef, len(in))
	list := make([]store.SimBinding, 0, len(in))
	for _, b := range in {
		list = append(list, store.SimBinding{StrategyKey: b.StrategyKey, AllocPct: math.Round(b.AllocPct*10000) / 10000, Mode: b.Mode})
	}
	if err := store.CheckSimBindings(list); err != nil { // 数量、资金上限合计、方式：与策略无关的先查
		return nil, nil, err
	}
	for _, b := range in {
		def, err := r.ResolveStrategy(ctx, b.StrategyKey, now)
		if err != nil {
			if errors.Is(err, ErrStrategyGone) {
				return nil, nil, fmt.Errorf("%w：%s 不存在或已删除", store.ErrSimBindingInvalid, b.StrategyKey)
			}
			return nil, nil, err
		}
		if b.SpecVersion != "" && def.SpecVersion != b.SpecVersion {
			return nil, nil, fmt.Errorf("%w：「%s」版本已变，请刷新后重新确认", store.ErrSimBindingInvalid, def.Name)
		}
		if err := bindable(def); err != nil {
			return nil, nil, err
		}
		if b.Mode == store.SimFollowAuto {
			wasAuto := slices.ContainsFunc(old, func(o store.SimBinding) bool { return o.StrategyKey == b.StrategyKey && o.Mode == store.SimFollowAuto })
			if reason := AutoSimBlock(def); reason != "" && !wasAuto {
				return nil, nil, fmt.Errorf("%w：「%s」不能选“自动模拟”：%s", store.ErrSimBindingInvalid, def.Name, reason)
			}
		}
		defs[b.StrategyKey] = def
	}
	return list, defs, nil
}

// BindingInfo 是“策略跟踪”分段里的一行。
type BindingInfo struct {
	store.SimBinding
	StrategyName string `json:"strategyName"`
	Kind         string `json:"kind"`
	KindLabel    string `json:"kindLabel"`
	Source       string `json:"source"`
	SpecVersion  string `json:"specVersion,omitempty"`
	CheckStatus  string `json:"checkStatus"`
	// AutoBlocked 非空时这条策略不能选“自动模拟”（写明原因）；已经是自动模拟的，收盘时当天改出提案。
	AutoBlocked string `json:"autoBlocked,omitempty"`
	Gone        bool   `json:"gone,omitempty"` // 策略已被删除
	// 名下持仓：按策略回放的数量 × 最新收盘价（与调仓同一口径）。
	OwnedValue float64 `json:"ownedValue"`
	OwnedCodes int     `json:"ownedCodes"`
	// 最近一次收盘评估的目标（没有评估过为 nil）。
	Target     *TrackState `json:"target"`
	NextEvalAt string      `json:"nextEvalAt"`
	// Hold 非空表示最近一个收盘日因为分数或日线不完整没有评估（一句话 + 悬停解释）。
	Hold *FollowHoldInfo `json:"hold,omitempty"`
	// Live 是这条策略按当前版本的上线记录（20 日口径）。
	Live StrategyLive `json:"live"`
}

// SimBindingsView 列出账户的绑定。
func (r *Runner) SimBindingsView(ctx context.Context, accountID int64, now time.Time) ([]BindingInfo, error) {
	list, err := r.store.SimBindings(ctx, accountID)
	if err != nil {
		return nil, err
	}
	out := make([]BindingInfo, 0, len(list))
	if len(list) == 0 {
		return out, nil
	}
	v, err := PreviewSim(ctx, r.store, r.runtime(ctx).hub, r.mkt, accountID, now)
	if err != nil {
		return nil, err
	}
	price := map[string]float64{}
	held := map[string]float64{}
	for _, ps := range v.State.Positions {
		price[ps.Code], held[ps.Code] = ps.Price, ps.Qty
	}
	next := NextEvalAt(ctx, r.store, now)
	cal := NewTrackCalendar(r.store)
	for _, b := range list {
		info := BindingInfo{SimBinding: b, NextEvalAt: next, StrategyName: b.StrategyKey}
		def, err := r.ResolveStrategy(ctx, b.StrategyKey, now)
		switch {
		case errors.Is(err, ErrStrategyGone):
			info.Gone, info.StrategyName = true, "已删除的策略"
		case err != nil:
			return nil, err
		default:
			info.StrategyName, info.Kind, info.KindLabel, info.Source = def.Name, def.Kind, registry.KindLabel(def.Kind), def.Source
			info.SpecVersion, info.CheckStatus, info.AutoBlocked = def.SpecVersion, def.Check, AutoSimBlock(def)
			if info.Hold, err = r.followHoldInfo(ctx, b, def.SpecVersion, now); err != nil {
				return nil, err
			}
			if info.Live, err = LiveStrategyRecord(ctx, r.store, cal, def.Key, def.SpecVersion, true, TrackDefaultHorizon); err != nil {
				return nil, err
			}
		}
		for code, qty := range v.Holdings[b.StrategyKey] {
			if q := math.Min(qty, held[code]); q > 1e-9 {
				info.OwnedValue += q * price[code]
				info.OwnedCodes++
			}
		}
		info.OwnedValue = math.Round(info.OwnedValue*100) / 100
		if state, ok, err := loadTrackState(ctx, r.store, b.StrategyKey); err != nil {
			return nil, err
		} else if ok && (def.SpecVersion == "" || state.SpecVersion == def.SpecVersion) {
			info.Target = &state
		}
		out = append(out, info)
	}
	return out, nil
}

// NextEvalAt 是下一次收盘评估的大致时刻（北京时间 15:30，收盘同步后）：今天是交易日且还没到 15:30 就是今天，否则是下一个交易日。
func NextEvalAt(ctx context.Context, st *store.Store, now time.Time) string {
	local := now.In(ds.Shanghai)
	day := time.Date(local.Year(), local.Month(), local.Day(), 15, 30, 0, 0, ds.Shanghai)
	if !local.Before(day) {
		day = day.AddDate(0, 0, 1)
	}
	for i := 0; i < 20; i++ {
		if open, err := st.IsTradingDayReadOnly(ctx, day.Format(time.DateOnly)); err == nil && open {
			return day.Format(time.RFC3339)
		}
		day = day.AddDate(0, 0, 1)
	}
	return ""
}

// BindingPreview 是“立即试算”的结果：按最近一个收盘算一次调仓清单，只预览，不生成提案、不记信号。
type BindingPreview struct {
	Plan        *RebalancePlan `json:"plan"`
	Date        string         `json:"date"`
	NextEvalAt  string         `json:"nextEvalAt"`
	CheckStatus string         `json:"checkStatus"`
	AutoBlocked string         `json:"autoBlocked,omitempty"`
	Mode        string         `json:"mode"`
	// Gap 非空时那天的数据不完整（写明缺什么），试算结果只供参考。
	Gap string `json:"gap,omitempty"`
}

// PreviewSimBindingDraft 只在内存中把本条替换或追加到现有绑定中，不占用名额。
func (r *Runner) PreviewSimBindingDraft(ctx context.Context, accountID int64, draft SimBindingInput, now time.Time) (*BindingPreview, error) {
	old, err := r.store.SimBindings(ctx, accountID)
	if err != nil {
		return nil, err
	}
	in := []SimBindingInput{draft}
	for _, b := range old {
		if b.StrategyKey != draft.StrategyKey {
			in = append(in, SimBindingInput{StrategyKey: b.StrategyKey, AllocPct: b.AllocPct, Mode: b.Mode})
		}
	}
	list, defs, err := r.validateSimBindings(ctx, old, in, now)
	if err != nil {
		return nil, err
	}
	return r.previewBinding(ctx, accountID, list[0], defs[draft.StrategyKey], now)
}

// PreviewSimBinding 立即试算一条绑定（周末也能算：用最近一个已收盘交易日）。
func (r *Runner) PreviewSimBinding(ctx context.Context, accountID int64, key string, now time.Time) (*BindingPreview, error) {
	list, err := r.store.SimBindings(ctx, accountID)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(list, func(b store.SimBinding) bool { return b.StrategyKey == key })
	if i < 0 {
		return nil, fmt.Errorf("%w：账户没有跟踪这条策略", store.ErrSimBindingInvalid)
	}
	def, err := r.ResolveStrategy(ctx, key, now)
	if err != nil {
		return nil, err
	}
	return r.previewBinding(ctx, accountID, list[i], def, now)
}

func (r *Runner) previewBinding(ctx context.Context, accountID int64, b store.SimBinding, def StrategyDef, now time.Time) (*BindingPreview, error) {
	t, err := r.strategyTargetOf(ctx, def, now)
	if err != nil {
		return nil, err
	}
	plan, err := r.planTarget(ctx, accountID, t, StrategyRef{Key: def.Key, Name: def.Name, AllocPct: b.AllocPct, previewOnly: true}, now)
	if err != nil {
		return nil, err
	}
	gap, err := r.followGap(ctx, def, t.Date)
	if err != nil {
		return nil, err
	}
	dataTo := max(t.Date, t.DataTo)
	latest := max(dataTo, latestFinalTradingDay(ctx, r.store, now))
	if gap.Text == "" && dataTo < latest {
		gap.Text = fmt.Sprintf("行情只到 %s，尚缺 %s 的数据，请等收盘同步后重算", dataTo, latest)
	}
	if missing := plan.missingQuotes(latest); missing != "" {
		gap.Text = strings.TrimPrefix(gap.Text+"；"+missing, "；")
	}
	return &BindingPreview{Plan: plan, Date: t.Date, NextEvalAt: NextEvalAt(ctx, r.store, now), CheckStatus: def.Check, AutoBlocked: AutoSimBlock(def), Mode: b.Mode, Gap: gap.Text}, nil
}

// 指数或策略已更新，不代表每只下单标的也有当日收盘价。
func (p *RebalancePlan) missingQuotes(latest string) string {
	var gaps []string
	for _, o := range p.Orders {
		if d := p.PriceDates[o.Code]; len(latest) == len(time.DateOnly) && d < latest {
			text := fmt.Sprintf("%s 缺 %s 的行情", o.Code, latest[5:])
			if d != "" {
				text += "（取价 " + d + "）"
			}
			gaps = append(gaps, text)
		}
	}
	return strings.Join(gaps, "；")
}

// ---------- 收盘跟随 ----------

func (r *Runner) followSimAccounts(ctx context.Context, now time.Time) {
	r.evaluateSimAccounts(ctx, now, false)
}

// 例行收盘评估全部绑定。补齐数据和启动补评只处理当天被拦下的同一版本策略。
func (r *Runner) evaluateSimAccounts(ctx context.Context, now time.Time, heldOnly bool) {
	local := now.In(ds.Shanghai)
	day := local.Format(time.DateOnly)
	if local.Weekday() == time.Saturday || local.Weekday() == time.Sunday || day != ds.LatestFinalDate(now) {
		return
	}
	bindings, err := r.store.AllSimBindings(ctx)
	if err != nil || len(bindings) == 0 {
		return
	}
	// 已有当日指数正式收盘才运行，避免节假日或同步失败时使用旧信号。
	closes, err := loadMetric(ctx, r.store, r.runtime(ctx).hub, r.mkt.Roles[market.RoleClose])
	if err != nil || len(closes) == 0 || closes[len(closes)-1].Date != day {
		return
	}
	accounts, err := r.store.SimAccounts(ctx)
	if err != nil {
		return
	}
	names := map[int64]string{}
	for _, a := range accounts {
		names[a.ID] = a.Name
	}
	// 每条策略只解析、计算一次目标，记一次信号；再按绑定逐条出提案。
	done := map[string]followEvaluation{}
	resolved := map[string]bool{} // 补齐并评估过的策略：提案出好以后清掉拦截记录
	defer func() {
		for key := range resolved {
			if err := r.store.SetSetting(ctx, followHoldKey(key), ""); err != nil {
				r.logf("✗ 策略 %s 清除“等补齐”记录：%v", key, err)
			}
		}
	}()
	for _, b := range bindings {
		if ctx.Err() != nil {
			return
		}
		ev, seen := done[b.StrategyKey]
		if !seen {
			ev, err = r.evaluateFollow(ctx, bindings, b.StrategyKey, day, now, heldOnly)
			if ev.resolved {
				resolved[b.StrategyKey] = true
			}
			if err != nil && !errors.Is(err, ErrValuationUnknown) {
				r.logf("✗ 策略 %s 收盘评估：%v", b.StrategyKey, err)
			}
			done[b.StrategyKey] = ev
		}
		if !ev.ok || heldOnly && !slices.Contains(ev.waiting, b) || (b.Mode != store.SimFollowProposal && b.Mode != store.SimFollowAuto) {
			continue
		}
		if !ev.decision {
			if due, err := r.mfDue(ctx, b, day); err != nil || !due {
				continue
			}
		}
		if err := r.followBinding(ctx, b, ev.def, ev.t, day, ev.refresh, heldOnly, now); err != nil && !errors.Is(err, store.ErrSimProposalChanged) {
			if !errors.Is(err, ErrSimRiskRejected) {
				delete(resolved, b.StrategyKey) // 这次没出成：留着记录，下次同步接着出（被风控拦下的已经有结果，不算）
			}
			r.logf("✗ 模拟账户 %s 跟踪 %s：%v", names[b.AccountID], ev.def.Name, err)
		}
	}
}

type followEvaluation struct {
	def      StrategyDef
	resolved bool
	waiting  []store.SimBinding
	t        strategyTarget
	ok       bool
	decision bool // 多因子：今天是调仓决策日
	refresh  bool // 今天先被拦下、刚补齐：当天已有的未处理提案按最终结果换掉
}

func (r *Runner) evaluateFollow(ctx context.Context, bindings []store.SimBinding, key, day string, now time.Time, heldOnly bool) (followEvaluation, error) {
	var ev followEvaluation
	def, err := r.ResolveStrategy(ctx, key, now)
	if err == nil {
		err = bindable(def) // 恢复备份等途径进来的、不能上模拟盘的绑定（参照用策略等）不跟
	}
	var hold followHold
	var held, waiting bool // held：有还没补评估的拦截记录；waiting：这次仍不评估
	if err == nil {
		hold, held, err = loadFollowHold(ctx, r.store, def.Key, def.SpecVersion)
	}
	if heldOnly && err == nil {
		if !held || hold.Date != day {
			return ev, nil
		}
		// 同一策略只算一次。反复补数仍未齐时，只保留原名单中没有变动的绑定。
		for _, b := range hold.Bindings {
			if b.StrategyKey == key && slices.Contains(bindings, b) {
				ev.waiting = append(ev.waiting, b)
			}
		}
		if len(ev.waiting) == 0 {
			return ev, nil // 旧版记录没有绑定快照，也不能据此自动下单。
		}
		bindings = ev.waiting
	}
	if err == nil {
		ev.def, ev.decision = def, true
		if def.Kind == registry.KindMultiFactor {
			// 多因子按回测的调仓节奏：决策日才记信号；提案见 mfDue（决策日、新绑定、上一期还没提交时出）。
			// 决策日那天被拦下、没补上的，下一次评估仍按决策日处理，不然要干等一期。
			if ev.decision, err = r.mfDecisionDay(ctx, *def.MF, day); err == nil && held && hold.Decision {
				ev.decision = true
			}
		}
	}
	if err == nil {
		waiting, err = r.holdFollow(ctx, bindings, def, ev.decision, hold, held, day, now)
	}
	if err == nil && !waiting {
		var t strategyTarget
		if t, err = r.strategyTargetOf(ctx, def, now); err == nil && t.Date == day {
			ev.t, ev.ok, ev.refresh = t, true, held && hold.Date == day
			if ev.decision {
				RecordStrategySignal(ctx, r.store, def, t, now)
			}
		}
		if held && (ev.ok || !hold.Decision) {
			ev.resolved = true
		}
	}
	return ev, err
}

// holdFollow 判断这条策略今天是不是还不能评估：用到的数据当天不完整（见 followGap）就记下来等补齐；
// 今天被拦下过、又过了截止时间的，补齐了当天也不再出。不评估时已有的待确认提案原样保留。
func (r *Runner) holdFollow(ctx context.Context, bindings []store.SimBinding, def StrategyDef, decision bool, hold followHold, held bool, day string, now time.Time) (bool, error) {
	if held && hold.Date == day && r.followClosed(ctx, day, now) {
		r.logf("策略 %s 今天不再评估：%s，截止前没补齐；下一个交易日照常评估", def.Name, hold.Gap)
		return true, nil
	}
	gap, err := r.followGap(ctx, def, day)
	if err != nil || gap.Text == "" {
		return false, err
	}
	var waiting []store.SimBinding
	for _, b := range bindings {
		if b.StrategyKey != def.Key {
			continue
		}
		if !decision {
			// 非调仓日只等本来就要出提案的多因子绑定。
			if b.Mode == store.SimFollowTrack {
				continue
			}
			due, err := r.mfDue(ctx, b, day)
			if err != nil {
				return false, err
			}
			if !due {
				continue
			}
		}
		waiting = append(waiting, b)
	}
	if len(waiting) == 0 {
		return true, nil
	}
	r.logf("策略 %s 先不评估：今天%s，等补齐后再评估", def.Name, gap.Text)
	return true, r.store.SaveJSON(ctx, followHoldKey(def.Key), followHold{Date: day, Bindings: waiting, SpecVersion: def.SpecVersion, Gap: gap.Text, Long: gap.Long, Bars: gap.Bars,
		Decision: def.Kind == registry.KindMultiFactor && decision})
}

// mfDue 判断多因子绑定在非决策日要不要出提案：刚绑上还没出过提案、或者上一期的提案还没提交成（待确认、被作废、
// 被风控拦下）时要出——按最新截面重出一份，否则提案审批方式下决策日的提案过了当天就再也批不了，要干等一个月。
// 上一期已经提交、无需调仓或被你忽略的，等下一个决策日。
func (r *Runner) mfDue(ctx context.Context, b store.SimBinding, day string) (bool, error) {
	last, err := r.store.LatestSimProposal(ctx, b.AccountID, b.StrategyKey)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	if last.SignalDate >= day {
		return true, nil // 今天已经出过：交给 followBinding 去重（自动模拟的待提交提案还要接着提交）
	}
	switch last.Status {
	case "submitted", "no_orders", "dismissed":
		return false, nil
	}
	return true, nil
}

var errFollowChanged = errors.New("计算期间跟踪设置或策略已变化，等下一轮评估")

// followBinding 为一条绑定出当天的提案；自动模拟的绑定在策略满足条件时直接经核心风控提交。
// 自动模拟但策略不满足条件（AI 来源、体检未通过或未体检）的，当天改出提案并写明原因，不自动下单。
// refresh：今天的数据刚补齐，当天已有、还没处理的提案（按不完整的数据出的）清单变了就换成最终结果。
func (r *Runner) followBinding(ctx context.Context, b store.SimBinding, def StrategyDef, t strategyTarget, day string, refresh, heldOnly bool, now time.Time) error {
	err := r.commitFollow(ctx, b, def, t, day, refresh, now)
	if !errors.Is(err, errFollowChanged) {
		return err
	}
	// 先释放两把锁，再按新策略检查数据、调仓日并重算一次。连续编辑留到下一轮。
	list, err := r.store.AllSimBindings(ctx)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(list, func(item store.SimBinding) bool {
		return item.AccountID == b.AccountID && item.StrategyKey == b.StrategyKey
	})
	if i < 0 || list[i].Mode == store.SimFollowTrack {
		return nil
	}
	if heldOnly && b != list[i] {
		return nil
	}
	b = list[i]
	current, err := r.ResolveStrategy(ctx, b.StrategyKey, now)
	if err != nil {
		return err
	}
	// 只改资金、方式或体检时目标仓位不变，按新绑定和新体检重做委托清单即可。
	if current.SpecVersion == def.SpecVersion && current.selectionVersion == def.selectionVersion {
		return r.commitFollow(ctx, b, current, t, day, refresh, now)
	}
	if heldOnly && current.SpecVersion != def.SpecVersion {
		return nil // 补评期间改过的策略没有对应版本的等待记录。
	}
	ev, err := r.evaluateFollow(ctx, list, b.StrategyKey, day, now, heldOnly)
	if err != nil {
		return err
	}
	if !ev.ok {
		return errFollowChanged // 新策略可能刚记下缺数，不让外层清掉它。
	}
	if !ev.decision {
		if due, err := r.mfDue(ctx, b, day); err != nil || !due {
			return err
		}
	}
	return r.commitFollow(ctx, b, ev.def, ev.t, day, ev.refresh, now)
}

func (r *Runner) commitFollow(ctx context.Context, b store.SimBinding, def StrategyDef, t strategyTarget, day string, refresh bool, now time.Time) error {
	unlock := r.store.LockSimOrders()
	defer unlock()
	bindings, err := r.store.SimBindings(ctx, b.AccountID)
	if err != nil {
		return err
	}
	if !slices.Contains(bindings, b) {
		return errFollowChanged
	}
	proposal, err := r.store.DailySimProposal(ctx, b.AccountID, b.StrategyKey, day)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	refresh = refresh && (proposal.Status == "pending" || proposal.Status == "no_orders")
	if proposal.ID != 0 && !refresh && (proposal.Mode != store.SimFollowAuto || proposal.Status != "pending") {
		return nil
	}
	plan, err := r.planTarget(ctx, b.AccountID, t, StrategyRef{Key: b.StrategyKey, Name: def.Name, AllocPct: b.AllocPct, proposal: true}, now)
	if err != nil {
		return err
	}
	// 编辑和体检可与目标计算、账户回放并行。只把最后一次核对到写入之间串起来。
	unlockEdit := r.store.LockStrategyEdit()
	defer unlockEdit()
	current, err := r.ResolveStrategy(ctx, b.StrategyKey, now)
	if err != nil {
		return err
	}
	if current.SpecVersion != def.SpecVersion || current.selectionVersion != def.selectionVersion || current.Source != def.Source || current.Check != def.Check {
		return errFollowChanged
	}
	def = current
	versionChanged := proposal.SpecVersion != "" && proposal.SpecVersion != def.SpecVersion
	if proposal.ID == 0 || versionChanged || (refresh && !sameSimProposal(plan, proposal)) {
		encoded, err := json.Marshal(plan)
		if err != nil {
			return err
		}
		mode, reason := b.Mode, ""
		if mode == store.SimFollowAuto {
			if block := AutoSimBlock(def); block != "" {
				mode, reason = store.SimFollowProposal, block+"；今天改为提案审批，需要你确认"
			}
		}
		status := "pending"
		if len(plan.Orders) == 0 {
			status = "no_orders"
		}
		next := store.SimProposal{AccountID: b.AccountID, StrategyKey: b.StrategyKey, SignalDate: day, Plan: encoded,
			Mode: mode, Status: status, Reason: reason, SpecVersion: def.SpecVersion, CheckStatus: def.Check}
		if proposal.ID == 0 {
			proposal, err = r.store.SaveSimProposal(ctx, next, now)
		} else {
			proposal, err = r.store.ReplaceSimProposal(ctx, proposal.ID, next, now)
		}
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
	}
	if proposal.Mode != store.SimFollowAuto || proposal.Status != "pending" {
		return nil
	}
	// 当天已有、上一轮没提交成的自动模拟提案：提交前再判一次门槛（期间可能改了策略或体检结论），不满足就改成提案审批。
	if block := AutoSimBlock(def); block != "" {
		return r.store.DemoteAutoSimProposal(ctx, b.AccountID, proposal.ID, block+"；今天改为提案审批，需要你确认", now)
	}
	if !sameSimProposal(plan, proposal) {
		return r.store.ResolveSimProposal(ctx, b.AccountID, proposal.ID, "superseded", "账户或策略调仓目标已变化", now)
	}
	ids, err := placeSimOrders(ctx, r.store, r.runtime(ctx).hub, r.mkt, b.AccountID, plan.Orders, "strategy", now, proposal.ID, def.SpecVersion, b.StrategyKey)
	if errors.Is(err, ErrSimRiskRejected) {
		return errors.Join(err, r.store.RejectAutoSimProposal(ctx, proposal, err.Error(), now))
	}
	if err != nil {
		return err
	}
	return r.store.AddAudit(ctx, "strategy", "sim.follow.submit", strconv.FormatInt(b.AccountID, 10),
		map[string]any{"strategyKey": b.StrategyKey, "signalDate": day, "proposalId": proposal.ID, "count": len(ids)}, now)
}

func sameSimProposal(plan *RebalancePlan, proposal store.SimProposal) bool {
	var saved RebalancePlan
	return json.Unmarshal(proposal.Plan, &saved) == nil && slices.Equal(saved.Orders, plan.Orders) && slices.Equal(saved.Targets, plan.Targets)
}

// ApproveSimProposal 批准一份待确认的提案：按提案的策略重新计算，信号日、策略版本和委托清单都没变才经核心风控提交。
func (r *Runner) ApproveSimProposal(ctx context.Context, accountID, id int64, now time.Time) ([]int64, error) {
	unlock := r.store.LockSimOrders()
	defer unlock()
	proposal, err := r.store.SimProposal(ctx, accountID, id)
	if err != nil {
		return nil, err
	}
	if proposal.Mode != store.SimFollowProposal || proposal.Status != "pending" {
		return nil, store.ErrSimProposalChanged
	}
	// 批不了的提案不留在待办里：标成已失效并写明原因，接口返回 409 带同一句原因（刷新后从待办消失，提案历史里看得到原因）。
	list, err := r.store.SimBindings(ctx, accountID)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(list, func(b store.SimBinding) bool { return b.StrategyKey == proposal.StrategyKey })
	if i < 0 {
		return nil, r.supersedeProposal(ctx, proposal, "已停止跟踪这条策略，这份提案作废", now)
	}
	def, err := r.ResolveStrategy(ctx, proposal.StrategyKey, now)
	if errors.Is(err, ErrStrategyGone) {
		return nil, r.supersedeProposal(ctx, proposal, "这条策略已被删除，这份提案作废", now)
	} else if err != nil {
		return nil, err
	}
	if proposal.SpecVersion != "" && proposal.SpecVersion != def.SpecVersion {
		return nil, r.supersedeProposal(ctx, proposal, "策略在出提案之后改过，这份清单不再适用；下一个交易日收盘后按新版本重新生成", now)
	}
	// 最近一个收盘日的数据不完整：算不出可比的清单，也还没有新提案。只提示，不把这份提案标成已失效。
	if why, err := r.approveBlock(ctx, def, proposal, now); err != nil {
		return nil, err
	} else if why != "" {
		return nil, errors.New(why)
	}
	t, err := r.strategyTargetOf(ctx, def, now)
	if err != nil {
		return nil, err
	}
	if t.Date != proposal.SignalDate {
		return nil, r.supersedeProposal(ctx, proposal, fmt.Sprintf("这份提案是按 %s 收盘算的，现在已经有 %s 的收盘数据，清单不再适用；以新的收盘提案为准", proposal.SignalDate, t.Date), now)
	}
	plan, err := r.planTarget(ctx, accountID, t, StrategyRef{Key: proposal.StrategyKey, Name: def.Name, AllocPct: list[i].AllocPct}, now)
	if err != nil {
		return nil, err
	}
	if len(plan.Orders) == 0 || !sameSimProposal(plan, proposal) {
		return nil, r.supersedeProposal(ctx, proposal, "账户的现金或持仓已经变了（比如刚批准了另一条策略的提案），这份清单不再适用；下一个交易日收盘后重新生成", now)
	}
	unlockEdit := r.store.LockStrategyEdit()
	defer unlockEdit()
	current, err := r.ResolveStrategy(ctx, proposal.StrategyKey, now)
	if err != nil {
		return nil, err
	}
	if current.SpecVersion != def.SpecVersion || current.selectionVersion != def.selectionVersion {
		return nil, r.supersedeProposal(ctx, proposal, "计算期间策略已修改，原提案已失效", now)
	}
	return placeSimOrders(ctx, r.store, r.runtime(ctx).hub, r.mkt, accountID, plan.Orders, "strategy", now, id, def.SpecVersion, proposal.StrategyKey)
}

// ProposalStaleError 表示提案已经作废（原因写在 Reason 里）；errors.Is(err, store.ErrSimProposalChanged) 为真，接口返回 409。
type ProposalStaleError struct{ Reason string }

func (e *ProposalStaleError) Error() string { return e.Reason }
func (e *ProposalStaleError) Unwrap() error { return store.ErrSimProposalChanged }

// supersedeProposal 把待确认的提案标成已失效并写明原因，返回带同一句原因的 ProposalStaleError。
func (r *Runner) supersedeProposal(ctx context.Context, p store.SimProposal, reason string, now time.Time) error {
	if err := r.store.ResolveSimProposal(ctx, p.AccountID, p.ID, "superseded", reason, now); err != nil && !errors.Is(err, store.ErrSimProposalChanged) {
		return err
	}
	return &ProposalStaleError{Reason: reason}
}

// CustomStrategyKey 是已保存的自定义 / 轮动策略在委托上的标记（与策略注册表的 key 约定一致）。
func CustomStrategyKey(id int64) string { return registry.KeyPrefixCustom + strconv.FormatInt(id, 10) }

// MultiFactorKey 是多因子方案在委托上的标记。
func MultiFactorKey(id int64) string { return registry.KeyPrefixMF + strconv.FormatInt(id, 10) }

// followRef：单策略跟随沿用“整个账户跟随”的资金规模（资金上限 100%），但同样只动策略范围内、归它名下的持仓。
func followRef(strategy store.CustomStrategyItem) StrategyRef {
	return StrategyRef{Key: CustomStrategyKey(strategy.ID), Name: strategy.Name, AllocPct: 1}
}

func (r *Runner) DismissSimProposal(ctx context.Context, accountID, id int64, now time.Time) error {
	unlock := r.store.LockSimOrders()
	defer unlock()
	p, err := r.store.SimProposal(ctx, accountID, id)
	if err != nil {
		return err
	}
	if p.Mode != store.SimFollowProposal || p.Status != "pending" {
		return store.ErrSimProposalChanged
	}
	return r.store.ResolveSimProposal(ctx, accountID, id, "dismissed", "用户忽略", now)
}
