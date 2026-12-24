package store

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
)

func tableDDL(t *testing.T, db *sql.DB, table string) string {
	t.Helper()
	var ddl string
	if err := db.QueryRow(`SELECT sql FROM sqlite_master WHERE name=?`, table).Scan(&ddl); err != nil {
		t.Fatal(err)
	}
	return ddl
}

// openLegacyMarket 打开一个两张大表还是旧存法的库。
func openLegacyMarket(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "mt.db")
	old, err := sql.Open("sqlite", "file:"+filepath.ToSlash(DefaultDuckPath(path)))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.Exec(duckSchema); err != nil {
		t.Fatal(err)
	}
	old.Close()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	return s, path
}

// 新建的库直接聚簇；旧存法的库照常打开、读写，不自动改造；整理存储后变成聚簇，数据一行不少。
func TestClusteredMarketTables(t *testing.T) {
	if duckDialect() {
		t.Skip("只针对普通版的 SQLite 行情库")
	}
	fresh := openTemp(t)
	for _, table := range clusteredTables {
		if !strings.HasSuffix(tableDDL(t, fresh.duck, table), withoutRowid) {
			t.Errorf("新库的 %s 没有聚簇存放", table)
		}
	}

	ctx := context.Background()
	s, path := openLegacyMarket(t)
	defer func() { s.Close() }()
	seedDays(t, s)
	dump := func() []string {
		return append(column(t, s.duckRead, `SELECT code||'|'||d||'|'||close||'|'||mult||'|'||source FROM stock_bar`),
			column(t, s.duckRead, `SELECT code||'|'||d||'|'||open||'|'||COALESCE(pe_ttm,'空')||'|'||volume||'|'||amount FROM stock_daily_ext`)...)
	}
	before := dump()
	if strings.HasSuffix(tableDDL(t, s.duck, "stock_bar"), withoutRowid) {
		t.Fatal("启动时不应自动改造旧库")
	}

	// 取消的整理退回原样
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := s.CompactStorage(canceled); err == nil {
		t.Error("已取消的整理应报错")
	}
	if !slices.Equal(dump(), before) {
		t.Error("取消后数据变了")
	}

	for _, want := range []string{CompactClustered, CompactSkipped} { // 第二次已是新存法、没有空闲空间，不该再整库重写
		rep, err := s.CompactStorage(ctx)
		if err != nil || rep.Market != want {
			t.Fatalf("整理结果 %q err=%v，应为 %q", rep.Market, err, want)
		}
		for _, table := range clusteredTables {
			if ddl := tableDDL(t, s.duck, table); !strings.HasSuffix(ddl, withoutRowid) || strings.Contains(ddl, "_clustered") {
				t.Errorf("整理后的 %s：%s", table, ddl)
			}
		}
		if got := dump(); len(before) == 0 || !slices.Equal(got, before) {
			t.Errorf("整理后 %d 行，应为 %d 行", len(got), len(before))
		}
	}
	// 改造后照常覆盖写入，重新打开也正常
	if err := s.SaveStockBars(ctx, "t", map[string][]ds.StockBar{"600519": {{Date: "2025-02-13", Close: 99, Mult: 1}}}); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	var err error
	if s, err = Open(path); err != nil {
		t.Fatal(err)
	}
	if got := len(dump()); got < len(before) || got > len(before)+1 {
		t.Errorf("重新打开后 %d 行，应为 %d 行左右", got, len(before))
	}
}

const fillBars = `WITH RECURSIVE n(i) AS (SELECT 0 UNION ALL SELECT i+1 FROM n WHERE i<?)
	INSERT INTO stock_bar(code,d,close,mult,source) SELECT printf('%06d', i/500), 20200101+i%500, i*0.01, 1, 'fill' FROM n`

