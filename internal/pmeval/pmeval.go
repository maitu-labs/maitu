// Package pmeval 提供 Polymarket 影子策略信号的严格统计评估与基于本地盘口快照的历史回放。
// 纯函数，不直接访问数据库或网络（通过回调读取盘口与现货心跳）。
//
// 评估遵循 docs/handoff.md 口径：
//   - 默认按“每个市场第一条信号”去重统计，避免 30 秒冷却内重复信号放大样本量；
//   - 按时间聚类（默认 15 分钟桶）衡量有效独立样本数，消除 BTC/ETH 与多周期高度相关；
//   - 区分起始价来源（exact / spot / bar）与剩余时间分桶（τ）；
//   - 按信号加延迟时已知的盘口定价，缺失时等下一张快照，并用 pm_spot 作心跳，心跳超时则拒单。
package pmeval

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/pmsim"
	"market-thermometer/internal/pmstrat"
)

// Signal 是一条待评估的策略信号（已关联市场元数据与结算结果）。
type Signal struct {
	ID      int64
	T       int64 // Unix 毫秒
	Slug    string
	Series  string
	Cond    string
	Token0  string // Up / Yes 代币 ID
	Outcome int    // 0=Up, 1=Down
	EndT    int64  // Unix 秒
	P       float64
	Ask     float64
	AskSize float64
	FeeRate float64
	FeeExp  float64
	MinSize float64
	Edge    float64
	K       float64
	KSrc    string // exact / spot / bar
	SdBp    float64
	Tau     int64 // 秒
	Spot    float64
	Winner  int // -1 未结算, 0/1 赢家
}

// Config 是评估与回放参数。
type Config struct {
	MinEdge        float64 `json:"minEdge"`        // 最小预期收益筛选（默认 0.03）
	AskMin         float64 `json:"askMin"`         // 卖一价格下限过滤（0 不限）
	AskMax         float64 `json:"askMax"`         // 卖一价格上限过滤（0 不限）
	KSrc           string  `json:"kSrc"`           // "" 全部 | exact | spot | bar
	Series         string  `json:"series"`         // "" 全部或指定系列
	FirstPerMarket bool    `json:"firstPerMarket"` // 每个市场只取第一条信号（默认 true）
	ExecMode       string  `json:"execMode"`       // taker（默认，吃卖一扣费）| maker（挂买一 0 费率，需后续盘口穿越）
	MakerOffset    float64 `json:"makerOffset"`    // maker 模式下相对买一加价幅度（美元，默认 0）
	DelayMs        int64   `json:"delayMs"`        // 模拟下单延迟（毫秒，默认 1000）
	HeartbeatMs    int64   `json:"heartbeatMs"`    // 现货心跳最大允许滞后（毫秒，默认 15000）
	ClusterMin     int     `json:"clusterMin"`     // 时间聚类窗口（分钟，默认 15）
	InitialCash    float64 `json:"initialCash"`    // 回放初始资金（USDC，默认 1000）
	Sizing         string  `json:"sizing"`         // fixed | kelly（默认 fixed）
	OrderUSD       float64 `json:"orderUsd"`       // fixed 模式金额 / kelly 模式上限（默认 20）
	KellyFrac      float64 `json:"kellyFrac"`      // kelly 系数（默认 0.25）
	MaxAssetUSD    float64 `json:"maxAssetUsd"`    // 单资产（BTC/ETH）同时在途成本上限（默认 100，0 不限）
	UseFairLimit   bool    `json:"useFairLimit"`   // 是否以模型公允价扣费后作为限价（防止滑点翻负）
}

func DefaultConfig() Config {
	return Config{
		MinEdge: 0.03, FirstPerMarket: true, ExecMode: "taker", DelayMs: 1000, HeartbeatMs: 15_000, ClusterMin: 15,
		InitialCash: 1000, Sizing: "fixed", OrderUSD: 20, KellyFrac: 0.25, MaxAssetUSD: 100, UseFairLimit: true,
	}
}

func (c Config) normalize() Config {
	if c.ClusterMin <= 0 {
		c.ClusterMin = 15
	}
	if c.HeartbeatMs <= 0 {
		c.HeartbeatMs = 15_000
	}
	if c.InitialCash <= 0 {
		c.InitialCash = 1000
	}
	if c.OrderUSD <= 0 {
		c.OrderUSD = 20
	}
	if c.KellyFrac <= 0 {
		c.KellyFrac = 0.25
	}
	if c.Sizing == "" {
		c.Sizing = "fixed"
	}
	if c.ExecMode != "maker" {
		c.ExecMode = "taker"
	}
	return c
}

