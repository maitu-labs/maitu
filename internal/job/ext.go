package job

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/store"
)

// takeExt 取走个股数据源在拉取日线时顺带记下的扩展字段（OHLC、成交、估值，不额外请求），连同上次保存失败放回的。
// 调用方须把它与同批日线一起交给 store.SaveStockBatch；保存失败时用 keepExt 放回。
func (r *Runner) takeExt(ctx context.Context) map[string][]ds.StockExt {
	r.extMu.Lock()
	out := r.extPending
	r.extPending = nil
	r.extMu.Unlock()
	for _, s := range append(slices.Clone(r.runtime(ctx).stocks), r.runtime(ctx).funds...) {
		ec, ok := s.(ds.ExtCollector)
		if !ok {
			continue
		}
		for code, rows := range ec.TakeExt() {
			if out == nil {
				out = map[string][]ds.StockExt{}
			}
			out[code] = append(out[code], rows...)
		}
	}
	return out
}

// keepExt 把没能落盘的扩展字段放回，下次 takeExt 时一起提交。
func (r *Runner) keepExt(ext map[string][]ds.StockExt) {
	if len(ext) == 0 {
		return
	}
	r.extMu.Lock()
	defer r.extMu.Unlock()
	if r.extPending == nil {
		r.extPending = map[string][]ds.StockExt{}
	}
	for code, rows := range ext {
		// 放回的在前：之后再拉到的同一天以后出现的为准（store 端按此去重）。
		r.extPending[code] = append(slices.Clone(rows), r.extPending[code]...)
	}
}

// saveStockBatch 把一批日线与同批拉到的扩展字段在同一个事务里落盘，再保存顺带拿到的股本变迁。
// cover 是每只证券这次向数据源要的是哪一段（见 store.SaveStockBatchCovering）。
func (r *Runner) saveStockBatch(ctx context.Context, bySource map[string]map[string][]ds.StockBar, cover map[string]store.BarCover) error {
	ext := r.takeExt(ctx)
	if err := r.store.SaveStockBatchCovering(ctx, bySource, ext, cover); err != nil {
		r.keepExt(ext)
		return err
	}
	return r.collectShares(ctx)
}

