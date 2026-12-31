package job

import (
	"context"
	"maps"
	"slices"
	"strings"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/sim"
	"market-thermometer/internal/store"
)

const fastSyncKind = "sync-fast"

// StartSyncFast 在后台更新首页指标、自选、模拟盘标的及核心 ETF。
func (r *Runner) StartSyncFast() (*Status, error) {
	ctx, id, err := r.begin(context.Background(), fastSyncKind)
	if err != nil {
		return nil, err
	}
	initial := r.Current()
	go r.runSyncFast(ctx, id, true)
	return initial, nil
}

// RunSyncFast 供每日调度使用。和后台核心同步共用整轮时限，避免重点标的被前台倒计时截断。
func (r *Runner) RunSyncFast(ctx context.Context) (*Status, error) {
	ctx, cancel := context.WithTimeout(ctx, coreSyncTimeout)
	defer cancel()
	ctx, id, err := r.begin(ctx, fastSyncKind)
	if err != nil {
		return nil, err
	}
	return r.runSyncFast(ctx, id, false), nil
}

// 极速同步的预算只适用于“已有历史、只差今天”：核心指标 4.5 秒、自选与核心 ETF 3 秒。
const (
	fastCoreBudget  = 4500 * time.Millisecond
	fastWatchBudget = 3 * time.Second
	// fastLaggedBudget：滞后指标（两融、流通市值）单独的总时限。它们不进当天的分数（打分用前一交易日的值），
	// 但要在打分之前补到前一交易日，否则当天少一维；东财限速串行下一两个请求要 2–4 秒，给足余量。
	fastLaggedBudget = 60 * time.Second
)

func (r *Runner) runSyncFast(ctx context.Context, id int64, interactive bool) *Status {
	// 空库或核心历史不全时，4.5 秒内不可能拉完 20 年历史：自动升级为完整同步（不受前台预算限制），
	// 而不是只拿到一两项最近数据就照常打分、报“完成”。
	upgrade := false
	if inputs, err := CheckCoreInputs(ctx, r.store, r.runtime(ctx).hub, r.mkt, r.now(), r.runtime(ctx).hasStocks()); err == nil && !CoreHistoryReady(inputs) {
		upgrade = true
		r.logf("核心指标历史不完整（%s），本次自动升级为完整同步", inputSummary(inputs))
	}
	var state, detail string
	if upgrade || !interactive {
		state, detail = r.syncCoreMetrics(ctx, false, coreParallel)
		if upgrade {
			detail = "已自动升级为完整同步：" + detail
		}
	} else {
		coreCtx, cancelCore := context.WithTimeout(ctx, fastCoreBudget)
		state, detail = r.syncCoreMetrics(coreCtx, false, coreFast)
		cancelCore()
		if ctx.Err() == nil {
			lagCtx, cancelLag := context.WithTimeout(ctx, fastLaggedBudget)
			lagState, lagDetail := r.syncCoreMetrics(lagCtx, false, coreLagged)
			cancelLag()
			state, detail = mergeCoreResult(state, detail, lagState, lagDetail)
		}
	}
	r.score(ctx, &state, &detail)
	if ctx.Err() == nil {
		r.update(func(s *Status) { s.Phase, s.Current, s.Done, s.Total = "watchlist", "", 0, 0 })
		// 新加入、本地还没有日线的自选与持仓要拉完整历史，3 秒预算同样拉不下来：此时不设预算。
		watchCtx, cancelWatch := ctx, context.CancelFunc(func() {})
		if !interactive {
			// 不让取数耗尽整轮时限。尾批写库、模拟盘结算和安排全市场任务仍使用父上下文。
			deadline, _ := ctx.Deadline()
			left := time.Until(deadline)
			watchCtx, cancelWatch = context.WithTimeout(ctx, left-min(30*time.Second, left/2))
		} else if !upgrade && !r.watchlistNeedsHistory(ctx) {
			watchCtx, cancelWatch = context.WithTimeout(ctx, fastWatchBudget)
		}
		err := r.syncWatchlist(watchCtx, ctx)
		cancelWatch()
		if err != nil {
			r.logf("✗ 自选、持仓及核心 ETF：%v", err)
			if state == "done" {
				state = "partial"
			}
			detail += "；" + syncFailureLabel("部分重点标的未更新", err)
		}
		if ctx.Err() == nil && dailySyncDate(r.now()) == "" {
			r.mu.Lock()
			callbacks := slices.Clone(r.onFastSync)
			r.mu.Unlock()
			for _, fn := range callbacks {
				fn()
			}
		}
	}
	return r.finishDailySync(ctx, id, state, detail, false)
}

// mergeCoreResult 合并当天指标与滞后指标两个阶段的结果：任一阶段没全成功就是 partial，失败的项合在一句里。
func mergeCoreResult(state, detail, lagState, lagDetail string) (string, string) {
	if lagState == "done" || lagState == "" {
		return state, detail
	}
	names := func(d string) string {
		for _, p := range []string{"全部失败：", "部分失败："} {
			if after, ok := strings.CutPrefix(d, p); ok {
				return after
			}
		}
		return ""
	}
	lag := names(lagDetail)
	if lag == "" {
		return state, detail
	}
	if state == "done" {
		return "partial", "部分失败：" + lag
	}
	if cur := names(detail); cur != "" {
		return "partial", "部分失败：" + cur + ", " + lag
	}
	return "partial", detail + "；滞后指标没取到：" + lag
}

