package quote

import (
	"slices"
	"sync"
	"time"
)

// statsWindow：实时行情源健康按最近 10 分钟统计（方案 14.2：行情源最近 10 分钟成功率 ≥95%）。
const statsWindow = 10 * time.Minute

// Stats 是引擎最近 10 分钟的轮询统计（每轮一个样本：拿到快照即成功，主源失败但备源补上也算成功）。
type Stats struct {
	Samples   int       `json:"samples"`
	Successes int       `json:"successes"`
	LastAt    time.Time `json:"lastAt"`
	LastMs    int64     `json:"lastMs"` // 最近一轮取快照的耗时（含换源）
	LastErr   string    `json:"lastErr,omitempty"`
	LastErrAt time.Time `json:"lastErrAt"`
	Source    string    `json:"source"` // 最近一轮实际使用的源
}

type statsSample struct {
	at time.Time
	ok bool
}

type statsRing struct {
	mu        sync.Mutex
	samples   []statsSample
	lastAt    time.Time
	lastMs    int64
	lastErr   string
	lastErrAt time.Time
	source    string
}

func (r *statsRing) record(now time.Time, elapsed time.Duration, err error, source string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.trim(now)
	r.samples = append(r.samples, statsSample{at: now, ok: err == nil})
	r.lastAt, r.lastMs = now, elapsed.Milliseconds()
	if err != nil {
		r.lastErr, r.lastErrAt = err.Error(), now
	} else if source != "" {
		r.source = source
	}
}

func (r *statsRing) trim(now time.Time) {
	cut := 0
	for cut < len(r.samples) && now.Sub(r.samples[cut].at) > statsWindow {
		cut++
	}
	r.samples = r.samples[cut:]
}

func (r *statsRing) snapshot(now time.Time) Stats {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.trim(now)
	out := Stats{Samples: len(r.samples), LastAt: r.lastAt, LastMs: r.lastMs, Source: r.source}
	for _, s := range r.samples {
		if s.ok {
			out.Successes++
		}
	}
	if now.Sub(r.lastErrAt) <= statsWindow {
		out.LastErr, out.LastErrAt = r.lastErr, r.lastErrAt
	}
	return out
}

// latencyRing 记录“服务端收到快照 → 写出 SSE”的延迟（最近 2000 个样本），验收 P95 <300ms 用。
type latencyRing struct {
	mu   sync.Mutex
	vals []time.Duration
	next int
	full bool
}

const latencySamples = 2000

func (r *latencyRing) add(d time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.vals == nil {
		r.vals = make([]time.Duration, latencySamples)
	}
	r.vals[r.next] = d
	r.next = (r.next + 1) % latencySamples
	if r.next == 0 {
		r.full = true
	}
}

// Percentiles 返回样本数、P50、P95、最大值。
func (r *latencyRing) percentiles() (n int, p50, p95, maxv time.Duration) {
	r.mu.Lock()
	n = r.next
	if r.full {
		n = latencySamples
	}
	vals := slices.Clone(r.vals[:n])
	r.mu.Unlock()
	if n == 0 {
		return 0, 0, 0, 0
	}
	slices.Sort(vals)
	return n, vals[n/2], vals[min(n-1, n*95/100)], vals[n-1]
}

// Stats 返回最近 10 分钟的轮询统计。
func (e *Engine) Stats() Stats { return e.stats.snapshot(e.now()) }

// ObservePush 记录一笔快照从服务端收到到写出 SSE 的延迟（recvAt 为 Unix 毫秒）。
func (e *Engine) ObservePush(recvAt int64, written time.Time) {
	if recvAt <= 0 {
		return
	}
	d := written.Sub(time.UnixMilli(recvAt))
	if d < 0 || d > time.Minute {
		return
	}
	e.pushLat.add(d)
}

// Status 是引擎状态（GET /api/quote/status）：各源健康、当前供数状态、推送延迟分位数。
type Status struct {
	Sources  []SourceStatus    `json:"sources"`
	Feeds    map[string]string `json:"feeds"`
	Focus    []string          `json:"focus"`
	Watching int               `json:"watching"`
	Trading  bool              `json:"trading"`
	Stats    Stats             `json:"stats"`
	Push     PushLatency       `json:"push"`
	Config   StatusConfig      `json:"config"`
	// Guard：今天因价格偏离本地收盘过大而不采用的快照（按源计数）。
	Guard GuardStatus `json:"guard"`
}

// PushLatency 是“收到快照 → 写出 SSE”的延迟分位数（毫秒）。
type PushLatency struct {
	Samples int     `json:"samples"`
	P50Ms   float64 `json:"p50Ms"`
	P95Ms   float64 `json:"p95Ms"`
	MaxMs   float64 `json:"maxMs"`
}

// StatusConfig 是生效的频率（毫秒）与上限。
type StatusConfig struct {
	FocusMs     int64 `json:"focusMs"`
	ListMs      int64 `json:"listMs"`
	TickMs      int64 `json:"tickMs"`
	CalibrateMs int64 `json:"calibrateMs"`
	MaxFocus    int   `json:"maxFocus"`
	MaxList     int   `json:"maxList"`
}

func (e *Engine) Status() Status {
	now := e.now()
	st := Status{Sources: e.sel.status(now), Feeds: map[string]string{}, Trading: e.trading(now), Stats: e.Stats(), Guard: e.guard.status(now)}
	e.mu.Lock()
	for lane, feed := range e.feeds {
		st.Feeds[[]string{"focus", "list", "detail"}[lane]] = feed
	}
	for _, k := range e.focus {
		st.Focus = append(st.Focus, k.String())
	}
	st.Watching = len(e.want)
	e.mu.Unlock()
	n, p50, p95, mx := e.pushLat.percentiles()
	ms := func(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }
	st.Push = PushLatency{Samples: n, P50Ms: ms(p50), P95Ms: ms(p95), MaxMs: ms(mx)}
	c := e.cfg
	st.Config = StatusConfig{FocusMs: c.FocusEvery.Milliseconds(), ListMs: c.ListEvery.Milliseconds(), TickMs: c.TickEvery.Milliseconds(),
		CalibrateMs: c.CalibrateEvery.Milliseconds(), MaxFocus: c.MaxFocus, MaxList: c.MaxList}
	return st
}
