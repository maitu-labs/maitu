package job

import (
	"context"
	"encoding/json"
	"reflect"
	"time"

	"market-thermometer/internal/backtest"
	"market-thermometer/internal/screen"
	"market-thermometer/internal/store"
)

// ReplayHistory 只有原方案复算才能带出卡片的长历史。手改区间、持股数或费用后只展示本次回测。
func (b *PresetBacktest) ReplayHistory(spec backtest.MultiFactorSpec) *backtest.RelativeHistory {
	if ok, _ := b.Usable(); !ok || b.History == nil {
		return nil
	}
	want := *b.Spec
	if want.Validate() != nil || !reflect.DeepEqual(want, spec) {
		return nil
	}
	return b.History
}

func (t *TrackRecorder) refreshPresetHistory(ctx context.Context, now time.Time) error {
	st := t.runner.store
	all, err := CachedPresetBacktests(ctx, st)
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
		// 估值、分红从 2015 年起。早期全收益缺数时只看之后连续有实值的区间。
		c, err := st.HS300TotalReturnRange(ctx, "2015-01-01", b.To)
		if err != nil {
			return err
		}
		from := "2015-01-01"
		if c.GapTo != "" {
			from = shiftDate(c.GapTo, 1)
		}
		if from >= b.Spec.From || c.First >= b.From || c.First == "" {
			continue
		}
		if from < c.First && from[:4] < c.First[:4] {
			from = c.First[:4] + "-01-01"
		}
		spec, _ := PresetBacktestSpec(p, from, b.To)
		key := "history." + p.ID
		window := [2]string{from, b.To}
		done, ready := prepared[window]
		if !ready {
			done, _, err = t.runner.preparePresetScreens(ctx, spec)
			prepared[window] = done
		}
		if err == nil {
			b.History, err = t.runner.presetHistory(ctx, spec)
		}
		if err != nil {
			if ctx.Err() != nil {
				t.backoff(key, done, now)
				return nil
			}
			return err
		}
		// 准备截面期间数据可能已更新，不能把新历史拼到旧卡片上。
		current, err := CachedPresetBacktest(ctx, st, p.ID)
		if err != nil {
			return err
		}
		if current == nil || current.ComputedAt != b.ComputedAt || current.DataVersion != b.DataVersion {
			return nil
		}
		raw, err := json.Marshal(b)
		if err != nil {
			return err
		}
		if err := st.SetSetting(ctx, settingTrackBacktestPre+store.SignalScreener+"."+p.ID, string(raw)); err != nil {
			return err
		}
		t.stalls, t.retryAt = 0, time.Time{}
		delete(t.reached, key)
	}
	return nil
}

func (r *Runner) presetHistory(ctx context.Context, spec backtest.MultiFactorSpec) (*backtest.RelativeHistory, error) {
	var history *backtest.RelativeHistory
	err := multiFactorTask(ctx, "选股方案长区间回测").Run(ctx, func(ctx context.Context) error {
		before := r.multiFactorDataKey(ctx, spec)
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
		if before == "" || r.multiFactorDataKey(ctx, spec) != before {
			return store.ErrMarketChanging
		}
		history = backtest.RelativeHistoryOf(res)
		return nil
	})
	return history, err
}
