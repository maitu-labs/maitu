package job

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/derived"
	"market-thermometer/internal/store"
)

const (
	stockFetchFrom = store.HistDeepBefore // 2008-06-01，个股日线最晚起点：保证 2010 年初已有 200 根（backfill_start 更早则用它）
	stockBatch     = 100                  // 同步时每多少只股票提交一次
	// stockRevisitDays：每次同步往回重拉的自然日数（约 10 个交易日），覆盖本地已有数据。
	// 数据源当日先发布临时数据、事后校对（stockdb 盘后 15:00 更新、24:00 校对入库），不重拉会把临时值永久留在本地。
	stockRevisitDays = 15
	// fallbackLimit：一次同步中最多有多少只证券回退到次级数据源（主源偶发失败时补救，主源整体不可用时不拖垮次级源）。
	fallbackLimit = 50
	// settingStockListAt：最近一次成功取到证券清单的时间。不用 stock_list.updated_at 的最大值：加自选、导入也会写它。
	settingStockListAt = "stocks.list_at"
	// settingStockListReused：清单源不可用、沿用旧清单时记下时间，清单恢复后清空（数据健康据此提示新股可能缺失）。
	settingStockListReused = "stocks.list_reused_at"
	// stockListMaxAge：清单源不可用时，最近一次成功的清单在这段时间内可以沿用（新上市的证券等清单恢复后再加入）。
	stockListMaxAge = 7 * 24 * time.Hour
	// 连续这么多只股票都失败，说明日线源不可用，停下等重试，不把全市场逐只试一遍。沿用旧清单时清单源刚失败过，门槛更低。
	cachedListMaxFails = 40
	stockMaxFails      = 200
	// stockRecentDays：首次初始化第一遍只取最近这么多自然日的日线（约 385 个交易日）。通达信一页 400 根，
	// 起点落在第一页之内，每只证券只要一页日线加一次除权；够算 200 日均线、一年新高新低，不够算多年分位和回测。
	stockRecentDays = 560
)

// stockSyncMode 是全市场日线同步的三种做法。
type stockSyncMode int

const (
	// stockSyncAll：日常同步。没有日线的、只有近期一段的都从头取，其余增量。
	stockSyncAll stockSyncMode = iota
	// stockSyncRecent：首次初始化第一遍。只做股票：没有日线的只取最近 stockRecentDays 天，先让选股能用；
	// 只有近期一段的、场内基金都留给第二遍。
	stockSyncRecent
	// stockSyncDeepen：首次初始化第二遍。取数规则和日常同步一样（只有近期一段的从头取、场内基金从头取、
	// 其余增量追到最新），只是先补股票的历史，进度按“历史已补全的证券数”算。
	stockSyncDeepen
)

// ErrHistoryPending 是 store.HistoryPendingError：长历史还没就绪，要用多年历史的计算现在不能出数。
type ErrHistoryPending = store.HistoryPendingError

// IsHistoryPending 判断错误是不是“历史还在补”。这是暂时的状态：调用方不该把它当成算不出来的结果缓存下来。
func IsHistoryPending(err error) bool { return store.IsHistoryPending(err) }

// finishLongHistory 是“长历史还没就绪”唯一的收尾：首次初始化的第二遍、每日同步、手动全市场同步、估值任务做完都走这里。
// 日线和场内基金都取完了、只差估值时，先把估值按完整历史重算（只读本地数据：不看现在配没配估值数据源，
// 只看本地有没有待算的）；然后一件不剩才清掉记录。ctx 到时（分片结束）就停，下次接着做；落库用 saveCtx。
// 返回现在是不是就绪。
func (r *Runner) finishLongHistory(ctx, saveCtx context.Context) (bool, error) {
	if r.store == nil {
		return true, nil
	}
	lh, err := r.store.LongHistoryState(saveCtx)
	if err != nil || !lh.Pending {
		return err == nil, err
	}
	funds := !r.runtime(r.withRuntime(ctx)).skipFunds
	if lh.Redo > 0 && lh.Remaining(funds) == lh.Redo {
		r.update(func(s *Status) { s.Phase = "valuation" })
		if _, err := r.recomputeValuationLocal(ctx, saveCtx); err != nil {
			return false, fmt.Errorf("估值按完整历史重算：%w", err)
		}
	}
	ready, err := r.store.SettleLongHistory(saveCtx, funds)
	if err != nil {
		return false, err
	}
	if ready {
		r.logf("✓ 更早的历史日线已取全、估值已按完整历史重算：回测、因子研究、市场广度和多年分位可以用了")
		r.stocksUpdated()
	}
	return ready, nil
}

