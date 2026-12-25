package ma200

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"market-thermometer/internal/breadth"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/derived"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

// tradingDays 返回从 2020-01-02 起的 n 个工作日。
func tradingDays(n int) []string {
	var out []string
	for d := time.Date(2020, 1, 2, 0, 0, 0, 0, time.UTC); len(out) < n; d = d.AddDate(0, 0, 1) {
		if d.Weekday() != time.Saturday && d.Weekday() != time.Sunday {
			out = append(out, d.Format(time.DateOnly))
		}
	}
	return out
}

type fixture struct {
	t     *testing.T
	st    *store.Store
	days  []string
	now   time.Time
	logs  []string
	ticks [][2]int
}

func TestRebuildReplacesOnlyPublishedBreadth(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	for _, src := range []string{Source, "other"} {
		if _, err := f.st.UpsertPoints(ctx, ds.CNBreadthMA200, src, []ds.Point{{Date: "2019-12-31", Value: 90}}, f.now); err != nil {
			t.Fatal(err)
		}
	}
	env := f.env()
	cancelled, cancel := context.WithCancel(ctx)
	env.Progress = func(done, total int) { cancel() }
	if err := (Plugin{}).Compute(cancelled, env, true); err == nil || len(f.series()) != 1 {
		t.Fatal("中断应保留原序列")
	}
	if err := (Plugin{}).Compute(ctx, f.env(), true); err != nil {
		t.Fatal(err)
	}
	if pts := f.series(); len(pts) == 0 || pts[0].Date == "2019-12-31" {
		t.Fatalf("旧点未清除 %v", pts)
	}
	if pts, err := f.st.Series(ctx, ds.CNBreadthMA200, "other", "", ""); err != nil || len(pts) != 1 {
		t.Fatalf("其他来源 %v %v", pts, err)
	}
	if err := f.st.ReplacePoints(ctx, ds.CNBreadthMA200, Source, nil, f.now); err != nil || len(f.series()) != 0 {
		t.Fatalf("空序列替换失败 %v", err)
	}
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "mt.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	f := &fixture{t: t, st: st, days: tradingDays(MA + 20), now: time.Date(2026, 12, 5, 16, 0, 0, 0, time.UTC)}
	ctx := t.Context()
	if err := st.UpsertStockList(ctx, []ds.Stock{
		{Code: "600001", Kind: ds.KindStock},                 // 单边上涨，中途 10 送 10
		{Code: "600002", Kind: ds.KindStock},                 // 单边下跌
		{Code: "600003", Kind: ds.KindStock, Delisted: true}, // 已退市：历史日期仍计入
		{Code: "510300", Kind: ds.KindFund},                  // ETF 不计入广度
	}, f.now); err != nil {
		t.Fatal(err)
	}
	up, down, delisted, etf := []ds.StockBar{}, []ds.StockBar{}, []ds.StockBar{}, []ds.StockBar{}
	for i, d := range f.days[:MA+10] {
		price, mult := 10+float64(i)*0.1, 1.0
		if i >= MA+5 { // 除权后不复权价腰斩，后复权仍连续上涨
			price /= 2
			if i == MA+5 {
				mult = 2
			}
		}
		up = append(up, ds.StockBar{Date: d, Close: price, Mult: mult})
		down = append(down, ds.StockBar{Date: d, Close: 100 - float64(i)*0.1, Mult: 1})
		etf = append(etf, ds.StockBar{Date: d, Close: 1 + float64(i)*0.01, Mult: 1})
		if i < MA+2 {
			delisted = append(delisted, ds.StockBar{Date: d, Close: 5 + float64(i)*0.01, Mult: 1})
		}
	}
	if err := st.SaveStockBars(ctx, "fixture", map[string][]ds.StockBar{"600001": up, "600002": down, "600003": delisted, "510300": etf}); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *fixture) env() derived.Env {
	return derived.Env{
		Store:    f.st,
		Now:      func() time.Time { return f.now },
		Logf:     func(format string, args ...any) { f.logs = append(f.logs, fmt.Sprintf(format, args...)) },
		Progress: func(done, total int) { f.ticks = append(f.ticks, [2]int{done, total}) },
	}
}

func (f *fixture) series() []ds.Point {
	f.t.Helper()
	pts, err := f.st.Series(f.t.Context(), ds.CNBreadthMA200, Source, "", "")
	if err != nil {
		f.t.Fatal(err)
	}
	return pts
}

