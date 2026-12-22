package job

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"market-thermometer/internal/config"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/store"
)

// CryptoSyncer 定时把加密货币 K 线同步进本地库（7×24，独立于 A 股的每日调度与任务队列）。
// 首次按 history 配置回填，之后每次从本地最后一根往回重拉 2 根（覆盖可能的修正）。
type CryptoSyncer struct {
	store       *store.Store
	sources     []ds.KlineSource
	symbols     []string
	history     map[string]int    // 周期 → 首次回填天数
	perp        config.CryptoPerp // X2 永续配置（默认关闭）
	perpSources []ds.KlineSource  // 永续数据源，独立于现货源列表
	primary     string            // X3 默认交易所（auto/okx/binance）
	every       time.Duration
	now         func() time.Time
	logf        func(string, ...any)
	mu          sync.Mutex
	everyChg    chan struct{} // Reconfigure 修改 every 时关闭并重建，通知 Run 重置 Ticker
	running     bool
	lastRun     time.Time
	lastLog     []string
	lastErrs    int
	// unlisted 记“某个交易所没有这个交易对”（K 线接口回 HTTP 400，如币安 -1121 Invalid symbol）到何时为止：
	// 期间同步跳过这一对，不再每 15 分钟每个周期白打一次（主实例币安现货失败率因此一度 14.5%）。
	unlisted map[string]time.Time

	lifeCtx        context.Context // 服务生命周期 ctx（回填任务随服务退出停止）
	backfillMu     sync.Mutex
	backfillCancel context.CancelFunc
	backfillWG     sync.WaitGroup // 跟踪回填 goroutine：退出/测试清理时先取消再等待，最后才关库
	backfillGap    time.Duration  // 页间间隔（RO4：测试注入，零值按 200ms，不再用包级变量）
	backfillState  BackfillStatus
}

// DefaultCryptoHistory 是各周期首次回填的天数（1d 约 8 年，1h 2 年，15m 半年）。
var DefaultCryptoHistory = map[string]int{"1d": 3000, "1h": 730, "15m": 180}

func NewCryptoSyncer(st *store.Store, sources []ds.KlineSource, symbols []string, history map[string]int, every time.Duration) *CryptoSyncer {
	if len(history) == 0 {
		history = DefaultCryptoHistory
	}
	if every <= 0 {
		every = 15 * time.Minute
	}
	if st != nil {
		st.SetCryptoSourceOrder(klineSourceNames(sources))
	}
	return &CryptoSyncer{store: st, sources: sources, symbols: symbols, history: history, every: every, now: time.Now, logf: log.Printf}
}

func klineSourceNames(sources []ds.KlineSource) []string {
	names := make([]string, 0, len(sources))
	for _, source := range sources {
		if source != nil {
			names = append(names, source.Name())
		}
	}
	return names
}

// Configured 表示是否配置了数据源与品种。
func (c *CryptoSyncer) Configured() bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.sources) > 0 && len(c.symbols) > 0
}

// Symbols 返回配置的品种。
func (c *CryptoSyncer) Symbols() []string {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.symbols...)
}

func (c *CryptoSyncer) Venues() []string {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return klineSourceNames(c.sources)
}

// Reconfigure 热更新加密行情数据源、品种与周期配置（无需重启进程）。
func (c *CryptoSyncer) Reconfigure(sources []ds.KlineSource, symbols []string, history map[string]int, every time.Duration) {
	if c == nil {
		return
	}
	if len(history) == 0 {
		history = DefaultCryptoHistory
	}
	if every <= 0 {
		every = 15 * time.Minute
	}
	c.mu.Lock()
	c.sources = sources
	c.symbols = append([]string(nil), symbols...)
	c.history = history
	if c.every != every {
		c.every = every
		if c.everyChg != nil {
			close(c.everyChg)
			c.everyChg = nil
		}
	}
	c.mu.Unlock()
	if c.store != nil {
		c.store.SetCryptoSourceOrder(klineSourceNames(sources))
	}
}

// SetPrimary 热更新 X3 默认交易所（auto/okx/binance）；空值按 auto。
func (c *CryptoSyncer) SetPrimary(primary string) {
	if c == nil {
		return
	}
	if primary == "" {
		primary = "auto"
	}
	c.mu.Lock()
	c.primary = primary
	c.mu.Unlock()
}

