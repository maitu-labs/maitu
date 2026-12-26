package job

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"market-thermometer/internal/backtest"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/market"
	"market-thermometer/internal/screen"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

// presetResumeFixture 建一份 60 只股票两年的库，返回预设“大盘股走强”约一年的回测方案。
func presetResumeFixture(t *testing.T) (r *Runner, st *store.Store, path string, spec backtest.MultiFactorSpec) {
	t.Helper()
	ctx := context.Background()
	path = filepath.Join(t.TempDir(), "resume.db")
	st, err := storetest.Open(t, path, store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	var days []string
	for d := time.Date(2023, 1, 2, 0, 0, 0, 0, time.UTC); d.Year() < 2025; d = d.AddDate(0, 0, 1) {
		if w := d.Weekday(); w != time.Saturday && w != time.Sunday {
			days = append(days, d.Format(time.DateOnly))
		}
	}
	bars, ext, list, points := map[string][]ds.StockBar{}, map[string][]ds.StockExt{}, []ds.Stock{}, []ds.Point{}
	for k, day := range days {
		points = append(points, ds.Point{Date: day, Value: 3500 + 200*math.Sin(float64(k)/40)})
	}
	for i := range 60 {
		code := fmt.Sprintf("600%03d", i)
		list = append(list, ds.Stock{Code: code, Kind: store.SecStock})
		for k, day := range days {
			c := math.Round((10+float64(i)/7+3*math.Sin(float64(k+i*11)/25))*100) / 100
			pe, pb, mv := c, 0.4+0.6*math.Abs(math.Sin(float64(k+i*17)/60)), c*2e9
			bars[code] = append(bars[code], ds.StockBar{Date: day, Close: c, Mult: 1})
			ext[code] = append(ext[code], ds.StockExt{Date: day, Open: c, High: c, Low: c, Volume: 1e6, Amount: 1e8, PETTM: &pe, PB: &pb, TotalMV: &mv})
		}
	}
	if err := st.UpsertStockList(ctx, list, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveStockBatch(ctx, map[string]map[string][]ds.StockBar{"t": bars}, ext); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertPoints(ctx, ds.CNHS300Close, "fixture", points, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertPoints(ctx, ds.CNHS300TRClose, "csindex", points, time.Now()); err != nil {
		t.Fatal(err)
	}
	hub, _ := ds.NewHub(ds.Env{}, []string{}, nil, nil)
	r = NewRunner(st, hub, market.CN, time.Date(2005, 1, 1, 0, 0, 0, 0, time.UTC))
	preset, ok := screen.FindPreset("ma200-up") // 大盘股走强：每期入选的股票都在变
	if !ok {
		t.Fatal("没有这个预设")
	}
	spec, _ = PresetBacktestSpec(preset, "2023-11-01", "2024-11-29")
	return r, st, path, spec
}

// 卡片按多套条件共用逐期结果。保存为策略再复算时绕过内存缓存，每一期还要对上独立的历史截面。
func TestPresetReplayAfterSave(t *testing.T) {
	ctx := context.Background()
	r, st, _, period := presetResumeFixture(t)
	var funds []ds.Fundamental
	for i := range 60 {
		funds = append(funds, ds.Fundamental{
			Code: fmt.Sprintf("600%03d", i), ReportDate: "2023-06-30", Published: "2023-08-01",
			ROE: new(15.0), ProfitYoY: new(float64(70 - i)), DebtRatio: new(25.0), DivYieldTTM: new(3 + float64(i)/10),
		})
	}
	if err := st.SaveFundamentals(ctx, funds, time.Now()); err != nil {
		t.Fatal(err)
	}
	snapshots := map[string][]store.ScreenerRow{}
	for _, p := range screen.Presets {
		spec, ok := PresetBacktestSpec(p, period.From, period.To)
		if !ok {
			continue
		}
		t.Run(p.ID, func(t *testing.T) {
			card, err := r.runMultiFactor(ctx, spec, presetScreenFilters())
			if err != nil {
				t.Fatal(err)
			}
			if err := spec.Validate(); err != nil {
				t.Fatal(err)
			}
			saved, err := st.SaveMultiFactorStrategy(ctx, store.MultiFactorStrategy{Name: p.Label, Spec: spec}, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			replay, err := r.RunMultiFactorBacktest(WithFreshMultiFactor(ctx), saved.Spec)
			if err != nil {
				t.Fatal(err)
			}
			if len(replay.Rebalances) != len(card.Rebalances) || pickedPeriods(replay.Rebalances) == 0 {
				t.Fatalf("卡片 %d 期，复算 %d 期，非空 %d 期", len(card.Rebalances), len(replay.Rebalances), pickedPeriods(replay.Rebalances))
			}
			for i, got := range replay.Rebalances {
				want := card.Rebalances[i]
				if got.Decision != want.Decision || got.Exec != want.Exec || got.Universe != want.Universe || !reflect.DeepEqual(got.Picks, want.Picks) {
					t.Fatalf("第 %d 期不一致，卡片 %+v，复算 %+v", i+1, want, got)
				}
				rows, ok := snapshots[got.Decision]
				if !ok {
					rows, _, err = st.BuildScreenerSnapshotAt(ctx, got.Decision)
					if err != nil {
						t.Fatal(err)
					}
					snapshots[got.Decision] = rows
				}
				top, err := PresetTop(ctx, st, p, rows, spec.TopN)
				if err != nil || len(top) != len(got.Picks) {
					t.Fatalf("%s 历史截面 %d 只，复算 %d 只，%v", got.Decision, len(top), len(got.Picks), err)
				}
				for j, pick := range got.Picks {
					if pick.Code != top[j].Code || pick.Weight != 1/float64(len(top)) {
						t.Fatalf("%s 第 %d 只应为 %s 等权，实际 %+v", got.Decision, j+1, top[j].Code, pick)
					}
				}
			}
		})
	}
}

// 预设回测算到一半被打断，再接着算完：入选明细与一次跑完完全相同，净值只允许累加次序造成的末位误差；已经存下的期数不重算。
func TestPresetBacktestResumeMatchesFullRun(t *testing.T) {
	ctx := context.Background()
	r, st, path, spec := presetResumeFixture(t)
	preset, _ := screen.FindPreset(spec.PresetID)
	full, err := r.runMultiFactor(ctx, spec, nil) // 对照：不存逐期结果，一次跑完
	if err != nil {
		t.Fatal(err)
	}
	// 以页面历史截面排序为对照，逐期核对候选和前十名，避免把同一套错误排序跑两遍。
	for _, reb := range full.Rebalances {
		rows, _, err := st.BuildScreenerSnapshotAt(ctx, reb.Decision)
		if err != nil {
			t.Fatal(err)
		}
		matched, err := PresetTop(ctx, st, preset, rows, len(rows))
		if err != nil || len(matched) != reb.Universe || min(len(matched), spec.TopN) != len(reb.Picks) {
			t.Fatalf("%s 页面 %d / 回测 %d，%v", reb.Decision, len(matched), reb.Universe, err)
		}
		for i, pick := range reb.Picks {
			if pick.Code != matched[i].Code {
				t.Fatalf("%s 第 %d 名：页面 %s / 回测 %s", reb.Decision, i+1, matched[i].Code, pick.Code)
			}
		}
	}
	picked := map[string]bool{}
	for _, reb := range full.Rebalances {
		for _, p := range reb.Picks {
			picked[p.Code] = true
		}
	}
	if len(full.Rebalances) < 12 || len(picked) < 20 {
		t.Fatalf("夹具没有意义：%d 期、共选过 %d 只", len(full.Rebalances), len(picked))
	}

	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path)+"?_pragma=busy_timeout(5000)&_pragma=query_only(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	saved := func() (n int) {
		if err := db.QueryRow(`SELECT COUNT(DISTINCT d) FROM preset_screen_step`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if saved() != 0 {
		t.Fatal("对照那次不该存下逐期结果")
	}
	bctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() { // 存下几期之后打断
		for bctx.Err() == nil {
			var n int
			if db.QueryRow(`SELECT COUNT(DISTINCT d) FROM preset_screen_step`).Scan(&n) == nil && n >= 3 {
				cancel()
			}
			time.Sleep(time.Millisecond)
		}
	}()
	_, total, err := r.preparePresetScreens(bctx, spec)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("应在中途被打断，得到 %v", err)
	}
	before := saved()
	if before < 3 || before >= total {
		t.Fatalf("打断时存了 %d / %d 期，没有停在中途", before, total)
	}

	if done, _, err := r.preparePresetScreens(ctx, spec); err != nil || done != total || saved() != total {
		t.Fatalf("接着算：%d / %d 期，存了 %d 期，err=%v", done, total, saved(), err)
	}
	resumed, err := r.runMultiFactor(WithFreshMultiFactor(ctx), spec, presetScreenFilters()) // 不拿内存里对照那次的结果
	if err != nil {
		t.Fatal(err)
	}
	if len(resumed.Rebalances) != len(full.Rebalances) || !reflect.DeepEqual(resumed.Dates, full.Dates) {
		t.Fatalf("期数或日期不同：%d / %d", len(resumed.Rebalances), len(full.Rebalances))
	}
	for i := range full.Rebalances {
		a, b := full.Rebalances[i], resumed.Rebalances[i]
		if a.Decision != b.Decision || a.Universe != b.Universe || !reflect.DeepEqual(a.Picks, b.Picks) {
			t.Errorf("%s 入选不同：\n一次跑完 %+v\n接着跑完 %+v", a.Decision, a.Picks, b.Picks)
		}
	}
	for i := range full.Equity {
		if math.Abs(full.Equity[i]-resumed.Equity[i]) > 1e-12*full.Equity[i] {
			t.Fatalf("%s 净值不同：%v / %v", full.Dates[i], full.Equity[i], resumed.Equity[i])
		}
	}
}

// 后台准备逐期结果时正在读数据就被用户的计算打断：让完路从新的数据源重来，不能带着上次的“已取消”失败。
func TestPresetScreensRestartAfterYield(t *testing.T) {
	r, st, _, spec := presetResumeFixture(t)
	prev := heavyGate
	heavyGate = &computeGate{}
	t.Cleanup(func() { heavyGate = prev })
	in, finish, _ := hold(t, testTask(heavyGate, "用户甲", false))
	recv(t, in, "甲开始")
	type result struct {
		done, total int
		err         error
	}
	out := make(chan result, 1)
	go func() {
		done, total, err := r.preparePresetScreens(BackgroundCompute(context.Background()), spec)
		out <- result{done, total, err}
	}()
	until := func(what string, ok func() bool) {
		t.Helper()
		for range 1000 {
			heavyGate.mu.Lock()
			yes := ok()
			heavyGate.mu.Unlock()
			if yes {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatalf("等不到：%s", what)
	}
	until("后台排队", func() bool { return len(heavyGate.waiting) == 1 })
	release, err := st.HoldWriteConn(context.Background()) // 占住元数据库的连接：后台轮到后卡在读清单这一步
	if err != nil {
		t.Fatal(err)
	}
	finish()
	until("后台开始", func() bool {
		return heavyGate.running != nil && heavyGate.running.background && heavyGate.running.cancel != nil
	})
	in2, finish2, _ := hold(t, testTask(heavyGate, "用户乙", false))
	recv(t, in2, "后台让路、乙开始")
	release()
	finish2()
	select {
	case got := <-out:
		if got.err != nil || got.total < 12 || got.done != got.total {
			t.Fatalf("让路后应接着算完：%d / %d，%v", got.done, got.total, got.err)
		}
	case <-time.After(60 * time.Second):
		t.Fatal("让路后没有算完")
	}
}

// 跨库提交中断后，重启和只补近期数据都必须先让旧的逐期名单失效。
func TestPresetVersionRecovery(t *testing.T) {
	for _, restart := range []bool{false, true} {
		t.Run(fmt.Sprintf("restart=%t", restart), func(t *testing.T) {
			r, st, path, spec := presetResumeFixture(t)
			ctx := t.Context()
			db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			read := func() int {
				src := st.MultiFactorSource(spec.From, spec.To)
				src.SaveScreens(presetScreenFilters())
				codes, err := src.ScreenCodes(ctx, spec.From, *spec.Screen)
				if err != nil {
					t.Fatal(err)
				}
				return len(codes)
			}
			if read() == 0 {
				t.Fatal("夹具没有命中")
			}
			if _, err := db.Exec(`CREATE TRIGGER fail_version BEFORE UPDATE ON meta WHEN NEW.key='screener.history_version'
				BEGIN SELECT RAISE(ABORT,'stop'); END`); err != nil {
				t.Fatal(err)
			}
			ext := map[string][]ds.StockExt{}
			for i := range 60 {
				ext[fmt.Sprintf("600%03d", i)] = []ds.StockExt{{Date: spec.From, TotalMV: new(1e8)}}
			}
			if err := st.SaveStockExt(ctx, ext); err == nil || !st.AnalyticsVersionLost() {
				t.Fatalf("应只失败在推进版本：%v", err)
			}
			if n := read(); n != 0 {
				t.Errorf("推进失败后复用旧名单 %d", n)
			}
			if _, err := db.Exec("DROP TRIGGER fail_version"); err != nil {
				t.Fatal(err)
			}
			if restart {
				st.Close()
				st, err = store.Open(path)
				if err != nil {
					t.Fatal(err)
				}
				defer st.Close()
			} else if err := st.SaveStockExt(ctx, map[string][]ds.StockExt{"600000": {{Date: time.Now().Format(time.DateOnly), Amount: 100}}}); err != nil {
				t.Fatal(err)
			}
			if n := read(); n != 0 || st.AnalyticsVersionLost() {
				t.Errorf("恢复后仍有旧名单 %d", n)
			}
			if !restart {
				got, err := r.RunMultiFactorBacktest(WithFreshMultiFactor(ctx), spec)
				if err != nil || len(got.Rebalances) == 0 || got.Rebalances[0].Universe != 0 {
					t.Errorf("强制重算仍用了旧名单：%v", err)
				}
			}
		})
	}
}
