package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"

	"market-thermometer/internal/backtest"
	"market-thermometer/internal/engine"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/screen"
	"market-thermometer/internal/store"
	"market-thermometer/internal/strategy/registry"
)

// v6-W3 信号表现（方案 4.6、6.4）：“策略 · 信号表现”页的总表，每类信号一行，回测和上线分成两段、各写各的结论：
//
//	backtest { available, from, to, unit, n, hitRate, avgExcess, maxDD, baseline, approx, verdict: win|lose|none }
//	live     { since, recorded, matured, minSamples, firstDue, excessN, hitN, hits, hitRate, avgExcess, maxDD, observed, verdict: collecting|win|lose|none }
//
// 不再合成分档。v5 的旧字段 tier、tierReason、counts（以及 liveCount、since、sufficient、verdict）保留了一个版本，
// v6-W7 全局搜索确认没有页面、AI 工具和推送再读它们后删除。
//
// 口径：择时信号的上线样本只算正式底部 / 顶部信号（job.LiveTrackRecord 汇总时过滤，signal_log 不改），观察、警戒事件另计 observed；
// 仓位与择时按当前参数版本统计。

// 回测结论。
const (
	btTie  = "tie"
	btWin  = "win"
	btLose = "lose"
	btNone = "none"
)

// trackOverviewBacktest 是一行的回测段。比率为 nil 表示不适用或算不出；*Of 是悬停里的口径。
type trackOverviewBacktest struct {
	Available bool     `json:"available"`
	Updating  bool     `json:"updating,omitempty"`
	From      string   `json:"from,omitempty"`
	To        string   `json:"to,omitempty"`
	Unit      string   `json:"unit,omitempty"` // 样本单位：次（信号）| 交易日 | 期（调仓）
	N         int      `json:"n"`
	HitRate   *float64 `json:"hitRate"`
	AvgExcess *float64 `json:"avgExcess"`
	MaxDD     *float64 `json:"maxDD"`
	Baseline  string   `json:"baseline,omitempty"` // 对比谁：买入持有 / 只看估值 / 随机买入 / 沪深300
	Annual    bool     `json:"annual"`             // 超额是年化差（仓位、选股）；否则是前瞻期内的平均超额（择时）
	Approx    bool     `json:"approx"`             // 旧版近似回测标志，原列排序的方案为 false
	Verdict   string   `json:"verdict"`            // win | lose | none
	SampleOf  string   `json:"sampleOf,omitempty"`
	HitOf     string   `json:"hitOf,omitempty"`
	ExcessOf  string   `json:"excessOf,omitempty"`
	MaxDDOf   string   `json:"maxDDOf,omitempty"`
	Note      string   `json:"note,omitempty"` // 没有回测时的白话原因
}

// trackOverviewLive 是一行的上线段。到期样本不足 minSamples 时比率为 nil，只给次数。
type trackOverviewLive struct {
	Note       string   `json:"note,omitempty"`
	Estimated  int      `json:"estimated,omitempty"`
	Since      string   `json:"since,omitempty"` // 计入样本的最早一条记录的交易日
	Recorded   int      `json:"recorded"`        // 已记录（含未到期）
	Matured    int      `json:"matured"`         // 已满前瞻期并评估
	EntryDays  int      `json:"entryDays,omitempty"`
	MinSamples int      `json:"minSamples"`
	FirstDue   string   `json:"firstDue,omitempty"` // 最早一条记录的预计到期日（未来日历按工作日估算，界面写“约”）
	ExcessN    *int     `json:"excessN,omitempty"`
	HitN       int      `json:"hitN"`
	Hits       int      `json:"hits"`
	HitRate    *float64 `json:"hitRate"`
	AvgExcess  *float64 `json:"avgExcess"` // 平均超额；没有超额的信号（择时）是方向化平均收益，见 excessOf
	MaxDD      *float64 `json:"maxDD"`
	Observed   int      `json:"observed"`  // 择时：另有观察、警戒事件次数，不计入
	Versioned  bool     `json:"versioned"` // 按当前参数版本统计（仓位、择时）
	Verdict    string   `json:"verdict"`   // collecting | win | lose | tie | unknown | none
	HitOf      string   `json:"hitOf,omitempty"`
	ExcessOf   string   `json:"excessOf,omitempty"`
	MaxDDOf    string   `json:"maxDDOf,omitempty"`
}