// Primary 返回当前默认交易所；未设置按 auto。
func (c *CryptoSyncer) Primary() string {
	if c == nil {
		return "auto"
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.primary == "" {
		return "auto"
	}
	return c.primary
}

// Intervals 返回同步的周期（按时长升序）。
func (c *CryptoSyncer) Intervals() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return cryptoIntervals(c.history)
}

func cryptoIntervals(history map[string]int) []string {
	var out []string
	for iv := range history {
		if _, ok := ds.KlineIntervals[iv]; ok {
			out = append(out, iv)
		}
	}
	sort.Slice(out, func(i, j int) bool { return ds.KlineIntervals[out[i]] < ds.KlineIntervals[out[j]] })
	return out
}

// Run 立即同步一次，之后按间隔循环，直到 ctx 结束。
func (c *CryptoSyncer) Run(ctx context.Context) {
	every, changed := c.loopState()
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		if err := c.SyncOnce(ctx); err != nil && !errors.Is(err, errBusySync) {
			c.logf("加密行情同步：%v", err)
		}
	wait:
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				break wait
			case <-changed:
				every, changed = c.loopState()
				t.Reset(every) // Reconfigure 修改周期后立即生效
			}
		}
	}
}

// loopState 在锁内返回当前同步周期与周期变更信号（懒创建）。
func (c *CryptoSyncer) loopState() (time.Duration, <-chan struct{}) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.everyChg == nil {
		c.everyChg = make(chan struct{})
	}
	return c.every, c.everyChg
}

var errBusySync = errors.New("加密行情同步正在进行")

// SyncOnce 同步全部品种与周期；已在同步时返回 errBusySync。
func (c *CryptoSyncer) SyncOnce(ctx context.Context) error {
	c.mu.Lock()
	if c.running {
		c.mu.Unlock()
		return errBusySync
	}
	c.running = true
	sources, symbols, history := c.sources, c.symbols, c.history
	perp, perpSrcs := c.perp, c.perpSources
	c.mu.Unlock()
	var lines []string
	errs := 0
	logf := func(f string, a ...any) {
		lines = append(lines, c.now().Format("15:04:05 ")+fmt.Sprintf(f, a...))
	}
	defer func() {
		c.mu.Lock()
		c.running, c.lastRun, c.lastLog, c.lastErrs = false, c.now(), lines, errs
		c.mu.Unlock()
	}()
	intervals := cryptoIntervals(history)
	for _, sym := range symbols {
		for _, iv := range intervals {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			n, src, err := c.syncOne(ctx, sym, iv, history[iv], sources)
			if err != nil {
				errs++
				logf("✗ %s %s：%v", sym, iv, err)
				continue
			}
			if n > 0 {
				logf("✓ %s %s：%d 根（%s）", sym, iv, n, src)
			}
		}
	}
	if perp.Enabled {
		errs += c.syncPerp(ctx, perpSrcs, perp, logf)
	}
	if errs > 0 {
		return fmt.Errorf("%d 项失败", errs)
	}
	return nil
}