// Feed 提供本地历史盘口与现货心跳查询（由调用方注入 Store 实现）。
type Feed struct {
	// NextBook 返回 token 在 [atMs, endMs] 内的第一条快照，含其时间戳。
	NextBook func(token string, atMs, endMs int64) (ds.Book, bool, error)
	// PrevBook 返回 token 在 atMs 之前（含）的最近一条快照，含其时间戳（仅当心跳存活时使用）。
	PrevBook func(token string, atMs int64) (ds.Book, bool, error)
	// BooksInRange 返回 token 在 [fromMs, toMs] 内的全部快照（升序，用于 Maker 限价挂单穿越检测）。
	BooksInRange func(token string, fromMs, toMs int64) ([]ds.Book, error)
	// LastSpotT 返回 symbol 在 atMs 之前（含）最近一条现货价的时间戳（Unix 毫秒）。
	LastSpotT func(symbol string, atMs int64) (int64, bool, error)
}

// BucketStat 是一组信号的统计汇总。
type BucketStat struct {
	Key            string  `json:"key"`
	N              int     `json:"n"`        // 信号数
	Resolved       int     `json:"resolved"` // 已结算数
	Wins           int     `json:"wins"`
	WinRate        float64 `json:"winRate"`
	AvgModelP      float64 `json:"avgModelP"`
	AvgAsk         float64 `json:"avgAsk"`
	AvgEdge        float64 `json:"avgEdge"`
	Brier          float64 `json:"brier"`          // Brier Score = mean((p - y)^2)，越低越准
	TheoreticalPnL float64 `json:"theoreticalPnL"` // 按信号时刻卖一每笔买 1 股（扣费）的累计盈亏
}

// CalibBin 是概率校准分桶。
type CalibBin struct {
	Label      string  `json:"label"`
	N          int     `json:"n"`
	MeanP      float64 `json:"meanP"`
	ActualRate float64 `json:"actualRate"`
	Gap        float64 `json:"gap"` // actualRate - meanP
}

// EquityPoint 是回放资金曲线的一个点。
type EquityPoint struct {
	T      int64   `json:"t"` // Unix 毫秒（结算或成交时刻）
	Equity float64 `json:"equity"`
	CumPnL float64 `json:"cumPnl"`
	Trades int     `json:"trades"`
}

// ReplayTrade 是一笔回放交易记录。
type ReplayTrade struct {
	ID         int64   `json:"id"`
	T          int64   `json:"t"`
	Slug       string  `json:"slug"`
	Series     string  `json:"series"`
	Outcome    int     `json:"outcome"`
	KSrc       string  `json:"kSrc"`
	Tau        int64   `json:"tau"`
	P          float64 `json:"p"`
	SignalAsk  float64 `json:"signalAsk"`
	FillAvg    float64 `json:"fillAvg"`
	Slippage   float64 `json:"slippage"`
	Shares     float64 `json:"shares"`
	Gross      float64 `json:"gross"`
	Fee        float64 `json:"fee"`
	PnL        float64 `json:"pnl"`
	Won        bool    `json:"won"`
	Status     string  `json:"status"`     // filled（已结算） | pending（成交未决） | skipped
	SkipReason string  `json:"skipReason"` // stale | no_book | risk_cap | min_size | no_fill | expired
	BookSource string  `json:"bookSource"` // next | carried | maker
}

type ReplayBucket struct {
	Key      string  `json:"key"`
	Executed int     `json:"executed"`
	NetPnL   float64 `json:"netPnl"`
}