// trackOverviewPush 是一行的推送开关（方案 0.5 C1）。master：信号推送总开关是否打开（关着时这一行开着也不推）。
type trackOverviewPush struct {
	Enabled      bool `json:"enabled"`
	Configurable bool `json:"configurable"`
	Master       bool `json:"master"`
}

type trackOverviewRow struct {
	Key      string                `json:"key"` // kind 或 kind:subject
	Kind     string                `json:"kind"`
	Subject  string                `json:"subject"`
	Label    string                `json:"label"`
	Desc     string                `json:"desc"`
	Group    string                `json:"group"` // market | strategy | screener | event
	Backtest trackOverviewBacktest `json:"backtest"`
	Live     trackOverviewLive     `json:"live"`
	Push     trackOverviewPush     `json:"push"`
}

type trackOverviewResponse struct {
	Horizon    int `json:"horizon"`
	MinSamples int `json:"minSamples"`
	// LiveSince：本机最早一条上线记录的交易日（不分类别、不分参数版本）。
	LiveSince string `json:"liveSince,omitempty"`
	// FirstDue：所有行里最早一条记录的预计到期日；AnyMatured：已经有行出现到期样本。
	FirstDue   string             `json:"firstDue,omitempty"`
	AnyMatured bool               `json:"anyMatured"`
	Rows       []trackOverviewRow `json:"rows"`
}

var trackOverviewEvents = []struct{ kind, label, desc string }{
	{store.SignalUnusual, "自选异动", "自选和持仓出现盘中异动时记一笔，看之后涨跌"},
	{store.SignalAlert, "价格告警", "你设的价格或条件告警触发时记一笔"},
	{store.SignalNews, "重要资讯", "重要度 ≥2 且关联到证券的资讯簇"},
	// v4 P10：资讯 AI 的利好 / 利空判断（决策 D4）；个股按所属行业等权成分算超额，行业按沪深300 算超额。
	{store.SignalNewsAI, "资讯 AI 方向判断", "AI 判断资讯对个股或行业是利好还是利空，看之后相对行业（或沪深300）的超额"},
}

func parseTrackHorizon(raw string) (int, bool) {
	if raw == "" {
		return 20, true
	}
	h, err := strconv.Atoi(raw)
	if err != nil || !job.ValidTrackHorizon(h) {
		return 0, false
	}
	return h, true
}

// trackOverview GET /api/track-record/overview?horizon=
func (s *Server) trackOverview(w http.ResponseWriter, r *http.Request) {
	horizon, ok := parseTrackHorizon(r.URL.Query().Get("horizon"))
	if !ok {
		writeErr(w, http.StatusBadRequest, "horizon 须为 1 / 5 / 20 / 60")
		return
	}
	resp, err := s.buildTrackOverview(r.Context(), horizon)
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// trackPushPut PUT /api/track-record/push {key, enabled}：设置“信号表现”某一行的推送开关（存进现有通知设置）。
// 目前只有择时信号一行可配置（其余行没有推送）。
func (s *Server) trackPushPut(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Key     string `json:"key"`
		Enabled *bool  `json:"enabled"`
	}
	if !decodeJSON(w, r, &req, 4<<10) {
		return
	}
	if req.Enabled == nil {
		writeErr(w, http.StatusBadRequest, "缺少 enabled")
		return
	}
	ok, err := job.SetTrackPush(r.Context(), s.store, req.Key, *req.Enabled)
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	if !ok {
		writeErr(w, http.StatusBadRequest, "这一行没有推送开关")
		return
	}
	s.audit(r.Context(), "notify.track_push", req.Key, map[string]any{"enabled": *req.Enabled})
	push, err := s.trackPush(r.Context(), req.Key)
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"key": req.Key, "push": push})
}

func (s *Server) trackPush(ctx context.Context, kind string) (trackOverviewPush, error) {
	enabled, configurable, err := job.TrackPushEnabled(ctx, s.store, kind)
	if err != nil || !configurable {
		return trackOverviewPush{}, err
	}
	master, err := s.store.Setting(ctx, job.SettingSignals)
	return trackOverviewPush{Enabled: enabled, Configurable: true, Master: master == "on"}, err
}

