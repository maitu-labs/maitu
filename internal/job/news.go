package job

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/store"
)

type NewsSourceReport struct {
	Source      string    `json:"source"`
	Fetched     int       `json:"fetched"`
	Saved       int       `json:"saved"`
	Error       string    `json:"error,omitempty"`
	RetryAt     time.Time `json:"-"`
	failures    int
	LimitStatus int `json:"-"` // 只用于数据健康页解释 403 / 429
	limits      int
	limitUntil  time.Time
	NotBefore   time.Time `json:"-"` // 上游 Retry-After，手动拉取也不能提前
}

// 服务重启也应遵守来源的重试时间。只保存状态码和退避进度，不保存错误原文。
type newsRestriction struct {
	Status, Failures, Limits int
	RetryAt, NotBefore       time.Time
}

type NewsHub struct {
	store        *store.Store
	sources      []ds.NewsSource
	now          func() time.Time
	keywords     []string
	mu           sync.RWMutex
	reports      []NewsSourceReport
	fetchLocks   sync.Map                 // 源名 → *sync.Mutex，手动与定时拉取共享。
	reenabled    map[string]bool          // 只有从停用切到启用才允许提前试一次
	resumed      map[string]chan struct{} // 手动拉取恢复后唤醒自动轮询
	configured   []string
	publish      func(ds.NewsItem)
	push         *NewsPusher
	tagger       *NewsTagger
	interestAt   time.Time
	interest     map[string]struct{}
	runCtx       context.Context
	runCancel    context.CancelFunc
	runWG        *sync.WaitGroup
	running      bool
	prepareMu    sync.Mutex
	retentionFn  func() store.NewsRetention
	cleanupDelay time.Duration
	cleanupEvery time.Duration
}

var newsShanghaiLocation = func() *time.Location {
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		return time.FixedZone("CST", 8*60*60)
	}
	return loc
}()

func NewNewsHub(st *store.Store, sources []ds.NewsSource) *NewsHub {
	return &NewsHub{store: st, sources: sources, now: time.Now, keywords: defaultNewsKeywords(), cleanupDelay: 5 * time.Minute, cleanupEvery: time.Hour}
}
func (h *NewsHub) Reconfigure(sources []ds.NewsSource) {
	if h == nil {
		return
	}
	h.mu.Lock()
	if h.reenabled == nil {
		h.reenabled = make(map[string]bool)
	}
	for _, src := range sources {
		if !slices.ContainsFunc(h.sources, func(old ds.NewsSource) bool { return old.Name() == src.Name() }) {
			h.reenabled[src.Name()] = true
		}
	}
	h.sources = append([]ds.NewsSource(nil), sources...)
	running := h.running
	root := h.runCtx
	cancel := h.runCancel
	runWG := h.runWG
	h.mu.Unlock()
	if !running {
		return
	}
	cancel()
	if runWG != nil {
		runWG.Wait()
	}
	h.mu.Lock()
	if root.Err() == nil {
		h.startRunLocked(root)
	}
	h.mu.Unlock()
}
func (h *NewsHub) SetPublisher(fn func(ds.NewsItem)) { h.mu.Lock(); h.publish = fn; h.mu.Unlock() }

// SetPusher 绑定突发新闻推送组件（须在 Run 之前调用）；自选/持仓集合复用 NewsHub 的缓存。
func (h *NewsHub) SetPusher(p *NewsPusher) {
	h.mu.Lock()
	h.push = p
	h.mu.Unlock()
	if p != nil {
		p.SetInterest(h.interestedCodes)
	}
}

// SetTagger 绑定可选的 LLM 新闻标签器（须在 Run 之前调用）。
func (h *NewsHub) SetTagger(t *NewsTagger) {
	h.mu.Lock()
	h.tagger = t
	h.mu.Unlock()
}
func (h *NewsHub) SetConfiguredSources(names []string) {
	h.mu.Lock()
	h.configured = slices.Clone(names)
	h.mu.Unlock()
}

