package job

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"market-thermometer/internal/backtest"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/market"
	"market-thermometer/internal/notify"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

func TestStrategyWatchSendsNewSignalOnce(t *testing.T) {
	ctx := t.Context()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "watch.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	const today = "2026-11-30"
	now := time.Date(2026, 11, 30, 18, 0, 0, 0, ds.Shanghai)
	if err := st.SaveStockBars(ctx, "mock", map[string][]ds.StockBar{"600519": {
		{Date: "2026-11-26", Close: 100, Mult: 1}, {Date: "2026-11-27", Close: 98, Mult: 1}, {Date: today, Close: 103, Mult: 1},
	}}); err != nil {
		t.Fatal(err)
	}
	id, err := st.SaveCustomStrategy(ctx, store.CustomStrategyItem{Name: "监控", Spec: backtest.CustomSpec{
		Target: backtest.CustomTarget{Kind: "stock", Code: "600519"}, From: "2026-11-26",
		BuyRules: []backtest.CustomRule{{Type: "roc", Op: "gt", Param1: 1, Value: 0}}, StopLossPct: 10, ExecLag: 1,
	}}, now)
	if err != nil {
		t.Fatal(err)
	}
	runner := NewRunner(st, nil, market.CN, now)
	runner.now = func() time.Time { return now }
	w := NewStrategyWatcher(runner, nil)
	var messages []notify.Message
	w.send = func(_ context.Context, o Outgoing) { messages = append(messages, o.Message) }
	eval := func() {
		t.Helper()
		if err := w.Evaluate(ctx, today); err != nil {
			t.Fatal(err)
		}
	}
	eval()
	if len(messages) != 0 {
		t.Fatal("disabled watch sent notification")
	}
	if err := st.SetCustomStrategyWatch(ctx, id, true); err != nil {
		t.Fatal(err)
	}
	watchCtx, cancel := context.WithCancel(ctx)
	completed, done := make(chan string, 1), make(chan struct{})
	go func() {
		defer close(done)
		w.Run(watchCtx, func(ctx context.Context, date string) {
			items, err := st.ListCustomStrategies(ctx)
			if err != nil || len(items) != 1 || items[0].LastSignalDate != date {
				completed <- ""
				return
			}
			completed <- date
		})
	}()
	w.enqueue(now)
	select {
	case date := <-completed:
		cancel()
		<-done
		if date != today {
			t.Fatal("post-sync callback ran before the strategy signal was saved")
		}
	case <-time.After(3 * time.Second):
		cancel()
		<-done
		t.Fatal("post-sync callback did not run")
	}
	eval()
	items, err := st.ListCustomStrategies(ctx)
	if err != nil || len(items) != 1 || items[0].LastSignalDate != today || items[0].LastSignalSide != "buy" || len(messages) != 1 {
		t.Fatalf("strategy signal and notifications: %+v, %v, %v", items, messages, err)
	}
}

