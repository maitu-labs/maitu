package job

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"sync"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/notify"
	"market-thermometer/internal/store"
)

type StrategyWatcher struct {
	runner      *Runner
	dates       chan string
	missed      chan string // 启动检查或日线补齐后的补评，不触发盘后简报
	waitingBars sync.Map    // 策略 ID → 首轮缺少日线的日期
	send        func(context.Context, Outgoing)
}

func NewStrategyWatcher(r *Runner, p *Pusher) *StrategyWatcher {
	return &StrategyWatcher{runner: r, dates: make(chan string, 1), missed: make(chan string, 1), send: func(ctx context.Context, out Outgoing) {
		if p == nil {
			return
		}
		if out.StrategyID > 0 {
			out.Message.Link = p.StrategyLink(out.StrategyID)
		}
		if _, err := p.Deliver(ctx, out); err != nil {
			log.Printf("策略巡检通知渠道: %v", err)
		}
	}}
}

func (w *StrategyWatcher) Run(ctx context.Context, afterEvaluation func(context.Context, string)) {
	for {
		select {
		case <-ctx.Done():
			return
		case date := <-w.missed:
			evalCtx, cancel := context.WithTimeout(ctx, 4*time.Minute)
			err := w.evaluateMissed(evalCtx, date)
			cancel()
			if err != nil && ctx.Err() == nil {
				log.Printf("补评：策略收盘巡检 %s: %v", date, err)
			}
		case date := <-w.dates:
			evalCtx, cancel := context.WithTimeout(ctx, 4*time.Minute)
			err := w.Evaluate(evalCtx, date)
			cancel()
			if err != nil && ctx.Err() == nil {
				log.Printf("策略收盘巡检 %s: %v", date, err)
			}
			if afterEvaluation != nil && ctx.Err() == nil {
				afterEvaluation(ctx, date)
			}
		}
	}
}

func (w *StrategyWatcher) enqueue(now time.Time) {
	local := now.In(ds.Shanghai)
	date := local.Format(time.DateOnly)
	if local.Weekday() == time.Saturday || local.Weekday() == time.Sunday || ds.LatestFinalDate(now) != date {
		return
	}
	select {
	case w.dates <- date:
	default:
	}
}

func (w *StrategyWatcher) enqueueMissed(date string) {
	select {
	case w.missed <- date:
	default:
	}
}

func (w *StrategyWatcher) evaluateMissed(ctx context.Context, date string) error {
	return w.evaluate(ctx, date, func(item store.CustomStrategyItem) bool {
		waiting, _ := w.waitingBars.Load(item.ID)
		return missedWatch(item, date) || waiting == date
	})
}

func (w *StrategyWatcher) Evaluate(ctx context.Context, date string) error {
	return w.evaluate(ctx, date, func(store.CustomStrategyItem) bool { return true })
}

// evaluate 只巡检 want 选中的策略。
func (w *StrategyWatcher) evaluate(ctx context.Context, date string, want func(store.CustomStrategyItem) bool) error {
	items, err := w.runner.store.ListCustomStrategies(ctx)
	if err != nil {
		return err
	}
	var failures []error
	for _, item := range items {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !item.WatchEnabled || !want(item) || (item.Spec.Rotation == nil && item.Spec.Target.IsCrypto()) {
			continue // 加密策略不参与收盘巡检（开启时已拒绝，这里防御旧数据）
		}
		// v7：用到温度、当天分数降级或没算出的先不判断：按不完整的分数推一次，补齐后方向变了又会再推一次。
		// 补齐重算后会再巡检（finishDailySync 与 followAfterRescore），那时只推最终结果。
		if gap, err := w.runner.followGap(ctx, customStrategyDef(item), date); err != nil {
			failures = append(failures, fmt.Errorf("策略 %d: %w", item.ID, err))
			continue
		} else if gap.Text != "" {
			log.Printf("策略收盘巡检 %s：策略 %d 先不判断，%s", date, item.ID, gap.Text)
			continue
		}
		side, summary, err := w.signal(ctx, item, date)
		if err != nil {
			failures = append(failures, fmt.Errorf("策略 %d: %w", item.ID, err))
			continue
		}
		if side == "" {
			continue
		}
		created, err := w.runner.store.RecordCustomStrategySignal(ctx, item.ID, date, side, summary, w.runner.now())
		if err != nil {
			failures = append(failures, err)
			continue
		}
		if created && w.send != nil {
			w.send(ctx, Outgoing{Key: fmt.Sprintf("strategy:%d:%s:%s", item.ID, date, side), Category: NotifyStrategy, StrategyID: item.ID,
				Message: notify.Message{Title: "策略收盘信号 · " + item.Name, Lines: []string{date, summary}}})
		}
	}
	return errors.Join(failures...)
}

func (w *StrategyWatcher) signal(ctx context.Context, item store.CustomStrategyItem, date string) (string, string, error) {
	if item.Spec.Rotation != nil {
		spec := *item.Spec.Rotation
		spec.To = date
		res, err := w.runner.RunRotationBacktest(ctx, spec, true)
		if err != nil || !res.TargetChanged || res.TargetDate != date {
			return "", "", err
		}
		codes := []string{}
		for code := range res.Target {
			codes = append(codes, code)
		}
		slices.Sort(codes)
		var lines []string
		for _, code := range codes {
			lines = append(lines, fmt.Sprintf("%s %.1f%%（收盘 %.3f）", code, res.Target[code]*100, res.TargetPrices[code]))
		}
		if len(lines) == 0 {
			lines = append(lines, "现金 100%")
		}
		return "rebalance", fmt.Sprintf("%s 轮动，目标仓位 %s", spec.Factor, strings.Join(lines, "、")), nil
	}
	spec := item.Spec
	spec.To = date
	spec.Benchmark = ""
	// 重点标的之外的日线可能要等全市场任务才到。补评只读本地，仍缺就等下次重算。
	waiting, _ := w.waitingBars.Load(item.ID)
	res, err := w.runner.RunCustomBacktest(ctx, spec, waiting != date)
	if spec.Target.Kind == store.SecStock || spec.Target.Kind == store.SecFund {
		if errors.Is(err, errMissingStrategyBars) || (err == nil && res.To < date) {
			w.waitingBars.Store(item.ID, date)
			return "", "", nil
		}
		if err == nil {
			w.waitingBars.Delete(item.ID)
		}
	}
	if err != nil || len(res.Position) == 0 || res.To != date {
		return "", "", err
	}
	weight, mark := res.CloseIntent()
	if mark.Date != date || (mark.Side != "buy" && mark.Side != "sell") {
		return "", "", nil
	}
	previous := 0.0
	if i := len(res.Position) - 2 + spec.ExecLag; i >= 0 {
		previous = res.Position[i]
	}
	return mark.Side, fmt.Sprintf("%s %s，收盘 %.3f，目标仓位 %.1f%% → %.1f%%。%s", res.Spec.Target.Code, res.Spec.Target.Name, mark.Price, previous*100, weight*100, mark.Reason), nil
}
