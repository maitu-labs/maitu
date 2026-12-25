package job

import (
	"context"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
)

// newInitWithScheduler：初始化已做到全市场回填（只剩分片），和真的调度器共用一个 Runner、一个假时钟。
// 每日同步用真的任务槽；synced 是它真正跑起来的次数，slices 是回填跑了几片。
func newInitWithScheduler(t *testing.T, clock *time.Time) (in *Initializer, s *Scheduler, pr *schedProbe, slices func() int) {
	t.Helper()
	in, r, _, fake := newTestInitializer(t, clock)
	in.scheduleDue = in.dailySyncDue
	pr = &schedProbe{}
	s = NewScheduler(r, nil)
	s.now = func() time.Time { return *clock }
	s.logf = t.Logf
	in.SetDailySync(s.NextSync)
	run := func(ctx context.Context) error {
		_, id, err := r.begin(ctx, "sync-fast")
		if err != nil {
			return err
		}
		pr.syncs++
		r.finish(id, "done", "")
		return pr.syncErr
	}
	s.sync, s.syncCore = run, run
	s.complete = func(context.Context, string) (bool, bool, error) { return pr.have, pr.degraded, nil }
	s.dispatch = func(context.Context) (PushReport, error) { pr.dispatches++; return PushReport{}, nil }
	s.weeklyFundamentals = func(context.Context) error { return nil }
	s.firstGlobals = func(context.Context) error { return nil }
	for range 50 {
		fake.results["stocks"] = append(fake.results["stocks"], phaseResult{state: "done", more: true})
	}
	in.Start(t.Context(), "测试")
	for range 4 {
		in.step(t.Context()) // core、names、watchlist、indices
	}
	// 这组用例验的是全市场日线分片与每日同步的让路：选股预备（同样分片、同样让路）直接记成跳过。
	in.mu.Lock()
	for i := range in.status.Phases {
		if in.status.Phases[i].Key == "prep" {
			in.status.Phases[i].State = PhaseSkipped
		}
	}
	in.mu.Unlock()
	return in, s, pr, func() int {
		n := 0
		for _, key := range fake.calls() {
			if key == "stocks" {
				n++
			}
		}
		return n
	}
}

// 新装时每日同步第一次撞上别的任务，30 分钟后才重试：这期间没有同步在跑，全市场回填照常进行。
func TestInitBackfillContinuesWhileDailySyncWaitsToRetry(t *testing.T) {
	clock := time.Date(2026, 12, 24, 18, 0, 0, 0, ds.Shanghai) // 周四
	in, s, _, slices := newInitWithScheduler(t, &clock)
	_, id, err := in.runner.begin(t.Context(), "names")
	if err != nil {
		t.Fatal(err)
	}
	s.tick(t.Context())
	in.runner.finish(id, "done", "")
	clock = clock.Add(5 * time.Minute)
	in.step(t.Context())
	if slices() != 1 {
		t.Fatalf("离重试还有 25 分钟，应继续回填；页面写的是 %q", in.Status(t.Context()).Waiting)
	}
}

// 每日同步部分失败、等着重试：同样照常回填。
func TestInitBackfillContinuesAfterPartialDailySync(t *testing.T) {
	clock := time.Date(2026, 12, 24, 18, 0, 0, 0, ds.Shanghai)
	in, s, pr, slices := newInitWithScheduler(t, &clock)
	pr.syncErr = &PartialSyncError{Failed: []string{"cn.hs300.close"}} // 影响当天打分，且还没有当天得分
	s.tick(t.Context())
	if pr.syncs != 1 {
		t.Fatalf("每日同步应跑过一次：%d", pr.syncs)
	}
	clock = clock.Add(5 * time.Minute)
	in.step(t.Context())
	if slices() != 1 {
		t.Fatalf("应继续回填；页面写的是 %q", in.Status(t.Context()).Waiting)
	}
}

