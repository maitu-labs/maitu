package quote

import (
	"context"
	"errors"
	"sort"
	"sync"
	"time"
)

// Lane 区分请求用途：焦点快照、列表快照、逐笔与分时校准分别走独立连接，互不阻塞（V9a 建议）。
type Lane int

const (
	LaneFocus Lane = iota
	LaneList
	LaneDetail
)

// Source 是批量报价源。Quotes 每次最多 MaxBatch 只；返回的快照按 Key 对应（不按位置），
// 缺少的代码不返回；一只都没解析出来必须返回错误（不能记为成功，见 V9a 第 1 节）。
type Source interface {
	Name() string
	Label() string
	MaxBatch() int
	// Stamped 表示快照带交易所时间（腾讯字段 30）；通达信没有。
	Stamped() bool
	Quotes(ctx context.Context, lane Lane, keys []Key) (map[Key]Quote, error)
	Close()
}

// RawMinute 是分时数据源返回的一个点（量为手；指数为成交额，单位万元，见 minuteVol）。
type RawMinute struct {
	Price float64
	Avg   float64
	Lots  int
}

// RawTick 是逐笔数据源返回的一笔（页内按时间升序）。
type RawTick struct {
	Time  string
	Price float64
	Lots  int
	Num   int
	Side  string
}

// DetailSource 提供焦点个股的分时、逐笔与分钟 K（通达信）。
type DetailSource interface {
	Minute(ctx context.Context, key Key) ([]RawMinute, error)
	// Ticks 取逐笔：start=0 是最新一页，偏移从最新往回数；页内按时间升序。
	Ticks(ctx context.Context, key Key, start, count int) ([]RawTick, error)
	// Bars 取最近 count 根 period 周期 K（升序），用于焦点开始时给当前这根补开高低。
	Bars(ctx context.Context, key Key, period string, count int) ([]Bar, error)
}

// errEmpty：请求了代码却一只都没解析出来。
var errEmpty = errors.New("批量报价解析出 0 条")

// sourceHealth 记录一个源最近的请求结果，用于主备选择与数据健康。
type sourceHealth struct {
	name        string
	consecutive int // 连续失败次数
	downUntil   time.Time
	probing     bool
	window      []sample // 最近 20 次
}

type sample struct {
	ok      bool
	latency time.Duration
}

const (
	healthWindow     = 20
	failThreshold    = 3                // 连续失败 3 次就降级（V9a 建议）
	downFor          = 30 * time.Second // 降级后每 30 秒试一次主源，恢复即切回
	slowLatency      = 1500 * time.Millisecond
	minSuccessToKeep = 0.5
)

func (h *sourceHealth) record(at time.Time, latency time.Duration, err error) {
	probe := !h.downUntil.IsZero()
	if probe {
		h.probing = false
		if err == nil && latency <= slowLatency {
			h.window = nil
			h.downUntil = time.Time{}
		}
	}
	h.window = append(h.window, sample{ok: err == nil, latency: latency})
	if len(h.window) > healthWindow {
		h.window = h.window[len(h.window)-healthWindow:]
	}
	if err != nil {
		h.consecutive++
	} else {
		h.consecutive = 0
	}
	if (probe && (err != nil || latency > slowLatency)) || h.consecutive >= failThreshold || h.poorWindow() {
		h.downUntil = at.Add(downFor)
	}
}

func (h *sourceHealth) poorWindow() bool {
	if len(h.window) < 5 {
		return false
	}
	ok := 0
	for _, x := range h.window {
		if x.ok {
			ok++
		}
	}
	return float64(ok)/float64(len(h.window)) < minSuccessToKeep || h.p50() > slowLatency
}

func (h *sourceHealth) usable(now time.Time) bool {
	return !h.probing && !now.Before(h.downUntil)
}

func (h *sourceHealth) p50() time.Duration {
	lat := make([]time.Duration, 0, len(h.window))
	for _, s := range h.window {
		if s.ok {
			lat = append(lat, s.latency)
		}
	}
	if len(lat) == 0 {
		return 0
	}
	sort.Slice(lat, func(i, j int) bool { return lat[i] < lat[j] })
	return lat[len(lat)/2]
}

// selector 按偏好顺序选主源：偏好顺序来自配置（默认通达信在前，因为它的快照比腾讯早 0.9–1.7 秒，
// 单看请求耗时会错选腾讯）；排在前面的源不可用时依次降级，恢复后自动切回。
type selector struct {
	mu      sync.Mutex
	sources []Source
	health  map[string]*sourceHealth
}

func newSelector(sources []Source) *selector {
	s := &selector{sources: sources, health: map[string]*sourceHealth{}}
	for _, src := range sources {
		s.health[src.Name()] = &sourceHealth{name: src.Name()}
	}
	return s
}

// 每批发出前再检查一次。冷却到期时所有通道合计只允许一批探测。
func (s *selector) reserve(name string, now time.Time) (probe, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := s.health[name]
	if !h.usable(now) {
		return false, false
	}
	h.probing = !h.downUntil.IsZero()
	return h.probing, true
}

func (s *selector) record(name string, at time.Time, latency time.Duration, err error, probe bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := s.health[name]
	if !probe && !h.downUntil.IsZero() {
		return
	} // 降级前已发出的其他批次不能提前解除冷却
	h.record(at, latency, err)
}

// preferred 返回偏好第一的源名（feed 判断：用的是不是首选源）。
func (s *selector) preferred() string {
	if len(s.sources) == 0 {
		return ""
	}
	return s.sources[0].Name()
}

// SourceStatus 是一个源的健康快照（数据健康中心与 PR 报告用）。
type SourceStatus struct {
	Name        string `json:"name"`
	Label       string `json:"label"`
	Usable      bool   `json:"usable"`
	Consecutive int    `json:"consecutiveFailures"`
	P50Ms       int64  `json:"p50Ms"`
	Samples     int    `json:"samples"`
	Successes   int    `json:"successes"`
}

func (s *selector) status(now time.Time) []SourceStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]SourceStatus, 0, len(s.sources))
	for _, src := range s.sources {
		h := s.health[src.Name()]
		st := SourceStatus{Name: src.Name(), Label: src.Label(), Usable: h.usable(now), Consecutive: h.consecutive, P50Ms: h.p50().Milliseconds(), Samples: len(h.window)}
		for _, x := range h.window {
			if x.ok {
				st.Successes++
			}
		}
		out = append(out, st)
	}
	return out
}
