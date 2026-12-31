package job

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"slices"
	"sort"
	"strconv"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/engine"
	"market-thermometer/internal/sim"
	"market-thermometer/internal/store"
)

// V6 信号战绩：信号发出时点时留档（signal_log，只追加），每日盘后用复权价事后评估前向表现（signal_outcome）。
//
// 评估口径（点时，无未来函数）：
//   - 入场：信号在交易日 15:00 前发出的，按当日收盘入场；15:00 及以后或非交易日发出的，按下一交易日收盘入场
//     （收盘后打分得出的仓位、择时与选股信号都是下一交易日收盘入场，与温度计回测的 ExecLag=1 一致）。
//   - 期限：按沪深300 的交易日历数交易日（节假日自然跳过），1、5、20、60 日。
//   - 价格：个股用 stock_bar 的收盘价与除权乘数链式复权；停牌日沿用停牌前最后收盘价；
//     期末日个股尚无行情时视为未到期，退市或期末之后市场又过了 60 个交易日仍无行情的按最后价格结算（不剔除，避免幸存者偏差）。
//   - 收益按信号方向与仓位折算：仓位建议 = 建议仓位 × 沪深300 收益；方向信号 = 方向 × 标的收益；无方向的信号（告警、资讯）按持有计。
//   - 超额：个股类 = 方向 × (标的收益 − 沪深300 收益)；仓位建议 = 收益 − 满仓沪深300 收益；择时信号的标的就是沪深300，没有超额。
//   - 命中：方向信号看收益是否为正；仓位建议看建议仓位高于 / 低于 50% 时指数是否同向；无方向的信号不计命中率。
//   - 期间最大回撤：按上述折算后的净值路径（1 + 敞口 ×(价格 / 入场价 − 1)）逐日计算。

// TrackHorizons 是评估的前瞻期（交易日）。
var TrackHorizons = []int{1, 5, 20, 60}

// TrackMinSamples 是上线战绩给出比率的最少样本数；不足时只给累计次数。
const TrackMinSamples = 30

const (
	trackEntryCutoffHour = 15  // 15:00 前发出的信号按当日收盘入场
	trackStaleDays       = 60  // 期末日之后市场又过了这么多交易日个股仍无行情：按最后价格结算
	trackEvalLookback    = 400 // 只评估最近这么多自然日内发出的信号（更早仍无法评估的放弃）
)

// ---------- 信号发出侧 ----------

// appendSignal 追加一条信号，返回是否新写入；失败只记日志，不影响打分、告警、资讯等主流程。
func appendSignal(ctx context.Context, st *store.Store, rec store.SignalRecord, payload any) bool {
	if st == nil {
		return false
	}
	inserted, _ := appendSignalResult(ctx, st, rec, payload)
	return inserted
}

// appendSignalResult 让需要在内存去重的调用方区分“库里已有”和“写入失败”。
func appendSignalResult(ctx context.Context, st *store.Store, rec store.SignalRecord, payload any) (bool, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		log.Printf("信号表现：编码 %s 失败：%v", rec.Kind, err)
		return false, err
	}
	rec.Payload = raw
	_, inserted, err := st.AppendSignal(ctx, rec)
	if err != nil {
		log.Printf("信号表现：记录 %s/%s 失败：%v", rec.Kind, rec.Subject, err)
	}
	return inserted, err
}

// PositionAdvice 是收盘后的仓位建议（与首页 /api/overview 的 position 同一规则，见 engine.CurrentAdvice）。
type PositionAdvice struct {
	Rule       string  `json:"rule,omitempty"`
	Tier       string  `json:"tier"`
	Base       float64 `json:"base"`
	Overlay    float64 `json:"overlay"`
	Weight     float64 `json:"weight"`
	LastSignal string  `json:"lastSignal,omitempty"`
}

// CurrentPosition 按最新一天的估值档与全部择时事件得出仓位建议；估值档未知时不给（V3：不用“合理”档冒充）。
func CurrentPosition(days []engine.Day, events []engine.Event, p engine.Params) (PositionAdvice, bool) {
	a, ok := engine.CurrentAdvice(days, events, p.Position)
	if !ok {
		return PositionAdvice{}, false
	}
	return PositionAdvice{Rule: a.Rule, Tier: a.Tier, Base: a.Base, Overlay: a.Overlay, Weight: a.Weight, LastSignal: a.LastSignal}, true
}

// timingSide 是择时事件的方向；其余事件不记录。
var timingSide = map[string]int{engine.EvBuyDip: 1, engine.EvArmedBottom: 1, engine.EvSellPeak: -1, engine.EvArmedTop: -1}

// latestFinalTradingDay 返回 now 时点已经收盘定稿的最近一个交易日。
func latestFinalTradingDay(ctx context.Context, st *store.Store, now time.Time) string {
	day, err := time.ParseInLocation(time.DateOnly, ds.LatestFinalDate(now), ds.Shanghai)
	if err != nil {
		return ""
	}
	for i := 0; i < 15; i++ {
		d := day.AddDate(0, 0, -i)
		if d.Weekday() == time.Saturday || d.Weekday() == time.Sunday {
			continue
		}
		if open, err := st.IsTradingDayReadOnly(ctx, d.Format(time.DateOnly)); err == nil && open {
			return d.Format(time.DateOnly)
		}
	}
	return ""
}

func floatOrNil(x float64) *float64 {
	if math.IsNaN(x) || math.IsInf(x, 0) {
		return nil
	}
	return &x
}