// 每日同步快到点时让路，到点跑完再接着回填；两边不会同时占任务槽，也不会让每日同步一直轮不到。
func TestInitBackfillYieldsWhenDailySyncIsDue(t *testing.T) {
	clock := time.Date(2026, 12, 24, 18, 0, 0, 0, ds.Shanghai)
	in, s, pr, slices := newInitWithScheduler(t, &clock)
	pr.syncErr = &PartialSyncError{Failed: []string{"cn.hs300.close"}}

	// 还没跑过：先让，页面不写“正在进行”。
	in.step(t.Context())
	if w := in.Status(t.Context()).Waiting; slices() != 0 || w != "每日同步马上开始，做完后接着回填全市场" {
		t.Fatalf("到点应让路：%d 片，%q", slices(), w)
	}
	s.tick(t.Context()) // 18:00 部分失败，18:30 重试

	clock = time.Date(2026, 12, 24, 18, 27, 0, 0, ds.Shanghai)
	in.step(t.Context())
	if slices() != 1 || in.slice != 2*time.Minute {
		t.Fatalf("分片应在重试前一分钟结束：%d 片，%v", slices(), in.slice)
	}
	clock = time.Date(2026, 12, 24, 18, 29, 10, 0, ds.Shanghai)
	in.step(t.Context())
	if slices() != 1 {
		t.Fatal("重试前一分钟内不再起新分片")
	}
	clock = time.Date(2026, 12, 24, 18, 30, 0, 0, ds.Shanghai)
	pr.syncErr, pr.have = nil, true
	s.tick(t.Context())
	if done, _ := in.store.Setting(t.Context(), SettingScheduleDone); pr.syncs != 2 || done != "2026-12-24" {
		t.Fatalf("到点应跑完：%d 次，%q", pr.syncs, done)
	}
	in.step(t.Context())
	if slices() != 2 {
		t.Fatal("当天做完后接着回填")
	}
}

// 撞上初始化自己的一段：下一分钟就再试，不等 30 分钟；撞上别的任务仍是 30 分钟。
func TestDailySyncRetriesSoonAfterInitPhase(t *testing.T) {
	clock := time.Date(2026, 12, 24, 21, 43, 0, 0, ds.Shanghai)
	in, s, pr, slices := newInitWithScheduler(t, &clock)
	pr.have = true
	_, id, err := in.runner.begin(t.Context(), "init-watchlist")
	if err != nil {
		t.Fatal(err)
	}
	s.tick(t.Context())
	in.step(t.Context())
	if w := in.Status(t.Context()).Waiting; w != "其他后台任务正在运行，结束后自动继续" {
		t.Fatalf("有任务在跑：%q", w)
	}
	in.runner.finish(id, "done", "")
	clock = clock.Add(20 * time.Second)
	in.step(t.Context())
	if slices() != 0 {
		t.Fatal("每日同步马上再试，先让它")
	}
	clock = clock.Add(40 * time.Second)
	s.tick(t.Context())
	in.step(t.Context())
	if pr.syncs != 1 || slices() != 1 {
		t.Fatalf("一分钟后应同步完并开始回填：同步 %d 次，%d 片", pr.syncs, slices())
	}
}

// 截止时刻的最后一次也要让：到 22:00 不能抢在它前面占住任务槽，否则当天就不更新了。
func TestInitBackfillYieldsToFinalAttempt(t *testing.T) {
	clock := time.Date(2026, 12, 24, 21, 45, 0, 0, ds.Shanghai)
	in, s, pr, slices := newInitWithScheduler(t, &clock)
	pr.syncErr = &PartialSyncError{Failed: []string{"cn.hs300.close"}}
	s.tick(t.Context())
	in.step(t.Context())
	if slices() != 1 {
		t.Fatal("离截止还早，应回填")
	}
	clock = time.Date(2026, 12, 24, 22, 0, 30, 0, ds.Shanghai)
	in.step(t.Context())
	if slices() != 1 {
		t.Fatal("最后一次还没跑，应让路")
	}
	s.tick(t.Context())
	in.step(t.Context())
	if pr.syncs != 2 || slices() != 2 {
		t.Fatalf("最后一次跑完后接着回填：同步 %d 次，%d 片", pr.syncs, slices())
	}
}

