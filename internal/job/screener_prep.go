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

// screenerPrepDays：预备只取最近这么多自然日（约 385 个交易日），够算 200 日均线和近期涨跌。
const screenerPrepDays = 560

// initScreenerPrep 做一片选股预备：最多运行 slice，yield 收到信号时提前结束（下一片接着做，已写入的保留）。
func (r *Runner) initScreenerPrep(ctx context.Context, slice time.Duration, yield <-chan struct{}) phaseResult {
	cfg := r.runtime(ctx)
	if len(cfg.stocks) == 0 {
		return phaseResult{state: PhaseSkipped, detail: "未配置个股数据源"}
	}
	if mode, _ := r.store.Setting(ctx, SettingFullStocksMode); mode == FullStocksManual {
		return phaseResult{state: PhaseSkipped, detail: "全市场日线已设为仅手动同步"}
	}
	if stats, err := r.store.StockStats(ctx); err != nil {
		return phaseResult{state: "partial", detail: err.Error()}
	} else if stats.WithBars*2 > stats.Stocks {
		return phaseResult{state: PhaseSkipped, detail: "全市场日线已经取了一多半，不需要预备"}
	}
	sliceCtx, cancel := context.WithTimeout(ctx, slice)
	defer cancel()
	if yield != nil {
		go func() {
			select {
			case <-yield:
				cancel()
			case <-sliceCtx.Done():
			}
		}()
	}
	// 财报文件（约 55 个，HTTP，不占通达信的连接）和日线同时取：日线取完时财报多半已经在本地，可以马上算估值。
	finOK := make(chan bool, 1)
	go func() {
		src := r.valuationSource(ctx)
		if src == nil {
			finOK <- false
			return
		}
		ok, err := r.syncFinFiles(context.WithValue(sliceCtx, finQuietKey{}, true), ctx, src, &valuationResult{})
		finOK <- ok && err == nil
	}()
	done, total, err := r.fetchScreenerPrep(sliceCtx, ctx)
	fin := <-finOK
	progress := fmt.Sprintf("已取最近日线 %d / %d 只", done, total)
	if err == nil && sliceCtx.Err() == nil {
		var valued int
		if valued, err = r.valueScreenerPrep(sliceCtx, ctx, fin); err == nil {
			progress += fmt.Sprintf("，其中 %d 只算出了当天的市值与估值", valued)
		}
		r.stocksUpdated() // 选股页重建截面
	}
	switch {
	case ctx.Err() == nil && sliceCtx.Err() != nil:
		return phaseResult{state: "done", detail: "本片结束，" + progress + "，稍后继续", more: true, progress: true}
	case err != nil:
		return phaseResult{state: "partial", progress: done > 0, detail: fmt.Sprintf("%s；%v", progress, err)}
	}
	return phaseResult{state: "done", progress: true, detail: progress + "；选股可以先用，完整历史接着取"}
}

// fetchScreenerPrep 给还没进临时表的股票取最近一段日线。拉取用 ctx（分片到时就停），落库用 saveCtx。
// 同批取到的股本变迁照常存进正式的股本表（之后的估值本来就要它）；成交额、成交量随日线进临时表。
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
		if s.Kind == ds.KindStock && !s.Delisted {
			total++
			if have[s.Code] == 0 {
				todo = append(todo, s.Code)
			}
		}
	}
	done = total - len(todo)
	r.update(func(s *Status) {
		s.Phase, s.Current, s.Total, s.Done, s.planned, s.processed = "stocks", "选股预备", total, done, len(todo), 0
	})
	defer r.update(func(s *Status) { s.planned, s.processed = 0, 0 })
	r.fallbacks.Store(0)
	from := r.now().In(ds.Shanghai).AddDate(0, 0, -screenerPrepDays).Format(time.DateOnly)
	var mu sync.Mutex
	batch := map[string][]ds.StockBar{}
	failed, streak := 0, 0
	flush := func() error { // 调用方持有 mu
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
		done, batch = done+len(batch), map[string][]ds.StockBar{}
		r.update(func(s *Status) { s.Done = done })
		return r.collectShares(saveCtx)
	}
	fetchCtx, stop := context.WithCancel(ctx)
	defer stop()
	jobs := make(chan string)
	var wg sync.WaitGroup
	for range min(max(1, r.runtime(ctx).stockConc), initStockMaxConc) {
		wg.Go(func() {
			for code := range jobs {
				bars, _, ferr := r.fetchBars(fetchCtx, code, ds.KindStock, from)
				mu.Lock()
				switch {
				case fetchCtx.Err() != nil:
				case ferr != nil:
					failed++
					if streak++; streak >= stockMaxFails && err == nil {
						err = fmt.Errorf("日线数据源不可用，连续 %d 只失败后停止：%w", streak, ferr)
						stop()
					}
				default:
					streak = 0
					if len(bars) > 0 {
						batch[code] = bars
					}
					if len(batch) >= stockBatch && err == nil {
						if err = flush(); err != nil {
							stop()
						}
					}
				}
				mu.Unlock()
				r.update(func(s *Status) { s.processed++ })
			}
		})
	}
	for _, code := range todo {
		select {
		case jobs <- code:
			continue
		case <-fetchCtx.Done():
		}
		break
	}
	close(jobs)
	wg.Wait()
	if ferr := flush(); err == nil {
		err = ferr
	}
	if err == nil && ctx.Err() == nil && failed*20 > len(todo) {
		err = fmt.Errorf("%d 只股票没取到（超过 5%%）", failed)
	}
	return done, total, err
}

// valueScreenerPrep 用临时表里最新的收盘价和已有的股本、财报，算出每只股票最新一天的市值、PE、PB，写进临时表。
// 财报文件没下齐（finOK=false）时不算：缺几个报告期的 TTM 是错的；返回错误，这一阶段按部分完成稍后重试。
func (r *Runner) valueScreenerPrep(ctx, saveCtx context.Context, finOK bool) (valued int, err error) {
	if r.valuationSource(ctx) == nil {
		return 0, nil
	}
	if !finOK {
		return 0, fmt.Errorf("财报文件还没下齐，当天的市值与估值稍后补（涨跌、均线、成交额已经可以筛）")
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