// historyPending 在长历史没就绪时返回 ErrHistoryPending；查不出来时按“已就绪”放行（与这条记录出现之前一致）。
func (r *Runner) historyPending(ctx context.Context) error {
	if r.store == nil {
		return nil // 零值 Runner（测试）
	}
	if err := r.store.RequireLongHistory(ctx); IsHistoryPending(err) {
		return err
	}
	return nil
}

// HistoryPending 报告全市场更早的历史日线是不是还没补完，以及已补全 / 有日线的股票数。
func (r *Runner) HistoryPending(ctx context.Context) (pending bool, deep, total int) {
	pending, shallow, n, err := r.store.HistoryPending(ctx)
	if err != nil {
		return false, 0, 0
	}
	return pending, n - shallow, n
}

// ErrNoStockSource 表示未配置个股数据源。
var ErrNoStockSource = errors.New("未启用个股数据源插件，请在「插件与模块」页面安装并启用个股数据源")

func (r *Runner) stockNames(ctx context.Context) string {
	var names []string
	for _, s := range r.runtime(ctx).stocks {
		names = append(names, s.Name())
	}
	return strings.Join(names, " → ")
}

// listStocks 从第一个支持且成功的数据源取证券清单。
func (r *Runner) listStocks(ctx context.Context) ([]ds.Stock, string, error) {
	var errs []error
	for _, s := range r.runtime(ctx).stocks {
		list, err := s.ListStocks(ctx)
		if err == nil {
			return list, s.Name(), nil
		}
		if !errors.Is(err, ds.ErrNotSupported) {
			errs = append(errs, sourceError{s, err})
		}
	}
	return nil, "", joinSourceErrors(errs)
}

// sourceError 是某个数据源的一次失败。
type sourceError struct {
	src ds.StockSource
	err error
}

func (e sourceError) Error() string { return e.src.Name() + ": " + e.err.Error() }
func (e sourceError) Unwrap() error { return e.err }

// joinSourceErrors 合并各数据源的错误。本机服务（stockdb，出厂默认就在来源列表里）没启动时不写进报错：
// 多数人没装它，“连接被拒”只会误导；它是唯一出错的来源时照常报。
func joinSourceErrors(errs []error) error {
	kept := slices.DeleteFunc(slices.Clone(errs), func(err error) bool {
		var se sourceError
		if !errors.As(err, &se) {
			return false
		}
		_, local := se.src.(ds.Pinger)
		return local && strings.Contains(se.err.Error(), "refused")
	})
	if len(kept) == 0 {
		kept = errs
	}
	return errors.Join(kept...)
}

// saveStockList 保存刚从数据源取到的证券清单，并记下时间（清单源不可用时据此沿用）。
func (r *Runner) saveStockList(ctx context.Context, list []ds.Stock) error {
	now := r.now()
	if err := r.store.UpsertStockList(ctx, list, now); err != nil {
		return err
	}
	return r.store.SetSettings(ctx, map[string]string{settingStockListAt: now.UTC().Format(time.RFC3339), settingStockListReused: ""})
}

// StockListReuse 返回正在沿用的旧证券清单的日期，与最近一次沿用时它已旧了几个交易日；没有沿用时 day 为空。
// 按交易日算：周一沿用上周五的清单只算 1 天。
func StockListReuse(ctx context.Context, st *store.Store) (day string, behind int) {
	reused, err := st.Setting(ctx, settingStockListReused)
	if err != nil || reused == "" {
		return "", 0
	}
	listed, err := st.Setting(ctx, settingStockListAt)
	if err != nil {
		return "", 0
	}
	from, err1 := time.Parse(time.RFC3339, listed)
	to, err2 := time.Parse(time.RFC3339, reused)
	if err1 != nil || err2 != nil {
		return "", 0
	}
	day = from.In(ds.Shanghai).Format(time.DateOnly)
	return day, tradingDaysAfter(day, to.In(ds.Shanghai).Format(time.DateOnly))
}

// cachedStockList 返回最近一次成功的证券清单与它的日期；没有记录过时 day 为空，超过 stockListMaxAge 时 list 为空。
func (r *Runner) cachedStockList(ctx context.Context) (list []ds.Stock, day string, err error) {
	value, err := r.store.Setting(ctx, settingStockListAt)
	if err != nil || value == "" {
		return nil, "", err
	}
	at, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return nil, "", err
	}
	day = at.In(ds.Shanghai).Format(time.DateOnly)
	if r.now().Sub(at) > stockListMaxAge {
		return nil, day, nil
	}
	list, err = r.store.StocksListedSince(ctx, at)
	return list, day, err
}

// HasStockSource 表示是否配置了可用的个股/场内基金数据源。
func (r *Runner) HasStockSource() bool {
	return r != nil && r.runtimeCfg.Load().hasStocks()
}