// 周末、休市日、当天已处理完、没启用定时任务：都不让。重启后没有重试时刻，按马上要跑处理。
func TestInitBackfillDoesNotWaitWithoutDailySync(t *testing.T) {
	for _, c := range []struct {
		name  string
		at    time.Time
		prep  func(t *testing.T, in *Initializer, s *Scheduler)
		yield bool
	}{
		{"周六", time.Date(2026, 12, 26, 18, 0, 0, 0, ds.Shanghai), nil, false},
		{"开始之前", time.Date(2026, 12, 24, 17, 0, 0, 0, ds.Shanghai), nil, false},
		{"休市日，调度检查过", time.Date(2026, 10, 7, 18, 0, 0, 0, ds.Shanghai), func(t *testing.T, _ *Initializer, s *Scheduler) { s.tick(t.Context()) }, false},
		{"当天已做完", time.Date(2026, 12, 24, 18, 0, 0, 0, ds.Shanghai), func(t *testing.T, _ *Initializer, s *Scheduler) { s.finish(t.Context(), "2026-12-24") }, false},
		{"没启用定时任务", time.Date(2026, 12, 24, 18, 0, 0, 0, ds.Shanghai), func(_ *testing.T, in *Initializer, _ *Scheduler) { in.SetDailySync(nil) }, false},
		{"刚重启", time.Date(2026, 12, 24, 19, 0, 0, 0, ds.Shanghai), nil, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			clock := c.at
			in, s, _, slices := newInitWithScheduler(t, &clock)
			if c.prep != nil {
				c.prep(t, in, s)
			}
			in.step(t.Context())
			if yielded := slices() == 0; yielded != c.yield {
				t.Fatalf("让路 %v，应为 %v；%q", yielded, c.yield, in.Status(t.Context()).Waiting)
			}
		})
	}
}

// 22:00 最后一次撞上初始化里不能中途让出的阶段（财报与分红）：等它做完就补上，当天不跳过。
func TestFinalDailySyncWaitsForInitPhase(t *testing.T) {
	clock := time.Date(2026, 12, 24, 22, 0, 0, 0, ds.Shanghai)
	in, s, pr, slices := newInitWithScheduler(t, &clock)
	pr.have = true
	_, id, err := in.runner.begin(t.Context(), "init-fundamentals")
	if err != nil {
		t.Fatal(err)
	}
	done := func() string {
		v, _ := in.store.Setting(t.Context(), SettingScheduleDone)
		return v
	}
	for range 20 {
		s.tick(t.Context())
		clock = clock.Add(time.Minute)
	}
	if pr.syncs != 0 || done() != "" {
		t.Fatalf("还没轮到，不能记成当天已处理：%d 次，%q", pr.syncs, done())
	}
	in.runner.finish(id, "done", "")
	in.step(t.Context())
	if slices() != 0 {
		t.Fatal("每日同步还等着，分片应让它先跑")
	}
	s.tick(t.Context())
	if pr.syncs != 1 || done() != "2026-12-24" {
		t.Fatalf("做完后应补上：%d 次，%q", pr.syncs, done())
	}
}

// 一直占到 23:30 还没让出来：照原来的办法收尾，不拖过零点。
func TestFinalDailySyncGivesUpBeforeMidnight(t *testing.T) {
	clock := time.Date(2026, 12, 24, 23, 30, 0, 0, ds.Shanghai)
	in, s, pr, _ := newInitWithScheduler(t, &clock)
	if _, _, err := in.runner.begin(t.Context(), "init-fundamentals"); err != nil {
		t.Fatal(err)
	}
	s.tick(t.Context())
	if done, _ := in.store.Setting(t.Context(), SettingScheduleDone); pr.syncs != 0 || done != "2026-12-24" {
		t.Fatalf("应收尾：%d 次，%q", pr.syncs, done)
	}
}
