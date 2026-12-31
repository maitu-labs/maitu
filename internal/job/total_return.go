package job

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"sync"
	"time"

	"market-thermometer/internal/backtest"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/datasource/csindex"
	"market-thermometer/internal/store"
)

// TotalReturnProgress 只报告真正缺点位的区间，不阻塞已能比较的较短回测。
type TotalReturnProgress struct {
	days     map[store.MarketNeeds]string
	Screener string      `json:"screener,omitempty"`
	FullDay  string      `json:"fullDay,omitempty"`
	Gaps     [][2]string `json:"gaps,omitempty"`
	From     string      `json:"from,omitempty"`
	To       string      `json:"to,omitempty"`
	Message  string      `json:"message,omitempty"`
	RetryAt  time.Time   `json:"-"`
	Pending  bool        `json:"-"`
}

type totalReturnSync struct {
	mu                 sync.Mutex
	running, scheduled bool
	wake, changed      chan struct{}
	progress           TotalReturnProgress
	onChange           func(context.Context)
}

const trRetryKey = "sync.hs300tr.retry"

type trRetry struct {
	Failures int
	Next     time.Time
	Pending  bool // 请求成功，仅当日点位尚未返回
	Done     int  // 只用于显示进度，续补范围以库里的真实缺口为准
}

func (r *Runner) hasTotalReturnSource(ctx context.Context) bool {
	hub := r.runtime(ctx).hub
	return hub != nil && slices.Contains(hub.Route(ds.CNHS300TRClose), "csindex")
}

func (r *Runner) TotalReturnProgress() TotalReturnProgress {
	if r == nil {
		return TotalReturnProgress{}
	}
	r.tr.mu.Lock()
	defer r.tr.mu.Unlock()
	return r.tr.progress
}

func (r *Runner) TotalReturnAuto() bool {
	if r == nil {
		return false
	}
	r.tr.mu.Lock()
	defer r.tr.mu.Unlock()
	return r.tr.scheduled
}

// BacktestBenchmark 按本地实值核对，补数任务只提供进度提示。每个列表请求只查一次。
func (r *Runner) BacktestBenchmark(ctx context.Context) (TotalReturnProgress, error) {
	p := r.TotalReturnProgress()
	gaps, err := r.store.HS300TotalReturnGaps(ctx)
	if err != nil || len(gaps) == 0 {
		return TotalReturnProgress{}, err
	}
	p.Gaps, p.From, p.To = gaps, gaps[0][0], gaps[len(gaps)-1][1]
	if p.Message == "" {
		p.Message = "缺沪深300 全收益实值"
	}
	stats, err := r.store.StockStats(ctx)
	p.FullDay = stats.Last
	p.days = make(map[store.MarketNeeds]string)
	return p, err
}

// ForMarket 同一请求中，相同估值要求只查一次正式截止日。自导小样本的选股仍用日线末日。
func (p TotalReturnProgress) ForMarket(ctx context.Context, st *store.Store, spec backtest.MultiFactorSpec) (TotalReturnProgress, error) {
	if p.days == nil {
		return p, nil
	}
	key := MarketNeeds(spec)
	day, ok := p.days[key]
	if !ok {
		var err error
		day, err = BacktestMarketDay(ctx, st, spec)
		if err != nil && !errors.Is(err, store.ErrMarketFilling) {
			return TotalReturnProgress{}, err
		}
		if err == nil && day == "" {
			day = p.FullDay
		}
		p.days[key] = day
	}
	if day == "" {
		return TotalReturnProgress{}, nil
	}
	p.FullDay = day
	p.Screener = p.ForScreener()
	return p, nil
}

// ForScreener 与选股任务共用截止日，不能从今天或最新指数日期倒推。
func (p TotalReturnProgress) ForScreener() string {
	day, err := time.Parse(time.DateOnly, p.FullDay)
	if err != nil {
		return ""
	}
	return p.For(day.AddDate(-trackBacktestYears, 0, 0).Format(time.DateOnly), p.FullDay)
}