// FetchStockRange 按需拉取单只证券在 [from, to] 的日线与扩展 OHLCV 字段并落盘 DuckDB（用于 K 线实时刷新与向左翻页）。
func (r *Runner) FetchStockRange(ctx context.Context, code, kind, from, to string) (int, error) {
	ctx = r.withRuntime(ctx)
	srcs := r.runtime(ctx).chain(kind)
	if len(srcs) == 0 {
		return 0, ErrNoStockSource
	}
	var errs []error
	for _, s := range srcs {
		bars, err := s.Bars(ctx, code, from, to)
		if err != nil {
			if ctx.Err() != nil {
				return 0, ctx.Err()
			}
			errs = append(errs, fmt.Errorf("%s: %w", s.Name(), err))
			continue
		}
		if len(bars) > 0 {
			saveCtx := context.WithoutCancel(ctx)
			// 日线与开高低同一个事务提交：不会留下“只有收盘价”的日线。
			if err := r.saveStockBatch(saveCtx, map[string]map[string][]ds.StockBar{s.Name(): {code: bars}}, map[string]store.BarCover{code: {From: from, To: to}}); err != nil {
				return 0, err
			}
			defer r.stocksUpdated()
			r.collectNames(saveCtx)
		}
		return len(bars), nil
	}
	return 0, errors.Join(errs...)
}

// fetchBars 依次尝试各数据源，返回第一个成功的结果及来源名。
func (r *Runner) fetchBars(ctx context.Context, code, kind, from string) ([]ds.StockBar, string, error) {
	var errs []error
	for i, s := range r.runtime(ctx).chain(kind) {
		if i > 0 && r.fallbacks.Add(1) > fallbackLimit {
			errs = append(errs, fmt.Errorf("本次同步回退到次级数据源已超过 %d 只，不再回退（避免触发限流）", fallbackLimit))
			break
		}
		bars, err := s.Bars(ctx, code, from, "")
		if err == nil {
			return bars, s.Name(), nil
		}
		if ctx.Err() != nil {
			return nil, "", ctx.Err()
		}
		errs = append(errs, sourceError{s, err})
	}
	return nil, "", joinSourceErrors(errs)
}

func breadthKind(full bool) string {
	if full {
		return "breadth-backfill"
	}
	return "breadth"
}

// StartBreadth 在后台同步个股日线并计算市场广度。
// 个股日线总是增量同步（可中断续传）；full=true 时从本地日线全量重算广度。
func (r *Runner) StartBreadth(full bool) (*Status, error) {
	ctx := r.withRuntime(context.Background())
	if len(r.runtime(ctx).stocks) == 0 {
		return nil, ErrNoStockSource
	}
	ctx, id, err := r.begin(ctx, breadthKind(full))
	if err != nil {
		return nil, err
	}
	initial := r.Current()
	go r.runBreadthJob(ctx, id)
	return initial, nil
}

// RunBreadth 同步执行（供 CLI 使用）。
func (r *Runner) RunBreadth(ctx context.Context, full bool) (*Status, error) {
	ctx = r.withRuntime(ctx)
	if len(r.runtime(ctx).stocks) == 0 {
		return nil, ErrNoStockSource
	}
	ctx, id, err := r.begin(ctx, breadthKind(full))
	if err != nil {
		return nil, err
	}
	return r.runBreadthJob(ctx, id), nil
}

// StartSyncStocks 仅启动全市场日线与广度任务。
func (r *Runner) StartSyncStocks() (*Status, error) {
	return r.StartBreadth(false)
}

func (r *Runner) runBreadthJob(ctx context.Context, id int64) *Status {
	r.update(func(s *Status) { s.Phase = "stocks" })
	state, detail := "done", "个股日线同步、市场广度计算完成"
	err := r.syncStocks(ctx)
	// 历史没补完（首次初始化第二遍没做完、数据源又一直取不到）时：广度不算（computeDerived 里判断），
	// 因子排名等“全市场同步完成”的回调也不触发。
	if err == nil {
		// 手动或定时的全市场同步把剩下的历史补完了：在这里收尾（重算估值、清掉“未就绪”），和初始化第二遍走同一个函数。
		if _, ferr := r.finishLongHistory(ctx, ctx); ferr != nil {
			r.logf("✗ %v", ferr)
		}
	}
	deep := false
	if err == nil {
		deep, err = r.computeDerived(ctx, true) // 近期日线可能被修正，总是从本地全量重算（约 20 秒）；长历史没就绪时里面会跳过
	}
	if err == nil {
		r.valuationAfterSync(ctx) // 个股估值：在因子排名等回调之前，让它们读到当天的 PE / PB
	}
	if err != nil {
		state, detail = "failed", err.Error()
		r.logf("✗ %v", err)
	} else {
		r.score(ctx, &state, &detail)
		r.mu.Lock()
		if r.stockListNote != "" {
			detail += "；" + r.stockListNote
		}
		r.mu.Unlock()
		r.followAfterRescore(ctx)
	}
	if (state == "done" || state == "partial") && deep && err == nil {
		date := dailySyncDate(r.now())
		if date != "" && r.IsTradingDay(ctx, date) {
			r.mu.Lock()
			callbacks := append([]func(string){}, r.onStocksSyncComplete...)
			r.mu.Unlock()
			for _, fn := range callbacks {
				fn(date)
			}
		}
	}
	return r.finish(id, state, detail)
}

