package job

import (
	"context"
	"database/sql"
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/datasource/tdxpack"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

func TestTDXPackSyncerP10(t *testing.T) {
	ctx := t.Context()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "pack.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC) // 北京 20:00，12-02 已定稿
	codes := []string{"600519", "002653", "000001", "688981", "300750", "601091", "600036"}
	list := make([]ds.Stock, len(codes))
	for i, c := range codes {
		list[i] = ds.Stock{Code: c, Kind: ds.KindStock}
	}
	if err := st.UpsertStockList(ctx, list, now); err != nil {
		t.Fatal(err)
	}
	seed := map[string][]ds.StockBar{
		"600519": {{Date: "2026-12-01", Close: 1480, Mult: 1}},
		"002653": {{Date: "2026-12-01", Close: 60.26, Mult: 1}},                                                // 12-02 除息 0.53
		"000001": {{Date: "2026-12-01", Close: 12.00, Mult: 1}},                                                // 平安银行
		"688981": {{Date: "2026-12-01", Close: 130, Mult: 1}, {Date: "2026-12-02", Close: 132.09, Mult: 1.25}}, // 当日已有，必须保留 mult
		"601091": {{Date: "2026-11-27", Close: 17.73, Mult: 1}},                                                // 缺口且昨收对不上
		"600036": {{Date: "2026-11-20", Close: 40.00, Mult: 1}},                                                // 长期停牌复牌，昨收一致
	}
	if err := st.SaveStockBars(ctx, "seed", seed); err != nil {
		t.Fatal(err)
	}
	rows := []tdxpack.Row{
		{Date: "2026-12-02", Market: "sh", Code: "600519", Name: "贵州茅台", PrevClose: 1480, Open: 1481, High: 1490, Low: 1470, Close: 1481.78, Volume: 3000000, Amount: 4.44e9},
		{Date: "2026-12-02", Market: "sz", Code: "002653", Name: "海思科", PrevClose: 59.73, Open: 59.8, High: 59.9, Low: 58.8, Close: 59.11, Volume: 100, Amount: 5911},
		{Date: "2026-12-02", Market: "sh", Code: "000001", Name: "上证指数", PrevClose: 3650, Open: 3655, High: 3670, Low: 3640, Close: 3667.76, Volume: 1, Amount: 1},
		{Date: "2026-12-02", Market: "sz", Code: "000001", Name: "平安银行", PrevClose: 12.00, Open: 12.0, High: 12.2, Low: 11.9, Close: 12.11, Volume: 200, Amount: 2422},
		{Date: "2026-12-02", Market: "sh", Code: "688981", Name: "中芯国际", PrevClose: 130, Open: 130, High: 133, Low: 129, Close: 132.09, Volume: 500, Amount: 66045},
		{Date: "2026-12-02", Market: "sz", Code: "300750", Name: "宁德时代", PrevClose: 210, Open: 211, High: 214, Low: 209, Close: 212.8, Volume: 10, Amount: 2128},
		{Date: "2026-12-02", Market: "sh", Code: "601091", Name: "深圳燃气", PrevClose: 17.0, Open: 17, High: 17.2, Low: 16.9, Close: 17.1, Volume: 10, Amount: 171},
		{Date: "2026-12-02", Market: "sh", Code: "600036", Name: "招商银行", PrevClose: 40.00, Open: 40.1, High: 40.5, Low: 39.8, Close: 40.3, Volume: 10, Amount: 403},
		{Date: "2026-12-02", Market: "sh", Code: "600000", Name: "浦发银行", PrevClose: 10, Open: 10, High: 10, Low: 10, Close: 10, Volume: 10, Amount: 100}, // 不在本地清单
		{Date: "2026-12-02", Market: "bj", Code: "920001", Name: "北交", PrevClose: 10, Open: 10, High: 10, Low: 10, Close: 10, Volume: 10, Amount: 100},
	}
	fetches := 0
	syncer := NewTDXPackSyncer(st, func(context.Context, string) ([]tdxpack.Row, error) { fetches++; return rows, nil })
	syncer.now = func() time.Time { return now }

	if _, err := syncer.SyncDate(ctx, "2026-12-03", false); err == nil {
		t.Fatal("未定稿日期应拒绝")
	}
	dry, err := syncer.SyncDate(ctx, "2026-12-02", true)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := st.StockBarsOnDate(ctx, "2026-12-02"); len(got) != 1 {
		t.Fatalf("dry-run 不应写库: %v", got)
	}
	rep, err := syncer.SyncDate(ctx, "2026-12-02", false)
	if err != nil {
		t.Fatal(err)
	}
	if rep.BarsInserted != dry.BarsInserted || rep.ExRights != dry.ExRights || rep.BarsKept != dry.BarsKept {
		t.Fatalf("dry-run 统计应与实际一致 dry=%+v rep=%+v", dry, rep)
	}
	if rep.Matched != 7 || rep.BarsKept != 1 || rep.BarsInserted != 4 || rep.ExRights != 1 || rep.SkippedNoHistory != 1 || rep.SkippedGap != 1 {
		t.Fatalf("rep=%+v", rep)
	}
	bars, _ := st.StockBarsOnDate(ctx, "2026-12-02")
	if b := bars["688981"]; b.Mult != 1.25 {
		t.Fatalf("已有日线 mult 必须保留，got %+v", b)
	}
	if b := bars["002653"]; math.Abs(b.Mult-60.26/59.73) > 1e-5 || b.Close != 59.11 {
		t.Fatalf("除权 mult=%+v", b)
	}
	if b := bars["000001"]; b.Close != 12.11 || b.Mult != 1 {
		t.Fatalf("sz000001 应取平安银行行情而非上证指数: %+v", b)
	}
	if _, ok := bars["601091"]; ok {
		t.Fatal("缺口且昨收不一致应跳过")
	}
	if _, ok := bars["300750"]; ok {
		t.Fatal("无历史应跳过")
	}
	if b := bars["600036"]; b.Mult != 1 {
		t.Fatalf("停牌复牌且昨收一致应写入 mult=1: %+v", b)
	}
	ext, err := st.StockExt(ctx, "600519")
	if err != nil || len(ext) != 1 || ext[0].Volume != 3000000 || ext[0].Amount != 4.44e9 {
		t.Fatalf("ext=%+v err=%v", ext, err)
	}
	// 再跑一次：幂等，全部保留
	rep2, err := syncer.SyncDate(ctx, "2026-12-02", false)
	if err != nil || rep2.BarsInserted != 0 || rep2.BarsKept != 5 {
		t.Fatalf("rep2=%+v err=%v", rep2, err)
	}
	if fetches != 3 {
		t.Fatalf("fetches=%d", fetches)
	}
}

func TestTDXPackExtFailureRollsBackBar(t *testing.T) {
	ctx := t.Context()
	const code = "600000"
	path := filepath.Join(t.TempDir(), "pack.db")
	seed, err := storetest.Open(t, path, store.Open)
	if err != nil {
		t.Fatal(err)
	}
	if err := seed.Close(); err != nil {
		t.Fatal(err)
	}
	// 只给测试库加约束，使第二天的同量成交在扩展表落库时才失败。
	// 证券代码和日线必须合法，才能走到事务内先写日线再写扩展的路径。
	driver := "sqlite"
	if store.AnalyticalEngine == "duckdb" {
		driver = "duckdb"
	}
	db, err := sql.Open(driver, store.DefaultDuckPath(path))
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec("CREATE UNIQUE INDEX pack_test_volume ON stock_daily_ext(code,volume)")
	if closeErr := db.Close(); err != nil || closeErr != nil {
		t.Fatalf("加测试约束 %v %v", err, closeErr)
	}
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.EnsureStocks(ctx, []string{code}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveStockBatch(ctx, map[string]map[string][]ds.StockBar{"seed": {code: {{Date: "2024-10-31", Close: 10, Mult: 1}}}}, map[string][]ds.StockExt{code: {{Date: "2024-10-31", Volume: 1}}}); err != nil {
		t.Fatal(err)
	}
	row := tdxpack.Row{Code: code, Market: "sh", Date: "2024-11-01", PrevClose: 10, Close: 11, Volume: 1}
	s := NewTDXPackSyncer(st, func(context.Context, string) ([]tdxpack.Row, error) { return []tdxpack.Row{row}, nil })
	rep, err := s.SyncDate(ctx, row.Date, false)
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "constraint") || rep.BarsInserted != 1 || rep.ExtSaved != 1 {
		t.Fatalf("应在扩展写入时触发约束冲突 %+v %v", rep, err)
	}
	got, err := st.StockBars(ctx, code, "")
	ext, extErr := st.StockExt(ctx, code)
	list, listErr := st.StockList(ctx)
	if err != nil || extErr != nil || listErr != nil || len(got) != 1 || len(ext) != 1 || len(list) != 1 || got[0].Date != "2024-10-31" || ext[0].Date != "2024-10-31" || list[0].LastDate != "2024-10-31" {
		t.Fatalf("日线、扩展或进度未回滚 %v %v %v %v %v %v", got, ext, list, err, extErr, listErr)
	}
	row.Volume = 2
	if rep, err := s.SyncDate(ctx, row.Date, false); err != nil || rep.BarsInserted != 1 || rep.ExtSaved != 1 {
		t.Fatalf("修正成交量后应能重试 %+v %v", rep, err)
	}
}
