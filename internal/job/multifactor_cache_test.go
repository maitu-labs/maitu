package job

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"market-thermometer/internal/backtest"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/screen"
	"market-thermometer/internal/store"
)

func mfCacheSpec(days []string) backtest.MultiFactorSpec {
	return backtest.MultiFactorSpec{From: days[0], To: days[len(days)-1], Weights: map[string]float64{"momentum": 60, "value": 40},
		Rebalance: "weekly", TopN: 3}
}

func mfCacheRun(t *testing.T, r *Runner, ctx context.Context, spec backtest.MultiFactorSpec) string {
	t.Helper()
	res, err := r.RunMultiFactorBacktest(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(res)
	if err != nil {
		t.Fatal(err)
	}
	// 调用方随手改拿到的结果，不能影响存着的那一份
	res.Equity[0], res.Dates[0] = -1, "改过"
	if len(res.Rebalances) > 0 && len(res.Rebalances[0].Picks) > 0 {
		res.Rebalances[0].Picks[0].Code = "改过"
		res.Rebalances[0].Picks[0].Factors["momentum"] = -1
	}
	res.Spec.Weights["momentum"] = -1
	return string(raw)
}

// 同一组参数、数据没变：第二次直接拿第一次的结果，不再进计算队列；显式要求重算时才重算。
func TestMultiFactorBacktestReusesResult(t *testing.T) {
	r, days, _ := multiFactorFixture(t)
	ctx := t.Context()
	spec := mfCacheSpec(days)
	first := mfCacheRun(t, r, ctx, spec)
	if r.mfResults.hits != 0 {
		t.Fatalf("第一次不该命中：%d", r.mfResults.hits)
	}
	// 占住计算名额：命中的话不排队，照样立刻返回
	busy := make(chan struct{})
	started := make(chan struct{})
	go multiFactorTask(context.Background(), "占位").Run(context.Background(), func(context.Context) error { close(started); <-busy; return nil })
	<-started
	short, cancel := context.WithTimeout(ctx, 5*time.Second)
	for i := range 2 {
		if got := mfCacheRun(t, r, short, spec); got != first {
			t.Fatalf("第 %d 次复用的结果与第一次不同", i+2)
		}
	}
	cancel()
	close(busy)
	if r.mfResults.hits != 2 {
		t.Fatalf("应命中 2 次：%d", r.mfResults.hits)
	}
	// 权重写法不同但归一化后相同，也是同一组参数
	scaled := spec
	scaled.Weights = map[string]float64{"momentum": 30, "value": 20}
	if got := mfCacheRun(t, r, ctx, scaled); got != first || r.mfResults.hits != 3 {
		t.Fatalf("等价权重应复用：hits=%d", r.mfResults.hits)
	}
	// 重算一遍也应逐字节相同：持仓市值按代码顺序相加，多期取数在 Go 里按固定顺序算
	if got := mfCacheRun(t, r, WithFreshMultiFactor(ctx), spec); got != first || r.mfResults.hits != 3 {
		t.Fatalf("显式重算不该用存下来的结果，且应与第一次相同：hits=%d same=%v", r.mfResults.hits, got == first)
	}
}

// 小内存部署同一时刻只算一份：两个同参请求一前一后排队，后一个轮到时直接用前一个刚算好的结果，不再算一遍。
func TestMultiFactorBacktestQueuedTwinReuses(t *testing.T) {
	r, days, _ := multiFactorFixture(t)
	prev := heavyGate
	heavyGate = &computeGate{}
	t.Cleanup(func() { heavyGate = prev })
	in, finish, done := hold(t, testTask(heavyGate, "占位", false))
	recv(t, in, "占住名额")
	spec := mfCacheSpec(days)
	results := make(chan string, 2)
	for range 2 {
		go func() {
			res, err := r.RunMultiFactorBacktest(context.Background(), spec)
			if err != nil {
				results <- err.Error()
				return
			}
			raw, _ := json.Marshal(res)
			results <- string(raw)
		}()
	}
	// 等两个请求都查过一遍（都没有现成结果）再放行
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		r.mfResults.mu.Lock()
		misses := r.mfResults.misses
		r.mfResults.mu.Unlock()
		if misses >= 2 {
			break
		}
		if time.Now().After(end) {
			t.Fatal("两个请求没有都进到排队")
		}
	}
	finish()
	recv(t, done, "结束")
	a, b := recv(t, results, "第一个结果"), recv(t, results, "第二个结果")
	if a != b || len(a) < 100 {
		t.Fatalf("两个同参请求的结果应完全相同（后一个复用前一个）：%.80s / %.80s", a, b)
	}
	if r.mfResults.hits != 1 {
		t.Fatalf("后一个请求应在轮到时命中一次：%d", r.mfResults.hits)
	}
}