// collectShares 保存股本变迁（估值原料）：tdx 拉日线时已顺带查过除权除息表，不额外请求。
func (r *Runner) collectShares(ctx context.Context) error {
	for _, s := range r.runtime(ctx).stocks {
		if sc, ok := s.(ds.ShareCollector); ok {
			if shares := sc.TakeShares(); len(shares) > 0 {
				if err := r.saveShares(ctx, shares); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// ExtBackfillFrom 是扩展字段回填的默认起点：约 10 年，够 K 线与估值分位使用。
// 实测（2026-11-26）：5,474 只股票、1,161 万行，stockdb 回填 3 分钟，库体积增加约 1.2 GB。
const ExtBackfillFrom = "2015-01-01"

// StartExtBackfill 在后台从第一个能提供 PE / PB 的个股数据源（通常是 stockdb）回填 A 股的扩展字段。
// tdx 只有开高低收、不含估值，不参与回填（日常同步仍会顺带记下它的开高低收）。
// 逐只按代码查询（不发全市场查询），已覆盖到 from 的股票跳过，可中断后续跑。
func (r *Runner) StartExtBackfill(from string) (*Status, error) {
	ctx := r.withRuntime(context.Background())
	src, err := r.extSource(ctx)
	if err != nil {
		return nil, err
	}
	ctx, id, err := r.begin(ctx, "ext-backfill")
	if err != nil {
		return nil, err
	}
	initial := r.Current()
	go func() {
		state, detail := "done", "扩展字段回填完成"
		if err := r.extBackfill(ctx, src, from); err != nil {
			state, detail = "failed", err.Error()
			r.logf("✗ %v", err)
		}
		r.finish(id, state, detail)
	}()
	return initial, nil
}

// RunExtBackfill 同步执行（供 CLI 使用）。
func (r *Runner) RunExtBackfill(ctx context.Context, from string) (*Status, error) {
	ctx = r.withRuntime(ctx)
	src, err := r.extSource(ctx)
	if err != nil {
		return nil, err
	}
	ctx, id, err := r.begin(ctx, "ext-backfill")
	if err != nil {
		return nil, err
	}
	state, detail := "done", "扩展字段回填完成"
	if err := r.extBackfill(ctx, src, from); err != nil {
		state, detail = "failed", err.Error()
		r.logf("✗ %v", err)
	}
	return r.finish(id, state, detail), nil
}

// ErrNoValuationSource 表示没有能提供 PE / PB 的个股数据源，扩展字段回填无法进行。
var ErrNoValuationSource = errors.New("没有能直接提供 PE / PB 的个股数据源（stockdb，或在清单 capabilities 中声明 valuation 并在扩展字段里带估值的外部插件）；只启用了 tdx 时请改用“个股估值”（mt valuation），由通达信股本与财报按本地日线推算")

// HasValuationSource 报告当前有没有可用的估值数据源（能提供 PE / PB / 市值，且可达）。选股页据此决定
// 估值缺失时给“一键回填”还是说明“需要估值数据源”。数据源实现了 ds.Pinger 时探测一次（短超时），
// 结果缓存 5 分钟，避免每次选股请求都去探测。
func (r *Runner) HasValuationSource(ctx context.Context) bool {
	src, err := r.extSource(r.withRuntime(ctx))
	if err != nil {
		return false
	}
	p, ok := src.(ds.Pinger)
	if !ok {
		return true
	}
	valuationProbe.Lock()
	defer valuationProbe.Unlock()
	key := fmt.Sprintf("%s|%p", src.Name(), src)
	if valuationProbe.key == key && time.Since(valuationProbe.at) < valuationProbeTTL {
		return valuationProbe.ok
	}
	pctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	ok = p.Ping(pctx) == nil
	if ctx.Err() == nil {
		valuationProbe.key, valuationProbe.at, valuationProbe.ok = key, time.Now(), ok
	}
	return ok
}

const valuationProbeTTL = 5 * time.Minute

// valuationProbe 缓存最近一次估值数据源可达性探测（按数据源实例区分，配置变更后自然失效）。
var valuationProbe struct {
	sync.Mutex
	key string
	at  time.Time
	ok  bool
}

// extSource 选择第一个能在扩展字段中提供 PE / PB 的个股数据源。
func (r *Runner) extSource(ctx context.Context) (ds.StockSource, error) {
	for _, s := range r.runtime(ctx).stocks {
		if ds.ProvidesValuation(s) {
			return s, nil
		}
	}
	return nil, ErrNoValuationSource
}

func (r *Runner) extBackfill(ctx context.Context, src ds.StockSource, from string) error {
	ec := src.(ds.ExtCollector)
	r.keepExt(ec.TakeExt()) // 之前残留的（例如日线保存失败后没取走的）放回待保存，不丢弃
	list, err := r.store.StockList(ctx)
	if err != nil {
		return err
	}
	done, err := r.store.ExtCoveredFrom(ctx, from)
	if err != nil {
		return err
	}
	var codes []string
	for _, s := range list {
		if s.Kind == ds.KindStock && s.LastDate != "" && s.LastDate >= from && !done[s.Code] {
			codes = append(codes, s.Code)
		}
	}
	r.logf("扩展字段回填：来源 %s，%s 起，需处理 %d 只股票（已覆盖的 %d 只跳过）", src.Name(), from, len(codes), len(done))
	r.update(func(s *Status) { s.Total, s.Done, s.Current = len(codes), 0, "ext" })
	began := r.now()

	jobs := make(chan string)
	var wg sync.WaitGroup
	var mu sync.Mutex
	var failed []string
	for range r.runtime(ctx).stockConc {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for code := range jobs {
				if _, err := src.Bars(ctx, code, from, ""); err != nil {
					mu.Lock()
					failed = append(failed, code)
					if len(failed) <= 5 {
						r.logf("✗ %s：%v", code, err)
					}
					mu.Unlock()
				}
				r.update(func(s *Status) { s.Done++ })
			}
		}()
	}
	saveErr := error(nil)
	changed := false
	defer func() {
		if changed {
			r.stocksUpdated()
		}
	}()
	save := func() error {
		ext := ec.TakeExt()
		if err := r.store.SaveStockExt(ctx, ext); err != nil {
			return err
		}
		changed = changed || len(ext) > 0
		return nil
	}
	for i, code := range codes {
		if ctx.Err() != nil {
			break
		}
		jobs <- code
		if (i+1)%200 == 0 {
			if saveErr = save(); saveErr != nil {
				break
			}
			r.logf("… 已处理 %d / %d 只（%v）", i+1, len(codes), r.now().Sub(began).Round(time.Second))
		}
	}
	close(jobs)
	wg.Wait()
	if err := save(); saveErr == nil {
		saveErr = err
	}
	r.collectNames(ctx)
	if saveErr != nil {
		return saveErr
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("已中断（已保存的部分保留，下次跳过）：%w", err)
	}
	r.logf("✓ 扩展字段回填：%d 只，耗时 %v；失败 %d 只（下次重试）", len(codes)-len(failed), r.now().Sub(began).Round(time.Second), len(failed))
	return nil
}

func (r *Runner) stockExtByDate(ctx context.Context, code string) (map[string]ds.StockExt, error) {
	exts, err := r.store.StockExt(ctx, code)
	if err != nil {
		return nil, err
	}
	byDate := make(map[string]ds.StockExt, len(exts))
	for _, e := range exts {
		byDate[e.Date] = e
	}
	return byDate, nil
}