// ReplaySummary 是历史盘口回放汇总。
type ReplaySummary struct {
	Pending        int            `json:"pending"` // 成交未决，以下业绩统计只计已结算成交
	PendingCost    float64        `json:"pendingCost"`
	Executed       int            `json:"executed"`
	Wins           int            `json:"wins"`
	Losses         int            `json:"losses"`
	WinRate        float64        `json:"winRate"`
	SkippedStale   int            `json:"skippedStale"`
	SkippedNoBook  int            `json:"skippedNoBook"`
	SkippedRisk    int            `json:"skippedRisk"`
	SkippedNoFill  int            `json:"skippedNoFill"`
	InitialCash    float64        `json:"initialCash"`
	FinalEquity    float64        `json:"finalEquity"`
	NetPnL         float64        `json:"netPnl"`
	TotalGross     float64        `json:"totalGross"`
	TotalFees      float64        `json:"totalFees"`
	ROIOnVolume    float64        `json:"roiOnVolume"`
	MaxDD          float64        `json:"maxDD"` // 相对权益峰值的最大回撤（小数，≤0）
	AvgSlippage    float64        `json:"avgSlippage"`
	Clusters       int            `json:"clusters"`
	ClusterWinRate float64        `json:"clusterWinRate"` // 按时间聚类汇总后正收益聚类占比
	ClusterSharpe  float64        `json:"clusterSharpe"`  // 聚类收益均值 / 标准差（衡量扣除相关性后的显著性）
	ByEdge         []ReplayBucket `json:"byEdge"`         // 按信号 Edge 分组的回放净盈亏
	ByAsk          []ReplayBucket `json:"byAsk"`          // 按信号时刻卖一分组的回放净盈亏
	ByDay          []ReplayBucket `json:"byDay"`          // 按信号 UTC 日期分组的回放净盈亏
	Curve          []EquityPoint  `json:"curve"`
	Trades         []ReplayTrade  `json:"trades"` // 最近 200 笔
}

// Report 是完整的评估与回放报告。
type Report struct {
	Config          Config        `json:"config"`
	RawSignals      int           `json:"rawSignals"`
	FilteredSignals int           `json:"filteredSignals"`
	UniqueMarkets   int           `json:"uniqueMarkets"`
	Clusters        int           `json:"clusters"`
	Overall         BucketStat    `json:"overall"`
	ByKSrc          []BucketStat  `json:"byKSrc"`
	BySeries        []BucketStat  `json:"bySeries"`
	ByTau           []BucketStat  `json:"byTau"`
	ByEdge          []BucketStat  `json:"byEdge"`
	ByAsk           []BucketStat  `json:"byAsk"`
	Calibration     []CalibBin    `json:"calibration"`
	Replay          ReplaySummary `json:"replay"`
}

func assetOf(series, slug string) string {
	s := series
	if s == "" {
		s = slug
	}
	a, _, _ := strings.Cut(s, "-")
	return strings.ToLower(a)
}

func symbolOf(series, slug string) string {
	a := assetOf(series, slug)
	if a == "" {
		return ""
	}
	return strings.ToUpper(a) + "USDT"
}

func tauBucket(tau int64) string {
	switch {
	case tau < 60:
		return "<60s"
	case tau < 180:
		return "60-180s"
	case tau < 300:
		return "180-300s"
	case tau < 900:
		return "300-900s"
	default:
		return ">900s"
	}
}

var (
	tauOrder  = map[string]int{"<60s": 0, "60-180s": 1, "180-300s": 2, "300-900s": 3, ">900s": 4}
	edgeOrder = map[string]int{"<3¢": 0, "3-5¢": 1, "5-8¢": 2, "8-15¢": 3, "≥15¢": 4}
	askOrder  = map[string]int{"0-20¢": 0, "20-40¢": 1, "40-60¢": 2, "60-80¢": 3, "80-100¢": 4}
)

func edgeBucket(edge float64) string {
	switch {
	case edge < 0.03-1e-12:
		return "<3¢"
	case edge < 0.05:
		return "3-5¢"
	case edge < 0.08:
		return "5-8¢"
	case edge < 0.15:
		return "8-15¢"
	default:
		return "≥15¢"
	}
}

func askBucket(ask float64) string {
	switch {
	case ask < 0.20:
		return "0-20¢"
	case ask < 0.40:
		return "20-40¢"
	case ask < 0.60:
		return "40-60¢"
	case ask < 0.80:
		return "60-80¢"
	default:
		return "80-100¢"
	}
}