// SetRetention 设置每轮清理读取的保留期回调，返回当前配置而非启动快照。
func (h *NewsHub) SetRetention(fn func() store.NewsRetention) {
	h.mu.Lock()
	h.retentionFn = fn
	h.mu.Unlock()
}
func (h *NewsHub) Reports() []NewsSourceReport {
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := slices.Clone(h.reports)
	known := make(map[string]struct{}, len(out)+len(h.sources))
	for _, report := range out {
		known[report.Source] = struct{}{}
	}
	// 已在轮询、只是还没跑完第一轮的源不算“未知”；只有配置了却没有生效的源才报错。
	for _, source := range h.sources {
		known[source.Name()] = struct{}{}
	}
	for _, name := range h.configured {
		if _, ok := known[name]; !ok {
			out = append(out, NewsSourceReport{Source: name, Error: "unknown or inactive news source"})
		}
	}
	return out
}

// ActiveSources 返回当前生效的源名称，供启动日志与测试断言。
func (h *NewsHub) ActiveSources() []string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	names := make([]string, 0, len(h.sources))
	for _, source := range h.sources {
		names = append(names, source.Name())
	}
	return names
}

func (h *NewsHub) FetchOnce(ctx context.Context) ([]NewsSourceReport, error) {
	if h.store == nil {
		return nil, context.Canceled
	}
	h.mu.RLock()
	sources := slices.Clone(h.sources)
	h.mu.RUnlock()
	all := []ds.NewsItem{}
	reports := make([]NewsSourceReport, 0, len(sources))
	var firstErr error
	for _, source := range sources {
		items, report, err := h.fetchSource(ctx, source, true)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			reports = append(reports, report)
			continue
		}
		all = append(all, items...)
		reports = append(reports, report)
	}
	h.prepareMu.Lock()
	defer h.prepareMu.Unlock()
	prepared := h.prepare(ctx, all)
	if len(prepared) > 0 {
		changed, err := h.store.SaveNewsChanges(ctx, prepared)
		if err != nil {
			return reports, err
		}
		for i := range reports {
			for _, item := range changed {
				if item.Source == reports[i].Source {
					reports[i].Saved++
				}
			}
		}
		h.fanoutChanged(changed)
	}
	return reports, firstErr
}

func (h *NewsHub) Run(ctx context.Context) {
	h.mu.Lock()
	if h.running {
		h.mu.Unlock()
		return
	}
	h.running = true
	h.runCtx = ctx
	h.startRunLocked(ctx)
	h.mu.Unlock()
	cleanupDone := make(chan struct{})
	go func() { defer close(cleanupDone); h.runCleanup(ctx) }()
	pushDone := make(chan struct{})
	go func() {
		defer close(pushDone)
		h.mu.RLock()
		push := h.push
		h.mu.RUnlock()
		if push != nil {
			push.Run(ctx)
		}
	}()
	taggerDone := make(chan struct{})
	go func() {
		defer close(taggerDone)
		h.mu.RLock()
		tagger := h.tagger
		h.mu.RUnlock()
		if tagger != nil {
			tagger.Run(ctx)
		}
	}()
	<-ctx.Done()
	h.mu.Lock()
	h.running = false
	cancel := h.runCancel
	runWG := h.runWG
	h.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if runWG != nil {
		runWG.Wait()
	}
	<-cleanupDone
	<-pushDone
	<-taggerDone
}

// runCleanup 与轮询共用 Run 生命周期，但挂在根 ctx 上，源热替换不会中断它。
// 新闻采集关闭（无源）时清理照常执行：清理是本地操作，不对外请求。
func (h *NewsHub) runCleanup(ctx context.Context) {
	if h.store == nil {
		return
	}
	h.mu.RLock()
	delay, every := h.cleanupDelay, h.cleanupEvery
	h.mu.RUnlock()
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return
	case <-timer.C:
	}
	h.cleanupOnce(ctx)
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			h.cleanupOnce(ctx)
		}
	}
}

func (h *NewsHub) cleanupOnce(ctx context.Context) {
	h.mu.RLock()
	fn := h.retentionFn
	h.mu.RUnlock()
	retention := store.DefaultNewsRetention()
	if fn != nil {
		retention = fn()
	}
	if _, err := h.store.CleanupNews(ctx, h.now(), retention, 500); err != nil {
		log.Printf("新闻保留期清理失败：%v", err)
	}
}