// trackTimingLookback 是择时事件的补记窗口（交易日）：某天首次打分时数据不全（降级日不触发），
// 补齐后重算才出现的、日期为前几天的事件也要记上（emitted_at 为实际发现的时刻，评估从这之后入场）。
const trackTimingLookback = 5

// RecordScoreSignals 在收盘打分后记录当天的仓位建议与近几个交易日新出现的择时事件。只在打分结果停在
// “最近一个已收盘交易日”时记录：打分会全量重算历史，更早的日子不能事后补记成上线信号。
// 按 dedup_key 幂等；同一天重算后仓位变了（例如补齐数据后触发了择时信号），追加一条修正并引用旧记录。
func RecordScoreSignals(ctx context.Context, st *store.Store, mktID string, p engine.Params, days []engine.Day, events []engine.Event, now time.Time) int {
	n := len(days)
	if st == nil || n == 0 {
		return 0
	}
	last := days[n-1]
	if last.Date != latestFinalTradingDay(ctx, st, now) {
		return 0
	}
	version := p.Version()
	recorded := 0
	if pos, ok := CurrentPosition(days, events, p); ok {
		key := "position:" + mktID + ":" + last.Date + ":" + version
		rec := store.SignalRecord{Kind: store.SignalPosition, Subject: mktID, EmittedAt: now, TradeDate: last.Date, ParamsVersion: version, DedupKey: key}
		payload := map[string]any{
			"weight": pos.Weight, "base": pos.Base, "overlay": pos.Overlay, "tier": pos.Tier, "lastSignal": pos.LastSignal,
			"tS": floatOrNil(last.TS), "v": floatOrNil(last.V), "close": floatOrNil(last.Close),
		}
		prev, found, err := st.ActiveSignal(ctx, store.SignalPosition, mktID, last.Date, version)
		if err != nil {
			log.Printf("信号表现：读取 %s 仓位记录失败：%v", last.Date, err)
		} else if found {
			var old struct{ Weight *float64 }
			_ = json.Unmarshal(prev.Payload, &old)
			if old.Weight == nil || math.Abs(*old.Weight-pos.Weight) > 1e-9 {
				rec.DedupKey, rec.Supersedes = key+":"+strconv.FormatInt(now.UnixMilli(), 10), prev.ID
				if appendSignal(ctx, st, rec, payload) {
					recorded++
				}
			}
		} else if appendSignal(ctx, st, rec, payload) {
			recorded++
		}
	}
	from := days[max(0, n-trackTimingLookback)].Date
	for _, e := range events {
		side, ok := timingSide[e.Type]
		if !ok || e.Date < from {
			continue
		}
		if appendSignal(ctx, st, store.SignalRecord{Kind: store.SignalTiming, Subject: mktID, EmittedAt: now, TradeDate: e.Date,
			ParamsVersion: version, DedupKey: "timing:" + mktID + ":" + e.Date + ":" + e.Type + ":" + version}, map[string]any{
			"type": e.Type, "side": side, "observe": e.Observe, "reason": e.Reason, "tier": e.Tier,
			"tS": floatOrNil(e.TS), "close": floatOrNil(e.Close),
		}) {
			recorded++
		}
	}
	return recorded
}

func shanghaiDate(t time.Time) string { return t.In(ds.Shanghai).Format(time.DateOnly) }

// isAShareCode 只记录能用本地 A 股日线评估的证券。
func isAShareCode(code string) bool {
	if len(code) != 6 {
		return false
	}
	_, err := strconv.Atoi(code)
	return err == nil
}

// RecordAlertSignal 记录一次价格 / 指标告警触发（只记 A 股股票与场内基金；方向不明，不计命中率）。
func RecordAlertSignal(ctx context.Context, st *store.Store, entry store.PriceAlertLog, now time.Time) {
	if entry.ID <= 0 || (entry.Kind != store.SecStock && entry.Kind != store.SecFund) || !isAShareCode(entry.Code) {
		return
	}
	appendSignal(ctx, st, store.SignalRecord{Kind: store.SignalAlert, Subject: entry.Code, EmittedAt: now, TradeDate: shanghaiDate(now),
		DedupKey: "alert:" + strconv.FormatInt(entry.ID, 10)}, map[string]any{
		"alertId": entry.AlertID, "secKind": entry.Kind, "metric": entry.Metric, "value": floatOrNil(entry.Value), "message": entry.Message,
	})
}

// RecordCompositeAlertSignal 记录复合告警触发：按条件里涉及的每只 A 股各记一条。
func RecordCompositeAlertSignal(ctx context.Context, st *store.Store, alert store.CompositeAlert, entry store.PriceAlertLog, now time.Time) {
	if entry.ID <= 0 {
		return
	}
	seen := map[string]bool{}
	for _, c := range alert.Conditions {
		if (c.Kind != store.SecStock && c.Kind != store.SecFund) || !isAShareCode(c.Code) || seen[c.Code] {
			continue
		}
		seen[c.Code] = true
		appendSignal(ctx, st, store.SignalRecord{Kind: store.SignalAlert, Subject: c.Code, EmittedAt: now, TradeDate: shanghaiDate(now),
			DedupKey: "alert:" + strconv.FormatInt(entry.ID, 10) + ":" + c.Code}, map[string]any{
			"alertId": entry.AlertID, "secKind": c.Kind, "composite": alert.Name, "metric": c.Metric, "op": c.Op, "threshold": c.Threshold, "message": entry.Message,
		})
	}
}

