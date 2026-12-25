package job

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/store"
	stockval "market-thermometer/internal/valuation"
)

// 选股预备（新装提速）：全市场日线回填要一两个小时到几个小时，这期间选股页一直是“初始化中”。回填之前先花二十多分钟，
// 给每只股票取最近一页日线（通达信一页 400 根，起点落在第一页之内：一页日线加一次除权，2 次请求），当场算出选股
// 截面里它的那一行，日线本身不落库；财报下齐后再算当天的市值、PE、PB。全部取完、同一个截止日、估值也算完、
// 覆盖够数，才把整份截面一次性发布（store/screener_prep.go）。没发布之前选股页和原来一样。
//
// 和正式数据隔开：不写 stock_bar、stock_daily_ext，不动 stock_list 的日期，全市场回填照旧一只一次取全。
// 同批取到的股本、分红和后台下的财报照常写正式表，它们本来就是完整的。
//
// 进度只在内存里：中断（暂停、重启）、失败、跨了截止日，整份作废重来，最多 screenerPrepTries 次，从这一阶段开始算
// 总共不超过 screenerPrepLimit，到了就放弃、直接进正式回填。正式回填不等它。
const (
	screenerPrepDays     = 560 // 只取最近这么多自然日（约 385 个交易日），够算 200 日均线和近期涨跌
	screenerPrepTries    = 2
	screenerPrepLimit    = 60 * time.Minute
	screenerPrepCoverage = 95 // 百分比：取到日线的股票、其中算出估值的股票都要达到，才发布
	screenerPrepOnDay    = 90 // 百分比：截止日当天有日线的股票至少这么多（数据源还没出当天的日线时不发布）
)

// screenerPrepRun 是一轮预备在内存里的进度。
type screenerPrepRun struct {
	day   string // 这一轮的截止日：所有行都按这一天算
	tries int
	asked map[string]bool      // 已经向数据源问过的股票（有没有日线都算）
	items map[string]*prepItem // 取到日线的股票 → 它的那一行
}

type prepItem struct {
	row    store.ScreenerRow
	volume float64        // 截止日的成交量（算换手率）
	tail   []stockval.Bar // 最后几根收盘价（算当天估值）
}