// hasLocalStocks 表示本地是否已有个股日线（完成过首次回填）。
func (r *Runner) hasLocalStocks(ctx context.Context) bool {
	st, err := r.store.StockStats(ctx)
	return err == nil && st.WithBars > 0
}

// syncStocks 从数据源增量同步个股与场内基金日线到本地库。证券清单取自第一个支持的数据源，
// 都不支持时沿用本地清单，都失败时沿用最近一次成功的清单（不超过 stockListMaxAge）；每只证券从本地最后日期（含）开始拉取，数据源按顺序回退；
// 已退市且本地已有数据的跳过。可随时中断，已提交的批次保留。
func (r *Runner) syncStocks(ctx context.Context) error {
	return r.syncStocksWith(ctx, ctx, false, stockSyncAll)
}

// syncStocksWith 与 syncStocks 相同，但拉取用 ctx、落库用 saveCtx：首次初始化按时间分片回填时，
// 分片到时只停止拉取，已拉到、还没凑满一批的日线照常写入，下一片接着做。
// localList=true 时直接沿用本地证券清单（初始化的名称阶段刚入库过），不再每片重新请求清单源。
// mode 见 stockSyncMode。
func (r *Runner) syncStocksWith(ctx, saveCtx context.Context, localList bool, mode stockSyncMode) (err error) {
	ctx = r.withRuntime(ctx)
	cfg := r.runtime(ctx)
	changed := false
	defer func() {
		if changed {
			r.stocksUpdated()
		}
		// V4：记下全市场日线最近一次失败原因。初始化分片到时或用户取消（ctx 已结束）不算失败。
		if ctx.Err() == nil && !errors.Is(err, ErrNoStockSource) {
			r.noteDomainResult(saveCtx, HealthDomainStocks, err)
		}
	}()
	if len(cfg.stocks) == 0 {
		return ErrNoStockSource
	}
	var srcList []ds.Stock
	var listFrom string
	if !localList {
		srcList, listFrom, err = r.listStocks(ctx)
	}
	note := ""
	if err != nil {
		if ctx.Err() != nil {
			return err
		}
		cached, day, cerr := r.cachedStockList(ctx)
		if cerr != nil {
			return cerr
		}
		if len(cached) == 0 {
			// 没有可沿用的清单：本轮跳过，不逐只回退到在线源，否则全市场请求会触发限流（如腾讯 WAF）
			why := ""
			if day != "" {
				why = fmt.Sprintf("（最近一次成功的清单是 %s，超过 %d 天，不再沿用）", day, int(stockListMaxAge.Hours()/24))
			}
			return fmt.Errorf("证券清单不可用%s，已保留本地日线和市场广度：%w", why, err)
		}
		if err := r.store.SetSetting(ctx, settingStockListReused, r.now().UTC().Format(time.RFC3339)); err != nil {
			return err
		}
		note = fmt.Sprintf("证券清单没取到，沿用 %s 的清单，新股可能缺失", day)
		r.logf("%s（%d 只，清单恢复后补上）：%v", note, len(cached), err)
		srcList, listFrom = cached, day+" 的清单"
	}
	r.mu.Lock()
	r.stockListNote = note
	r.mu.Unlock()
	if note != "" {
		// 旧清单已在本地，不重新入库（否则会把它的日期刷新成今天）
	} else if srcList == nil && localList {
		r.logf("沿用本地证券清单（初始化阶段刚更新过）")
	} else if srcList == nil {
		r.logf("没有数据源提供证券清单，沿用本地清单（新上市证券要等配置了清单源后才会加入）")
	} else if err := r.saveStockList(ctx, srcList); err != nil {
		return err
	} else {
		changed = true
	}
	local, err := r.store.StockList(ctx)
	if err != nil {
		return err
	}
	if len(local) == 0 {
		return errors.New("本地没有证券清单，且数据源无法提供")
	}
	inSource := make(map[string]bool, len(local))
	for _, s := range local {
		inSource[s.Code] = srcList == nil // 沿用本地清单时全部同步
	}
	for _, s := range srcList {
		inSource[s.Code] = true
	}
	start := min(cfg.start.Format("2006-01-02"), stockFetchFrom)
	latestFinal := r.latestBarDay(ctx)
	// 首次回填分片执行：这一轮里已经问过数据源的不再问。数据源没有目标日的日线时（停牌、没登记的休市日），
	// 这些证券的最后日期推不动，每片都从头重拉的话，一片拉不完全市场就永远收不了尾。
	sliced := false
	if cur := r.Current(); cur != nil && (cur.Kind == "init-stocks" || cur.Kind == "init-history") {
		sliced = true
	}
	round := latestFinal
	if mode == stockSyncDeepen {
		round += " 补历史" // 两遍各记各的
	}
	var asked map[string]bool
	if sliced {
		asked = r.stockRoundAsked(round)
	}
	recentFrom := max(start, r.now().In(ds.Shanghai).AddDate(0, 0, -stockRecentDays).Format(time.DateOnly))
	var tasks []stockBarTask
	skippedUpToDate, skippedAsked := 0, 0
	for _, s := range local {
		if !inSource[s.Code] || (s.Delisted && s.LastDate != "") || (cfg.skipFunds && s.Kind == ds.KindFund) {
			continue
		}
		if mode == stockSyncRecent && s.Kind != ds.KindStock {
			continue // 第一遍只做股票
		}
		// 只有近期一段的（例如先在个股页打开过，只取了最近几年）：即使已到最新，也要从头补一遍。
		// 首次初始化第一遍先不补，留给第二遍。
		shallow := s.Shallow() && mode != stockSyncRecent
		if s.LastDate != "" && s.LastDate >= latestFinal && !shallow {
			skippedUpToDate++
			continue
		}
		if asked[s.Code] {
			skippedAsked++
			continue
		}
		from := start
		if s.LastDate == "" && mode == stockSyncRecent {
			from = recentFrom
		}
		if s.LastDate != "" && !shallow {
			t, err := time.Parse("2006-01-02", s.LastDate)
			if err != nil {
				return fmt.Errorf("%s 最后日期异常：%w", s.Code, err)
			}
			from = max(start, t.AddDate(0, 0, -stockRevisitDays).Format("2006-01-02"))
		}
		tasks = append(tasks, stockBarTask{s.Code, s.Kind, from})
	}
	// 本地还没有日线的排在最前：数据源限流（如腾讯 WAF）时，配额先用于首次回填，而不是重拉已有数据，回填才能逐次推进
	empty := map[string]bool{}
	for _, s := range local {
		empty[s.Code] = s.LastDate == ""
	}
	// 日常：没有日线的排最前。首次初始化第二遍：先补股票的历史（回测、广度、因子等的是它），
	// 再取场内基金，最后是只差最近几天的增量。
	deepening := map[string]bool{}
	for _, t := range tasks {
		deepening[t.code] = t.from == start && !empty[t.code]
	}
	rank := func(t stockBarTask) int {
		switch {
		case mode == stockSyncDeepen && deepening[t.code] && t.kind == ds.KindStock:
			return 0
		case empty[t.code]:
			return 1
		case mode == stockSyncDeepen && deepening[t.code]:
			return 2
		}
		return 3
	}
	sort.SliceStable(tasks, func(i, j int) bool { return rank(tasks[i]) < rank(tasks[j]) })
	var base *stockCoverage
	if sliced && mode == stockSyncDeepen {
		// 第二遍的进度是“历史已取全的 / 清单里要取的”，每取全一只（补全历史的、从头取的基金）加一。
		deep, total, err := r.store.HistoryProgress(ctx, !cfg.skipFunds)
		if err != nil {
			return err
		}
		todo := make(map[string]bool, len(tasks))
		for _, t := range tasks {
			todo[t.code] = t.from == start
		}
		base = &stockCoverage{covered: deep, total: total, empty: todo, asked: r.noteStockAsked}
	} else if sliced {
		// 第一遍只做股票，进度也只数股票。
		covered, total, err := r.store.BarCoverage(ctx, !cfg.skipFunds && mode != stockSyncRecent)
		if err != nil {
			return err
		}
		base = &stockCoverage{covered: covered, total: total, empty: empty, asked: r.noteStockAsked}
	}
	// 第一遍要只取近期一段了：先把“长历史还没就绪”置上，再去取。先取后置的话，中间重启会留下
	// 只有一年多日线、却没有任何标记的库。
	if mode == stockSyncRecent && slices.ContainsFunc(tasks, func(t stockBarTask) bool { return empty[t.code] }) {
		if err := r.store.MarkLongHistoryPending(context.WithoutCancel(ctx), r.now()); err != nil {
			return err
		}
	}
	if listFrom == "" {
		listFrom = "本地"
	}
	if skippedUpToDate > 0 {
		r.logf("个股 / 场内基金日线：清单来自 %s，共 %d 只（含退市），已更新至 %s 跳过 %d 只，本次需同步 %d 只；数据源 %s",
			listFrom, len(local), latestFinal, skippedUpToDate, len(tasks), r.stockNames(ctx))
	} else {
		r.logf("个股 / 场内基金日线：清单来自 %s，共 %d 只（含退市），本次需同步 %d 只；数据源 %s", listFrom, len(local), len(tasks), r.stockNames(ctx))
	}
	if sliced {
		// 一轮做完（没有被分片打断）就把记录清掉，之后再跑重新问。
		defer func() {
			if err == nil {
				r.stockRoundAsked("")
			}
		}()
	}
	if skippedAsked > 0 {
		r.logf("个股 / 场内基金日线：这一轮已经问过、数据源没有 %s 日线的 %d 只不再重拉", latestFinal, skippedAsked)
	}
	if len(tasks) == 0 {
		return nil
	}
	if note != "" {
		return r.syncStockTasksUntil(ctx, saveCtx, tasks, &changed, false, cachedListMaxFails, nil, base)
	}
	// 本地还没有日线的排在最前，其中可能有一批数据源本来就取不到的，不计入，否则每次都停在它们这里
	return r.syncStockTasksUntil(ctx, saveCtx, tasks, &changed, false, stockMaxFails, empty, base)
}