// RecordNewsSignals 记录重要度 ≥2 且有关联 A 股的资讯：同一资讯簇对每只关联证券只记一次。
func RecordNewsSignals(ctx context.Context, st *store.Store, items []ds.NewsItem, now time.Time) {
	for _, item := range items {
		if item.Importance < 2 || len(item.Codes) == 0 {
			continue
		}
		cluster := item.ClusterID
		if cluster == "" {
			cluster = item.ID
		}
		for _, code := range item.Codes {
			if !isAShareCode(code) {
				continue
			}
			appendSignal(ctx, st, store.SignalRecord{Kind: store.SignalNews, Subject: code, EmittedAt: now, TradeDate: shanghaiDate(now),
				DedupKey: "news:" + cluster + ":" + code}, map[string]any{
				"clusterId": cluster, "newsId": item.ID, "importance": item.Importance, "tags": item.Tags, "market": item.Market, "codes": item.Codes,
			})
		}
	}
}

// RecordNewsAISignals 记录资讯 AI 的方向判断（v4 P10，决策 D4）：利好 / 利空的摘要按影响对象各记一条，
// 同一资讯簇对同一对象只记一次。个股的评估基准是它发出时所属的主行业（等权成分），行业对象的基准是沪深300；
// 对象类型写进 payload（通达信行业板块代码同样是六位数字，不能靠代码形状区分）。返回新写入的条数。
func RecordNewsAISignals(ctx context.Context, st *store.Store, item ds.NewsItem, d store.NewsAIDigest, now time.Time) int {
	if st == nil || !d.Directional() {
		return 0
	}
	dir := 1
	if d.Direction == store.NewsDirDown {
		dir = -1
	}
	cluster := item.ClusterID
	if cluster == "" {
		cluster = item.ID
	}
	n := 0
	for _, t := range d.Targets {
		payload := map[string]any{"dir": dir, "direction": d.Direction, "targetType": t.Type, "name": t.Name,
			"newsId": item.ID, "clusterId": cluster, "importance": item.Importance}
		switch t.Type {
		case store.NewsTargetStock:
			if !isAShareCode(t.Code) {
				continue
			}
			if b, ok, err := st.StockPrimaryIndustry(ctx, t.Code); err == nil && ok {
				payload["bench"], payload["benchName"] = b.Code, b.Name
			}
		case store.NewsTargetIndustry:
			if t.Code == "" {
				continue
			}
		default:
			continue
		}
		if appendSignal(ctx, st, store.SignalRecord{Kind: store.SignalNewsAI, Subject: t.Code, EmittedAt: now, TradeDate: shanghaiDate(now),
			DedupKey: "news_ai:" + cluster + ":" + t.Type + ":" + t.Code}, payload) {
			n++
		}
	}
	return n
}

// ---------- 评估侧 ----------

// trackSeries 是按日期升序的价格序列（复权价，基准任意）。
type trackSeries struct {
	dates []string
	px    []float64
}

// asOf 返回 date 当日或之前最后一根的价格。
func (s trackSeries) asOf(date string) (float64, bool) {
	i := sort.SearchStrings(s.dates, date)
	if i < len(s.dates) && s.dates[i] == date {
		return s.px[i], true
	}
	if i == 0 {
		return 0, false
	}
	return s.px[i-1], true
}

func (s trackSeries) last() string {
	if len(s.dates) == 0 {
		return ""
	}
	return s.dates[len(s.dates)-1]
}

// adjustedSeries 把不复权收盘与除权乘数链式复权（与 store.StockReturns20D 同口径）。
func adjustedSeries(bars []ds.StockBar) trackSeries {
	out := trackSeries{dates: make([]string, 0, len(bars)), px: make([]float64, 0, len(bars))}
	for i, b := range bars {
		if i == 0 || len(out.px) == 0 {
			if b.Close > 0 {
				out.dates, out.px = append(out.dates, b.Date), append(out.px, b.Close)
			}
			continue
		}
		prev := bars[i-1].Close
		v := out.px[len(out.px)-1]
		if prev > 0 && b.Close > 0 && b.Mult > 0 {
			v = v * b.Close * b.Mult / prev
		}
		out.dates, out.px = append(out.dates, b.Date), append(out.px, v)
	}
	return out
}

// trackSpec 是一条信号的评估方式。
type trackSpec struct {
	totalReturn   bool               // 选股和多因子只用中证全收益实值
	weights       map[string]float64 // 轮动、多因子的绝对目标权重，空 map 表示现金
	equalEstimate bool               // 缺少权重的历史信号
	codes         []string           // 空表示标的就是沪深300
	exposure      float64            // 仓位或方向（±1）
	neutral       float64            // 命中判定的中性仓位（仓位建议 0.5，方向信号 0）
	directional   bool               // 是否计命中率
	excess        bool               // 是否有超额
	vsHold        bool               // 超额 = 收益 − 完整基准收益
	vsSubject     bool               // v6-W1b 我的策略：超额 = 收益 − 满仓持有标的自身（与策略库“相对标的买入持有”同一口径）

	// v4 P10 资讯 AI 方向判断（news_ai）用：
	board       string   // 标的是这个行业板块的等权成分（codes 由 evaluateBatch 按成分抽样填入）
	benchBoard  string   // 超额基准是这个行业板块的等权成分（benchCodes 由 evaluateBatch 填入）；空为沪深300
	benchCodes  []string // 行业基准篮子
	lenient     bool     // 篮子标的：个别成分期末没行情时跳过它，而不是整条等待
	hitOnExcess bool     // 命中按“方向 × 超额 > 0”判，而不是标的自身涨跌
}

