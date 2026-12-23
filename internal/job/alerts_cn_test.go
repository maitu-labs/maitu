package job

import (
	"path/filepath"
	"testing"
	"time"

	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

// cnTestQuote 是测试用的 A 股报价（与 quote.Quote / web.LiveQuote 同口径：涨跌幅为比率，告警引擎 ×100）。
type cnTestQuote struct {
	price, ratio float64
	at           time.Time
}

func (q cnTestQuote) AlertSample() (float64, float64, time.Time, bool) {
	return q.price, q.ratio, q.at, true
}

// v7 H5：A 股“当日涨跌幅”跨交易日从 0 起算。前一天收在 −6%（阈值 ≤ −5%），次日开盘 −7% 要再推一次；
// 同一天内（含 09:15 集合竞价起已取过值，以及报价时间比服务器时钟早、落在 09:15 之前的帧）持续低于阈值只推一次；价格类规则不重置基线。
func TestCNChangePctAlertResetsBaselineEachTradingDay(t *testing.T) {
	for _, kind := range []string{"stock", "fund", "index"} {
		t.Run(kind, func(t *testing.T) {
			ctx := t.Context()
			st, err := storetest.Open(t, filepath.Join(t.TempDir(), "cn-two-days.db"), store.Open)
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			hub := NewLiveQuoteHub(nil, nil, func() bool { return true })
			defer hub.Close()
			var now time.Time
			engine := NewAlertEngine(st, hub, nil, func() time.Time { return now })
			created := bjTime(2026, 12, 17, 9, 0)
			// 冷却设 0：确保“同一天只推一次”靠的是穿越判断，而不是冷却时间挡住。
			pctRule, err := st.SavePriceAlert(ctx, store.PriceAlert{Kind: kind, Code: "510300", Name: "测试", Metric: "change_pct", Op: "lte", Threshold: -5, Enabled: true}, created)
			if err != nil {
				t.Fatal(err)
			}
			priceRule, err := st.SavePriceAlert(ctx, store.PriceAlert{Kind: kind, Code: "510300", Name: "测试", Metric: "price", Op: "lte", Threshold: 100, Enabled: true}, created)
			if err != nil {
				t.Fatal(err)
			}
			rules := []store.PriceAlert{pctRule, priceRule}
			frame := func(at time.Time, price, ratio float64) {
				t.Helper()
				now = at.Add(5 * time.Second)
				events := make(chan LiveEvent, 1)
				events <- LiveEvent{Type: "quote", Data: cnTestQuote{price: price, ratio: ratio, at: at}}
				close(events)
				healthy := false
				engine.watch(ctx, "quote:"+kind+":510300", alertWatchRules{alerts: rules}, events, 1, &healthy)
			}
			count := func() (pct, price int) {
				t.Helper()
				logs, err := st.PriceAlertLogs(ctx, 20)
				if err != nil {
					t.Fatal(err)
				}
				for _, l := range logs {
					if l.Metric == "change_pct" {
						pct++
					} else {
						price++
					}
				}
				return
			}
			expect := func(step string, wantPct, wantPrice int) {
				t.Helper()
				if p, pr := count(); p != wantPct || pr != wantPrice {
					t.Fatalf("%s: change triggers %d, price triggers %d; want %d, %d", step, p, pr, wantPct, wantPrice)
				}
			}

			frame(bjTime(2026, 12, 17, 10, 0), 103, -0.03) // 第一天（周四）：建基线
			frame(bjTime(2026, 12, 17, 14, 59), 99, -0.06) // 收在 −6%：涨跌幅规则触发；价格 103 → 99 下穿 100 触发
			expect("day 1 close", 1, 1)
			// 第二天（周五）第一帧：服务器 09:15 后收到、报价时间 09:14:30 的 −7%：上一次是前一个交易日，按 0 算，再触发
			frame(bjTime(2026, 12, 18, 9, 14).Add(30*time.Second), 98, -0.07)
			expect("day 2 first frame", 2, 1)                // 价格 99 → 98 一直在 100 以下：价格类不重置基线，不触发
			frame(bjTime(2026, 12, 18, 9, 20), 97.9, -0.071) // 集合竞价：09:14:30 已是当天的值，不能再当成新一天重置
			frame(bjTime(2026, 12, 18, 9, 31), 97.8, -0.072) // 09:30 开盘后：同上
			frame(bjTime(2026, 12, 18, 10, 0), 97.5, -0.075) // 同一天继续下跌：不再触发
			expect("day 2 same day", 2, 1)
			frame(bjTime(2026, 12, 18, 10, 30), 100.5, -0.045) // 回到阈值上方
			frame(bjTime(2026, 12, 18, 11, 0), 99.5, -0.055)   // 同一天再次下穿：照常各推一次
			expect("day 2 re-cross", 3, 2)
		})
	}
}

// 前一天收在阈值外、次日没有跌破阈值时不推；非交易日（周末、法定休市）不给起点，基线不重置。
func TestCNDayStartFollowsTradingCalendar(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "cn-calendar.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := bjTime(2026, 12, 18, 10, 0)
	engine := NewAlertEngine(st, nil, nil, func() time.Time { return now })
	cases := []struct {
		at   time.Time
		want time.Time
	}{
		{bjTime(2026, 12, 18, 10, 0), bjTime(2026, 12, 18, 9, 0)},       // 周五交易日
		{bjTime(2026, 12, 18, 9, 16).UTC(), bjTime(2026, 12, 18, 9, 0)}, // 传 UTC 时刻也按北京日期算
		{bjTime(2026, 12, 19, 10, 0), time.Time{}},                      // 周六
		{bjTime(2027, 1, 1, 10, 0), time.Time{}},                        // 元旦休市
		{bjTime(2027, 1, 4, 9, 20), bjTime(2027, 1, 4, 9, 0)},           // 节后第一个交易日
	}
	for _, c := range cases {
		now = c.at
		if got := engine.cnDayStart(t.Context(), c.at); !got.Equal(c.want) {
			t.Fatalf("cnDayStart(%v) = %v, want %v", c.at, got, c.want)
		}
	}

	hub := NewLiveQuoteHub(nil, nil, func() bool { return true })
	defer hub.Close()
	engine = NewAlertEngine(st, hub, nil, func() time.Time { return now })
	rule, err := st.SavePriceAlert(t.Context(), store.PriceAlert{Kind: "stock", Code: "600000", Name: "测试", Metric: "change_pct", Op: "lte", Threshold: -5, Enabled: true}, now)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []struct {
		at    time.Time
		ratio float64
	}{
		{bjTime(2026, 12, 17, 14, 59), -0.06}, // 首次取值只建基线
		{bjTime(2026, 12, 18, 9, 31), -0.04},  // 次日没跌破阈值：不推
		{bjTime(2026, 12, 18, 10, 0), -0.03},
	} {
		now = f.at.Add(5 * time.Second)
		events := make(chan LiveEvent, 1)
		events <- LiveEvent{Type: "quote", Data: cnTestQuote{price: 10, ratio: f.ratio, at: f.at}}
		close(events)
		healthy := false
		engine.watch(t.Context(), "quote:stock:600000", alertWatchRules{alerts: []store.PriceAlert{rule}}, events, 1, &healthy)
	}
	if logs, err := st.PriceAlertLogs(t.Context(), 10); err != nil || len(logs) != 0 {
		t.Fatalf("unexpected triggers %v, %v", logs, err)
	}
}

// v7 H5 防护：新一天的第一帧和前一天最后一次取值一模一样，按“数据源还没换日”处理——不重置、不比较、
// 不更新 last_observed_at。前一天收 −6%，次日先来两帧一模一样的 −6% 不推，再来 −7% 推一次，之后同一天不再推。
// −7% 能推出来本身就说明前两帧没有更新 last_observed_at（否则它会和当天的 −6% 比较，不算穿越）。
func TestCNChangePctAlertWaitsForDataSourceDayRollover(t *testing.T) {
	ctx := t.Context()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "cn-stale.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	hub := NewLiveQuoteHub(nil, nil, func() bool { return true })
	defer hub.Close()
	var now time.Time
	engine := NewAlertEngine(st, hub, nil, func() time.Time { return now })
	rule, err := st.SavePriceAlert(ctx, store.PriceAlert{Kind: "stock", Code: "600000", Name: "测试", Metric: "change_pct", Op: "lte", Threshold: -5, Enabled: true}, bjTime(2026, 12, 17, 9, 0))
	if err != nil {
		t.Fatal(err)
	}
	frame := func(at time.Time, ratio float64) {
		t.Helper()
		now = at.Add(5 * time.Second)
		events := make(chan LiveEvent, 1)
		events <- LiveEvent{Type: "quote", Data: cnTestQuote{price: 10, ratio: ratio, at: at}}
		close(events)
		healthy := false
		engine.watch(ctx, "quote:stock:600000", alertWatchRules{alerts: []store.PriceAlert{rule}}, events, 1, &healthy)
	}
	expect := func(step string, want int) {
		t.Helper()
		logs, err := st.PriceAlertLogs(ctx, 20)
		if err != nil || len(logs) != want {
			t.Fatalf("%s: %d triggers (%v), want %d", step, len(logs), err, want)
		}
	}

	frame(bjTime(2026, 12, 17, 10, 0), -0.03)
	frame(bjTime(2026, 12, 17, 14, 59), -0.06) // 前一天收在 −6%：推一次
	expect("day 1 close", 1)
	frame(bjTime(2026, 12, 18, 9, 15), -0.06) // 次日第一帧与昨天一模一样：数据源还没换日，不推
	frame(bjTime(2026, 12, 18, 9, 16), -0.06) // 仍然一模一样：继续等
	expect("day 2 stale frames", 1)
	frame(bjTime(2026, 12, 18, 9, 20), -0.07) // 换日后的 −7%：按新的一天算，推一次
	expect("day 2 rolled over", 2)
	frame(bjTime(2026, 12, 18, 9, 31), -0.06) // 同一天回到 −6%：当天已取过值，照常比较，仍在阈值下方不推
	frame(bjTime(2026, 12, 18, 10, 0), -0.072)
	expect("day 2 same day", 2)
}

// v7 H5 防护的时间上限：连续两天一字跌停时，次日每一帧都与前一天收盘的取值完全相等。防护只在 09:30 之前生效，
// 09:30 及以后照常按新的一天重置并比较，推一次；之后同一天不再推。
func TestCNChangePctRolloverGuardEndsAtOpen(t *testing.T) {
	ctx := t.Context()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "cn-limit-down.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	hub := NewLiveQuoteHub(nil, nil, func() bool { return true })
	defer hub.Close()
	var now time.Time
	engine := NewAlertEngine(st, hub, nil, func() time.Time { return now })
	rule, err := st.SavePriceAlert(ctx, store.PriceAlert{Kind: "stock", Code: "600000", Name: "测试", Metric: "change_pct", Op: "lte", Threshold: -5, Enabled: true}, bjTime(2026, 12, 17, 9, 0))
	if err != nil {
		t.Fatal(err)
	}
	frame := func(at time.Time, ratio float64) {
		t.Helper()
		now = at.Add(5 * time.Second)
		events := make(chan LiveEvent, 1)
		events <- LiveEvent{Type: "quote", Data: cnTestQuote{price: 9, ratio: ratio, at: at}}
		close(events)
		healthy := false
		engine.watch(ctx, "quote:stock:600000", alertWatchRules{alerts: []store.PriceAlert{rule}}, events, 1, &healthy)
	}
	expect := func(step string, want int) {
		t.Helper()
		logs, err := st.PriceAlertLogs(ctx, 20)
		if err != nil || len(logs) != want {
			t.Fatalf("%s: %d triggers (%v), want %d", step, len(logs), err, want)
		}
	}

	frame(bjTime(2026, 12, 17, 10, 0), -0.03)
	frame(bjTime(2026, 12, 17, 14, 59), -0.10) // 第一天跌停收 −10%：推一次
	expect("day 1 close", 1)
	frame(bjTime(2026, 12, 18, 9, 20), -0.10) // 次日集合竞价 −10%，与昨天相等：开盘前按“数据源还没换日”跳过
	expect("day 2 before open", 1)
	frame(bjTime(2026, 12, 18, 9, 30), -0.10) // 09:30 起照常重置：仍是 −10%，推一次
	expect("day 2 open", 2)
	frame(bjTime(2026, 12, 18, 9, 40), -0.10) // 同一天继续封跌停：不再推
	frame(bjTime(2026, 12, 18, 14, 0), -0.10)
	expect("day 2 same day", 2)
}
