package job

import (
	"encoding/json"
	"testing"
	"time"

	"market-thermometer/internal/store"
)

func TestPresetHistory(t *testing.T) {
	ctx := BackgroundCompute(t.Context())
	r, st, _, spec := presetResumeFixture(t)
	version, err := st.ScreenerBacktestVersion(ctx)
	if err != nil {
		t.Fatal(err)
	}
	rev, err := st.HS300CalendarRevision(ctx)
	if err != nil {
		t.Fatal(err)
	}
	b := PresetBacktest{Preset: spec.PresetID, From: spec.From, To: spec.To, Spec: &spec, Version: PresetBacktestVersion,
		Eligible: 13, Picked: 13, Days: 280, DataVersion: version, CalendarRevision: rev, ComputedAt: time.Now().Format(time.RFC3339)}
	raw, _ := json.Marshal(b)
	if err := st.SetSetting(ctx, settingTrackBacktestPre+store.SignalScreener+"."+spec.PresetID, string(raw)); err != nil {
		t.Fatal(err)
	}
	if err := NewTrackRecorder(r).refreshPresetHistory(ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	got, err := CachedPresetBacktest(ctx, st, spec.PresetID)
	if err != nil || got == nil || got.History == nil || got.History.From != "2023-01-02" || got.History.To != spec.To || got.From != spec.From {
		t.Fatalf("应当保留原区间并单独存长历史 %+v %v", got, err)
	}
	if err := spec.Validate(); err != nil || got.ReplayHistory(spec) == nil {
		t.Fatalf("原方案复算缺历史 %v", err)
	}
	spec.CostBps++
	if got.ReplayHistory(spec) != nil {
		t.Fatal("不同费用不能带入旧统计")
	}
	spec.CostBps--
	got.Version--
	if got.ReplayHistory(spec) != nil {
		t.Fatal("旧缓存不能提供历史")
	}
	if got.History.Years[0].Missing || len(got.History.Years) != 2 || !got.History.Years[1].Partial {
		t.Fatalf("年度覆盖 %+v", got.History)
	}
}
