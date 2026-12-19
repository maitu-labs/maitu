package store

import (
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
)

// DuckDB 默认按“本机总内存的 80%”设内存上限、按本机核数开线程，看不到容器的内存与 CPU 限制：测试机 23GB 内存、容器限 4GB 时，
// 因子研究（11 年全市场日线的窗口计算）实测把容器顶到 4GB 被系统杀掉（2026-12-11）。
// 有容器内存限制时按比例给 DuckDB 设上限（其余留给 Go 进程与 SQLite），超出时 DuckDB 落盘到临时目录而不是撑爆容器。
// market.duckdb 与 tick.duckdb 是两个独立的 DuckDB 实例，各自的上限要加起来算：原来各给 45%、合计 90%，
// 2GB 容器里只剩 200MB 给 Go 和 SQLite（2026-12-19）。现在行情库仍是 45%（再低时两次多因子并发实测会报 Out of Memory，多因子另有排队，
// 见 job.multiFactorSlots），盘口库（Polymarket 盘口，平时很小）降到 10%，合计 55%。
// 有容器 CPU 限制时线程数跟随限制（向上取整）：每个线程都有自己的哈希表与排序缓冲，--cpus 1 的容器开 4 个线程只多占内存。
// MT_DUCKDB_MEMORY_LIMIT（如 2GB，两个库都用这个值）与 MT_DUCKDB_THREADS 可以直接指定。

const (
	// duckMarketMemoryPct、duckTickMemoryPct 是容器内存限制里分给行情库、盘口库的比例。
	duckMarketMemoryPct = 45
	duckTickMemoryPct   = 10
	// duckThreadsMaximum 是按 CPU 限制换算出的线程数上限。
	duckThreadsMaximum = 64
)

// cgroupLimitFiles：cgroup v2 与 v1 的内存限制文件。
var cgroupLimitFiles = []string{"/sys/fs/cgroup/memory.max", "/sys/fs/cgroup/memory/memory.limit_in_bytes"}

// CPU 限制文件：cgroup v2 的 cpu.max（"配额 周期" 或 "max 周期"），以及 v1 的配额、周期两个文件。
var (
	cgroupCPUMax      = "/sys/fs/cgroup/cpu.max"
	cgroupCPUQuotaV1  = "/sys/fs/cgroup/cpu/cpu.cfs_quota_us"
	cgroupCPUPeriodV1 = "/sys/fs/cgroup/cpu/cpu.cfs_period_us"
	readCgroupFile    = os.ReadFile
)

// duckDSNOptions 返回打开 DuckDB 文件时附加的配置（memory_limit、threads）；没有容器限制也没设环境变量时为空。
func duckDSNOptions(memPct int) url.Values {
	opts := url.Values{}
	if limit := duckMemoryLimit(memPct); limit != "" {
		opts.Set("memory_limit", limit)
	}
	if threads := duckThreads(); threads > 0 {
		opts.Set("threads", strconv.Itoa(threads))
	}
	return opts
}

// duckMemoryLimit 返回要设置的 DuckDB memory_limit（空串表示沿用 DuckDB 默认）。
func duckMemoryLimit(pct int) string {
	if v := strings.TrimSpace(os.Getenv("MT_DUCKDB_MEMORY_LIMIT")); v != "" {
		return v
	}
	if limit := ContainerMemoryLimit(); limit > 0 {
		return memoryLimitFor(limit, pct)
	}
	return ""
}

// ContainerMemoryLimit 返回容器（cgroup v2 / v1）的内存限制字节数；不限或读不到时返回 0。
func ContainerMemoryLimit() int64 {
	for _, path := range cgroupLimitFiles {
		if raw, err := readCgroupFile(path); err == nil {
			if limit := parseCgroupMemoryLimit(string(raw)); limit > 0 {
				return limit
			}
		}
	}
	return 0
}

// parseCgroupMemoryLimit 解析 cgroup 内存限制（字节）；"max" 或大得离谱（v1 不限时约 2^63）返回 0。
func parseCgroupMemoryLimit(raw string) int64 {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "max" {
		return 0
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n <= 0 || n >= 1<<50 {
		return 0
	}
	return n
}

// memoryLimitFor 把容器内存限制按 pct 换算成 DuckDB 的 memory_limit（MB，至少 128MB）。
func memoryLimitFor(limit int64, pct int) string {
	mb := limit * int64(pct) / 100 / (1 << 20)
	return fmt.Sprintf("%dMB", max(mb, 128))
}

// duckThreads 返回 DuckDB 线程数：MT_DUCKDB_THREADS 优先，其次是容器 CPU 限制（向上取整）；都没有时返回 0（沿用默认）。
func duckThreads() int {
	if v := strings.TrimSpace(os.Getenv("MT_DUCKDB_THREADS")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return min(n, duckThreadsMaximum)
		}
		return 0
	}
	if raw, err := readCgroupFile(cgroupCPUMax); err == nil {
		fields := strings.Fields(string(raw))
		if len(fields) == 2 {
			return cpuLimitThreads(fields[0], fields[1])
		}
		return 0
	}
	quota, qerr := readCgroupFile(cgroupCPUQuotaV1)
	period, perr := readCgroupFile(cgroupCPUPeriodV1)
	if qerr != nil || perr != nil {
		return 0
	}
	return cpuLimitThreads(string(quota), string(period))
}

// cpuLimitThreads 把 CPU 配额 / 周期换算成线程数（向上取整，至少 1）；不限（"max"、-1）或无法解析时返回 0。
func cpuLimitThreads(quota, period string) int {
	q, qerr := strconv.ParseInt(strings.TrimSpace(quota), 10, 64)
	p, perr := strconv.ParseInt(strings.TrimSpace(period), 10, 64)
	if qerr != nil || perr != nil || q <= 0 || p <= 0 {
		return 0
	}
	return int(min((q+p-1)/p, int64(duckThreadsMaximum)))
}
