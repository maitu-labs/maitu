package job

import (
	"context"
	"math"
	"slices"
	"time"

	"market-thermometer/internal/sim"
	"market-thermometer/internal/store"
	"market-thermometer/internal/strategy/registry"
)

// v6-W1b 我的策略的上线记录（方案 4.6 第 7 条）：跟踪中的策略（绑了模拟盘，含“只记录”），每个交易日收盘后
// 目标仓位发生变化时记一条 strategy 信号（方向、目标仓位、spec_version）。评估复用现有框架，按新的目标仓位持有标的；
// 超额的基线：条件择时、大盘择时相对满仓持有标的自身（与策略库“相对标的买入持有”同一口径），
// 轮动相对标的池等权、多因子相对沪深300 全收益。现金收益为零，基准不随仓位缩放。
// 第一次看到某个版本时只记下当时的目标作基线，不记信号；改了策略（spec_version 变了）从新版本重新起算，旧版本的记录保留。

// TrackDefaultHorizon 是策略库卡片和“策略跟踪”分段上展示上线记录的期限（交易日）。
const TrackDefaultHorizon = 20

// TrackState 是一条策略最近一次收盘评估的目标（存在 app_config，按策略 key）。
type TrackState struct {
	Date        string       `json:"date"`
	SpecVersion string       `json:"specVersion"`
	Weight      float64      `json:"weight"`
	Targets     []sim.Target `json:"targets"`
}

func trackStateKey(key string) string { return "strategy_track_state:" + key }

func loadTrackState(ctx context.Context, st *store.Store, key string) (TrackState, bool, error) {
	var s TrackState
	ok, err := st.LoadJSON(ctx, trackStateKey(key), &s)
	return s, ok && s.Date != "", err
}

// sameTargets 比较两组目标（代码与权重，权重差不到万分之一视为相同）。
func sameTargets(a, b []sim.Target) bool {
	w := func(ts []sim.Target) map[string]float64 {
		m := map[string]float64{}
		for _, t := range ts {
			if t.Weight > 1e-9 {
				m[t.Code] += t.Weight
			}
		}
		return m
	}
	ma, mb := w(a), w(b)
	if len(ma) != len(mb) {
		return false
	}
	for code, x := range ma {
		if y, ok := mb[code]; !ok || math.Abs(x-y) > 1e-4 {
			return false
		}
	}
	return true
}

func targetCodes(ts []sim.Target) []string {
	var out []string
	for _, t := range ts {
		if t.Weight > 1e-9 && !slices.Contains(out, t.Code) {
			out = append(out, t.Code)
		}
	}
	slices.Sort(out)
	return out
}

// RecordStrategySignal 记下一条策略在 t.Date 收盘后的目标；和上一次评估相比目标变了就追加一条 strategy 信号。
// 只在 t.Date 是最近一个已收盘交易日时记录（与 RecordScoreSignals 同一守卫）；按 dedup_key 幂等，重算不重复记。返回是否新写入。
func RecordStrategySignal(ctx context.Context, st *store.Store, def StrategyDef, t strategyTarget, now time.Time) bool {
	if st == nil || t.Date == "" || t.Date != latestFinalTradingDay(ctx, st, now) {
		return false
	}
	next := TrackState{Date: t.Date, SpecVersion: def.SpecVersion, Weight: t.Weight(), Targets: slices.Clone(t.Targets)}
	prev, ok, err := loadTrackState(ctx, st, def.Key)
	if err != nil {
		return false
	}
	save := func() { _ = st.SaveJSON(ctx, trackStateKey(def.Key), next) }
	if !ok || prev.SpecVersion != def.SpecVersion {
		save() // 基线：第一次跟踪或改了策略
		return false
	}
	if prev.Date > t.Date || sameTargets(prev.Targets, t.Targets) {
		if prev.Date < t.Date {
			save()
		}
		return false
	}
	side := 0
	switch {
	case next.Weight > prev.Weight+1e-9:
		side = 1
	case next.Weight < prev.Weight-1e-9:
		side = -1
	}
	codes := targetCodes(t.Targets)
	if len(codes) == 0 {
		codes = targetCodes(prev.Targets) // 转空仓：评估的是离开的那篮标的
	}
	rec := store.SignalRecord{Kind: store.SignalStrategy, Subject: def.Key, EmittedAt: now, TradeDate: t.Date, ParamsVersion: def.SpecVersion,
		DedupKey: "strategy:" + def.Key + ":" + t.Date + ":" + def.SpecVersion}
	payload := map[string]any{
		"weight": next.Weight, "prevWeight": prev.Weight, "side": side, "codes": codes, "targets": next.Targets, "prevTargets": prev.Targets,
		"name": def.Name, "kind": def.Kind, "specVersion": def.SpecVersion,
	}
	// 评估的基线（见 specOf）：轮动相对标的池等权，多因子相对沪深300 全收益，其余相对满仓持有标的自身。
	if def.Kind == registry.KindRotation && def.Custom != nil && def.Custom.Rotation != nil {
		payload["pool"] = slices.Clone(def.Custom.Rotation.Universe)
	}
	inserted := appendSignal(ctx, st, rec, payload)
	save()
	return inserted
}