// 证券名称和场外基金净值沿用原来的每日维护，避免占用首页同步窗口。
func (r *Runner) runDailyMaintenance(ctx context.Context) error {
	ctx = r.withRuntime(ctx)
	cfg := r.runtime(ctx)
	if cfg.hub == nil {
		return nil
	}
	hasNames, hasFunds := len(cfg.hub.NameSources()) > 0, len(cfg.fundNAV) > 0
	if !hasNames && !hasFunds {
		return nil
	}
	ctx, id, err := r.begin(ctx, "daily-maintenance")
	if err != nil {
		return err
	}
	state, detail := "done", "证券名称与基金净值维护完成"
	if hasNames {
		if err := r.refreshNames(ctx, false); err != nil {
			r.logf("✗ 证券名称：%v", err)
			state, detail = "partial", "证券名称未能更新"
		}
	}
	if hasFunds && ctx.Err() == nil {
		if err := r.syncFunds(ctx); err != nil {
			r.logf("✗ 基金净值：%v", err)
			state, detail = "partial", "部分数据未能更新"
		}
	}
	if r.finish(id, state, detail).State == "canceled" {
		return ErrJobCanceled
	}
	return nil
}

func (r *Runner) syncWatchlist(ctx, saveCtx context.Context) error {
	cfg := r.runtime(ctx)
	if !cfg.hasStocks() {
		return nil
	}
	targets, err := r.priorityStockTargets(ctx)
	if err != nil {
		return err
	}
	local, err := r.store.StockList(ctx)
	if err != nil {
		return err
	}
	byCode := make(map[string]store.StockInfo, len(local))
	for _, item := range local {
		byCode[item.Code] = item
	}
	latest := r.latestBarDay(ctx)
	start := min(cfg.start.Format(time.DateOnly), stockFetchFrom)
	var tasks []stockBarTask
	var newCodes []string
	for _, code := range slices.Sorted(maps.Keys(targets)) {
		kind := targets[code]
		if !cfg.canFetchBars(code, kind) || (kind == ds.KindFund && cfg.skipFunds) {
			continue
		}
		info, exists := byCode[code]
		// 只有近期一段的也只补最近几天：极速同步只有几秒，从头取一只要十几页日线，会把后面持仓、
		// 待成交单当天的更新挤掉。更早的历史交给首次初始化和全市场同步去补。
		if info.Delisted || info.LastDate >= latest {
			continue
		}
		from := start
		if info.LastDate != "" {
			previous, err := time.Parse(time.DateOnly, info.LastDate)
			if err != nil {
				return err
			}
			from = max(start, previous.AddDate(0, 0, -stockRevisitDays).Format(time.DateOnly))
		}
		if !exists {
			newCodes = append(newCodes, code)
		}
		tasks = append(tasks, stockBarTask{code, kind, from})
	}
	if len(newCodes) > 0 {
		if err := r.store.EnsureStocks(ctx, newCodes, r.now()); err != nil {
			return err
		}
	}
	changed := false
	err = r.syncStockTasks(ctx, saveCtx, tasks, &changed, true)
	if changed {
		r.stocksUpdated()
	}
	return err
}

// watchlistNeedsHistory 表示自选、持仓或核心 ETF 中是否有本地还没有任何日线的标的（需要拉完整历史）。
func (r *Runner) watchlistNeedsHistory(ctx context.Context) bool {
	cfg := r.runtime(ctx)
	if !cfg.hasStocks() {
		return false
	}
	targets, err := r.priorityStockTargets(ctx)
	if err != nil || len(targets) == 0 {
		return false
	}
	local, err := r.store.StockList(ctx)
	if err != nil {
		return false
	}
	have := make(map[string]bool, len(local))
	for _, item := range local {
		have[item.Code] = item.LastDate != "" || item.Delisted
	}
	for code, kind := range targets {
		if !have[code] && cfg.canFetchBars(code, kind) {
			return true
		}
	}
	return false
}

func (r *Runner) priorityStockTargets(ctx context.Context) (map[string]string, error) {
	targets := make(map[string]string)
	for _, etf := range store.CoreThemeETFs() {
		targets[etf.Code] = ds.KindFund
	}
	watched, err := r.store.StockWatched(ctx)
	if err != nil {
		return nil, err
	}
	for _, item := range watched {
		if item.Kind == ds.KindStock || item.Kind == ds.KindFund {
			targets[item.Code] = item.Kind
		}
	}
	accounts, err := r.store.SimAccounts(ctx)
	if err != nil {
		return nil, err
	}
	for _, account := range accounts {
		orders, err := r.store.SimOrders(ctx, account.ID)
		if err != nil {
			return nil, err
		}
		var filled []sim.Order
		for _, order := range orders {
			switch order.Status {
			case sim.StatusPending:
				targets[order.Code] = order.Kind
			case sim.StatusFilled:
				filled = append(filled, order)
			}
		}
		if len(filled) == 0 {
			continue
		}
		// 持仓数量经过除权调整，沿用模拟盘的只读回放口径。
		in, _, _, _, err := simInputs(ctx, r.store, r.runtime(ctx).hub, r.mkt, account, filled, nil, r.now())
		if err != nil {
			return nil, err
		}
		_, state := sim.Replay(in)
		for _, position := range state.Positions {
			targets[position.Code] = position.Kind
		}
	}
	return targets, nil
}
