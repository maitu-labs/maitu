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
	if got := memoryLimitFor(4<<30, duckMarketMemoryPct, duckMarketMinMB); got != "1843MB" {
		t.Fatalf("4GB container, market: %s", got)
	}
	if got := memoryLimitFor(2<<30, duckTickSmallMemoryPct, duckTickMinMB); got != "204MB" {
		t.Fatalf("2GB container, tick: %s", got)
	}
	// 下限：行情库 256MB（再小跑不了全市场查询），盘口库 128MB。
	if got := memoryLimitFor(256<<20, duckMarketMemoryPct, duckMarketMinMB); got != "256MB" {
		t.Fatalf("market floor: %s", got)
	}
	if got := memoryLimitFor(256<<20, duckTickSmallMemoryPct, duckTickMinMB); got != "128MB" {
		t.Fatalf("tick floor: %s", got)
	}
	t.Setenv("MT_DUCKDB_MEMORY_LIMIT", "2GB")
	if got := duckMemoryLimit(tickDB); got != "2GB" {
		t.Fatalf("env override: %s", got)
	}
}

// 份额：不低于 3GB 的容器（主实例 4GB）两个库都是原来的 45%，与合入前完全一致；
// 小内存容器（< 3GB）里盘口库收紧到 10%，两个库合计不超过 60%，给 Go 与 SQLite 留出四成以上
// （原来各 45%、合计 90%，2GB 容器里只剩约 200MB）。行情库任何时候都不低于 45%：降到 40% 时两次多因子并发实测报 Out of Memory。
func TestDuckMemorySharesByContainerSize(t *testing.T) {
	for _, limit := range []int64{3 << 30, 4 << 30, 16 << 30} {
		market, _ := marketDB.memoryShare(limit)
		tick, _ := tickDB.memoryShare(limit)
		if market != 45 || tick != 45 {
			t.Fatalf("%dGB container: market %d%%, tick %d%%, want both 45%% (unchanged)", limit>>30, market, tick)
		}
	}
	for _, limit := range []int64{1 << 30, 2 << 30, 3<<30 - 1} {
		market, _ := marketDB.memoryShare(limit)
		tick, _ := tickDB.memoryShare(limit)
		if market+tick > 60 || market < 45 {
			t.Fatalf("small container %d bytes: market %d%% + tick %d%%", limit, market, tick)
		}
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
	market, tick := duckDSNOptions(marketDB), duckDSNOptions(tickDB)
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
	if opts := duckDSNOptions(marketDB); len(opts) != 0 {
		t.Fatalf("no limits: %v", opts)
	}

	// 主实例：--memory 4g、不限 CPU。两个库都是 1843MB、不设线程数，与合入前完全一致。
	fakeCgroup(t, map[string]string{cgroupLimitFiles[0]: "4294967296\n", cgroupCPUMax: "max 100000\n"})
	if m, k := duckDSNOptions(marketDB), duckDSNOptions(tickDB); m.Encode() != "memory_limit=1843MB" || k.Encode() != "memory_limit=1843MB" {
		t.Fatalf("4GB main instance: market %q, tick %q", m.Encode(), k.Encode())
	}

	// cgroup v1
	fakeCgroup(t, map[string]string{cgroupLimitFiles[1]: "4294967296", cgroupCPUQuotaV1: "200000\n", cgroupCPUPeriodV1: "100000\n"})
	if opts := duckDSNOptions(marketDB); opts.Get("memory_limit") != "1843MB" || opts.Get("threads") != "2" {
		t.Fatalf("cgroup v1: %v", opts)
	}

	// 环境变量优先
	t.Setenv("MT_DUCKDB_MEMORY_LIMIT", "1GB")
	t.Setenv("MT_DUCKDB_THREADS", "3")
	if opts := duckDSNOptions(tickDB); opts.Get("memory_limit") != "1GB" || opts.Get("threads") != "3" {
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