// historyReadyForDerived 报告全市场历史是不是补完了、可以算广度这类要多年历史的派生指标；没补完时记一行日志。
func (r *Runner) historyReadyForDerived(ctx context.Context) bool {
	err := r.historyPending(ctx)
	if err != nil {
		r.logf("%v；市场广度、因子排名先不算，沿用已有的结果", err)
	}
	return err == nil
}

// latestBarDay 是个股日线现在应该有的最后一天：LatestFinalDate 只看钟点，落在周末或节假日时往前取到最近的开市日。
// 不这样的话，休市日里每只证券都算“还没到最新”，每次同步都把全市场重拉一遍。日历查不到时退回只看钟点。
func (r *Runner) latestBarDay(ctx context.Context) string {
	day := ds.LatestFinalDate(r.now())
	t, err := time.Parse(time.DateOnly, day)
	if err != nil {
		return day
	}
	open, err := r.store.PrevTradingDay(ctx, t.AddDate(0, 0, 1).Format(time.DateOnly))
	if err != nil {
		return day
	}
	return open
}

// stockRoundAsked 返回首次回填这一轮里已经问过数据源的证券；目标日变了（或传空）就从头记。
func (r *Runner) stockRoundAsked(day string) map[string]bool {
	r.stockRoundMu.Lock()
	defer r.stockRoundMu.Unlock()
	if r.stockRoundDay != day {
		r.stockRoundDay, r.stockRoundCodes = day, map[string]bool{}
	}
	return maps.Clone(r.stockRoundCodes)
}

