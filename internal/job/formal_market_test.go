package job

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"market-thermometer/internal/backtest"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/market"
	"market-thermometer/internal/screen"
	"market-thermometer/internal/store"
	"market-thermometer/internal/strategy/registry"
)

// 新装先发布预备名单，正式日线、估值先后到齐。不能提前封住当天的信号，也不能把半截回测永久留下。
func TestFormalMarketRecordWaitsForBarsAndValuation(t *testing.T) {
	st := openTrackStore(t)
	ctx := t.Context()
	now := shAt("2026-12-25", "20:00")
	day := latestFinalTradingDay(ctx, st, now)
	hub, err := ds.NewHub(ds.Env{}, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	tr := NewTrackRecorder(NewRunner(st, hub, market.CN, now.AddDate(-3, 0, 0)))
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
		ext[code] = []ds.StockExt{{Date: day, TotalMV: new(3e10), PETTM: new(10.), PB: new(1.), Amount: 1e7}}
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
	must(st.UpsertStockList(ctx, []ds.Stock{{Code: "510300", Kind: ds.KindFund}}, now))
	for i := 20; i >= 0; i-- {
		bars["510300"] = append(bars["510300"], ds.StockBar{Date: shiftDate(day, -i), Close: 31 - float64(i), Mult: 1})
	}
	must(st.SaveStockBars(ctx, "fixture", bars))
	if n, err := tr.recordScreener(ctx); err != nil || n != 1 {
		t.Fatalf("正式估值未到，ETF 应能先留档：%d %v", n, err)
	}
	if _, found, err := st.ActiveSignal(ctx, store.SignalScreener, "etf-mom", day, ""); err != nil || !found {
		t.Fatalf("缺 ETF 动量留档：%v", err)
	}
	setMarketInit(t, ctx, st, InitPaused, PhasePartial)
	wait("初始化在估值写入中暂停")
	must(tr.refreshPresetBacktests(ctx))
	if raw, err := st.SettingsByPrefix(ctx, settingTrackBacktestPre); err != nil || len(raw) != 0 {
		t.Fatalf("估值阶段未完成就发布了预设战绩 %v %v", raw, err)
	}
	// 上个交易日的成绩已经算好，今天的指数收盘和正式截面随后到齐，但全收益实值还缺今天。
	p, _ := screen.FindPreset("big-value")
	spec, _ := PresetBacktestSpec(p, "2023-12-24", "2026-12-24")
	version, err := st.ScreenerBacktestVersion(ctx)
	must(err)
	raw, err := json.Marshal(PresetBacktest{Preset: p.ID, Spec: &spec, Version: PresetBacktestVersion, DataVersion: version,
		From: spec.From, To: spec.To, Days: 750, Picked: 37, Rebalances: 37, Eligible: 37})
	must(err)
	must(st.SetSetting(ctx, settingTrackBacktestPre+store.SignalScreener+"."+p.ID, string(raw)))
	must(st.SaveStockExt(ctx, ext)) // 正式截面先到，指数还停在前一天
	_, err = st.UpsertPoints(ctx, ds.CNHS300Close, "fixture", []ds.Point{{Date: spec.To, Value: 9}}, now)
	must(err)
	_, err = st.UpsertPoints(ctx, ds.CNHS300TRClose, "csindex", []ds.Point{{Date: spec.To, Value: 9}}, now)
	must(err)
	must(tr.refreshPresetBacktests(ctx))
	if rows, err := st.SettingsByPrefix(ctx, settingTrackBacktestPre); err != nil || len(rows) != 1 || rows[settingTrackBacktestPre+store.SignalScreener+"."+p.ID] != string(raw) {
		t.Fatalf("指数晚到时不应发布新版 %v %v", rows, err)
	}
	_, err = st.UpsertPoints(ctx, ds.CNHS300Close, "fixture", []ds.Point{{Date: day, Value: 10}}, now)
	must(err)
	// 缺当日全收益时，有旧成绩的方案保留成绩，其他方案写失败记录，两种都不能报告完成。
	var logs strings.Builder
	tr.logf = func(format string, args ...any) { fmt.Fprintf(&logs, format+"\n", args...) }
	must(tr.refreshPresetBacktests(ctx))
	if !strings.Contains(logs.String(), p.ID+" 回测失败") || !strings.Contains(logs.String(), "ma200-up 回测失败") || strings.Contains(logs.String(), "回测完成") {
		t.Fatalf("新日缺全收益时的日志：%s", logs.String())
	}
	cached, err := CachedPresetBacktest(ctx, st, p.ID)
	must(err)
	if ok, _ := cached.Usable(); ok || presetBacktestFresh(cached, day, len(list), now) {
		t.Fatal("旧成绩不能参与新版计算")
	}
	if last, updating := cached.ForDisplay(); !updating || last.To != spec.To || last.Rebalances != 37 {
		t.Fatalf("新日缺全收益，失败记录不应覆盖上次成绩 %+v", last)
	}
	path, _ := st.Paths()
	db, err := sql.Open("sqlite", path)
	must(err)
	defer db.Close()
	// 模拟正式估值恰好在持久快照发布时又更新，不能按旧快照封住今天。
	_, err = db.Exec(`CREATE TRIGGER move_version AFTER UPDATE ON meta
		WHEN NEW.key='screener.snapshot_rows' BEGIN UPDATE meta SET value=CAST(value AS INTEGER)+1 WHERE key='screener.data_version'; END`)
	must(err)
	wait("取快照期间行情版本变化")
	_, err = db.Exec("DROP TRIGGER move_version")
	must(err)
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
	if err := r.store.UpsertStockList(ctx, list[:3000], now); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := r.mfTarget(ctx, spec, now); err == nil || !strings.Contains(err.Error(), "全市场日线") {
		t.Errorf("清单截断到 3000 只时不能出调仓目标：%v", err)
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

// 补足正式调仓所需的当日日线，不改变原研究样本之前各期的截面。
func completeMFDay(t *testing.T, r *Runner, day string) {
	t.Helper()
	var list []ds.Stock
	bars := map[string][]ds.StockBar{}
	for i := range store.StockUniverseMin {
		code := fmt.Sprintf("%06d", 601000+i)
		list = append(list, ds.Stock{Code: code, Kind: ds.KindStock})
		bars[code] = []ds.StockBar{{Date: day, Close: 10, Mult: 1}}
	}
	if err := r.store.UpsertStockList(t.Context(), list, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := r.store.SaveStockBars(t.Context(), "fixture", bars); err != nil {
		t.Fatal(err)
	}
}

func TestFormalMarketOneDenominatorAndSameDayValuation(t *testing.T) {
	st := openTrackStore(t)
	ctx := t.Context()
	const today = "2026-12-25"
	const prev = "2026-12-24"
	var list []ds.Stock
	bars := map[string][]ds.StockBar{}
	ext := map[string][]ds.StockExt{}
	for i := range 5000 {
		code := fmt.Sprintf("%06d", 600000+i)
		list = append(list, ds.Stock{Code: code, Kind: ds.KindStock})
		if i >= 4750 {
			continue
		}
		bars[code] = []ds.StockBar{{Date: "2025-01-02", Close: 9, Mult: 1}, {Date: prev, Close: 10, Mult: 1}}
		ext[code] = []ds.StockExt{{Date: "2025-01-02", PB: new(2.)}, {Date: prev, TotalMV: new(3e10), PETTM: new(10.)}}
		if i < 4513 {
			bars[code] = append(bars[code], ds.StockBar{Date: today, Close: 10, Mult: 1})
		}
	}
	for i := range 300 {
		list = append(list, ds.Stock{Code: fmt.Sprintf("920%03d", i), Kind: ds.KindStock})
	}
	list = append(list, ds.Stock{Code: "605010", Kind: ds.KindStock})
	bars["605010"] = []ds.StockBar{{Date: "2025-01-02", Close: 10, Mult: 1}} // 长期停牌不占分母
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(st.UpsertStockList(ctx, list, time.Now()))
	must(st.SaveStockBars(ctx, "fixture", bars))
	must(st.SaveStockExt(ctx, ext))
	r := &Runner{store: st}
	momentum := backtest.MultiFactorSpec{Weights: map[string]float64{"momentum": 100}}
	gap := func(spec backtest.MultiFactorSpec, want string) {
		t.Helper()
		g, err := r.followGap(ctx, StrategyDef{Kind: registry.KindMultiFactor, MF: &spec}, today)
		must(err)
		if (want != "") != g.Bars || !strings.Contains(g.Text, want) {
			t.Errorf("期望等 %q，实际 %+v", want, g)
		}
	}
	gap(momentum, "全市场日线")
	cutoff := func(spec backtest.MultiFactorSpec, want string) {
		t.Helper()
		if got, err := BacktestMarketDay(ctx, st, spec); err != nil || got != want {
			t.Fatalf("回测截止日 %s，要求 %s：%v", got, want, err)
		}
	}
	cutoff(momentum, prev)
	for _, x := range list[4513:4750] {
		bars[x.Code] = []ds.StockBar{{Date: today, Close: 10, Mult: 1}}
	}
	must(st.SaveStockBars(ctx, "fixture", bars))
	gap(momentum, "")
	cutoff(momentum, today)
	value := backtest.MultiFactorSpec{Weights: map[string]float64{"value": 100}}
	gap(value, "估值")
	cutoff(value, prev)
	// 当天有价格指数却缺全收益。动量会用到这天，估值只跑到昨天。
	_, err := st.UpsertPoints(ctx, ds.CNHS300Close, "fixture", []ds.Point{{Date: today, Value: 10}}, time.Now())
	must(err)
	progress, err := r.BacktestBenchmark(ctx)
	must(err)
	for _, spec := range []backtest.MultiFactorSpec{value, momentum} {
		window, err := progress.ForMarket(ctx, st, spec)
		must(err)
		wantGap := spec.Weights["momentum"] > 0
		if (window.Screener != "") != wantGap || (window.For(prev, today) != "") != wantGap {
			t.Fatalf("未按估值齐全日裁剪缺口 %v %+v", spec.Weights, window)
		}
	}
	if day, err := st.FormalMarketDay(ctx, store.MarketNeeds{PB: true}, ""); err == nil || day != "" {
		t.Fatalf("不能逐日追到很久以前的估值：%q %v", day, err)
	}
	for _, x := range list[:4750] {
		ext[x.Code] = []ds.StockExt{{Date: today, TotalMV: new(3e10), PETTM: new(10.)}}
	}
	must(st.SaveStockExt(ctx, ext))
	gap(value, "")
	cutoff(value, today)
}

func TestFormalMarketStandaloneValuationResumesHeldFollow(t *testing.T) {
	r, days, now := multiFactorFixture(t)
	ctx := t.Context()
	day := days[len(days)-1]
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	completeMFDay(t, r, day)
	// 4005 只在市，已有 3804 只当日市值。独立估值只要再算出一只就能调仓。
	ext := map[string][]ds.StockExt{}
	for i := 1; i <= 3804; i++ {
		ext[fmt.Sprintf("%06d", 601000+i)] = []ds.StockExt{{Date: day, TotalMV: new(1e10)}}
	}
	must(r.store.SaveStockExt(ctx, ext))
	_, _, src := newValuationRunner(t)
	src.shares["601000"] = src.shares["600519"]
	r.SetStocks([]ds.StockSource{src}, 2)
	item, err := r.store.SaveMultiFactorStrategy(ctx, store.MultiFactorStrategy{Name: "大盘动量", Spec: backtest.MultiFactorSpec{From: days[0], Weights: map[string]float64{"momentum": 100}, TopN: 3, Screen: &screen.Filter{MVMin: new(1.)}}}, now)
	must(err)
	key := MultiFactorKey(item.ID)
	account := newAccount(t, r, now, "等估值", 1e6)
	_, err = r.SetSimBindings(ctx, account, []SimBindingInput{{StrategyKey: key, AllocPct: 0.5, Mode: store.SimFollowProposal}}, now)
	must(err)
	r.followSimAccounts(ctx, now)
	if !r.hasFollowHold(ctx, day) {
		t.Fatal("当天市值不足应先等")
	}
	// 甲等市值。收盘后才绑定的乙没有等待记录；另两条分别是旧版本和昨天的记录。
	other := newAccount(t, r, now, "收盘后新绑", 1e6)
	var inputs []SimBindingInput
	for _, name := range []string{"乙", "已改版", "仅昨天等待"} {
		saved, err := r.store.SaveMultiFactorStrategy(ctx, store.MultiFactorStrategy{Name: name, Spec: item.Spec}, now)
		must(err)
		k := MultiFactorKey(saved.ID)
		inputs = append(inputs, SimBindingInput{StrategyKey: k, AllocPct: 0.3, Mode: store.SimFollowProposal})
		switch name {
		case "已改版":
			must(r.store.SaveJSON(ctx, followHoldKey(k), followHold{Date: day, SpecVersion: "旧版本"}))
		case "仅昨天等待":
			def, err := r.ResolveStrategy(ctx, k, now)
			must(err)
			must(r.store.SaveJSON(ctx, followHoldKey(k), followHold{Date: days[len(days)-2], SpecVersion: def.SpecVersion}))
		}
	}
	// 同一份策略也可能被另一个账户在收盘后才绑定。
	inputs = append(inputs, SimBindingInput{StrategyKey: key, AllocPct: 0.1, Mode: store.SimFollowProposal})
	_, err = r.SetSimBindings(ctx, other, inputs, now)
	must(err)
	for range 2 {
		status, err := r.RunValuation(ctx, true)
		must(err)
		proposals, err := r.store.SimProposals(ctx, account)
		must(err)
		if h, err := r.store.Setting(ctx, followHoldKey(key)); err != nil || h != "" || len(proposals) != 1 || proposals[0].SignalDate != day {
			t.Fatalf("估值补齐后应只补当天一份提案，任务 %s %s，提案 %d", status.State, status.Current, len(proposals))
		}
		if got, err := r.store.SimProposals(ctx, other); err != nil || len(got) != 0 {
			t.Fatalf("补市值不能给新绑定、旧版本、昨天的策略出提案，得到 %d 条 %v", len(got), err)
		}
	}
	r.followSimAccounts(ctx, now)
	if got, err := r.store.SimProposals(ctx, other); err != nil || len(got) != len(inputs) {
		t.Fatalf("例行收盘仍应评估全部绑定，得到 %d 条 %v", len(got), err)
	}
}

// 绑定前后都只试算。即使计算名额被占满，也应立即说明正式数据缺口，不排回测任务、不写元库。
func TestFormalMarketBindingPreviewReadOnly(t *testing.T) {
	r, days, now := multiFactorFixture(t)
	ctx := t.Context()
	item, err := r.store.SaveMultiFactorStrategy(ctx, store.MultiFactorStrategy{Name: "只读试算", Spec: backtest.MultiFactorSpec{
		From: days[0], TopN: 3, Weights: map[string]float64{"momentum": 100},
	}}, now)
	if err != nil {
		t.Fatal(err)
	}
	account := newAccount(t, r, now, "试算", 1e6)
	draft := SimBindingInput{StrategyKey: MultiFactorKey(item.ID), AllocPct: 0.3, Mode: store.SimFollowProposal}
	path, _ := r.store.Paths()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	version := func() int {
		t.Helper()
		var n int
		if err := conn.QueryRowContext(ctx, "PRAGMA data_version").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	old := heavyGate
	heavyGate = &computeGate{}
	defer func() { heavyGate = old }()
	in, release, done := hold(t, testTask(heavyGate, "占位", false))
	recv(t, in, "占住回测名额")
	defer func() { release(); <-done }()
	check := func(bound, ready bool) {
		t.Helper()
		before := version()
		c, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		var preview *BindingPreview
		var err error
		if bound {
			preview, err = r.PreviewSimBinding(c, account, draft.StrategyKey, now)
		} else {
			preview, err = r.PreviewSimBindingDraft(c, account, draft, now)
		}
		if ready {
			if err != nil || preview == nil || preview.Date != days[len(days)-1] {
				t.Fatalf("正式日线齐后应能试算：%v %v", preview, err)
			}
		} else if preview != nil || !errors.Is(err, store.ErrMarketFilling) {
			t.Fatalf("正式数据不足不能生成试算结果：%v %v", preview, err)
		}
		if version() != before {
			t.Fatal("只读试算写了元库")
		}
	}
	check(false, false)
	if _, err := r.SetSimBindings(ctx, account, []SimBindingInput{draft}, now); err != nil {
		t.Fatal(err)
	}
	check(true, false)
	completeMFDay(t, r, days[len(days)-1])
	check(false, true)
	check(true, true)
}
