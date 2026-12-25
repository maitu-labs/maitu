package job

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

// valSource 是带估值原料的假个股数据源（像 tdx：拉日线时顺带记下股本）。
type valSource struct {
	srcStocks
	mu        sync.Mutex
	files     []ds.FinFile
	reports   map[string][]ds.FinReport // 文件名 → 财报
	shares    map[string][]ds.ShareChange
	downloads []string
	shareReqs []string
	listErr   error
	failFiles map[string]bool
	// httpErr：这些文件返回 HTTP 状态码错误；waitCtx：这些文件一直等到下载被取消。
	httpErr   map[string]int
	waitCtx   map[string]bool
	collected map[string][]ds.ShareChange
	// onDownload 在下载每个财报文件时调用。
	onDownload func(ds.FinFile)
}

func (v *valSource) FinFiles(context.Context) ([]ds.FinFile, error) { return v.files, v.listErr }
func (v *valSource) FinReports(ctx context.Context, f ds.FinFile) ([]ds.FinReport, error) {
	if v.onDownload != nil {
		v.onDownload(f)
	}
	v.mu.Lock()
	v.downloads = append(v.downloads, f.Name)
	status, wait := v.httpErr[f.Name], v.waitCtx[f.Name]
	v.mu.Unlock()
	if wait {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if status != 0 {
		return nil, fmt.Errorf("tdxfin %s：%w", f.Name, &ds.HTTPError{Status: status})
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.failFiles[f.Name] {
		return nil, errors.New("download stalled")
	}
	return v.reports[f.Name], nil
}
func (v *valSource) ShareChanges(_ context.Context, code string) ([]ds.ShareChange, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.shareReqs = append(v.shareReqs, code)
	return v.shares[code], nil
}
func (v *valSource) TakeShares() map[string][]ds.ShareChange {
	v.mu.Lock()
	defer v.mu.Unlock()
	out := v.collected
	v.collected = nil
	return out
}

func newValuationRunner(t *testing.T) (*Runner, *store.Store, *valSource) {
	t.Helper()
	ctx := context.Background()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "t.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	now := time.Date(2024, 11, 5, 20, 0, 0, 0, ds.Shanghai)
	bars := map[string][]ds.StockBar{
		"600519": {{Date: "2024-10-30", Close: 10, Mult: 1}, {Date: "2024-10-31", Close: 10, Mult: 1}, {Date: "2024-11-01", Close: 12, Mult: 1}},
		"000001": {{Date: "2024-10-31", Close: 5, Mult: 1}, {Date: "2024-11-01", Close: 5, Mult: 1}},
	}
	if err := st.SaveStockBars(ctx, "tdx", bars); err != nil {
		t.Fatal(err)
	}
	ext := map[string][]ds.StockExt{}
	for code, list := range bars {
		for _, b := range list {
			ext[code] = append(ext[code], ds.StockExt{Date: b.Date, Open: b.Close, High: b.Close, Low: b.Close, Volume: 1})
		}
	}
	if err := st.SaveStockExt(ctx, ext); err != nil {
		t.Fatal(err)
	}
	f := func(v float64) *float64 { return &v }
	src := &valSource{
		srcStocks: srcStocks{name: "tdx", bars: bars},
		files: []ds.FinFile{
			{Name: "gpcw20120331.zip", Period: "2012-03-31", Hash: "old"}, // 早于 2013：不下载
			{Name: "gpcw20230930.zip", Period: "2023-09-30", Hash: "a"},
			{Name: "gpcw20231231.zip", Period: "2023-12-31", Hash: "b"},
			{Name: "gpcw20240930.zip", Period: "2024-09-30", Hash: "c"},
		},
		reports: map[string][]ds.FinReport{
			"gpcw20230930.zip": {{Code: "600519", Period: "2023-09-30", Published: "2023-10-20", NetProfitParent: f(30), EquityParent: f(400)},
				{Code: "000001", Period: "2023-09-30", Published: "2023-10-20", NetProfitParent: f(10), EquityParent: f(100)}},
			"gpcw20231231.zip": {{Code: "600519", Period: "2023-12-31", Published: "2024-03-30", NetProfitParent: f(40), EquityParent: f(420)},
				{Code: "000001", Period: "2023-12-31", Published: "2024-03-30", NetProfitParent: f(-8), EquityParent: f(90)}},
			"gpcw20240930.zip": {{Code: "600519", Period: "2024-09-30", Published: "2024-10-31", NetProfitParent: f(36), EquityParent: f(500)},
				{Code: "000001", Period: "2024-09-30", Published: "2024-10-31", NetProfitParent: f(-6), EquityParent: f(80)}},
		},
		shares: map[string][]ds.ShareChange{
			"600519": {{Date: "2001-08-27", Total: 100, Float: 100}, {Date: "2010-07-05", Cash: 1.185}, {Date: "2024-06-19", Cash: 30.876}},
			"000001": {{Date: "1991-04-03", Total: 20, Float: 10}},
		},
	}
	r := NewRunner(st, nil, market.CN, time.Date(2015, 1, 1, 0, 0, 0, 0, time.UTC))
	r.now = func() time.Time { return now }
	r.SetStocks([]ds.StockSource{src}, 2)
	return r, st, src
}

// 首次：下载 2013 年起的财报文件、补齐股本、按公告日次日起算估值；再跑一次什么都不重下。
func TestRunValuationBackfillAndIncremental(t *testing.T) {
	ctx := context.Background()
	r, st, src := newValuationRunner(t)
	updated := 0
	r.OnValuationUpdated(func() { updated++ }) // 云图据此接着补市值
	status, err := r.RunValuation(ctx, false)
	if err != nil || status.State != "done" || updated != 1 {
		t.Fatalf("run: %+v %v updated=%d", status, err, updated)
	}
	slices.Sort(src.downloads)
	if !slices.Equal(src.downloads, []string{"gpcw20230930.zip", "gpcw20231231.zip", "gpcw20240930.zip"}) {
		t.Fatalf("downloads: %v", src.downloads)
	}
	ext, err := st.StockExt(ctx, "600519")
	if err != nil || len(ext) != 3 {
		t.Fatalf("ext: %+v %v", ext, err)
	}
	// 10-31 是三季报公告日：当天仍用年报 TTM=40；11-01 起 TTM = 36 + 40 − 30 = 46
	if ext[1].PETTM == nil || *ext[1].PETTM != 1000.0/40 || *ext[1].PB != 1000.0/420 || *ext[1].TotalMV != 1000 {
		t.Fatalf("10-31: %+v", ext[1])
	}
	if *ext[2].PETTM != 1200.0/46 || *ext[2].PB != 1200.0/500 {
		t.Fatalf("11-01: pe=%v pb=%v", *ext[2].PETTM, *ext[2].PB)
	}
	loss, _ := st.StockExt(ctx, "000001")
	if loss[1].PETTM != nil || loss[1].PB == nil || *loss[1].TotalMV != 100 || *loss[1].FloatMV != 50 {
		t.Fatalf("loss-making stock: %+v", loss[1])
	}
	// 除权除息里的派现记为现金分红（2014 年以前的不记）
	if divs, err := st.CashDividendsForStock(ctx, "600519"); err != nil || len(divs) != 1 || divs[0].ExDate != "2024-06-19" || divs[0].CashPerShare != 30.876 || divs[0].ReportDate != "" {
		t.Fatalf("dividends: %+v %v", divs, err)
	}

	src.downloads, src.shareReqs = nil, nil
	if status, err := r.RunValuation(ctx, false); err != nil || status.State != "done" || len(src.downloads) != 0 || len(src.shareReqs) != 0 {
		t.Fatalf("rerun: %+v %v downloads=%v shares=%v", status, err, src.downloads, src.shareReqs)
	}
	// 披露期内的文件哈希变了、距上次下载超过 12 小时才重下
	src.files[3].Hash = "c2"
	if _, err := r.RunValuation(ctx, false); err != nil || len(src.downloads) != 0 {
		t.Fatalf("changed within 12h: %v %v", src.downloads, err)
	}
	later := r.now().Add(13 * time.Hour)
	r.now = func() time.Time { return later }
	if _, err := r.RunValuation(ctx, false); err != nil || !slices.Equal(src.downloads, []string{"gpcw20240930.zip"}) {
		t.Fatalf("changed file: %v %v", src.downloads, err)
	}
}

// 日常同步拉日线时顺带记下的股本被保存，估值不再逐只查询股本。
func TestCollectExtSavesShares(t *testing.T) {
	ctx := context.Background()
	r, st, src := newValuationRunner(t)
	src.collected = map[string][]ds.ShareChange{"600519": {{Date: "2001-08-27", Total: 100, Float: 100}}}
	if err := r.saveStockBatch(r.withRuntime(ctx), nil, nil); err != nil {
		t.Fatal(err)
	}
	if codes, err := st.ShareCodes(ctx); err != nil || !codes["600519"] || codes["000001"] {
		t.Fatalf("collected shares: %v %v", codes, err)
	}
	if _, err := r.RunValuation(ctx, false); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(src.shareReqs, []string{"000001"}) {
		t.Fatalf("share requests: %v", src.shareReqs)
	}
}

// 没有估值原料数据源时报 ErrNoValuationInputs；财报清单不可用且本地没有财报时报错。
func TestRunValuationErrors(t *testing.T) {
	ctx := context.Background()
	r, _, src := newValuationRunner(t)
	src.listErr = errors.New("connection reset")
	if _, err := r.RunValuation(ctx, false); err != nil {
		t.Fatal(err) // 任务本身已启动：失败写在任务状态里
	}
	if cur := r.Current(); cur == nil || cur.State != "failed" {
		t.Fatalf("list failure: %+v", cur)
	}
	r.SetStocks([]ds.StockSource{&srcStocks{name: "tencent"}}, 1)
	if _, err := r.RunValuation(ctx, false); !errors.Is(err, ErrNoValuationInputs) {
		t.Fatalf("no source: %v", err)
	}
}

func TestValuationHealthDomain(t *testing.T) {
	cov := store.ValuationCoverage{Stocks: 5000, MV: 4990, PB: 4900, PE: 4000, Latest: "2026-12-10", FinLatest: "2026-09-30"}
	d := ValuationHealthDomain(ValuationHealthInput{Expected: "2026-12-10", RefDate: "2026-12-10", Coverage: cov, HasSource: true})
	if d.Status != HealthOK || d.Coverage == nil || *d.Coverage != 0.98 || d.Fix != nil {
		t.Fatalf("ok: %+v", d)
	}
	cov.Latest = "2026-12-09"
	if d := ValuationHealthDomain(ValuationHealthInput{Expected: "2026-12-10", RefDate: "2026-12-10", Coverage: cov, HasSource: true}); d.Status != HealthStale || d.Fix == nil {
		t.Fatalf("stale: %+v", d)
	}
	cov.Latest, cov.PB = "2026-12-10", 3000
	if d := ValuationHealthDomain(ValuationHealthInput{Expected: "2026-12-10", RefDate: "2026-12-10", Coverage: cov, HasSource: true}); d.Status != HealthPartial {
		t.Fatalf("partial: %+v", d)
	}
	if d := ValuationHealthDomain(ValuationHealthInput{Expected: "2026-12-10", RefDate: "2026-12-10", HasSource: true}); d.Status != HealthMissing || d.Fix.Action != "sync.valuation" {
		t.Fatalf("missing: %+v", d)
	}
	if d := ValuationHealthDomain(ValuationHealthInput{Expected: "2026-12-10"}); d.Status != HealthDisabled {
		t.Fatalf("disabled: %+v", d)
	}
}

// 某个报告期本地还没有任何版本时不做首次计算（TTM 会错）；已有旧版本的文件更新失败时沿用旧版本照常计算。
func TestRunValuationWaitsForMissingPeriods(t *testing.T) {
	ctx := context.Background()
	r, st, src := newValuationRunner(t)
	src.failFiles = map[string]bool{"gpcw20231231.zip": true}
	if status, err := r.RunValuation(ctx, false); err != nil || status.State != "partial" {
		t.Fatalf("missing period: %+v %v", status, err)
	}
	if ext, _ := st.StockExt(ctx, "600519"); ext[2].TotalMV != nil {
		t.Fatalf("computed without a full set of reports: %+v", ext[2])
	}
	src.failFiles = nil
	if status, err := r.RunValuation(ctx, false); err != nil || status.State != "done" {
		t.Fatalf("after retry: %+v %v", status, err)
	}
	// 已有版本的文件更新失败：照常计算新的交易日（已过披露期的文件 30 天后才重下）
	src.files[2].Hash = "b2"
	later := r.now().Add(31 * 24 * time.Hour)
	r.now = func() time.Time { return later }
	src.failFiles = map[string]bool{"gpcw20231231.zip": true}
	if err := st.SaveStockBars(ctx, "tdx", map[string][]ds.StockBar{"600519": {{Date: "2024-11-04", Close: 13, Mult: 1}}}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveStockExt(ctx, map[string][]ds.StockExt{"600519": {{Date: "2024-11-04", Open: 13, High: 13, Low: 13, Volume: 1}}}); err != nil {
		t.Fatal(err)
	}
	if status, err := r.RunValuation(ctx, false); err != nil || status.State != "partial" {
		t.Fatalf("stale file: %+v %v", status, err)
	}
	if ext, _ := st.StockExt(ctx, "600519"); len(ext) != 4 || ext[3].TotalMV == nil || *ext[3].TotalMV != 1300 {
		t.Fatalf("new day with an older file version: %+v", ext)
	}
}

// 通达信每天重新生成全部财报文件：只有没下过的、披露期内隔 12 小时、已过披露期隔 30 天的才重下。
func TestFinFileDue(t *testing.T) {
	now := time.Date(2026, 12, 10, 20, 0, 0, 0, ds.Shanghai)
	open := ds.FinFile{Name: "gpcw20260930.zip", Period: "2026-09-30", Hash: "new"}
	closed := ds.FinFile{Name: "gpcw20231231.zip", Period: "2023-12-31", Hash: "new"}
	cases := []struct {
		f     ds.FinFile
		known store.FinFileState
		want  bool
	}{
		{open, store.FinFileState{}, true},
		{open, store.FinFileState{Hash: "v2:new", SyncedAt: now.Add(-48 * time.Hour)}, false},
		{open, store.FinFileState{Hash: "v2:old", SyncedAt: now.Add(-2 * time.Hour)}, false},
		{open, store.FinFileState{Hash: "v2:old", SyncedAt: now.Add(-13 * time.Hour)}, true},
		{closed, store.FinFileState{Hash: "v2:old", SyncedAt: now.Add(-10 * 24 * time.Hour)}, false},
		{closed, store.FinFileState{Hash: "v2:old", SyncedAt: now.Add(-31 * 24 * time.Hour)}, true},
		{closed, store.FinFileState{Hash: "new", SyncedAt: now.Add(-time.Hour)}, true}, // 旧版解析入库：重新下载解析一次

	}
	for i, c := range cases {
		if got := finFileDue(c.f, c.known, now); got != c.want {
			t.Fatalf("case %d: got %v want %v", i, got, c.want)
		}
	}
}

// 升级：按旧版解析入库的财报文件（哈希没有版本前缀）各重新下载解析一次，财务指标写入 stock_fundamental。
func TestRunValuationReparsesOldFinFiles(t *testing.T) {
	ctx := context.Background()
	r, st, src := newValuationRunner(t)
	roe := 15.5
	src.reports["gpcw20240930.zip"][0].ROE = &roe
	for _, f := range src.files[1:] {
		if err := st.SaveFinFile(ctx, f, nil, r.now()); err != nil { // 旧版：哈希没有前缀
			t.Fatal(err)
		}
	}
	if status, err := r.RunValuation(ctx, false); err != nil || status.State != "done" {
		t.Fatalf("run: %+v %v", status, err)
	}
	slices.Sort(src.downloads)
	if !slices.Equal(src.downloads, []string{"gpcw20230930.zip", "gpcw20231231.zip", "gpcw20240930.zip"}) {
		t.Fatalf("old files must be re-parsed once: %v", src.downloads)
	}
	rows, err := st.FundamentalsForStock(ctx, "600519")
	if err != nil || len(rows) != 1 || rows[0].ReportDate != "2024-09-30" || rows[0].Published != "2024-10-31" || *rows[0].ROE != 15.5 {
		t.Fatalf("fundamentals from fin files: %+v %v", rows, err)
	}
	src.downloads = nil
	if _, err := r.RunValuation(ctx, false); err != nil || len(src.downloads) != 0 {
		t.Fatalf("second run must not re-download: %v %v", src.downloads, err)
	}
}

// 初始化的估值阶段先下载财报文件，首页要看得到做到第几个；分片续做时接着数，不从 0 开始。
func TestInitValuationShowsFileProgress(t *testing.T) {
	r, st, src := newValuationRunner(t)
	if err := st.UpsertStockList(t.Context(), []ds.Stock{{Code: "600519", Kind: ds.KindStock}, {Code: "000001", Kind: ds.KindStock}}, r.now()); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveStockBars(t.Context(), "tdx", src.bars); err != nil { // 有清单之后再写一次，登记最后日期
		t.Fatal(err)
	}
	in := NewInitializer(r)
	in.logf, in.now = t.Logf, r.now
	in.Start(t.Context(), "测试")
	in.mu.Lock()
	for i := range in.status.Phases {
		if in.status.Phases[i].Key != "valuation" {
			in.status.Phases[i].State = PhaseSkipped
		}
	}
	in.mu.Unlock()
	detail := func() string { return phaseState(in.Status(t.Context()), "valuation").Detail }
	// 上一片已经下好一个
	if err := st.SaveFinFile(t.Context(), ds.FinFile{Name: "gpcw20230930.zip", Period: "2023-09-30", Hash: finParseVersion + "a"}, src.reports["gpcw20230930.zip"], r.now()); err != nil {
		t.Fatal(err)
	}
	// 两个文件同时开始下：第二个等第一个入库后再看说明，顺序才是确定的。
	var seen []string
	var seenMu sync.Mutex
	src.onDownload = func(f ds.FinFile) {
		if f.Name == "gpcw20240930.zip" {
			for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline) && !strings.Contains(detail(), "2 / 3"); {
				time.Sleep(time.Millisecond)
			}
		}
		seenMu.Lock()
		defer seenMu.Unlock()
		seen = append(seen, detail())
	}
	in.step(t.Context())
	if want := []string{"正在下载财报文件 1 / 3", "正在下载财报文件 2 / 3"}; !slices.Equal(seen, want) {
		t.Fatalf("下载时的说明 %v，应为 %v；%+v", seen, want, in.Status(t.Context()))
	}
	if got := phaseState(in.Status(t.Context()), "valuation"); got.State != PhaseDone || strings.Contains(got.Detail, "正在") {
		t.Fatalf("做完后：%+v", got)
	}
}

// 首次初始化第一遍只有最近一段日线时先算这一段的估值（选股的市值、PE 要用）；补上更早的日线之后，
// 这只股票的估值从头重算，结果和一次取全、整体重算的逐行相同。
func TestValuationRecomputesAfterHistoryDeepens(t *testing.T) {
	ctx := context.Background()
	r, st, src := newValuationRunner(t)
	if err := st.UpsertStockList(ctx, []ds.Stock{{Code: "600519", Kind: ds.KindStock}, {Code: "000001", Kind: ds.KindStock}}, r.now()); err != nil {
		t.Fatal(err)
	}
	save := func(from string, bars []ds.StockBar) {
		t.Helper()
		var ext []ds.StockExt
		for _, b := range bars {
			ext = append(ext, ds.StockExt{Date: b.Date, Open: b.Close, High: b.Close, Low: b.Close, Volume: 1})
		}
		if err := st.SaveStockBatchCovering(ctx, map[string]map[string][]ds.StockBar{"tdx": {"600519": bars}}, map[string][]ds.StockExt{"600519": ext},
			map[string]store.BarCover{"600519": {From: from}}); err != nil {
			t.Fatal(err)
		}
	}
	// 第一遍：600519 只取了最近一段，估值先按这一段算
	save("2024-10-30", src.bars["600519"])
	if status, err := r.RunValuation(ctx, false); err != nil || status.State != "done" {
		t.Fatalf("第一遍之后的估值：%+v %v", status, err)
	}
	recent, _ := st.StockExt(ctx, "600519")
	if len(recent) != 3 || recent[0].TotalMV == nil || recent[2].TotalMV == nil {
		t.Fatalf("最近一段应先有市值：%+v", recent)
	}
	// 第二遍：从头补全，多出两根更早的日线；这只股票标成“估值要从头重算”
	save(stockFetchFrom, append([]ds.StockBar{{Date: "2024-10-28", Close: 9, Mult: 1}, {Date: "2024-10-29", Close: 9.5, Mult: 1}}, src.bars["600519"]...))
	if redo, _ := st.ValuationRedoCodes(ctx); len(redo) != 1 || !redo["600519"] {
		t.Fatalf("补上更早日线后应标记重算：%v", redo)
	}
	if status, err := r.RunValuation(ctx, false); err != nil || status.State != "done" {
		t.Fatalf("补全之后：%+v %v", status, err)
	}
	if redo, _ := st.ValuationRedoCodes(ctx); len(redo) != 0 {
		t.Fatalf("重算落库后标记应清掉：%v", redo)
	}
	got, _ := st.StockExt(ctx, "600519")
	if len(got) != 5 {
		t.Fatalf("应有 5 根：%+v", got)
	}
	for _, e := range got {
		if e.TotalMV == nil {
			t.Fatalf("%s 没有市值：补上的更早日线也要算到", e.Date)
		}
	}
	// 判据：和整体从头重算（一次取全的做法）逐行相同
	if status, err := r.RunValuation(ctx, true); err != nil || status.State != "done" {
		t.Fatalf("整体重算：%+v %v", status, err)
	}
	want, _ := st.StockExt(ctx, "600519")
	same := func(a, b *float64) bool { return (a == nil) == (b == nil) && (a == nil || *a == *b) }
	for i := range want {
		if got[i].Date != want[i].Date || !same(got[i].TotalMV, want[i].TotalMV) || !same(got[i].PETTM, want[i].PETTM) || !same(got[i].PB, want[i].PB) || !same(got[i].FloatMV, want[i].FloatMV) {
			t.Fatalf("%s 的估值与整体重算不同：%+v / %+v", want[i].Date, got[i], want[i])
		}
	}
	// 再跑一次：没有要算的
	src.downloads = nil
	if status, err := r.RunValuation(ctx, false); err != nil || status.State != "done" || jobLogContains(status, "需要计算") {
		t.Fatalf("重算之后不该再算：%+v %v", status, err)
	}
}

func TestLateReportRecomputesWithoutNewBars(t *testing.T) {
	r, st, src := newValuationRunner(t)
	ctx := t.Context()
	run := func(full bool) {
		t.Helper()
		if status, err := r.RunValuation(ctx, full); err != nil || status.State != "done" {
			t.Fatalf("%v %v", status, err)
		}
	}
	// 年报漏了一只，11 月日线、市值都已写完，次月才补到。
	file := src.files[2]
	original := src.reports[file.Name]
	src.reports[file.Name] = original[1:]
	run(false)
	src.reports[file.Name] = original
	src.files[2].Hash = "b2"
	now := r.now().AddDate(0, 0, 31)
	r.now = func() time.Time { return now }
	run(false)
	check := func(index int, wantPE, wantPB float64) {
		t.Helper()
		e, err := st.StockExt(ctx, "600519")
		if err != nil || len(e) <= index || e[index].PETTM == nil || *e[index].PETTM != wantPE || e[index].PB == nil || *e[index].PB != wantPB {
			t.Errorf("第 %d 根应为 PE %g PB %g，实际 %+v %v", index, wantPE, wantPB, e, err)
		}
	}
	check(0, 1000.0/40, 1000.0/420)
	check(2, 1200.0/46, 1200.0/500)
	// 同一公告日的数字事后更正，不能回写到更正前。全量重算也要一致。
	src.files[2].Hash = "b3"
	profit := 44.0
	original[0].NetProfitParent = &profit
	now = now.AddDate(0, 0, 31)
	if err := st.SaveStockBars(ctx, "tdx", map[string][]ds.StockBar{"600519": {{Date: now.Format(time.DateOnly), Close: 12, Mult: 1}, {Date: now.AddDate(0, 0, 1).Format(time.DateOnly), Close: 12, Mult: 1}}}); err != nil {
		t.Fatal(err)
	}
	for _, full := range []bool{false, true} {
		run(full)
		check(3, 1200.0/46, 1200.0/500)
		check(4, 1200.0/50, 1200.0/500)
	}
}

func upgradeValuationFixture(t *testing.T, emptyBatch bool) (*Runner, *store.Store, *valSource) {
	t.Helper()
	ctx := t.Context()
	_, st, src := newValuationRunner(t)
	if err := st.SaveShareChanges(ctx, src.shares); err != nil {
		t.Fatal(err)
	}
	for _, f := range src.files[1:] {
		if err := st.SaveFinFile(ctx, f, src.reports[f.Name], time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	phases := freshPhases()
	for i := range phases {
		phases[i].State = PhaseDone
	}
	if err := st.SaveJSON(ctx, SettingInitState, InitStatus{State: InitDone, Phases: phases}); err != nil {
		t.Fatal(err)
	}
	// 模拟升级前已存财报和股本，初始化也已经完成。
	path, marketPath, _ := st.AllPaths()
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	driver := store.AnalyticalEngine
	if driver != "duckdb" {
		driver = "sqlite"
	}
	db, err := sql.Open(driver, marketPath)
	if err != nil {
		t.Fatal(err)
	}
	stmts := []string{"UPDATE stock_daily_ext SET total_mv=1, pb=1", "DELETE FROM valuation_pending", "DELETE FROM analytical_migration WHERE name='valuation_pending_v1'"}
	if emptyBatch {
		// 模拟入队后丢失了日线的股票，队尾只留一只可算的 600519。
		stmts = append(stmts, "DELETE FROM stock_daily_ext WHERE code='000001'", "DELETE FROM stock_bar WHERE code='000001'")
		var values []string
		for i := 1; i <= 20; i++ {
			values = append(values, fmt.Sprintf("('%06d',0,1)", i))
		}
		stmts = append(stmts, "INSERT INTO valuation_pending(code,after_day,revision) VALUES "+strings.Join(values, ","))
	}
	for _, stmt := range stmts {
		if _, err := db.Exec(stmt); err != nil {
			db.Close()
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reopened.Close() })
	r := NewRunner(reopened, nil, market.CN, time.Date(2015, 1, 1, 0, 0, 0, 0, time.UTC))
	return r, reopened, src
}

func TestDailyValuationWaitsForMissingPeriods(t *testing.T) {
	ctx := t.Context()
	r, st, src := newValuationRunner(t)
	if err := st.SaveShareChanges(ctx, src.shares); err != nil {
		t.Fatal(err)
	}
	src.failFiles = map[string]bool{"gpcw20230930.zip": true}
	r.valuationAfterSync(ctx)
	if rows, err := st.StockExt(ctx, "600519"); err != nil || len(rows) != 3 || rows[2].TotalMV != nil || rows[2].PETTM != nil {
		t.Fatalf("财报未齐时不能预写首次估值 %+v %v", rows, err)
	}
	src.failFiles = nil
	r.valuationAfterSync(ctx)
	if rows, err := st.StockExt(ctx, "600519"); err != nil || len(rows) != 3 || rows[2].PETTM == nil || *rows[2].PETTM != 1200.0/46 {
		t.Fatalf("补齐财报后应按完整 TTM 计算 %+v %v", rows, err)
	}
}

func TestUpgradeValuationEmptyFirstBatch(t *testing.T) {
	ctx := t.Context()
	r, st, _ := upgradeValuationFixture(t, true)
	const today = "2024-11-04"
	s := NewScheduler(r, nil)
	s.now = func() time.Time { return at(today, "18:00") }
	if err := st.SetSettings(ctx, map[string]string{SettingScheduleDone: today, settingStocksSuccess: today}); err != nil {
		t.Fatal(err)
	}
	s.tickValuationHistory(ctx, today)
	if job := r.Current(); job == nil || job.Done != 21 || job.State != "done" {
		t.Fatalf("一片内应越过前 20 只空结果，处理第 21 只：%+v", job)
	}
	if pending, err := st.ValuationHistoryTargets(ctx); err != nil || len(pending) != 0 {
		t.Fatalf("空结果也应出队：%+v %v", pending, err)
	}
	if rows, err := st.StockExt(ctx, "600519"); err != nil || len(rows) != 3 || rows[2].PETTM == nil || *rows[2].PETTM != 1200.0/46 {
		t.Fatalf("第 21 只估值未订正：%+v %v", rows, err)
	}
}

func TestUpgradeValuationYieldsAfterBatch(t *testing.T) {
	ctx := t.Context()
	r, st, _ := upgradeValuationFixture(t, true)
	targets, err := st.ValuationHistoryTargets(ctx)
	if err != nil || len(targets) != 21 {
		t.Fatalf("targets=%+v %v", targets, err)
	}
	jobCtx, id, err := r.begin(ctx, valuationHistoryJob)
	if err != nil {
		t.Fatal(err)
	}
	defer r.finish(id, "done", "")
	if _, _, err := r.begin(ctx, "sync"); !errors.Is(err, ErrBusy) {
		t.Fatalf("同步应先请求让路：%v", err)
	}
	var res valuationResult
	if err := r.computeValuation(jobCtx, jobCtx, targets, valuationOpts{full: true, history: true}, true, &res); err != nil {
		t.Fatal(err)
	}
	if left, err := st.ValuationHistoryTargets(ctx); err != nil || len(left) != 1 || left[0].Code != "600519" {
		t.Fatalf("应只提交第一批，保留第 21 只：%v %v", left, err)
	}
}

func TestUpgradeValuationAfterRetries(t *testing.T) {
	ctx := t.Context()
	r, st, src := upgradeValuationFixture(t, false)
	if in := NewInitializer(r); in.Status(ctx).State != InitDone || in.Filling(ctx, "valuation") {
		t.Fatal("升级不能重开初始化")
	}
	const today = "2024-11-04"
	now := at(today, "18:00")
	s := NewScheduler(r, nil)
	s.now = func() time.Time { return now }
	r.SetStocks([]ds.StockSource{src}, 1)
	if err := st.SaveStockBars(ctx, "tdx", map[string][]ds.StockBar{"600519": {{Date: today, Close: 13, Mult: 1}}}); err != nil {
		t.Fatal(err)
	}
	r.valuationAfterSync(ctx)
	if rows, err := st.StockExt(ctx, "600519"); err != nil || len(rows) != 4 || rows[3].PETTM == nil || *rows[3].PETTM != 1300.0/46 {
		t.Fatalf("日常增量未更新 %+v %v", rows, err)
	}
	if err := st.SetSettings(ctx, map[string]string{settingFullStocksDue: now.Format(time.RFC3339Nano), settingFullStocksDate: today,
		settingFullStocksDone: today, settingStocksSuccess: today, settingMaintenanceDone: today, SettingFirstBackfill: "off"}); err != nil {
		t.Fatal(err)
	}
	check := func(wantPending bool) {
		t.Helper()
		s.tickStocks(ctx)
		if pending, err := st.ValuationHistoryTargets(ctx); err != nil || (len(pending) > 0) != wantPending {
			t.Fatalf("pending=%v, want %v: %v", pending, wantPending, err)
		}
	}
	check(true) // 极速同步的核心重试还没结束
	if rows, err := st.StockExt(ctx, "000001"); err != nil || len(rows) != 2 || rows[0].PB == nil || *rows[0].PB != 1 || rows[1].PB == nil || *rows[1].PB != 1 {
		t.Fatalf("没有新日线时应保留已提交的整段估值 %+v %v", rows, err)
	}
	if err := st.SetSettings(ctx, map[string]string{SettingScheduleDone: today, settingCoreRetryDue: now.Add(time.Minute).Format(time.RFC3339Nano)}); err != nil {
		t.Fatal(err)
	}
	check(true) // 仍有后台核心重试
	if err := st.SetSetting(ctx, settingCoreRetryDue, ""); err != nil {
		t.Fatal(err)
	}
	_, id, err := r.begin(ctx, "sync")
	if err != nil {
		t.Fatal(err)
	}
	check(true)
	r.finish(id, "done", "")
	check(false)
	rows, err := st.StockExt(ctx, "000001")
	if err != nil || len(rows) != 2 || rows[0].PB == nil || *rows[0].PB != 100.0/90 || rows[1].PB == nil || *rows[1].PB != 100.0/80 {
		t.Fatalf("老值和最新日应一起订正 %+v %v", rows, err)
	}
}

// 财报文件同时下 finFileConc 个，不多也不少；入库的结果和一个一个下时一样。
func TestFinFilesDownloadInParallel(t *testing.T) {
	r, st, src := newValuationRunner(t)
	f := func(v float64) *float64 { return &v }
	src.files, src.reports = nil, map[string][]ds.FinReport{}
	for _, y := range []string{"2021", "2022", "2023"} {
		for _, q := range []string{"03-31", "06-30", "09-30", "12-31"} {
			name := "gpcw" + y + strings.ReplaceAll(q, "-", "") + ".zip"
			src.files = append(src.files, ds.FinFile{Name: name, Period: y + "-" + q, Hash: "h"})
			src.reports[name] = []ds.FinReport{{Code: "600519", Period: y + "-" + q, Published: y + "-12-31", NetProfitParent: f(1), EquityParent: f(1)}}
		}
	}
	var mu sync.Mutex
	inflight, peak := 0, 0
	full := make(chan struct{})
	src.onDownload = func(ds.FinFile) {
		mu.Lock()
		inflight++
		peak = max(peak, inflight)
		if inflight == finFileConc {
			select {
			case <-full:
			default:
				close(full)
			}
		}
		mu.Unlock()
		select { // 等到同时在下的够数；一个一个下的话永远等不到
		case <-full:
		case <-time.After(2 * time.Second):
		}
		mu.Lock()
		inflight--
		mu.Unlock()
	}
	var res valuationResult
	ok, err := r.syncFinFiles(t.Context(), t.Context(), src, &res)
	if err != nil || !ok || res.files != len(src.files) || res.filesFailed != 0 {
		t.Fatalf("ok=%v err=%v res=%+v", ok, err, res)
	}
	select {
	case <-full:
	default:
		t.Fatalf("同时在下的最多 %d 个，应为 %d 个", peak, finFileConc)
	}
	if peak != finFileConc {
		t.Fatalf("同时在下的最多 %d 个，上限是 %d 个", peak, finFileConc)
	}
	known, err := st.FinFiles(t.Context())
	if err != nil || len(known) != len(src.files) {
		t.Fatalf("入库 %d 个文件，应为 %d 个：%v", len(known), len(src.files), err)
	}
}

// #280 复审：分片到时（或让路）的那一刻，已经下好、解析好的文件都要入库，不能丢掉让下一片整个重下。
// 三个文件同时在下，都等到分片结束之后才返回成功。
func TestFinFilesFinishedDownloadsSurviveSliceEnd(t *testing.T) {
	r, st, src := newValuationRunner(t)
	ctx, cancel := context.WithCancel(t.Context())
	var mu sync.Mutex
	inflight := 0
	all := make(chan struct{})
	src.onDownload = func(ds.FinFile) {
		mu.Lock()
		inflight++
		if inflight == 3 {
			cancel() // 三个都在下的时候分片到时
			close(all)
		}
		mu.Unlock()
		<-all
	}
	var res valuationResult
	ok, err := r.syncFinFiles(ctx, t.Context(), src, &res)
	if err != nil || ok || res.files != 3 || res.filesFailed != 0 {
		t.Fatalf("分片到时：ok=%v err=%v res=%+v，三个下好的都应入库", ok, err, res)
	}
	if known, _ := st.FinFiles(t.Context()); len(known) != 3 {
		t.Fatalf("入库 %d 个，应为 3 个：%+v", len(known), known)
	}
	// 下一片：一个都不用再下
	src.onDownload, src.downloads = nil, nil
	res = valuationResult{}
	if ok, err := r.syncFinFiles(t.Context(), t.Context(), src, &res); err != nil || !ok || res.files != 0 || len(src.downloads) != 0 {
		t.Fatalf("下一片不该重下：ok=%v err=%v res=%+v %v", ok, err, res, src.downloads)
	}
}

// 分片到时打断的下载（还没下完的）不算失败，下一片只下剩下的。
func TestFinFilesInterruptedDownloadIsNotAFailure(t *testing.T) {
	r, st, src := newValuationRunner(t)
	ctx, cancel := context.WithCancel(t.Context())
	src.waitCtx = map[string]bool{"gpcw20231231.zip": true} // 这一个一直没下完
	var started atomic.Int32
	src.onDownload = func(ds.FinFile) {
		if started.Add(1) == 3 { // 三个都开始了再打断：否则第三个可能还没派出去
			cancel()
		}
	}
	var res valuationResult
	ok, err := r.syncFinFiles(ctx, t.Context(), src, &res)
	if err != nil || ok || res.filesFailed != 0 || res.files != 2 {
		t.Fatalf("ok=%v err=%v res=%+v", ok, err, res)
	}
	if known, _ := st.FinFiles(t.Context()); len(known) != 2 || known["gpcw20231231.zip"].Hash != "" {
		t.Fatalf("入库：%+v", known)
	}
	src.onDownload, src.waitCtx, src.downloads = nil, nil, nil
	res = valuationResult{}
	if ok, err := r.syncFinFiles(t.Context(), t.Context(), src, &res); err != nil || !ok || res.files != 1 || !slices.Equal(src.downloads, []string{"gpcw20231231.zip"}) {
		t.Fatalf("续做：ok=%v err=%v res=%+v %v", ok, err, res, src.downloads)
	}
}

// #280 复审：服务器回 403 / 429 时，停掉同时在下的其余文件，半小时内不再请求；过后照常续做。
func TestFinFilesBackOffWhenServerRefuses(t *testing.T) {
	for _, status := range []int{403, 429} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			r, st, src := newValuationRunner(t)
			now := r.now()
			r.now = func() time.Time { return now }
			src.httpErr = map[string]int{"gpcw20230930.zip": status}
			src.waitCtx = map[string]bool{"gpcw20231231.zip": true, "gpcw20240930.zip": true} // 被停掉之前一直在下
			var res valuationResult
			ok, err := r.syncFinFiles(t.Context(), t.Context(), src, &res)
			if err != nil || ok || res.files != 0 || res.filesFailed != 1 {
				t.Fatalf("被拒绝：ok=%v err=%v res=%+v（被停掉的另外两个不算失败）", ok, err, res)
			}
			// 冷却期内：一个请求也不发（清单也不取）
			src.downloads, src.httpErr, src.waitCtx = nil, nil, nil
			src.listErr = errors.New("冷却期内不该取清单")
			res = valuationResult{}
			if ok, err := r.syncFinFiles(t.Context(), t.Context(), src, &res); err != nil || ok || len(src.downloads) != 0 || res.filesFailed != 1 {
				t.Fatalf("冷却期内：ok=%v err=%v res=%+v %v", ok, err, res, src.downloads)
			}
			// 冷却期内估值阶段是“部分完成”，不做首次计算
			if status, err := r.RunValuation(t.Context(), false); err != nil || status.State != "partial" {
				t.Fatalf("冷却期内的估值任务：%+v %v", status, err)
			}
			if ext, _ := st.StockExt(t.Context(), "600519"); slices.ContainsFunc(ext, func(e ds.StockExt) bool { return e.TotalMV != nil }) {
				t.Fatalf("财报没下齐时不该算估值：%+v", ext)
			}
			// 半小时之后照常
			now = now.Add(finBlockCooldown + time.Minute)
			src.listErr = nil
			res = valuationResult{}
			if ok, err := r.syncFinFiles(t.Context(), t.Context(), src, &res); err != nil || !ok || res.files != 3 {
				t.Fatalf("冷却之后：ok=%v err=%v res=%+v", ok, err, res)
			}
		})
	}
}

// #280 复审：整片一个文件也没下完时不算“稍后继续”（那样不累计次数、每 15 秒从头再来），按部分完成退避重试。
func TestInitValuationStalledSliceBacksOff(t *testing.T) {
	r, st, src := newValuationRunner(t)
	if err := st.UpsertStockList(t.Context(), []ds.Stock{{Code: "600519", Kind: ds.KindStock}, {Code: "000001", Kind: ds.KindStock}}, r.now()); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveStockBars(t.Context(), "tdx", src.bars); err != nil {
		t.Fatal(err)
	}
	src.waitCtx = map[string]bool{"gpcw20230930.zip": true, "gpcw20231231.zip": true, "gpcw20240930.zip": true}
	res := r.initValuation(t.Context(), 200*time.Millisecond, nil)
	if res.more || res.state != "partial" || res.progress || !strings.Contains(res.detail, "没有进展") {
		t.Fatalf("没有进展的一片：%+v", res)
	}
	// 有进展的一片照旧是“稍后继续”
	src.mu.Lock()
	src.waitCtx = map[string]bool{"gpcw20240930.zip": true}
	src.mu.Unlock()
	if res := r.initValuation(t.Context(), 300*time.Millisecond, nil); !res.more || res.state != "done" || !res.progress {
		t.Fatalf("下完两个的一片：%+v", res)
	}
}

// valuationOnlyInit 建一个只剩估值阶段要做的初始化（其余阶段标成跳过）。
func valuationOnlyInit(t *testing.T) (*Initializer, *Runner, *store.Store, *valSource, *time.Time) {
	t.Helper()
	r, st, src := newValuationRunner(t)
	if err := st.UpsertStockList(t.Context(), []ds.Stock{{Code: "600519", Kind: ds.KindStock}, {Code: "000001", Kind: ds.KindStock}}, r.now()); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveStockBars(t.Context(), "tdx", src.bars); err != nil {
		t.Fatal(err)
	}
	now := r.now()
	r.now = func() time.Time { return now }
	in := NewInitializer(r)
	in.logf, in.now = t.Logf, r.now
	in.Start(t.Context(), "测试")
	in.mu.Lock()
	for i := range in.status.Phases {
		if in.status.Phases[i].Key != "valuation" {
			in.status.Phases[i].State = PhaseSkipped
		}
	}
	in.mu.Unlock()
	return in, r, st, src, &now
}

// #280 复审：被拒绝的那一次算一次失败；之后还在冷却期、一个请求也没发的推进不计次数，等到冷却结束再试。
func TestInitValuationCooldownCountsOnlyRealRefusals(t *testing.T) {
	in, _, _, src, now := valuationOnlyInit(t)
	start := *now
	src.httpErr = map[string]int{"gpcw20230930.zip": 403, "gpcw20231231.zip": 403, "gpcw20240930.zip": 403}
	in.step(t.Context())
	phase := phaseState(in.Status(t.Context()), "valuation")
	if phase.State != PhasePartial || phase.Attempts != 1 || !strings.Contains(phase.Detail, "拒绝了请求（HTTP 403）") {
		t.Fatalf("真被拒绝的一次要计次：%+v", phase)
	}
	// 冷却期内到了退避时间：不发请求，不计次数，下次重试时间改成冷却结束
	downloads := len(src.downloads)
	*now = start.Add(2 * time.Minute)
	in.step(t.Context())
	phase = phaseState(in.Status(t.Context()), "valuation")
	if want := start.Add(finBlockCooldown).UTC().Format(time.RFC3339); phase.Attempts != 1 || phase.RetryAt != want || len(src.downloads) != downloads {
		t.Fatalf("冷却期内：%+v（应在 %s 再试），下载 %d → %d", phase, want, downloads, len(src.downloads))
	}
	// 冷却结束：照常做完
	*now = start.Add(finBlockCooldown + time.Minute)
	src.mu.Lock()
	src.httpErr = nil
	src.mu.Unlock()
	in.step(t.Context())
	if phase := phaseState(in.Status(t.Context()), "valuation"); phase.State != PhaseDone {
		t.Fatalf("冷却之后：%+v", phase)
	}
}

// #280 复审：服务器一直拒绝时，连续被拒到上限就停下、写明原因，初始化照常结束；不能每半小时试一次、永远不完。
func TestInitValuationStopsAfterRepeatedRefusals(t *testing.T) {
	in, _, _, src, now := valuationOnlyInit(t)
	src.httpErr = map[string]int{"gpcw20230930.zip": 429, "gpcw20231231.zip": 429, "gpcw20240930.zip": 429}
	real := 0
	for range 200 {
		before := len(src.downloads)
		in.step(t.Context())
		if len(src.downloads) > before {
			real++
		}
		st := in.Status(t.Context())
		if st.State == InitDone {
			break
		}
		*now = now.Add(5 * time.Minute)
	}
	st := in.Status(t.Context())
	phase := phaseState(st, "valuation")
	if st.State != InitDone || phase.State != PhaseFailed || !strings.Contains(phase.Detail, "拒绝了请求（HTTP 429）") {
		t.Fatalf("连续被拒后应停下并写明原因、初始化结束：%s %+v", st.State, phase)
	}
	if real != initMaxAttempts {
		t.Fatalf("真正发出请求的轮数 %d，应为 %d（每个冷却期一次）", real, initMaxAttempts)
	}
}

// #280 复审：清单被拒绝也要冷却，并且不能拿不齐的财报做首次估值。
func TestFinFileListRefusedCoolsDownAndBlocksFirstCompute(t *testing.T) {
	ctx := t.Context()
	r, st, src := newValuationRunner(t)
	now := r.now()
	r.now = func() time.Time { return now }
	// 上一片只下好了三个里的一个
	if err := st.SaveFinFile(ctx, ds.FinFile{Name: "gpcw20230930.zip", Period: "2023-09-30", Hash: finParseVersion + "a"}, src.reports["gpcw20230930.zip"], now); err != nil {
		t.Fatal(err)
	}
	src.listErr = fmt.Errorf("tdxfin 文件清单：%w", &ds.HTTPError{Status: 403})
	status, err := r.RunValuation(ctx, false)
	if err != nil || status.State != "partial" || !jobLogContains(status, "财报文件清单：服务器拒绝了请求（HTTP 403）") {
		t.Fatalf("清单被拒：%+v %v", status, err)
	}
	if ext, _ := st.StockExt(ctx, "600519"); slices.ContainsFunc(ext, func(e ds.StockExt) bool { return e.TotalMV != nil }) {
		t.Fatalf("财报只有三分之一时不该做首次估值：%+v", ext)
	}
	if until, _ := r.finBlocked(); !until.Equal(now.Add(finBlockCooldown)) {
		t.Fatalf("清单被拒也要冷却：%v", until)
	}
	// 清单只是暂时取不到（不是被拒）、本地财报又没下齐过：同样不做首次估值
	now = now.Add(finBlockCooldown + time.Minute)
	src.listErr = errors.New("timeout")
	if status, err := r.RunValuation(ctx, false); err != nil || status.State != "partial" {
		t.Fatalf("清单超时：%+v %v", status, err)
	}
	if ext, _ := st.StockExt(ctx, "600519"); slices.ContainsFunc(ext, func(e ds.StockExt) bool { return e.TotalMV != nil }) {
		t.Fatalf("财报没下齐过、清单又取不到时不该做首次估值：%+v", ext)
	}
	// 清单恢复，下齐并算完；之后清单再取不到，沿用本地财报照常算新的一天
	src.listErr = nil
	if status, err := r.RunValuation(ctx, false); err != nil || status.State != "done" {
		t.Fatalf("恢复之后：%+v %v", status, err)
	}
	src.listErr = errors.New("timeout")
	if err := st.SaveStockBars(ctx, "tdx", map[string][]ds.StockBar{"600519": {{Date: "2024-11-04", Close: 13, Mult: 1}}}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveStockExt(ctx, map[string][]ds.StockExt{"600519": {{Date: "2024-11-04", Open: 13, High: 13, Low: 13, Volume: 1}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.RunValuation(ctx, false); err != nil {
		t.Fatal(err)
	}
	if ext, _ := st.StockExt(ctx, "600519"); len(ext) != 4 || ext[3].TotalMV == nil {
		t.Fatalf("下齐过之后清单取不到，新的一天照常算：%+v", ext)
	}
}

// #280 复审：主动让路（一键修复要任务槽）提前结束的一片不算“没有进展”。
func TestInitValuationYieldIsNotAStall(t *testing.T) {
	_, r, _, src, _ := valuationOnlyInit(t)
	src.waitCtx = map[string]bool{"gpcw20230930.zip": true, "gpcw20231231.zip": true, "gpcw20240930.zip": true}
	yield := make(chan struct{}, 1)
	var once sync.Once
	src.onDownload = func(ds.FinFile) { once.Do(func() { yield <- struct{}{} }) }
	res := r.initValuation(t.Context(), time.Minute, yield)
	if !res.more || res.state != "done" {
		t.Fatalf("让路的一片应是“稍后继续”：%+v", res)
	}
}

// 首次初始化取全市场日线时，后台先把财报文件下好：不动当前任务的进度；估值阶段到了不再重下。
func TestFinFilesPrefetchDuringStocksPhase(t *testing.T) {
	in, r, st, src, _ := valuationOnlyInit(t)
	in.mu.Lock()
	for i := range in.status.Phases {
		if in.status.Phases[i].Key == "stocks" {
			in.status.Phases[i].State = PhasePending
		}
	}
	in.mu.Unlock()
	// 日线阶段：等到后台把三个财报文件都下好再结束；期间任务自己的进度不能被预取改掉
	var progress []int
	in.run = func(ctx context.Context, key string) phaseResult {
		if key != "stocks" {
			return in.runPhase(ctx, key)
		}
		r.update(func(s *Status) { s.Phase, s.Total, s.Done, s.Current = "stocks", 7800, 1234, "stocks" })
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(2 * time.Millisecond) {
			known, _ := st.FinFiles(ctx)
			cur := r.Current()
			progress = append(progress, cur.Total, cur.Done)
			if len(known) == 3 {
				break
			}
		}
		return phaseResult{state: "done", detail: "stocks ok"}
	}
	in.step(t.Context())
	if known, _ := st.FinFiles(t.Context()); len(known) != 3 {
		t.Fatalf("日线阶段结束时财报应已在后台下好：%d 个", len(known))
	}
	for i := 0; i+1 < len(progress); i += 2 {
		if progress[i] != 7800 || progress[i+1] != 1234 {
			t.Fatalf("预取改动了日线任务的进度：%d / %d", progress[i+1], progress[i])
		}
	}
	// 估值阶段：财报不再下，直接算完
	downloads := len(src.downloads)
	for range 3 {
		in.step(t.Context())
	}
	if phase := phaseState(in.Status(t.Context()), "valuation"); phase.State != PhaseDone || len(src.downloads) != downloads {
		t.Fatalf("估值阶段不该重下财报：%+v，下载 %d → %d", phase, downloads, len(src.downloads))
	}
}
