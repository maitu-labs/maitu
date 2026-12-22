package job

import (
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

func TestUSEarningsNextDaily(t *testing.T) {
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, ds.Shanghai)
	e, st := newEarnTest(t, &now, &fakeEarnSource{})
	want := func(s string) {
		t.Helper()
		if got := e.NextDaily(t.Context()).Format("01-02 15:04"); got != s {
			t.Fatalf("下一次 %s，应为 %s", got, s)
		}
	}
	want("12-22 17:00")
	now = now.Add(8 * time.Hour)
	want("12-23 17:00")
	now = now.Add(-8 * time.Hour)
	_ = st.SetSetting(t.Context(), settingUSEventsDone, "2026-12-22") // 早上补跑过
	want("12-23 17:00")
}
