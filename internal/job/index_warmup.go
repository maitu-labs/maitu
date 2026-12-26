package job

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync/atomic"
	"time"

	ds "market-thermometer/internal/datasource"
)

type IndexWarmup struct {
	runner  *Runner
	radar   func(context.Context) error
	load    func(context.Context, string, string, string, bool) ([]ds.IndexDailyBar, error)
	dates   chan string
	radarQ  chan struct{}
	busy    atomic.Bool
	lastDay string
}

func NewIndexWarmup(r *Runner, radar func(context.Context) error) *IndexWarmup {
	load := func(ctx context.Context, code, from, to string, refresh bool) ([]ds.IndexDailyBar, error) {
		return r.loadStrategyIndex(ctx, code, from, to, refresh, indexWarmup)
	}
	return &IndexWarmup{runner: r, radar: radar, load: load, dates: make(chan string, 1), radarQ: make(chan struct{}, 1)}
}

func (w *IndexWarmup) QueueDaily(date string) {
	select {
	case w.dates <- date:
	default:
	}
}

func (w *IndexWarmup) QueueRadar() {
	select {
	case w.radarQ <- struct{}{}:
	default:
	}
}

func (w *IndexWarmup) Run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case date := <-w.dates:
			if err := w.afterClose(ctx, date); err != nil && ctx.Err() == nil {
				log.Printf("收盘指数预热 %s: %v", date, err)
			}
		case <-w.radarQ:
			flag, err := w.runner.store.Setting(ctx, SettingIndexPrewarm)
			if err == nil && flag != "off" && w.radar != nil {
				warmCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
				_ = w.radar(warmCtx)
				cancel()
			}
		}
	}
}

func (w *IndexWarmup) afterClose(ctx context.Context, day string) error {
	if !w.busy.CompareAndSwap(false, true) {
		return nil
	}
	defer w.busy.Store(false)
	if w.lastDay >= day {
		return nil
	}
	flag, err := w.runner.store.Setting(ctx, SettingIndexPrewarm)
	if err != nil || flag == "off" {
		return err
	}
	latest, err := w.runner.store.LastDate(ctx, ds.CNHS300Close)
	if err != nil || latest != day {
		return err
	}
	w.lastDay = day
	warmCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	return w.warm(warmCtx, false, day, nil)
}

func (w *IndexWarmup) Start(global bool) (*Status, error) {
	if !w.busy.CompareAndSwap(false, true) {
		return nil, ErrBusy
	}
	kind := "cn-index-warmup"
	if global {
		kind = "global-index-warmup"
	}
	ctx, id, err := w.runner.begin(context.Background(), kind)
	if err != nil {
		w.busy.Store(false)
		return nil, err
	}
	initial := w.runner.Current()
	go func() {
		defer w.busy.Store(false)
		_ = w.finishWarmup(ctx, id, global)
	}()
	return initial, nil
}

func (w *IndexWarmup) runGlobal(ctx context.Context) error {
	ctx, id, err := w.runner.begin(ctx, "global-index-warmup")
	if err != nil {
		return err
	}
	return w.finishWarmup(ctx, id, true)
}

func (w *IndexWarmup) finishWarmup(ctx context.Context, id int64, global bool) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	progress := func(total int, code string, done bool) {
		w.runner.update(func(s *Status) {
			s.Total, s.Current = total, code
			if done {
				s.Done++
			}
		})
	}
	err := w.warm(ctx, global, "", progress)
	state, detail := "done", "指数行情检查完成"
	if err != nil {
		state, detail = "partial", err.Error()
		w.runner.logf("✗ %s", detail)
	}
	if w.runner.finish(id, state, detail).State == "canceled" {
		return ErrJobCanceled
	}
	return err
}

func (w *IndexWarmup) warm(ctx context.Context, global bool, day string, progress func(total int, code string, done bool)) error {
	var failures []error
	total := len(ds.MajorIndices)
	if global {
		total = len(ds.GlobalMarkets)
	} else if w.radar != nil {
		total++
		if progress != nil {
			progress(total, "估值雷达", false)
		}
		radarCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		if err := w.radar(radarCtx); err != nil {
			failures = append(failures, err)
		}
		cancel()
		if progress != nil {
			progress(total, "估值雷达", true)
		}
	}
	var lastRequest time.Time
	var yahooBlocked bool
	for _, def := range ds.StrategyIndices() {
		if (def.Global != nil) != global {
			continue
		}
		interval := 300 * time.Millisecond
		if global {
			interval = time.Second
		}
		if wait := time.Until(lastRequest.Add(interval)); wait > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(wait):
			}
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if progress != nil {
			progress(total, def.Name, false)
		}
		if yahooBlocked && def.Global.Code != "HSTECH" {
			failures = append(failures, fmt.Errorf("%s：Yahoo 行情已限流，本轮跳过", def.Name))
			if progress != nil {
				progress(total, def.Name, true)
			}
			continue
		}
		lastRequest = time.Now()
		bars, err := w.load(ctx, def.Code, "", day, true)
		if err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", def.Name, err))
			yahooBlocked = yahooBlocked || (global && def.Global.Code != "HSTECH" && ds.IsBlocked(err))
		} else if len(bars) == 0 || (day != "" && bars[len(bars)-1].Date < day) {
			failures = append(failures, fmt.Errorf("%s 未补齐目标日线", def.Name))
		}
		if progress != nil {
			progress(total, def.Name, true)
		}
	}
	return errors.Join(failures...)
}
