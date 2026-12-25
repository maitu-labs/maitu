package job

import (
	"context"
	"log"
	"net/http"
	"sync"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/datasource/tencent"
	"market-thermometer/internal/store"
)

const (
	// namesBootstrapMin：库里名称少于这么多条时视为“还没有证券名称”，启动后立即全量拉一次。
	namesBootstrapMin = 1000
	// namesPremarket：每个交易日盘前刷新名称的时刻（北京时间，ST 与更名在开盘前生效）。
	namesPremarket = 8*time.Hour + 45*time.Minute
	// nameFillMissTTL：腾讯也查不到的代码，这段时间内不再重复查。
	nameFillMissTTL = 6 * time.Hour
	// nameFillErrRetry：腾讯请求本身失败（超时、拦截）时，这批代码过这么久就可以重试。
	nameFillErrRetry = 5 * time.Minute
	// nameFillPendingMax：待补名队列上限，超出的请求丢弃（下一次请求会再进来）。
	nameFillPendingMax = 2000
	// nameFillPace：两次腾讯批量请求之间的间隔。
	nameFillPace = time.Second
	// nameMissingScan：每次全量刷新后，从在市清单与自选中最多扫这么多个缺名称的代码交给腾讯补。
	nameMissingScan = 600
)

// nameBootstrapBackoff 是启动全量拉取失败后的重试间隔（之后交给每日盘前刷新）。
var nameBootstrapBackoff = []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute, 30 * time.Minute}

// NameKeeper 让证券名称始终可用（方案 V1）：
//   - 启动时名称不足 namesBootstrapMin 条，立即从证券清单（通达信 → 东财）全量拉一次，失败按退避重试；
//   - 每个交易日盘前（08:45）刷新一次；
//   - 接口发现缺名称的代码时调用 Request，后台用腾讯报价批量补名并回写 security_name（去重、限速、负缓存），
//     不阻塞请求。
//
// 不占用 Runner 的任务槽（与同步任务互不阻塞）；nil 接收者的 Request 是空操作，便于单测。
type NameKeeper struct {
	store   *store.Store
	now     func() time.Time
	logf    func(format string, args ...any)
	refresh func(ctx context.Context, force bool) error
	fetch   func(ctx context.Context, codes []string) (map[string]string, error)
	pace    time.Duration

	mu      sync.Mutex
	pending map[string]bool
	missed  map[string]time.Time
	wake    chan struct{}
}

// NewNameKeeper 构造名称守护；全量刷新复用 Runner 的数据源配置，单只兜底走腾讯报价（直连）。
func NewNameKeeper(r *Runner, st *store.Store) *NameKeeper {
	client := &http.Client{Timeout: 8 * time.Second, Transport: &http.Transport{Proxy: nil}}
	return &NameKeeper{
		store: st, now: time.Now, logf: log.Printf,
		refresh: r.refreshNamesScheduled,
		fetch: func(ctx context.Context, codes []string) (map[string]string, error) {
			return tencent.QuoteNames(ctx, client, codes)
		},
		pace:    nameFillPace,
		pending: map[string]bool{},
		missed:  map[string]time.Time{},
		wake:    make(chan struct{}, 1),
	}
}

// Request 把缺名称的代码放进后台补名队列（立即返回）。只接受沪深北场内证券代码。
func (k *NameKeeper) Request(codes ...string) {
	if k == nil || len(codes) == 0 {
		return
	}
	now := k.now()
	added := false
	k.mu.Lock()
	for _, c := range codes {
		if !nameFillable(c) || k.pending[c] || len(k.pending) >= nameFillPendingMax {
			continue
		}
		if at, ok := k.missed[c]; ok && now.Sub(at) < nameFillMissTTL {
			continue
		}
		k.pending[c] = true
		added = true
	}
	k.mu.Unlock()
	if added {
		select {
		case k.wake <- struct{}{}:
		default:
		}
	}
}

// Pending 返回待补名的代码数（诊断与测试用）。
func (k *NameKeeper) Pending() int {
	if k == nil {
		return 0
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	return len(k.pending)
}

func nameFillable(code string) bool {
	return ds.TradingKind(code) != ""
}

// RunFill 只处理补名请求（不做启动拉取与盘前刷新，用于关闭定时任务的 mt serve -schedule=false）。
func (k *NameKeeper) RunFill(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-k.wake:
			k.fillPending(ctx)
		}
	}
}

// Run 在后台运行直到 ctx 结束：启动检查、盘前刷新与补名请求。
func (k *NameKeeper) Run(ctx context.Context) {
	timer := time.NewTimer(0) // 启动后立即检查一次名称是否足够
	defer timer.Stop()
	attempt := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-k.wake:
			k.fillPending(ctx)
		case <-timer.C:
			next := k.refreshOnce(ctx, attempt)
			if next > 0 {
				attempt++
			} else {
				attempt = 0
				next = k.untilPremarket(ctx)
			}
			timer.Reset(next)
		}
	}
}