func (h *NewsHub) startRunLocked(root context.Context) {
	runCtx, cancel := context.WithCancel(root)
	h.runCtx, h.runCancel = root, cancel
	runWG := &sync.WaitGroup{}
	h.runWG = runWG
	sources := slices.Clone(h.sources)
	h.resumed = make(map[string]chan struct{}, len(sources))
	for i, source := range sources {
		resumed := make(chan struct{}, 1)
		h.resumed[source.Name()] = resumed
		runWG.Add(1)
		go func(index int, source ds.NewsSource, wg *sync.WaitGroup) {
			defer wg.Done()
			stagger := time.Duration(index) * 500 * time.Millisecond
			timer := time.NewTimer(stagger)
			select {
			case <-runCtx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			for runCtx.Err() == nil {
				items, report, err := h.fetchSource(runCtx, source, false)
				if runCtx.Err() != nil {
					return
				}
				wait := report.RetryAt.Sub(h.now())
				if err == nil {
					h.saveFetched(runCtx, source.Name(), items)
					wait = h.sourceInterval(runCtx, source.Name())
				}
				timer.Reset(wait)
			waiting:
				for {
					select {
					case <-runCtx.Done():
						timer.Stop()
						return
					case <-resumed:
						timer.Reset(h.sourceInterval(runCtx, source.Name()))
					case <-timer.C:
						break waiting
					}
				}
			}
		}(i, source, runWG)
	}
}

func sourceInterval(name string) time.Duration {
	if name == "tdx_unusual" {
		return 60 * time.Second // T2：交易时段每 60 秒采集一次（非交易时段源内不发请求）
	}
	if name == "eastmoney_notice" {
		return 90 * time.Second
	}
	if name == "cls_telegraph" {
		return 60 * time.Second // P10-A2：财联社电报温和轮询
	}
	if name == "cninfo_notice" {
		return 120 * time.Second // P10-A2：巨潮全市场公告
	}
	if strings.Contains(name, "rss") {
		return 60 * time.Second
	}
	if name == "okx_announce" {
		return 90 * time.Second
	}
	return 20 * time.Second
}

func (h *NewsHub) sourceInterval(ctx context.Context, name string) time.Duration {
	base := sourceInterval(name)
	if name != "eastmoney_101" && name != "eastmoney_102" && name != "sina_724" && name != "ths_724" {
		return base
	}
	open, err := h.store.IsTradingDay(ctx, h.now().In(shanghaiLocation()).Format("2006-01-02"))
	if err != nil || !open || !isNewsTradingSession(h.now()) {
		return 90 * time.Second
	}
	return base
}

func isNewsTradingSession(now time.Time) bool {
	local := now.In(shanghaiLocation())
	minutes := local.Hour()*60 + local.Minute()
	return minutes >= 9*60+15 && minutes <= 15*60+30
}

func shanghaiLocation() *time.Location {
	return newsShanghaiLocation
}

// fetchSource 按源串行检查与请求。手动修复和配置热更新也要遵守上游给出的重试时间。
func (h *NewsHub) fetchSource(ctx context.Context, source ds.NewsSource, manual bool) ([]ds.NewsItem, NewsSourceReport, error) {
	name := source.Name()
	lock, _ := h.fetchLocks.LoadOrStore(name, &sync.Mutex{})
	mu := lock.(*sync.Mutex)
	mu.Lock()
	defer mu.Unlock()
	var last NewsSourceReport
	h.mu.Lock()
	tryNow := manual || h.reenabled[name]
	delete(h.reenabled, name)
	resumed := h.resumed[name]
	for _, r := range h.reports {
		if r.Source == name {
			last = r
			break
		}
	}
	h.mu.Unlock()
	key := "news.restriction." + name
	if last.Source == "" {
		var saved newsRestriction
		if ok, err := h.store.LoadJSON(ctx, key, &saved); err == nil && ok && saved.Status != 0 {
			last = NewsSourceReport{Source: name, Error: (&ds.HTTPError{Status: saved.Status}).Error(),
				failures: saved.Failures, RetryAt: saved.RetryAt, NotBefore: saved.NotBefore}
			if newsLimited(saved.Status) {
				last.LimitStatus = saved.Status
				last.limits, last.limitUntil = max(saved.Limits, saved.Failures), saved.RetryAt.Add(time.Hour)
			}
			h.recordReport(last)
		}
	}
	if now := h.now(); now.Before(last.NotBefore) || (!tryNow && now.Before(last.RetryAt)) {
		return nil, last, errors.New(last.Error)
	}
	items, _, err := source.Fetch(ctx, "")
	report := NewsSourceReport{Source: name, Fetched: len(items)}
	if ctx.Err() != nil {
		report.Error = ctx.Err().Error()
		return nil, report, ctx.Err() // 调用方取消或关停不计为源失败。
	}
	now := h.now()
	// 短暂恢复后又拒绝访问的来源，保留一小时的退避记录。成功立即清除页面错误。
	if now.Before(last.limitUntil) {
		report.limits, report.limitUntil = last.limits, last.limitUntil
	}
	var status int
	if err != nil {
		report.Error = err.Error()
		var he *ds.HTTPError
		if errors.As(err, &he) {
			status = he.Status
			report.NotBefore = newsRetryAfter(now, he.RetryAfter)
		}
		// 只有连续同类失败才翻倍，超时后第一次被拒仍从 10 分钟开始。
		report.failures = 1
		if newsLimited(status) == (last.LimitStatus != 0) {
			report.failures += last.failures
		}
		attempt := report.failures
		if newsLimited(status) {
			report.LimitStatus = status
			report.limits++
			// 间歇性受限最多等 40 分钟，连续失败才逐步退到一天。
			attempt = max(attempt, min(report.limits, 3))
		}
		wait := newsRetryDelay(now, h.sourceInterval(ctx, name), attempt, err)
		report.RetryAt = now.Add(wait)
		if report.LimitStatus != 0 {
			report.limitUntil = report.RetryAt.Add(time.Hour)
		}
		if report.LimitStatus == 0 || report.limits == 1 {
			log.Printf("新闻源 %s 失败，%s 后重试：%v", name, wait, err)
		}
	}
	if report.LimitStatus != 0 || report.NotBefore.After(now) {
		_ = h.store.SaveJSON(ctx, key, newsRestriction{Status: status, Failures: report.failures, Limits: report.limits,
			RetryAt: report.RetryAt, NotBefore: report.NotBefore})
	} else if last.LimitStatus != 0 || !last.NotBefore.IsZero() {
		_ = h.store.SetSetting(ctx, key, "")
	}
	h.recordReport(report)
	if manual && err == nil && !last.RetryAt.IsZero() {
		select {
		case resumed <- struct{}{}:
		default:
		}
	}
	return items, report, err
}

func newsLimited(status int) bool {
	return status == http.StatusForbidden || status == http.StatusTooManyRequests
}

func newsRetryAfter(now time.Time, value string) time.Time {
	value = strings.TrimSpace(value)
	if seconds, err := strconv.ParseUint(value, 10, 32); err == nil {
		return now.Add(time.Duration(seconds) * time.Second)
	}
	at, _ := http.ParseTime(value)
	return at
}

// 普通失败从正常周期开始，最多退到 6 小时；拒绝访问或限流从 10 分钟开始，最多退到一天。
// Retry-After 是上游的下限，即使超过本地上限也不能提前请求。
func newsRetryDelay(now time.Time, base time.Duration, failures int, err error) time.Duration {
	ceiling := 6 * time.Hour
	var he *ds.HTTPError
	if errors.As(err, &he) && newsLimited(he.Status) {
		base = max(base, 10*time.Minute)
		ceiling = 24 * time.Hour
	}
	wait := min(ceiling, base<<min(failures-1, 12))
	if he != nil {
		wait = max(wait, newsRetryAfter(now, he.RetryAfter).Sub(now))
	}
	return wait
}

// recordReport 记下某个源最近一次轮询的结果（按源覆盖），数据健康据此判断资讯源是否在失败。
func (h *NewsHub) recordReport(r NewsSourceReport) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for i := range h.reports {
		if h.reports[i].Source == r.Source {
			h.reports[i] = r
			return
		}
	}
	h.reports = append(h.reports, r)
}