func (c *CryptoSyncer) syncOne(ctx context.Context, sym, iv string, historyDays int, sources []ds.KlineSource) (int, string, error) {
	d := ds.KlineIntervals[iv]
	nowT := c.now()
	now := nowT.UnixMilli()
	var errs []error
	var skipped []string
	total := 0
	names := make([]string, 0, len(sources))
	for _, s := range sources {
		if s == nil {
			continue
		}
		if c.isUnlisted(s.Name(), sym, nowT) {
			skipped = append(skipped, s.Name())
			continue
		}
		last, err := c.store.KlineLastForVenue(ctx, s.Name(), "spot", sym, iv)
		if err != nil {
			return 0, "", err
		}
		from := now - int64(historyDays)*24*time.Hour.Milliseconds()
		if last > 0 {
			from = last - 2*d.Milliseconds()
		}
		from -= from % d.Milliseconds() // 对齐到周期边界
		ks, err := s.Klines(ctx, sym, iv, from, now)
		if err != nil {
			if isUnlistedErr(err) {
				c.markUnlisted(s.Name(), sym, nowT)
				err = fmt.Errorf("%w（这个交易所可能没有上架该交易对，%s内不再请求）", err, cryptoUnlistedRetryText)
			}
			errs = append(errs, fmt.Errorf("%s: %w", s.Name(), err))
			continue
		}
		if err := c.store.SaveKlinesMarket(context.WithoutCancel(ctx), s.Name(), "spot", sym, iv, ks); err != nil {
			return total, strings.Join(names, ","), err
		}
		total += len(ks)
		names = append(names, s.Name())
	}
	if len(names) > 0 {
		return total, strings.Join(names, ","), nil
	}
	if len(errs) == 0 && len(skipped) > 0 {
		// 所有交易所都在“没有上架”的冷却期里：照样报出来，不能让这个交易对悄悄停更。
		return 0, "", fmt.Errorf("%s 都没有上架 %s，%s后再试", strings.Join(skipped, "、"), sym, cryptoUnlistedRetryText)
	}
	return 0, "", errors.Join(errs...)
}

// cryptoUnlistedRetry 是“交易所没有这个交易对”的冷却时间：期间现货同步跳过这一对，过后再试一次（防止交易所新上架后一直不拉）。
const (
	cryptoUnlistedRetry     = 6 * time.Hour
	cryptoUnlistedRetryText = "6 小时"
)

// isUnlistedErr 判断 K 线请求是否因交易对不存在失败：现货 K 线接口对不存在的交易对回 HTTP 400
// （币安 {"code":-1121,"msg":"Invalid symbol."}）。周期非法在发请求前就被源拒绝，不会走到这里。
func isUnlistedErr(err error) bool {
	var he *ds.HTTPError
	return errors.As(err, &he) && he.Status == http.StatusBadRequest
}

func (c *CryptoSyncer) markUnlisted(source, sym string, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.unlisted == nil {
		c.unlisted = map[string]time.Time{}
	}
	c.unlisted[source+"|"+sym] = now.Add(cryptoUnlistedRetry)
}

func (c *CryptoSyncer) isUnlisted(source, sym string, now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	until, ok := c.unlisted[source+"|"+sym]
	return ok && now.Before(until)
}

// FetchRange 按需从数据源拉取 [from, to) 区间的 K 线并写入本地 DuckDB（用于实时补最新与向左无限翻页）。
func (c *CryptoSyncer) FetchRange(ctx context.Context, sym, iv string, from, to int64) (int, string, error) {
	d, ok := ds.KlineIntervals[iv]
	if !ok {
		return 0, "", fmt.Errorf("不支持的周期 %s", iv)
	}
	if from < 0 {
		from = 0
	}
	from -= from % d.Milliseconds()
	if to <= from {
		return 0, "", nil
	}
	c.mu.Lock()
	srcs := append([]ds.KlineSource(nil), c.sources...)
	c.mu.Unlock()
	if len(srcs) == 0 {
		return 0, "", errors.New("未配置加密行情数据源")
	}
	var errs []error
	for _, s := range srcs {
		ks, err := s.Klines(ctx, sym, iv, from, to)
		if err != nil {
			if ctx.Err() != nil {
				return 0, "", ctx.Err()
			}
			errs = append(errs, fmt.Errorf("%s: %w", s.Name(), err))
			continue
		}
		if len(ks) > 0 {
			if err := c.store.SaveKlines(context.WithoutCancel(ctx), sym, iv, s.Name(), ks); err != nil {
				return 0, "", err
			}
		}
		return len(ks), s.Name(), nil
	}
	return 0, "", errors.Join(errs...)
}

// Price 依次从数据源取最新价。
func (c *CryptoSyncer) Price(ctx context.Context, sym string) (float64, string, error) {
	c.mu.Lock()
	sources := append([]ds.KlineSource(nil), c.sources...)
	c.mu.Unlock()
	var errs []error
	for _, s := range sources {
		p, err := s.Price(ctx, sym)
		if err == nil {
			return p, s.Name(), nil
		}
		if ctx.Err() != nil {
			return 0, "", ctx.Err()
		}
		errs = append(errs, fmt.Errorf("%s: %w", s.Name(), err))
	}
	return 0, "", errors.Join(errs...)
}

