package job

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"market-thermometer/internal/store"
)

func noSleep(context.Context, time.Duration) error { return nil }

func TestUSBackfillStoresAndBreaks(t *testing.T) {
	now := time.Date(2026, 12, 18, 8, 0, 0, 0, time.UTC)
	_, src, st := newUSTest(t, now)
	ctx := t.Context()
	var sleeps []time.Duration
	opt := USBackfillOptions{From: "2005-01-01", To: "2026-12-17", Pace: time.Second, Cooldown: time.Minute,
		sleep: func(_ context.Context, d time.Duration) error { sleeps = append(sleeps, d); return nil }}
	var done []string
	opt.Done = func(sym string, _ int) { done = append(done, sym) }

	// 正常：两只都入库，请求区间就是给定区间（不是日常同步的 3 年）。
	res := USBackfill(ctx, st, src, "fake-us", []string{"AAPL", "MSFT"}, opt)
	if len(res.OK) != 2 || len(res.Failed) != 0 || res.Aborted != "" || strings.Join(done, ",") != "AAPL,MSFT" {
		t.Fatalf("res = %+v done = %v", res, done)
	}
	if src.barReqs[0] != "AAPL|2005-01-01|2026-12-17" {
		t.Fatalf("bar request = %v", src.barReqs)
	}
	if last, _ := st.IntlLastBarDate(ctx, "US", "MSFT"); last != "2026-12-17" {
		t.Fatalf("MSFT last = %q", last)
	}
	if len(sleeps) != 1 || sleeps[0] != time.Second {
		t.Fatalf("pace between symbols = %v", sleeps)
	}

	// 公司行动取不到：这只不入库、熔断（暂停 Cooldown），之后的照常。
	src.failActs = true
	sleeps = nil
	res = USBackfill(ctx, st, src, "fake-us", []string{"NVDA"}, opt)
	if len(res.Failed) != 1 || !strings.Contains(res.Failed["NVDA"], "公司行动") {
		t.Fatalf("actions failure = %+v", res)
	}
	if last, _ := st.IntlLastBarDate(ctx, "US", "NVDA"); last != "" {
		t.Fatalf("公司行动取不到时不应写日线：%q", last)
	}
	if len(sleeps) != 1 || sleeps[0] != time.Minute {
		t.Fatalf("cooldown = %v", sleeps)
	}
	src.failActs = false

	// 上游检查报异常（Yahoo 失败后插件改用了备用源）：不入库；连续 MaxTrips 次整批停止，后面的不再请求。
	opt.MaxTrips = 2
	opt.Check = func(context.Context) error { return errors.New("Yahoo 新增 1 次失败") }
	before := len(src.barReqs)
	res = USBackfill(ctx, st, src, "fake-us", []string{"AMD", "INTC", "QCOM"}, opt)
	if res.Aborted == "" || len(res.Failed) != 2 || len(src.barReqs)-before != 2 {
		t.Fatalf("breaker = %+v reqs = %d", res, len(src.barReqs)-before)
	}
	if last, _ := st.IntlLastBarDate(ctx, "US", "AMD"); last != "" {
		t.Fatalf("上游异常时不应写日线：%q", last)
	}

	// 日期不合法：直接停止，不发请求。
	if r := USBackfill(ctx, st, src, "fake-us", []string{"AAPL"}, USBackfillOptions{From: "2026-12-17", To: "2005-01-01", sleep: noSleep}); r.Aborted == "" {
		t.Fatal("to < from 应停止")
	}
}

// 拆股记在除权日的 Mult 上：前复权后拆股前的价格按比例折算，最后一根等于真实价格；分红不调价；美股不标涨跌停。
func TestUSReadbarDaysSplit(t *testing.T) {
	bars := []store.IntlBar{
		{Date: "2024-06-06", Open: 1180, High: 1210, Low: 1170, Close: 1200, Volume: 1e6},
		{Date: "2024-06-07", Open: 1205, High: 1215, Low: 1190, Close: 1210, Volume: 1e6},
		{Date: "2024-06-10", Open: 120, High: 123, Low: 118, Close: 121.5, Volume: 1e7}, // 1 拆 10 除权日
		{Date: "2024-06-11", Close: 122}, // 缺开高低
	}
	actions := []store.IntlAction{{ExDate: "2024-06-10", SplitRatio: 10}, {ExDate: "2024-06-07", CashDiv: 5}}
	days := USReadbarDays(bars, actions)
	if len(days) != 4 || days[2].Mult != 10 || days[1].Mult != 1 || days[3].Open != 0 {
		t.Fatalf("days = %+v", days)
	}
	out := USReadbarAdjust(days)
	if len(out) != 4 || out[3].Close != 122 || math.Abs(out[1].Close-121) > 1e-9 || math.Abs(out[0].Close-120) > 1e-9 {
		t.Fatalf("前复权错：%+v", out)
	}
	// 成交量反向换算（拆股前的股数 × 10），涨跌幅连续（除权日不是 −90%）。
	if math.Abs(out[0].Volume-1e7) > 1e-6 || math.Abs(out[2].Close/out[1].Close-121.5/121) > 1e-9 {
		t.Fatalf("volume / continuity: %+v", out)
	}
	for _, b := range out {
		if b.LimitUp || b.LimitDown || b.OpenLimitUp || b.LockedLimitDown {
			t.Fatalf("美股不应标涨跌停：%+v", b)
		}
	}
	if out[3].Open != 0 || out[3].High != 0 {
		t.Fatalf("缺开高低应保持 0：%+v", out[3])
	}
}