func (r *Runner) noteStockAsked(code string) {
	r.stockRoundMu.Lock()
	defer r.stockRoundMu.Unlock()
	if r.stockRoundCodes != nil {
		r.stockRoundCodes[code] = true
	}
}

type stockBarTask struct{ code, kind, from string }

// stockCoverage 是首次回填一片开始时的整体进度：已有日线的证券数、全部证券数，以及哪些还没有日线。
type stockCoverage struct {
	covered, total int
	empty          map[string]bool
	asked          func(code string) // 数据源答复过、该落库的也落库了：这一轮不再问它
}

func (r *Runner) syncStockTasks(ctx, saveCtx context.Context, tasks []stockBarTask, changed *bool, priority bool) error {
	return r.syncStockTasksUntil(ctx, saveCtx, tasks, changed, priority, 0, nil, nil)
}

// syncStockTasksUntil 同 syncStockTasks；maxFails > 0 时连续这么多只股票失败就提前结束（已拉到的照常写入）。
// base 不为 nil 时，进度按“已有日线的证券 / 全部证券”显示（首次回填分片执行，每片重新计数看起来像在倒退）。
// 只数股票：基金的来源可以单独配置，失败只影响基金本身。ignore 里的代码失败不计数。
func (r *Runner) syncStockTasksUntil(ctx, saveCtx context.Context, tasks []stockBarTask, changed *bool, priority bool, maxFails int, ignore map[string]bool, base *stockCoverage) error {
	if len(tasks) == 0 {
		return nil
	}
	ctx, cancel := context.WithCancel(ctx)
	r.fallbacks.Store(0)
	r.update(func(s *Status) {
		s.Total, s.Done, s.Current = len(tasks), 0, "stocks"
		if base != nil {
			s.Total, s.Done, s.planned, s.processed = base.total, base.covered, len(tasks), 0
		}
	})
	defer r.update(func(s *Status) { s.planned, s.processed = 0, 0 })

	type result struct {
		code, kind, src string
		bars            []ds.StockBar
		err             error
	}
	to := ds.LatestFinalDate(r.now())
	groups := r.stockFetchGroups(ctx, tasks, to, priority)
	jobs, results := make(chan []stockBarTask), make(chan result)
	var wg sync.WaitGroup
	for range min(len(groups), max(1, r.runtime(ctx).stockConc)) {
		wg.Go(func() {
			for group := range jobs {
				batched, primary := r.fetchStockBatch(ctx, group, to)
				for _, task := range group {
					if ctx.Err() != nil {
						return
					}
					bars, ok := batched[task.code]
					source, err := primary, error(nil)
					if !ok {
						bars, source, err = r.fetchBars(ctx, task.code, task.kind, task.from)
					}
					select {
					case results <- result{task.code, task.kind, source, bars, err}:
					case <-ctx.Done():
						return
					}
				}
			}
		})
	}
	wg.Go(func() {
		defer close(jobs)
		for _, group := range groups {
			select {
			case jobs <- group:
			case <-ctx.Done():
				return
			}
		}
	})
	workersDone := make(chan struct{})
	go func() { wg.Wait(); close(results); close(workersDone) }()
	defer func() { cancel(); <-workersDone }()

	batch, rows, pending := map[string]map[string][]ds.StockBar{}, 0, 0 // 来源 → 代码 → 日线
	// cover：代码 → 这次向数据源要的是哪一段（记进 stock_list.hist_from）
	cover := map[string]store.BarCover{}
	fromOf := make(map[string]string, len(tasks))
	for _, t := range tasks {
		fromOf[t.code] = t.from
	}
	bySrc := map[string]int{}
	flush := func() error {
		if err := saveCtx.Err(); err != nil {
			return err
		}
		// 日线与同批拉到的开高低、成交在同一个事务里提交：分开提交时，取消或重启落在两次提交之间
		// 会留下“只有收盘价”的历史日线，而之后的增量同步只回看最近 15 天，再也补不回来。
		if err := r.saveStockBatch(saveCtx, batch, cover); err != nil {
			return err
		}
		if len(batch) > 0 {
			*changed = true
		}
		// 有日线的证券写成功了才记“这一轮问过”：先记的话，暂停或写库失败时这一批没落库，
		// 续跑却会跳过它们，缺着数报完成。
		if base != nil && base.asked != nil {
			for _, codes := range batch {
				for code := range codes {
					base.asked(code)
				}
			}
		}
		batch, cover, pending = map[string]map[string][]ds.StockBar{}, map[string]store.BarCover{}, 0
		return nil
	}
	var failed, checked []string
	defer func() {
		if err := r.store.MarkHistoryChecked(context.WithoutCancel(saveCtx), checked, stockFetchFrom); err != nil {
			r.logf("记录“数据源没有更多日线”失败：%v", err)
		}
	}()
	failedStocks, stockTasks, streak, handled := 0, 0, 0, 0
	for _, t := range tasks {
		if t.kind == ds.KindStock {
			stockTasks++
		}
	}
	began := r.now()
	for res := range results {
		switch {
		case res.kind != ds.KindStock:
		case res.err == nil:
			streak = 0
		case !ignore[res.code]:
			streak++
		}
		if maxFails > 0 && streak >= maxFails {
			if err := flush(); err != nil {
				return err
			}
			return fmt.Errorf("日线数据源不可用，连续 %d 只股票失败后停止（已拉到的保留，下次继续）：%w", streak, res.err)
		}
		switch {
		case res.err != nil:
			failed = append(failed, res.code)
			if res.kind == ds.KindStock {
				failedStocks++
			}
			if len(failed) <= 5 {
				r.logf("✗ %s：%v", res.code, res.err)
			}
		case len(res.bars) > 0:
			if batch[res.src] == nil {
				batch[res.src] = map[string][]ds.StockBar{}
			}
			batch[res.src][res.code] = res.bars
			cover[res.code] = store.BarCover{From: fromOf[res.code]}
			rows += len(res.bars)
			bySrc[res.src]++
			pending++
		}
		if base != nil && base.asked != nil && res.err == nil && len(res.bars) == 0 {
			base.asked(res.code) // 数据源答复了、但没有日线：没有东西要落库，直接记
		}
		if res.err == nil && len(res.bars) == 0 && fromOf[res.code] <= stockFetchFrom {
			// 从头问过、数据源明确没有（更多）日线：记下来，这只不再挡着“长历史就绪”。
			checked = append(checked, res.code)
		}
		handled++
		r.update(func(s *Status) {
			if base == nil {
				s.Done++
				return
			}
			s.processed++
			if len(res.bars) > 0 && base.empty[res.code] {
				s.Done++
			}
		})
		if pending >= stockBatch {
			if err := flush(); err != nil {
				return err
			}
			if handled%(stockBatch*5) < stockBatch {
				r.logf("… 已同步 %d / %d 只（%v）", handled, len(tasks), r.now().Sub(began).Round(time.Second))
			}
		}
	}
	if err := flush(); err != nil {
		return err
	}
	r.collectNames(saveCtx)
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("已中断（已同步的部分保留，下次继续）：%w", err)
	}
	msg := fmt.Sprintf("✓ 个股 / 场内基金日线：写入 %d 行，耗时 %v，来源 %v", rows, r.now().Sub(began).Round(time.Second), bySrc)
	if len(failed) > 0 {
		msg += fmt.Sprintf("；%d 只获取失败（股票 %d、基金 %d），下次重试", len(failed), failedStocks, len(failed)-failedStocks)
	}
	r.logf("%s", msg)
	if priority && len(failed) > 0 {
		return fmt.Errorf("%d 只重点标的未能更新", len(failed))
	}
	// 只按股票判断：股票缺数会让市场广度失真；基金失败只影响基金本身，下次同步重试
	if stockTasks > 0 && failedStocks*20 > stockTasks {
		return fmt.Errorf("%d 只股票获取失败（超过 5%%），请检查数据源后重试", failedStocks)
	}
	return nil
}

