package job

import (
	"database/sql"
	"encoding/json"
	"testing"
	"time"

	"market-thermometer/internal/screen"
	"market-thermometer/internal/store"
)

func TestPresetHistoryTimeout(t *testing.T) {
	now := time.Now()
	var a historyAttempt
	a.failed(now, 12, true)
	if !a.retryAt.IsZero() || a.state != "pending" {
		t.Fatal("有进度应正常续算")
	}
	a.failed(now, 12, true)
	if !a.retryAt.Equal(now.Add(30*time.Minute)) || a.state != "error" {
		t.Fatal("同一方案无进度才退避")
	}
}

func TestPresetHistoryFailureIsolated(t *testing.T) {
	ctx := BackgroundCompute(t.Context())
	r, st, path, period := presetResumeFixture(t)
	version, err := st.ScreenerBacktestVersion(ctx)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	load := func(id string) *PresetBacktest {
		t.Helper()
		p, _ := screen.FindPreset(id)
		spec, _ := PresetBacktestSpec(p, period.From, period.To)
		b := &PresetBacktest{Preset: id, From: period.From, To: period.To, Spec: &spec, Version: PresetBacktestVersion,
			Eligible: 13, Picked: 13, Days: 280, DataVersion: version, ComputedAt: now.Format(time.RFC3339)}
		raw, _ := json.Marshal(b)
		if err := st.SetSetting(ctx, settingTrackBacktestPre+store.SignalScreener+"."+id, string(raw)); err != nil {
			t.Fatal(err)
		}
		return b
	}
	first, last := load("dividend-low-vol"), load("ma200-up")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TRIGGER fail_history BEFORE UPDATE ON meta
		WHEN NEW.key='track.backtest.screener.dividend-low-vol' BEGIN SELECT RAISE(ABORT,'history write failed'); END`); err != nil {
		t.Fatal(err)
	}
	tr := NewTrackRecorder(r)
	if err := tr.refreshPresetHistory(ctx, now); err != nil {
		t.Fatal(err)
	}
	got, err := CachedPresetBacktest(ctx, st, last.Preset)
	if err != nil || got == nil || got.History == nil || r.PresetHistoryStatus(first) != "error" || r.PresetHistoryStatus(got) != "ready" {
		t.Fatalf("首套失败挡住了后续写回 %+v %v", got, err)
	}
	if _, err := db.Exec("DROP TRIGGER fail_history"); err != nil {
		t.Fatal(err)
	}
	last = load("ma200-up")
	if err := tr.refreshPresetHistory(ctx, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	got, _ = CachedPresetBacktest(ctx, st, last.Preset)
	if !tr.retryAt.IsZero() || got.History == nil || r.PresetHistoryStatus(first) != "error" {
		t.Fatal("退避只应跳过失败方案")
	}
	first.DataVersion += "new"
	if r.PresetHistoryStatus(first) != "pending" {
		t.Fatal("旧版失败不应让新版退避")
	}
	period.From = "2023-01-02"
	short := load("deep-pb")
	if err := tr.refreshPresetHistory(ctx, now.Add(2*time.Minute)); err != nil || r.PresetHistoryStatus(short) != "unavailable" {
		t.Fatalf("没有更早的基准数据不应继续等 %v", err)
	}
}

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
