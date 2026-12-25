package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/store/storetest"
	"market-thermometer/internal/valuation"
)

func vf(v float64) *float64 { return &v }

// 估值只写扩展行的四列：不动开高低与成交，空值写成 NULL（转亏后 PE 清空）；没有扩展行的日子插入只有估值的行，
// 读取时高价为 0（按“没有 OHLC”处理）。
func TestValuationStoreRoundTrip(t *testing.T) {
	ctx := context.Background()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "t.db"), Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	bars := map[string][]ds.StockBar{
		"600519": {{Date: "2024-04-02", Close: 10, Mult: 1}, {Date: "2024-04-03", Close: 11, Mult: 1}, {Date: "2024-04-08", Close: 12, Mult: 1}},
		"510300": {{Date: "2024-04-03", Close: 4, Mult: 1}},
	}
	if err := st.SaveStockBars(ctx, "tdx", bars); err != nil {
		t.Fatal(err)
	}
	ext := map[string][]ds.StockExt{"600519": {
		{Date: "2024-04-02", Open: 9, High: 10.5, Low: 8.8, Volume: 100, Amount: 1000},
		{Date: "2024-04-03", Open: 10, High: 11.5, Low: 9.9, Volume: 200, Amount: 2000, PETTM: vf(99)},
	}}
	if err := st.SaveStockExt(ctx, ext); err != nil {
		t.Fatal(err)
	}

	shares := map[string][]ds.ShareChange{"600519": {{Date: "2001-08-27", Total: 100, Float: 80}, {Date: "2015-07-17", Bonus: 0.1}}}
	if err := st.SaveShareChanges(ctx, shares); err != nil {
		t.Fatal(err)
	}
	// 再存一次整体替换（不重复、不残留）
	shares["600519"] = append(shares["600519"], ds.ShareChange{Date: "2015-07-20", Total: 110, Float: 88})
	if err := st.SaveShareChanges(ctx, shares); err != nil {
		t.Fatal(err)
	}
	f := ds.FinFile{Name: "gpcw20231231.zip", Period: "2023-12-31", Hash: "abc"}
	reports := []ds.FinReport{{Code: "600519", Period: "2023-12-31", Published: "2024-04-03", NetProfitParent: vf(5), EquityParent: vf(100)}}
	if err := st.SaveFinFile(ctx, f, reports, time.Now()); err != nil {
		t.Fatal(err)
	}
	if files, err := st.FinFiles(ctx); err != nil || files[f.Name].Hash != "abc" || time.Since(files[f.Name].SyncedAt) > time.Minute {
		t.Fatalf("fin files: %v %v", files, err)
	}
	if codes, err := st.ShareCodes(ctx); err != nil || !codes["600519"] || len(codes) != 1 {
		t.Fatalf("share codes: %v %v", codes, err)
	}

	targets, err := st.ValuationTargets(ctx, "2024-01-01")
	if err != nil || len(targets) != 1 || targets[0].Code != "600519" || targets[0].LastBar != 20240408 || targets[0].LastVal != 0 {
		t.Fatalf("targets (stocks only): %+v %v", targets, err)
	}
	in, err := st.LoadValuationInputs(ctx, []string{"600519"}, map[string]int{"600519": 20240403})
	if err != nil {
		t.Fatal(err)
	}
	if len(in.Bars["600519"]) != 2 || len(in.Shares["600519"]) != 3 || in.Shares["600519"][1].Bonus != 0.1 || len(in.Reports["600519"]) != 1 {
		t.Fatalf("inputs: %+v", in)
	}
	rows := valuation.Compute(in.Bars["600519"], in.Shares["600519"], in.Reports["600519"])
	n, err := st.SaveValuation(ctx, map[string][]valuation.Row{"600519": rows})
	if err != nil || n != 2 { // 04-03 更新、04-08 没有扩展行则插入
		t.Fatalf("saved %d %v", n, err)
	}
	got, err := st.StockExt(ctx, "600519")
	if err != nil || len(got) != 3 {
		t.Fatalf("ext: %+v %v", got, err)
	}
	if v := got[2]; v.Open != 0 || v.High != 0 || v.Volume != 0 || v.TotalMV == nil || *v.TotalMV != 1320 || v.PETTM == nil || *v.PETTM != 264 || *v.PB != 13.2 {
		t.Fatalf("valuation-only row: %+v", v)
	}
	e := got[1]
	// 04-03 是公告日当天，年报还不可用：PE、PB 为空（原来的 99 被清掉），市值 = 11 × 110
	if e.PETTM != nil || e.PB != nil || e.TotalMV == nil || *e.TotalMV != 1210 || *e.FloatMV != 968 || e.Open != 10 || e.Volume != 200 {
		t.Fatalf("04-03: %+v", e)
	}
	if got[0].TotalMV != nil || got[0].Open != 9 {
		t.Fatalf("04-02 untouched: %+v", got[0])
	}
	cov, err := st.ValuationCoverageAt(ctx, "2024-04-03")
	if err != nil || cov.Stocks != 1 || cov.MV != 1 || cov.PB != 0 || cov.Latest != "2024-04-08" || cov.FinCodes != 1 || cov.FinLatest != "2023-12-31" || cov.ShareCodes != 1 {
		t.Fatalf("coverage: %+v %v", cov, err)
	}
	if targets, _ := st.ValuationTargets(ctx, "2024-01-01"); targets[0].LastVal != 20240408 {
		t.Fatalf("progress: %+v", targets)
	}
	// 数据源撤掉的记录在下次保存时删除（upsert 后删旧行，不在同一事务里删后重插同一主键）
	if err := st.SaveShareChanges(ctx, map[string][]ds.ShareChange{"600519": {{Date: "2001-08-27", Total: 100, Float: 80}}}); err != nil {
		t.Fatal(err)
	}
	if in, err := st.LoadValuationInputs(ctx, []string{"600519"}, map[string]int{"600519": 20240403}); err != nil || len(in.Shares["600519"]) != 1 {
		t.Fatalf("stale shares: %+v %v", in, err)
	}
}

