package job

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/engine"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

// srcStocks 是一个返回固定日线的数据源；fail 时报错。
type srcStocks struct {
	name string
	bars map[string][]ds.StockBar
	fail bool
}

func (s *srcStocks) Name() string                                   { return s.name }
func (s *srcStocks) ListStocks(context.Context) ([]ds.Stock, error) { return nil, ds.ErrNotSupported }
func (s *srcStocks) Bars(_ context.Context, code, from, _ string) ([]ds.StockBar, error) {
	if s.fail {
		return nil, errors.New("blocked")
	}
	var out []ds.StockBar
	for _, b := range s.bars[code] {
		if b.Date >= from {
			out = append(out, b)
		}
	}
	return out, nil
}

func TestQualityAndCrossCheck(t *testing.T) {
	ctx := context.Background()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "t.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Date(2026, 7, 10, 20, 0, 0, 0, ds.Shanghai)
	cal := []string{"2026-06-22", "2026-06-23", "2026-06-24", "2026-06-25", "2026-06-26", "2026-06-29", "2026-06-30",
		"2026-07-01", "2026-07-02", "2026-07-03", "2026-07-06", "2026-07-07", "2026-07-08", "2026-07-09", "2026-07-10"}
	p, err := st.ActiveParams(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	var days []engine.Day
	for _, d := range cal {
		days = append(days, engine.Day{Date: d})
	}
	if err := st.ReplaceScores(ctx, market.CN.ID, p.Version(), days); err != nil {
		t.Fatal(err)
	}
	full := func(skip func(string) bool, bump float64) []ds.StockBar {
		var out []ds.StockBar
		for i, d := range cal {
			if !skip(d) {
				out = append(out, ds.StockBar{Date: d, Close: 10 + float64(i)/10 + bump*float64(i/14), Mult: 1})
			}
		}
		return out
	}
	none := func(string) bool { return false }
	gap := func(d string) bool { return d >= "2026-06-25" && d <= "2026-07-02" }
	if err := st.UpsertStockList(ctx, []ds.Stock{{Code: "600000", Kind: ds.KindStock}, {Code: "000001", Kind: ds.KindStock}}, now); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveStockBars(ctx, "stockdb", map[string][]ds.StockBar{"600000": full(gap, 0), "000001": full(none, 0)}); err != nil {
		t.Fatal(err)
	}
	hub, err := ds.NewHub(ds.Env{}, []string{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}

	rep, err := Quality(ctx, st, hub, market.CN, now)
	if err != nil {
		t.Fatal(err)
	}
	if rep.GapStocks != 1 || rep.GapDays != 6 || rep.Gaps[0].Code != "600000" || rep.Gaps[0].Runs[0].From != "2026-06-25" {
		t.Fatalf("gaps: %+v", rep)
	}
	var low []string
	for _, c := range rep.Coverage {
		if c.Low {
			low = append(low, c.Date)
		}
	}
	if len(low) != 6 { // 缺口期间只有 1 只股票有日线
		t.Fatalf("coverage low: %v", low)
	}
	for _, f := range rep.Freshness {
		if f.ID == "stock_bar:stock" && (f.Last != "2026-07-10" || f.Behind != 0) {
			t.Fatalf("freshness: %+v", f)
		}
	}

	// 交叉核对：来源 a 有完整日线（补出 600000 的缺口），最后一天收盘价不同（近期）；来源 b 被封
	a := &srcStocks{name: "a", bars: map[string][]ds.StockBar{"600000": full(none, 0), "000001": full(none, 0.5)}}
	b := &srcStocks{name: "b", fail: true}
	r := NewRunner(st, hub, market.CN, now)
	r.now = func() time.Time { return now }
	r.SetStocks([]ds.StockSource{a, b}, 1)
	if _, _, err := r.begin(t.Context(), "crosscheck"); err != nil {
		t.Fatal(err)
	}
	if err := r.crossCheck(ctx, []string{"600000", "000001"}); err != nil {
		t.Fatal(err)
	}
	var res CrossCheckResult
	if ok, err := st.LoadJSON(ctx, SettingCrossCheck, &res); !ok || err != nil {
		t.Fatalf("load: %v %v", ok, err)
	}
	sa, sb := res.Sources[0], res.Sources[1]
	// 近期 = 最后 10 个交易日（06-29 起）：缺口中 06-25、06-26 计入 OnlySource，其余 4 天与 07-10 的收盘价差异计入 Recent
	if sa.Codes != 2 || sa.OnlySource != 2 || sa.Close != 0 || sa.Recent != 5 {
		t.Fatalf("source a: %+v", sa)
	}
	if sb.Codes != 0 || len(sb.Errors) != 2 {
		t.Fatalf("source b: %+v", sb)
	}
	if res.Diffs[0].Src != "a" {
		t.Fatalf("diff src: %+v", res.Diffs[0])
	}

	// 补缺口：用来源 a 补齐 600000 的 6 个交易日；已有数据不覆盖（000001 的收盘价不变）
	n, err := r.gapFill(ctx, a, []string{"600000", "000001"})
	if err != nil || n != 6 {
		t.Fatalf("gapfill: %d %v", n, err)
	}
	if rep, _ := Quality(ctx, st, hub, market.CN, now); rep.GapStocks != 0 {
		t.Fatalf("gaps after fill: %+v", rep.Gaps)
	}
	if lb, _ := st.StockBars(ctx, "000001", ""); lb[len(lb)-1].Close != full(none, 0)[len(cal)-1].Close {
		t.Fatal("existing bar overwritten")
	}
	// 缺口期间有除权：跳过
	if err := st.SaveStockBars(ctx, "stockdb", map[string][]ds.StockBar{"600001": full(gap, 0)}); err != nil {
		t.Fatal(err)
	}
	ex := full(none, 0)
	ex[4].Mult = 1.1
	a.bars["600001"] = ex
	if n, err := r.gapFill(ctx, a, []string{"600001"}); err != nil || n != 0 {
		t.Fatalf("ex-right gap filled: %d %v", n, err)
	}
}

// orderStocks 记录 Bars 的调用顺序。
type orderStocks struct {
	srcStocks
	order []string
}

func (o *orderStocks) Bars(ctx context.Context, code, from, to string) ([]ds.StockBar, error) {
	o.order = append(o.order, code)
	return o.srcStocks.Bars(ctx, code, from, to)
}

func TestSyncEmptyFirst(t *testing.T) {
	ctx := context.Background()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "t.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Date(2026, 7, 13, 20, 0, 0, 0, ds.Shanghai)
	bars := []ds.StockBar{{Date: "2026-07-09", Close: 1, Mult: 1}, {Date: "2026-07-10", Close: 1, Mult: 1}}
	list := []ds.Stock{{Code: "000001", Kind: ds.KindStock}, {Code: "159001", Kind: ds.KindFund}, {Code: "510300", Kind: ds.KindFund}}
	if err := st.UpsertStockList(ctx, list, now); err != nil {
		t.Fatal(err)
	}
	// 000001、159001 已有日线；510300 还没有，应最先同步
	if err := st.SaveStockBars(ctx, "x", map[string][]ds.StockBar{"000001": bars, "159001": bars}); err != nil {
		t.Fatal(err)
	}
	src := &orderStocks{srcStocks: srcStocks{name: "x", bars: map[string][]ds.StockBar{"000001": bars, "159001": bars, "510300": bars}}}
	r := NewRunner(st, nil, market.CN, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	r.now = func() time.Time { return now }
	r.SetStocks([]ds.StockSource{src}, 1)
	if _, _, err := r.begin(t.Context(), "breadth"); err != nil {
		t.Fatal(err)
	}
	if err := r.syncStocks(ctx); err != nil {
		t.Fatal(err)
	}
	if len(src.order) != 3 || src.order[0] != "510300" {
		t.Fatalf("order: %v", src.order)
	}
}

// downList：清单接口失败、日线也失败的主源（模拟 stockdb 没启动）。
type downList struct{ srcStocks }

func (d *downList) ListStocks(context.Context) ([]ds.Stock, error) {
	return nil, errors.New("connection refused")
}
func (d *downList) Bars(context.Context, string, string, string) ([]ds.StockBar, error) {
	return nil, errors.New("connection refused")
}

func TestSyncSkipsWhenListSourceDown(t *testing.T) {
	ctx := context.Background()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "t.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Date(2026, 7, 10, 20, 0, 0, 0, ds.Shanghai)
	var list []ds.Stock
	for i := range 80 {
		list = append(list, ds.Stock{Code: fmt.Sprintf("600%03d", i), Kind: ds.KindStock})
	}
	if err := st.UpsertStockList(ctx, list, now); err != nil {
		t.Fatal(err)
	}
	backup := &orderStocks{srcStocks: srcStocks{name: "backup", bars: map[string][]ds.StockBar{}}}
	r := NewRunner(st, nil, market.CN, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	r.now = func() time.Time { return now }
	r.SetStocks([]ds.StockSource{&downList{srcStocks{name: "primary"}}, backup}, 2)
	if _, _, err := r.begin(t.Context(), "breadth"); err != nil {
		t.Fatal(err)
	}
	if err := r.syncStocks(ctx); err == nil || len(backup.order) != 0 {
		t.Fatalf("list down: err=%v backup calls=%d", err, len(backup.order))
	}

	// 清单正常但主源日线全部失败：回退到次级源最多 fallbackLimit 只
	r.SetStocks([]ds.StockSource{&orderStocks{srcStocks: srcStocks{name: "lister", fail: true}}, backup}, 1)
	_ = r.syncStocks(ctx) // 大量失败会返回错误，这里只关心回退次数
	if len(backup.order) != fallbackLimit {
		t.Fatalf("fallbacks = %d, want %d", len(backup.order), fallbackLimit)
	}
}

// extStocks 在 Bars 时记下扩展字段（模拟 stockdb）；noValuation 时只有开高低收、不带 PE / PB（模拟 tdx）。
type extStocks struct {
	srcStocks
	noValuation bool
	mu          sync.Mutex
	ext         map[string][]ds.StockExt
	calls       []string
}

func (e *extStocks) ProvidesValuation() bool { return !e.noValuation }

func (e *extStocks) Bars(ctx context.Context, code, from, to string) ([]ds.StockBar, error) {
	bars, err := e.srcStocks.Bars(ctx, code, from, to)
	e.mu.Lock()
	defer e.mu.Unlock()
	e.calls = append(e.calls, code)
	if e.ext == nil {
		e.ext = map[string][]ds.StockExt{}
	}
	var rows []ds.StockExt
	for _, b := range bars {
		row := ds.StockExt{Date: b.Date, Open: b.Close, High: b.Close, Low: b.Close, Volume: 1}
		if !e.noValuation {
			pe, pb := 10*b.Close, b.Close
			row.PETTM, row.PB = &pe, &pb
		}
		rows = append(rows, row)
	}
	if !ds.ReturnRequestExt(ctx, rows) {
		e.ext[code] = append(e.ext[code], rows...)
	}
	return bars, err
}

func (e *extStocks) TakeExt() map[string][]ds.StockExt {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := e.ext
	e.ext = nil
	return out
}

func TestExtBackfill(t *testing.T) {
	ctx := context.Background()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "t.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Date(2026, 7, 10, 20, 0, 0, 0, ds.Shanghai)
	bars := []ds.StockBar{{Date: "2026-01-05", Close: 1, Mult: 1}, {Date: "2026-07-09", Close: 2, Mult: 1}}
	if err := st.UpsertStockList(ctx, []ds.Stock{{Code: "600000", Kind: ds.KindStock}, {Code: "600001", Kind: ds.KindStock}, {Code: "510300", Kind: ds.KindFund}}, now); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveStockBars(ctx, "x", map[string][]ds.StockBar{"600000": bars, "600001": bars, "510300": bars}); err != nil {
		t.Fatal(err)
	}
	src := &extStocks{srcStocks: srcStocks{name: "x", bars: map[string][]ds.StockBar{"600000": bars, "600001": bars, "510300": bars}}}
	r := NewRunner(st, nil, market.CN, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	r.now = func() time.Time { return now }
	r.SetStocks([]ds.StockSource{src}, 2)
	if _, err := r.RunExtBackfill(ctx, "2026-01-01"); err != nil {
		t.Fatal(err)
	}
	if e, _ := st.StockExt(ctx, "600000"); len(e) != 2 || e[1].High != 2 {
		t.Fatalf("ext: %+v", e)
	}
	if e, _ := st.StockExt(ctx, "510300"); len(e) != 0 { // 只回填股票
		t.Fatalf("fund ext: %+v", e)
	}
	// 续跑：已覆盖的跳过
	src.calls = nil
	if _, err := r.RunExtBackfill(ctx, "2026-01-01"); err != nil || len(src.calls) != 0 {
		t.Fatalf("rerun calls: %v %v", src.calls, err)
	}
}

// tdx 写入的开高低收不含 PE / PB：回填必须跳过 tdx、改用 stockdb，且这些股票不能被判为“已覆盖”。
func TestExtBackfillUsesValuationSource(t *testing.T) {
	ctx := context.Background()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "t.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Date(2026, 7, 10, 20, 0, 0, 0, ds.Shanghai)
	bars := []ds.StockBar{{Date: "2026-01-05", Close: 1, Mult: 1}, {Date: "2026-07-09", Close: 2, Mult: 1}}
	if err := st.UpsertStockList(ctx, []ds.Stock{{Code: "600000", Kind: ds.KindStock}, {Code: "600001", Kind: ds.KindStock}}, now); err != nil {
		t.Fatal(err)
	}
	all := map[string][]ds.StockBar{"600000": bars, "600001": bars}
	if err := st.SaveStockBars(ctx, "tdx", all); err != nil {
		t.Fatal(err)
	}
	// 日常同步已从 tdx 记下 600000 全区间的开高低收（无估值）
	tdxRows := []ds.StockExt{{Date: "2026-01-05", Open: 1, High: 1, Low: 1, Volume: 1}, {Date: "2026-07-09", Open: 2, High: 2, Low: 2, Volume: 1}}
	if err := st.SaveStockExt(ctx, map[string][]ds.StockExt{"600000": tdxRows}); err != nil {
		t.Fatal(err)
	}
	tdx := &extStocks{srcStocks: srcStocks{name: "tdx", bars: all}, noValuation: true}
	sdb := &extStocks{srcStocks: srcStocks{name: "stockdb", bars: all}}
	r := NewRunner(st, nil, market.CN, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	r.now = func() time.Time { return now }

	r.SetStocks([]ds.StockSource{tdx}, 1)
	if _, err := r.RunExtBackfill(ctx, "2026-01-01"); !errors.Is(err, ErrNoValuationSource) {
		t.Fatalf("tdx only: err = %v, want ErrNoValuationSource", err)
	}

	r.SetStocks([]ds.StockSource{tdx, sdb}, 1)
	if _, err := r.RunExtBackfill(ctx, "2026-01-01"); err != nil {
		t.Fatal(err)
	}
	if len(tdx.calls) != 0 {
		t.Fatalf("backfill used tdx: %v", tdx.calls)
	}
	if len(sdb.calls) != 2 {
		t.Fatalf("stockdb calls = %v, want both stocks (OHLC-only rows are not coverage)", sdb.calls)
	}
	e, err := st.StockExt(ctx, "600000")
	if err != nil || len(e) != 2 || e[0].PETTM == nil || e[1].PB == nil {
		t.Fatalf("600000 ext after backfill: %+v %v", e, err)
	}
	sdb.calls = nil
	if _, err := r.RunExtBackfill(ctx, "2026-01-01"); err != nil || len(sdb.calls) != 0 {
		t.Fatalf("rerun after valuation backfill: calls=%v err=%v", sdb.calls, err)
	}
}

func TestGapFillIsolatesExt(t *testing.T) {
	r, st, _ := newValuationRunner(t)
	ctx := t.Context()
	src := &extStocks{srcStocks: srcStocks{name: "ref", bars: map[string][]ds.StockBar{}}}
	for i, c := range []string{"600000", "600001"} {
		src.bars[c] = []ds.StockBar{{Date: "2024-10-29", Close: 1, Mult: 1}, {Date: "2024-10-30", Close: 2, Mult: float64(2 - i)}, {Date: "2024-10-31", Close: 3, Mult: 1}}
		if err := st.SaveStockBatch(ctx, map[string]map[string][]ds.StockBar{"local": {c: {src.bars[c][0], src.bars[c][2]}}},
			map[string][]ds.StockExt{c: {{Date: "2024-10-29", Open: 7, Volume: 111}}}); err != nil {
			t.Fatal(err)
		}
	}
	src.ext = map[string][]ds.StockExt{"600519": {{Date: "2024-11-01", Open: 42}}}
	r.SetStocks([]ds.StockSource{src}, 1)
	if n, err := r.gapFill(ctx, src, []string{"600000", "600001"}); err != nil || n != 1 {
		t.Fatalf("gapFill %d %v", n, err)
	}
	if pending := src.TakeExt(); len(pending) != 1 || len(pending["600519"]) != 1 {
		t.Errorf("补缺污染了并发详情的扩展行 %v", pending)
	}
	for i, c := range []string{"600000", "600001"} {
		e, err := st.StockExt(ctx, c)
		if err != nil || len(e) != i+1 || e[0].Open != 7 || e[0].Volume != 111 || e[0].PB != nil || i == 1 && e[1].Open != 2 {
			t.Errorf("%s %v %v", c, e, err)
		}
	}
}

func TestAuditBarsPreviewApply(t *testing.T) {
	r, st, _ := newValuationRunner(t)
	ctx := t.Context()
	const code, from, to = "600000", "2024-10-30", "2024-10-31"
	src := &refExtStocks{srcStocks: srcStocks{name: "tdx", bars: map[string][]ds.StockBar{code: {{Date: from, Close: 5, Mult: 2}, {Date: to, Close: 7, Mult: 1.1}}}},
		ext: map[string][]ds.StockExt{code: {{Date: from, Open: 5, High: 6, Low: 4, Volume: 123}, {Date: to, Open: 7, High: 7, Low: 7, Volume: 234}}}}
	r.SetStocks([]ds.StockSource{src}, 1)
	pe := 25.0
	if err := st.SaveStockBatch(ctx, map[string]map[string][]ds.StockBar{"tencent": {code: {{Date: from, Close: 5, Mult: 1}, {Date: to, Close: 6, Mult: 1}}}},
		map[string][]ds.StockExt{code: {{Date: from, Open: 7, High: 8, Low: 4, Volume: 1, PETTM: &pe}, {Date: to, Open: 6, High: 6, Low: 6, Volume: 2}}}); err != nil {
		t.Fatal(err)
	}
	for _, apply := range []bool{false, true, true} {
		var out bytes.Buffer
		if err := r.AuditBars(ctx, []string{code}, from, to, BarAuditOptions{Apply: apply}, &out); err != nil {
			t.Fatal(err)
		}
		bars, err := st.StockBars(ctx, code, "")
		e, extErr := st.StockExt(ctx, code)
		if err != nil || extErr != nil || len(bars) != 2 || len(e) != 2 || bars[1].Mult != 1 || e[1].Open != 6 || e[0].PETTM == nil || *e[0].PETTM != pe || bars[0].Close != 5 {
			t.Fatalf("%v %v %v %v", bars, e, err, extErr)
		}
		if !apply && (bars[0].Mult != 1 || e[0].Volume != 1 || !bytes.Contains(out.Bytes(), []byte("乘数"))) || apply && (bars[0].Mult != 2 || e[0].Volume != 1 || e[0].Open != 7) {
			t.Fatalf("%v %v %s", bars, e, out.String())
		}
	}
	var report bytes.Buffer
	if err := r.AuditBars(ctx, []string{code}, from, to, BarAuditOptions{Apply: true, WithOHLCV: true}, &report); err != nil {
		t.Fatal(err)
	}
	if e, err := st.StockExt(ctx, code); err != nil || len(e) != 2 || e[0].Open != 5 || e[0].Volume != 123 || e[1].Volume != 2 {
		t.Fatalf("单独修复开高低和成交 %v %v", e, err)
	}
}

func TestMultiplierRepairOnlyVerifiedEvents(t *testing.T) {
	r, st, _ := newValuationRunner(t)
	ctx := t.Context()
	const code = "600010"
	const a, b, c, d = "2024-10-28", "2024-10-29", "2024-10-30", "2024-10-31"
	original := []ds.StockBar{{Date: a, Close: 7, Mult: 1}, {Date: b, Close: 8, Mult: 1}, {Date: c, Close: 9, Mult: 1}, {Date: d, Close: 10, Mult: 1.3}}
	if err := st.SaveStockBatch(ctx, map[string]map[string][]ds.StockBar{"tencent": {code: original}, "tdx": {"600011": original}},
		map[string][]ds.StockExt{code: {{Date: a, Open: 6, High: 8, Low: 5, Volume: 99, Amount: 777}}}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveCashDividends(ctx, []ds.CashDividend{{Code: code, ExDate: a, CashPerShare: 0.2}, {Code: code, ExDate: d, CashPerShare: 0.3},
		{Code: "600011", ExDate: a, CashPerShare: 0.2}}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveShareChanges(ctx, map[string][]ds.ShareChange{code: {{Date: a, Bonus: 1.1}, {Date: c, Bonus: 1.2}}}); err != nil {
		t.Fatal(err)
	}
	src := &srcStocks{name: "tdx", bars: map[string][]ds.StockBar{code: {{Date: a, Close: 7, Mult: 1.2}, {Date: b, Close: 8, Mult: 2},
		{Date: c, Close: 10, Mult: 1.1}, {Date: d, Close: 10, Mult: 2}}}}
	if targets, err := st.SuspectMultipliers(ctx); err != nil || len(targets) != 1 || len(targets[code]) != 2 {
		t.Fatalf("现金与送转去重、同日同源且乘数为 1：%v %v", targets, err)
	}
	if n, skipped, err := r.checkMultipliers(ctx, src); err != nil || n != 1 || skipped != 1 {
		t.Fatalf("n=%d skipped=%d %v", n, skipped, err)
	}
	original[0].Mult = 1.2
	if bars, err := st.StockBars(ctx, code, ""); err != nil || !slices.Equal(bars, original) {
		t.Fatalf("只修同收盘的除权日：%v %v", bars, err)
	}
	if ext, err := st.StockExt(ctx, code); err != nil || len(ext) != 1 || ext[0].Open != 6 || ext[0].Volume != 99 || ext[0].Amount != 777 {
		t.Fatalf("开高低和成交不能改：%v %v", ext, err)
	}
	if n, _, err := r.checkMultipliers(ctx, src); err != nil || n != 0 {
		t.Fatalf("重复修复 %d %v", n, err)
	}
	if n, err := st.RepairMultipliers(ctx, map[string][]ds.StockBar{code: {{Date: c, Close: 10, Mult: 2}}}); err != nil || n != 0 {
		t.Fatalf("核对后收盘有变仍写入 %d %v", n, err)
	}
}