// buildTrackOverview 汇总信号表现总表（只读）；“AI 解读这张表”的事实包与 get_track_record 工具也用它。
func (s *Server) buildTrackOverview(ctx context.Context, horizon int) (trackOverviewResponse, error) {
	p, err := s.store.ActiveParams(ctx, s.now())
	if err != nil {
		return trackOverviewResponse{}, err
	}
	version := p.Version()
	res, reason := s.thermometerBacktest(ctx)
	cal := job.NewTrackCalendar(s.store)
	var rows []trackOverviewRow

	// 仓位建议与择时信号：同一次温度计回测。
	posDesc := "首页的建议仓位：估值档定底仓，温度计信号加减仓"
	if p.Position.Rule == engine.PositionRuleValuation {
		posDesc = "首页的建议仓位：只看估值，便宜满仓、昂贵空仓、合理维持"
	}
	posRow := trackOverviewRow{Kind: store.SignalPosition, Subject: market.CN.ID, Label: "仓位建议", Group: "market", Desc: posDesc}
	posRow.Backtest = positionOverviewStats(res, reason, horizon)
	timRow := trackOverviewRow{Kind: store.SignalTiming, Subject: market.CN.ID, Label: "择时信号", Group: "market",
		Desc: "温度计的正式底部 / 顶部信号（设计上每年 1–3 次）"}
	timRow.Backtest = timingOverviewStats(res, reason, horizon)
	// 择时上线一段减去和回测同一个随机买入基线（回测的 BaseRate），同一行两列才是同一口径（v6 评审第 1 条）。
	timingBase := timingBaseRate(res, reason, horizon)
	for _, row := range []*trackOverviewRow{&posRow, &timRow} {
		if err := s.fillTrackLive(ctx, cal, row, version, horizon, timingBase); err != nil {
			return trackOverviewResponse{}, err
		}
		rows = append(rows, *row)
	}

	// 选股方案：每个支持回测的内置方案一行。
	summaries, err := job.CachedPresetBacktests(ctx, s.store)
	if err != nil {
		return trackOverviewResponse{}, err
	}
	for _, preset := range screen.Presets {
		if preset.Factor == "" {
			continue
		}
		row := trackOverviewRow{Kind: store.SignalScreener, Subject: preset.ID, Label: preset.Label, Group: "screener",
			Desc: "每天收盘后按这个方案选出的前几只"}
		row.Backtest = presetOverviewStats(summaries[preset.ID])
		if err := s.fillTrackLive(ctx, cal, &row, "", horizon, nil); err != nil {
			return trackOverviewResponse{}, err
		}
		rows = append(rows, row)
	}

	// 没有历史回放的事件类信号：只有上线一段。
	for _, ev := range trackOverviewEvents {
		row := trackOverviewRow{Kind: ev.kind, Label: ev.label, Desc: ev.desc, Group: "event",
			Backtest: trackOverviewBacktest{Verdict: btNone, Note: "没有历史回放，只看上线以来"}}
		if err := s.fillTrackLive(ctx, cal, &row, "", horizon, nil); err != nil {
			return trackOverviewResponse{}, err
		}
		rows = append(rows, row)
	}

	// v6-W1b：我的策略（绑在模拟盘上的策略，含“只记录”），每条一行。
	mine, err := s.strategyOverviewRows(ctx, cal, horizon)
	if err != nil {
		return trackOverviewResponse{}, err
	}
	rows = append(rows, mine...)

	resp := trackOverviewResponse{Horizon: horizon, MinSamples: job.TrackMinSamples, Rows: rows}
	for _, row := range rows {
		if row.Live.Matured > 0 {
			resp.AnyMatured = true
		}
		if row.Live.FirstDue != "" && (resp.FirstDue == "" || row.Live.FirstDue < resp.FirstDue) {
			resp.FirstDue = row.Live.FirstDue
		}
	}
	if resp.LiveSince, err = s.store.SignalLogSince(ctx); err != nil {
		return trackOverviewResponse{}, err
	}
	return resp, nil
}