func (h *NewsHub) saveFetched(ctx context.Context, source string, items []ds.NewsItem) {
	h.prepareMu.Lock()
	defer h.prepareMu.Unlock()
	prepared := h.prepare(ctx, items)
	if len(prepared) == 0 {
		return
	}
	changed, err := h.store.SaveNewsChanges(ctx, prepared)
	if err != nil {
		log.Printf("新闻源 %s 写入失败：%v", source, err)
		return
	}
	h.fanoutChanged(changed)
}

// fanoutChanged 把新增或重要度上升的条目分发给 SSE 发布、突发推送与 LLM 标签；两条保存路径共用。
func (h *NewsHub) fanoutChanged(changed []ds.NewsItem) {
	// V6：重要度 ≥2 且有关联证券的资讯留档为信号（同一资讯簇对每只证券只记一次）。
	RecordNewsSignals(context.Background(), h.store, changed, h.now())
	h.mu.RLock()
	publish := h.publish
	push := h.push
	tagger := h.tagger
	h.mu.RUnlock()
	if publish != nil {
		for _, item := range changed {
			publish(item)
		}
	}
	if push != nil {
		for _, item := range changed {
			push.Submit(item)
		}
	}
	if tagger != nil {
		for _, item := range changed {
			tagger.Submit(item)
		}
	}
}

