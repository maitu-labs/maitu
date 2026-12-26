package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
)

func seedDays(t *testing.T, s *Store) {
	t.Helper()
	bars := map[string][]ds.StockBar{}
	ext := map[string][]ds.StockExt{}
	for i, code := range []string{"000001", "300750", "510300", "600519", "830799"} {
		for d := time.Date(2025, 1, 6+i*9, 0, 0, 0, 0, time.UTC); d.Month() < 4+time.Month(i%2); d = d.AddDate(0, 0, 1+i%3) {
			day := d.Format(time.DateOnly)
			bars[code] = append(bars[code], ds.StockBar{Date: day, Close: 10 + float64(i), Mult: 1})
			if d.Day()%4 != 0 {
				ext[code] = append(ext[code], ds.StockExt{Date: day, Open: 1, High: 2, Low: 1, Volume: 100, Amount: float64(100 * d.Day())})
			}
		}
	}
	if err := s.SaveStockBatch(context.Background(), map[string]map[string][]ds.StockBar{"t": bars}, ext); err != nil {
		t.Fatal(err)
	}
}

func column(t *testing.T, db *sql.DB, q string, args ...any) (out []string) {
	t.Helper()
	rows, err := db.Query(q, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var v sql.NullString
		if err := rows.Scan(&v); err != nil {
			t.Fatal(err)
		}
		out = append(out, v.String)
	}
	slices.Sort(out)
	return out
}

// 按日期查的语句改成逐只定位后，结果与直接按日期过滤相同。
func TestDateLedQueriesMatchPlainFilter(t *testing.T) {
	s := openTemp(t)
	seedDays(t, s)
	same := func(name string, got, want []string) {
		t.Helper()
		if len(want) == 0 || !slices.Equal(got, want) {
			t.Errorf("%s：得到 %q，应为 %q", name, got, want)
		}
	}
	for _, table := range []string{"stock_bar", "stock_daily_ext"} {
		same(table+" 当天的代码", column(t, s.duckRead, `SELECT x.code FROM `+sqlByCode(table, "x")+` WHERE x.d=?`, 20250213), column(t, s.duck, `SELECT code FROM `+table+` WHERE d=?`, 20250213))
		same(table+" 一段时间内的日期", column(t, s.duckRead, `SELECT DISTINCT x.d FROM `+sqlByCode(table, "x")+` WHERE x.d BETWEEN ? AND ?`, 20250120, 20250220), column(t, s.duck, `SELECT DISTINCT d FROM `+table+` WHERE d BETWEEN ? AND ?`, 20250120, 20250220))
		same(table+" 最晚", column(t, s.duckRead, sqlEdgeDay("MAX", table, "d<?"), 20250301), column(t, s.duck, `SELECT MAX(d) FROM `+table+` WHERE d<?`, 20250301))
		same(table+" 最早", column(t, s.duckRead, sqlEdgeDay("MIN", table, "")), column(t, s.duck, `SELECT MIN(d) FROM `+table))
	}
	if got := column(t, s.duckRead, sqlEdgeDay("MAX", "stock_bar", "d<?"), 19900101); len(got) != 1 || got[0] != "" {
		t.Errorf("没有更早的日线时应为空值，得到 %q", got)
	}
}

// 最早、最晚日期随写入更新；没有记录的旧库第一次读取时补上，数值与直接查相同。
func TestBarDaysFollowWrites(t *testing.T) {
	s, ctx := openTemp(t), context.Background()
	check := func(step string) {
		t.Helper()
		var lo, hi sql.NullInt64
		if err := s.duck.QueryRow(`SELECT MIN(d), MAX(d) FROM stock_bar`).Scan(&lo, &hi); err != nil {
			t.Fatal(err)
		}
		first, last, err := s.barDays(ctx)
		if err != nil || first != int(lo.Int64) || last != int(hi.Int64) {
			t.Errorf("%s：%d–%d err=%v，应为 %d–%d", step, first, last, err, lo.Int64, hi.Int64)
		}
	}
	check("空库")
	seedDays(t, s)
	check("第一次写入")
	check("补上记录之后")
	save := func(code, day string) {
		t.Helper()
		if err := s.SaveStockBatch(ctx, map[string]map[string][]ds.StockBar{"t": {code: {{Date: day, Close: 1, Mult: 1}}}}, nil); err != nil {
			t.Fatal(err)
		}
	}
	save("600519", "2025-06-30")
	check("更晚的一天")
	save("600000", "2020-01-02")
	check("更早的一天")
	if _, err := s.InsertMissingBars(ctx, "600001", "t", []ds.StockBar{{Date: "2019-01-02", Close: 1, Mult: 1}, {Date: "2025-07-01", Close: 1, Mult: 1}}, nil); err != nil {
		t.Fatal(err)
	}
	check("补缺")
	if _, err := s.duck.Exec(`DELETE FROM market_meta`); err != nil {
		t.Fatal(err)
	}
	check("旧库没有记录")
}