// StrategyLive 是策略的上线记录摘要（/api/strategies 的 live、“策略跟踪”分段每行的上线表现）。
type StrategyLive struct {
	Note       string   `json:"note,omitempty"`
	Estimated  int      `json:"estimated,omitempty"`
	Tracking   bool     `json:"tracking"` // 有没有绑在模拟盘上（含“只记录”）
	Since      string   `json:"since,omitempty"`
	Recorded   int      `json:"recorded"`
	Matured    int      `json:"matured"`
	MinSamples int      `json:"minSamples"`
	FirstDue   string   `json:"firstDue,omitempty"`
	Horizon    int      `json:"horizon"`
	HitN       int      `json:"hitN"`
	Hits       int      `json:"hits"`
	ExcessN    *int     `json:"excessN"`
	HitRate    *float64 `json:"hitRate"`
	AvgExcess  *float64 `json:"avgExcess"`
	// Verdict：none 未跟踪 / collecting 积累中 / win 跑赢 / lose 跑输 / tie 持平 / unknown 数据不全。
	Verdict string `json:"verdict"`
}

// LiveStrategyRecord 汇总一条策略当前版本的上线记录。
func LiveStrategyRecord(ctx context.Context, st *store.Store, cal *TrackCalendar, key, version string, tracking bool, horizon int) (StrategyLive, error) {
	live, _, err := LiveTrackRecord(ctx, st, store.SignalStrategy, key, version, horizon)
	if err != nil {
		return StrategyLive{}, err
	}
	out := StrategyLive{Estimated: live.Estimated, Tracking: tracking, Since: live.Since, Recorded: live.Count, Matured: live.N, MinSamples: TrackMinSamples,
		HitN: live.HitN, Hits: live.Hits, ExcessN: live.ExcessN,
		Note: live.Note, Horizon: horizon, HitRate: live.HitRate, AvgExcess: live.AvgExcess, Verdict: TrackLiveVerdict(live)}
	if !tracking && live.Count == 0 {
		out.Verdict = TrackLiveNone
	}
	if cal != nil {
		if out.FirstDue, err = cal.FirstDue(ctx, live.FirstEmitted, horizon); err != nil {
			return StrategyLive{}, err
		}
	}
	return out, nil
}

// portfolioTrackSpec 按信号留档的绝对权重买入持有。旧信号只有代码和总仓位时才等权分配。
func portfolioTrackSpec(weight float64, targets []sim.Target, codes []string) (trackSpec, bool) {
	spec := trackSpec{weights: map[string]float64{}, exposure: 1, directional: true, hitOnExcess: true, vsHold: true}
	if len(targets) == 0 && weight > 0 {
		if len(codes) == 0 {
			return trackSpec{}, false
		}
		spec.equalEstimate = true
		for _, code := range codes {
			targets = append(targets, sim.Target{Code: code, Weight: weight / float64(len(codes))})
		}
	}
	total := 0.0
	for _, t := range targets {
		if t.Weight == 0 {
			continue
		}
		if !isAShareCode(t.Code) || t.Weight < 0 {
			return trackSpec{}, false
		}
		if _, seen := spec.weights[t.Code]; !seen {
			spec.codes = append(spec.codes, t.Code)
		}
		spec.weights[t.Code] += t.Weight
		total += t.Weight
	}
	return spec, math.Abs(total-weight) < 1e-6
}