const (
	// newsClusterWindow：同一事件各来源的发布时间相差不超过它（相对簇里最早、最晚一条）。
	newsClusterWindow = 10 * time.Minute
	// newsClusterLookback：最多回看这么久的已有资讯找同一事件（实测同花顺 7×24 最晚的一条晚到约 1.5 小时）。
	newsClusterLookback = 2 * time.Hour
)

// newsGroup 是一个资讯簇：标题取第一条，发布时间记最早与最晚，按两端各放宽 newsClusterWindow 判断新条目是否同一事件。
type newsGroup struct {
	id, title   string
	first, last int64
	codes       []string
	sources     map[string]bool
}

func (g *newsGroup) span(ts int64) {
	g.first, g.last = min(g.first, ts), max(g.last, ts)
}

func (g newsGroup) near(ts int64) bool {
	w := newsClusterWindow.Milliseconds()
	return ts >= g.first-w && ts <= g.last+w
}

func (h *NewsHub) prepare(ctx context.Context, incoming []ds.NewsItem) []ds.NewsItem {
	now := h.now()
	// 已有的簇按“这批资讯的发布时间”往前看，而不是按现在往前看 10 分钟：有的源晚十几分钟才推送一条
	// （发布时间早），按现在算就找不到别的源先到的同一事件，只能另起一簇（v5-D：三部门通报 eastmoney_101 晚到 3 分钟）。
	since := now.Add(-newsClusterWindow).UnixMilli()
	for _, item := range incoming {
		if item.TS > 0 && item.TS-newsClusterWindow.Milliseconds() < since {
			since = item.TS - newsClusterWindow.Milliseconds()
		}
	}
	since = max(since, now.Add(-newsClusterLookback).UnixMilli())
	recent, _ := h.store.News(ctx, store.NewsQuery{SinceTS: since, Limit: 1000})
	wscnScored := map[int]bool{}
	recentIDs := make(map[string]bool, len(recent))
	groups := []newsGroup{}
	for _, item := range recent {
		if item.Source == "tdx_unusual" {
			continue // T2：异动新闻不参与跨源聚类与重要度回补
		}
		recentIDs[item.ID] = true
		found := -1
		for i := range groups {
			if groups[i].id == item.ClusterID && item.ClusterID != "" {
				found = i
				break
			}
		}
		if found >= 0 {
			groups[found].sources[sourceFamily(item.Source)] = true
			groups[found].codes = uniqueStrings(append(groups[found].codes, item.Codes...))
			groups[found].span(item.TS)
			if isWallstreetcnScoreTwo(item.NewsItem) {
				wscnScored[found] = true
			}
			continue
		}
		groups = append(groups, newsGroup{id: item.ClusterID, title: item.Title, first: item.TS, last: item.TS, codes: slices.Clone(item.Codes), sources: map[string]bool{sourceFamily(item.Source): true}})
		if isWallstreetcnScoreTwo(item.NewsItem) {
			wscnScored[len(groups)-1] = true
		}
	}
	keywords := h.keywords
	if raw, err := h.store.Setting(ctx, "news.keywords"); err == nil && raw != "" {
		var custom []string
		if json.Unmarshal([]byte(raw), &custom) == nil && len(custom) > 0 {
			replace := false
			if flag, ferr := h.store.Setting(ctx, "news.keywordsReplace"); ferr == nil {
				replace = strings.EqualFold(strings.TrimSpace(flag), "true")
			}
			if replace {
				keywords = custom
			} else {
				keywords = uniqueStrings(append(slices.Clone(keywords), custom...))
			}
		}
	}
	out := make([]ds.NewsItem, 0, len(incoming))
	interest := h.interestedCodes(ctx)
	groupIndexes := make([]int, 0, len(incoming))
	for _, item := range incoming {
		if item.TS == 0 {
			item.TS = now.UnixMilli()
		}
		if item.FirstSeen == 0 {
			item.FirstSeen = now.UnixMilli()
		}
		if item.Source == "tdx_unusual" {
			// T2：异动新闻 importance 固定 1、以稳定 ID 独立成簇，不计分加成、不跨源聚类，
			// 保证达不到突发推送阈值（全局 3 / 关联自选持仓 2）。
			item.Importance = 1
			item.ClusterID = item.ID
			out = append(out, item)
			groupIndexes = append(groupIndexes, -1)
			continue
		}
		// 库里的簇代码是入库时规范过的；新到条目也先按同一规则规范，否则写法不同（带前缀、空串）会被当成“代码不相交”。
		item.Codes = store.CanonicalNewsCodes(item.Codes)
		normalized := normalizeNewsTitle(item.Title)
		groupIndex := -1
		for i, g := range groups {
			if g.near(item.TS) && titlesCluster(normalized, normalizeNewsTitle(g.title), item.Codes, g.codes) {
				groupIndex = i
				break
			}
		}
		if groupIndex < 0 {
			hash := sha1.Sum([]byte(normalized + ":" + item.Source + ":" + strconv64(item.TS)))
			groupIndex = len(groups)
			groups = append(groups, newsGroup{id: "news:" + hex.EncodeToString(hash[:8]), title: item.Title, first: item.TS, last: item.TS, codes: slices.Clone(item.Codes), sources: map[string]bool{sourceFamily(item.Source): true}})
		} else {
			groups[groupIndex].sources[sourceFamily(item.Source)] = true
			groups[groupIndex].codes = uniqueStrings(append(groups[groupIndex].codes, item.Codes...))
			groups[groupIndex].span(item.TS)
		}
		if isWallstreetcnScoreTwo(item) {
			if wscnScored[groupIndex] && !recentIDs[item.ID] {
				// 同源同簇 10 分钟内已有 2 分条目：后续条目不再给源侧 2 分，只保留第一条。
				item.Importance = maxNewsInt(0, item.Importance-2)
				item.Tags = slices.DeleteFunc(slices.Clone(item.Tags), func(tag string) bool { return tag == "source:wallstreetcn_score_2" })
				item.Tags = append(item.Tags, "reason:wscn_cluster_dedup")
			} else {
				wscnScored[groupIndex] = true
			}
		}
		item.ClusterID = groups[groupIndex].id
		out = append(out, item)
		groupIndexes = append(groupIndexes, groupIndex)
	}
	for i := range out {
		if out[i].Source == "tdx_unusual" {
			continue // importance 已固定 1
		}
		out[i].Importance, out[i].Tags = scoreNews(out[i], keywords, len(groups[groupIndexes[i]].sources), hasNewsInterest(out[i], interest))
	}
	for groupIndex, group := range groups {
		maxImportance := 0
		for i, preparedGroup := range groupIndexes {
			if preparedGroup == groupIndex && out[i].Importance > maxImportance {
				maxImportance = out[i].Importance
			}
		}
		if maxImportance == 0 {
			continue
		}
		for _, record := range recent {
			if record.Source == "tdx_unusual" {
				continue
			}
			if record.ClusterID != group.id || record.Importance >= maxImportance {
				continue
			}
			updated := record.NewsItem
			updated.Importance = maxImportance
			updated.Codes = uniqueStrings(append(updated.Codes, group.codes...))
			updated.Tags = uniqueStrings(append(updated.Tags, "reason:cluster_importance"))
			out = append(out, updated)
		}
	}
	return out
}