func specOf(rec store.SignalRecord) (trackSpec, bool) {
	var p struct {
		Targets    []sim.Target `json:"targets"`
		Weight     *float64     `json:"weight"`
		Side       int          `json:"side"`
		Dir        int          `json:"dir"`
		Codes      []string     `json:"codes"`
		TargetType string       `json:"targetType"`
		Bench      string       `json:"bench"`
		Kind       string       `json:"kind"` // strategy：策略引擎种类
		Pool       []string     `json:"pool"` // strategy（轮动）：标的池
	}
	_ = json.Unmarshal(rec.Payload, &p)
	switch rec.Kind {
	case store.SignalNewsAI:
		if p.Dir != 1 && p.Dir != -1 {
			return trackSpec{}, false
		}
		switch p.TargetType {
		case store.NewsTargetStock:
			if !isAShareCode(rec.Subject) {
				return trackSpec{}, false
			}
			return trackSpec{codes: []string{rec.Subject}, exposure: float64(p.Dir), directional: true, excess: true, hitOnExcess: true, benchBoard: p.Bench}, true
		case store.NewsTargetIndustry:
			if rec.Subject == "" {
				return trackSpec{}, false
			}
			return trackSpec{board: rec.Subject, exposure: float64(p.Dir), directional: true, excess: true, hitOnExcess: true, lenient: true}, true
		}
		return trackSpec{}, false
	case store.SignalPosition:
		if p.Weight == nil {
			return trackSpec{}, false
		}
		return trackSpec{exposure: *p.Weight, neutral: 0.5, directional: true, excess: true, vsHold: true}, true
	case store.SignalStrategy:
		if p.Weight == nil || *p.Weight < 0 || *p.Weight > 1+1e-6 {
			return trackSpec{}, false
		}
		if p.Kind == "rotation" || p.Kind == "multifactor" {
			spec, ok := portfolioTrackSpec(*p.Weight, p.Targets, p.Codes)
			spec.totalReturn = p.Kind == "multifactor"
			if p.Kind == "rotation" {
				for _, code := range p.Pool {
					if isAShareCode(code) {
						spec.benchCodes = append(spec.benchCodes, code)
					}
				}
			}
			return spec, ok
		}
		// 单标的转空仓时仍用上期标的作为满仓基准。
		var codes []string
		for _, c := range p.Codes {
			if isAShareCode(c) {
				codes = append(codes, c)
			}
		}
		return trackSpec{codes: codes, exposure: *p.Weight, neutral: 0.5, directional: true, vsSubject: true}, len(codes) > 0
	case store.SignalTiming:
		if p.Side == 0 {
			return trackSpec{}, false
		}
		return trackSpec{exposure: float64(p.Side), directional: true}, true
	case store.SignalScreener:
		var codes []string
		for _, c := range p.Codes {
			if isAShareCode(c) {
				codes = append(codes, c)
			}
		}
		if len(codes) == 0 {
			return trackSpec{}, false
		}
		return trackSpec{codes: codes, exposure: 1, directional: true, excess: true, totalReturn: true}, true
	case store.SignalUnusual:
		if !isAShareCode(rec.Subject) {
			return trackSpec{}, false
		}
		if p.Dir == 0 {
			return trackSpec{codes: []string{rec.Subject}, exposure: 1, excess: true}, true
		}
		return trackSpec{codes: []string{rec.Subject}, exposure: float64(p.Dir), directional: true, excess: true}, true
	case store.SignalAlert, store.SignalNews:
		if !isAShareCode(rec.Subject) {
			return trackSpec{}, false
		}
		return trackSpec{codes: []string{rec.Subject}, exposure: 1, excess: true}, true
	}
	return trackSpec{}, false
}

// entryIndex 返回入场交易日在日历中的下标；日历里还没有入场日时返回 -1。
func entryIndex(cal []string, emitted time.Time) int {
	local := emitted.In(ds.Shanghai)
	day := local.Format(time.DateOnly)
	i := sort.SearchStrings(cal, day)
	if i < len(cal) && cal[i] == day && local.Hour() >= trackEntryCutoffHour {
		i++
	}
	if i >= len(cal) {
		return -1
	}
	return i
}

// trackInput 是评估所需的行情。
type trackInput struct {
	totalReturn map[string]float64
	cal         []string               // 沪深300 交易日历（升序）
	bench       trackSeries            // 沪深300 收盘
	stocks      map[string]trackSeries // 个股复权价
	delisted    map[string]bool
}

// evaluateSignal 计算一条信号在各前瞻期的表现；未到期或数据不足的期限不返回。
func evaluateSignal(rec store.SignalRecord, spec trackSpec, in trackInput, horizons []int, done map[int]bool) []store.SignalOutcome {
	e := entryIndex(in.cal, rec.EmittedAt)
	if e < 0 {
		return nil
	}
	var out []store.SignalOutcome
	for _, h := range horizons {
		if done[h] || e+h >= len(in.cal) {
			continue
		}
		if o, ok := evaluateHorizon(spec, in, e, e+h); ok {
			o.SignalID, o.Horizon = rec.ID, h
			o.MarketCodes = slices.Concat(spec.codes, spec.benchCodes)
			out = append(out, o)
		}
	}
	return out
}

