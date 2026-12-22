package job

import (
	"context"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/plugin/ext"
	"market-thermometer/internal/store"
)

// v8：数据健康的“立即重试”——自动重试用完后重新排队，下一轮循环就问插件；取到后状态转好、不再排队。每日任务关着也有效。
func TestUSEarningsRetryNow(t *testing.T) {
	now := time.Date(2026, 12, 22, 18, 0, 0, 0, ds.Shanghai)
	down := true
	src := &fakeEarnSource{events: func(symbols []string) (ds.MarketEvents, error) {
		if down {
			return ds.MarketEvents{}, ext.ErrUpstreamDown
		}
		return ds.MarketEvents{MarketBatchStatus: ds.MarketBatchStatus{None: symbols}}, nil
	}}
	e, st := newEarnTest(t, &now, src)
	e.daily = false
	key := USEarningsKey{Dataset: store.IntlDatasetEvents, Symbol: "AAPL"}
	e.EnsureNow(t.Context(), "AAPL")
	if !e.Retrying(key) || e.RetryCount() != 1 {
		t.Fatal("失败后应排着自动重试")
	}
	for range 10 {
		now = now.Add(usEventsRetryEvery)
		e.RunOnce(t.Context())
	}
	if e.Retrying(key) || fetchState(t, st, "AAPL", key.Dataset).Status != store.IntlFetchFailed {
		t.Fatal("重试用完后不再排队，状态是失败")
	}
	down = false
	e.RetryNow([]USEarningsKey{key})
	if !e.Retrying(key) {
		t.Fatal("点了立即重试就算正在重试")
	}
	if got := e.RunOnce(t.Context()); len(got) != 1 || got[0] != "AAPL" {
		t.Fatalf("下一轮应问 AAPL：%v", got)
	}
	if e.Retrying(key) || fetchState(t, st, "AAPL", key.Dataset).Status != store.IntlFetchNone {
		t.Fatal("取到后应转好并清掉重试")
	}
}

// v8：重启后把半小时内没取到的重新排进重试；更早的（重试已用完）和已取到的不排。
func TestUSEarningsResumeRetries(t *testing.T) {
	now := time.Date(2026, 12, 22, 18, 0, 0, 0, ds.Shanghai)
	src := &fakeEarnSource{events: func(symbols []string) (ds.MarketEvents, error) {
		return ds.MarketEvents{MarketBatchStatus: ds.MarketBatchStatus{None: symbols}}, nil
	}}
	e, st := newEarnTest(t, &now, src)
	e.daily = false
	const ev = store.IntlDatasetEvents
	for _, c := range []struct {
		sym, status string
		ago         time.Duration
	}{{"AAPL", store.IntlFetchFailed, 10 * time.Minute}, {"MSFT", store.IntlFetchPending, time.Minute}, {"TSLA", store.IntlFetchFailed, 31 * time.Minute}, {"NVDA", store.IntlFetchOK, time.Minute}} {
		if err := st.SetIntlFetchState(t.Context(), USMarketID, c.sym, ev, c.status, "", "", now.Add(-c.ago)); err != nil {
			t.Fatal(err)
		}
	}
	e.resumeRetries(t.Context())
	for sym, want := range map[string]bool{"AAPL": true, "MSFT": true, "TSLA": false, "NVDA": false} {
		if got := e.Retrying(USEarningsKey{Dataset: ev, Symbol: sym}); got != want {
			t.Errorf("%s 重新排队 = %v，应为 %v", sym, got, want)
		}
	}
	now = now.Add(usEventsFirstRetry)
	e.RunOnce(t.Context())
	if e.RetryCount() != 0 || fetchState(t, st, "AAPL", ev).Status != store.IntlFetchNone {
		t.Fatal("下一轮应取到并清掉重试")
	}

	// Run 启动时就做：另起一个同步器（相当于重启），循环一开始就排上
	now = now.Add(time.Hour)
	_ = st.SetIntlFetchState(t.Context(), USMarketID, "AAPL", ev, store.IntlFetchFailed, "x", "", now.Add(-time.Minute))
	e2 := newUSEarnings(e.u)
	e2.every = time.Hour
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { e2.Run(ctx, false); close(done) }()
	for i := 0; i < 200 && e2.RetryCount() == 0; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done
	if !e2.Retrying(USEarningsKey{Dataset: ev, Symbol: "AAPL"}) {
		t.Fatal("循环启动时应把刚失败的重新排进重试")
	}
}

func TestUSEarningsNextDaily(t *testing.T) {
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, ds.Shanghai)
	e, st := newEarnTest(t, &now, &fakeEarnSource{})
	want := func(s string) {
		t.Helper()
		if got := e.NextDaily(t.Context()).Format("01-02 15:04"); got != s {
			t.Fatalf("下一次 %s，应为 %s", got, s)
		}
	}
	set := func(done string, hour, minute int) {
		_ = st.SetSetting(t.Context(), settingUSEventsDone, done)
		now = time.Date(2026, 12, 22, hour, minute, 0, 0, ds.Shanghai)
	}
	set("2026-12-21", 10, 0)
	want("12-22 17:00")
	set("2026-12-21", 17, 0) // 窗口里还没跑：马上就跑，不是明天
	want("12-22 17:00")
	set("2026-12-21", 19, 59)
	want("12-22 19:59")
	set("2026-12-22", 18, 0) // 窗口里已经跑过
	want("12-23 17:00")
	set("2026-12-21", 21, 0) // 错过窗口：现在补跑
	want("12-22 21:00")
	set("2026-12-22", 10, 0) // 早上补跑过
	want("12-23 17:00")
}