// stockOnlyNewsKeywords 个股类关键词：仅命中这类关键词且未关联自选/持仓时，最多把条目抬到 2 分。
var stockOnlyNewsKeywords = map[string]bool{"减持": true, "问询函": true, "监管函": true, "业绩预告": true, "业绩预亏": true, "重大资产重组": true}

// newsDigestMarkers 汇总稿标题标记：这类稿件不给 3 分。
var newsDigestMarkers = []string{"要闻", "早报", "晚报", "复盘"}

func isWallstreetcnScoreTwo(item ds.NewsItem) bool {
	return item.Source == "wallstreetcn" && slices.Contains(item.Tags, "source:wallstreetcn_score_2")
}

func scoreNews(item ds.NewsItem, keywords []string, sourceCount int, securityInterest bool) (int, []string) {
	score := item.Importance
	tags := slices.Clone(item.Tags)
	text := strings.ToLower(item.Title + " " + item.Content)
	stockKeyword := false
	otherKeyword := false
	keywordHit := false
	for _, kw := range keywords {
		if !strings.Contains(text, strings.ToLower(kw)) {
			continue
		}
		if !keywordHit {
			keywordHit = true
			score++
			tags = append(tags, "reason:keyword:"+kw)
		}
		if stockOnlyNewsKeywords[kw] {
			stockKeyword = true
		} else {
			otherKeyword = true
		}
	}
	if securityInterest {
		score++
		tags = append(tags, "reason:security")
	}
	if sourceCount > 1 {
		score++
		tags = append(tags, "reason:multi_source")
	}
	if score > 3 {
		score = 3
	}
	if stockKeyword && !otherKeyword && !securityInterest && score > 2 {
		score = 2
		tags = append(tags, "reason:stock_keyword_cap")
	}
	if score > 2 {
		for _, marker := range newsDigestMarkers {
			if strings.Contains(item.Title, marker) {
				score = 2
				tags = append(tags, "reason:digest_cap")
				break
			}
		}
	}
	return score, uniqueStrings(tags)
}