// Evaluate 对升序信号列表执行过滤、分层统计、校准检验与（当 feed != nil 时）历史盘口回放。
func Evaluate(signals []Signal, cfg Config, feed *Feed) (Report, error) {
	cfg = cfg.normalize()
	rep := Report{Config: cfg, RawSignals: len(signals)}

	// 1. 过滤与按市场去重
	seenMarket := map[string]bool{}
	var filtered []Signal
	for _, s := range signals {
		if s.Edge < cfg.MinEdge-1e-12 {
			continue
		}
		if cfg.AskMin > 0 && s.Ask < cfg.AskMin-1e-12 {
			continue
		}
		if cfg.AskMax > 0 && s.Ask > cfg.AskMax+1e-12 {
			continue
		}
		if cfg.KSrc != "" && s.KSrc != cfg.KSrc {
			continue
		}
		if cfg.Series != "" && s.Series != cfg.Series {
			continue
		}
		if cfg.FirstPerMarket && seenMarket[s.Cond] {
			continue
		}
		seenMarket[s.Cond] = true
		filtered = append(filtered, s)
	}
	rep.FilteredSignals = len(filtered)
	markets := map[string]bool{}
	clusters := map[int64]bool{}
	clusterSpan := int64(cfg.ClusterMin) * 60 * 1000
	for _, s := range filtered {
		markets[s.Cond] = true
		clusters[s.T/clusterSpan] = true
	}
	rep.UniqueMarkets = len(markets)
	rep.Clusters = len(clusters)

	// 2. 分层统计与概率校准
	rep.Overall = calcBucket("all", filtered)
	rep.ByKSrc = groupBy(filtered, func(s Signal) string { return s.KSrc }, nil)
	rep.BySeries = groupBy(filtered, func(s Signal) string {
		if s.Series != "" {
			return s.Series
		}
		return "unknown"
	}, nil)
	rep.ByTau = groupBy(filtered, func(s Signal) string { return tauBucket(s.Tau) }, func(a, b string) bool {
		return tauOrder[a] < tauOrder[b]
	})
	rep.ByEdge = groupBy(filtered, func(s Signal) string { return edgeBucket(s.Edge) }, func(a, b string) bool {
		return edgeOrder[a] < edgeOrder[b]
	})
	rep.ByAsk = groupBy(filtered, func(s Signal) string { return askBucket(s.Ask) }, func(a, b string) bool {
		return askOrder[a] < askOrder[b]
	})
	rep.Calibration = calcCalibration(filtered)

	// 3. 本地盘口回放
	replay, err := runReplay(filtered, cfg, feed)
	if err != nil {
		return Report{}, err
	}
	rep.Replay = replay
	return rep, nil
}

func calcBucket(key string, list []Signal) BucketStat {
	b := BucketStat{Key: key, N: len(list)}
	if len(list) == 0 {
		return b
	}
	var sumP, sumAsk, sumEdge, brierSum, theoPnL float64
	for _, s := range list {
		sumP += s.P
		sumAsk += s.Ask
		sumEdge += s.Edge
		if s.Winner < 0 {
			continue
		}
		b.Resolved++
		y := 0.0
		if s.Winner == s.Outcome {
			b.Wins++
			y = 1.0
		}
		d := s.P - y
		brierSum += d * d
		fee := pmsim.Fee{Rate: s.FeeRate, Exp: s.FeeExp}.Of(s.Ask, 1)
		theoPnL += y - s.Ask - fee
	}
	n := float64(len(list))
	b.AvgModelP = round4(sumP / n)
	b.AvgAsk = round4(sumAsk / n)
	b.AvgEdge = round4(sumEdge / n)
	if b.Resolved > 0 {
		r := float64(b.Resolved)
		b.WinRate = round4(float64(b.Wins) / r)
		b.Brier = round4(brierSum / r)
		b.TheoreticalPnL = round4(theoPnL)
	}
	return b
}

func groupBy(list []Signal, keyFn func(Signal) string, less func(a, b string) bool) []BucketStat {
	m := map[string][]Signal{}
	for _, s := range list {
		k := keyFn(s)
		m[k] = append(m[k], s)
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if less != nil {
			return less(keys[i], keys[j])
		}
		return keys[i] < keys[j]
	})
	out := make([]BucketStat, 0, len(keys))
	for _, k := range keys {
		out = append(out, calcBucket(k, m[k]))
	}
	return out
}

func calcCalibration(list []Signal) []CalibBin {
	labels := []string{"0–20%", "20–40%", "40–60%", "60–80%", "80–100%"}
	var bins [5]struct {
		n    int
		sumP float64
		wins int
	}
	for _, s := range list {
		if s.Winner < 0 {
			continue
		}
		idx := int(math.Floor(s.P * 5))
		if idx < 0 {
			idx = 0
		}
		if idx > 4 {
			idx = 4
		}
		bins[idx].n++
		bins[idx].sumP += s.P
		if s.Winner == s.Outcome {
			bins[idx].wins++
		}
	}
	out := make([]CalibBin, 0, 5)
	for i, b := range bins {
		cb := CalibBin{Label: labels[i], N: b.n}
		if b.n > 0 {
			cb.MeanP = round4(b.sumP / float64(b.n))
			cb.ActualRate = round4(float64(b.wins) / float64(b.n))
			cb.Gap = round4(cb.ActualRate - cb.MeanP)
		}
		out = append(out, cb)
	}
	return out
}