// 参数、日线、估值、财报、分红、除权修正、对照指数、交易日历、股票清单任何一项变了，都要重算。
func TestMultiFactorResultInvalidation(t *testing.T) {
	r, days, now := multiFactorFixture(t)
	ctx := t.Context()
	st := r.store
	last := days[len(days)-1]
	next := "2026-01-05" // 夹具最后一天之后的一个交易日：先只有全收益点位，没有沪深300 收盘
	if next <= last {
		t.Fatalf("夹具日期变了：%s", last)
	}
	if _, err := st.UpsertPoints(ctx, ds.CNHS300TRClose, "csindex", []ds.Point{{Date: next, Value: 5000}}, now); err != nil {
		t.Fatal(err)
	}
	spec := mfCacheSpec(days)
	spec.To = "" // 结束日留空：多一个交易日结果就变
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	// 腾讯源、未带除权乘数的一根日线，留给“除权修正”那一步改
	must(st.SaveStockBars(ctx, "tencent", map[string][]ds.StockBar{"600005": {{Date: days[40], Close: 9.9, Mult: 1}}}))
	roe, pe := 12.0, 9.0
	steps := []struct {
		name   string
		change func()
	}{
		{"参数", func() { spec.TopN = 4 }},
		{"日线", func() {
			must(st.SaveStockBars(ctx, "fixture", map[string][]ds.StockBar{"600001": {{Date: days[50], Close: 12.34, Mult: 1}}}))
		}},
		{"估值", func() {
			must(st.SaveStockExt(ctx, map[string][]ds.StockExt{"600002": {{Date: days[50], Amount: 5e7, PETTM: &pe}}}))
		}},
		{"财报", func() {
			must(st.SaveFundamentals(ctx, []ds.Fundamental{{Code: "600003", ReportDate: "2025-06-30", Published: days[10], ROE: &roe}}, now))
		}},
		{"分红", func() {
			must(st.SaveCashDividends(ctx, []ds.CashDividend{{Code: "600004", ExDate: days[30], ReportDate: "2024-12-31", CashPerShare: 0.5}}))
		}},
		{"除权修正", func() { must(st.RepairBars(ctx, "600005", map[string]float64{days[40]: 1.1}, nil)) }},
		{"对照指数", func() {
			_, err := st.UpsertPoints(ctx, ds.CNHS300TRClose, "csindex", []ds.Point{{Date: days[20], Value: 4321}}, now.Add(time.Hour))
			must(err)
		}},
		{"交易日历", func() {
			_, err := st.UpsertPoints(ctx, ds.CNHS300Close, "fixture", []ds.Point{{Date: next, Value: 4100}}, now)
			must(err)
		}},
		{"简称", func() { must(st.SaveNames(ctx, map[string]string{"600001": "*ST 样本"}, now)) }},
		{"退市", func() {
			must(st.UpsertStockList(ctx, []ds.Stock{{Code: "600002", Kind: ds.KindStock, Delisted: true}}, now))
		}},
	}
	mfCacheRun(t, r, ctx, spec)
	for _, step := range steps {
		hits := r.mfResults.hits
		mfCacheRun(t, r, ctx, spec)
		if r.mfResults.hits != hits+1 {
			t.Fatalf("改「%s」之前应能复用", step.name)
		}
		step.change()
		mfCacheRun(t, r, ctx, spec)
		if r.mfResults.hits != hits+1 {
			t.Fatalf("改了「%s」还在用旧结果", step.name)
		}
	}
}

// 筛选条件用到自选、当前行业或板块名单的方案不存：这些名单没有版本号。
func TestMultiFactorResultSkipsCurrentStateScreens(t *testing.T) {
	r, days, _ := multiFactorFixture(t)
	spec := mfCacheSpec(days)
	spec.Rebalance = "monthly"
	spec.Screen = &screen.Filter{Watched: true}
	if err := spec.Validate(); err != nil {
		t.Fatal(err)
	}
	if key, ok := r.multiFactorResultKey(t.Context(), spec); ok || key == "" {
		t.Fatalf("依赖自选名单的方案不存结果，但仍要有核对数据用的键：%q %v", key, ok)
	}
	spec.Screen = &screen.Filter{Ret20Max: new(7.0)}
	if err := spec.Validate(); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.multiFactorResultKey(t.Context(), spec); !ok {
		t.Fatal("只看当时数据的筛选条件应能复用")
	}
}

