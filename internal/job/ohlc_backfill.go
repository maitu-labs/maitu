package job

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"sync"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/store"
)

// ---- 补齐“只有收盘价”的日线（开高低与成交量）----
//
// 2026-12 主实例首次初始化时，全市场回填按批先提交日线、再单独提交开高低；分片取消或进程重启落在两次提交之间，
// 留下约 1150 只证券、320 万根有收盘价没有开高低的历史日线（看盘页只画得出最近两周的蜡烛）。写入路径已改为
// 同一事务提交（store.SaveStockBatch）；这里把已经残缺的历史逐只从数据源重拉补上。

const ohlcBackfillKind = "ohlc-backfill"

// SettingOHLCBackfill 记下最近一次补齐的结果（OHLCBackfillResult）。
const SettingOHLCBackfill = "ohlc_backfill_result"

// OHLCBackfillResult 是最近一次补齐的结果。数据源也给不出开高低的（个别日子数据源没有这根 K 线、已退市等）记在 Unfillable，
// 数据健康页不再反复提示修复；之后缺得更多（例如又写进了残缺行）会重新提示。
type OHLCBackfillResult struct {
	At         string         `json:"at"`
	Codes      int            `json:"codes"`      // 本次处理的证券数
	Filled     int            `json:"filled"`     // 补齐的根数
	Failed     int            `json:"failed"`     // 请求失败、下次重试的证券数
	Unfillable map[string]int `json:"unfillable"` // 代码 → 补齐后仍缺的根数（数据源也没有）
}

// ohlcSaveEvery：每处理这么多只落盘一次（通达信整段历史约 5000 根一只，50 只约 25 万行）。
const ohlcSaveEvery = 50

// StartOHLCBackfill 在后台补齐只有收盘价的日线：逐只按代码向个股数据源（通常是通达信）重拉缺失区间，
// 只写开高低与成交量，不改收盘价、除权乘数与估值。可中断，下次从剩下的继续。
func (r *Runner) StartOHLCBackfill() (*Status, error) {
	ctx := r.withRuntime(context.Background())
	if !r.runtime(ctx).hasStocks() {
		return nil, ErrNoStockSource
	}
	ctx, id, err := r.begin(ctx, ohlcBackfillKind)
	if err != nil {
		return nil, err
	}
	initial := r.Current()
	go r.finishOHLCBackfill(ctx, id)
	return initial, nil
}

// RunOHLCBackfill 同步执行（供 CLI 使用）。
func (r *Runner) RunOHLCBackfill(ctx context.Context) (*Status, error) {
	ctx = r.withRuntime(ctx)
	if !r.runtime(ctx).hasStocks() {
		return nil, ErrNoStockSource
	}
	ctx, id, err := r.begin(ctx, ohlcBackfillKind)
	if err != nil {
		return nil, err
	}
	return r.finishOHLCBackfill(ctx, id), nil
}

func (r *Runner) finishOHLCBackfill(ctx context.Context, id int64) *Status {
	state, detail := "done", ""
	res, err := r.ohlcBackfill(ctx)
	switch {
	case err != nil:
		state, detail = "failed", err.Error()
		r.logf("✗ %v", err)
	case res.Codes == 0:
		detail = "日线开高低完整，无需补齐"
	default:
		detail = fmt.Sprintf("补齐 %d 根日线的开高低与成交量", res.Filled)
		if n := len(res.Unfillable); n > 0 {
			detail += fmt.Sprintf("；%d 只有个别日子数据源也没有", n)
		}
		if res.Failed > 0 {
			state = "partial"
			detail += fmt.Sprintf("；%d 只请求失败，稍后再试", res.Failed)
		}
	}
	return r.finish(id, state, detail)
}

