package quote

import (
	"context"
	"slices"
	"sort"
	"sync"
	"time"
)

// Config 是行情引擎的频率与上限。所有频率可配置并有上下限（上游限速与封禁风险，见方案 V9b 风险）。
type Config struct {
	FocusEvery     time.Duration // 焦点个股快照，默认 1.5 秒（1–10 秒）
	ListEvery      time.Duration // 自选与指数批量快照，默认 3 秒（2–30 秒）
	SlowEvery      time.Duration // 主备都失败后的重试间隔，默认 10 秒
	TickEvery      time.Duration // 焦点个股逐笔增量，默认 3 秒（2–30 秒）
	CalibrateEvery time.Duration // 分时校准，默认 60 秒（30–300 秒）
	MaxFocus       int           // 同时服务的焦点证券上限，默认 4（1–8）
	MaxList        int           // 列表快照证券上限，默认 240（每 80 只一批）
	KeepAlive      time.Duration // 行情没变时最长多久补推一次（只更新收到时间，前端“N 秒前”不会误显示为延迟），默认 3 秒；焦点证券按焦点频率补推（见 pollKeys）
}

// DefaultConfig 是 V9a 实测给出的默认频率。
func DefaultConfig() Config {
	return Config{FocusEvery: 1500 * time.Millisecond, ListEvery: 3 * time.Second, SlowEvery: 10 * time.Second,
		TickEvery: 3 * time.Second, CalibrateEvery: time.Minute, MaxFocus: 4, MaxList: 240, KeepAlive: 3 * time.Second}
}

func clampDur(v, def, lo, hi time.Duration) time.Duration {
	if v <= 0 {
		return def
	}
	return min(max(v, lo), hi)
}

// Normalized 把零值换成默认值，并把越界值夹到上下限。
func (c Config) Normalized() Config {
	d := DefaultConfig()
	c.FocusEvery = clampDur(c.FocusEvery, d.FocusEvery, time.Second, 10*time.Second)
	c.ListEvery = clampDur(c.ListEvery, d.ListEvery, 2*time.Second, 30*time.Second)
	c.SlowEvery = clampDur(c.SlowEvery, d.SlowEvery, 5*time.Second, time.Minute)
	c.TickEvery = clampDur(c.TickEvery, d.TickEvery, 2*time.Second, 30*time.Second)
	c.CalibrateEvery = clampDur(c.CalibrateEvery, d.CalibrateEvery, 30*time.Second, 5*time.Minute)
	c.KeepAlive = clampDur(c.KeepAlive, d.KeepAlive, 3*time.Second, time.Minute)
	if c.MaxFocus <= 0 {
		c.MaxFocus = d.MaxFocus
	}
	c.MaxFocus = min(c.MaxFocus, 8)
	if c.MaxList <= 0 {
		c.MaxList = d.MaxList
	}
	c.MaxList = min(c.MaxList, 400)
	return c
}

// firstFrameRetry：非交易时段首帧失败按 1、3、10 秒退避重试，之后每 10 秒一次（方案 2.5）。
var firstFrameRetry = []time.Duration{time.Second, 3 * time.Second, 10 * time.Second}

// Publisher 把一条事件推给某个主题的订阅者（由 job.LiveQuoteHub 提供）。
type Publisher func(topic, event string, data any)

// NameResolver 批量查证券名称（个股与基金；指数用内置名称）。
type NameResolver func(ctx context.Context, keys []Key) map[Key]string

// Options 是引擎的依赖。
type Options struct {
	Config  Config
	Sources []Source     // 按偏好排序：默认通达信、腾讯
	Detail  DetailSource // 分时、逐笔、分钟 K；为空时不做校准与逐笔
	Names   NameResolver
	// Trading 判断此刻是否交易时段（可注入节假日判断）；为空用 InSession。
	Trading func(time.Time) bool
	Now     func() time.Time
	// RefClose 返回本地日线最近收盘，用于核对行情源价格（偏离过大的快照不采用、交给下一个源）；为空时不核对。
	RefClose     RefCloser
	IsTradingDay func(context.Context, string) bool // 本地日历，核对昨收时排除休市日
}