// 有写事务没提交、又有一条读查询没读完时，其他读取照常返回，提交后立刻看得到新数据。
func TestMarketReadsNotBlocked(t *testing.T) {
	s := openTemp(t)
	seedDays(t, s)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	slow, err := s.duckRead.QueryContext(ctx, `SELECT code, d FROM stock_bar`)
	if err != nil {
		t.Fatal(err)
	}
	defer slow.Close()
	slow.Next()
	tx, err := s.duck.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO stock_bar(code,d,close,mult,source) VALUES ('600519',20251231,1,1,'t')`); err != nil {
		t.Fatal(err)
	}
	if bars, err := s.StockBars(ctx, "600519", "2025-12-30"); err != nil || len(bars) != 0 {
		t.Fatalf("没提交的数据不该看到：%v %v", bars, err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if bars, err := s.StockBars(ctx, "600519", "2025-12-30"); err != nil || len(bars) != 1 {
		t.Fatalf("提交后应立刻看到：%v %v", bars, err)
	}
}

// 大批写入撑大的 -wal 会收回；正常关闭后不留 -wal。
func TestMarketWALReclaimed(t *testing.T) {
	if duckDialect() {
		t.Skip("只针对普通版的 SQLite 行情库")
	}
	path := filepath.Join(t.TempDir(), "mt.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	wal := s.duckPath + "-wal"
	size := func() int64 {
		st, err := os.Stat(wal)
		if err != nil {
			return 0
		}
		return st.Size()
	}
	if _, err := s.duck.Exec(`CREATE TABLE big(x BLOB)`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.duck.Exec(`INSERT INTO big SELECT randomblob(1048576) FROM (WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<90) SELECT i FROM n)`); err != nil {
		t.Fatal(err)
	}
	peak := size()
	for i := range 3 { // 合并回主文件后，下一次写入从头复用 -wal 并截到上限
		if _, err := s.duck.Exec(fmt.Sprintf(`INSERT INTO big VALUES (randomblob(%d))`, 1000+i)); err != nil {
			t.Fatal(err)
		}
	}
	if now := size(); peak < 80<<20 || now > 65<<20 {
		t.Errorf("-wal 峰值 %d MB，之后 %d MB，应收回到 64 MB 以内", peak>>20, now>>20)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if size() != 0 {
		t.Errorf("正常关闭后还留着 %d 字节的 -wal", size())
	}
}

// 这些函数的 SQL 都拼了 sqlByCode / sqlEdgeDay 或共用的条件片段：在空库和有数据的库上都要真正执行得通。
func TestRewrittenQueriesRun(t *testing.T) {
	ctx, day := context.Background(), "2025-02-13"
	for _, seeded := range []bool{false, true} {
		s := openTemp(t)
		if seeded {
			seedDays(t, s)
		}
		rows := map[string]int{}
		run := func(name string, f func() (int, error)) {
			t.Helper()
			n, err := f()
			if err != nil {
				t.Errorf("%s（有数据=%v）：%v", name, seeded, err)
			}
			rows[name] = n
		}
		run("StockStats", func() (int, error) { _, err := s.StockStats(ctx); return 1, err })
		run("PrevDayStockAmount", func() (int, error) { _, _, n, err := s.PrevDayStockAmount(ctx, 20250301); return n, err })
		run("ListedMainStocks", func() (int, error) { _, err := s.ListedMainStocks(ctx); return 1, err })
		run("RecentAmountTotals", func() (int, error) { m, _, _, err := s.RecentAmountTotals(ctx, 20250301, 20); return len(m), err })
		run("ZeroVolumeStockDays", func() (int, error) { _, _, _, err := s.ZeroVolumeStockDays(ctx, 5); return 1, err })
		run("StockDayCounts", func() (int, error) { m, err := s.StockDayCounts(ctx, day); return m[day], err })
		run("StockBarsOnDate", func() (int, error) { m, err := s.StockBarsOnDate(ctx, day); return len(m), err })
		run("LatestStockBarsBefore", func() (int, error) { m, err := s.LatestStockBarsBefore(ctx, day, 30); return len(m), err })
		run("MarketCapBases", func() (int, error) { _, err := s.MarketCapBases(ctx, day); return 1, err })
		run("ValuationTargets", func() (int, error) { v, err := s.ValuationTargets(ctx, "2025-01-01"); return len(v), err })
		run("ValuationCoverageAt", func() (int, error) { c, err := s.ValuationCoverageAt(ctx, day); return c.Stocks, err })
		run("factorResearchDataVersion", func() (int, error) { _, _, err := s.factorResearchDataVersion(ctx); return 1, err })
		run("barDays", func() (int, error) { _, last, err := s.barDays(ctx); return last, err })
		for name, n := range rows {
			if seeded && n == 0 {
				t.Errorf("%s：有数据时不该是空结果", name)
			}
		}
	}
}

// 估值覆盖里“最后一天有估值”的日期下界要按日历往前推：1 月往前两个月是去年 11 月，不是“去年 99 月”。
func TestValuationCoverageAcrossYear(t *testing.T) {
	for date, want := range map[string]int{"2027-01-05": 20261105, "2027-02-10": 20261210, "2026-12-23": 20261023, "": 0} {
		if got := monthsBefore(date, 2); got != want {
			t.Errorf("monthsBefore(%q) = %d，应为 %d", date, got, want)
		}
	}
	s, ctx, mv := openTemp(t), context.Background(), 1e9
	if err := s.SaveStockExt(ctx, map[string][]ds.StockExt{"600519": {{Date: "2026-06-30", TotalMV: &mv}, {Date: "2026-12-30", TotalMV: &mv}}}); err != nil {
		t.Fatal(err)
	}
	if cov, err := s.ValuationCoverageAt(ctx, "2027-01-05"); err != nil || cov.Latest != "2026-12-30" {
		t.Errorf("最后估值日 = %q err=%v，应为 2026-12-30", cov.Latest, err)
	}
}

func TestCancelledMarketWriteReleasesRegistration(t *testing.T) {
	s, ctx := openTemp(t), t.Context()
	v := must(s.ScreenerBacktestVersion(ctx))(t)
	for _, end := range []int{-1, 0} {
		request, cancel := context.WithCancel(ctx)
		day := 0
		err := s.writeMarketChanges(request, &day, func(tx *sql.Tx) error {
			day = end
			cancel()
			return nil
		}, nil)
		cancel()
		if !errors.Is(err, context.Canceled) && !errors.Is(err, sql.ErrTxDone) {
			t.Fatal(err)
		}
		if got, err := s.ScreenerBacktestVersion(ctx); err != nil || got != v || s.AnalyticsVersionLost() {
			t.Fatalf("回滚后版本应可用且不变：%s %v", got, err)
		}
	}
}

// 行情库提交后任务被取消：版本号照样要加，否则按版本缓存的结果会一直是旧的。
func TestDataVersionSurvivesCancel(t *testing.T) {
	s := openTemp(t)
	before, err := s.screenerDataVersion(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := s.bumpScreenerDataVersion(ctx, 0); err != nil {
		t.Fatal(err)
	}
	if after, err := s.screenerDataVersion(context.Background()); err != nil || after == before {
		t.Errorf("版本号没有变：%s → %s err=%v", before, after, err)
	}
}

// 两种引擎判断“参与市场统计的 A 股代码”用的写法不同（正则 / 前缀清单），认的代码必须一样。普通版曾漏掉 302 开头的创业板。
func TestActiveMarketStockMatchesPattern(t *testing.T) {
	s := openTemp(t)
	want := regexp.MustCompile(`^(?:` + strings.Trim(activeMarketStockCode, `'`) + `)$`)
	for i := range 1000 {
		for _, code := range []string{fmt.Sprintf("%03d132", i), fmt.Sprintf("%03d13", i), fmt.Sprintf("%03dA32", i)} {
			var got bool
			if err := s.duck.QueryRow(`SELECT `+sqlActiveMarketStock("c")+` FROM (SELECT CAST(? AS VARCHAR) AS c) AS q`, code).Scan(&got); err != nil {
				t.Fatal(err)
			}
			if got != want.MatchString(code) {
				t.Fatalf("%s：得到 %v，应为 %v", code, got, !got)
			}
		}
	}
}

func TestScreenerMetadataDuringWrite(t *testing.T) {
	s := openTemp(t)
	// 后台占着唯一的写连接，选股通过 WAL 仍然读到上一份已提交的自选和行业。
	tx, err := s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec("INSERT INTO stock_watch(kind,code,added_at) VALUES ('stock','600000',1)"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if got, err := s.StockWatched(ctx); err != nil || len(got) != 0 {
		t.Fatalf("不能等待写入或读到未提交的自选：%v %v", got, err)
	}
	if _, err := s.BoardStamp(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AllPrimaryIndustries(ctx); err != nil {
		t.Fatal(err)
	}
}