// 磁盘不够时一开始就拒绝，说清还差多少，什么都不动；空间够时临时文件也写在数据目录。
func TestCompactChecksDisk(t *testing.T) {
	if duckDialect() {
		t.Skip("只针对普通版的 SQLite 行情库")
	}
	ctx := context.Background()
	s, path := openLegacyMarket(t)
	defer s.Close()
	if _, err := s.duck.Exec(fillBars, 50_000); err != nil {
		t.Fatal(err)
	}
	real := diskFree
	defer func() { diskFree = real }()
	var asked string
	diskFree = func(dir string) (int64, bool) { asked = dir; return 1 << 20, true }
	_, err := s.CompactStorage(ctx)
	var space *DiskSpaceError
	if !errors.As(err, &space) || space.Need <= space.Free || !strings.Contains(err.Error(), "还差") {
		t.Fatalf("应因磁盘不够拒绝，得到 %v", err)
	}
	if asked != filepath.Dir(path) {
		t.Errorf("查的是 %s 的空间，应为数据目录 %s", asked, filepath.Dir(path))
	}
	if strings.HasSuffix(tableDDL(t, s.duck, "stock_bar"), withoutRowid) {
		t.Error("拒绝以后不该改动行情库")
	}
	st, _ := os.Stat(s.duckPath)
	if space.Need < st.Size() {
		t.Errorf("要求的空间 %d 少于行情库本身 %d", space.Need, st.Size())
	}
	diskFree = real
	if rep, err := s.CompactStorage(ctx); err != nil || rep.Market != CompactClustered {
		t.Fatalf("空间够时应能整理：%+v %v", rep, err)
	}
	// 临时目录对整个进程生效：整理期间是数据目录，做完要还原，不能影响之后的查询。
	tempDir := func() string { return strings.Join(column(t, s.db, `PRAGMA temp_store_directory`), "") }
	if got := tempDir(); got != "" {
		t.Errorf("整理完临时目录还是 %q，应已还原", got)
	}
	restore, err := s.useDataDirForTemp(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := tempDir(); got != filepath.ToSlash(filepath.Dir(path)) {
		t.Errorf("整理期间的临时目录 = %q，应为数据目录", got)
	}
	restore()
	if got := tempDir(); got != "" {
		t.Errorf("还原后临时目录 = %q", got)
	}
	if free, ok := real(filepath.Dir(path)); !ok || free <= 0 {
		t.Errorf("查不到可用空间：%d %v", free, ok)
	}
}

// 已是新存法的库：删掉一大块数据后才值得重写，重写后数据不变、文件变小。
func TestCompactVacuumsOnlyWhenWorthIt(t *testing.T) {
	if duckDialect() {
		t.Skip("只针对普通版的 SQLite 行情库")
	}
	s, ctx := openTemp(t), context.Background()
	if _, err := s.duck.Exec(fillBars, 700_000); err != nil {
		t.Fatal(err)
	}
	if rep, err := s.CompactStorage(ctx); err != nil || rep.Market != CompactSkipped {
		t.Fatalf("没有空闲空间时不该重写：%+v %v", rep, err)
	}
	if _, err := s.duck.Exec(`DELETE FROM stock_bar WHERE code>='000200'`); err != nil {
		t.Fatal(err)
	}
	rep, err := s.CompactStorage(ctx)
	if err != nil || rep.Market != CompactVacuumed || rep.SavedBytes < vacuumMinFree {
		t.Fatalf("删掉大半数据后应收回空间：%+v %v", rep, err)
	}
	var n int
	if err := s.duckRead.QueryRow(`SELECT COUNT(*) FROM stock_bar`).Scan(&n); err != nil || n != 100_000 {
		t.Errorf("剩 %d 行 err=%v，应为 100000 行", n, err)
	}
}

// 复制到一半取消：退回原表，一行不少，也不留下半张新表；再整理一次能做完。
func TestCompactCanceledMidCopy(t *testing.T) {
	if duckDialect() {
		t.Skip("只针对普通版的 SQLite 行情库")
	}
	s, _ := openLegacyMarket(t)
	defer s.Close()
	if _, err := s.duck.Exec(fillBars, 500_000); err != nil {
		t.Fatal(err)
	}
	if _, err := s.duck.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		t.Fatal(err)
	}
	check := func() string {
		t.Helper()
		return strings.Join(column(t, s.duckRead, `SELECT COUNT(*)||'|'||SUM(d)||'|'||TOTAL(close) FROM stock_bar`), "")
	}
	before, ddl := check(), tableDDL(t, s.duck, "stock_bar")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	copying := make(chan bool, 1)
	go func() { // -wal 涨起来说明新表已经写出去一部分，这时取消
		for range 60_000 {
			if st, err := os.Stat(s.duckPath + "-wal"); err == nil && st.Size() > 3<<20 {
				copying <- true
				cancel()
				return
			}
			time.Sleep(time.Millisecond)
		}
		copying <- false
	}()
	if _, err := s.CompactStorage(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("复制途中取消应报取消，得到 %v", err)
	}
	if !<-copying {
		t.Fatal("没有等到复制开始")
	}
	if got := check(); got != before {
		t.Errorf("取消后数据变了：%s → %s", before, got)
	}
	if got := tableDDL(t, s.duck, "stock_bar"); got != ddl {
		t.Errorf("取消后建表语句变了：%s", got)
	}
	if left := column(t, s.duckRead, `SELECT name FROM sqlite_master WHERE name LIKE '%_clustered'`); len(left) != 0 {
		t.Errorf("留下了没做完的表：%v", left)
	}
	if rep, err := s.CompactStorage(context.Background()); err != nil || rep.Market != CompactClustered || check() != before {
		t.Errorf("再整理一次：%+v %v", rep, err)
	}
}
