package job

import (
	"context"
	"errors"
	"fmt"
	"time"

	ds "market-thermometer/internal/datasource"
)

const multiplierJob = "tencent-multipliers"

func (r *Runner) multiplierSource(ctx context.Context) ds.StockSource {
	for _, src := range r.runtime(ctx).stocks {
		if src.Name() == "tdx" {
			return src
		}
	}
	return nil
}

// correctTencent 仅在有通达信可供核对时运行。一次只问一只，不走有回退的 fetchBars，避免拿腾讯自证。
// 返回是否还需重算、是否还有未核对的证券。分片到时、取消或有前台任务时保留尚未处理的队列。
func (r *Runner) correctTencent(ctx context.Context, sliced bool) (dirty, more bool, err error) {
	src := r.multiplierSource(ctx)
	if src == nil {
		return false, false, nil
	}
	todo, dirty, err := r.store.PendingMultipliers(ctx)
	if err != nil {
		return false, false, err
	}
	slice := ctx
	if sliced {
		var cancel context.CancelFunc
		slice, cancel = context.WithTimeout(ctx, time.Minute)
		defer cancel()
	}
	var count, failures int
	defer func() {
		if count > 0 {
			r.stocksUpdated()
			r.logf("已校正 %d 根腾讯日线除权乘数，未改动原价和成交", count)
		}
	}()
	for i, item := range todo {
		if slice.Err() != nil || r.multiplierYield() {
			return dirty, true, ctx.Err()
		}
		from, to, err := r.store.MultiplierRange(slice, item.Code)
		if err != nil {
			return dirty, true, err
		}
		var bars []ds.StockBar
		if from != "" {
			bars, _, err = ds.BarsWithExt(slice, src, item.Code, from, to)
			if slice.Err() != nil {
				return dirty, true, ctx.Err()
			}
			if err != nil || len(bars) == 0 || bars[len(bars)-1].Date < to {
				r.logf("除权核对：%s 通达信日线未取全，稍后继续", item.Code)
				if err := r.store.DeferMultiplier(ctx, item); err != nil {
					return dirty, true, err
				}
				failures++
				if failures >= 3 {
					return dirty, true, fmt.Errorf("通达信未取全 %d 只股票，已保留核对进度", failures)
				}
				continue
			}
		}
		n, skipped, err := r.store.ApplyMultipliers(ctx, item, bars)
		count += n
		dirty = dirty || n > 0
		if err != nil {
			return dirty, true, err
		}
		if skipped > 0 {
			r.logf("除权核对：%s 有 %d 根不符合校正条件，已保留原值", item.Code, skipped)
		}
		if (i+1)%10 == 0 {
			r.logf("腾讯日线除权核对：%d / %d", i+1, len(todo))
		}
	}
	if failures > 0 {
		return dirty, true, fmt.Errorf("还有 %d 只股票未能核对除权，已保留进度", failures)
	}
	return dirty, false, nil
}

func (r *Runner) multiplierYield() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cur != nil && r.cur.yield
}

// 与估值历史订正一样，等每日全市场、核心重试、初始化让出任务槽后再做。
// 自动订正不用 RunDerivedLocal，它还会处理模拟盘跟单。
func (s *Scheduler) tickMultipliers(ctx context.Context, today string) {
	r := s.runner
	if !s.canCorrectHistory(ctx, today, s.nextMultipliers) || r.multiplierSource(ctx) == nil {
		return
	}
	needed, err := r.store.NeedsMultiplierCheck(ctx)
	if err != nil {
		s.logf("读取除权核对进度失败：%v", err)
		s.nextMultipliers = s.now().Add(time.Minute)
		return
	}
	if !needed {
		s.nextMultipliers = atShanghai(today, 24*time.Hour)
		return
	}
	status, more, err := r.runMultiplierCheck(ctx, true)
	if err != nil {
		return
	}
	s.nextMultipliers = atShanghai(today, 24*time.Hour)
	if status.State == "partial" {
		s.nextMultipliers = s.now().Add(30 * time.Minute)
	} else if more && status.State != "canceled" {
		s.nextMultipliers = s.now().Add(time.Minute)
	}
}

// RunMultiplierCheck 供停服后从命令行单独处理待核对项，无需同步全市场或触发跟单。
func (r *Runner) RunMultiplierCheck(ctx context.Context) (*Status, error) {
	status, _, err := r.runMultiplierCheck(ctx, false)
	return status, err
}

func (r *Runner) runMultiplierCheck(ctx context.Context, sliced bool) (*Status, bool, error) {
	ctx = r.withRuntime(ctx)
	if r.multiplierSource(ctx) == nil {
		return nil, false, errors.New("请先启用通达信个股数据源")
	}
	run, id, err := r.begin(ctx, multiplierJob)
	if err != nil {
		return nil, false, err
	}
	r.update(func(st *Status) { st.Phase = "stocks" })
	dirty, more, err := r.correctTencent(run, sliced)
	// 一只取数失败不能耽误其他已校正的股票重算。连续分片时最后一片再全量算一次。
	if dirty && (!more || err != nil) && !r.multiplierYield() && run.Err() == nil {
		rebuildErr := r.computeDerived(run, true)
		if rebuildErr == nil {
			_, rebuildErr = Score(run, r.store, r.runtime(run).hub, r.mkt, r.now())
		}
		if rebuildErr == nil {
			rebuildErr = r.store.MultipliersRebuilt(run)
		}
		err = errors.Join(err, rebuildErr)
	}
	state, detail := "done", "腾讯日线除权已核对"
	more = more || r.multiplierYield()
	if more {
		detail = "已保存除权核对进度，稍后继续"
	}
	if err != nil {
		state, detail = "partial", err.Error()
	}
	r.logf("%s", detail)
	return r.finish(id, state, detail), more, nil
}

// 初始化、完整同步本来就会全量重算广度和打分。核对失败只留进度，不影响今天的数据。
func (r *Runner) checkBeforeBreadth(ctx context.Context) bool {
	dirty, _, err := r.correctTencent(ctx, true)
	if err != nil {
		r.logf("腾讯日线除权核对：%v", err)
	}
	return dirty
}

func (r *Runner) finishMultiplierRebuild(ctx context.Context, dirty bool, state string) {
	if dirty && state == "done" && ctx.Err() == nil {
		if err := r.store.MultipliersRebuilt(ctx); err != nil {
			r.logf("保存除权重算进度失败：%v", err)
		}
	}
}
