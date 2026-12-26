package store

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
)

func TestThreeDBSplitStorageAndParquet(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "mt.db")
	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	metaP, duckP, tickP := st.AllPaths()
	if filepath.Base(metaP) != "mt.db" || filepath.Base(duckP) != "market.duckdb" || filepath.Base(tickP) != "tick.duckdb" {
		t.Fatalf("unexpected paths: %s, %s, %s", metaP, duckP, tickP)
	}

	now := time.Date(2026, 11, 30, 15, 0, 0, 0, time.UTC)
	// 1. 写入高频盘口数据到独立 tick.duckdb 并验证清理
	key, err := st.PMBookKey(ctx, "tok-abc")
	if err != nil {
		t.Fatalf("PMBookKey: %v", err)
	}
	oldMs := now.AddDate(0, 0, -20).UnixMilli()
	newMs := now.UnixMilli()
	err = st.SavePMSnapshot(ctx, []PMBookRow{
		{Key: key, T: oldMs, Bids: []ds.BookLevel{{Price: 0.45, Size: 100}}, Asks: []ds.BookLevel{{Price: 0.55, Size: 100}}},
		{Key: key, T: newMs, Bids: []ds.BookLevel{{Price: 0.48, Size: 200}}, Asks: []ds.BookLevel{{Price: 0.52, Size: 200}}},
	}, []PMSpot{{Symbol: "BTC", T: newMs, P: 95000}})
	if err != nil {
		t.Fatalf("SavePMSnapshot: %v", err)
	}
	deleted, err := st.PruneTickHistory(ctx, 7, now)
	if err != nil || deleted != 1 {
		t.Fatalf("PruneTickHistory: deleted=%d err=%v", deleted, err)
	}

	// 2. 写入个股与场内 ETF 日线，验证历史截面选股后验回测与行业温度榜
	if err := st.UpsertStockList(ctx, []ds.Stock{
		{Code: "600519", Kind: "stock"},
		{Code: "512480", Kind: "fund"},
	}, now); err != nil {
		t.Fatalf("UpsertStockList: %v", err)
	}
	var stockBars, etfBars []ds.StockBar
	baseDay := time.Date(2024, 1, 2, 0, 0, 0, 0, time.UTC)
	for i := range 220 {
		d := baseDay.AddDate(0, 0, i)
		if d.Weekday() == time.Saturday || d.Weekday() == time.Sunday {
			continue
		}
		dsStr := d.Format("2006-01-02")
		stockBars = append(stockBars, ds.StockBar{Date: dsStr, Close: 1400 + float64(i)*2, Mult: 1.0})
		etfBars = append(etfBars, ds.StockBar{Date: dsStr, Close: 0.8 + float64(i)*0.002, Mult: 1.0})
	}
	if err := st.SaveStockBars(ctx, "tdx", map[string][]ds.StockBar{
		"600519": stockBars,
		"512480": etfBars,
	}); err != nil {
		t.Fatalf("SaveStockBars: %v", err)
	}

	// 选股预设保存与查询
	preset, err := st.SaveScreenerPreset(ctx, "测试价值方案", `{"mvMin":"100"}`, now)
	if err != nil || preset.ID <= 0 {
		t.Fatalf("SaveScreenerPreset: %v", err)
	}
	presets, err := st.ScreenerPresets(ctx)
	if err != nil || len(presets) != 1 {
		t.Fatalf("ScreenerPresets: %v len=%d", err, len(presets))
	}

	// 历史截面选股与后验收益统计
	cutDate := stockBars[30].Date
	snapRows, gotAsOf, err := st.BuildScreenerSnapshotAt(ctx, cutDate)
	if err != nil || gotAsOf != cutDate || len(snapRows) == 0 {
		t.Fatalf("BuildScreenerSnapshotAt: asOf=%s len=%d err=%v", gotAsOf, len(snapRows), err)
	}
	bt, err := st.FillScreenerForwardReturns(ctx, gotAsOf, nil, snapRows)
	if err != nil || len(bt.Horizons) != 3 || bt.Horizons[0].Sample == 0 {
		t.Fatalf("FillScreenerForwardReturns: %+v err=%v", bt, err)
	}

	// 行业 ETF 温度榜
	sectors, _, err := st.SectorETFRadar(ctx)
	if err != nil || len(sectors) == 0 {
		t.Fatalf("SectorETFRadar: len=%d err=%v", len(sectors), err)
	}

	// 3. 元数据库备份与三库压缩整理
	bakFile := filepath.Join(dir, "backup-meta.db")
	if err := st.BackupMetaTo(ctx, bakFile); err != nil {
		t.Fatalf("BackupMetaTo: %v", err)
	}
	if _, err := st.CompactStorage(ctx); err != nil {
		t.Fatalf("CompactStorage: %v", err)
	}

	// 4. Parquet 快照导出与导入（仅 CGO DuckDB 模式）
	if AnalyticalEngine == "duckdb" {
		sn, err := st.ExportParquetSnapshot(ctx, "unit", now)
		if err != nil || sn.Bytes <= 0 {
			t.Fatalf("ExportParquetSnapshot: %+v err=%v", sn, err)
		}
		// 导入到全新空库验证无损恢复
		dir2 := t.TempDir()
		st2, err := Open(filepath.Join(dir2, "mt.db"))
		if err != nil {
			t.Fatalf("Open st2: %v", err)
		}
		defer st2.Close()
		if err := os.CopyFS(st2.snapshotsDir(), os.DirFS(st.snapshotsDir())); err != nil {
			t.Fatal(err)
		}
		for _, want := range []int{len(stockBars) + len(etfBars), 0} {
			imp, err := st2.ImportParquetSnapshot(ctx, sn.Name, now)
			if err != nil || imp["stock_bar"] != want {
				t.Fatalf("ImportParquetSnapshot: %+v err=%v", imp, err)
			}
		}
		if err := st.DeleteSnapshot(sn.Name); err != nil {
			t.Fatalf("DeleteSnapshot: %v", err)
		}
	}
}