// 存下来的结果有条数和总大小上限，最久没用的先淘汰。
func TestMultiFactorResultCacheEvicts(t *testing.T) {
	var c mfResultCache
	res := backtest.MultiFactorResult{Dates: []string{"2026-01-05"}, Equity: []float64{1}}
	for i := range mfResultKeep + 3 {
		c.put(string(rune('a'+i)), res)
	}
	if len(c.items) != mfResultKeep || len(c.order) != mfResultKeep {
		t.Fatalf("留了 %d 份，应为 %d 份", len(c.items), mfResultKeep)
	}
	if _, ok := c.get("a"); ok {
		t.Fatal("最早的一份应已淘汰")
	}
	if got, ok := c.get(string(rune('a' + mfResultKeep + 2))); !ok || got.Dates[0] != "2026-01-05" {
		t.Fatal("最新的一份应还在")
	}
}

// 有同步、补录任务在写库时不取也不存结果：写到一半的数据算出来的结果不能留下反复返回。
func TestMultiFactorSkipsCacheWhileJobWrites(t *testing.T) {
	r, days, _ := multiFactorFixture(t)
	ctx := t.Context()
	spec := mfCacheSpec(days)
	mfCacheRun(t, r, ctx, spec)
	setJob := func(s *Status) { r.mu.Lock(); r.cur = s; r.mu.Unlock() }
	setJob(&Status{Kind: "sync", State: "running"})
	other := spec
	other.TopN = 4
	mfCacheRun(t, r, ctx, spec)  // 有现成结果也不取
	mfCacheRun(t, r, ctx, other) // 这次算出来的不存
	if r.mfResults.hits != 0 {
		t.Fatalf("任务在写库时不该取存着的结果：hits=%d", r.mfResults.hits)
	}
	setJob(&Status{Kind: "sync", State: "done"})
	if mfCacheRun(t, r, ctx, other); r.mfResults.hits != 0 {
		t.Fatal("任务在写库时算出的结果不该存下来")
	}
	mfCacheRun(t, r, ctx, other)
	mfCacheRun(t, r, ctx, spec)
	if r.mfResults.hits != 2 {
		t.Fatalf("任务结束后应恢复复用：hits=%d", r.mfResults.hits)
	}
}

// 算的过程中数据变了：重算一遍再存；又变了就拒绝发布。依赖当前名单的方案不存结果，但同样要核对、重算。
func TestMultiFactorRecomputesWhenDataChanges(t *testing.T) {
	r, days, _ := multiFactorFixture(t)
	ctx := t.Context()
	spec := mfCacheSpec(days)
	runs, changes := 0, 1
	price := 20.0
	r.mfResults.computed = func() {
		if runs++; runs <= changes {
			price++
			if err := r.store.SaveStockBars(ctx, "fixture", map[string][]ds.StockBar{"600001": {{Date: days[50], Close: price, Mult: 1}}}); err != nil {
				t.Error(err)
			}
		}
	}
	mfCacheRun(t, r, ctx, spec)
	if runs != 2 {
		t.Fatalf("数据变了一次应重算一遍：算了 %d 遍", runs)
	}
	if mfCacheRun(t, r, ctx, spec); r.mfResults.hits != 1 || runs != 2 {
		t.Fatalf("重算后的结果应存下来：hits=%d runs=%d", r.mfResults.hits, runs)
	}
	runs, changes = 0, 99
	other := spec
	other.TopN = 4
	if _, err := r.RunMultiFactorBacktest(ctx, other); !errors.Is(err, store.ErrMarketChanging) {
		t.Fatalf("连续变化仍返回成功：%v", err)
	}
	if runs != 2 {
		t.Fatalf("一直在变时最多算两遍：算了 %d 遍", runs)
	}
	changes = 0
	if mfCacheRun(t, r, ctx, other); r.mfResults.hits != 1 || runs != 3 {
		t.Fatalf("算的时候数据一直在变的结果不该存：hits=%d runs=%d", r.mfResults.hits, runs)
	}
	runs, changes = 0, 1
	listed := mfCacheSpec(days)
	listed.Rebalance, listed.Screen = "monthly", &screen.Filter{Q: "6"}
	if _, err := r.RunMultiFactorBacktest(ctx, listed); err != nil {
		t.Fatal(err)
	}
	if runs != 2 {
		t.Fatalf("依赖当前名单的方案数据变了也要重算一遍：算了 %d 遍", runs)
	}
}