func (r *Runner) ohlcBackfill(ctx context.Context) (OHLCBackfillResult, error) {
	res := OHLCBackfillResult{At: r.now().UTC().Format("2006-01-02T15:04:05Z"), Unfillable: map[string]int{}}
	gaps, err := r.store.StockOHLCGaps(ctx, nil)
	if err != nil {
		return res, err
	}
	if len(gaps) == 0 {
		r.logf("日线开高低完整：没有只有收盘价的日线")
		return res, r.store.SaveJSON(ctx, SettingOHLCBackfill, res)
	}
	before := 0
	for _, g := range gaps {
		before += g.Missing
	}
	res.Codes = len(gaps)
	cfg := r.runtime(ctx)
	r.logf("补齐开高低：%d 只证券共 %d 根日线只有收盘价，逐只从 %s 重拉缺失区间（只写开高低与成交量，不改收盘价与除权）",
		len(gaps), before, r.stockNames(ctx))
	r.fallbacks.Store(0)
	r.update(func(s *Status) { s.Total, s.Done, s.Current = len(gaps), 0, "ohlc" }) // 不设 phase：任务条按任务类型显示“补齐日线开高低与成交量”

	jobs := make(chan store.OHLCGap, len(gaps))
	for _, g := range gaps {
		jobs <- g
	}
	close(jobs)
	type result struct {
		code string
		err  error
	}
	results := make(chan result)
	var wg sync.WaitGroup
	for range min(len(gaps), max(1, min(cfg.stockConc, initStockMaxConc))) {
		wg.Go(func() {
			for g := range jobs {
				if ctx.Err() != nil {
					return
				}
				// 拉到今天为止：通达信按页从最新往前翻，截止日期不省请求；多出来的日子按同一天覆盖，值不变。
				_, _, err := r.fetchBars(ctx, g.Code, ds.KindOf(g.Code), g.From)
				select {
				case results <- result{g.Code, err}:
				case <-ctx.Done():
					return
				}
			}
		})
	}
	go func() { wg.Wait(); close(results) }()

	save := func() error {
		ext := r.takeExt(ctx)
		if len(ext) == 0 {
			return nil
		}
		if err := r.store.FillStockExtOHLC(ctx, ext); err != nil {
			r.keepExt(ext)
			return err
		}
		return r.collectShares(ctx)
	}
	failed := map[string]bool{}
	done, pending := 0, 0
	var saveErr error
	for res := range results {
		done++
		r.update(func(s *Status) { s.Done = done })
		if res.err != nil {
			failed[res.code] = true
			if len(failed) <= 5 {
				r.logf("✗ %s：%v", res.code, res.err)
			}
		}
		if pending++; pending >= ohlcSaveEvery && saveErr == nil {
			pending = 0
			if saveErr = save(); saveErr == nil && done%(ohlcSaveEvery*4) == 0 {
				r.logf("… 已处理 %d / %d 只", done, len(gaps))
			}
		}
	}
	if saveErr == nil {
		saveErr = save()
	}
	if saveErr != nil {
		return res, saveErr
	}
	r.stocksUpdated()
	if err := ctx.Err(); err != nil {
		return res, fmt.Errorf("已中断（已补齐的保留，下次继续）：%w", err)
	}

	codes := make([]string, len(gaps))
	for i, g := range gaps {
		codes[i] = g.Code
	}
	after, err := r.store.StockOHLCGaps(ctx, codes)
	if err != nil {
		return res, err
	}
	left := 0
	for _, g := range after {
		left += g.Missing
		if !failed[g.Code] {
			res.Unfillable[g.Code] = g.Missing
		}
	}
	res.Filled, res.Failed = before-left, len(failed)
	r.logf("✓ 补齐开高低：%d 只证券，补齐 %d 根；%d 只有个别日子数据源也没有（多为备用源多出的日子或已退市），已记下不再提示；%d 只请求失败（下次重试）",
		len(gaps), res.Filled, len(res.Unfillable), len(failed))
	if len(res.Unfillable) > 0 {
		sample := slices.Sorted(maps.Keys(res.Unfillable))
		r.logf("数据源也没有开高低的证券（前 10 只）：%v", sample[:min(10, len(sample))])
	}
	return res, r.store.SaveJSON(ctx, SettingOHLCBackfill, res)
}