func (p TotalReturnProgress) For(from, to string) string {
	if p.FullDay != "" && (to == "" || p.FullDay < to) {
		to = p.FullDay
	}
	if to != "" && to < from {
		return ""
	}
	if len(p.Gaps) > 0 {
		for _, gap := range p.Gaps {
			if gap[1] >= from && (to == "" || gap[0] <= to) {
				return max(from, gap[0]) + " 起" + p.Message
			}
		}
		return ""
	}
	if p.To < from || (to != "" && p.From > to) {
		return ""
	}
	return p.Message
}

func (r *Runner) OnTotalReturnUpdated(fn func(context.Context)) {
	r.tr.mu.Lock()
	defer r.tr.mu.Unlock()
	r.tr.onChange = fn
}

// 独立于首次初始化的打分门槛。已完成初始化的老库也会在启动时核对一次，之后由核心同步和失败退避唤醒。
func (r *Runner) RunTotalReturnHistory(ctx context.Context) {
	r.tr.mu.Lock()
	r.tr.scheduled = true
	r.tr.mu.Unlock()
	defer func() { r.tr.mu.Lock(); r.tr.scheduled = false; r.tr.mu.Unlock() }()
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		case <-r.tr.wake:
		}
		err := r.fillTotalReturn(r.withRuntime(ctx))
		if err != nil && ctx.Err() == nil {
			log.Printf("沪深300 全收益实值补齐失败：%v", err)
		}
		// 如果启动时另一条核心同步已在下载，不并发请求，稍后接管它的退避时间。
		r.tr.mu.Lock()
		running, next := r.tr.running, r.tr.progress.RetryAt
		r.tr.mu.Unlock()
		switch {
		case running:
			timer.Reset(time.Minute)
		case err != nil && next.IsZero():
			timer.Reset(5 * time.Minute) // 本地读写出错时也别等到下个交易日
		case !next.IsZero():
			timer.Reset(max(time.Minute, next.Sub(r.now())))
		default:
			timer.Stop()
		}
	}
}

func (r *Runner) syncCoreTotalReturn(ctx context.Context, mode coreMode) error {
	if r.TotalReturnAuto() {
		select {
		case r.tr.wake <- struct{}{}:
		default:
		}
		return nil
	}
	// 手工初始化、CLI 同步也走相同的缺口检查。极速同步不把长历史塞进数秒的预算。
	if mode == coreFast {
		return nil
	}
	return r.fillTotalReturn(ctx)
}

// 与中证源的 FetchPerfSegments 共用两年边界。逐段调用源，才能在下一次请求前提交上一段。
func (r *Runner) totalReturnSegments(ctx context.Context, p TotalReturnProgress) ([][2]time.Time, error) {
	from, err := time.Parse(time.DateOnly, p.From)
	if err != nil {
		return nil, err
	}
	to, err := time.Parse(time.DateOnly, p.To)
	if err != nil {
		return nil, err
	}
	var pending [][2]time.Time
	for _, seg := range csindex.PerfSegments(from, to) {
		c, err := r.store.HS300TotalReturnRange(ctx, seg[0].Format(time.DateOnly), seg[1].Format(time.DateOnly))
		if err != nil {
			return nil, err
		}
		if c.GapFrom != "" {
			pending = append(pending, seg)
		}
	}
	return pending, nil
}