func sourceFamily(source string) string {
	if source == "eastmoney_101" || source == "eastmoney_102" {
		return "eastmoney_724"
	}
	return source
}

func (h *NewsHub) interestedCodes(ctx context.Context) map[string]struct{} {
	now := h.now()
	h.mu.RLock()
	if h.interest != nil && now.Sub(h.interestAt) < 5*time.Minute {
		cached := h.interest
		h.mu.RUnlock()
		return cached
	}
	h.mu.RUnlock()
	set := map[string]struct{}{}
	failed := false
	if watched, err := h.store.StockWatched(ctx); err == nil {
		for _, item := range watched {
			set[item.Code] = struct{}{}
		}
	} else {
		failed = true
	}
	if portfolios, err := h.store.Portfolios(ctx); err == nil {
		for _, portfolio := range portfolios {
			for _, item := range portfolio.Items {
				set[item.Code] = struct{}{}
			}
		}
	} else {
		failed = true
	}
	if failed {
		h.mu.RLock()
		cached := h.interest
		h.mu.RUnlock()
		if cached != nil {
			return cached
		}
		return set
	}
	h.mu.Lock()
	h.interest, h.interestAt = set, now
	h.mu.Unlock()
	return set
}

// Interested 判断资讯是否关联自选或持仓（复用五分钟缓存），供实时推送标记“与我相关”。
func (h *NewsHub) Interested(ctx context.Context, item ds.NewsItem) bool {
	if h == nil || h.store == nil || len(item.Codes) == 0 {
		return false
	}
	return hasNewsInterest(item, h.interestedCodes(ctx))
}