type retryState struct {
	attempt int
	next    time.Time
}

// Engine 是行情引擎。
type Engine struct {
	cfg     Config
	sel     *selector
	sources []Source
	detail  DetailSource
	names   NameResolver
	trading func(time.Time) bool
	now     func() time.Time
	guard   *priceGuard

	mu         sync.Mutex
	publish    Publisher
	want       map[Key]bool // 需要快照的证券（推送中心订阅 ∪ 焦点 ∪ 首页持有）
	hubQuotes  []Key
	listAfter  string            // 上次列表轮询的末个代码，不受焦点与明细轮询影响
	holds      map[Key]time.Time // Hold 持有到期时间
	focus      []Key             // 焦点证券（按开始时间排序）
	focusAt    map[Key]time.Time
	last       map[Key]Quote
	samples    map[Key]*stampSample
	lastPub    map[Key]time.Time
	seq        uint64
	firstOK    map[Key]bool // 非交易时段已取到首帧
	retry      map[Key]*retryState
	series     map[Key]*series
	detailTry  map[Key]*retryState
	nameCache  map[Key]string
	nameMiss   map[Key]time.Time // 查不到名称的时间：1 分钟后再查（名称表由后台补名，稍后才有）
	resolving  bool
	feeds      map[Lane]string
	stats      statsRing
	pushLat    latencyRing
	halts      map[Key]haltState // 没有成交也没有盘口的证券是否停牌（见 halt.go）
	haltAsking bool

	wake   [3]chan struct{}
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// New 创建引擎；需调用 Start 才开始轮询。
func New(opt Options) *Engine {
	ctx, cancel := context.WithCancel(context.Background())
	e := &Engine{
		cfg: opt.Config.Normalized(), sel: newSelector(opt.Sources), sources: opt.Sources, detail: opt.Detail, names: opt.Names,
		trading: opt.Trading, now: opt.Now, guard: newPriceGuard(opt.RefClose),
		want: map[Key]bool{}, holds: map[Key]time.Time{}, focusAt: map[Key]time.Time{}, last: map[Key]Quote{}, lastPub: map[Key]time.Time{},
		firstOK: map[Key]bool{}, retry: map[Key]*retryState{}, series: map[Key]*series{}, detailTry: map[Key]*retryState{},
		nameCache: map[Key]string{}, nameMiss: map[Key]time.Time{}, feeds: map[Lane]string{}, halts: map[Key]haltState{},
		wake: [3]chan struct{}{make(chan struct{}, 1), make(chan struct{}, 1), make(chan struct{}, 1)},
		ctx:  ctx, cancel: cancel,
	}
	e.guard.isTradingDay = opt.IsTradingDay
	if e.trading == nil {
		e.trading = InSession
	}
	if e.now == nil {
		e.now = time.Now
	}
	return e
}

// SetPublisher 设置推送出口。
func (e *Engine) SetPublisher(p Publisher) {
	e.mu.Lock()
	e.publish = p
	e.mu.Unlock()
}

// Config 返回生效的配置。
func (e *Engine) Config() Config { return e.cfg }

// Start 启动三条轮询：焦点快照、列表快照、焦点明细（分时校准与逐笔）。
func (e *Engine) Start() {
	e.wg.Go(func() { e.loop(0, e.stepFocus) })
	e.wg.Go(func() { e.loop(1, e.stepList) })
	if e.detail != nil {
		e.wg.Go(func() { e.loop(2, e.stepDetail) })
	}
}

// Close 停止轮询并断开上游连接。
func (e *Engine) Close() {
	e.cancel()
	e.wg.Wait()
	for _, s := range e.sources {
		s.Close()
	}
}

func (e *Engine) loop(wake int, step func(context.Context) time.Duration) {
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-e.ctx.Done():
			return
		case <-timer.C:
		case <-e.wake[wake]:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
		}
		d := step(e.ctx)
		timer.Reset(d)
	}
}

