package job

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"market-thermometer/internal/backtest"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/store"
	"market-thermometer/internal/strategy/registry"
)

// 新装先发布预备名单，正式日线、估值先后到齐。不能提前封住当天的信号，也不能把半截回测永久留下。
func TestFormalMarketRecordWaitsForBarsAndValuation(t *testing.T) {
	st := openTrackStore(t)
	ctx := t.Context()
	now := shAt("2026-12-25", "20:00")
	day := latestFinalTradingDay(ctx, st, now)
	tr := NewTrackRecorder(&Runner{store: st})
	tr.now = func() time.Time { return now }
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	var list []ds.Stock
	var prep []store.ScreenerRow
	bars := map[string][]ds.StockBar{}
	ext := map[string][]ds.StockExt{}
	for i := range 5000 {
		code := fmt.Sprintf("%06d", 600000+i)
		list = append(list, ds.Stock{Code: code, Kind: ds.KindStock})
		prep = append(prep, store.ScreenerRow{Code: code, Kind: ds.KindStock, Close: 10, Date: day, TotalMV: new(300.), PETTM: new(10.)})
		if i < 1000 {
			bars[code] = []ds.StockBar{{Date: day, Close: 10, Mult: 1}}
		}
		ext[code] = []ds.StockExt{{Date: day, TotalMV: new(3e10), PETTM: new(10.), Amount: 1e7}}
	}
	must(st.UpsertStockList(ctx, list, now))
	must(st.PublishPrepScreener(ctx, day, prep))
	must(st.SaveStockBars(ctx, "fixture", bars))
	wait := func(stage string) {
		t.Helper()
		n, err := tr.recordScreener(ctx)
		must(err)
		done, err := st.Setting(ctx, settingTrackScreenerDone)
		must(err)
		if n != 0 || done != "" {
			t.Fatalf("%s 时提前留档 %d 条、完成日期 %q", stage, n, done)
		}
	}
	wait("正式日线只有 1000 只")
	must(tr.refreshPresetBacktests(ctx))
	if raw, err := st.SettingsByPrefix(ctx, settingTrackBacktestPre); err != nil || len(raw) != 0 {
		t.Fatalf("日线未齐就发布了预设战绩 %v %v", raw, err)
	}
	for _, stock := range list[1000:] {
		bars[stock.Code] = []ds.StockBar{{Date: day, Close: 10, Mult: 1}}
	}
	must(st.SaveStockBars(ctx, "fixture", bars))
	wait("日线齐但没有正式估值")
	setMarketInit(t, ctx, st, InitPaused, PhasePartial)
	must(st.SaveStockExt(ctx, ext))
	wait("初始化在估值写入中暂停")
	must(tr.refreshPresetBacktests(ctx))
	if raw, err := st.SettingsByPrefix(ctx, settingTrackBacktestPre); err != nil || len(raw) != 0 {
		t.Fatalf("估值阶段未完成就发布了预设战绩 %v %v", raw, err)
	}
	setMarketInit(t, ctx, st, InitRunning, PhaseDone)
	path, _ := st.Paths()
	db, err := sql.Open("sqlite", path)
	must(err)
	defer db.Close()
	_, err = db.Exec(`CREATE TRIGGER fail_record BEFORE INSERT ON signal_log
		WHEN NEW.subject='big-value' BEGIN SELECT RAISE(ABORT, 'write failed'); END`)
	must(err)
	if _, err := tr.recordScreener(ctx); err == nil {
		t.Fatal("留档写失败不能当作重复信号")
	}
	if done, err := st.Setting(ctx, settingTrackScreenerDone); err != nil || done != "" {
		t.Fatalf("写失败后不应标完成 %q %v", done, err)
	}
	_, err = db.Exec("DROP TRIGGER fail_record")
	must(err)
	n, err := tr.recordScreener(ctx)
	must(err)
	rec, found, err := st.ActiveSignal(ctx, store.SignalScreener, "big-value", day, "")
	must(err)
	if n == 0 || !found || rec.ID == 0 {
		t.Fatal("正式数据补齐后当日应能留档")
	}
	done, err := st.Setting(ctx, settingTrackScreenerDone)
	must(err)
	if n, err = tr.recordScreener(ctx); err != nil || n != 0 || done != day {
		t.Fatalf("留档完成后没有正确去重 %d %q %v", n, done, err)
	}
}

func TestFormalMarketRejectsPartialListButAllowsSmallResearch(t *testing.T) {
	r, days, now := multiFactorFixture(t)
	ctx := t.Context()
	spec := backtest.MultiFactorSpec{From: days[0], Weights: map[string]float64{"momentum": 100}, TopN: 3}
	if _, err := r.RunMultiFactorBacktest(ctx, spec); err != nil {
		t.Fatalf("保留自行导入的小样本回测：%v", err)
	}
	var list []ds.Stock
	for i := range 5000 {
		list = append(list, ds.Stock{Code: fmt.Sprintf("%06d", 600000+i), Kind: ds.KindStock})
	}
	if err := r.store.UpsertStockList(ctx, list, now); err != nil {
		t.Fatal(err)
	}
	for _, state := range []string{"", InitRunning, InitPaused} {
		if state != "" {
			setMarketInit(t, ctx, r.store, state, PhaseRunning)
		}
		if _, err := r.RunMultiFactorBacktest(ctx, spec); err == nil || !strings.Contains(err.Error(), "全市场日线") {
			t.Errorf("%q 全市场回填中不应使用小样本或命中旧缓存：%v", state, err)
		}
		if _, _, _, err := r.mfTarget(ctx, spec, now); err == nil || !strings.Contains(err.Error(), "全市场日线") {
			t.Errorf("%q 不应按少量股票生成调仓目标：%v", state, err)
		}
		gap, err := r.followGap(ctx, StrategyDef{Kind: registry.KindMultiFactor, MF: &spec}, days[len(days)-1])
		if err != nil || !gap.Bars {
			t.Errorf("%q 自动跟踪应等数据：%+v %v", state, gap, err)
		}
	}
}

func setMarketInit(t *testing.T, ctx context.Context, st *store.Store, state, valuation string) {
	t.Helper()
	if err := st.SaveJSON(ctx, SettingInitState, InitStatus{State: state, Phases: []InitPhase{
		{Key: "stocks", State: PhaseDone}, {Key: "valuation", State: valuation},
	}}); err != nil {
		t.Fatal(err)
	}
}