func TestComputeBreadthFromLocalBars(t *testing.T) {
	f := newFixture(t)
	if err := (Plugin{}).Compute(t.Context(), f.env(), false); err != nil {
		t.Fatal(err)
	}
	pts := f.series()
	// 第 MA 根 K 线起才有均线：共 MA+10 根 → 11 个点。
	if len(pts) != 11 || pts[0].Date != f.days[MA-1] || pts[len(pts)-1].Date != f.days[MA+9] {
		t.Fatalf("series range: %d points %v", len(pts), pts)
	}
	// 前 3 个交易日：上涨股 + 下跌股 + 退市股（上涨）→ 2/3；退市后只剩 2 只 → 1/2。
	if v := pts[0].Value; v < 66.6 || v > 66.7 {
		t.Fatalf("first day breadth = %v, want 66.7%% (ETF excluded, delisted counted)", v)
	}
	for _, p := range pts[3:] {
		if p.Value != 50 {
			t.Fatalf("%s breadth = %v, want 50%% (ex-rights adjusted via mult)", p.Date, p.Value)
		}
	}
	if len(f.ticks) == 0 || f.ticks[0] != [2]int{0, 3} || f.ticks[len(f.ticks)-1] != [2]int{3, 3} {
		t.Fatalf("progress = %v, want 0/3 … 3/3", f.ticks)
	}
	if len(f.logs) != 1 || !strings.Contains(f.logs[0], "更新 3 只股票") || !strings.Contains(f.logs[0], "50.0%（1 / 2）") {
		t.Fatalf("log = %v", f.logs)
	}
}

func TestComputeIncrementalMatchesFullRecompute(t *testing.T) {
	f := newFixture(t)
	if err := (Plugin{}).Compute(t.Context(), f.env(), false); err != nil {
		t.Fatal(err)
	}
	// 新增两个交易日，只有上涨股和下跌股有新 K 线。
	extra := map[string][]ds.StockBar{}
	for i := MA + 10; i < MA+12; i++ {
		extra["600001"] = append(extra["600001"], ds.StockBar{Date: f.days[i], Close: (10 + float64(i)*0.1) / 2, Mult: 1})
		extra["600002"] = append(extra["600002"], ds.StockBar{Date: f.days[i], Close: 100 - float64(i)*0.1, Mult: 1})
	}
	if err := f.st.SaveStockBars(t.Context(), "fixture", extra); err != nil {
		t.Fatal(err)
	}
	f.ticks = nil
	if err := (Plugin{}).Compute(t.Context(), f.env(), false); err != nil {
		t.Fatal(err)
	}
	if len(f.ticks) == 0 || f.ticks[0] != [2]int{0, 2} {
		t.Fatalf("incremental run should only process the 2 updated stocks: %v", f.ticks)
	}
	incremental := f.series()
	if err := (Plugin{}).Compute(t.Context(), f.env(), true); err != nil {
		t.Fatal(err)
	}
	full := f.series()
	if len(incremental) != 13 || fmt.Sprint(incremental) != fmt.Sprint(full) {
		t.Fatalf("incremental %v\nfull        %v", incremental, full)
	}
}

func TestComputeRejectsCorruptState(t *testing.T) {
	f := newFixture(t)
	if err := f.st.SaveBreadth(t.Context(), map[string]string{"600001": "{not json"}, breadth.Counts{}); err != nil {
		t.Fatal(err)
	}
	err := (Plugin{}).Compute(t.Context(), f.env(), false)
	if err == nil || !strings.Contains(err.Error(), "600001 广度状态损坏") {
		t.Fatalf("corrupt state: %v", err)
	}
	// 全量重算会先清空状态，从而自愈。
	if err := (Plugin{}).Compute(t.Context(), f.env(), true); err != nil {
		t.Fatalf("full recompute: %v", err)
	}
	if pts := f.series(); len(pts) != 11 {
		t.Fatalf("series after full recompute: %v", pts)
	}
}

func TestComputeStopsOnCancel(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	env := f.env()
	env.Progress = func(done, total int) {
		if done == 1 {
			cancel()
		}
	}
	err := (Plugin{}).Compute(ctx, env, false)
	if err == nil || !strings.Contains(err.Error(), "已中断") {
		t.Fatalf("cancelled compute: %v", err)
	}
	// 已处理的股票状态已落盘，下次只续算剩余股票。
	states, err := f.st.BreadthStates(t.Context())
	if err != nil || len(states) != 1 {
		t.Fatalf("flushed states: %v %v", states, err)
	}
}

func TestRegistered(t *testing.T) {
	if (Plugin{}).Name() != Name || (Plugin{}).Metric() != ds.CNBreadthMA200 {
		t.Fatal("plugin identity changed")
	}
}