func (r *Runner) fillTotalReturn(ctx context.Context) error {
	r.tr.mu.Lock()
	if r.tr.running {
		r.tr.mu.Unlock()
		return nil
	}
	r.tr.running = true
	r.tr.mu.Unlock()
	defer func() { r.tr.mu.Lock(); r.tr.running = false; r.tr.mu.Unlock() }()
	set := func(p TotalReturnProgress) { r.tr.mu.Lock(); r.tr.progress = p; r.tr.mu.Unlock() }
	if !r.hasTotalReturnSource(ctx) {
		set(TotalReturnProgress{})
		return nil
	}
	before, err := r.store.HS300TotalReturnCoverage(ctx)
	if err != nil {
		return err
	}
	if before.GapFrom == "" {
		set(TotalReturnProgress{})
		return nil
	}

	var retry trRetry
	if _, err = r.store.LoadJSON(ctx, trRetryKey, &retry); err != nil {
		return err
	}
	p := TotalReturnProgress{From: before.GapFrom, To: before.GapTo}
	segments, err := r.totalReturnSegments(ctx, p)
	if err != nil {
		return err
	}
	total := retry.Done + len(segments)
	progress := func() string { return fmt.Sprintf("已补 %d / %d 段", retry.Done, total) }
	waiting := func() {
		p.RetryAt = retry.Next
		p.Message = "缺沪深300 全收益实值，" + progress() + "，中证暂无可用数据"
		p.Pending = retry.Pending && p.From == r.now().In(ds.Shanghai).Format(time.DateOnly) && p.From == p.To
		if p.Pending {
			p.Message = "等待中证公布 " + p.From + " 的沪深300 全收益实值"
		}
		r.tr.mu.Lock()
		if r.tr.scheduled {
			p.Message += retry.Next.In(ds.Shanghai).Format("，01-02 15:04 自动再试")
		}
		r.tr.progress = p
		r.tr.mu.Unlock()
	}
	if r.now().Before(retry.Next) {
		waiting()
		return nil
	}

	for i, seg := range segments {
		p.Message = fmt.Sprintf("对照数据正在补，%s，约 %d 分钟", progress(), (len(segments)-i+2)/3)
		set(p)
		var pts []ds.Point
		pts, err = r.runtime(ctx).hub.FetchFrom(ctx, "csindex", ds.CNHS300TRClose, seg[0], seg[1])
		if err != nil {
			break
		}
		start, end := seg[0].Format(time.DateOnly), seg[1].Format(time.DateOnly)
		pts = slices.DeleteFunc(pts, func(pt ds.Point) bool { return pt.Date < start || pt.Date > end || !(pt.Value > 0) })
		_, err = r.store.UpsertPoints(ctx, ds.CNHS300TRClose, "csindex", pts, r.now())
		if err != nil {
			break
		}
		c, readErr := r.store.HS300TotalReturnRange(ctx, start, end)
		if readErr != nil {
			err = readErr
			break
		}
		if c.GapFrom == "" {
			retry.Done++
		}
	}
	if ctx.Err() != nil {
		set(TotalReturnProgress{})
		return ctx.Err()
	}
	after, readErr := r.store.HS300TotalReturnCoverage(ctx)
	if readErr != nil {
		err = readErr
	}
	if readErr == nil && after.GapFrom == "" {
		err = nil
		retry = trRetry{}
		set(TotalReturnProgress{})
	} else {
		if readErr == nil {
			p.From, p.To = after.GapFrom, after.GapTo
		}
		now := r.now().In(ds.Shanghai)
		_, deadline := ScheduleWindow(ctx, r.store, DefaultScheduleStart, DefaultScheduleDeadline)
		retry.Pending = err == nil && p.From == now.Format(time.DateOnly) && p.From == p.To && now.Before(atShanghai(p.From, deadline))
		if err == nil && !retry.Pending {
			err = fmt.Errorf("中证全收益实值仍缺 %s", p.From)
		}
		retry.Failures++
		retry.Next = now.Add(min(6*time.Hour, 5*time.Minute<<min(retry.Failures-1, 7)))
		if retry.Pending && retry.Next.After(atShanghai(p.From, deadline)) {
			retry.Next = atShanghai(p.From, deadline)
		}
		waiting()
	}
	r.noteDomainResult(ctx, CoreHealthDomainKey(ds.CNHS300TRClose), err)
	saveErr := r.store.SaveJSON(ctx, trRetryKey, retry)
	if readErr == nil && after.Real > before.Real {
		select {
		case r.tr.changed <- struct{}{}:
		default:
		}
		r.tr.mu.Lock()
		fn := r.tr.onChange
		r.tr.mu.Unlock()
		if fn != nil {
			fn(ctx)
		}
	}
	if err != nil {
		return err
	}
	return saveErr
}