// fillTrackLive 补 key、上线段与推送开关。timingBase 是择时行上线超额要减去的随机买入基线（其余行传 nil）。
func (s *Server) fillTrackLive(ctx context.Context, cal *job.TrackCalendar, row *trackOverviewRow, version string, horizon int, timingBase *float64) error {
	row.Key = row.Kind
	if row.Subject != "" && row.Group == "screener" {
		row.Key = row.Kind + ":" + row.Subject
	}
	live, sufficient, err := job.LiveTrackRecord(ctx, s.store, row.Kind, row.Subject, version, horizon)
	if err != nil {
		return err
	}
	compared := live
	if row.Kind == store.SignalTiming {
		compared = job.TrackLiveAgainst(live, timingBase)
	}
	row.Live = liveOverviewStats(compared, sufficient, horizon, row.Kind)
	row.Live.Versioned = version != ""
	if row.Live.FirstDue, err = cal.FirstDue(ctx, live.FirstEmitted, horizon); err != nil {
		return err
	}
	if row.Push, err = s.trackPush(ctx, row.Kind); err != nil {
		return err
	}
	return nil
}

func liveOverviewStats(live job.TrackLive, sufficient bool, horizon int, kind string) trackOverviewLive {
	h := strconv.Itoa(horizon)
	out := trackOverviewLive{Note: live.Note, Estimated: live.Estimated, Since: live.Since, Recorded: live.Count, Matured: live.N, MinSamples: job.TrackMinSamples,
		EntryDays: live.EntryDays, HitN: live.HitN, Hits: live.Hits, ExcessN: live.ExcessN, Observed: live.Observed, Verdict: job.TrackLiveVerdict(live),
		HitOf: "满 " + h + " 个交易日后方向对了的比例", MaxDDOf: "持有 " + h + " 个交易日内的最大回撤（平均）"}
	switch kind {
	case store.SignalPosition:
		out.HitOf = "建议仓位高于 / 低于 50% 时，之后 " + h + " 个交易日沪深300 同向的比例"
		out.ExcessOf = "按建议仓位持有 " + h + " 个交易日的收益，减去满仓沪深300 的收益（平均）"
	case store.SignalScreener:
		out.ExcessOf = h + " 个交易日后相对" + backtest.MultiFactorBenchmark + "的平均超额"
	case store.SignalTiming:
		out.ExcessOf = "正式底部、顶部信号之后 " + h + " 个交易日的方向化收益，减去任意一天买入的平均收益（和回测同一个随机买入基线）"
	default:
		out.ExcessOf = h + " 个交易日后相对沪深300（或所属行业）的超额（平均）"
	}
	if !sufficient {
		out.HitRate = live.HitRate // 策略方向已满额时，即使可比超额不足也能看命中率
		return out
	}
	// 只给和基准可比的超额：择时信号的方向化收益要先减去随机买入基线（TrackLiveAgainst），基线不可用时留空、结论 unknown。
	out.HitRate, out.MaxDD, out.AvgExcess = live.HitRate, live.MaxDD, live.AvgExcess
	return out
}

// timingBaseRate 是择时回测在该期限的随机买入基线（任意一天买入的平均前瞻收益）；回测不可用时为 nil。
func timingBaseRate(res backtest.Result, reason string, horizon int) *float64 {
	if reason != "" {
		return nil
	}
	if bt, _ := timingBacktest(res, horizon); bt != nil {
		return bt.BaseRet
	}
	return nil
}

// 与前端 annualExcess 同样保留 9 位小数，±0.1 个百分点（含边界）算持平。
func presetTied(v float64) bool { return math.Abs(math.Round(v*1e9)) <= 1e6 }

func backtestVerdict(excess *float64, originalPreset bool) string {
	switch {
	case excess == nil:
		return btNone
	case originalPreset && presetTied(*excess):
		return btTie
	case *excess >= 0:
		return btWin
	default:
		return btLose
	}
}