func importTestSnapshot(t *testing.T, source, dst *Store) SnapshotImport {
	t.Helper()
	ctx, now := t.Context(), time.Now()
	sn := must(source.ExportParquetSnapshot(ctx, "unit", now))(t)
	if err := os.CopyFS(dst.snapshotsDir(), os.DirFS(source.snapshotsDir())); err != nil {
		t.Fatal(err)
	}
	result := must(dst.ImportSnapshot(ctx, sn.Name, now))(t)
	if err := dst.DeleteSnapshot(sn.Name); err != nil {
		t.Fatal(err)
	}
	return result
}

func TestSnapshotQueuesNewTencentBars(t *testing.T) {
	if !SnapshotSupported {
		t.Skip("仅 DuckDB 支持快照")
	}
	src, dst, ctx := openTemp(t), openTemp(t), t.Context()
	bars := []ds.StockBar{{Date: "2020-01-02", Close: 10, Mult: 1}, {Date: "2020-01-03", Close: 8, Mult: 1}}
	if err := src.SaveStockBars(ctx, "tencent", map[string][]ds.StockBar{"600000": bars, "600001": bars, "510300": bars}); err != nil {
		t.Fatal(err)
	}
	if err := dst.SaveStockBars(ctx, "tdx", map[string][]ds.StockBar{"600001": bars}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := dst.PendingMultipliers(ctx); err != nil {
		t.Fatal(err)
	}
	if n := importTestSnapshot(t, src, dst).Imported["stock_bar"]; n != 4 {
		t.Fatal(n)
	}
	if todo, _, err := dst.PendingMultipliers(ctx); err != nil || len(todo) != 1 || todo[0].Code != "600000" {
		t.Fatalf("只核对实际新增的腾讯股票 %v %v", todo, err)
	}
}

func TestSnapshotOnlyChangedTablesAdvanceVersions(t *testing.T) {
	if !SnapshotSupported {
		t.Skip("仅 DuckDB 支持快照")
	}
	src, dst, ctx := openTemp(t), openTemp(t), t.Context()
	bars := map[string][]ds.StockBar{"600001": {{Date: "2020-01-02", Close: 10, Mult: 1}}}
	for _, s := range []*Store{src, dst} {
		if err := s.SaveStockBars(ctx, "tdx", bars); err != nil {
			t.Fatal(err)
		}
	}
	if err := src.SaveKlinesMarket(ctx, "okx", "spot", "BTCUSDT", "1d", []ds.Kline{{T: 1000, Close: 1}}); err != nil {
		t.Fatal(err)
	}
	v := must(dst.MultiFactorDataVersion(ctx))(t)
	got := importTestSnapshot(t, src, dst)
	if got.Imported["crypto_bar"] != 1 || got.Imported["stock_bar"] != 0 || must(dst.MultiFactorDataVersion(ctx))(t) != v {
		t.Errorf("仅补加密行情不能影响选股：%+v", got)
	}
	recent := openTemp(t)
	bars["600001"] = append(bars["600001"], ds.StockBar{Date: time.Now().Format(time.DateOnly), Close: 11, Mult: 1})
	if err := recent.SaveStockBars(ctx, "tdx", bars); err != nil {
		t.Fatal(err)
	}
	h := must(dst.screenerHistoryVersion(ctx))(t)
	d := must(dst.AnalyticsVersion(ctx))(t)
	if _, err := recent.UpsertPoints(ctx, ds.CNHS300TRClose, "csindex", []ds.Point{{Date: time.Now().Format(time.DateOnly), Value: 100}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	importTestSnapshot(t, recent, dst)
	if must(dst.screenerHistoryVersion(ctx))(t) != h || must(dst.AnalyticsVersion(ctx))(t) == d {
		t.Error("只补近期日线应只推进近期版本")
	}
}
