package job

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/plugin/ext"
	"market-thermometer/internal/store"
)

// T2：专题数据集同步（插件协议 v2 的 dataset_source，首个提供方是同花顺金融数据插件 ths-finance）。
// 宿主定期向插件取涨停 / 跌停 / 炸板池、连板天梯、涨停统计和当日全市场异动原因，整体替换进 mt.db；
// 板块列表与成分每天最多同步一次、慢速翻页。插件只返回数据，入库由宿主做。
//
// 显示与否只看这里的内存状态（DatasetAvailable）：提供方已挂载、没有报“未配置”、这个数据集没有报“未授权”，
// 并且本进程里已经成功同步过一次。库里的旧数据不算数（卸载插件或清掉 Key 后行还在），重启后在第一次同步成功前一律隐藏。
// 标准错误码：-32001 未配置 → 整个提供方隐藏；-32002 未授权 → 只隐藏这个数据集（宿主 24 小时后再试）；
// -32004 不支持 → 这个数据集隐藏；限流 / 上游不可用 → 保留上次结果，这一轮停下，等插件侧冷却结束。

// 宿主使用的数据集。
const (
	DatasetLimitUp    = "cn.limit_up_pool"
	DatasetLimitDown  = "cn.limit_down_pool"
	DatasetLimitBreak = "cn.limit_break_pool"
	DatasetLadder     = "cn.limit_ladder"
	DatasetStats      = "cn.limit_stats"
	DatasetAnomaly    = "cn.anomaly_reason"
	DatasetBoardList  = "cn.board_list"
	DatasetBoardMembs = "cn.board_members"
)

// 数据集同步状态。
const (
	DatasetOK            = "ok"
	DatasetNotConfigured = "not_configured"
	DatasetUnauthorized  = "unauthorized"
	DatasetUnsupported   = "unsupported"
	DatasetFailed        = "error"
)

const (
	dsSessionEvery   = 5 * time.Minute  // 盘中每 5 分钟一轮
	dsOffEvery       = 10 * time.Minute // 盘外（午休、收盘后还没取到定稿）的间隔
	dsRetryEvery     = 30 * time.Minute // 未授权、不支持时的重试间隔；盘外失败后的重试间隔（盘中失败照常 5 分钟一轮）
	dsConfigEvery    = 2 * time.Minute  // 未配置时的复查间隔（插件本地直接返回，不请求上游）
	dsListEvery      = 10 * time.Minute // 重新读取插件声明的数据集
	dsBoardEvery     = 24 * time.Hour   // 板块与成分每天最多一次
	dsBoardGap       = 6 * time.Second  // 板块成分逐个慢速拉取
	dsMaxPages       = 30               // 单次拉取最多翻页数
	dsTick           = 30 * time.Second
	dsFetchTimeout   = 60 * time.Second
	dsStockMemoTTL   = 6 * time.Hour // 个股异动原因区间拉取的记忆时长
	dsStockHistDays  = 30
	dsStockMemoLimit = 500
	// 补取失败后多久内不再发起：看盘页会按 pending 轮询，失败不记的话每次轮询都会再发一轮请求，
	// 上游出错时一只股票就可能凑满宿主的“连续 5 次不可用”，让整个插件冷却 10 分钟。
	dsStockFailTTL = 2 * time.Minute
)

var limitDatasets = map[string]string{
	DatasetLimitUp: store.LimitKindUp, DatasetLimitDown: store.LimitKindDown,
	DatasetLimitBreak: store.LimitKindBreak, DatasetLadder: store.LimitKindLadder,
}

// DatasetStatus 是一个数据集最近一次同步的结果。
type DatasetStatus struct {
	ID       string    `json:"id"`
	Provider string    `json:"provider"`
	Status   string    `json:"status"`
	Date     string    `json:"date,omitempty"` // 最近一次成功同步的交易日（按天的数据集）
	Rows     int       `json:"rows"`
	AsOf     int64     `json:"asOf,omitempty"` // 插件给的数据时间（Unix 毫秒）
	SyncedAt time.Time `json:"syncedAt,omitempty"`
	Final    bool      `json:"final,omitempty"` // 收盘后取到的（当天不再变）
	Error    string    `json:"error,omitempty"`
}