// 财报文件里的财务指标写入 stock_fundamental（来源 tdx）：东财已有的报告期不覆盖；东财后到时覆盖通达信的；
// 公告日缺失时用法定披露截止日。
func TestSaveFinFileWritesFundamentals(t *testing.T) {
	ctx := context.Background()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "t.db"), Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	em := vf(20)
	if err := st.SaveFundamentals(ctx, []ds.Fundamental{{Code: "000001", ReportDate: "2023-12-31", Published: "2024-03-15", ROE: em, DivYieldTTM: vf(5)}}, now); err != nil {
		t.Fatal(err)
	}
	f := ds.FinFile{Name: "gpcw20231231.zip", Period: "2023-12-31", Hash: "v2:x"}
	reports := []ds.FinReport{
		{Code: "600519", Period: "2023-12-31", Published: "2024-04-03", NetProfitParent: vf(1), ROE: vf(34.19), ProfitYoY: vf(19.16), RevenueYoY: vf(18.04), DebtRatio: vf(17.98)},
		{Code: "000001", Period: "2023-12-31", Published: "2024-03-15", NetProfitParent: vf(1), ROE: vf(11.38), DebtRatio: vf(91.3)},
		{Code: "300001", Period: "2023-12-31", NetProfitParent: vf(1), ROE: vf(5)}, // 没有公告日：按 2024-04-30
		{Code: "300002", Period: "2023-12-31", NetProfitParent: vf(1)},             // 没有财务指标：不写
	}
	if err := st.SaveFinFile(ctx, f, reports, now); err != nil {
		t.Fatal(err)
	}
	get := func(code string) []ds.Fundamental {
		rows, err := st.FundamentalsForStock(ctx, code)
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}
	if mt := get("600519"); len(mt) != 1 || mt[0].Published != "2024-04-03" || *mt[0].ROE != 34.19 || *mt[0].ProfitYoY != 19.16 || *mt[0].RevenueYoY != 18.04 || *mt[0].DebtRatio != 17.98 || mt[0].DivYieldTTM != nil {
		t.Fatalf("600519: %+v", mt)
	}
	if pa := get("000001"); len(pa) != 1 || *pa[0].ROE != 20 || *pa[0].DivYieldTTM != 5 || pa[0].DebtRatio != nil {
		t.Fatalf("eastmoney row must win: %+v", pa)
	}
	if x := get("300001"); len(x) != 1 || x[0].Published != "2024-04-30" {
		t.Fatalf("deadline fallback: %+v", x)
	}
	if x := get("300002"); len(x) != 0 {
		t.Fatalf("no ratios, no row: %+v", x)
	}
	// 点时：公告日当天不可用
	if at, _ := st.fundamentalsAt(ctx, "2024-04-03"); at["600519"].ROE != nil {
		t.Fatalf("not yet published: %+v", at["600519"])
	}
	if at, _ := st.fundamentalsAt(ctx, "2024-04-04"); at["600519"].ROE == nil {
		t.Fatal("published the day before")
	}
	// 东财后到：覆盖通达信的行，之后通达信文件更新不再改它
	if err := st.SaveFundamentals(ctx, []ds.Fundamental{{Code: "600519", ReportDate: "2023-12-31", Published: "2024-04-03", ROE: vf(34.2)}}, now); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveFinFile(ctx, f, reports, now); err != nil {
		t.Fatal(err)
	}
	if mt := get("600519"); *mt[0].ROE != 34.2 {
		t.Fatalf("eastmoney overwrite must stick: %+v", mt)
	}
	cov, err := st.FreshFundamentalCoverage(ctx, "2023-12-31")
	if err != nil || cov.Covered != 3 || cov.First != "2023-12-31" {
		t.Fatalf("coverage: %+v %v", cov, err)
	}
}

