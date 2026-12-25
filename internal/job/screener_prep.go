package job

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	ds "market-thermometer/internal/datasource"
	stockval "market-thermometer/internal/valuation"
)

// 选股预备（新装提速）：全市场日线回填要一两个小时到几个小时，这期间选股页一直是空的。回填之前先花二十多分钟，
// 给每只股票取最近一页日线（通达信一页 400 根，起点落在第一页之内：一页日线加一次除权，2 次请求），放进
// 单独的临时表，再用已经取到的股本、财报算出最新一天的市值、PE、PB，让选股页先能用。
//
// 这一步和正式数据完全隔离：不写 stock_bar、stock_daily_ext，不动 stock_list 的日期，之后的全市场回填照旧
// 一只一次取全。只有选股页“最新一天”的截面在临时表还在时读它；临时表在正式的日线和估值都做完后删掉。
const (
	// screenerPrepDays：预备只取最近这么多自然日（约 385 个交易日），够算 200 日均线和近期涨跌。
	screenerPrepDays  = 560
	screenerPrepBatch = 100
)

// initScreenerPrep 做一片选股预备：最多运行 slice，yield 收到信号时提前结束（下一片接着做，已写入的保留）。
func (r *Runner) initScreenerPrep(ctx context.Context, slice time.Duration, yield <-chan struct{}) phaseResult {
	cfg := r.runtime(ctx)
	if len(cfg.stocks) == 0 {
		return phaseResult{state: PhaseSkipped, detail: "未配置个股数据源"}
	}
	if mode, _ := r.store.Setting(ctx, SettingFullStocksMode); mode == FullStocksManual {
		return phaseResult{state: PhaseSkipped, detail: "全市场日线已设为仅手动同步"}
	}
	stats, err := r.store.StockStats(ctx)
	if err != nil {
		return phaseResult{state: "partial", detail: err.Error()}
	}
	if stats.WithBars*2 > stats.Stocks {
		return phaseResult{state: PhaseSkipped, detail: "全市场日线已经取了一多半，不需要预备"}
	}
	sliceCtx, cancel := context.WithTimeout(ctx, slice)
	defer cancel()
	if yield != nil {
		stop := make(chan struct{})
		defer close(stop)
		go func() {
			select {
			case <-yield:
				cancel()
			case <-stop:
			case <-sliceCtx.Done():
			}
		}()
	}
	done, total, err := r.fetchScreenerPrep(sliceCtx, ctx)
	progress := fmt.Sprintf("已取最近日线 %d / %d 只", done, total)
	switch {
	case ctx.Err() == nil && sliceCtx.Err() != nil:
		return phaseResult{state: "done", detail: "本片结束，" + progress + "，稍后继续", more: true, progress: true}
	case err != nil:
		return phaseResult{state: "partial", detail: fmt.Sprintf("%v（%s）", err, progress)}
	}
	valued, err := r.valueScreenerPrep(sliceCtx, ctx)
	r.stocksUpdated()
	switch {
	case ctx.Err() == nil && sliceCtx.Err() != nil:
		return phaseResult{state: "done", detail: "本片结束，" + progress + "，正在算当天的市值与估值", more: true, progress: true}
	case err != nil:
		return phaseResult{state: "partial", progress: true, detail: fmt.Sprintf("%s，选股可以先用近期涨跌、均线、成交额；市值与估值稍后补：%v", progress, err)}
	}
	return phaseResult{state: "done", progress: true, detail: fmt.Sprintf("%s，其中 %d 只算出了当天的市值与估值；选股可以先用，完整历史接着取", progress, valued)}
}