// DatasetSyncSnapshot 是同步器的整体状态（数据健康页用）。
type DatasetSyncSnapshot struct {
	Providers     []string                 `json:"providers"`
	NotConfigured map[string]string        `json:"notConfigured,omitempty"`
	Datasets      map[string]DatasetStatus `json:"datasets"`
	BoardsAt      time.Time                `json:"boardsAt,omitempty"`
}

// DatasetSync 维护专题数据集的同步。
type DatasetSync struct {
	store   *store.Store
	now     func() time.Time
	logf    func(string, ...any)
	sources func() []string                                 // 已挂载的 dataset_source 名称
	build   func(name string) (ds.DatasetSource, error)     // 按名称构造
	session func(ctx context.Context, now time.Time) bool   // 交易时段（含交易日判断）
	gap     time.Duration                                   // 板块成分拉取间隔（测试置 0）
	onSync  func()                                          // 一轮同步写入了新数据后回调（首页缓存失效）
	day     func(ctx context.Context, now time.Time) string // 当前应显示的交易日
	trading func(ctx context.Context, date string) (bool, error)

	// lazy 为 true（-schedule=false）时，后台循环在有人打开首页或看盘页之前什么也不做（Wake 之后才开始）。
	lazy  bool
	awake atomic.Bool

	runMu   sync.Mutex // 串行化按天的同步轮次
	boardMu sync.Mutex // 串行化板块同步（耗时长，单独一把锁，不挡按天的轮次）

	mu            sync.Mutex
	lists         map[string][]ds.DatasetInfo // 提供方 → 声明的数据集
	listedAt      time.Time
	notConfigured map[string]string
	status        map[string]DatasetStatus
	lastRound     time.Time
	lastFail      time.Time
	boardsAt      time.Time
	boardsBusy    bool
	stockMemo     map[string]time.Time
	stockFlight   map[string]bool
	stockFail     map[string]time.Time // 补取失败的时刻：短时间内不再发起（见 dsStockFailTTL）
}

// NewDatasetSync 创建同步器（不启动；Run 在后台循环）。
func NewDatasetSync(st *store.Store) *DatasetSync {
	d := &DatasetSync{
		store: st, now: time.Now, logf: log.Printf,
		sources: ds.EnabledDatasets, // 停用的插件（如同花顺）按没装处理
		build:   func(name string) (ds.DatasetSource, error) { return ds.BuildDataset(name, ds.Env{}) },
		gap:     dsBoardGap,
		status:  map[string]DatasetStatus{}, notConfigured: map[string]string{},
		stockMemo: map[string]time.Time{}, stockFlight: map[string]bool{}, stockFail: map[string]time.Time{},
	}
	d.trading = st.IsTradingDay
	d.session = func(ctx context.Context, now time.Time) bool {
		if !ds.InCNTradingSession(now) {
			return false
		}
		open, err := d.trading(ctx, now.In(ds.Shanghai).Format(time.DateOnly))
		return err != nil || open
	}
	d.day = d.displayDay
	return d
}

// SetLazy 设为懒启动：后台循环等到第一次 Wake 才开始同步（不启用定时任务时用）。
func (d *DatasetSync) SetLazy(lazy bool) { d.lazy = lazy }

// Wake 标记有人在看依赖专题数据的页面；懒启动模式下从此开始同步。
func (d *DatasetSync) Wake() {
	if d != nil {
		d.awake.Store(true)
	}
}

// SetClock 替换时钟（测试用）。
func (d *DatasetSync) SetClock(now func() time.Time) { d.now = now }

// SetOnSync 设置一轮同步写入新数据后的回调。
func (d *DatasetSync) SetOnSync(fn func()) {
	d.mu.Lock()
	d.onSync = fn
	d.mu.Unlock()
}

// displayDay：交易日 09:25 之后显示当天，否则显示上一个交易日。
func (d *DatasetSync) displayDay(ctx context.Context, now time.Time) string {
	local := now.In(ds.Shanghai)
	today := local.Format(time.DateOnly)
	if local.Hour()*100+local.Minute() >= 925 {
		if open, err := d.trading(ctx, today); err == nil && open {
			return today
		}
	}
	prev, err := d.store.PrevTradingDay(ctx, today)
	if err != nil || prev == "" {
		return today
	}
	return prev
}