// 没有排队名额限制时，同一组参数同时来三个请求只算一份；等着的那个取消只退出自己。
func TestMultiFactorSameSpecComputesOnce(t *testing.T) {
	r, days, _ := multiFactorFixture(t)
	prev := heavyGate
	heavyGate = nil
	t.Cleanup(func() { heavyGate = prev })
	spec := mfCacheSpec(days)
	runs, release := 0, make(chan struct{})
	r.mfResults.computed = func() { runs++; <-release }
	type reply struct {
		raw string
		err error
	}
	start := func(ctx context.Context) <-chan reply {
		ch := make(chan reply, 1)
		go func() {
			res, err := r.RunMultiFactorBacktest(ctx, spec)
			raw, _ := json.Marshal(res)
			ch <- reply{string(raw), err}
		}()
		return ch
	}
	misses := func() int { r.mfResults.mu.Lock(); defer r.mfResults.mu.Unlock(); return r.mfResults.misses }
	wait := func(n int) {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); misses() < n; time.Sleep(time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("等不到第 %d 次查询", n)
			}
		}
	}
	leader := start(context.Background())
	wait(2) // 领头的查过两次（排队前、轮到后）
	quitter, cancel := context.WithCancel(context.Background())
	a, b := start(quitter), start(context.Background())
	wait(4)
	time.Sleep(20 * time.Millisecond) // 让两个跟随的请求走到等待
	cancel()
	if got := recv(t, a, "取消的请求退出"); !errors.Is(got.err, context.Canceled) {
		t.Fatalf("取消的请求应立即退出：%v", got.err)
	}
	close(release)
	first, second := recv(t, leader, "领头的结果"), recv(t, b, "另一个的结果")
	if first.err != nil || second.err != nil || first.raw != second.raw || len(first.raw) < 100 {
		t.Fatalf("另外两个请求应拿到同一份结果：%v %v", first.err, second.err)
	}
	if runs != 1 {
		t.Fatalf("同参请求应只算一份：算了 %d 遍", runs)
	}
}

// 领头的计算中途 panic 时，等着的同参请求不能一直卡住：放行后由它自己接着算。
func TestMultiFactorWaiterSurvivesLeaderPanic(t *testing.T) {
	r, days, _ := multiFactorFixture(t)
	prev := heavyGate
	heavyGate = nil
	t.Cleanup(func() { heavyGate = prev })
	spec := mfCacheSpec(days)
	runs, release := 0, make(chan struct{})
	r.mfResults.computed = func() {
		if runs++; runs == 1 {
			<-release
			panic("计算出错")
		}
	}
	crashed := make(chan any, 1)
	go func() {
		defer func() { crashed <- recover() }()
		r.RunMultiFactorBacktest(context.Background(), spec)
	}()
	misses := func() int { r.mfResults.mu.Lock(); defer r.mfResults.mu.Unlock(); return r.mfResults.misses }
	wait := func(n int) {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); misses() < n; time.Sleep(time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("等不到第 %d 次查询", n)
			}
		}
	}
	wait(2)
	got := make(chan error, 1)
	go func() {
		_, err := r.RunMultiFactorBacktest(context.Background(), spec)
		got <- err
	}()
	wait(3)
	time.Sleep(20 * time.Millisecond) // 让后一个请求走到等待
	close(release)
	if recv(t, crashed, "领头的 panic") == nil {
		t.Fatal("领头的计算应当 panic")
	}
	if err := recv(t, got, "等着的请求接手算完"); err != nil || runs != 2 {
		t.Fatalf("等着的请求应自己算完：err=%v runs=%d", err, runs)
	}
}

func TestMultiFactorSharedWaitTimeout(t *testing.T) {
	r, days, _ := multiFactorFixture(t)
	t.Cleanup(ForceComputeGate())
	spec := mfCacheSpec(days)
	if err := spec.Validate(); err != nil {
		t.Fatal(err)
	}
	key, ok := r.multiFactorResultKey(t.Context(), spec)
	if !ok {
		t.Fatal("夹具没有缓存键")
	}
	r.mfResults.join(key)
	defer r.mfResults.leave(key)
	ctx, cancel := WithComputeLimits(t.Context(), 300*time.Millisecond, time.Minute)
	defer cancel()
	ctx, wait := WatchCompute(ctx)
	_, err := r.RunMultiFactorBacktest(ctx, spec)
	if !errors.Is(err, ErrComputeBusy) || !errors.Is(context.Cause(ctx), ErrComputeBusy) {
		t.Errorf("同参排队超时误报为 %v，实际原因 %v", err, context.Cause(ctx))
	}
	if behind, _ := wait.Queued(); behind == "" {
		t.Error("等待同参结果时没有排队说明")
	}
}