// 心跳用于区分盘口未变和采集中断。等到新盘口才定价时，需要按实际时点再检查。
func (f *Feed) stale(s Signal, at, age int64) (bool, error) {
	sym := symbolOf(s.Series, s.Slug)
	if f.LastSpotT == nil || sym == "" {
		return false, nil
	}
	st, ok, err := f.LastSpotT(sym, at)
	if err != nil {
		return false, fmt.Errorf("读取信号 %d 的现货心跳: %w", s.ID, err)
	}
	return !ok || at-st > age, nil
}

// 同一代币、方向和快照的多笔委托共用可见卖盘。风控通过后才扣减，不改动原始行情。
type replayQuote struct {
	token   string
	outcome int
	at      int64
}

type replayDepth map[replayQuote][]ds.BookLevel

func (d replayDepth) asks(key replayQuote, levels []ds.BookLevel) []ds.BookLevel {
	if remaining, ok := d[key]; ok {
		return remaining
	}
	return levels
}

func (d replayDepth) consume(key replayQuote, asks []ds.BookLevel, fill pmsim.Fill) {
	if _, ok := d[key]; !ok {
		asks = append([]ds.BookLevel(nil), asks...)
	}
	for i, j := 0, 0; i < len(asks) && j < len(fill.Levels); i++ {
		if asks[i].Size > 0 {
			asks[i].Size -= fill.Levels[j].Size
			j++
		}
	}
	// 撮合的最小步长是 0.01 股，耗尽后下一档成为卖一。
	for len(asks) > 0 && asks[0].Size < .01-1e-9 {
		asks = asks[1:]
	}
	d[key] = asks
}