func TestValuationPendingSurvivesRestartAndStaleBatch(t *testing.T) {
	ctx := t.Context()
	name := filepath.Join(t.TempDir(), "pending.db")
	open := func() *Store {
		s, err := storetest.Open(t, name, Open)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	st := open()
	const c = "600000"
	if err := st.SaveStockBars(ctx, "tdx", map[string][]ds.StockBar{c: {{Date: "2025-05-01", Close: 10, Mult: 1}}}); err != nil {
		t.Fatal(err)
	}
	save := func(published string, profit float64) {
		t.Helper()
		f := ds.FinFile{Name: "annual", Period: "2024-12-31"}
		if err := st.SaveFinFile(ctx, f, []ds.FinReport{{Code: c, Period: f.Period, Published: published, NetProfitParent: vf(profit)}}, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	progress := func() ValuationTarget {
		v, err := st.ValuationTargets(ctx, "2015-01-01")
		if err != nil || len(v) != 1 {
			t.Fatalf("%v %v", v, err)
		}
		return v[0]
	}
	save("2025-03-01", 10)
	first := progress()
	st.Close()
	st = open()
	defer st.Close()
	save("2025-03-01", 10)
	if v := progress(); v.Revision == 0 || v.Revision != first.Revision || v.DirtyAfter != 20250301 {
		t.Fatalf("重启或重复文件改变进度 %+v", v)
	}
	save("2025-04-01", 11)
	next := progress()
	if next.DirtyAfter != 20250301 || next.Revision == first.Revision {
		t.Fatalf("未保留最早日期 %+v", next)
	}
	write := func(version int64) {
		if _, err := st.SaveComputedValuation(ctx, map[string][]valuation.Row{c: {{D: 20250501, TotalMV: vf(100)}}}, map[string]int64{c: version}); err != nil {
			t.Fatal(err)
		}
	}
	write(first.Revision)
	if progress().Revision != next.Revision {
		t.Fatal("旧批次误删新任务")
	}
	write(next.Revision)
	if progress().Revision != 0 {
		t.Fatal("已写入，仍重复计算")
	}
}

func TestPendingValuationBlocksRank(t *testing.T) {
	ctx := t.Context()
	st := openOHLCStore(t)
	day := "2025-05-06"
	if err := st.SaveStockBars(ctx, "tdx", map[string][]ds.StockBar{"600000": {{Date: day, Close: 10, Mult: 1}}}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveShareChanges(ctx, map[string][]ds.ShareChange{"600000": {{Date: "2020-01-02", Total: 100}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.duck.Exec("INSERT INTO valuation_pending(code,after_day,revision) VALUES ('600000',0,1)"); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveFactorRanks(ctx, day, map[string]float64{"600000": 55}); err != nil {
		t.Fatal(err)
	}
	if n, err := st.BuildFactorRanks(ctx, day); n != 0 || err == nil {
		t.Errorf("历史重算中仍生成排名 %d %v", n, err)
	}
	date, _ := time.Parse(time.DateOnly, day)
	if rank, err := st.StockFactorRank(ctx, "600000", date); err != nil || rank != nil {
		t.Fatalf("历史重算中仍读出旧排名 %v %v", rank, err)
	}
}
