package ext

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/plugin"
)

// health.check（协议 v2）：宿主每 60 秒查一次正在运行的 v2 插件，结果留在内存里供插件页与数据健康页显示；
// 上游计数按增量并入数据健康统计（主机名记为 plugin:<插件名>/<host>）。
// 定时检查不会为了检查而启动闲置或已停用的插件。

// 插件报告的健康状态。
const (
	HealthOK            = "ok"
	HealthDegraded      = "degraded"
	HealthDown          = "down"
	HealthNotConfigured = "not_configured"
)

const (
	maxHealthUpstreams    = 50
	maxHealthUnauthorized = 200
	healthRefreshMin      = 15 * time.Second // 打开数据健康页触发的刷新最短间隔
)

// HealthUpstream 是插件上报的一个上游主机统计。计数为插件进程启动以来的累计值。
type HealthUpstream struct {
	Host          string     `json:"host"`
	Requests      int64      `json:"requests"`
	Failures      int64      `json:"failures"`
	Forbidden     int64      `json:"forbidden"`
	RateLimited   int64      `json:"rateLimited"`
	LastStatus    int        `json:"lastStatus"`
	LastMs        int64      `json:"lastMs"`
	LastAt        *time.Time `json:"lastAt"`
	CooldownUntil *time.Time `json:"cooldownUntil"`
}

// HealthReport 是 health.check 的返回。
type HealthReport struct {
	Status       string           `json:"status"`
	Message      string           `json:"message,omitempty"`
	Unauthorized []string         `json:"unauthorized,omitempty"`
	Upstreams    []HealthUpstream `json:"upstreams,omitempty"`
}

// HealthState 是宿主保存的最近一次检查结果。Error 非空表示 health.check 调用本身失败。
type HealthState struct {
	HealthReport
	CheckedAt time.Time `json:"checkedAt"`
	Error     string    `json:"error,omitempty"`
}

type healthState struct {
	last *HealthState
	base map[int]map[string]HealthUpstream // 按进程 PID 记住上次的累计值，用来算增量
}

// CheckHealth 对协商为 v2、已启用且有空闲运行进程的插件调用一次 health.check；ok 为 false 表示这次没有检查。
func (p *Process) CheckHealth(ctx context.Context) (HealthState, bool) {
	if !p.isV2() {
		return HealthState{}, false
	}
	// 先持读锁再挑 worker：SetConfig / SetEnabled / Close 持写锁时会结束空闲进程，读锁保证这里看到的 cmd 不会被同时改写。
	p.mu.RLock()
	defer p.mu.RUnlock()
	if p.disabled {
		return p.LastHealth(), false
	}
	worker, roundTrip := p.workers[0], (func(context.Context, string, any, any) error)(nil)
	if p.mux != nil {
		if !p.mux.running() || !p.mux.tryAcquire() { // 名额都占着说明插件正忙，这次跳过，不排队也不记失败
			return p.LastHealth(), false
		}
		roundTrip = p.mux.callInSlot
	} else {
		if worker = p.tryBorrowRunning(); worker == nil {
			return p.LastHealth(), false
		}
		defer p.release(worker)
		roundTrip = worker.roundTrip
	}
	p.infoMu.Lock()
	pid := worker.pid
	live := map[int]bool{}
	for _, w := range p.workers {
		if w.pid != 0 {
			live[w.pid] = true
		}
	}
	p.infoMu.Unlock()

	var rep HealthReport
	err := roundTrip(ctx, "health.check", map[string]any{}, &rep)
	var re *rpcError
	if err == nil || errors.As(err, &re) {
		p.clearLastError() // 进程能正常应答 health.check：之前的进程级错误已恢复（v5 终审 P1-1）
	}
	state := HealthState{CheckedAt: clock()}
	if err != nil {
		state.Error = truncate(err.Error(), 300)
		if errors.Is(err, ErrMethodNotFound) {
			state.Error = "插件没有实现 health.check"
		}
	} else if rep, err = cleanHealthReport(rep); err != nil {
		state.Error = err.Error()
	} else {
		state.HealthReport = rep
	}

	p.guardMu.Lock()
	var deltas []ds.SourceHealth
	if state.Error == "" {
		deltas = p.health.deltas(p.manifest.Name, pid, live, rep.Upstreams)
	}
	p.health.last = &state
	p.guardMu.Unlock()
	for _, d := range deltas {
		ds.MergeSourceHealth(d)
	}
	return state, true
}

// LastHealth 返回最近一次检查结果（从未检查过时为零值）。
func (p *Process) LastHealth() HealthState {
	p.guardMu.Lock()
	defer p.guardMu.Unlock()
	if p.health.last == nil {
		return HealthState{}
	}
	return *p.health.last
}

// tryBorrowRunning 借出一个空闲且进程正在运行的 worker；没有时返回 nil（不等待、不启动进程）。
func (p *Process) tryBorrowRunning() *processWorker {
	p.idleMu.Lock()
	defer p.idleMu.Unlock()
	for i := len(p.idle) - 1; i >= 0; i-- {
		if w := p.idle[i]; w.cmd != nil {
			p.idle = slices.Delete(p.idle, i, i+1)
			return w
		}
	}
	return nil
}

