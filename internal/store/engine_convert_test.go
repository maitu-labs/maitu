package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 进度按“行数 × 列数”算；刚开始不估剩余时间；没做完最多写 99%。
func TestConvertMeter(t *testing.T) {
	now := time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)
	m := newConvertMeter("行情库", 1000)
	m.now, m.began = func() time.Time { return now }, now
	now = now.Add(2 * time.Second)
	if p := m.progress(100); p.Percent != 10 || p.Remaining != 0 {
		t.Fatalf("太早不应估剩余时间：%+v", p)
	}
	m.done = 200
	now = now.Add(58 * time.Second)
	if p := m.progress(50); p.Percent != 25 || p.Elapsed != time.Minute || p.Remaining != 3*time.Minute {
		t.Fatalf("进度不对：%+v", p)
	}
	if p := m.progress(5000); p.Percent != 99 {
		t.Fatalf("行数估少了也不能超过 99%%：%+v", p)
	}
	if p := newConvertMeter("盘口库", 0).progress(0); p.Percent != 0 || p.Remaining != 0 {
		t.Fatalf("空库：%+v", p)
	}

	var got []ConvertProgress
	prev := OnConvertProgress
	OnConvertProgress = func(p ConvertProgress) { got = append(got, p) }
	t.Cleanup(func() { OnConvertProgress = prev })
	m.step("stock_bar", 60)
	m.step("stock_bar", 70)
	now = now.Add(convertReportEvery)
	m.step("stock_bar", 80)
	if len(got) != 2 || got[1].Percent != 28 {
		t.Fatalf("一秒内不应重复报：%+v", got)
	}
}

func TestConvertDuration(t *testing.T) {
	for d, want := range map[time.Duration]string{
		time.Minute: "1 分钟", 125 * time.Second: "3 分钟", time.Hour: "1 小时", 64 * time.Minute: "1 小时 4 分钟",
	} {
		if got := convertDuration(d); got != want {
			t.Errorf("%v = %q，应为 %q", d, got, want)
		}
	}
}

func TestConvertProgressText(t *testing.T) {
	for _, c := range []struct {
		p    ConvertProgress
		want string
	}{
		{ConvertProgress{Library: "行情库", Percent: 3, Elapsed: 4 * time.Second}, "行情库已完成 3%，已用不到 1 分钟"},
		{ConvertProgress{Library: "行情库", Percent: 23, Elapsed: 61 * time.Second, Remaining: 200 * time.Second}, "行情库已完成 23%，已用 1 分钟，大约还要 4 分钟"},
		{ConvertProgress{Library: "盘口库", Percent: 90, Elapsed: 3 * time.Minute, Remaining: 20 * time.Second}, "盘口库已完成 90%，已用 3 分钟，还要不到 1 分钟"},
	} {
		if got := c.p.String(); got != c.want {
			t.Errorf("得到 %q，应为 %q", got, c.want)
		}
	}
}

// SQLite 同一列里可能混着整数、小数和文字：能无损转的转，转不了的报错，不悄悄改数。
func TestValueConverters(t *testing.T) {
	for _, c := range []struct {
		typ  string
		in   any
		want any // nil 表示应报错
	}{
		{"INTEGER", int64(20261224), int32(20261224)}, {"INTEGER", float64(7), int32(7)}, {"INTEGER", "12", int32(12)},
		{"INTEGER", int64(1) << 40, nil}, {"INTEGER", 1.5, nil}, {"INTEGER", "x", nil},
		{"BIGINT", int64(1700000000000), int64(1700000000000)},
		{"DOUBLE", int64(3), 3.0}, {"DOUBLE", 0.1, 0.1}, {"DOUBLE", "2.5", 2.5}, {"DOUBLE", "abc", nil},
		{"VARCHAR", "平安银行", "平安银行"}, {"VARCHAR", []byte("ab"), "ab"}, {"VARCHAR", int64(600000), "600000"}, {"VARCHAR", 0.5, "0.5"},
		{"VARCHAR", "前\x00后", "前\x00后"}, {"VARCHAR", "", ""}, {"VARCHAR", "坏\xff字", nil},
	} {
		got, err := converterFor(c.typ)(c.in)
		if raw, ok := got.([]byte); ok {
			got = string(raw)
		}
		if c.want == nil {
			if err == nil {
				t.Errorf("%s ← %v 应报错，得到 %v", c.typ, c.in, got)
			}
		} else if err != nil || got != c.want {
			t.Errorf("%s ← %v = %v %v，应为 %v", c.typ, c.in, got, err, c.want)
		}
	}
	if converterFor("TIMESTAMP") != nil {
		t.Error("不认识的类型应返回 nil，改走逐批写入")
	}
}

