package store

import (
	"bytes"
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	ds "market-thermometer/internal/datasource"
)

// fakeDuckDBFile 构造一个文件头与 DuckDB 原生文件一致（偏移 8 处为 "DUCK"）的文件。
func fakeDuckDBFile(t *testing.T, path string) []byte {
	t.Helper()
	content := make([]byte, 4096)
	copy(content[8:], "DUCK")
	if err := os.WriteFile(path, content, 0o644); err != nil {
		t.Fatal(err)
	}
	return content
}

// writeSQLiteFallbackFile 用纯 Go SQLite 写出一个与 CGO=0 版本相同结构的分析库文件。
func writeSQLiteFallbackFile(t *testing.T, path, schema string, stmts ...string) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path)+"?_pragma=journal_mode(WAL)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	for _, stmt := range append([]string{schema}, stmts...) {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
}

func TestSniffAnalyticalFile(t *testing.T) {
	dir := t.TempDir()
	sqlitePath := filepath.Join(dir, "a.duckdb")
	writeSQLiteFallbackFile(t, sqlitePath, `CREATE TABLE x(a INTEGER)`)
	duckPath := filepath.Join(dir, "b.duckdb")
	fakeDuckDBFile(t, duckPath)
	empty := filepath.Join(dir, "empty.duckdb")
	if err := os.WriteFile(empty, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	garbage := filepath.Join(dir, "garbage.duckdb")
	if err := os.WriteFile(garbage, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]analyticalFileFormat{
		sqlitePath:                       analyticalFileSQLite,
		duckPath:                         analyticalFileDuckDB,
		empty:                            analyticalFileUnknown,
		garbage:                          analyticalFileUnknown,
		filepath.Join(dir, "missing.db"): analyticalFileUnknown,
	} {
		got, err := sniffAnalyticalFile(path)
		if err != nil || got != want {
			t.Fatalf("%s: got %v err=%v, want %v", filepath.Base(path), got, err, want)
		}
	}
}

func TestOpenRejectsDuckDBFileInSQLiteFallback(t *testing.T) {
	if AnalyticalEngine == "duckdb" {
		t.Skip("仅 CGO=0 SQLite 回退版本需要拒绝 DuckDB 文件")
	}
	dir := t.TempDir()
	mainPath := filepath.Join(dir, "mt.db")
	for _, target := range []string{DefaultDuckPath(mainPath), DefaultTickDuckPath(mainPath)} {
		t.Run(filepath.Base(target), func(t *testing.T) {
			content := fakeDuckDBFile(t, target)
			defer os.Remove(target)
			st, err := Open(mainPath)
			if err == nil {
				st.Close()
				t.Fatal("SQLite 回退版本打开 DuckDB 文件应拒绝启动")
			}
			if !strings.Contains(err.Error(), "DuckDB 版写的") || !strings.Contains(err.Error(), "整目录备份") || !strings.Contains(err.Error(), "继续用 DuckDB 版") || strings.Contains(err.Error(), "移出") || strings.Contains(err.Error(), "新建空库") {
				t.Fatalf("错误信息应说明文件由 DuckDB 版创建并给出办法：%v", err)
			}
			got, readErr := os.ReadFile(target)
			if readErr != nil || !bytes.Equal(got, content) {
				t.Fatalf("被拒绝的 DuckDB 文件不应被改动：err=%v", readErr)
			}
		})
	}
}

// 普通版拒绝启动时一次说全两个文件（L14 演练第 8 条）。转换早已完成时只指向整目录备份，
// 不再教人把 .bak 改名：三个库共用数据结构版本，单独换回分析库会和 mt.db 对不上（docs/deploy.md 第 3 节）。
func TestFallbackRefusalListsBothFiles(t *testing.T) {
	if AnalyticalEngine == "duckdb" {
		t.Skip("只有普通版会拒绝")
	}
	mainPath := filepath.Join(t.TempDir(), "mt.db")
	for _, p := range []string{DefaultDuckPath(mainPath), DefaultTickDuckPath(mainPath)} {
		fakeDuckDBFile(t, p)
		if err := os.WriteFile(p+sqliteFallbackBackupSuffix, []byte("bak"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	st, err := Open(mainPath)
	if err == nil {
		st.Close()
		t.Fatal("应拒绝启动")
	}
	for _, want := range []string{"market.duckdb、tick.duckdb", "换回 DuckDB 版", "整目录备份", "docs/deploy.md 第 3 节", "不要只把 .bak 文件改名"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("提示里缺少 %q：\n%v", want, err)
		}
	}
	for _, bad := range []string{"改名为", "新建空库"} {
		if strings.Contains(err.Error(), bad) {
			t.Errorf("提示里不该有 %q：\n%v", bad, err)
		}
	}
	// 一个转好了、另一个只剩备份：转换没做完，仍可以整套改回原名。
	if err := os.Remove(DefaultTickDuckPath(mainPath)); err != nil {
		t.Fatal(err)
	}
	if st, err = Open(mainPath); err == nil {
		st.Close()
		t.Fatal("应拒绝启动")
	}
	for _, want := range []string{"把 market.duckdb（连同同名的 .wal）一起移出", "market.duckdb.sqlite-fallback.bak 改名为 market.duckdb", "tick.duckdb.sqlite-fallback.bak 改名为 tick.duckdb"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("提示里缺少 %q：\n%v", want, err)
		}
	}
}

// 转换没做完、只剩备份时，普通版不能新建空库（第 9 条）；改回原名之后能照常打开，数据还在。
func TestFallbackDoesNotCreateEmptyOverUnfinishedConversion(t *testing.T) {
	if AnalyticalEngine == "duckdb" {
		t.Skip("DuckDB 版会接着转换")
	}
	mainPath := filepath.Join(t.TempDir(), "mt.db")
	market := DefaultDuckPath(mainPath)
	bak := market + sqliteFallbackBackupSuffix
	writeSQLiteFallbackFile(t, bak, duckSchema, `INSERT INTO stock_bar(code,d,close,mult,source) VALUES ('600000',20260105,10,1,'test')`)
	if err := os.WriteFile(market+convertingSuffix, []byte("half"), 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := Open(mainPath)
	if err == nil {
		st.Close()
		t.Fatal("只剩备份时应拒绝启动")
	}
	if !strings.Contains(err.Error(), "没有做完") || !strings.Contains(err.Error(), "改名为 market.duckdb") || strings.Contains(err.Error(), "tick.duckdb") {
		t.Fatalf("提示：%v", err)
	}
	if exists, _ := fileExists(market); exists {
		t.Fatal("不能新建空库")
	}
	if err := os.Rename(bak, market); err != nil {
		t.Fatal(err)
	}
	if st, err = Open(mainPath); err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var n int
	if err := st.duck.QueryRow(`SELECT count(*) FROM stock_bar`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("改回原名后数据应还在：%d %v", n, err)
	}
}

// 正式文件能用、旁边还有旧备份：照常启动；另一个文件要处理时，不能教人用旧备份覆盖这个好文件。
func TestFallbackRefusalLeavesGoodFileAlone(t *testing.T) {
	if AnalyticalEngine == "duckdb" {
		t.Skip("只有普通版会拒绝")
	}
	mainPath := filepath.Join(t.TempDir(), "mt.db")
	tick := DefaultTickDuckPath(mainPath)
	writeSQLiteFallbackFile(t, tick, tickSchema)
	if err := os.WriteFile(tick+sqliteFallbackBackupSuffix, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := Open(mainPath)
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	for _, sfx := range []string{"", "-wal", "-shm"} {
		_ = os.Remove(DefaultDuckPath(mainPath) + sfx)
	}
	fakeDuckDBFile(t, DefaultDuckPath(mainPath))
	st, err = Open(mainPath)
	if err == nil {
		st.Close()
		t.Fatal("应拒绝启动")
	}
	if strings.Contains(err.Error(), "tick.duckdb") {
		t.Fatalf("tick.duckdb 是好的，不该出现：%v", err)
	}
}

// DuckDB 版：转换前先通知一次（两个文件都要转也只一次）；通知失败（端口被占）时文件都不动。
func TestBeforeConvertRunsOnceAndCanAbort(t *testing.T) {
	if AnalyticalEngine != "duckdb" {
		t.Skip("普通版不转换")
	}
	mainPath := filepath.Join(t.TempDir(), "mt.db")
	market, tick := DefaultDuckPath(mainPath), DefaultTickDuckPath(mainPath)
	seedSQLiteFallbackFiles(t, market, tick)
	t.Cleanup(func() { BeforeConvert = nil })
	BeforeConvert = func() error { return os.ErrPermission }
	if st, err := Open(mainPath); err == nil {
		st.Close()
		t.Fatal("通知失败时应停下")
	}
	for _, p := range []string{market, tick} {
		if f, err := sniffAnalyticalFile(p); err != nil || f != analyticalFileSQLite {
			t.Fatalf("%s 不应改动：%v %v", p, f, err)
		}
	}
	calls := 0
	BeforeConvert = func() error { calls++; return nil }
	st, err := Open(mainPath)
	if err != nil {
		t.Fatal(err)
	}
	assertConvertedAnalyticalData(t, st)
	st.Close()
	if st, err = Open(mainPath); err != nil {
		t.Fatal(err)
	}
	st.Close()
	if calls != 1 {
		t.Fatalf("只在需要转换的那次启动通知一次：%d", calls)
	}
}

func TestOpenKeepsSQLiteFallbackFileInSQLiteFallback(t *testing.T) {
	if AnalyticalEngine == "duckdb" {
		t.Skip("CGO=1 会把 SQLite 回退文件转换为 DuckDB，另有测试覆盖")
	}
	mainPath := filepath.Join(t.TempDir(), "mt.db")
	st, err := Open(mainPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.duck.Exec(`INSERT INTO stock_bar(code,d,close,mult,source) VALUES ('600000',20260105,10,1,'test')`); err != nil {
		t.Fatal(err)
	}
	st.Close()
	st, err = Open(mainPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var n int
	if err := st.duck.QueryRow(`SELECT count(*) FROM stock_bar`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("重开后 stock_bar=%d err=%v", n, err)
	}
	if _, err := os.Stat(DefaultDuckPath(mainPath) + sqliteFallbackBackupSuffix); !os.IsNotExist(err) {
		t.Fatalf("SQLite 回退版本不应生成转换备份：%v", err)
	}
}

func seedSQLiteFallbackFiles(t *testing.T, marketPath, tickPath string) {
	t.Helper()
	writeSQLiteFallbackFile(t, marketPath, clusteredSchema(duckSchema), // 新建的普通版行情库是聚簇存放的
		`INSERT INTO stock_bar(code,d,close,mult,source) VALUES ('600000',20260105,10.5,1,'test'),('600000',20260106,10.8,1.1,'test'),('000001',20260105,12,1,'test')`,
		`INSERT INTO stock_cash_dividend(code,ex_date,report_date,cash_per_share) VALUES ('600000','2026-06-01','',0.3)`,
		`INSERT INTO crypto_bar(symbol,interval,t,open,high,low,close,volume,quote,source) VALUES ('BTCUSDT','1d',1700000000000,1,2,0.5,1.5,10,15,'binance')`,
		`CREATE TABLE IF NOT EXISTS factor_research_cache(cache_key VARCHAR PRIMARY KEY, payload VARCHAR, created_at TIMESTAMP)`,
		`INSERT INTO factor_research_cache VALUES ('k','{}','2026-01-01 00:00:00')`,
	)
	writeSQLiteFallbackFile(t, tickPath, tickSchema,
		`INSERT INTO pm_book_token(id,token) VALUES (1,'tok')`,
		`INSERT INTO pm_book(k,t,bids,asks) VALUES (1,1000,'[]','[]'),(1,2000,'[]','[]')`,
		`INSERT INTO pm_spot(symbol,t,p) VALUES ('BTC',1000,50000)`,
	)
}

func assertConvertedAnalyticalData(t *testing.T, st *Store) {
	t.Helper()
	ctx := context.Background()
	for _, c := range []struct {
		db    *sql.DB
		query string
		want  int
	}{
		{st.duck, `SELECT count(*) FROM stock_bar`, 3},
		{st.duck, `SELECT count(*) FROM stock_bar WHERE code='600000' AND d=20260106 AND close=10.8 AND mult=1.1`, 1},
		{st.duck, `SELECT count(*) FROM stock_cash_dividend`, 1},
		{st.duck, `SELECT count(*) FROM crypto_bar WHERE venue='binance' AND market='spot'`, 1},
		{st.tick, `SELECT count(*) FROM pm_book`, 2},
		{st.tick, `SELECT count(*) FROM pm_spot`, 1},
	} {
		var n int
		if err := c.db.QueryRowContext(ctx, c.query).Scan(&n); err != nil || n != c.want {
			t.Fatalf("%s = %d err=%v，want %d", c.query, n, err, c.want)
		}
	}
	for _, p := range []string{st.duckPath, st.tickPath} {
		if format, err := sniffAnalyticalFile(p); err != nil || format != analyticalFileDuckDB {
			t.Fatalf("%s 转换后应为 DuckDB 文件：%v err=%v", p, format, err)
		}
		if format, err := sniffAnalyticalFile(p + sqliteFallbackBackupSuffix); err != nil || format != analyticalFileSQLite {
			t.Fatalf("%s 应保留 SQLite 备份：%v err=%v", p, format, err)
		}
		if _, err := os.Stat(p + convertingSuffix); !os.IsNotExist(err) {
			t.Fatalf("转换完成后不应残留临时文件：%v", err)
		}
	}
}

func TestOpenConvertsSQLiteFallbackFilesToDuckDB(t *testing.T) {
	if AnalyticalEngine != "duckdb" {
		t.Skip("仅 CGO=1 DuckDB 版本执行 SQLite → DuckDB 转换")
	}
	mainPath := filepath.Join(t.TempDir(), "mt.db")
	seedSQLiteFallbackFiles(t, DefaultDuckPath(mainPath), DefaultTickDuckPath(mainPath))

	st, err := Open(mainPath)
	if err != nil {
		t.Fatal(err)
	}
	assertConvertedAnalyticalData(t, st)
	st.Close()

	// 再次打开：不重复转换，数据不变。
	st, err = Open(mainPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	assertConvertedAnalyticalData(t, st)
}

func TestOpenResumesInterruptedSQLiteFallbackConversion(t *testing.T) {
	if AnalyticalEngine != "duckdb" {
		t.Skip("仅 CGO=1 DuckDB 版本执行 SQLite → DuckDB 转换")
	}
	mainPath := filepath.Join(t.TempDir(), "mt.db")
	market, tick := DefaultDuckPath(mainPath), DefaultTickDuckPath(mainPath)
	// 模拟上次转换中途失败：原文件已改名为 .bak，正式路径不存在，残留半成品临时文件。
	seedSQLiteFallbackFiles(t, market+sqliteFallbackBackupSuffix, tick+sqliteFallbackBackupSuffix)
	for _, p := range []string{market, tick} {
		if err := os.WriteFile(p+convertingSuffix, []byte("partial"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	st, err := Open(mainPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	assertConvertedAnalyticalData(t, st)
}

func TestOpenRefusesToOverwriteSQLiteFallbackBackup(t *testing.T) {
	if AnalyticalEngine != "duckdb" {
		t.Skip("仅 CGO=1 DuckDB 版本执行 SQLite → DuckDB 转换")
	}
	mainPath := filepath.Join(t.TempDir(), "mt.db")
	market := DefaultDuckPath(mainPath)
	writeSQLiteFallbackFile(t, market, duckSchema)
	backup := []byte("existing backup")
	if err := os.WriteFile(market+sqliteFallbackBackupSuffix, backup, 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := Open(mainPath)
	if err == nil {
		st.Close()
		t.Fatal("备份已存在时不应继续转换")
	}
	if got, _ := os.ReadFile(market + sqliteFallbackBackupSuffix); !bytes.Equal(got, backup) {
		t.Fatal("已有备份被覆盖")
	}
	if format, _ := sniffAnalyticalFile(market); format != analyticalFileSQLite {
		t.Fatalf("原 SQLite 文件不应被改动：%v", format)
	}
}

// “整理空间”换名以后，SQLite 记下的建表语句是 CREATE TABLE "stock_bar" (…) WITHOUT ROWID：表名带引号、结尾是 SQLite 专有写法，也要转得成 DuckDB。
func TestConvertCompactedMarketToDuckDB(t *testing.T) {
	mainPath := filepath.Join(t.TempDir(), "mt.db")
	market := DefaultDuckPath(mainPath)
	writeSQLiteFallbackFile(t, market, duckSchema,
		`INSERT INTO stock_bar(code,d,close,mult,source) VALUES ('600000',20260105,10.5,1,'test'),('600000',20260106,10.8,1.1,'test'),('000001',20260105,12,1,'test')`,
		`INSERT INTO stock_daily_ext(code,d,open,pe_ttm) VALUES ('600000',20260105,10.1,NULL),('000001',20260105,11.9,5.5)`)
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(market))
	if err != nil {
		t.Fatal(err)
	}
	for _, table := range clusteredTables {
		if err := clusterSQLiteTable(context.Background(), db, table); err != nil {
			t.Fatal(err)
		}
		var ddl string
		if err := db.QueryRow(`SELECT sql FROM sqlite_master WHERE name=?`, table).Scan(&ddl); err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(ddl, `CREATE TABLE "`+table+`"`) || !strings.HasSuffix(ddl, withoutRowid) {
			t.Fatalf("夹具和真实整理后的写法不同：%s", ddl)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	st, err := Open(mainPath) // DuckDB 版在这里转换；普通版直接打开
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for query, want := range map[string]int{
		`SELECT count(*) FROM stock_bar`: 3,
		`SELECT count(*) FROM stock_bar WHERE code='600000' AND d=20260106 AND close=10.8 AND mult=1.1`: 1,
		`SELECT count(*) FROM stock_daily_ext WHERE pe_ttm IS NULL`:                                     1,
	} {
		var n int
		if err := st.duck.QueryRow(query).Scan(&n); err != nil || n != want {
			t.Errorf("%s = %d err=%v，应为 %d", query, n, err, want)
		}
	}
	// 主键还在：同一天再写一次是覆盖，不是多一行
	if err := st.SaveStockBars(context.Background(), "t", map[string][]ds.StockBar{"600000": {{Date: "2026-01-06", Close: 11, Mult: 1}}}); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := st.duck.QueryRow(`SELECT count(*) FROM stock_bar`).Scan(&n); err != nil || n != 3 {
		t.Errorf("覆盖写入后 %d 行 err=%v，应为 3 行", n, err)
	}
}