// DisplayDay 返回当前应显示的交易日。
func (d *DatasetSync) DisplayDay(ctx context.Context) string { return d.day(ctx, d.now()) }

// Run 后台循环，直到 ctx 结束。
func (d *DatasetSync) Run(ctx context.Context) {
	t := time.NewTicker(dsTick)
	defer t.Stop()
	for {
		d.Step(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Step 判断这一刻要不要同步，要的话跑一轮（测试直接调用）。
func (d *DatasetSync) Step(ctx context.Context) {
	if len(d.sources()) == 0 || d.lazy && !d.awake.Load() {
		return
	}
	now := d.now()
	if d.dueRound(ctx, now) {
		d.Round(ctx)
	}
	if d.dueBoards(ctx, now) {
		go d.syncBoards(ctx)
	}
}

func (d *DatasetSync) dueRound(ctx context.Context, now time.Time) bool {
	d.mu.Lock()
	last, lastFail := d.lastRound, d.lastFail
	st, ok := d.status[DatasetLimitUp]
	d.mu.Unlock()
	if last.IsZero() {
		return true
	}
	gap := dsOffEvery
	switch {
	case ok && st.Status == DatasetNotConfigured:
		gap = dsConfigEvery
	case ok && (st.Status == DatasetUnauthorized || st.Status == DatasetUnsupported):
		gap = dsRetryEvery
	case d.session(ctx, now):
		// 盘中临时失败（限流、上游 504、超时）后也按 5 分钟节奏再试：T3 实测（2026-12-18）同花顺上游 09:55 前后连续返回 504，
		// 按 30 分钟重试时首页卡在盘中停在旧数据上 30 分钟。冷却期内插件和宿主都在本地直接返回，不会多打上游。
		gap = dsSessionEvery
	case ok && st.Status != DatasetOK, !lastFail.Before(last):
		gap = dsRetryEvery
	case ok && st.Date == d.day(ctx, now) && st.Final:
		return false // 盘外且显示日已有收盘后的版本
	}
	return now.Sub(last) >= gap
}

func (d *DatasetSync) dueBoards(ctx context.Context, now time.Time) bool {
	if d.session(ctx, now) {
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.boardsBusy || !d.boardsAt.IsZero() && now.Sub(d.boardsAt) < dsBoardEvery {
		return false
	}
	d.boardsBusy = true
	return true
}

// providerFor 返回声明了这个数据集的第一个提供方（按名称排序）；没有时为 nil。
func (d *DatasetSync) providerFor(ctx context.Context, id string) (ds.DatasetSource, string) {
	d.refreshLists(ctx)
	d.mu.Lock()
	names := make([]string, 0, len(d.lists))
	for name := range d.lists {
		names = append(names, name)
	}
	lists := d.lists
	d.mu.Unlock()
	sort.Strings(names)
	for _, name := range names {
		for _, info := range lists[name] {
			if info.ID == id {
				src, err := d.build(name)
				if err != nil {
					return nil, ""
				}
				return src, name
			}
		}
	}
	return nil, ""
}

// refreshLists 每 10 分钟重新读一次各提供方声明的数据集。未配置的提供方记下来（整块隐藏）。
func (d *DatasetSync) refreshLists(ctx context.Context) {
	names := d.sources()
	d.mu.Lock()
	ttl := dsListEvery
	if len(d.notConfigured) > 0 {
		ttl = dsConfigEvery // 有提供方未配置：填好 Key 后尽快重新列出数据集
	}
	fresh := d.lists != nil && d.now().Sub(d.listedAt) < ttl && sameKeys(d.lists, names)
	d.mu.Unlock()
	if fresh {
		return
	}
	lists := map[string][]ds.DatasetInfo{}
	notConf := map[string]string{}
	for _, name := range names {
		src, err := d.build(name)
		if err != nil {
			continue
		}
		cctx, cancel := context.WithTimeout(ctx, dsFetchTimeout)
		infos, err := src.Datasets(cctx)
		cancel()
		switch {
		case errors.Is(err, ext.ErrNotConfigured):
			notConf[name] = err.Error()
		case err != nil:
			d.logf("专题数据：读取 %s 的数据集列表失败：%v", name, err)
		default:
			lists[name] = infos
		}
	}
	d.mu.Lock()
	d.lists, d.listedAt, d.notConfigured = lists, d.now(), notConf
	d.mu.Unlock()
}

// firstNotConfigured 返回一个仍挂载、但报了未配置的提供方。
func (d *DatasetSync) firstNotConfigured() (string, string, bool) {
	names := d.sources()
	sort.Strings(names)
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, name := range names {
		if msg, ok := d.notConfigured[name]; ok {
			return name, msg, true
		}
	}
	return "", "", false
}

func sameKeys(m map[string][]ds.DatasetInfo, names []string) bool {
	if len(m) > len(names) {
		return false
	}
	for _, n := range names {
		if _, ok := m[n]; !ok {
			return false
		}
	}
	return true
}

// fetchAll 翻页取完一次请求的全部行。
func fetchAll(ctx context.Context, src ds.DatasetSource, req ds.DatasetRequest) ([]ds.DatasetRow, int64, error) {
	var rows []ds.DatasetRow
	var asOf int64
	seen := map[string]bool{}
	for page := 0; page < dsMaxPages; page++ {
		cctx, cancel := context.WithTimeout(ctx, dsFetchTimeout)
		res, err := src.Fetch(cctx, req)
		cancel()
		if err != nil {
			return nil, 0, err
		}
		rows = append(rows, res.Rows...)
		asOf = max(asOf, res.AsOf)
		if res.NextCursor == "" || seen[res.NextCursor] {
			return rows, asOf, nil
		}
		seen[res.NextCursor] = true
		req.Cursor = res.NextCursor
	}
	return rows, asOf, nil
}

// classify 把一次拉取的错误换成数据集状态；stop 表示这一轮要停下（未配置、限流、上游不可用）。
func classify(err error) (status string, stop bool) {
	switch {
	case errors.Is(err, ext.ErrNotConfigured):
		return DatasetNotConfigured, true
	case errors.Is(err, ext.ErrUnauthorized):
		return DatasetUnauthorized, false
	case errors.Is(err, ds.ErrNotSupported), errors.Is(err, ext.ErrMethodNotFound):
		return DatasetUnsupported, false
	case errors.Is(err, ext.ErrRateLimited), errors.Is(err, ext.ErrUpstreamDown):
		return DatasetFailed, true
	}
	return DatasetFailed, false
}

// Round 跑一轮按天的数据集同步（涨跌停池、连板天梯、涨停统计、当日异动原因）。
func (d *DatasetSync) Round(ctx context.Context) {
	d.runMu.Lock()
	defer d.runMu.Unlock()
	now := d.now()
	local := now.In(ds.Shanghai)
	day := d.day(ctx, now)
	today := local.Format(time.DateOnly)
	final := day != today || local.Hour()*100+local.Minute() >= 1505
	wrote, failed := false, false
	d.mu.Lock()
	d.lastRound = now
	d.mu.Unlock()

	run := func(id string, fetch func(src ds.DatasetSource, provider string) (int, int64, error)) bool {
		src, provider := d.providerFor(ctx, id)
		if src == nil {
			// 提供方未配置（连数据集都列不出）：记为未配置，这一轮停下，2 分钟后再看（填好 Key 后很快就能取到）。
			if name, msg, nc := d.firstNotConfigured(); nc {
				d.setStatus(DatasetStatus{ID: id, Provider: name, Status: DatasetNotConfigured, SyncedAt: now, Error: msg})
				return false
			}
			// 没有提供方声明这个数据集：记为不支持，页面不显示、也不再等。
			d.setStatus(DatasetStatus{ID: id, Status: DatasetUnsupported, SyncedAt: now})
			return true
		}
		// 不预先拦“未配置”：插件侧会直接在本地返回 -32001（不请求上游），填好 Key 后下一轮就能取到。
		n, asOf, err := fetch(src, provider)
		if err != nil {
			st, stop := classify(err)
			if st == DatasetNotConfigured {
				d.mu.Lock()
				d.notConfigured[provider] = err.Error()
				d.mu.Unlock()
			}
			d.recordFailure(id, provider, st, err, now)
			failed = true
			return !stop
		}
		wrote = true
		d.mu.Lock()
		delete(d.notConfigured, provider)
		d.mu.Unlock()
		d.setStatus(DatasetStatus{ID: id, Provider: provider, Status: DatasetOK, Date: day, Rows: n, AsOf: asOf, SyncedAt: now, Final: final})
		return true
	}

	ids := []string{DatasetLimitUp, DatasetLimitDown, DatasetLimitBreak, DatasetLadder}
	for _, id := range ids {
		kind := limitDatasets[id]
		if !run(id, func(src ds.DatasetSource, provider string) (int, int64, error) {
			rows, asOf, err := fetchAll(ctx, src, ds.DatasetRequest{Dataset: id, Date: day})
			if err != nil {
				return 0, 0, err
			}
			pool := limitRows(rows, day)
			return len(pool), asOf, d.store.ReplaceLimitPool(ctx, day, kind, provider, pool, now.UnixMilli())
		}) {
			d.finishRound(wrote, failed, now)
			return
		}
	}
	if !run(DatasetStats, func(src ds.DatasetSource, provider string) (int, int64, error) {
		rows, asOf, err := fetchAll(ctx, src, ds.DatasetRequest{Dataset: DatasetStats, Date: day})
		if err != nil {
			return 0, 0, err
		}
		stats := statsRows(rows, provider, now.UnixMilli())
		return len(stats), asOf, d.store.UpsertLimitStats(ctx, stats)
	}) {
		d.finishRound(wrote, failed, now)
		return
	}
	// 全市场异动原因只有“当天”：显示日不是今天（盘前、休市）时不取，保留上次结果；从没取过时记为可用但没有当天的数据
	// （Date 为空：首页不合并，看盘页的个股区间异动原因照常可取）。
	if day != today {
		if src, provider := d.providerFor(ctx, DatasetAnomaly); src != nil {
			d.mu.Lock()
			if _, ok := d.status[DatasetAnomaly]; !ok {
				d.status[DatasetAnomaly] = DatasetStatus{ID: DatasetAnomaly, Provider: provider, Status: DatasetOK, SyncedAt: now}
			}
			d.mu.Unlock()
		}
	} else {
		run(DatasetAnomaly, func(src ds.DatasetSource, provider string) (int, int64, error) {
			rows, asOf, err := fetchAll(ctx, src, ds.DatasetRequest{Dataset: DatasetAnomaly, Date: day})
			if err != nil {
				return 0, 0, err
			}
			list := anomalyRows(rows, day)
			return len(list), asOf, d.store.ReplaceAnomaliesOn(ctx, day, provider, list, now.UnixMilli())
		})
	}
	d.finishRound(wrote, failed, now)
}

func (d *DatasetSync) finishRound(wrote, failed bool, now time.Time) {
	d.mu.Lock()
	if failed {
		d.lastFail = now
	}
	cb := d.onSync
	d.mu.Unlock()
	if wrote && cb != nil {
		cb()
	}
}

func (d *DatasetSync) setStatus(st DatasetStatus) {
	d.mu.Lock()
	d.status[st.ID] = st
	d.mu.Unlock()
}

// recordFailure 记下失败；限流与上游不可用只记错误，保留上次成功的日期与状态（页面继续显示上次的数据）。
func (d *DatasetSync) recordFailure(id, provider, status string, err error, now time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()
	prev, ok := d.status[id]
	msg := truncateStr(err.Error(), 300)
	if status == DatasetFailed && ok && prev.Status == DatasetOK && prev.Provider == provider {
		prev.Error = msg
		d.status[id] = prev
		return
	}
	d.status[id] = DatasetStatus{ID: id, Provider: provider, Status: status, SyncedAt: now, Error: msg}
	if status == DatasetFailed {
		d.logf("专题数据：%s 同步失败：%s", id, msg)
	}
}

func (d *DatasetSync) forget(id string) {
	d.mu.Lock()
	delete(d.status, id)
	d.mu.Unlock()
}

// DatasetAvailable 判断一个数据集现在能不能显示：提供方仍挂载、没报未配置、最近一次同步成功。
func (d *DatasetSync) DatasetAvailable(id string) (DatasetStatus, bool) {
	if d == nil {
		return DatasetStatus{}, false
	}
	d.mu.Lock()
	st, ok := d.status[id]
	_, nc := d.notConfigured[st.Provider]
	d.mu.Unlock()
	if !ok || nc || st.Status != DatasetOK || !slices.Contains(d.sources(), st.Provider) {
		return DatasetStatus{}, false
	}
	return st, true
}

// Pending 表示有专题数据插件挂载、但这个数据集还没同步过（刚启动或懒启动刚被唤醒），页面可以稍后再取。
func (d *DatasetSync) Pending(id string) bool {
	if d == nil || len(d.sources()) == 0 {
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	_, ok := d.status[id]
	return !ok
}

// Snapshot 返回整体状态（数据健康页用）。
func (d *DatasetSync) Snapshot() DatasetSyncSnapshot {
	if d == nil {
		return DatasetSyncSnapshot{}
	}
	names := d.sources()
	d.mu.Lock()
	defer d.mu.Unlock()
	out := DatasetSyncSnapshot{Providers: names, Datasets: map[string]DatasetStatus{}, BoardsAt: d.boardsAt}
	for id, st := range d.status {
		if slices.Contains(names, st.Provider) {
			out.Datasets[id] = st
		}
	}
	for name, msg := range d.notConfigured {
		if slices.Contains(names, name) {
			if out.NotConfigured == nil {
				out.NotConfigured = map[string]string{}
			}
			out.NotConfigured[name] = msg
		}
	}
	return out
}

// syncBoards 同步板块列表与成分（概念、行业两类；成分逐个慢速拉取）。只在盘外跑，开盘时中止，收盘后从头再来。
// 取到了板块列表（成功或明确失败）就算这一天做过，24 小时内不重复；没有提供方或未配置时不算。
func (d *DatasetSync) syncBoards(ctx context.Context) {
	d.boardMu.Lock()
	defer d.boardMu.Unlock()
	now := d.now()
	done := false
	defer func() {
		d.mu.Lock()
		d.boardsBusy = false
		if done {
			d.boardsAt = now
		}
		d.mu.Unlock()
	}()
	src, provider := d.providerFor(ctx, DatasetBoardList)
	if src == nil {
		d.forget(DatasetBoardList)
		return
	}
	var boards []store.ThsBoard
	seen := map[string]bool{}
	var asOf int64
	for _, cat := range []string{"concept", "industry"} {
		rows, a, err := fetchAll(ctx, src, ds.DatasetRequest{Dataset: DatasetBoardList, Params: map[string]string{"category": cat}})
		if err != nil {
			st, _ := classify(err)
			d.recordFailure(DatasetBoardList, provider, st, err, now)
			done = st != DatasetNotConfigured
			return
		}
		asOf = max(asOf, a)
		for _, r := range rows {
			b := store.ThsBoard{ID: rowStr(r, "boardId"), Name: rowStr(r, "name"), Category: rowStr(r, "category")}
			if b.Category == "" {
				b.Category = cat
			}
			if b.ID != "" && b.Name != "" && !seen[b.ID] {
				seen[b.ID] = true
				boards = append(boards, b)
			}
		}
	}
	done = true
	if len(boards) == 0 {
		d.recordFailure(DatasetBoardList, provider, DatasetFailed, errors.New("插件返回的板块列表为空"), now)
		return
	}
	if err := d.store.ReplaceThsBoards(ctx, provider, boards, now.UnixMilli()); err != nil {
		d.recordFailure(DatasetBoardList, provider, DatasetFailed, err, now)
		return
	}
	d.setStatus(DatasetStatus{ID: DatasetBoardList, Provider: provider, Status: DatasetOK, Rows: len(boards), AsOf: asOf, SyncedAt: now})
	msrc, mprov := d.providerFor(ctx, DatasetBoardMembs)
	if msrc == nil || mprov != provider {
		return
	}
	synced := 0
	for i, b := range boards {
		if ctx.Err() != nil {
			return
		}
		if d.session(ctx, d.now()) {
			done = false // 开盘了：让出给按天的同步，收盘后从头再来
			return
		}
		if i > 0 && d.gap > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(d.gap):
			}
		}
		rows, _, err := fetchAll(ctx, msrc, ds.DatasetRequest{Dataset: DatasetBoardMembs, Params: map[string]string{"boardId": b.ID}})
		if err != nil {
			st, stop := classify(err)
			d.recordFailure(DatasetBoardMembs, provider, st, err, now)
			if stop || st == DatasetUnauthorized || st == DatasetUnsupported {
				return
			}
			continue
		}
		members := make([]store.ThsBoardMember, 0, len(rows))
		for _, r := range rows {
			if id := rowStr(r, "boardId"); id != "" && id != b.ID {
				continue
			}
			members = append(members, store.ThsBoardMember{Code: rowStr(r, "code"), Name: rowStr(r, "name")})
		}
		if err := d.store.ReplaceThsBoardMembers(ctx, b.ID, members, d.now().UnixMilli()); err != nil {
			d.recordFailure(DatasetBoardMembs, provider, DatasetFailed, err, now)
			return
		}
		synced++
	}
	d.setStatus(DatasetStatus{ID: DatasetBoardMembs, Provider: provider, Status: DatasetOK, Rows: synced, SyncedAt: d.now()})
}

// RequestStockHistory 在后台补取一只股票近 30 天的异动原因（打开看盘页时调用；同一只 6 小时内只取一次）。
// 返回 true 表示这只股票的补取刚开始或还在进行（结果稍后才进库）：看盘页据此过几秒再取，
// 免得第一次打开时看不到异动原因（T3 实测：补取要翻 10 段左右，用时 7–20 秒）。
func (d *DatasetSync) RequestStockHistory(code string) bool {
	if d == nil {
		return false
	}
	if _, ok := d.DatasetAvailable(DatasetAnomaly); !ok {
		return false
	}
	now := d.now()
	d.mu.Lock()
	if d.stockFlight[code] {
		d.mu.Unlock()
		return true
	}
	if at, ok := d.stockMemo[code]; ok && now.Sub(at) < dsStockMemoTTL {
		d.mu.Unlock()
		return false
	}
	if at, ok := d.stockFail[code]; ok && now.Sub(at) < dsStockFailTTL {
		d.mu.Unlock()
		return false
	}
	if len(d.stockMemo) >= dsStockMemoLimit {
		d.stockMemo = map[string]time.Time{}
	}
	d.stockFlight[code] = true
	d.mu.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		ok := d.fetchStockHistory(ctx, code)
		d.mu.Lock()
		delete(d.stockFlight, code)
		if ok {
			d.stockMemo[code] = d.now()
			delete(d.stockFail, code)
		} else {
			if len(d.stockFail) >= dsStockMemoLimit {
				d.stockFail = map[string]time.Time{}
			}
			d.stockFail[code] = d.now()
		}
		d.mu.Unlock()
	}()
	return true
}

func (d *DatasetSync) fetchStockHistory(ctx context.Context, code string) bool {
	src, provider := d.providerFor(ctx, DatasetAnomaly)
	if src == nil {
		return false
	}
	local := d.now().In(ds.Shanghai)
	req := ds.DatasetRequest{Dataset: DatasetAnomaly, From: local.AddDate(0, 0, -dsStockHistDays).Format(time.DateOnly), To: local.Format(time.DateOnly),
		Params: map[string]string{"code": code}}
	rows, _, err := fetchAll(ctx, src, req)
	if err != nil {
		if st, _ := classify(err); st != DatasetFailed {
			d.recordFailure(DatasetAnomaly, provider, st, err, d.now()) // 未授权、不支持、未配置：隐藏异动原因
			return true                                                 // 6 小时内不再试
		}
		return false
	}
	list := anomalyRows(rows, "")
	kept := list[:0]
	for _, a := range list {
		if a.Code == code {
			kept = append(kept, a)
		}
	}
	if err := d.store.UpsertAnomalies(ctx, provider, kept, d.now().UnixMilli()); err != nil {
		d.logf("专题数据：保存 %s 的异动原因失败：%v", code, err)
		return false
	}
	return true
}

// ---- 行转换（行已由宿主按 schema 清洗：键只会是 schema 字段，类型已校验）----

func rowStr(r ds.DatasetRow, k string) string {
	s, _ := r[k].(string)
	return s
}

func rowF(r ds.DatasetRow, k string) *float64 {
	if v, ok := r[k].(float64); ok {
		return &v
	}
	return nil
}

func rowI(r ds.DatasetRow, k string) *int64 {
	if v, ok := r[k].(int64); ok {
		return &v
	}
	return nil
}

// limitRows：行日期一律用请求的交易日（插件给错日期的行丢弃）。
func rowB(r ds.DatasetRow, k string) *bool {
	if v, ok := r[k].(bool); ok {
		return &v
	}
	return nil
}

func limitRows(rows []ds.DatasetRow, day string) []store.LimitPoolRow {
	out := make([]store.LimitPoolRow, 0, len(rows))
	for _, r := range rows {
		if dt := rowStr(r, "date"); dt != "" && dt != day {
			continue
		}
		out = append(out, store.LimitPoolRow{
			Date: day, Code: rowStr(r, "code"), Name: rowStr(r, "name"), Reason: rowStr(r, "reason"),
			FirstTime: rowStr(r, "firstTime"), LastTime: rowStr(r, "lastTime"), SealAmount: rowF(r, "sealAmount"),
			BoardText: rowStr(r, "boardText"), BoardCount: rowI(r, "boardCount"), OpenCount: rowI(r, "openCount"),
			ChangePct: rowF(r, "changePct"), Price: rowF(r, "price"), Amount: rowF(r, "amount"), Turnover: rowF(r, "turnover"), FloatMv: rowF(r, "floatMv"),
			MaxSealAmount: rowF(r, "maxSealAmount"), IsST: rowB(r, "isSt"), IsNew: rowB(r, "isNew"), SealNextDay: rowB(r, "sealNextDay"),
		})
	}
	return out
}

func statsRows(rows []ds.DatasetRow, provider string, at int64) []store.LimitStats {
	out := make([]store.LimitStats, 0, len(rows))
	for _, r := range rows {
		out = append(out, store.LimitStats{
			Date: rowStr(r, "date"), LimitUp: rowI(r, "limitUp"), LimitDown: rowI(r, "limitDown"), LimitBreak: rowI(r, "limitBreak"),
			SealRate: rowF(r, "sealRate"), PromotionRate: rowF(r, "promotionRate"), MaxBoard: rowI(r, "maxBoard"), Source: provider, UpdatedAt: at,
			TouchedLimitUp: rowI(r, "touchedLimitUp"), Promotion2: rowF(r, "promotion2"), Promotion3: rowF(r, "promotion3"),
			Promotion4: rowF(r, "promotion4"), Promotion5Plus: rowF(r, "promotion5Plus"),
		})
	}
	return out
}

// anomalyRows：day 非空时只留这一天的行。
func anomalyRows(rows []ds.DatasetRow, day string) []store.Anomaly {
	out := make([]store.Anomaly, 0, len(rows))
	for _, r := range rows {
		a := store.Anomaly{Date: rowStr(r, "date"), Code: rowStr(r, "code"), Name: rowStr(r, "name"), Time: rowStr(r, "time"), Tag: rowStr(r, "tag"), Reason: rowStr(r, "reason"),
			Keywords: rowStr(r, "keywords"), SourceID: rowStr(r, "sourceId")}
		if day != "" && a.Date != day {
			continue
		}
		out = append(out, a)
	}
	return out
}

func truncateStr(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// String 便于日志与测试输出。
func (s DatasetStatus) String() string {
	return fmt.Sprintf("%s[%s] %s %s rows=%d", s.ID, s.Provider, s.Status, s.Date, s.Rows)
}