// positionOverviewStats：回测样本为逐日仓位；命中 = 建议仓位高于 / 低于 50% 时，之后 horizon 日沪深300 同向（与上线口径一致）。
func positionOverviewStats(res backtest.Result, reason string, horizon int) trackOverviewBacktest {
	if reason != "" {
		return trackOverviewBacktest{Verdict: btNone, Note: reason}
	}
	bt, why := positionBacktest(res)
	if bt == nil {
		return trackOverviewBacktest{Verdict: btNone, Note: why}
	}
	h := strconv.Itoa(horizon)
	out := trackOverviewBacktest{Available: true, From: bt.From, To: bt.To, Unit: "交易日", Baseline: bt.Baseline.Label, Annual: true,
		AvgExcess: floatOrNil(bt.Excess), MaxDD: floatOrNil(bt.Strategy.MaxDD),
		SampleOf: "回测区间里建议仓位不是 50% 的交易日",
		HitOf:    "建议仓位高于 / 低于 50% 时，之后 " + h + " 个交易日沪深300 同向的比例",
		ExcessOf: "按这条规则持仓的年化收益，减去「" + bt.Baseline.Label + "」的年化收益（下一交易日收盘成交，单边万 5）",
		MaxDDOf:  "按这条规则持仓的净值最大回撤"}
	for _, st := range res.Strategies {
		if st.Name == bt.Strategy.Name {
			out.N, out.HitRate = positionHitRate(st.Position, res.Close, horizon)
		}
	}
	out.Verdict = backtestVerdict(out.AvgExcess, false)
	return out
}

// positionHitRate 统计建议仓位偏多（>50%）或偏空（<50%）的交易日里，之后 horizon 日指数同向的比例。
func positionHitRate(weights, closes []float64, horizon int) (int, *float64) {
	n, hit := 0, 0
	for i := 0; i+horizon < len(closes) && i < len(weights); i++ {
		w := weights[i]
		if math.Abs(w-0.5) < 1e-9 || closes[i] <= 0 {
			continue
		}
		ret := closes[i+horizon]/closes[i] - 1
		n++
		if (w > 0.5 && ret > 0) || (w < 0.5 && ret < 0) {
			hit++
		}
	}
	if n == 0 {
		return 0, nil
	}
	return n, floatOrNil(float64(hit) / float64(n))
}

// timingOverviewStats：回测样本为正式择时信号；回撤用信号后最大不利波动（看多为最大跌幅，看空为最大涨幅取负）的中位数。
func timingOverviewStats(res backtest.Result, reason string, horizon int) trackOverviewBacktest {
	if reason != "" {
		return trackOverviewBacktest{Verdict: btNone, Note: reason}
	}
	bt, why := timingBacktest(res, horizon)
	if bt == nil {
		return trackOverviewBacktest{Verdict: btNone, Note: why}
	}
	h := strconv.Itoa(horizon)
	out := trackOverviewBacktest{Available: true, From: bt.From, To: bt.To, Unit: "次", N: bt.Signals, Baseline: "随机买入",
		HitRate: bt.HitRate, AvgExcess: floatOrNil(bt.Excess),
		SampleOf: "回测区间里的正式底部、顶部信号（不含观察级）",
		HitOf:    "正式信号之后 " + h + " 个交易日方向对了的比例（底部看涨、顶部看跌）",
		ExcessOf: "正式底部、顶部信号之后 " + h + " 个交易日的方向化收益，减去任意一天买入的平均收益",
		MaxDDOf:  "信号后 " + strconv.Itoa(res.Config.MAEWindow) + " 个交易日最大不利波动（中位数）"}
	out.MaxDD = timingAdverseMedian(res.Signals)
	out.Verdict = backtestVerdict(out.AvgExcess, false)
	return out
}

func timingAdverseMedian(signals []backtest.Signal) *float64 {
	var xs []float64
	for _, sig := range signals {
		if sig.Source != "thermometer" || sig.MAE == nil {
			continue
		}
		v := *sig.MAE
		if sig.Side < 0 {
			v = -v // 看空信号的不利波动是上涨
		}
		xs = append(xs, math.Min(0, v))
	}
	if len(xs) == 0 {
		return nil
	}
	return floatOrNil(median(xs))
}

func median(xs []float64) float64 {
	ys := append([]float64(nil), xs...)
	sort.Float64s(ys)
	n := len(ys)
	if n%2 == 1 {
		return ys[n/2]
	}
	return (ys[n/2-1] + ys[n/2]) / 2
}

