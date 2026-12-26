package job

import (
	"context"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/sim"
)

type multiplierSource struct {
	srcStocks
	calls   int
	onFetch func()
}

func (s *multiplierSource) Bars(ctx context.Context, code, from, to string) ([]ds.StockBar, error) {
	s.calls++
	if s.onFetch != nil {
		s.onFetch()
	}
	return s.srcStocks.Bars(ctx, code, from, to)
}

func TestTencentCorrectionBeforeInitialBreadth(t *testing.T) {
	r, st, _ := newValuationRunner(t)
	ctx := t.Context()
	const code = "000001"
	if err := st.EnsureStocks(ctx, []string{code}, r.now()); err != nil {
		t.Fatal(err)
	}
	old := []ds.StockBar{{Date: "2019-12-17", Close: 29.06, Mult: 1}, {Date: "2019-12-26", Close: 26.90, Mult: 1}}
	if err := st.SaveStockBars(ctx, "tencent", map[string][]ds.StockBar{code: old}); err != nil {
		t.Fatal(err)
	}
	fresh := append([]ds.StockBar{}, old...)
	fresh[1].Mult = 1.188439
	src := &multiplierSource{srcStocks: srcStocks{name: "tdx", bars: map[string][]ds.StockBar{code: fresh}}}
	r.SetStocks([]ds.StockSource{src}, 1)
	// 即使测试库缺指数、打分无法完成，广度计算前也要先修复。
	before, _ := st.AnalyticsVersion(ctx)
	r.initDerived(ctx)
	bars, err := st.StockBars(ctx, code, "")
	if err != nil || len(bars) != 4 || bars[1] != fresh[1] {
		t.Fatalf("配股乘数未修复: %v %v", bars, err)
	}
	after, _ := st.AnalyticsVersion(ctx)
	if before == after {
		t.Fatal("历史版本未变")
	}
	r.initDerived(ctx)
	if src.calls != 1 {
		t.Fatalf("已经核对过还在取: %d", src.calls)
	}
}

func TestTencentCorrectionOnQuietEvening(t *testing.T) {
	r, st, _ := newValuationRunner(t)
	ctx := t.Context()
	const code = "600519"
	local := []ds.StockBar{{Date: "2016-02-02", Close: 16.35, Mult: 1}, {Date: "2016-07-27", Close: 10.55, Mult: 1}}
	if err := st.SaveStockBars(ctx, "tencent", map[string][]ds.StockBar{code: local}); err != nil {
		t.Fatal(err)
	}
	fresh := append([]ds.StockBar{}, local...)
	fresh[1].Mult = 1.705215
	src := &multiplierSource{srcStocks: srcStocks{name: "tdx", bars: map[string][]ds.StockBar{code: fresh}}}
	r.SetStocks([]ds.StockSource{src}, 1)
	now := time.Date(2026, 12, 25, 20, 0, 0, 0, ds.Shanghai)
	r.now = func() time.Time { return now }
	s := NewScheduler(r, nil)
	s.now = r.now
	s.nextValuation = now.Add(time.Hour)
	const day = "2026-12-25"
	if err := st.SetSettings(ctx, map[string]string{
		settingFullStocksDue: now.Format(time.RFC3339Nano), settingFullStocksDate: day,
		settingFullStocksDone: day, settingMaintenanceDone: day, SettingFirstBackfill: "off",
		SettingScheduleDone: day, settingStocksSuccess: day, settingCoreRetryDue: "pending",
	}); err != nil {
		t.Fatal(err)
	}
	s.tickStocks(ctx)
	if src.calls != 0 {
		t.Fatal("核心指标等重试时不应抢跑")
	}
	if err := st.SetSetting(ctx, settingCoreRetryDue, ""); err != nil {
		t.Fatal(err)
	}
	s.tickStocks(ctx)
	bars, err := st.StockBars(ctx, code, "")
	if err != nil || len(bars) != 5 || bars[1] != fresh[1] {
		t.Fatalf("停牌时除权应记在复牌日: %v %v", bars, err)
	}
	// 第一次缺核心指数时，失败的是重算。补齐指数后手工续做，无需再取日线。
	if needed, err := st.NeedsMultiplierCheck(ctx); err != nil || !needed {
		t.Fatalf("重算失败不应清进度: %v", err)
	}
	if _, err := st.UpsertPoints(ctx, ds.CNHS300Close, "fixture", []ds.Point{{Date: day, Value: 4000}}, now); err != nil {
		t.Fatal(err)
	}
	if status, err := r.RunMultiplierCheck(ctx); err != nil || status.State != "done" {
		t.Fatalf("手工重算: %+v %v", status, err)
	}
	if needed, err := st.NeedsMultiplierCheck(ctx); err != nil || needed || src.calls != 1 {
		t.Fatalf("重算成功应清进度，取数 %d 次: %v", src.calls, err)
	}
}