// CryptoStatus 是同步器状态，供 Web 展示。
type CryptoStatus struct {
	Running bool      `json:"running"`
	LastRun time.Time `json:"lastRun,omitzero"`
	Errors  int       `json:"errors"`
	Log     []string  `json:"log"`
	Every   string    `json:"every"`
}

func (c *CryptoSyncer) Status() CryptoStatus {
	c.mu.Lock()
	defer c.mu.Unlock()
	return CryptoStatus{Running: c.running, LastRun: c.lastRun, Errors: c.lastErrs, Log: append([]string{}, c.lastLog...), Every: c.every.String()}
}

// FetchRangeVenue 只从指定交易所的现货源拉取 [from,to) 并写入 market='spot'（X3 单一交易所按需拉取）。
// 不回退其他交易所；源未安装时报错。
func (c *CryptoSyncer) FetchRangeVenue(ctx context.Context, venue, sym, iv string, from, to int64) (int, error) {
	d, ok := ds.KlineIntervals[iv]
	if !ok {
		return 0, fmt.Errorf("不支持的周期 %s", iv)
	}
	if from < 0 {
		from = 0
	}
	from -= from % d.Milliseconds()
	if to <= from {
		return 0, nil
	}
	c.mu.Lock()
	srcs := append([]ds.KlineSource(nil), c.sources...)
	c.mu.Unlock()
	for _, s := range srcs {
		if s == nil || s.Name() != venue {
			continue
		}
		ks, err := s.Klines(ctx, sym, iv, from, to)
		if err != nil {
			return 0, fmt.Errorf("%s: %w", venue, err)
		}
		if len(ks) > 0 {
			if err := c.store.SaveKlinesMarket(context.WithoutCancel(ctx), venue, "spot", sym, iv, ks); err != nil {
				return 0, err
			}
		}
		return len(ks), nil
	}
	return 0, fmt.Errorf("交易所 %s 现货源未安装", venue)
}

// PriceVenue 只从指定交易所的现货源取最新价（X3 单一交易所实时）；源未安装时报错。
func (c *CryptoSyncer) PriceVenue(ctx context.Context, venue, sym string) (float64, error) {
	c.mu.Lock()
	sources := append([]ds.KlineSource(nil), c.sources...)
	c.mu.Unlock()
	for _, s := range sources {
		if s == nil || s.Name() != venue {
			continue
		}
		return s.Price(ctx, sym)
	}
	return 0, fmt.Errorf("交易所 %s 现货源未安装", venue)
}

// DayKlines 只读地取 [from, to)（UTC 毫秒）的已收盘 K 线，不写本地库（日 K 双击弹出的当天分时用，结果由调用方自己缓存）。
// venue 为空或 auto 时按配置顺序依次尝试，取到第一个有数据的源即返回；指定交易所时只用它，未安装时报错。
func (c *CryptoSyncer) DayKlines(ctx context.Context, venue, sym, iv string, from, to int64) ([]ds.Kline, string, error) {
	if _, ok := ds.KlineIntervals[iv]; !ok {
		return nil, "", fmt.Errorf("不支持的周期 %s", iv)
	}
	c.mu.Lock()
	srcs := append([]ds.KlineSource(nil), c.sources...)
	c.mu.Unlock()
	if len(srcs) == 0 {
		return nil, "", errors.New("未配置加密行情数据源")
	}
	auto := venue == "" || venue == "auto"
	var errs []error
	tried := false
	for _, s := range srcs {
		if s == nil || (!auto && s.Name() != venue) {
			continue
		}
		tried = true
		ks, err := s.Klines(ctx, sym, iv, from, to)
		if err != nil {
			if ctx.Err() != nil {
				return nil, "", ctx.Err()
			}
			errs = append(errs, fmt.Errorf("%s: %w", s.Name(), err))
			continue
		}
		if len(ks) > 0 || !auto {
			return ks, s.Name(), nil
		}
	}
	if !tried {
		return nil, "", fmt.Errorf("交易所 %s 现货源未安装", venue)
	}
	if len(errs) > 0 {
		return nil, "", errors.Join(errs...)
	}
	return nil, "", nil
}