func (e *Engine) poke() {
	for _, ch := range e.wake {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// SetInterest 设置需要快照的证券与焦点证券（焦点自动包含在快照内）。由推送中心按订阅主题计算后调用；
// 不阻塞、不回调推送中心。
func (e *Engine) SetInterest(quotes, focus []Key) {
	e.mu.Lock()
	now := e.now()
	e.hubQuotes = slices.Clone(quotes)
	added := false
	focusSet := map[Key]bool{}
	for _, k := range focus {
		focusSet[k] = true
		if _, ok := e.focusAt[k]; !ok {
			e.focusAt[k] = now
			added = true
		}
	}
	for k := range e.focusAt {
		if !focusSet[k] {
			delete(e.focusAt, k)
			delete(e.series, k)
			delete(e.detailTry, k)
		}
	}
	if e.rebuildWantLocked(now) {
		added = true
	}
	e.focus = e.focus[:0]
	for k := range e.focusAt {
		e.focus = append(e.focus, k)
	}
	sort.Slice(e.focus, func(i, j int) bool {
		a, b := e.focusAt[e.focus[i]], e.focusAt[e.focus[j]]
		if !a.Equal(b) {
			return a.Before(b)
		}
		return e.focus[i].String() < e.focus[j].String()
	})
	if len(e.focus) > e.cfg.MaxFocus {
		e.focus = e.focus[:e.cfg.MaxFocus]
	}
	for _, k := range e.focus {
		if e.series[k] == nil {
			e.series[k] = newSeries(k, tradingDate(now))
		}
	}
	needNames, resolver := e.missingNamesLocked(), e.names
	e.mu.Unlock()
	if len(needNames) > 0 {
		e.resolveNames(resolver, needNames)
	}
	if added {
		e.poke()
	}
}

// rebuildWantLocked 按推送中心的订阅、焦点证券与首页持有的证券重算需要快照的证券；返回是否新增了证券。
// 移出的证券清掉缓存的快照与首帧状态。
func (e *Engine) rebuildWantLocked(now time.Time) bool {
	want := make(map[Key]bool, len(e.hubQuotes)+len(e.focusAt)+len(e.holds))
	for _, k := range e.hubQuotes {
		want[k] = true
	}
	for k := range e.focusAt {
		want[k] = true
	}
	for k, until := range e.holds {
		if now.Before(until) {
			want[k] = true
		} else {
			delete(e.holds, k)
		}
	}
	added := false
	for k := range want {
		if !e.want[k] {
			added = true
		}
	}
	for k := range e.want {
		if !want[k] {
			delete(e.last, k)
			delete(e.samples, k)
			delete(e.lastPub, k)
			delete(e.firstOK, k)
			delete(e.retry, k)
		}
	}
	e.want = want
	return added
}

// Hold 让引擎在 ttl 内把这些证券并入列表快照（首页一行带的指数、“我的今天”的自选与持仓）：
// 与看盘页订阅的证券合成同一批请求，不再各自轮询上游。调用方在用到时续期，没人用了自然过期。
func (e *Engine) Hold(keys []Key, ttl time.Duration) {
	e.mu.Lock()
	now := e.now()
	until := now.Add(ttl)
	for _, k := range keys {
		if e.holds[k].Before(until) {
			e.holds[k] = until
		}
	}
	added := e.rebuildWantLocked(now)
	needNames, resolver := e.missingNamesLocked(), e.names
	e.mu.Unlock()
	if len(needNames) > 0 {
		e.resolveNames(resolver, needNames)
	}
	if added {
		e.poke()
	}
}

// Quotes 返回一组证券的最新快照：引擎里 maxAge 内的直接用；没有的（刚开始持有、引擎还没轮到）
// 立即经同样的主备源取一次并入缓存。调用方应先 Hold，取到的快照才会被缓存与后续轮询。
func (e *Engine) Quotes(ctx context.Context, keys []Key, maxAge time.Duration) (map[Key]Quote, error) {
	now := e.now()
	out := make(map[Key]Quote, len(keys))
	var missing []Key
	e.mu.Lock()
	for _, k := range keys {
		if q, ok := e.last[k]; ok && (maxAge <= 0 || now.Sub(time.UnixMilli(q.RecvAt)) <= maxAge) {
			out[k] = q
		} else {
			missing = append(missing, k)
		}
	}
	e.mu.Unlock()
	if len(missing) > 0 {
		trading := e.trading(now)
		got, _, _ := e.fetch(ctx, LaneList, missing, !trading, func(chunk map[Key]Quote) { e.ingest(chunk, trading, e.cfg.KeepAlive) })
		preferred := e.sel.preferred()
		e.mu.Lock()
		for k, q := range got {
			if last, ok := e.last[k]; ok {
				q = last // 带上名称、feed 与 seq
			} else { // 没有持有的证券不进缓存：同样补上名称、是否交易时段与供数状态，否则页面盘中会写“已收盘”
				e.annotateLocked(k, &q, trading, preferred)
			}
			out[k] = q
		}
		e.mu.Unlock()
	}
	if len(out) == 0 && len(keys) > 0 {
		return nil, errEmpty
	}
	return out, nil
}

func (e *Engine) missingNamesLocked() []Key {
	var out []Key
	for k := range e.want {
		if name, ok := e.nameCache[k]; ok && (name != "" || e.now().Sub(e.nameMiss[k]) < nameRetry) {
			continue
		}
		if k.Kind == KindIndex {
			if name := indexNames[k.Code]; name != "" {
				e.nameCache[k] = name
				continue
			}
		}
		out = append(out, k)
	}
	if e.resolving {
		return nil // 查询结束后会再检查一次缺名称的证券
	}
	if len(out) > 0 && e.names != nil {
		e.resolving = true
		return out
	}
	return nil
}

func (e *Engine) resolveNames(resolve NameResolver, keys []Key) {
	e.wg.Go(func() {
		ctx, cancel := context.WithTimeout(e.ctx, 10*time.Second)
		names := resolve(ctx, keys)
		cancel()
		e.mu.Lock()
		for _, k := range keys {
			e.nameCache[k] = names[k] // 查不到也先缓存空串，1 分钟后再查
			if names[k] == "" {
				e.nameMiss[k] = e.now()
			} else {
				delete(e.nameMiss, k)
			}
		}
		e.resolving = false
		more, resolver := e.missingNamesLocked(), e.names
		e.mu.Unlock()
		if len(more) > 0 && e.ctx.Err() == nil {
			e.resolveNames(resolver, more) // 查询期间又订阅了新的证券
		}
	})
}

// nameRetry 是查不到名称时的重查间隔。
const nameRetry = time.Minute

// IndexName 返回内置名单里的指数名称（带市场前缀的代码），没有时为空串。
func IndexName(code string) string { return indexNames[code] }

// indexNames 是首页与看盘常用指数的名称。与 ds.MajorIndices 的一致性由 web 包的测试守着；不在这里的指数由 NameResolver 查（见 web.quoteNames）。
var indexNames = map[string]string{
	"sh000001": "上证指数", "sz399001": "深证成指", "sz399006": "创业板指", "sh000300": "沪深300", "sh000016": "上证50",
	"sh000905": "中证500", "sh000852": "中证1000", "sh000688": "科创50", "bj899050": "北证50", "sz399005": "中小100",
	"sh000922": "中证红利", "sh000985": "中证全指",
}

// focusKeys 返回此刻的焦点证券（≤MaxFocus）与列表证券。
func (e *Engine) snapshotInterest() (focus, list []Key) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, until := range e.holds {
		if !e.now().Before(until) {
			e.rebuildWantLocked(e.now()) // 有持有到期：移出不再用到的证券
			break
		}
	}
	focus = slices.Clone(e.focus)
	inFocus := map[Key]bool{}
	for _, k := range focus {
		inFocus[k] = true
	}
	for k := range e.want {
		if !inFocus[k] {
			list = append(list, k)
		}
	}
	sort.Slice(list, func(i, j int) bool { return list[i].String() < list[j].String() })
	return focus, list
}

// listBatch 从上轮实际发出的末个代码继续。单源冷却时连一轮上限内的列表也可能只能发一批。
func (e *Engine) listBatch(keys []Key) []Key {
	e.mu.Lock()
	after := e.listAfter
	e.mu.Unlock()
	start := sort.Search(len(keys), func(i int) bool { return keys[i].String() > after })
	if start == len(keys) {
		start = 0
	}
	n := min(len(keys), e.cfg.MaxList)
	if start+n <= len(keys) {
		return keys[start : start+n]
	}
	return append(slices.Clone(keys[start:]), keys[:start+n-len(keys)]...)
}

func (e *Engine) stepFocus(ctx context.Context) time.Duration {
	focus, _ := e.snapshotInterest()
	return e.pollKeys(ctx, LaneFocus, focus, e.cfg.FocusEvery)
}

func (e *Engine) stepList(ctx context.Context) time.Duration {
	e.mu.Lock()
	need, resolver := e.missingNamesLocked(), e.names
	e.mu.Unlock()
	if len(need) > 0 {
		e.resolveNames(resolver, need)
	}
	_, list := e.snapshotInterest()
	return e.pollKeys(ctx, LaneList, list, e.cfg.ListEvery)
}

// idleWait 是没有订阅时的空转间隔（有新订阅会立即唤醒）。
const idleWait = 5 * time.Second

// pollKeys 取一轮快照并返回下次等待时间：首选源正常按 every；首选源请求失败（改用备源）时 3 秒；主备都失败 10 秒。
// 非交易时段只为还没有首帧的证券取一次，失败按 1/3/10 秒退避。每批（≤80 只）一返回就推送，不等其他批。
func (e *Engine) pollKeys(ctx context.Context, lane Lane, keys []Key, every time.Duration) time.Duration {
	if len(keys) == 0 {
		return idleWait
	}
	now := e.now()
	trading := e.trading(now)
	laneKeys := keys
	if !trading {
		keys = e.dueFirstFrames(keys, now)
		if len(keys) == 0 {
			return e.nextRetryWait(laneKeys, now, every)
		}
	}
	limited := lane == LaneList && len(keys) > e.cfg.MaxList
	if lane == LaneList {
		keys = e.listBatch(keys)
	}
	cycleStart := time.Now()
	// 焦点证券每轮（1.5 秒）都确认一次：行情没变也补推（只带新的收到时间），看盘页“N 秒前”表示服务端最近一次确认的时间，
	// 不会在两笔交易所快照（约 3 秒一笔）之间涨到 3 秒以上而误显示成延迟。列表证券仍按 KeepAlive（3 秒）补推。
	keepAlive := e.cfg.KeepAlive
	if lane == LaneFocus {
		keepAlive = min(keepAlive, every)
	}
	stamped := !trading || e.sampleDue(keys, now)
	result, primaryOK, attempted := e.fetch(ctx, lane, keys, stamped, func(chunk map[Key]Quote) { e.ingest(chunk, trading, keepAlive) })
	if ctx.Err() != nil {
		return every
	}
	if lane == LaneList && attempted > 0 {
		e.mu.Lock()
		e.listAfter = keys[attempted-1].String()
		e.mu.Unlock()
	}
	feed := "live"
	switch {
	case len(result) == 0:
		feed = "slow"
	case !primaryOK && trading:
		feed = "backup"
	}
	var err error
	if len(result) == 0 {
		err = errEmpty
	}
	e.stats.record(e.now(), time.Since(cycleStart), err, e.sourceLabel(result))
	e.markFirstFrames(lane, keys, result, trading, feed)
	if !trading {
		if limited {
			return every
		}
		return e.nextRetryWait(laneKeys, e.now(), every)
	}
	switch feed {
	case "live":
		return every
	case "backup":
		return max(every, e.cfg.ListEvery)
	}
	return e.cfg.SlowEvery
}

func (e *Engine) dueFirstFrames(keys []Key, now time.Time) []Key {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []Key
	for _, k := range keys {
		if e.firstOK[k] {
			continue
		}
		if r := e.retry[k]; r != nil && now.Before(r.next) {
			continue
		}
		out = append(out, k)
	}
	return out
}

func (e *Engine) nextRetryWait(keys []Key, now time.Time, every time.Duration) time.Duration {
	e.mu.Lock()
	defer e.mu.Unlock()
	wait := time.Duration(-1)
	for _, k := range keys {
		if e.firstOK[k] {
			continue
		}
		r := e.retry[k]
		if r == nil {
			return every // 超过单轮上限的首帧留待下一轮
		}
		if d := max(0, r.next.Sub(now)); wait < 0 || d < wait {
			wait = d
		}
	}
	if wait < 0 {
		return idleWait // 都已取到首帧：空转等新订阅
	}
	return max(wait, 50*time.Millisecond)
}

// markFirstFrames 记录本轮结果：交易时段清掉首帧标记（收盘或午休后要重新取一帧带交易所时间的快照）；
// 非交易时段取到的记为已有首帧，没取到的按 1/3/10 秒退避。
func (e *Engine) markFirstFrames(lane Lane, keys []Key, result map[Key]Quote, trading bool, feed string) {
	now := e.now()
	e.mu.Lock()
	defer e.mu.Unlock()
	e.feeds[lane] = feed
	for _, k := range keys {
		_, ok := result[k]
		switch {
		case trading:
			delete(e.firstOK, k)
			delete(e.retry, k)
		case ok:
			e.firstOK[k] = true
			delete(e.retry, k)
		case e.want[k]:
			r := e.retry[k]
			if r == nil {
				r = &retryState{}
				e.retry[k] = r
			}
			r.next = now.Add(firstFrameRetry[min(r.attempt, len(firstFrameRetry)-1)])
			r.attempt++
		}
	}
}

// fetch 按选源顺序取快照：前一个源缺的代码交给下一个源补；每批一返回就交给 emit（快照带这批的收到时间）。
// preferStamped 时带交易所时间的源（腾讯）排前：非交易时段的首帧需要真实快照时间（“已收盘 15:00:03”）。
// primaryOK 表示首选源这一轮的请求都成功（个别代码缺失不算失败）。
// attempted 是各源实际发出的请求合计覆盖了 keys 的前多少只，失败的批次也算。
func (e *Engine) fetch(ctx context.Context, lane Lane, keys []Key, preferStamped bool, emit func(map[Key]Quote)) (map[Key]Quote, bool, int) {
	attempted := 0
	order := slices.Clone(e.sel.sources)
	if preferStamped {
		sort.SliceStable(order, func(i, j int) bool { return order[i].Stamped() && !order[j].Stamped() })
	}
	preferred := e.sel.preferred()
	primaryOK := len(order) > 0 && order[0].Name() == preferred
	result := make(map[Key]Quote, len(keys))
	rejected := map[Key]float64{} // 价格不合理被拒的证券 → 本地参考收盘
	var haltAsk []Key             // 没有成交也没有盘口、要确认是不是停牌的证券
	defer func() { e.confirmHaltsAsync(haltAsk) }()
	remaining := keys
	for _, src := range order {
		if len(remaining) == 0 {
			break
		}
		for start := 0; start < len(remaining); start += src.MaxBatch() {
			probe, allowed := e.sel.reserve(src.Name(), e.now())
			if !allowed {
				if src.Name() == preferred {
					primaryOK = false
				}
				break
			}
			end := min(start+src.MaxBatch(), len(remaining))
			chunk := remaining[start:end]
			// 每个备源只跳过之前已拿到报价的证券。重试同一批不重复推进游标。
			attempted = max(attempted, len(keys)-len(remaining)+end)
			reqCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
			started := time.Now()
			sent := e.now()
			got, err := src.Quotes(reqCtx, lane, chunk)
			received := e.now()
			// 没有交易所时间的源按收到时刻补日期。跨过竞价撮合点的在途昨量无法辨认，整批丢弃重取。
			if !src.Stamped() && beforeAuctionMatch(sent) && !beforeAuctionMatch(received) {
				got, err = nil, reqCtx.Err()
				if err == nil {
					got, err = src.Quotes(reqCtx, lane, chunk)
					received = e.now()
				}
			}
			recv := received.UnixMilli()
			latency := time.Since(started)
			cancel()
			if ctx.Err() != nil {
				if probe {
					e.sel.record(src.Name(), e.now(), latency, ctx.Err(), true)
				}
				return result, false, attempted
			}
			if err == nil {
				e.guard.filter(src.Name(), got, e.now(), rejected) // 价格偏离本地收盘过大（单位错等）：不采用，缺的交给下一个源
			}
			if err == nil && len(got) < (len(chunk)+1)/2 {
				err = errPartial // 返回不到一半：多半是截断或连接异常，记为失败（缺的交给下一个源）
			}
			if err != nil && src.Name() == preferred {
				primaryOK = false
			}
			e.sel.record(src.Name(), e.now(), latency, err, probe)
			if err == nil || len(got) > 0 {
				haltAsk = append(haltAsk, e.markHalts(got, src.Stamped())...)
			}
			fresh := make(map[Key]Quote, len(got))
			for k, q := range got {
				if _, dup := result[k]; !dup {
					q.RecvAt = recv
					result[k] = q
					fresh[k] = q
				}
			}
			if len(fresh) > 0 && emit != nil {
				emit(fresh)
			}
		}
		next := remaining[:0:0]
		for _, k := range remaining {
			if _, ok := result[k]; !ok {
				next = append(next, k)
			}
		}
		remaining = next
	}
	// 所有源的价格都不合理：推一笔不带价格的“报价待核”占位，页面写明原因，不显示错价、也不停在空白
	if len(rejected) > 0 && ctx.Err() == nil {
		suspect := map[Key]Quote{}
		for k, ref := range rejected {
			if _, ok := result[k]; !ok {
				q := suspectQuote(k, ref, e.now())
				q.RecvAt = e.now().UnixMilli()
				result[k] = q
				suspect[k] = q
			}
		}
		if len(suspect) > 0 && emit != nil {
			emit(suspect)
		}
	}
	return result, primaryOK, attempted
}

// sameSnapshot 判断换源后的快照是不是同一笔：两个源的累计量常差 1 手（取整口径不同），价格相同且量差不超过 1 手视为同一笔。
func sameSnapshot(prev, q Quote) bool {
	return prev.Source != q.Source && prev.Price == q.Price && q.Volume >= prev.Volume-100 && q.Volume <= prev.Volume+100
}

// ingest 去重并推送快照，同时驱动焦点证券的分时与 K 线合成。快照的 RecvAt 是这批的收到时间；
// feed 按每笔自己的来源标注：首选源为 live，其他为 backup，非交易时段为 closed。
func (e *Engine) ingest(quotes map[Key]Quote, trading bool, keepAliveEvery time.Duration) {
	now := e.now()
	preferred := e.sel.preferred()
	type pending struct {
		topic, event string
		data         any
	}
	var out []pending
	e.mu.Lock()
	publish := e.publish
	for k, q := range quotes {
		if !e.want[k] {
			continue
		}
		if q.RecvAt == 0 {
			q.RecvAt = now.UnixMilli()
		}
		e.annotateLocked(k, &q, trading, preferred)
		// 价格相同的快照会被去重，但交易所时间仍可能向前走。
		if s := e.samples[k]; s != nil && now.Before(s.until) {
			if q.Suspect || q.Halted {
				s.quote = Quote{}
			} else if q.ExchangeTime && q.Time >= s.quote.Time {
				s.quote = q
			}
		}
		prev, had := e.last[k]
		keepAlive := now.Sub(e.lastPub[k]) >= keepAliveEvery
		at, prevAt := time.UnixMilli(q.RecvAt), time.UnixMilli(prev.RecvAt)
		// 跨过 9:25 后，不能把盘前的昨量当成快源，压住今天第一笔成交。
		sameDay := had && prev.Trading == trading && prev.Date == q.Date &&
			tradingDate(prevAt) == tradingDate(at) && beforeAuctionMatch(prevAt) == beforeAuctionMatch(at)
		if sameDay && trading && !q.Suspect && !prev.Suspect && prev.Source != q.Source && q.Volume < prev.Volume-100 {
			if !keepAlive {
				continue
			}
			// 慢源还没追平。保活只重发上次快照，保留原来的收到时间和来源。
			q = prev
		}
		if sameDay && !keepAlive && trading && !q.Suspect && (sameContent(prev, q) || sameSnapshot(prev, q)) {
			continue
		}
		if had && !trading && sameContent(prev, q) && !keepAlive {
			continue
		}
		e.seq++
		q.Seq = e.seq
		e.last[k] = q
		e.lastPub[k] = now
		out = append(out, pending{QuoteTopic(k), EventQuote, q})
		if sameDay && (sameContent(prev, q) || sameSnapshot(prev, q)) {
			continue // 只是保活：不重复驱动合成
		}
		s := e.series[k]
		if s == nil || !trading || q.Suspect {
			continue
		}
		// 合成统一用服务端收到的时间：通达信没有快照时间，两个源混用时也保证时间单调，不把新快照归到上一分钟。
		if d := tradingDate(at); d != s.date {
			s = newSeries(k, d)
			e.series[k] = s
		}
		res := s.apply(q, at)
		if len(res.points) > 0 {
			out = append(out, pending{MinuteTopic(k), EventMinute, s.minuteEvent(false, res.points)})
		}
		for _, ev := range res.bars {
			out = append(out, pending{BarTopic(k, ev.Period), EventBar, ev})
		}
	}
	e.mu.Unlock()
	if publish == nil {
		return
	}
	for _, p := range out {
		publish(p.topic, p.event, p.data)
	}
}

// annotateLocked 给一笔快照补上证券、名称、是否交易时段与供数状态（调用方持锁）。
func (e *Engine) annotateLocked(k Key, q *Quote, trading bool, preferred string) {
	q.Kind, q.Code = k.Kind, k.Code
	if name := e.nameCache[k]; name != "" {
		q.Name = name
	}
	q.Trading = trading
	switch {
	case q.Suspect:
		q.Feed = "suspect" // 价格待核：所有源的价格都偏离本地收盘过大
	case !trading:
		q.Feed = "closed"
	case q.Source == preferred:
		q.Feed = "live"
	default:
		q.Feed = "backup"
	}
}

func (e *Engine) sourceByName(name string) Source {
	for _, s := range e.sources {
		if s.Name() == name {
			return s
		}
	}
	return nil
}

func (e *Engine) sourceLabel(quotes map[Key]Quote) string {
	for _, q := range quotes {
		if s := e.sourceByName(q.Source); s != nil {
			return s.Label()
		}
	}
	return ""
}

// Latest 返回某只证券最近一笔快照（REST 兜底优先用它，避免再打上游）。
func (e *Engine) Latest(k Key) (Quote, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	q, ok := e.last[k]
	return q, ok
}

// SetNames 设置名称查询（由 Web 服务装配时注入：查证券名称表并后台补名）。
func (e *Engine) SetNames(names NameResolver) {
	e.mu.Lock()
	e.names = names
	e.mu.Unlock()
}

// CurrentBar 返回焦点证券某周期当前这根 K（推送中心新建 bar 主题时用它补首帧）。
func (e *Engine) CurrentBar(k Key, period string) (BarEvent, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	s := e.series[k]
	if s == nil {
		return BarEvent{}, false
	}
	b := s.bars[period]
	if b == nil {
		return BarEvent{}, false
	}
	return BarEvent{Kind: k.Kind, Code: k.Code, Period: period, Bar: *b, Synthetic: !s.calibrated && period != "1d"}, true
}