func openConvertPair(t *testing.T, ddl string) (src, dst *sql.DB) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "src.db")
	writeSQLiteFallbackFile(t, path, ddl)
	src, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { src.Close() })
	if dst, err = openAnalyticalDB(filepath.Join(dir, "dst.duckdb"), marketDB); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { dst.Close() })
	return src, dst
}

// 批量写入：跨过多次提交，空值、混合类型、打乱的主键顺序都要原样搬过去；进度最终走到底。
func TestConvertTableCopiesEveryRow(t *testing.T) {
	if AnalyticalEngine != "duckdb" {
		t.Skip("仅 DuckDB 版执行转换")
	}
	prev := appendCommitRows
	appendCommitRows = 1000
	t.Cleanup(func() { appendCommitRows = prev })
	ctx := context.Background()
	ddl := `CREATE TABLE q (code VARCHAR, d INTEGER, close DOUBLE, note VARCHAR, t BIGINT, PRIMARY KEY(code, d))`
	src, dst := openConvertPair(t, ddl)
	const n = 5123
	if _, err := src.Exec(`WITH RECURSIVE s(i) AS (SELECT 0 UNION ALL SELECT i+1 FROM s WHERE i<` + fmt.Sprint(n-1) + `)
		INSERT INTO q SELECT printf('%06d', (i*7919)%5123), 20260101+i%28, CASE WHEN i%5=0 THEN NULL WHEN i%5=1 THEN i ELSE i/7.0 END,
			CASE WHEN i%3=0 THEN NULL ELSE '备注'||i END, 1700000000000+i FROM s`); err != nil {
		t.Fatal(err)
	}
	if _, err := dst.Exec(ddl); err != nil {
		t.Fatal(err)
	}
	cols := []string{"code", "d", "close", "note", "t"}
	var last int64
	got, err := convertTable(ctx, src, dst, "q", cols, "行情库", func(rows int64) { last = rows })
	if err != nil || got != n || last != 4096 {
		t.Fatalf("搬了 %d 行，进度到 %d：%v", got, last, err)
	}
	read := func(db *sql.DB) string {
		rows, err := db.Query(`SELECT code, d, close, note, t FROM q ORDER BY code, d`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var b strings.Builder
		for rows.Next() {
			var code string
			var d, ts int64
			var c sql.NullFloat64
			var note sql.NullString
			if err := rows.Scan(&code, &d, &c, &note, &ts); err != nil {
				t.Fatal(err)
			}
			fmt.Fprintln(&b, code, d, c, note, ts)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	if read(src) != read(dst) {
		t.Fatal("内容不一致")
	}
	if _, err := dst.Exec(`INSERT INTO q(code,d) SELECT code,d FROM q LIMIT 1`); err == nil {
		t.Fatal("主键应当还在")
	}
}

// 文字里的 \x00 要整段保留（按 C 字符串写会丢掉后半截），空文字不变成空值，无穷大原样过去。
func TestConvertTableKeepsNULBytesAndInf(t *testing.T) {
	if AnalyticalEngine != "duckdb" {
		t.Skip("仅 DuckDB 版执行转换")
	}
	ctx := context.Background()
	ddl := `CREATE TABLE q (id INTEGER PRIMARY KEY, note VARCHAR, v DOUBLE)`
	src, dst := openConvertPair(t, ddl)
	if _, err := src.Exec(`INSERT INTO q VALUES (1, CAST(x'61006200' AS TEXT), 9e999), (2, '', -9e999), (3, '一段超过十二个字节、会存到堆上的文字'||char(0)||'尾巴', 0)`); err != nil {
		t.Fatal(err)
	}
	if _, err := dst.Exec(ddl); err != nil {
		t.Fatal(err)
	}
	if n, err := convertTable(ctx, src, dst, "q", []string{"id", "note", "v"}, "行情库", func(int64) {}); err != nil || n != 3 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	for id, want := range map[int]struct {
		note string
		v    float64
	}{1: {"a\x00b\x00", math.Inf(1)}, 2: {"", math.Inf(-1)}, 3: {"一段超过十二个字节、会存到堆上的文字\x00尾巴", 0}} {
		var note sql.NullString
		var v float64
		if err := dst.QueryRow(`SELECT note, v FROM q WHERE id=?`, id).Scan(&note, &v); err != nil || !note.Valid || note.String != want.note || v != want.v {
			t.Errorf("%d：得到 %q %v（%v），应为 %q %v", id, note.String, v, err, want.note, want.v)
		}
	}
}

// 主键重复：整张表报错，并认得出是数据本身的问题；原来是悄悄丢掉后面那行。
func TestConvertTableRejectsDuplicateKeys(t *testing.T) {
	if AnalyticalEngine != "duckdb" {
		t.Skip("仅 DuckDB 版执行转换")
	}
	src, dst := openConvertPair(t, `CREATE TABLE q (code VARCHAR, d INTEGER, v DOUBLE)`)
	if _, err := src.Exec(`INSERT INTO q VALUES ('600000',20261223,1),('600000',20261224,2),('600000',20261223,3)`); err != nil {
		t.Fatal(err)
	}
	if _, err := dst.Exec(`CREATE TABLE q (code VARCHAR, d INTEGER, v DOUBLE, PRIMARY KEY(code, d))`); err != nil {
		t.Fatal(err)
	}
	_, err := convertTable(context.Background(), src, dst, "q", []string{"code", "d", "v"}, "行情库", func(int64) {})
	if err == nil || !isConvertDataError(err) {
		t.Fatalf("主键重复应报错，并归为数据本身的问题：%v", err)
	}
	var n int
	if err := dst.QueryRow(`SELECT count(*) FROM q`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("没提交的部分应撤掉：%d %v", n, err)
	}
}

// 转换失败的提示：写明原因、原来的数据在哪、怎么换回普通版。数据本身的问题不叫人反复重试；已经转好的库要先移走。
func TestConvertFailureTellsHowToGoBack(t *testing.T) {
	dir := t.TempDir()
	market, tick := filepath.Join(dir, "market.duckdb"), filepath.Join(dir, "tick.duckdb")
	writeSQLiteFallbackFile(t, market+sqliteFallbackBackupSuffix, `CREATE TABLE a(x INTEGER)`)
	writeSQLiteFallbackFile(t, tick+sqliteFallbackBackupSuffix, `CREATE TABLE a(x INTEGER)`)
	fakeDuckDBFile(t, market)
	files := []analyticalFile{{path: market}, {path: tick}}
	bad := convertFailure(files, fmt.Errorf("表 pm_book: %w", &convertDataError{errors.New("第 2 行 v 列：“坏”不是数字")})).Error()
	for _, want := range []string{"第 2 行 v 列", "再启动还会在同一处失败", "原来的数据没有动", dir, "先移走 market.duckdb，",
		"market.duckdb.sqlite-fallback.bak 改名为 market.duckdb", "tick.duckdb.sqlite-fallback.bak 改名为 tick.duckdb", "普通版"} {
		if !strings.Contains(bad, want) {
			t.Errorf("缺少 %q：\n%s", want, bad)
		}
	}
	cause := errors.New("no space left on device")
	full := convertFailure(files, cause)
	if !errors.Is(full, cause) || !strings.Contains(full.Error(), "会从备份重新转换") || strings.Contains(full.Error(), "同一处失败") {
		t.Errorf("磁盘满应说明处理后会重新转：\n%s", full)
	}
}

func TestDropEmptyWAL(t *testing.T) {
	wal := filepath.Join(t.TempDir(), "a.wal")
	if err := dropEmptyWAL(wal); err != nil {
		t.Fatalf("没有 .wal 是正常的：%v", err)
	}
	if err := os.WriteFile(wal, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := dropEmptyWAL(wal); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(wal); !os.IsNotExist(err) {
		t.Fatal("空的 .wal 应清掉")
	}
	if err := os.WriteFile(wal, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := dropEmptyWAL(wal); err == nil {
		t.Fatal(".wal 里还有内容时不能当作转好了")
	}
}

// 坏数据从启动一路走到用户看到的提示：正式文件没有生成，备份完好，改回原名就能继续用普通版。
func TestOpenExplainsFailedConversion(t *testing.T) {
	if AnalyticalEngine != "duckdb" {
		t.Skip("仅 DuckDB 版执行转换")
	}
	mainPath := filepath.Join(t.TempDir(), "mt.db")
	market, tick := DefaultDuckPath(mainPath), DefaultTickDuckPath(mainPath)
	seedSQLiteFallbackFiles(t, market, tick)
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(market))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE stock_bar SET close='坏数据' WHERE code='000001'`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	st, err := Open(mainPath)
	if err == nil {
		st.Close()
		t.Fatal("坏数据应转换失败")
	}
	for _, want := range []string{"表 stock_bar", "close 列", "再启动还会在同一处失败", "market.duckdb.sqlite-fallback.bak 改名为 market.duckdb"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("缺少 %q：\n%v", want, err)
		}
	}
	if _, err := os.Stat(market); !os.IsNotExist(err) {
		t.Fatal("失败时不应生成正式文件")
	}
	if f, err := sniffAnalyticalFile(market + sqliteFallbackBackupSuffix); err != nil || f != analyticalFileSQLite {
		t.Fatalf("备份应完好：%v %v", f, err)
	}
}

// 有不认识的列类型时退回逐批写入，照样核对。
func TestConvertTableFallsBackForOtherTypes(t *testing.T) {
	if AnalyticalEngine != "duckdb" {
		t.Skip("仅 DuckDB 版执行转换")
	}
	ddl := `CREATE TABLE q (id INTEGER PRIMARY KEY, day DATE)`
	src, dst := openConvertPair(t, ddl)
	if _, err := src.Exec(`INSERT INTO q VALUES (1,'2026-12-24'),(2,NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err := dst.Exec(ddl); err != nil {
		t.Fatal(err)
	}
	if n, err := convertTable(context.Background(), src, dst, "q", []string{"id", "day"}, "行情库", func(int64) {}); err != nil || n != 2 {
		t.Fatalf("n=%d err=%v", n, err)
	}
}

// 写到一半出错：整张表报错，不留下没提交的半截；核对能发现少行和少值。
func TestConvertTableReportsBadValueAndMismatch(t *testing.T) {
	if AnalyticalEngine != "duckdb" {
		t.Skip("仅 DuckDB 版执行转换")
	}
	ctx := context.Background()
	ddl := `CREATE TABLE q (id INTEGER PRIMARY KEY, v DOUBLE)`
	src, dst := openConvertPair(t, ddl)
	if _, err := src.Exec(`INSERT INTO q VALUES (1,1.5),(2,'坏数据')`); err != nil {
		t.Fatal(err)
	}
	if _, err := dst.Exec(ddl); err != nil {
		t.Fatal(err)
	}
	_, err := convertTable(ctx, src, dst, "q", []string{"id", "v"}, "行情库", func(int64) {})
	if err == nil || !strings.Contains(err.Error(), "第 2 行 v 列") {
		t.Fatalf("应指出是哪一行哪一列：%v", err)
	}
	if _, err := dst.Exec(`INSERT INTO q VALUES (1,1.5),(2,NULL)`); err != nil {
		t.Fatalf("出错后连接应能继续用：%v", err)
	}
	cols := []string{"id", "v"}
	if err := verifyConverted(ctx, dst, "q", cols, []int64{2, 2, 1}); err != nil {
		t.Fatal(err)
	}
	if err := verifyConverted(ctx, dst, "q", cols, []int64{3, 3, 1}); err == nil || !strings.Contains(err.Error(), "读出 3 行，写进去 2 行") {
		t.Fatalf("少行应报错：%v", err)
	}
	if err := verifyConverted(ctx, dst, "q", cols, []int64{2, 2, 2}); err == nil || !strings.Contains(err.Error(), "v 列") {
		t.Fatalf("少值应报错：%v", err)
	}
}