func presetOverviewStats(cached *job.PresetBacktest) trackOverviewBacktest {
	cached, updating := cached.ForDisplay()
	// 与 /api/track-record 同一判断：没算过、失败、从头到尾空仓的结果都不当回测成绩。
	if ok, reason := cached.Usable(); !ok {
		return trackOverviewBacktest{Verdict: btNone, Note: reason}
	}
	out := trackOverviewBacktest{Available: true, Updating: updating, From: cached.From, To: cached.To, Unit: "期", N: cached.Rebalances, Baseline: backtest.MultiFactorBenchmark,
		Annual: true, AvgExcess: floatOrNil(cached.ExcessCAGR), MaxDD: floatOrNil(cached.MaxDD),
		SampleOf: "回测区间里的调仓次数（每期选出前几只等权持有）",
		ExcessOf: "组合年化收益减去沪深300 全收益（含分红）年化收益；按选股页条件和排序取前 10 只等权，每月调仓",
		MaxDDOf:  "组合净值最大回撤"}
	out.Verdict = backtestVerdict(out.AvgExcess, true)
	return out
}

func floatOrNil(x float64) *float64 {
	if math.IsNaN(x) || math.IsInf(x, 0) {
		return nil
	}
	return &x
}

// pushTrackLine 是推送末尾的表现行（方案 0.5 C1），挂在 job.Pusher 上（server.go）。只给正式底部 / 顶部信号用：
// 复用信号表现页的温度计回测缓存，看 20 个交易日。读不到时返回空串，推送照常发出。
func (s *Server) pushTrackLine(ctx context.Context, eventType string) string {
	if eventType != engine.EvBuyDip && eventType != engine.EvSellPeak {
		return ""
	}
	const horizon = 20
	p, err := s.store.ActiveParams(ctx, s.now())
	if err != nil {
		return ""
	}
	live, _, err := job.LiveTrackRecord(ctx, s.store, store.SignalTiming, market.CN.ID, p.Version(), horizon)
	if err != nil {
		return ""
	}
	res, reason := s.thermometerBacktest(ctx)
	var bt *trackBacktest
	if reason == "" {
		bt, _ = timingBacktest(res, horizon)
	}
	if bt != nil {
		live = job.TrackLiveAgainst(live, bt.BaseRet) // 和表里同一口径：减去随机买入基线
	}
	return timingPushLine(bt, live, horizon)
}

// timingPushLine 组推送末尾的一行：“回测 20 次，20 日平均跑输随机买入 2.2%；上线到期 0/30”。只做客观描述。
// 上线满 30 个到期样本后和回测同一口径：平均超额 = 方向化收益 − 随机买入基线（live 先经 TrackLiveAgainst）。
func timingPushLine(bt *trackBacktest, live job.TrackLive, horizon int) string {
	h := strconv.Itoa(horizon)
	head := "暂无回测"
	if bt != nil && bt.Signals > 0 {
		word := "跑赢"
		if bt.Excess < 0 {
			word = "跑输"
		}
		head = fmt.Sprintf("回测 %d 次，%s 日平均%s随机买入 %.1f%%", bt.Signals, h, word, math.Abs(bt.Excess*100))
	}
	tail := fmt.Sprintf("上线到期 %d/%d", live.N, job.TrackMinSamples)
	if live.N >= job.TrackMinSamples {
		tail = fmt.Sprintf("上线 %d 次，暂无随机买入基线可比", live.N)
		if edge := live.AvgExcess; edge != nil {
			word := "跑赢"
			if *edge < 0 {
				word = "跑输"
			}
			tail = fmt.Sprintf("上线 %d 次，%s 日平均%s随机买入 %.1f%%", live.N, h, word, math.Abs(*edge*100))
		}
	}
	return head + "；" + tail
}

// ---- v6-W1b：信号表现的“我的策略”组 ----