func (r *Runner) stockFetchGroups(ctx context.Context, tasks []stockBarTask, to string, priority bool) [][]stockBarTask {
	end, _ := time.Parse(time.DateOnly, to)
	cutoff := end.AddDate(0, 0, -90).Format(time.DateOnly)
	groups := make([][]stockBarTask, 0, len(tasks))
	for len(tasks) > 0 {
		first := tasks[0]
		size := 1
		sources := r.runtime(ctx).chain(first.kind)
		if !priority && len(sources) > 0 && first.from >= cutoff {
			if _, ok := sources[0].(ds.StockBatchSource); ok {
				for size < min(40, len(tasks)) && tasks[size].kind == first.kind && tasks[size].from >= cutoff {
					size++
				}
			}
		}
		if size < 30 {
			size = 1
		}
		groups = append(groups, tasks[:size])
		tasks = tasks[size:]
	}
	return groups
}

func (r *Runner) fetchStockBatch(ctx context.Context, group []stockBarTask, to string) (map[string][]ds.StockBar, string) {
	if len(group) < 2 || ctx.Err() != nil {
		return nil, ""
	}
	primary := r.runtime(ctx).chain(group[0].kind)[0]
	requests := make([]ds.StockBarRequest, len(group))
	for i, task := range group {
		requests[i] = ds.StockBarRequest{Code: task.code, From: task.from}
	}
	bars, err := primary.(ds.StockBatchSource).BarsBatch(ctx, requests, to)
	if err != nil {
		if ctx.Err() == nil && !errors.Is(err, ds.ErrNotSupported) {
			r.logf("%s 批量行情暂不可用，改为逐只查询：%v", primary.Name(), err)
		}
		return nil, ""
	}
	return bars, primary.Name()
}

