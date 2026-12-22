package datasource

import (
	"context"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

// SourceHealth 是某个上游主机的请求统计。进程内快照（SourceHealthSnapshot）只覆盖本进程；
// 持久化到 mt.db 的 source_health 表的是跨进程、跨重启累加的总量（见 DrainSourceHealth）。
type SourceHealth struct {
	Host       string    `json:"host"`
	Requests   int64     `json:"requests"`
	Successes  int64     `json:"successes"`
	Failures   int64     `json:"failures"`
	Forbidden  int64     `json:"forbidden"`
	NotImpl    int64     `json:"notImplemented"`
	LastStatus int       `json:"lastStatus"`
	LastMs     int64     `json:"lastMs"`
	LastAt     time.Time `json:"lastAt"`
}

// Merge 把增量 d 累加到 h：计数相加，最近一次状态取时间更晚的一方。
func (h SourceHealth) Merge(d SourceHealth) SourceHealth {
	if h.Host == "" {
		h.Host = d.Host
	}
	h.Requests += d.Requests
	h.Successes += d.Successes
	h.Failures += d.Failures
	h.Forbidden += d.Forbidden
	h.NotImpl += d.NotImpl
	if !d.LastAt.Before(h.LastAt) {
		h.LastStatus, h.LastMs, h.LastAt = d.LastStatus, d.LastMs, d.LastAt
	}
	return h
}

// Healthy 按最近一次请求判断：2xx 视为健康，0（网络错误）与其他状态码视为异常。
func (h SourceHealth) Healthy() bool { return h.LastStatus >= 200 && h.LastStatus < 300 }

var sourceHealth = struct {
	sync.Mutex
	items   map[string]SourceHealth // 本进程累计
	pending map[string]SourceHealth // 尚未写库的增量（由后台定时任务 Drain 后写入 source_health）
}{items: map[string]SourceHealth{}, pending: map[string]SourceHealth{}}

// SourceHealthHost 把 URL 归一为主机名（含端口）；不是 URL 的标识（如 "tdx"、"tdx-mac"）原样返回。
func SourceHealthHost(rawURL string) string {
	if parsed, err := url.Parse(rawURL); err == nil && parsed.Host != "" {
		return parsed.Host
	}
	return rawURL
}

func RecordSourceHealth(rawURL string, status int, elapsed time.Duration, failed bool) {
	host := SourceHealthHost(rawURL)
	d := SourceHealth{Host: host, Requests: 1, LastStatus: status, LastMs: elapsed.Milliseconds(), LastAt: time.Now()}
	if !failed && status >= 200 && status < 300 {
		d.Successes = 1
	} else {
		d.Failures = 1
	}
	if status == 403 {
		d.Forbidden = 1
	}
	if status == 501 {
		d.NotImpl = 1
	}
	sourceHealth.Lock()
	defer sourceHealth.Unlock()
	sourceHealth.items[host] = sourceHealth.items[host].Merge(d)
	sourceHealth.pending[host] = sourceHealth.pending[host].Merge(d)
}

// RecordSourceEmpty 把该主机最近一次已按 200 记为成功的请求改记为失败：用于 HTTP 成功、但响应解析出 0 条有效数据
// （例如键格式变化导致一个都没匹配上）的情况，避免数据健康中心把它显示为 100% 成功。请求数不变。
func RecordSourceEmpty(rawURL string) {
	host := SourceHealthHost(rawURL)
	d := SourceHealth{Host: host, Successes: -1, Failures: 1, LastAt: time.Now()}
	sourceHealth.Lock()
	defer sourceHealth.Unlock()
	item := sourceHealth.items[host]
	d.LastStatus, d.LastMs = item.LastStatus, item.LastMs
	sourceHealth.items[host] = item.Merge(d)
	sourceHealth.pending[host] = sourceHealth.pending[host].Merge(d)
}

// MergeSourceHealth 并入一段调用方已经算好的增量（如外部插件 health.check 上报的上游统计，主机名前缀 plugin:<插件名>/），
// 和 RecordSourceHealth 一样进入本进程累计与待写库队列。LastAt 为零时取当前时间。
func MergeSourceHealth(d SourceHealth) {
	if d.Host == "" {
		return
	}
	if d.LastAt.IsZero() {
		d.LastAt = time.Now()
	}
	sourceHealth.Lock()
	defer sourceHealth.Unlock()
	sourceHealth.items[d.Host] = sourceHealth.items[d.Host].Merge(d)
	sourceHealth.pending[d.Host] = sourceHealth.pending[d.Host].Merge(d)
}

func sortedHealth(m map[string]SourceHealth) []SourceHealth {
	out := make([]SourceHealth, 0, len(m))
	for _, item := range m {
		out = append(out, item)
	}
	slices.SortFunc(out, func(a, b SourceHealth) int { return strings.Compare(a.Host, b.Host) })
	return out
}

// SourceHealthSnapshot 返回本进程启动以来的累计统计（不含其他进程与历史）。
func SourceHealthSnapshot() []SourceHealth {
	sourceHealth.Lock()
	defer sourceHealth.Unlock()
	return sortedHealth(sourceHealth.items)
}

// DrainSourceHealth 取出并清空尚未写库的增量；写库失败时调用方应 RestoreSourceHealth 放回。
func DrainSourceHealth() []SourceHealth {
	sourceHealth.Lock()
	defer sourceHealth.Unlock()
	if len(sourceHealth.pending) == 0 {
		return nil
	}
	out := sortedHealth(sourceHealth.pending)
	sourceHealth.pending = map[string]SourceHealth{}
	return out
}

// RestoreSourceHealth 把写库失败的增量放回待写队列（与期间新产生的增量合并），下次再写。
func RestoreSourceHealth(deltas []SourceHealth) {
	sourceHealth.Lock()
	defer sourceHealth.Unlock()
	for _, d := range deltas {
		sourceHealth.pending[d.Host] = d.Merge(sourceHealth.pending[d.Host])
	}
}

// TDXHealthHost 是通达信行情协议（TCP 7709：个股日线、证券清单、指数日线）在健康统计里的主机名。
// 板块（tdx-mac）与盘中监控（tdx-quote）各自单独记录。
const TDXHealthHost = "tdx"

// TDXMaxIdleReuse：闲置超过这么久的连接不再复用，直接新建。
// 实测（2026-12-22，56 台内置主站）：绝大多数主站在连接空闲 60–70 秒后主动断开；而 gotdx 对 2 分钟内用过的连接
// 不发心跳，发现不了。每天 17:30 极速同步拉完自选约 93 秒后才取证券清单，正好拿到已被断开的连接，首次必报 EOF。
const TDXMaxIdleReuse = 30 * time.Second

// RecordTCPHealth 记录一次非 HTTP 上游调用（如通达信 TCP）：成功记 200、失败记 0（网络错误）；
// 调用方取消（ctx 已结束）不计入，避免关停或用户中断把上游记成不健康。
func RecordTCPHealth(ctx context.Context, host string, started time.Time, err error) {
	if err != nil && ctx.Err() != nil {
		return
	}
	if err != nil {
		RecordSourceHealth(host, 0, time.Since(started), true)
		return
	}
	RecordSourceHealth(host, 200, time.Since(started), false)
}