func cleanHealthReport(r HealthReport) (HealthReport, error) {
	switch r.Status {
	case HealthOK, HealthDegraded, HealthDown, HealthNotConfigured:
	default:
		return HealthReport{}, errors.New("health.check 返回的状态 " + truncate(r.Status, 20) + " 不合法")
	}
	out := HealthReport{Status: r.Status, Message: truncate(strings.TrimSpace(r.Message), 500)}
	for _, u := range r.Unauthorized {
		if u = truncate(strings.TrimSpace(u), 100); u != "" && !slices.Contains(out.Unauthorized, u) && len(out.Unauthorized) < maxHealthUnauthorized {
			out.Unauthorized = append(out.Unauthorized, u)
		}
	}
	seen := map[string]bool{}
	for _, u := range r.Upstreams {
		host := cleanHost(u.Host)
		if host == "" || seen[host] || len(out.Upstreams) >= maxHealthUpstreams {
			continue
		}
		seen[host] = true
		u.Host = host
		u.Requests, u.Failures, u.Forbidden, u.RateLimited, u.LastMs = max(u.Requests, 0), max(u.Failures, 0), max(u.Forbidden, 0), max(u.RateLimited, 0), max(u.LastMs, 0)
		out.Upstreams = append(out.Upstreams, u)
	}
	return out, nil
}

// cleanHost 只保留主机名里常见的字符，避免插件把任意文本写进数据健康统计的主键。
func cleanHost(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 200 {
		s = s[:200]
	}
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', strings.ContainsRune(".-_:[]", r):
			return r
		}
		return -1
	}, s)
}

// deltas 按 PID 计算相对上次检查的增量；进程重启（PID 变化或计数回退）时把当前累计值当作增量。调用方持有 guardMu。
func (h *healthState) deltas(name string, pid int, live map[int]bool, ups []HealthUpstream) []ds.SourceHealth {
	if h.base == nil {
		h.base = map[int]map[string]HealthUpstream{}
	}
	for old := range h.base {
		if !live[old] {
			delete(h.base, old)
		}
	}
	prev := h.base[pid]
	cur := make(map[string]HealthUpstream, len(ups))
	var out []ds.SourceHealth
	for _, u := range ups {
		cur[u.Host] = u
		b := prev[u.Host]
		dReq, dFail, dForb := u.Requests-b.Requests, u.Failures-b.Failures, u.Forbidden-b.Forbidden
		if dReq < 0 || dFail < 0 || dForb < 0 {
			dReq, dFail, dForb = u.Requests, u.Failures, u.Forbidden
		}
		if dReq == 0 && dFail == 0 {
			continue
		}
		d := ds.SourceHealth{Host: "plugin:" + name + "/" + u.Host, Requests: dReq, Successes: max(dReq-dFail, 0), Failures: dFail, Forbidden: dForb,
			LastStatus: u.LastStatus, LastMs: u.LastMs}
		if u.LastAt != nil {
			d.LastAt = *u.LastAt
		}
		out = append(out, d)
	}
	if pid != 0 {
		h.base[pid] = cur
	}
	return out
}

// CheckAllHealth 并发检查全部协商为 v2 的插件。
func CheckAllHealth(ctx context.Context) {
	var wg sync.WaitGroup
	for _, p := range snapshotProcs() {
		wg.Go(func() { p.CheckHealth(ctx) })
	}
	wg.Wait()
}

// RunHealthChecks 每隔 every 检查一次，直到 ctx 结束（由 mt serve 的后台任务启动）。
func RunHealthChecks(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			CheckAllHealth(ctx)
		}
	}
}

var lastRefresh atomic.Int64

// RefreshHealthAsync 在后台补查一次（打开数据健康页时调用），不阻塞调用方；15 秒内重复调用只查一次。
func RefreshHealthAsync() {
	now := time.Now().UnixNano()
	last := lastRefresh.Load()
	if now-last < int64(healthRefreshMin) || !lastRefresh.CompareAndSwap(last, now) {
		return
	}
	go CheckAllHealth(context.Background())
}

// PluginHealth 是数据健康页需要的一个外部插件的状态。
type PluginHealth struct {
	Manifest plugin.Manifest
	Status   Status
	// MissingRequired 是清单里标了 required、但实例配置里还是空的字段（如没填的 API Key）。插件还没运行过、
	// 没来得及报 -32001 时，宿主靠它判断“没配置”。
	MissingRequired []string
}

// MissingRequired 返回清单里必填、但当前配置为空的字段名。
func (p *Process) MissingRequired() []string {
	cfg := p.Config()
	var out []string
	for _, f := range p.manifest.Config {
		if f.Required && strings.TrimSpace(cfg[f.Key]) == "" {
			out = append(out, f.Key)
		}
	}
	return out
}

// HealthSnapshot 返回全部已挂载外部插件的清单与状态（含协商结果、冷却与最近一次 health.check）。
func HealthSnapshot() []PluginHealth {
	procs := snapshotProcs()
	out := make([]PluginHealth, 0, len(procs))
	for _, p := range procs {
		out = append(out, PluginHealth{Manifest: p.manifest, Status: p.Status(), MissingRequired: p.MissingRequired()})
	}
	slices.SortFunc(out, func(a, b PluginHealth) int { return strings.Compare(a.Manifest.ID(), b.Manifest.ID()) })
	return out
}