type trackLeg struct {
	s  trackSeries
	p0 float64
}

// trackBasketMin 是宽松篮子（行业成分）至少要有的有效成分数。
const trackBasketMin = 5

// basketLegs 取篮子里能评估的成分（入场价有效）。严格模式（选股篮子、单只个股）：任何一只期末行情还没同步就整条等待；
// 宽松模式（行业成分）：期末没行情的成分跳过，有效成分不足 trackBasketMin（或不足篮子大小）时等待；
// 期末之后市场又过了 trackStaleDays 个交易日仍无行情的按最后价格结算（不剔除，避免幸存者偏差）。
func basketLegs(codes []string, lenient bool, in trackInput, e, x int) ([]trackLeg, bool) {
	entry, exit := in.cal[e], in.cal[x]
	stale := len(in.cal)-1-x >= trackStaleDays
	var legs []trackLeg
	for _, code := range codes {
		s, ok := in.stocks[code]
		if !ok {
			if len(codes) == 1 {
				return nil, false
			}
			continue // 篮子里本地没有行情的代码（如当时新上市）不计入
		}
		if s.last() < exit && !in.delisted[code] && !stale {
			if lenient {
				continue
			}
			return nil, false // 期末行情还没同步：未到期
		}
		p0, ok := s.asOf(entry)
		if !ok || p0 <= 0 {
			continue
		}
		legs = append(legs, trackLeg{s, p0})
	}
	if len(legs) == 0 {
		return nil, false
	}
	if lenient && !stale && len(legs) < min(trackBasketMin, len(codes)) {
		return nil, false
	}
	return legs, true
}

func evaluateHorizon(spec trackSpec, in trackInput, e, x int) (store.SignalOutcome, bool) {
	entry, exit := in.cal[e], in.cal[x]
	b0, ok := in.bench.asOf(entry)
	if !ok || b0 <= 0 {
		return store.SignalOutcome{}, false
	}
	// 标的净值路径（相对入场 = 1）
	path := make([]float64, 0, x-e+1)
	if spec.weights != nil && len(spec.codes) == 0 {
		path = append(path, 1) // 全现金，不依赖已卖出证券的行情。
	} else if len(spec.codes) == 0 {
		for i := e; i <= x; i++ {
			b, _ := in.bench.asOf(in.cal[i])
			path = append(path, b/b0)
		}
	} else {
		legs, ok := basketLegs(spec.codes, spec.lenient, in, e, x)
		if !ok || (spec.weights != nil && len(legs) != len(spec.codes)) {
			return store.SignalOutcome{}, false
		}
		for i := e; i <= x; i++ {
			sum := 0.0
			for j, l := range legs {
				p, _ := l.s.asOf(in.cal[i])
				if spec.weights != nil {
					sum += spec.weights[spec.codes[j]] * (p/l.p0 - 1)
				} else {
					sum += p / l.p0
				}
			}
			if spec.weights != nil {
				path = append(path, 1+sum) // 未分配的现金收益为零。
			} else {
				path = append(path, sum/float64(len(legs)))
			}
		}
	}
	bx, _ := in.bench.asOf(exit)
	benchRet := bx/b0 - 1
	missingTR := false
	if spec.totalReturn {
		start, end := in.totalReturn[entry], in.totalReturn[exit]
		missingTR = !(start > 0 && end > 0)
		if !missingTR {
			benchRet = end/start - 1
		}

	}
	if len(spec.benchCodes) > 0 {
		// 行业基准（等权成分）；成分期末行情没到齐时等一等，过了陈旧期仍凑不齐就退回沪深300。
		if legs, ok := basketLegs(spec.benchCodes, true, in, e, x); ok {
			sum := 0.0
			for _, l := range legs {
				p, _ := l.s.asOf(exit)
				sum += p / l.p0
			}
			benchRet = sum/float64(len(legs)) - 1
		} else if len(in.cal)-1-x < trackStaleDays {
			return store.SignalOutcome{}, false
		}
	}
	subjectRet := path[len(path)-1] - 1

	o := store.SignalOutcome{EqualEstimate: spec.equalEstimate, EntryDate: entry, ExitDate: exit, Ret: spec.exposure * subjectRet}
	switch {
	case missingTR:
		o.MissingTotalReturn = true // 保留真实组合收益和回撤，不把缺基准误记成零超额
	case spec.vsSubject:
		// 目标是满仓时，按满仓持有标的的收益和基线一模一样，超额恒为 0：不计入平均超额（只计命中率），免得把平均值拉向 0。
		if spec.exposure < 1-1e-9 {
			v := o.Ret - subjectRet
			o.Excess = &v
		}
	case spec.vsHold:
		v := o.Ret - benchRet
		o.Excess = &v
	case spec.excess:
		v := spec.exposure * (subjectRet - benchRet)
		o.Excess = &v
	}
	switch {
	case spec.directional && spec.hitOnExcess:
		if o.Excess != nil && *o.Excess != 0 {
			hit := *o.Excess > 0
			o.Hit = &hit
		}
	case spec.directional:
		lean := spec.exposure - spec.neutral
		if lean != 0 && subjectRet != 0 {
			hit := lean*subjectRet > 0
			o.Hit = &hit
		}
	}
	peak := 1.0
	for _, v := range path {
		eq := 1 + spec.exposure*(v-1)
		peak = math.Max(peak, eq)
		if peak > 0 {
			o.MaxDD = math.Min(o.MaxDD, eq/peak-1)
		}
	}
	if math.IsNaN(o.Ret) || math.IsInf(o.Ret, 0) {
		return store.SignalOutcome{}, false
	}
	return o, true
}

