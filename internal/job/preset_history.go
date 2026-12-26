package job

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"time"

	"market-thermometer/internal/backtest"
	"market-thermometer/internal/screen"
	"market-thermometer/internal/store"
)

// ReplayHistory 只有原方案复算才能带出卡片的长历史。手改区间、持股数或费用后只展示本次回测。
func (b *PresetBacktest) ReplayHistory(spec backtest.MultiFactorSpec) *backtest.RelativeHistory {
	if ok, _ := b.Usable(); !ok || b.History == nil || b.History.From == "" || b.History.From >= b.From {
		return nil
	}
	want := *b.Spec
	if want.Validate() != nil || !reflect.DeepEqual(want, spec) {
		return nil
	}
	return b.History
}

// MultiFactorHistory 只读年度交易日历，卡片和交互回测使用相同的年度边界。
func MultiFactorHistory(ctx context.Context, st *store.Store, res backtest.MultiFactorResult) (*backtest.RelativeHistory, error) {
	// RunMultiFactor 成功时至少有三个交易日。
	cal, err := st.TradingYearCalendar(ctx, res.Dates[0], res.Dates[len(res.Dates)-1])
	if err != nil {
		return nil, err
	}
	return backtest.RelativeHistoryOf(res, cal.Open), nil
}

// 长历史的失败与无数据状态只在本进程保留，每套方案只记最近一份摘要。
type historyAttempt struct {
	version, computed string
	revision          int64
	state             string
	done, stalls      int
	retryAt           time.Time
}

func (a *historyAttempt) failed(now time.Time, done int, timedOut bool) {
	// 超时有进展时下一轮接着算。普通错误和无进展的超时只让这套方案退避。
	if timedOut && done > a.done {
		a.state, a.stalls, a.retryAt = "pending", 0, time.Time{}
	} else {
		a.state, a.stalls = "error", a.stalls+1
		a.retryAt = now.Add(min(24*time.Hour, trackTickEvery<<min(a.stalls, 7)))
	}
	a.done = done
}

func (r *Runner) historyAttemptFor(b *PresetBacktest) historyAttempt {
	v, _ := r.historyAttempts.Load(b.Preset)
	a, _ := v.(historyAttempt)
	if a.version != b.DataVersion || a.revision != b.CalendarRevision || a.computed != b.ComputedAt {
		return historyAttempt{version: b.DataVersion, computed: b.ComputedAt, revision: b.CalendarRevision}
	}
	return a
}

func (r *Runner) PresetHistoryStatus(b *PresetBacktest) string {
	if b.History != nil {
		if b.History.From == "" || b.History.From >= b.From {
			return "unavailable"
		}
		return "ready"
	}
	if state := r.historyAttemptFor(b).state; state != "" {
		return state
	}
	return "pending"
}

func (t *TrackRecorder) refreshPresetHistory(ctx context.Context, now time.Time) error {
	r := t.runner
	all, err := CachedPresetBacktests(ctx, r.store)
	if err != nil {
		return err
	}
	// 同一段月末截面一次已经筛好全部内置方案，无需为其余五套逐块重新读公司行动。
	prepared := map[[2]string]int{}
	for _, p := range screen.Presets {
		b := all[p.ID]
		if ok, _ := b.Usable(); !ok || b.History != nil {
			continue
		}
		a := r.historyAttemptFor(b)
		if a.state == "unavailable" || now.Before(a.retryAt) {
			continue
		}
		r.historyAttempts.Delete(p.ID)
		done, err := r.savePresetHistory(ctx, p, b, prepared)
		switch {
		case errors.Is(err, store.ErrMarketChanging), errors.Is(ctx.Err(), context.Canceled):
			return nil
		case err != nil:
			a.failed(now, done, ctx.Err() != nil)
			t.logf("信号表现：选股预设 %s 长历史未完成：%v", p.ID, err)
		case b.History == nil:
			a.state = "unavailable"
		default:
			continue
		}
		r.historyAttempts.Store(p.ID, a)
		if ctx.Err() != nil {
			return nil
		}
	}
	return nil
}

func (r *Runner) savePresetHistory(ctx context.Context, p screen.Preset, b *PresetBacktest, prepared map[[2]string]int) (int, error) {
	st := r.store
	// 估值、分红从 2015 年起。早期全收益缺数时只看之后连续有实值的区间。
	c, err := st.HS300TotalReturnRange(ctx, "2015-01-01", b.To)
	if err != nil {
		return 0, err
	}
	from := "2015-01-01"
	if c.GapTo != "" {
		from = shiftDate(c.GapTo, 1)
	}
	if from >= b.Spec.From || c.First >= b.From || c.First == "" {
		return 0, nil
	}
	from = max(from, c.First[:4]+"-01-01")
	spec, _ := PresetBacktestSpec(p, from, b.To)
	window := [2]string{from, b.To}
	done, ready := prepared[window]
	if !ready {
		done, _, err = r.preparePresetScreens(ctx, spec)
		if err != nil {
			return done, err
		}
		prepared[window] = done
	}
	b.History, err = r.presetHistory(ctx, spec)
	if err != nil {
		return done, err
	}
	// 准备截面期间数据可能已更新，不能把新历史拼到旧卡片上。
	current, err := CachedPresetBacktest(ctx, st, p.ID)
	if err != nil {
		return done, err
	}
	if current == nil || current.ComputedAt != b.ComputedAt || current.DataVersion != b.DataVersion {
		return done, store.ErrMarketChanging
	}
	raw, err := json.Marshal(b)
	if err != nil {
		return done, err
	}
	return done, st.SetSetting(ctx, settingTrackBacktestPre+store.SignalScreener+"."+p.ID, string(raw))
}

func (r *Runner) presetHistory(ctx context.Context, spec backtest.MultiFactorSpec) (*backtest.RelativeHistory, error) {
	var history *backtest.RelativeHistory
	err := multiFactorTask(ctx, "选股方案长区间回测").Run(ctx, func(ctx context.Context) error {
		before := r.multiFactorDataKey(ctx, spec)
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		if before == "" {
			return store.ErrMarketChanging
		}
		cal, bench, err := r.multiFactorBacktestCalendar(ctx, spec)
		if err != nil {
			return err
		}
		src := r.store.MultiFactorSource(spec.From, spec.To)
		src.SaveScreens(presetScreenFilters())
		res, err := backtest.RunPreparedPreset(ctx, src, spec, cal, bench)
		if err != nil {
			return err
		}
		if r.multiFactorDataKey(ctx, spec) != before {
			return store.ErrMarketChanging
		}
		history, err = MultiFactorHistory(ctx, r.store, res)
		return err
	})
	return history, err
}
