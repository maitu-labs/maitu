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
// market.duckdb 与 tick.duckdb 是两个独立的 DuckDB 实例，各自的上限要加起来算：两个库各 45%、合计 90%，
// 2GB 容器里只剩约 200MB 给 Go 和 SQLite（2026-12-19）。所以小内存容器（< 3GB，评审、预览容器）里盘口库只取 10%，
// 合计 55%；不低于 3GB 的容器（主实例 4GB）两个库仍各 45%，与原来一致——盘口库在主实例上有持续写入和整表清理，
// 没有实测依据不去动它。行情库不低于 45%：降到 40% 时，2GB 容器里两次多因子并发实测 DuckDB 报 Out of Memory。
// 有容器 CPU 限制时线程数跟随限制（向上取整）：每个线程都有自己的哈希表与排序缓冲，--cpus 1 的容器开 4 个线程只多占内存。
// MT_DUCKDB_MEMORY_LIMIT（如 2GB，两个库都用这个值）与 MT_DUCKDB_THREADS 可以直接指定。启动日志打印两个库最终的设置。

// SmallContainerMemory：容器内存限制低于它时按“小内存容器”收紧（盘口库份额、因子研究与多因子回测排队，见 job/compute_gate.go）。
const SmallContainerMemory = 3 << 30

// analyticalDB 区分两个 DuckDB 库：份额与下限不同。
type analyticalDB int

const (
	marketDB analyticalDB = iota // market.duckdb：全市场日线、财报、因子截面
	tickDB                       // tick.duckdb：Polymarket 盘口与现货快照
)

func (db analyticalDB) String() string {
	if db == tickDB {
		return "盘口库"
	}
	return "行情库"
}

const (
	// duckMarketMemoryPct 是容器内存限制里分给行情库的比例。
	duckMarketMemoryPct = 45
	// duckTickMemoryPct 是盘口库的比例；小内存容器里用 duckTickSmallMemoryPct。
	duckTickMemoryPct      = 45
	duckTickSmallMemoryPct = 10
	// duckMarketMinMB、duckTickMinMB 是按比例换算后的下限：行情库再小就跑不了全市场查询。
	duckMarketMinMB = 256
	duckTickMinMB   = 128
	// duckThreadsMaximum 是按 CPU 限制换算出的线程数上限。
	duckThreadsMaximum = 64
)

// memoryShare 返回这个库在给定容器内存限制下的份额（百分比）与下限（MB）。
func (db analyticalDB) memoryShare(containerLimit int64) (int, int64) {
	if db == tickDB {
		if containerLimit < SmallContainerMemory {
			return duckTickSmallMemoryPct, duckTickMinMB
		}
		return duckTickMemoryPct, duckTickMinMB
	}
	return duckMarketMemoryPct, duckMarketMinMB
}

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
func duckDSNOptions(db analyticalDB) url.Values {
	opts := url.Values{}
	if limit := duckMemoryLimit(db); limit != "" {
		opts.Set("memory_limit", limit)
	}
	if threads := duckThreads(); threads > 0 {
		opts.Set("threads", strconv.Itoa(threads))
	}
	return opts
}

// duckMemoryLimit 返回要设置的 DuckDB memory_limit（空串表示沿用 DuckDB 默认）。
func duckMemoryLimit(db analyticalDB) string {
	if v := strings.TrimSpace(os.Getenv("MT_DUCKDB_MEMORY_LIMIT")); v != "" {
		return v
	}
	if limit := ContainerMemoryLimit(); limit > 0 {
		pct, floorMB := db.memoryShare(limit)
		return memoryLimitFor(limit, pct, floorMB)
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

// memoryLimitFor 把容器内存限制按 pct 换算成 DuckDB 的 memory_limit（MB，不低于 floorMB）。
func memoryLimitFor(limit int64, pct int, floorMB int64) string {
	mb := limit * int64(pct) / 100 / (1 << 20)
	return fmt.Sprintf("%dMB", max(mb, floorMB))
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