// fetchScreenerPrep 给还没进临时表的股票取最近一段日线。拉取用 ctx（分片到时就停），落库用 saveCtx。
// 同批取到的股本变迁照常存进正式的股本表（之后的估值本来就要它）；开高低与成交只取成交额、成交量进临时表。
func (r *Runner) fetchScreenerPrep(ctx, saveCtx context.Context) (done, total int, err error) {
	list, err := r.store.StockList(saveCtx)
	if err != nil {
		return 0, 0, err
	}
	have, err := r.store.ScreenerPrepLast(saveCtx)
	if err != nil {
		return 0, 0, err
	}
	var todo []string
	for _, s := range list {
		if s.Kind != ds.KindStock || s.Delisted {
			continue
		}
		total++
		if have[s.Code] == 0 {
			todo = append(todo, s.Code)
		}
	}
	done = total - len(todo)
	r.update(func(s *Status) {
		s.Phase, s.Current, s.Total, s.Done, s.planned, s.processed = "stocks", "选股预备", total, done, len(todo), 0
	})
	defer r.update(func(s *Status) { s.planned, s.processed = 0, 0 })
	if len(todo) == 0 {
		return done, total, nil
	}
	r.fallbacks.Store(0)
	from := r.now().In(ds.Shanghai).AddDate(0, 0, -screenerPrepDays).Format(time.DateOnly)
	type fetched struct {
		code string
		bars []ds.StockBar
		err  error
	}
	fetchCtx, stop := context.WithCancel(ctx)
	jobs, results := make(chan string), make(chan fetched)
	var wg sync.WaitGroup
	for range min(max(1, r.runtime(ctx).stockConc), initStockMaxConc) {
		wg.Go(func() {
			for code := range jobs {
				bars, _, err := r.fetchBars(fetchCtx, code, ds.KindStock, from)
				results <- fetched{code, bars, err}
			}
		})
	}
	go func() {
		defer close(jobs)
		for _, code := range todo {
			select {
			case jobs <- code:
			case <-fetchCtx.Done():
				return
			}
		}
	}()
	go func() { wg.Wait(); close(results) }()
	defer func() {
		stop()
		for range results {
		}
	}()
	batch := map[string][]ds.StockBar{}
	flush := func() error {
		ext := map[string][]ds.StockExt{}
		for _, s := range r.runtime(ctx).stocks { // 直接从数据源取走：不经 takeExt，不和正式回填等着落盘的那份混在一起
			if ec, ok := s.(ds.ExtCollector); ok {
				for code, rows := range ec.TakeExt() {
					ext[code] = append(ext[code], rows...)
				}
			}
		}
		if err := r.store.SaveScreenerPrepBars(saveCtx, batch, ext, r.now()); err != nil {
			return err
		}
		done += len(batch)
		batch = map[string][]ds.StockBar{}
		return r.collectShares(saveCtx)
	}
	failed, streak := 0, 0
	for got := range results {
		switch {
		case got.err != nil && fetchCtx.Err() != nil:
			continue
		case got.err != nil:
			failed++
			if streak++; streak >= stockMaxFails {
				_ = flush()
				return done, total, fmt.Errorf("日线数据源不可用，连续 %d 只失败后停止：%w", streak, got.err)
			}
		default:
			streak = 0
			if len(got.bars) > 0 {
				batch[got.code] = got.bars
			}
		}
		r.update(func(s *Status) { s.processed++; s.Done = done + len(batch) })
		if len(batch) >= screenerPrepBatch {
			if err := flush(); err != nil {
				return done, total, err
			}
		}
	}
	if err := flush(); err != nil {
		return done, total, err
	}
	if ctx.Err() == nil && failed*20 > len(todo) {
		return done, total, fmt.Errorf("%d 只股票没取到（超过 5%%）", failed)
	}
	return done, total, nil
}

// valueScreenerPrep 用临时表里最新的收盘价和已有的股本、财报，算出每只股票最新一天的市值、PE、PB，写进临时表。
// 财报文件没下齐时不算（缺几个报告期的 TTM 是错的）：返回错误，这一阶段按部分完成稍后重试。返回算出估值的只数。
func (r *Runner) valueScreenerPrep(ctx, saveCtx context.Context) (int, error) {
	src := r.valuationSource(ctx)
	if src == nil {
		return 0, nil
	}
	var res valuationResult
	if finOK, err := r.syncFinFiles(ctx, saveCtx, src, &res); err != nil || !finOK {
		if err == nil {
			err = fmt.Errorf("财报文件还没下齐（这次下好 %d 个，失败 %d 个）", res.files, res.filesFailed)
		}
		return 0, err
	}
	last, err := r.store.ScreenerPrepLast(saveCtx)
	if err != nil {
		return 0, err
	}
	have, err := r.store.ShareCodes(saveCtx)
	if err != nil {
		return 0, err
	}
	var codes []string
	from := map[string]int{}
	for code, d := range last {
		if have[code] {
			codes = append(codes, code)
			from[code] = addDaysInt(d, -30) // 只算最后几根：要的是最新一天
		}
	}
	slices.Sort(codes)
	r.update(func(s *Status) { s.Current = "选股预备：当天估值" })
	valued := 0
	for part := range slices.Chunk(codes, 500) {
		if ctx.Err() != nil {
			return valued, nil
		}
		in, err := r.store.LoadScreenerPrepValuationInputs(saveCtx, part, from)
		if err != nil {
			return valued, err
		}
		latest := map[string]stockval.Row{}
		for _, code := range part {
			rows := stockval.Compute(in.Bars[code], in.Shares[code], in.Reports[code])
			if i := len(rows) - 1; i >= 0 && rows[i].TotalMV != nil {
				latest[code] = rows[i]
			}
		}
		if err := r.store.SaveScreenerPrepValuation(saveCtx, latest); err != nil {
			return valued, err
		}
		valued += len(latest)
	}
	return valued, nil
}

// dropScreenerPrep 删掉选股预备的临时表（正式的日线和估值都做完之后），并让选股快照重建。
func (r *Runner) dropScreenerPrep(ctx context.Context) {
	if !r.store.ScreenerPrepActive(ctx) {
		return
	}
	if err := r.store.DropScreenerPrep(context.WithoutCancel(ctx)); err != nil {
		r.logf("删除选股预备的临时表失败：%v", err)
		return
	}
	r.stocksUpdated()
}