// 行情源超时、中断、让路都应留给后续任务。新一批腾讯日线要能再进队。
func TestTencentMultiplierResume(t *testing.T) {
	r, st, _ := newValuationRunner(t)
	ctx := t.Context()
	const code = "600519"
	bars := []ds.StockBar{{Date: "2020-01-02", Close: 10, Mult: 1}, {Date: "2020-01-03", Close: 5, Mult: 1}}
	write := func(code string) {
		t.Helper()
		if err := st.SaveStockBars(ctx, "tencent", map[string][]ds.StockBar{code: bars}); err != nil {
			t.Fatal(err)
		}
	}
	write(code)
	fresh := append([]ds.StockBar{}, bars...)
	fresh[1].Mult = 2
	src := &multiplierSource{srcStocks: srcStocks{name: "tdx", fail: true, bars: map[string][]ds.StockBar{code: fresh, "000001": fresh}}}
	r.SetStocks([]ds.StockSource{src}, 1)
	run := func() {
		ctx, id, err := r.begin(ctx, multiplierJob)
		if err != nil {
			t.Fatal(err)
		}
		defer r.finish(id, "done", "")
		r.correctTencent(ctx, true)
	}
	run()
	src.fail = false
	write("000001")
	src.onFetch = func() {
		if _, _, err := r.begin(ctx, "sync"); err != ErrBusy {
			t.Fatalf("任务槽: %v", err)
		}
	}
	run()
	if src.calls != 2 {
		t.Fatalf("应当让路: %d", src.calls)
	}
	src.onFetch = nil
	run()
	for _, c := range []string{code, "000001"} {
		got, err := st.StockBars(ctx, c, "")
		if err != nil || len(got) < 2 || got[1] != fresh[1] {
			t.Fatalf("续做 %s: %v %v", c, got, err)
		}
	}
	calls := src.calls
	run()
	if src.calls != calls {
		t.Fatal("已完成的检查不应该重做")
	}
	// 修正后多次从同一笔已成交委托回放，持仓只乘一次，成交记录不动。
	got, err := st.StockBars(ctx, code, "")
	if err != nil {
		t.Fatal(err)
	}
	order := sim.Order{ID: 1, Code: code, Kind: "stock", Side: sim.Buy, Qty: 100, Status: sim.StatusFilled, FillDate: bars[0].Date, FillPrice: 10}
	in := sim.Input{Cash: 10000, Start: bars[0].Date, Calendar: []string{bars[0].Date, bars[1].Date},
		Bars: map[string][]ds.StockBar{code: got[:2]}, Orders: []sim.Order{order}}
	for range 2 {
		orders, state := sim.Replay(in)
		if len(state.Positions) != 1 || state.Positions[0].Qty != 200 || len(orders) != 1 || orders[0].FillPrice != 10 || orders[0].Qty != 100 {
			t.Fatalf("除权回放 %v %v", state.Positions, orders)
		}
		in.Orders = orders
	}
}
