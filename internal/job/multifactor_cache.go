package job

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"sync"

	"market-thermometer/internal/backtest"
)

// 同一组参数、同一份数据的多因子回测只算一次：再点直接拿上次的结果，不排队也不重算。
//
// 能不能复用按下面这些判断，和选股条件回测（web.sbtID）、预设回测摘要用的是同一套版本号，任何一项变了都重算：
//   - 参数：校验并补齐默认值之后的整个方案；
//   - 口径：PresetBacktestVersion（选股、撮合、成本或取数口径改了就加 1）；
//   - 行情库：store.ScreenerBacktestVersion。日线、估值、财报、分红、除权修正（RepairBars 改 mult）、导入快照，
//     任何一次写入都会让它变，里面还带着沪深300 全收益序列的条数和最近抓取时间；
//   - 交易日历：store.HS300CalendarRevision（清理非交易日），加上这次区间内实际用到的交易日和对照点位的摘要——
//     结束日留空时每多一个交易日、全市场日线够数的那一天往后挪，结果都会变；
//   - 清单：股票名单与退市日、简称（ST）、主行业（store.MultiFactorStaticVersion）。
//
// 筛选条件里用到当前行业 / 板块成分、自选或名称关键字的方案不存：这些名单没有版本号。
// 有同步、补录任务在写库时不存也不取；算完发现数据变了重算一遍，又变了就只返回、不存（见 computeMultiFactor）。
// 结果只放在内存里，重启后重算一次。

const (
	mfResultKeep     = 16       // 最多留几份结果
	mfResultMaxBytes = 32 << 20 // 合计上限：260 期 × 50 只的周频结果一份约 3MB
)

// mfResultCache 按键保存序列化后的回测结果；取用时重新解出一份，调用方怎么改都不影响下一次。
type mfResultCache struct {
	mu     sync.Mutex
	items  map[string][]byte
	order  []string // 最近用过的排在后面
	bytes  int
	hits   int // 命中次数（测试用）
	misses int
	// flights：正在算的键 → 算完时关闭的信号。同一组参数同时来几个请求时只有第一个去算
	flights  map[string]chan struct{}
	computed func() // 每算完一遍调用一次（测试用）
}

// join 登记一次计算。这个键已经有人在算时返回它的结束信号，leader 为 false。
func (c *mfResultCache) join(key string) (done <-chan struct{}, leader bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if ch, ok := c.flights[key]; ok {
		return ch, false
	}
	if c.flights == nil {
		c.flights = map[string]chan struct{}{}
	}
	c.flights[key] = make(chan struct{})
	return c.flights[key], true
}

// leave 结束 join 登记的计算，放行等着的请求。
func (c *mfResultCache) leave(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	close(c.flights[key])
	delete(c.flights, key)
}

func (c *mfResultCache) get(key string) (backtest.MultiFactorResult, bool) {
	c.mu.Lock()
	raw, ok := c.items[key]
	if ok {
		c.hits++
		c.order = append(slices.DeleteFunc(c.order, func(k string) bool { return k == key }), key)
	} else {
		c.misses++
	}
	c.mu.Unlock()
	var out backtest.MultiFactorResult
	if !ok || json.Unmarshal(raw, &out) != nil {
		return backtest.MultiFactorResult{}, false
	}
	return out, true
}

func (c *mfResultCache) put(key string, res backtest.MultiFactorResult) {
	raw, err := json.Marshal(res)
	if err != nil || len(raw) > mfResultMaxBytes/2 { // 含 NaN 等无法序列化的结果不存
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.items == nil {
		c.items = map[string][]byte{}
	}
	if old, ok := c.items[key]; ok {
		c.bytes -= len(old)
		c.order = slices.DeleteFunc(c.order, func(k string) bool { return k == key })
	}
	c.items[key], c.bytes = raw, c.bytes+len(raw)
	c.order = append(c.order, key)
	for len(c.order) > mfResultKeep || c.bytes > mfResultMaxBytes {
		oldest := c.order[0]
		c.bytes -= len(c.items[oldest])
		delete(c.items, oldest)
		c.order = c.order[1:]
	}
}

type freshMultiFactorKey struct{}

// WithFreshMultiFactor 让这次多因子回测不用存下来的结果、重新算一遍（选股页的“重新计算”）。
func WithFreshMultiFactor(ctx context.Context) context.Context {
	return context.WithValue(ctx, freshMultiFactorKey{}, true)
}

// multiFactorResultKey 返回这次回测所用数据的键（读不出版本时为空），以及结果能不能按它存取。
// 不能存取的三种情况：方案依赖没有版本号的名单；有同步、补录这类任务正在写库（写到一半的数据算出来的结果不留，
// 也不拿留着的结果去顶替）；上一次行情写入后版本号没能加上（库已经变了而键没变，等下一次成功加上再恢复）。
// 键本身照常返回，用来核对算的前后数据有没有变。spec 须已通过 Validate。
func (r *Runner) multiFactorResultKey(ctx context.Context, spec backtest.MultiFactorSpec) (key string, cacheable bool) {
	if r.store == nil {
		return "", false
	}
	key = r.multiFactorDataKey(ctx, spec)
	r.mu.Lock()
	writing := r.cur != nil && r.cur.State == "running"
	r.mu.Unlock()
	return key, key != "" && !writing && !r.store.AnalyticsVersionLost() && !(spec.Screen != nil && spec.Screen.UsesCurrentState())
}

func (r *Runner) multiFactorDataKey(ctx context.Context, spec backtest.MultiFactorSpec) string {
	version, err := r.store.ScreenerBacktestVersion(ctx)
	if err != nil {
		return ""
	}
	revision, err := r.store.HS300CalendarRevision(ctx)
	if err != nil {
		return ""
	}
	static, err := r.store.MultiFactorStaticVersion(ctx)
	if err != nil {
		return ""
	}
	cal, bench, err := r.multiFactorBacktestCalendar(ctx, spec)
	if err != nil {
		return "" // 缺对照数据等：照常去算，由那边报出原因
	}
	days := sha256.New()
	for _, d := range cal {
		if d >= spec.From && (spec.To == "" || d <= spec.To) {
			fmt.Fprintf(days, "%s %x\n", d, math.Float64bits(bench[d]))
		}
	}
	raw, err := json.Marshal(struct {
		Spec             backtest.MultiFactorSpec
		Version          int
		DataVersion      string
		CalendarRevision int64
		Calendar         string
		Static           string
	}{spec, PresetBacktestVersion, version, revision, hex.EncodeToString(days.Sum(nil)[:12]), static})
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:16])
}