// refreshOnce 做一次全量刷新：名称不足时强制拉取，否则按“盘前一次”的常规刷新；
// 返回 >0 表示名称仍不足、需要按退避重试的间隔。
func (k *NameKeeper) refreshOnce(ctx context.Context, attempt int) time.Duration {
	count, err := k.store.NameCount(ctx)
	if err != nil {
		k.logf("✗ 证券名称：%v", err)
		return 0
	}
	bootstrap := count < namesBootstrapMin
	// 首次强制拉取；重试时不再强制，东财兜底仍受“一天一次”的约束（push2 会封 IP）
	if err := k.refresh(ctx, bootstrap && attempt == 0); err != nil && ctx.Err() == nil {
		k.logf("✗ 证券名称：%v", err)
	}
	if ctx.Err() != nil {
		return 0
	}
	if after, err := k.store.NameCount(ctx); err == nil && after != count {
		k.logf("证券名称：%d → %d 条", count, after)
	}
	if missing, err := k.store.MissingNameCodes(ctx, nameMissingScan); err == nil {
		k.Request(missing...)
	}
	if bootstrap {
		if n, err := k.store.NameCount(ctx); err == nil && n < namesBootstrapMin {
			return nameBootstrapBackoff[min(attempt, len(nameBootstrapBackoff)-1)]
		}
	}
	return 0
}

// untilPremarket 返回距下一个交易日盘前刷新时刻的时长。
func (k *NameKeeper) untilPremarket(ctx context.Context) time.Duration {
	now := k.now()
	next := nextPremarket(now, func(date string) bool {
		open, err := k.store.IsTradingDay(ctx, date)
		return err != nil || open
	})
	return max(next.Sub(now), time.Minute)
}

// nextPremarket 返回 now 之后第一个交易日的 08:45（北京时间）；最多向后找 15 天。
func nextPremarket(now time.Time, trading func(date string) bool) time.Time {
	local := now.In(ds.Shanghai)
	day := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, ds.Shanghai)
	for i := 0; i < 15; i++ {
		at := day.AddDate(0, 0, i).Add(namesPremarket)
		if at.After(now) && trading(at.Format(time.DateOnly)) {
			return at
		}
	}
	return day.AddDate(0, 0, 1).Add(namesPremarket)
}

// fillPending 分批取出待补名代码，用腾讯报价补名并回写；查不到的进负缓存。
func (k *NameKeeper) fillPending(ctx context.Context) {
	for ctx.Err() == nil {
		batch := k.takeBatch(tencent.QuoteNamesBatch)
		if len(batch) == 0 {
			return
		}
		// 已有名称的（如清单刷新后）不再请求
		items := make([]store.Security, len(batch))
		for i, c := range batch {
			items[i] = store.Security{Kind: store.SecStock, Code: c}
		}
		have, _ := k.store.SecurityNames(ctx, items)
		var codes []string
		for _, c := range batch {
			if have[store.SecStock+":"+c] == "" {
				codes = append(codes, c)
			}
		}
		if len(codes) == 0 {
			continue
		}
		names, err := k.fetch(ctx, codes)
		if err != nil {
			k.logf("✗ 证券名称（腾讯补名 %d 只）：%v", len(codes), err)
		}
		if len(names) > 0 {
			if err := k.store.SaveNames(ctx, names, k.now()); err != nil {
				k.logf("✗ 保存证券名称：%v", err)
			} else {
				k.logf("✓ 证券名称：腾讯补名 %d / %d 只", len(names), len(codes))
			}
		}
		now := k.now()
		// 请求成功但没有返回的代码才算“查不到”；请求失败只短暂避让
		missedAt := now
		if err != nil {
			missedAt = now.Add(nameFillErrRetry - nameFillMissTTL)
		}
		k.mu.Lock()
		for _, c := range codes {
			if names[c] == "" {
				k.missed[c] = missedAt
			}
		}
		for c, at := range k.missed {
			if now.Sub(at) >= nameFillMissTTL {
				delete(k.missed, c)
			}
		}
		k.mu.Unlock()
		if k.pace > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(k.pace):
			}
		}
	}
}

func (k *NameKeeper) takeBatch(n int) []string {
	k.mu.Lock()
	defer k.mu.Unlock()
	out := make([]string, 0, min(n, len(k.pending)))
	for c := range k.pending {
		if len(out) == n {
			break
		}
		out = append(out, c)
		delete(k.pending, c)
	}
	return out
}
