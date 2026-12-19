package store

import (
	"os"
	"testing"
)

func TestDuckMemoryLimitFromCgroup(t *testing.T) {
	for raw, want := range map[string]int64{"max\n": 0, "": 0, "4294967296\n": 4 << 30, "9223372036854771712": 0, "abc": 0} {
		if got := parseCgroupMemoryLimit(raw); got != want {
			t.Fatalf("%q → %d, want %d", raw, got, want)
		}
	}
	if got := memoryLimitFor(4<<30, duckMarketMemoryPct); got != "1843MB" {
		t.Fatalf("4GB container, market: %s", got)
	}
	if got := memoryLimitFor(2<<30, duckTickMemoryPct); got != "204MB" {
		t.Fatalf("2GB container, tick: %s", got)
	}
	if got := memoryLimitFor(128<<20, duckMarketMemoryPct); got != "128MB" {
		t.Fatalf("floor: %s", got)
	}
	t.Setenv("MT_DUCKDB_MEMORY_LIMIT", "2GB")
	if got := duckMemoryLimit(duckTickMemoryPct); got != "2GB" {
		t.Fatalf("env override: %s", got)
	}
}

// 两个 DuckDB 库的份额加起来要给 Go 与 SQLite 留出四成以上：原来各 45%，2GB 容器里只剩约 200MB。
// 行情库不低于原来的 45%：降到 40% 时，两次多因子并发实测 DuckDB 报 Out of Memory。
func TestDuckMemorySharesLeaveRoomForGo(t *testing.T) {
	if total := duckMarketMemoryPct + duckTickMemoryPct; total > 60 {
		t.Fatalf("market + tick = %d%%, want ≤ 60%%", total)
	}
	if duckMarketMemoryPct < 45 {
		t.Fatalf("market share %d%% < 45%%", duckMarketMemoryPct)
	}
}

func TestCPULimitThreads(t *testing.T) {
	for _, c := range []struct {
		quota, period string
		want          int
	}{
		{"100000", "100000", 1}, {"150000", "100000", 2}, {"400000\n", "100000\n", 4}, {"50000", "100000", 1},
		{"max", "100000", 0}, {"-1", "100000", 0}, {"abc", "100000", 0}, {"100000", "0", 0},
		{"100000000", "1000", 64},
	} {
		if got := cpuLimitThreads(c.quota, c.period); got != c.want {
			t.Fatalf("%q/%q → %d, want %d", c.quota, c.period, got, c.want)
		}
	}
}

// fakeCgroup 让 duckDSNOptions 读到指定的 cgroup 文件内容（没列出的文件当作不存在）。
func fakeCgroup(t *testing.T, files map[string]string) {
	t.Helper()
	prev := readCgroupFile
	readCgroupFile = func(path string) ([]byte, error) {
		if v, ok := files[path]; ok {
			return []byte(v), nil
		}
		return nil, os.ErrNotExist
	}
	t.Cleanup(func() { readCgroupFile = prev })
}

func TestDuckDSNOptionsFollowContainerLimits(t *testing.T) {
	t.Setenv("MT_DUCKDB_MEMORY_LIMIT", "")
	t.Setenv("MT_DUCKDB_THREADS", "")
	// docker run --memory 2g --cpus 1（cgroup v2）
	fakeCgroup(t, map[string]string{cgroupLimitFiles[0]: "2147483648\n", cgroupCPUMax: "100000 100000\n"})
	market, tick := duckDSNOptions(duckMarketMemoryPct), duckDSNOptions(duckTickMemoryPct)
	if market.Get("memory_limit") != "921MB" || tick.Get("memory_limit") != "204MB" {
		t.Fatalf("memory_limit: market %q, tick %q", market.Get("memory_limit"), tick.Get("memory_limit"))
	}
	if market.Get("threads") != "1" || tick.Get("threads") != "1" {
		t.Fatalf("threads: market %q, tick %q", market.Get("threads"), tick.Get("threads"))
	}
	if got := market.Encode(); got != "memory_limit=921MB&threads=1" {
		t.Fatalf("encoded DSN options: %s", got)
	}

	// 不限内存、不限 CPU（测试机主实例没有 --cpus）：什么都不加，沿用 DuckDB 默认。
	fakeCgroup(t, map[string]string{cgroupLimitFiles[0]: "max\n", cgroupCPUMax: "max 100000\n"})
	if opts := duckDSNOptions(duckMarketMemoryPct); len(opts) != 0 {
		t.Fatalf("no limits: %v", opts)
	}

	// cgroup v1
	fakeCgroup(t, map[string]string{cgroupLimitFiles[1]: "4294967296", cgroupCPUQuotaV1: "200000\n", cgroupCPUPeriodV1: "100000\n"})
	if opts := duckDSNOptions(duckMarketMemoryPct); opts.Get("memory_limit") != "1843MB" || opts.Get("threads") != "2" {
		t.Fatalf("cgroup v1: %v", opts)
	}

	// 环境变量优先
	t.Setenv("MT_DUCKDB_MEMORY_LIMIT", "1GB")
	t.Setenv("MT_DUCKDB_THREADS", "3")
	if opts := duckDSNOptions(duckTickMemoryPct); opts.Get("memory_limit") != "1GB" || opts.Get("threads") != "3" {
		t.Fatalf("env override: %v", opts)
	}
	t.Setenv("MT_DUCKDB_THREADS", "0")
	if got := duckThreads(); got != 0 {
		t.Fatalf("invalid MT_DUCKDB_THREADS should fall back to default, got %d", got)
	}
}

func TestContainerMemoryLimit(t *testing.T) {
	fakeCgroup(t, map[string]string{cgroupLimitFiles[0]: "2147483648\n"})
	if got := ContainerMemoryLimit(); got != 2<<30 {
		t.Fatalf("cgroup v2: %d", got)
	}
	fakeCgroup(t, map[string]string{cgroupLimitFiles[0]: "max\n"})
	if got := ContainerMemoryLimit(); got != 0 {
		t.Fatalf("unlimited: %d", got)
	}
	fakeCgroup(t, map[string]string{})
	if got := ContainerMemoryLimit(); got != 0 {
		t.Fatalf("no cgroup files: %d", got)
	}
}