// RunDerivedLocal 只从本地数据全量重算派生指标并打分（不请求任何数据源，供 CLI 使用）。
func (r *Runner) RunDerivedLocal(ctx context.Context) (*Status, error) {
	ctx, id, err := r.begin(ctx, "derived")
	if err != nil {
		return nil, err
	}
	state, detail := "done", "派生指标重算完成"
	if updated, err := r.computeDerived(ctx, true); err != nil {
		state, detail = "failed", err.Error()
		r.logf("✗ %v", err)
	} else if !updated {
		state, detail = "partial", "长历史还没就绪，市场广度没有重算"
	} else {
		r.score(ctx, &state, &detail)
		r.followAfterRescore(ctx)
	}
	return r.finish(id, state, detail), nil
}

// computeDerived 依次运行全部派生指标（如市场广度），只读本地数据。full=true 时全量重算。
// 全市场更早的历史日线没补完时不算（沿用已有的结果）：只有一年多的日线算出来的“站上 200 日均线占比”
// 只有几百天，写进温度会像是正常的数。所有入口（每日同步、完整同步、补缺口、初始化、命令行）都走这里。
// 返回这次有没有真的算（没算时调用方不该触发“全市场同步完成”的回调，例如因子排名）。
func (r *Runner) computeDerived(ctx context.Context, full bool) (updated bool, err error) {
	if !r.historyReadyForDerived(ctx) {
		return false, nil
	}
	for _, d := range derived.All() {
		r.update(func(s *Status) { s.Phase, s.Current, s.Total, s.Done = "derived", d.Name(), 0, 0 })
		env := derived.Env{Store: r.store, Now: r.now, Logf: r.logf, Progress: func(done, total int) {
			r.update(func(s *Status) { s.Total, s.Done, s.Current = total, done, d.Name() })
		}}
		if err := d.Compute(ctx, env, full); err != nil {
			return false, fmt.Errorf("%s：%w", d.Name(), err)
		}
	}
	return true, nil
}