func hasNewsInterest(item ds.NewsItem, interest map[string]struct{}) bool {
	for _, code := range item.Codes {
		if _, ok := interest[code]; ok {
			return true
		}
	}
	return false
}
func defaultNewsKeywords() []string {
	return []string{"央行", "降准", "降息", "加息", "国常会", "证监会", "立案", "停牌", "退市", "战争", "制裁", "关税", "非农", "CPI", "FOMC", "ETF获批", "交易所被盗", "减持", "重大资产重组", "业绩预亏", "业绩预告", "被立案", "问询函", "监管函", "*ST", "暂停上市", "破产", "熔断", "涨停潮", "跌停潮"}
}
func normalizeNewsTitle(s string) string {
	s = strings.TrimSpace(s)
	if head := ds.NewsHeadline(s); head != "" {
		s = head // 库里已有的“【标题】正文”式旧标题也按【】里的标题比较
	}
	runes := []rune(s)
	for i, r := range runes {
		prefix := string(runes[:i])
		if (r == ':' || r == '：') && i > 0 && i <= 4 && newsTitlePrefix(prefix) {
			runes = runes[i+1:]
			break
		}
	}
	var b strings.Builder
	for _, r := range runes {
		if unicode.IsPunct(r) || unicode.IsSpace(r) {
			continue
		}
		b.WriteRune(r)
	}
	return strings.Trim(b.String(), "【】")
}

func newsTitlePrefix(prefix string) bool {
	switch prefix {
	case "快讯", "突发", "消息", "简讯", "直播", "市场":
		return true
	default:
		return false
	}
}
func jaccard(a, b string) float64 {
	if a == "" || b == "" {
		return 0
	}
	for _, pair := range [][2]string{{"上调", "下调"}, {"涨", "跌"}, {"增", "减"}, {"买入", "卖出"}} {
		if strings.Contains(a, pair[0]) != strings.Contains(b, pair[0]) || strings.Contains(a, pair[1]) != strings.Contains(b, pair[1]) {
			return 0
		}
	}
	for _, word := range []string{"不", "未", "否认", "暂停", "终止"} {
		if strings.Contains(a, word) != strings.Contains(b, word) {
			return 0
		}
	}
	sa, sb := titleBigrams(a), titleBigrams(b)
	if len(sa) == 0 || len(sb) == 0 {
		return 0
	}
	same := 0
	for r := range sa {
		if sb[r] {
			same++
		}
	}
	return float64(same) / float64(len(sa)+len(sb)-same)
}

func titlesCluster(a, b string, codesA, codesB []string) bool {
	if a == "" || b == "" || disjointCodes(codesA, codesB) {
		return false
	}
	if a == b {
		return true
	}
	sa, sb := titleBigrams(a), titleBigrams(b)
	if len(sa) == 0 || len(sb) == 0 {
		return false
	}
	common := 0
	for pair := range sa {
		if sb[pair] {
			common++
		}
	}
	j := float64(common) / float64(len(sa)+len(sb)-common)
	runesA, runesB := []rune(a), []rune(b)
	ratio := float64(minNewsInt(len(runesA), len(runesB))) / float64(maxNewsInt(len(runesA), len(runesB)))
	overlap := float64(common) / float64(minNewsInt(len(sa), len(sb)))
	return j >= 0.8 || (overlap >= 0.85 && ratio >= 0.6)
}

func titleBigrams(value string) map[string]bool {
	set := map[string]bool{}
	runes := []rune(value)
	for i := 0; i+1 < len(runes); i++ {
		set[string(runes[i:i+2])] = true
	}
	return set
}

func disjointCodes(a, b []string) bool {
	if len(a) == 0 || len(b) == 0 {
		return false
	}
	set := make(map[string]struct{}, len(a))
	for _, code := range a {
		set[code] = struct{}{}
	}
	for _, code := range b {
		if _, ok := set[code]; ok {
			return false
		}
	}
	return true
}

func minNewsInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxNewsInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
func strconv64(v int64) string { return time.UnixMilli(v).UTC().Format(time.RFC3339Nano) }
func uniqueStrings(in []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, v := range in {
		if v != "" && !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}