// EvaluateTrackRecord 评估全部未到齐结果的上线信号，返回本次写入的结果条数。可重复执行（结果按信号与期限覆盖）。
func EvaluateTrackRecord(ctx context.Context, st *store.Store, hub *ds.Hub, now time.Time) (int, error) {
	since := now.AddDate(0, 0, -trackEvalLookback)
	total := 0
	var after int64
	for {
		pending, err := st.PendingSignals(ctx, len(TrackHorizons), since, after, trackEvalBatch)
		if err != nil || len(pending) == 0 {
			return total, err
		}
		after = pending[len(pending)-1].ID
		n, err := evaluateBatch(ctx, st, hub, pending, now)
		total += n
		if err != nil || len(pending) < trackEvalBatch {
			return total, err
		}
	}
}

var trackEvalBatch = 2000 // 每页评估的信号数（测试可调小）

// trackBasketCap 是行业等权篮子的成分上限：成分更多时按代码顺序等距抽样（沪深两市都能抽到），控制读取量。
const trackBasketCap = 60

// sampleBasket 从按代码升序的成分里等距抽取至多 n 只（确定性，便于复算）。
func sampleBasket(codes []string, n int) []string {
	var valid []string
	for _, c := range codes {
		if isAShareCode(c) {
			valid = append(valid, c)
		}
	}
	if len(valid) <= n {
		return valid
	}
	out := make([]string, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, valid[i*len(valid)/n])
	}
	return out
}

func evaluateBatch(ctx context.Context, st *store.Store, hub *ds.Hub, pending []store.SignalRecord, now time.Time) (int, error) {
	var recs []store.SignalRecord
	var specs []trackSpec
	ids := make([]int64, 0, len(pending))
	earliest := map[string]string{}
	minDate := ""
	members := map[string][]string{} // 行业板块 → 抽样成分（同一批里只读一次）
	boardBasket := func(board string) ([]string, error) {
		if v, ok := members[board]; ok {
			return v, nil
		}
		all, err := st.BoardMembers(ctx, board)
		if err != nil {
			return nil, err
		}
		members[board] = sampleBasket(all, trackBasketCap)
		return members[board], nil
	}
	for _, rec := range pending {
		spec, ok := specOf(rec)
		if !ok {
			continue
		}
		if spec.board != "" {
			codes, err := boardBasket(spec.board)
			if err != nil {
				return 0, err
			}
			if len(codes) == 0 {
				continue // 板块成分已不在库里：没法评估
			}
			spec.codes = codes
		}
		if spec.benchBoard != "" {
			codes, err := boardBasket(spec.benchBoard)
			if err != nil {
				return 0, err
			}
			for _, c := range codes {
				if c != rec.Subject { // 基准不含标的自己
					spec.benchCodes = append(spec.benchCodes, c)
				}
			}
		}
		recs, specs, ids = append(recs, rec), append(specs, spec), append(ids, rec.ID)
		d := shanghaiDate(rec.EmittedAt)
		if minDate == "" || d < minDate {
			minDate = d
		}
		for _, list := range [][]string{spec.codes, spec.benchCodes} {
			for _, c := range list {
				if v, ok := earliest[c]; !ok || d < v {
					earliest[c] = d
				}
			}
		}
	}
	if len(recs) == 0 {
		return 0, nil
	}
	version, err := st.ScreenerBacktestVersion(ctx)
	if err != nil {
		return 0, err
	}
	in, err := loadTrackInput(ctx, st, hub, minDate, earliest)
	if err != nil {
		return 0, err
	}
	if slices.ContainsFunc(specs, func(s trackSpec) bool { return s.totalReturn }) {
		in.totalReturn, err = totalReturnCloses(ctx, st, shiftDate(minDate, -30), "")
		if err != nil {
			return 0, err
		}
	}
	done, err := st.EvaluatedHorizons(ctx, ids)
	if err != nil {
		return 0, err
	}
	var outcomes []store.SignalOutcome
	for i, rec := range recs {
		outcomes = append(outcomes, evaluateSignal(rec, specs[i], in, TrackHorizons, done[rec.ID])...)
	}
	if err := st.SaveSignalOutcomes(ctx, outcomes, now, version); err != nil {
		return 0, err
	}
	return len(outcomes), nil
}