// strategyOverviewRows 给每条绑在模拟盘上的策略（任意账户、任意方式）一行：回测段取策略库的回测摘要缓存（strategy_stat，
// 年化相对标的买入持有），上线段统计这条策略当前版本的 strategy 信号（目标仓位变化，超额相对满仓持有标的自身）。
func (s *Server) strategyOverviewRows(ctx context.Context, cal *job.TrackCalendar, horizon int) ([]trackOverviewRow, error) {
	bindings, err := s.store.AllSimBindings(ctx)
	if err != nil {
		return nil, err
	}
	accounts := map[string]int{}
	var keys []string
	for _, b := range bindings {
		if accounts[b.StrategyKey] == 0 {
			keys = append(keys, b.StrategyKey)
		}
		accounts[b.StrategyKey]++
	}
	if len(keys) == 0 {
		return nil, nil
	}
	stats, err := s.store.StrategyStats(ctx, keys)
	if err != nil {
		return nil, err
	}
	h := strconv.Itoa(horizon)
	var rows []trackOverviewRow
	for _, key := range keys {
		def, err := job.ResolveStrategy(ctx, s.store, key, s.now())
		if errors.Is(err, job.ErrStrategyGone) {
			continue
		} else if err != nil {
			return nil, err
		}
		row := trackOverviewRow{Kind: store.SignalStrategy, Subject: key, Label: def.Name, Group: "strategy",
			Desc: registry.KindLabel(def.Kind) + " · 在 " + strconv.Itoa(accounts[key]) + " 个模拟账户跟踪"}
		row.Backtest = trackOverviewBacktest{Verdict: btNone, Note: "回测摘要还没算出来，打开策略库后会在后台计算"}
		for _, st := range stats[key] {
			var bt registry.BacktestSummary
			if st.SpecVersion != def.SpecVersion || string(st.Backtest) == "null" || json.Unmarshal(st.Backtest, &bt) != nil {
				continue
			}
			if st.Stale {
				row.Backtest.Note = "行情已更新，打开策略库后会重新计算"
				break
			}
			if !bt.Available || bt.CAGR == nil || bt.BenchCAGR == nil {
				row.Backtest.Note = "历史数据不够，算不出回测"
				if bt.Reason != "" {
					row.Backtest.Note = bt.Reason
				}
				break
			}
			ex := *bt.CAGR - *bt.BenchCAGR
			row.Backtest = trackOverviewBacktest{Available: true, From: bt.From, To: bt.To, Unit: "次", AvgExcess: &ex, MaxDD: bt.MaxDD,
				Baseline: "标的买入持有", Annual: true, Verdict: backtestVerdict(&ex, def.MF != nil && def.MF.PresetID != ""),
				ExcessOf: "回测年化收益减去标的买入持有的年化收益", MaxDDOf: "回测全区间的最大回撤", SampleOf: "回测全区间完整买卖的轮数"}
			if bt.Trades != nil {
				row.Backtest.N = *bt.Trades
			}
			break
		}
		if err := s.fillTrackLive(ctx, cal, &row, def.SpecVersion, horizon, nil); err != nil {
			return nil, err
		}
		row.Key = store.SignalStrategy + ":" + key
		row.Push = trackOverviewPush{} // 策略的推送跟着模拟盘提案走，这里不单独配置
		row.Live.HitOf = "目标仓位高于 / 低于 50% 时，之后 " + h + " 个交易日标的同向的比例"
		switch def.Kind {
		case registry.KindRotation:
			row.Live.HitOf = "之后 " + h + " 个交易日跑赢标的池等权的比例"
			row.Live.ExcessOf = "按目标权重持有 " + h + " 个交易日的收益，减去标的池等权持有的收益（平均）"
		case registry.KindMultiFactor:
			if row.Backtest.Available {
				row.Backtest.Unit, row.Backtest.SampleOf = "期", "回测区间里的调仓期数"
				row.Backtest.Baseline = backtest.MultiFactorBenchmark
				row.Backtest.ExcessOf = "组合年化收益减去" + backtest.MultiFactorBenchmark + "年化收益"
			} else if len(stats[key]) == 0 {
				current, err := s.store.CurrentStrategyStats(ctx, map[string]string{key: def.SpecVersion})
				if err != nil {
					return nil, err
				}
				if current[key].Outdated {
					row.Backtest.Note = job.StrategyUpdatingText
				}
			}
			row.Live.HitOf = "之后 " + h + " 个交易日跑赢" + backtest.MultiFactorBenchmark + "的比例"
			row.Live.ExcessOf = "按目标权重持有 " + h + " 个交易日的收益，减去沪深300 全收益（含分红）的收益（平均）"
		default:
			row.Live.ExcessOf = "按新的目标仓位持有标的 " + h + " 个交易日的收益，减去满仓持有标的自身的收益（平均）；转满仓的信号超额恒为 0，不计入超额，只计命中率"
		}
		rows = append(rows, row)
	}
	return rows, nil
}