func TestCustomWatchIgnoresCancelledBuy(t *testing.T) {
	ctx := t.Context()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "watch.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Date(2026, 11, 30, 18, 0, 0, 0, ds.Shanghai)
	bars := []ds.StockBar{{Date: "2026-11-26", Close: 4, Mult: 1}, {Date: "2026-11-27", Close: 4.4, Mult: 1}, {Date: "2026-11-30", Close: 4.3, Mult: 1}}
	if err := st.SaveStockBars(ctx, "mock", map[string][]ds.StockBar{"510300": bars, "920001": bars}); err != nil {
		t.Fatal(err)
	}
	spec := backtest.CustomSpec{Target: backtest.CustomTarget{Kind: "fund", Code: "510300"}, From: bars[0].Date,
		BuyRules: []backtest.CustomRule{{Type: "roc", Op: "gt", Param1: 1}}, StopLossPct: 10}
	id, err := st.SaveCustomStrategy(ctx, store.CustomStrategyItem{Name: "监控", Spec: spec}, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetCustomStrategyWatch(ctx, id, true); err != nil {
		t.Fatal(err)
	}
	r := NewRunner(st, nil, market.CN, now)
	r.now = func() time.Time { return now }
	res, err := r.RunCustomBacktest(ctx, spec, false)
	if err != nil || len(res.Marks) != 1 || res.Marks[0].Side != "cancel" {
		t.Fatalf("期望撤单，得到 %+v err=%v", res.Marks, err)
	}
	w := NewStrategyWatcher(r, nil)
	w.send = func(context.Context, Outgoing) { t.Error("撤单不应推送") }
	if err := w.Evaluate(ctx, bars[2].Date); err != nil {
		t.Fatal(err)
	}
	if items, err := st.ListCustomStrategies(ctx); err != nil || len(items) != 1 || items[0].LastSignalSide != "" {
		t.Errorf("撤单不应写入收盘信号: %+v err=%v", items, err)
	}
	spec.Target = backtest.CustomTarget{Kind: "stock", Code: "920001"}
	if res, err := r.RunCustomBacktest(ctx, spec, false); err != nil || res.Days != 3 {
		t.Errorf("北交所本地回测天数=%d err=%v", res.Days, err)
	}
}

func TestStrategyCloseIntentUsesExecutionCost(t *testing.T) {
	ctx, st := t.Context(), openNamesStore(t)
	now := time.Date(2026, 12, 2, 18, 0, 0, 0, ds.Shanghai)
	runner := NewRunner(st, nil, market.CN, now)
	runner.now = func() time.Time { return now }
	watcher := NewStrategyWatcher(runner, nil)
	item := store.CustomStrategyItem{Spec: backtest.CustomSpec{
		Target: backtest.CustomTarget{Kind: "stock", Code: "600519"}, From: "2026-11-26",
		BuyRules: []backtest.CustomRule{{Type: "roc", Op: "gt", Param1: 1, Value: 0}}, StopLossPct: 5, ExecLag: 1,
	}}
	for _, tt := range []struct {
		date          string
		close, weight float64
		side          string
	}{
		{"2026-11-26", 98, 0, ""}, {"2026-11-27", 100, 1, "buy"},
		{"2026-11-30", 94, 1, ""}, {"2026-12-01", 88, 0, "sell"},
	} {
		if err := st.SaveStockBars(ctx, "mock", map[string][]ds.StockBar{"600519": {{Date: tt.date, Close: tt.close, Mult: 1}}}); err != nil {
			t.Fatal(err)
		}
		target, err := runner.customTarget(ctx, item.Spec)
		if err != nil || target.Date != tt.date || target.Weight() != tt.weight {
			t.Errorf("%s target=%+v err=%v", tt.date, target, err)
		}
		side, summary, err := watcher.signal(ctx, item, tt.date, true)
		if err != nil || side != tt.side {
			t.Errorf("%s signal=%s %s err=%v", tt.date, side, summary, err)
		}
	}
}

type lateWatchSource struct{ eveningStockSource }

func (s *lateWatchSource) Bars(context.Context, string, string, string) ([]ds.StockBar, error) {
	s.shown = append(s.shown, "600519")
	return nil, context.DeadlineExceeded
}

func TestStrategyWatchRechecksMissingBarsAfterRestart(t *testing.T) {
	ctx, st := t.Context(), openNamesStore(t)
	const day = "2026-11-30"
	now := at(day, "17:30")
	r := NewRunner(st, nil, market.CN, now)
	r.now = func() time.Time { return now }
	src := &lateWatchSource{}
	r.SetStocks([]ds.StockSource{src}, 1)
	save := func(bars ...ds.StockBar) {
		t.Helper()
		if err := st.SaveStockBars(ctx, "fixture", map[string][]ds.StockBar{"600519": bars}); err != nil {
			t.Fatal(err)
		}
	}
	save(ds.StockBar{Date: "2026-11-26", Close: 100, Mult: 1}, ds.StockBar{Date: "2026-11-27", Close: 98, Mult: 1})
	id, err := st.SaveCustomStrategy(ctx, store.CustomStrategyItem{Name: "均线", Spec: backtest.CustomSpec{
		Target: backtest.CustomTarget{Kind: "stock", Code: "600519"}, From: "2026-11-26",
		BuyRules: []backtest.CustomRule{{Type: "price_ma", Op: "gt", Param1: 2}}, StopLossPct: 10, ExecLag: 1,
	}}, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetCustomStrategyWatch(ctx, id, true); err != nil {
		t.Fatal(err)
	}
	w := NewStrategyWatcher(r, nil)
	r.SetStrategyWatcher(w)
	var sent []string
	w.send = func(_ context.Context, out Outgoing) { sent = append(sent, out.Key) }
	if err := w.Evaluate(ctx, day); err != nil || len(src.shown) != 1 || len(sent) != 0 {
		t.Fatalf("首轮只读到昨天，不能发信号：%v %v %v", src.shown, sent, err)
	}
	// 首次巡检和全市场补齐之间重启，进程内不会保留第一轮的缺数记录。
	send := w.send
	w = NewStrategyWatcher(r, nil)
	w.send = send
	r.SetStrategyWatcher(w)
	recheck := func(trigger func(context.Context)) {
		t.Helper()
		trigger(ctx)
		select {
		case date := <-w.missed:
			if err := w.evaluateMissed(ctx, date); err != nil {
				t.Fatal(err)
			}
		default:
			t.Fatal("只监控均线策略时也应排补评")
		}
	}
	recheck(r.RecheckHeldFollows)
	if len(src.shown) != 1 || len(sent) != 0 {
		t.Fatalf("启动补评不能联网或用昨天的行情发信号：%v %v", src.shown, sent)
	}
	save(ds.StockBar{Date: day, Close: 103, Mult: 1})
	recheck(r.followAfterRescore)
	if err := w.evaluateMissed(ctx, day); err != nil {
		t.Fatal(err)
	}
	items, err := st.ListCustomStrategies(ctx)
	if err != nil || len(items) != 1 || items[0].LastSignalDate != day || items[0].LastSignalSide != "buy" || len(sent) != 1 || len(src.shown) != 1 {
		t.Fatalf("本地补评只发一次买入信号：%+v %v calls=%d err=%v", items, sent, len(src.shown), err)
	}
}