// loadTrackInput 读取沪深300 日历与收盘，以及待评估信号涉及的个股复权行情。
func loadTrackInput(ctx context.Context, st *store.Store, hub *ds.Hub, minDate string, earliest map[string]string) (trackInput, error) {
	in := trackInput{stocks: map[string]trackSeries{}, delisted: map[string]bool{}}
	from := shiftDate(minDate, -30)
	cov, err := st.Coverage(ctx)
	if err != nil {
		return in, err
	}
	var route []string
	if hub != nil {
		route = hub.Snapshot().Route(ds.CNHS300Close)
	}
	pts, _, err := LoadMetricRange(ctx, st, ds.CNHS300Close, route, cov, from, "")
	if err != nil {
		return in, err
	}
	for _, p := range pts {
		if p.Value > 0 {
			in.cal = append(in.cal, p.Date)
			in.bench.dates, in.bench.px = append(in.bench.dates, p.Date), append(in.bench.px, p.Value)
		}
	}
	if len(earliest) == 0 {
		return in, nil
	}
	list, err := st.StockList(ctx)
	if err != nil {
		return in, err
	}
	for _, s := range list {
		if s.Delisted && earliest[s.Code] != "" {
			in.delisted[s.Code] = true
		}
	}
	for code, d := range earliest {
		bars, err := st.StockBars(ctx, code, shiftDate(d, -60))
		if err != nil {
			return in, fmt.Errorf("读取 %s 日线：%w", code, err)
		}
		// 长停牌可能跨过整个回看窗口。仅补最近一根前收，让单独重算与同批初算使用相同入场价。
		if len(bars) == 0 || bars[0].Date > d {
			prev, ok, err := st.StockBarAtOrBefore(ctx, code, d)
			if err != nil {
				return in, fmt.Errorf("读取 %s 停牌前收：%w", code, err)
			}
			if ok {
				bars = slices.Insert(bars, 0, prev)
			}
		}
		if s := adjustedSeries(bars); len(s.dates) > 0 {
			in.stocks[code] = s
		}
	}
	return in, nil
}

func shiftDate(date string, days int) string {
	t, err := time.Parse(time.DateOnly, date)
	if err != nil {
		return date
	}
	return t.AddDate(0, 0, days).Format(time.DateOnly)
}

// ---------- 汇总 ----------

// TrackLive 是上线后的真实跟踪战绩。样本不足 TrackMinSamples 时比率为 nil，只给次数。
type TrackLive struct {
	Note      string   `json:"note,omitempty"`
	Estimated int      `json:"estimated,omitempty"`
	Count     int      `json:"count"` // 已累计次数（含未到期）
	N         int      `json:"n"`     // 该期限已到期、已评估的次数
	EntryDays int      `json:"entryDays,omitempty"`
	Since     string   `json:"since,omitempty"`
	Horizon   int      `json:"horizon"`
	ExcessN   *int     `json:"excessN,omitempty"` // 我的策略单独统计可比次数，0 也要返回
	HitN      int      `json:"hitN"`              // 有方向的到期样本
	Hits      int      `json:"hits"`              // 其中命中的次数
	HitRate   *float64 `json:"hitRate"`
	AvgRet    *float64 `json:"avgRet"`
	AvgExcess *float64 `json:"avgExcess"`
	MaxDD     *float64 `json:"maxDD"`
	// Observed：v6-W3 择时信号另记的观察、警戒事件次数（进入观察 / 警戒区、观察级底部信号），不计入 Count 与比率。
	Observed int `json:"observed,omitempty"`
	// FirstEmitted：计入样本的最早一条信号的发出时刻（推算首批到期日用，不输出）。
	FirstEmitted time.Time `json:"-"`
}

// trackTimingFormal 是择时信号上线样本的口径（方案 4.6 第 1 条）：只算正式底部 / 顶部信号，与回测同口径。
// signal_log 只追加，历史上记下的观察、警戒事件不删不改，只在汇总时过滤掉。
var trackTimingFormal = store.SignalFilter{Types: []string{engine.EvBuyDip, engine.EvSellPeak}, ExcludeObserve: true}

// LiveTrackRecord 汇总上线战绩。
// version 非空时只统计该参数版本发出的信号（仓位与择时按生效参数统计，与回测同一套规则）。
// 择时信号只统计正式底部 / 顶部信号，其余择时事件计入 Observed；择时没有超额，要和回测同口径时用 TrackLiveAgainst 减去随机买入基线。
func LiveTrackRecord(ctx context.Context, st *store.Store, kind, subject, version string, horizon int) (TrackLive, bool, error) {
	var filter store.SignalFilter
	if kind == store.SignalTiming {
		filter = trackTimingFormal
	}
	stats, err := st.SignalStatsFiltered(ctx, kind, subject, version, horizon, filter)
	if err != nil {
		return TrackLive{}, false, err
	}
	live, sufficient := LiveFromStats(stats, horizon)
	if kind == store.SignalStrategy {
		// 转满仓只参与方向判断。超额和命中率各用自己的分母过门槛。
		live.ExcessN = &stats.ExcessN
		sufficient = sufficient && stats.ExcessN >= TrackMinSamples
		if !sufficient {
			live.AvgExcess = nil
		}
	}
	if stats.Count > 0 {
		if live.FirstEmitted, _, err = st.EarliestSignalEmitted(ctx, kind, subject, version, filter); err != nil {
			return TrackLive{}, false, err
		}
	}
	if kind == store.SignalTiming {
		all, err := st.SignalStats(ctx, kind, subject, version, horizon)
		if err != nil {
			return TrackLive{}, false, err
		}
		live.Observed = max(0, all.Count-stats.Count)
	}
	return live, sufficient, nil
}

// LiveFromStats 单条和批量徽章共用到期样本门槛。
func LiveFromStats(stats store.SignalStats, horizon int) (TrackLive, bool) {
	live := TrackLive{Estimated: stats.Estimated, Count: stats.Count, N: stats.N, EntryDays: stats.EntryDays,
		HitN: stats.HitN, Hits: stats.Hits, Since: stats.Since, Horizon: horizon}
	if stats.MissingTotalReturn > 0 {
		live.Note = "缺少沪深300 全收益（含分红）的中证实值"
	} else if stats.Recomputing > 0 {
		live.Note = StrategyUpdatingText
	}
	sufficient := stats.N >= TrackMinSamples && live.Note == ""
	if sufficient {
		live.AvgRet, live.AvgExcess, live.MaxDD = stats.AvgRet, stats.AvgExcess, stats.MaxDD
		if stats.HitN >= TrackMinSamples {
			live.HitRate = stats.HitRate
		}
	}
	return live, sufficient
}