// initScreenerPrep 做一片选股预备：最多运行 slice，yield 收到信号时提前结束（下一片接着这一轮做）。
// startedAt 是这一阶段第一次开始的时间。
func (r *Runner) initScreenerPrep(ctx context.Context, slice time.Duration, yield <-chan struct{}, startedAt time.Time) phaseResult {
	giveUp := func(why string) phaseResult {
		r.prep = nil
		return phaseResult{state: PhaseSkipped, detail: "选股预备放弃（" + why + "），直接取全市场日线；选股等正式数据"}
	}
	cfg := r.runtime(ctx)
	if len(cfg.stocks) == 0 || r.valuationSource(ctx) == nil {
		return giveUp("没有能提供日线和估值原料的个股数据源")
	}
	if mode, _ := r.store.Setting(ctx, SettingFullStocksMode); mode == FullStocksManual {
		return giveUp("全市场日线已设为仅手动同步")
	}
	if stats, err := r.store.StockStats(ctx); err != nil || stats.WithBars*2 > stats.Stocks {
		return giveUp("全市场日线已经取了一多半")
	}
	if !startedAt.IsZero() && r.now().Sub(startedAt) > screenerPrepLimit {
		return giveUp(fmt.Sprintf("超过 %v 没做完", screenerPrepLimit))
	}
	day := r.latestBarDay(ctx)
	run := r.prep
	// 作废重来：次数用完就放弃。
	restart := func(why string) (phaseResult, bool) {
		tries := 1
		if run != nil {
			tries = run.tries + 1
		}
		if tries >= screenerPrepTries {
			return giveUp(why + "，已重来过"), true
		}
		run = &screenerPrepRun{day: day, tries: tries, asked: map[string]bool{}, items: map[string]*prepItem{}}
		r.prep = run
		return phaseResult{}, false
	}
	switch {
	case run == nil:
		run = &screenerPrepRun{day: day, asked: map[string]bool{}, items: map[string]*prepItem{}}
		r.prep = run
	case run.day != day:
		if res, gone := restart("取到一半过了收盘，截止日变了"); gone {
			return res
		}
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
	// 财报文件（约 55 个，HTTP，不占通达信的连接）和日线同时取：日线取完时财报多半已经在本地。
	finOK := make(chan bool, 1)
	go func() {
		ok, err := r.syncFinFiles(context.WithValue(sliceCtx, finQuietKey{}, true), ctx, r.valuationSource(ctx), &valuationResult{})
		finOK <- ok && err == nil
	}()
	total, err := r.fetchScreenerPrep(sliceCtx, ctx, run)
	fin := <-finOK
	progress := fmt.Sprintf("已取最近日线 %d / %d 只", len(run.asked), total)
	valued := 0
	if err == nil && sliceCtx.Err() == nil && fin {
		valued, err = r.valueScreenerPrep(sliceCtx, ctx, run)
	}
	switch {
	case ctx.Err() != nil: // 暂停或关停：这一轮作废，继续时重来
		restart("被中断")
		return phaseResult{state: "partial", detail: "已中断"}
	case sliceCtx.Err() != nil:
		return phaseResult{state: "done", detail: "本片结束，" + progress + "，稍后继续", more: true, progress: true}
	case err != nil:
		if res, gone := restart(err.Error()); gone {
			return res
		}
		return phaseResult{state: "done", more: true, detail: progress + "；" + err.Error() + "，整份作废重来"}
	case !fin:
		return giveUp("财报文件没下齐，算不了当天的市值与估值")
	}
	onDay := 0
	for _, it := range run.items {
		if it.row.Date == day {
			onDay++
		}
	}
	if len(run.items)*100 < total*screenerPrepCoverage || onDay*100 < total*screenerPrepOnDay || valued*100 < onDay*screenerPrepCoverage || r.latestBarDay(ctx) != day {
		why := fmt.Sprintf("%d 只股票里取到日线 %d 只、%s 当天有日线 %d 只、算出估值 %d 只，不够数或已过截止日", total, len(run.items), day, onDay, valued)
		if res, gone := restart(why); gone {
			return res
		}
		return phaseResult{state: "done", more: true, detail: why + "，整份作废重来"}
	}
	rows := make([]store.ScreenerRow, 0, len(run.items))
	for _, it := range run.items {
		rows = append(rows, it.row)
	}
	if err := r.store.PublishPrepScreener(ctx, day, rows); err != nil {
		return giveUp("发布失败：" + err.Error())
	}
	r.prep = nil
	r.stocksUpdated() // 选股页重建截面
	return phaseResult{state: "done", progress: true, detail: fmt.Sprintf("%s，其中 %d 只算出了当天的市值与估值；选股可以先用（%s 的截面），完整历史接着取", progress, valued, day)}
}

// fetchScreenerPrep 给这一轮还没问过的股票取最近一页日线，当场算成截面的一行。用 ds.BarsWithExt 逐请求接收
// 开高低与成交，不碰日常同步共用的扩展缓存；只问主数据源，不回退。返回要取的股票总数。
func (r *Runner) fetchScreenerPrep(ctx, saveCtx context.Context, run *screenerPrepRun) (total int, err error) {
	list, err := r.store.StockList(saveCtx)
	if err != nil {
		return 0, err
	}
	var todo []string
	for _, s := range list {
		if s.Kind == ds.KindStock && !s.Delisted {
			total++
			if !run.asked[s.Code] {
				todo = append(todo, s.Code)
			}
		}
	}
	r.update(func(s *Status) {
		s.Phase, s.Current, s.Total, s.Done, s.planned, s.processed = "stocks", "选股预备", total, len(run.asked), len(todo), 0
	})
	defer r.update(func(s *Status) { s.planned, s.processed = 0, 0 })
	src := r.runtime(ctx).chain(ds.KindStock)[0]
	from := r.now().In(ds.Shanghai).AddDate(0, 0, -screenerPrepDays).Format(time.DateOnly)
	fetchCtx, stop := context.WithCancel(ctx)
	defer stop()
	var mu sync.Mutex
	failed, streak := 0, 0
	jobs := make(chan string)
	var wg sync.WaitGroup
	for range min(max(1, r.runtime(ctx).stockConc), initStockMaxConc) {
		wg.Go(func() {
			for code := range jobs {
				bars, ext, ferr := ds.BarsWithExt(fetchCtx, src, code, from, "")
				mu.Lock()
				switch {
				case fetchCtx.Err() != nil:
				case ferr != nil:
					failed++
					if streak++; streak >= stockMaxFails && err == nil {
						err = fmt.Errorf("日线数据源不可用，连续 %d 只失败：%w", streak, ferr)
						stop()
					}
				default:
					streak, run.asked[code] = 0, true
					if row, volume, ok := store.PrepScreenerRow(code, bars, ext, run.day); ok {
						it := &prepItem{row: row, volume: volume}
						for _, b := range bars[max(0, len(bars)-5):] {
							if b.Date <= run.day {
								it.tail = append(it.tail, stockval.Bar{D: dateInt(b.Date), Close: b.Close})
							}
						}
						run.items[code] = it
					}
					if len(run.asked)%stockBatch == 0 { // 顺带拿到的股本、分红照常进正式表
						if serr := r.collectShares(saveCtx); serr != nil && err == nil {
							err = serr
							stop()
						}
					}
				}
				asked := len(run.asked)
				mu.Unlock()
				r.update(func(s *Status) { s.processed++; s.Done = asked })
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
	if serr := r.collectShares(saveCtx); err == nil {
		err = serr
	}
	if err == nil && ctx.Err() == nil && failed*100 > total*(100-screenerPrepCoverage) {
		err = fmt.Errorf("%d 只股票没取到", failed)
	}
	return total, err
}

// valueScreenerPrep 用每只股票最后几根收盘价和正式表里的股本、财报，算出截止日的市值、PE、PB 填进它的那一行。
// 返回算出市值的只数。
func (r *Runner) valueScreenerPrep(ctx, saveCtx context.Context, run *screenerPrepRun) (valued int, err error) {
	codes := make([]string, 0, len(run.items))
	for code, it := range run.items {
		if it.row.Date == run.day {
			codes = append(codes, code)
		}
	}
	slices.Sort(codes)
	r.update(func(s *Status) { s.Current = "选股预备：当天估值" })
	for part := range slices.Chunk(codes, 500) {
		if ctx.Err() != nil {
			return valued, nil
		}
		in, err := r.store.LoadValuationInputs(saveCtx, part, prepNoBars(part)) // 只要股本和财报；日线用内存里的
		if err != nil {
			return valued, err
		}
		for _, code := range part {
			it := run.items[code]
			rows := stockval.Compute(it.tail, in.Shares[code], in.Reports[code])
			if i := len(rows) - 1; i >= 0 && rows[i].TotalMV != nil {
				store.ApplyPrepValuation(&it.row, rows[i], it.volume)
				valued++
			}
		}
	}
	return valued, nil
}

// prepNoBars 让 LoadValuationInputs 不去读正式日线表（起点设在很远的将来）。
func prepNoBars(codes []string) map[string]int {
	from := make(map[string]int, len(codes))
	for _, c := range codes {
		from[c] = 99991231
	}
	return from
}