func runReplay(list []Signal, cfg Config, feed *Feed) (ReplaySummary, error) {
	res := ReplaySummary{InitialCash: cfg.InitialCash, FinalEquity: cfg.InitialCash, Curve: []EquityPoint{}, Trades: []ReplayTrade{}}
	if feed == nil || len(list) == 0 {
		return res, nil
	}
	type openPos struct {
		asset string
		cost  float64
		endMs int64
		pnl   float64
	}
	cash := cfg.InitialCash
	peak := cfg.InitialCash
	openCost := 0.0
	var open []openPos
	var allTrades []ReplayTrade
	clusterSpan := int64(cfg.ClusterMin) * 60 * 1000
	clusterPnL := map[int64]float64{}
	edgePnL, askPnL := make(map[string]ReplayBucket), make(map[string]ReplayBucket)
	dayPnL := make(map[string]ReplayBucket)
	var slipSum float64

	settleUntil := func(nowMs int64) {
		sort.Slice(open, func(i, j int) bool { return open[i].endMs < open[j].endMs })
		n := 0
		for n < len(open) && open[n].endMs <= nowMs {
			endMs := open[n].endMs
			for n < len(open) && open[n].endMs == endMs {
				p := open[n]
				cash += p.cost + p.pnl
				openCost -= p.cost
				n++
			}
			equity := cash + openCost
			peak = max(peak, equity)
			if peak > 0 {
				res.MaxDD = min(res.MaxDD, equity/peak-1)
			}
			res.Curve = append(res.Curve, EquityPoint{
				T:      endMs,
				Equity: round2(equity),
				CumPnL: round2(equity - cfg.InitialCash),
				Trades: res.Executed,
			})
		}
		open = open[n:]
	}

	assetOpenCost := func(asset string) float64 {
		sum := 0.0
		for _, p := range open {
			if p.asset == asset {
				sum += p.cost
			}
		}
		return sum
	}

	// 定价快照可能晚于另一个信号的快照，先按实际可挂单时间排序。
	type pricedOrder struct {
		signal    Signal
		asset     string
		index     int
		at, endMs int64
		book      ds.Book
	}
	var priced []pricedOrder
	for _, s := range list {
		execMs := s.T + cfg.DelayMs

		tr := ReplayTrade{
			ID: s.ID, T: s.T, Slug: s.Slug, Series: s.Series, Outcome: s.Outcome,
			KSrc: s.KSrc, Tau: s.Tau, P: round4(s.P), SignalAsk: round4(s.Ask), Status: "skipped",
		}
		endMs := s.EndT * 1000
		if endMs <= 0 {
			endMs = execMs + 60_000
		} else if execMs >= endMs {
			res.SkippedNoFill++
			tr.SkipReason = "expired"
			allTrades = append(allTrades, tr)
			continue
		}
		if stale, err := feed.stale(s, execMs, cfg.HeartbeatMs); err != nil {
			return ReplaySummary{}, err
		} else if stale {
			res.SkippedStale++
			tr.SkipReason = "stale"
			allTrades = append(allTrades, tr)
			continue
		}
		// 先使用执行时已知的盘口。没有历史快照时才等待新盘口，按实际定价时刻占款。
		var book ds.Book
		var ok bool
		var err error
		if s.Token0 != "" && feed.PrevBook != nil {
			book, ok, err = feed.PrevBook(s.Token0, execMs)
			if err != nil {
				return ReplaySummary{}, fmt.Errorf("读取信号 %d 的上一张盘口: %w", s.ID, err)
			}
			if ok {
				tr.BookSource = "carried"
			}
		}
		if !ok && s.Token0 != "" && feed.NextBook != nil {
			book, ok, err = feed.NextBook(s.Token0, execMs, endMs-1)
			if err != nil {
				return ReplaySummary{}, fmt.Errorf("读取信号 %d 的下一张盘口: %w", s.ID, err)
			}
			if ok {
				tr.BookSource = "next"
			}
		}
		if !ok {
			res.SkippedNoBook++
			tr.SkipReason = "no_book"
			allTrades = append(allTrades, tr)
			continue
		}
		ob := pmsim.OutcomeBook(book, s.Outcome)
		if len(ob.Asks) == 0 {
			res.SkippedNoFill++
			tr.SkipReason = "no_fill"
			allTrades = append(allTrades, tr)
			continue
		}
		at := max(execMs, book.Time.UnixMilli())
		if at >= endMs {
			res.SkippedNoFill++
			tr.SkipReason = "expired"
			allTrades = append(allTrades, tr)
			continue
		}
		if at > execMs {
			if stale, err := feed.stale(s, at, cfg.HeartbeatMs); err != nil {
				return ReplaySummary{}, err
			} else if stale {
				res.SkippedStale++
				tr.SkipReason = "stale"
				allTrades = append(allTrades, tr)
				continue
			}
		}
		priced = append(priced, pricedOrder{signal: s, asset: assetOf(s.Series, s.Slug), index: len(allTrades), at: at, endMs: endMs, book: ob})
		allTrades = append(allTrades, tr)
	}
	sort.SliceStable(priced, func(i, j int) bool { return priced[i].at < priced[j].at })

	reservedByAsset := map[string]float64{} // 未成交挂单和成交未决的成本
	recordFill := func(order pricedOrder, fill pmsim.Fill) {
		s, tr := order.signal, &allTrades[order.index]
		asset, endMs := order.asset, order.endMs
		cost := fill.Gross + fill.Fee
		cash -= cost
		openCost += cost
		avg := fill.Avg()
		slip := avg - s.Ask
		tr.FillAvg = round4(avg)
		tr.Slippage = round4(slip)
		tr.Shares = round2(fill.Shares)
		tr.Gross = round2(fill.Gross)
		tr.Fee = round4(fill.Fee)
		if s.Winner < 0 {
			// 不虚构结算时点或输赢，按成本保留权益并继续占用额度。
			tr.Status = "pending"
			res.Pending++
			res.PendingCost += cost
			reservedByAsset[asset] += cost
			return
		}
		won := s.Winner == s.Outcome
		payout := 0.0
		if won {
			payout = fill.Shares
			res.Wins++
		} else {
			res.Losses++
		}
		pnl := payout - cost
		res.Executed++
		res.TotalGross += fill.Gross
		res.TotalFees += fill.Fee
		slipSum += slip
		clusterPnL[s.T/clusterSpan] += pnl
		addReplayPnL(edgePnL, edgeBucket(s.Edge), pnl)
		addReplayPnL(askPnL, askBucket(s.Ask), pnl)
		addReplayPnL(dayPnL, time.UnixMilli(s.T).UTC().Format(time.DateOnly), pnl)
		open = append(open, openPos{asset: asset, cost: cost, endMs: endMs, pnl: pnl})
		tr.Status = "filled"
		tr.PnL = round2(pnl)
		tr.Won = won
	}
	// 预读穿价快照只决定待处理事件的时间。到该时刻才撤销冻结、入账成交，
	// 未穿价则一直占用到期；穿价后未成交的余量立即撤销。
	type makerEvent struct {
		order               pricedOrder
		at                  int64
		budget, bid, shares float64
		asks                []ds.BookLevel
	}
	var pending []makerEvent
	var frozen float64
	depth := replayDepth{}
	advance := func(now int64) {
		sort.SliceStable(pending, func(i, j int) bool { return pending[i].at < pending[j].at })
		for len(pending) > 0 && pending[0].at <= now {
			e := pending[0]
			pending = pending[1:]
			settleUntil(e.at)
			frozen -= e.budget
			reservedByAsset[e.order.asset] -= e.budget
			s := e.order.signal
			key := replayQuote{s.Token0, s.Outcome, e.at}
			asks := depth.asks(key, e.asks)
			fill := pmsim.Match(ds.Book{Asks: asks}, pmsim.Buy, e.shares, 0, e.bid, pmsim.Fee{})
			if fill.Shares <= 0 {
				res.SkippedNoFill++
				allTrades[e.order.index].SkipReason = "no_fill"
				continue
			}
			depth.consume(key, asks, fill)
			// 被动成交按自己的挂价，允许合法挂单只成交一部分。
			fill.Gross = round4(fill.Shares * e.bid)
			recordFill(e.order, fill)
		}
		settleUntil(now)
	}
	for _, order := range priced {
		advance(order.at)
		s, ob, asset := order.signal, order.book, order.asset
		tr := &allTrades[order.index]
		overCap := func(cost float64) bool {
			if cfg.MaxAssetUSD > 0 && assetOpenCost(asset)+reservedByAsset[asset]+cost > cfg.MaxAssetUSD+1e-9 {
				res.SkippedRisk++
				tr.SkipReason = "risk_cap"
				return true
			}
			return false
		}
		key := replayQuote{s.Token0, s.Outcome, ob.Time.UnixMilli()}
		if cfg.ExecMode != "maker" {
			ob.Asks = depth.asks(key, ob.Asks)
			if len(ob.Asks) == 0 {
				res.SkippedNoFill++
				tr.SkipReason = "no_fill"
				continue
			}
		}
		bestAsk := ob.Asks[0].Price
		// 仓位计算
		curEquity := cash + openCost
		usd := pmstrat.SizeUSD(curEquity, s.P, bestAsk, s.FeeRate, pmstrat.SizingConfig{
			Mode: cfg.Sizing, FixedUSD: cfg.OrderUSD, KellyFrac: cfg.KellyFrac, MinUSD: 5,
		})
		if usd <= 0 {
			res.SkippedNoFill++
			tr.SkipReason = "no_fill"
			continue
		}
		minSize := s.MinSize
		if minSize <= 0 {
			minSize = 5
		}
		if cfg.ExecMode == "maker" {
			// Maker 被动挂单（0 手续费）：挂在本方买一 + MakerOffset（不超过卖一减 1¢ 且不超公允价），
			// 首次穿价仅按可见卖盘估算部分成交。
			if len(ob.Bids) == 0 || feed.BooksInRange == nil {
				res.SkippedNoFill++
				tr.SkipReason = "no_fill"
				continue
			}
			myBid := ob.Bids[0].Price + cfg.MakerOffset
			if myBid >= bestAsk {
				myBid = bestAsk - 0.01
			}
			if cfg.UseFairLimit && myBid > s.P-cfg.MinEdge {
				myBid = s.P - cfg.MinEdge
			}
			myBid = math.Floor(myBid*100) / 100
			if myBid <= 0.01 || myBid >= 0.99 {
				res.SkippedNoFill++
				tr.SkipReason = "no_fill"
				continue
			}
			shares := math.Floor(usd/myBid*100+1e-9) / 100
			budget := round4(shares * myBid)
			if shares < minSize || budget > cash-frozen+1e-9 {
				res.SkippedNoFill++
				tr.SkipReason = "no_fill"
				continue
			}
			if overCap(budget) {
				continue
			}
			e := makerEvent{order: order, at: order.endMs, budget: budget, bid: myBid, shares: shares}
			fromMs := order.at + 1
			if fromMs < order.endMs {
				snaps, err := feed.BooksInRange(s.Token0, fromMs, order.endMs-1)
				if err != nil {
					return ReplaySummary{}, fmt.Errorf("读取信号 %d 的 Maker 盘口序列: %w", s.ID, err)
				}
				for _, sn := range snaps {
					at := sn.Time.UnixMilli()
					if at < fromMs || at >= order.endMs {
						continue
					}
					asks := pmsim.OutcomeBook(sn, s.Outcome).Asks
					if len(asks) > 0 && asks[0].Price <= myBid+1e-9 {
						e.at, e.asks = at, asks
						break
					}
				}
			}
			frozen += budget
			reservedByAsset[asset] += budget
			pending = append(pending, e)
			tr.BookSource = "maker"
			continue
		}
		limit := 0.0
		if cfg.UseFairLimit {
			feeAtP := pmsim.Fee{Rate: s.FeeRate, Exp: s.FeeExp}.Of(bestAsk, 1)
			limit = s.P - feeAtP
			if limit <= 0 {
				res.SkippedNoFill++
				tr.SkipReason = "no_fill"
				continue
			}
		}
		fill := pmsim.Match(ob, pmsim.Buy, 0, usd, limit, pmsim.Fee{Rate: s.FeeRate, Exp: s.FeeExp})
		if fill.Shares < minSize || fill.Gross+fill.Fee > cash+1e-9 {
			res.SkippedNoFill++
			tr.SkipReason = "no_fill"
			continue
		}
		if !overCap(fill.Gross + fill.Fee) {
			depth.consume(key, ob.Asks, fill)
			recordFill(order, fill)
		}
	}
	advance(1 << 62)

	res.FinalEquity = round2(cash + res.PendingCost)
	res.NetPnL = round2(cash + res.PendingCost - cfg.InitialCash)
	res.PendingCost = round2(res.PendingCost)
	res.TotalGross = round2(res.TotalGross)
	res.TotalFees = round2(res.TotalFees)
	res.MaxDD = round4(res.MaxDD)
	if res.Executed > 0 {
		res.WinRate = round4(float64(res.Wins) / float64(res.Executed))
		res.AvgSlippage = round4(slipSum / float64(res.Executed))
	}
	if res.TotalGross > 0 {
		res.ROIOnVolume = round4(res.NetPnL / res.TotalGross)
	}
	res.ByEdge = orderedReplayBuckets(edgePnL, edgeOrder)
	res.ByAsk = orderedReplayBuckets(askPnL, askOrder)
	res.ByDay = orderedReplayBuckets(dayPnL, nil)
	if len(clusterPnL) > 0 {
		res.Clusters = len(clusterPnL)
		var xs []float64
		posC := 0
		for _, v := range clusterPnL {
			xs = append(xs, v)
			if v > 0 {
				posC++
			}
		}
		res.ClusterWinRate = round4(float64(posC) / float64(len(xs)))
		if len(xs) >= 2 {
			mean := 0.0
			for _, v := range xs {
				mean += v
			}
			mean /= float64(len(xs))
			var vsum float64
			for _, v := range xs {
				d := v - mean
				vsum += d * d
			}
			sd := math.Sqrt(vsum / float64(len(xs)-1))
			if sd > 0 {
				res.ClusterSharpe = round4(mean / sd)
			}
		}
	}
	// 保留最近 200 笔（倒序，最新在前）
	for i, j := 0, len(allTrades)-1; i < j; i, j = i+1, j-1 {
		allTrades[i], allTrades[j] = allTrades[j], allTrades[i]
	}
	if len(allTrades) > 200 {
		allTrades = allTrades[:200]
	}
	res.Trades = allTrades
	return res, nil
}

func addReplayPnL(buckets map[string]ReplayBucket, key string, pnl float64) {
	b := buckets[key]
	b.Key = key
	b.Executed++
	b.NetPnL += pnl
	buckets[key] = b
}

func orderedReplayBuckets(buckets map[string]ReplayBucket, order map[string]int) []ReplayBucket {
	out := make([]ReplayBucket, 0, len(buckets))
	for _, bucket := range buckets {
		bucket.NetPnL = round2(bucket.NetPnL)
		out = append(out, bucket)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i].Key, out[j].Key
		if order[a] != order[b] {
			return order[a] < order[b]
		}
		return a < b
	})
	return out
}

func round2(x float64) float64 { return math.Round(x*100) / 100 }
func round4(x float64) float64 { return math.Round(x*1e4) / 1e4 }