// TimingExcess 以无条件买入为基线。顶部信号只反转标的收益的方向。
func TimingExcess(directionalMean, base float64) float64 { return directionalMean - base }

// TrackLiveAgainst 给没有超额的信号（择时：标的就是沪深300）补上相对基线的平均超额：方向化平均收益减去 base。
// 择时信号的回测超额是“方向化收益 − 任意一天买入的平均收益”，上线一段用同一个 base（回测的 BaseRate）才是同一口径（v6 评审第 1 条）。
// base 为 nil（回测不可用）时不补，TrackLiveVerdict 给 unknown。
func TrackLiveAgainst(live TrackLive, base *float64) TrackLive {
	if live.AvgExcess == nil && live.AvgRet != nil && base != nil {
		v := TimingExcess(*live.AvgRet, *base)
		live.AvgExcess = &v
	}
	return live
}

// 上线结论（方案 4.6）：界面写“未跟踪 / 积累中 / 跑赢 / 跑输”；样本够了但没有可比的超额（择时信号的回测基线暂不可用）时写“算不出”。
const (
	TrackLiveNone       = "none"       // 没有在跟踪（v6 W1b 的“我的策略”未开跟踪时）
	TrackLiveCollecting = "collecting" // 到期样本不足 TrackMinSamples
	TrackLiveWin        = "win"
	TrackLiveLose       = "lose"
	TrackLiveTie        = "tie"     // 我的策略可比次数已满，平均超额恰好为零
	TrackLiveUnknown    = "unknown" // 样本够了，但没有和基准可比的超额
)

// TrackLiveVerdict：到期样本不足 TrackMinSamples 为积累中；满了按平均超额的正负给跑赢 / 跑输，恰好为 0 不算跑赢（我的策略为持平，其余沿用 unknown）；没有超额为 unknown
// （不拿方向化收益冒充超额，见 TrackLiveAgainst）。
func TrackLiveVerdict(live TrackLive) string {
	if live.Note != "" {
		return TrackLiveUnknown
	}
	switch {
	case live.N < TrackMinSamples || live.ExcessN != nil && *live.ExcessN < TrackMinSamples:
		return TrackLiveCollecting
	case live.ExcessN != nil && live.AvgExcess != nil && *live.AvgExcess == 0:
		return TrackLiveTie
	case live.AvgExcess == nil, *live.AvgExcess == 0:
		return TrackLiveUnknown
	case *live.AvgExcess > 0:
		return TrackLiveWin
	default:
		return TrackLiveLose
	}
}

// TrackCalendar 判断交易日（按日缓存 store.IsTradingDay：库里没有的日子按工作日与内置休市日估算）。
type TrackCalendar struct {
	st   *store.Store
	memo map[string]bool
}

func NewTrackCalendar(st *store.Store) *TrackCalendar {
	return &TrackCalendar{st: st, memo: map[string]bool{}}
}

func (c *TrackCalendar) open(ctx context.Context, date string) (bool, error) {
	if v, ok := c.memo[date]; ok {
		return v, nil
	}
	v, err := c.st.IsTradingDayReadOnly(ctx, date)
	if err != nil {
		return false, err
	}
	c.memo[date] = v
	return v, nil
}

// FirstDue 是最早一条记录的预计到期日（方案 4.6，v6 评审第 3 条）：入场日用和评估侧 entryIndex 同一条规则——
// 交易日 15:00 前发出的当日入场，15:00 及以后或非交易日发出的下一交易日入场——再往后数 horizon 个交易日。
// 未来的交易日历没有同步时按工作日与内置休市日估算，界面写“约”。emitted 为零值时返回空。
func (c *TrackCalendar) FirstDue(ctx context.Context, emitted time.Time, horizon int) (string, error) {
	if emitted.IsZero() || horizon <= 0 {
		return "", nil
	}
	local := emitted.In(ds.Shanghai)
	day, err := time.Parse(time.DateOnly, local.Format(time.DateOnly))
	if err != nil {
		return "", nil
	}
	open, err := c.open(ctx, day.Format(time.DateOnly))
	if err != nil {
		return "", err
	}
	need := horizon // 当日入场：之后第 horizon 个交易日到期
	if !open || local.Hour() >= trackEntryCutoffHour {
		need = horizon + 1 // 下一交易日入场：入场日本身先占一个
	}
	for counted, i := 0, 0; i < need*3+30; i++ {
		day = day.AddDate(0, 0, 1)
		date := day.Format(time.DateOnly)
		open, err := c.open(ctx, date)
		if err != nil {
			return "", err
		}
		if open {
			if counted++; counted == need {
				return date, nil
			}
		}
	}
	return "", nil
}

// ValidTrackKind 校验信号类别。
func ValidTrackKind(kind string) bool {
	for _, k := range store.SignalKinds {
		if k == kind {
			return true
		}
	}
	return false
}

// ValidTrackHorizon 校验前瞻期。
func ValidTrackHorizon(h int) bool {
	for _, v := range TrackHorizons {
		if v == h {
			return true
		}
	}
	return false
}
