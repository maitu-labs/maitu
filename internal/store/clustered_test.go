package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"slices"
	"strings"
	"testing"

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

	ctx, path := context.Background(), filepath.Join(t.TempDir(), "mt.db")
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

	for range 2 { // 第二次整理时已是聚簇，应照常成功
		if _, err := s.CompactStorage(ctx); err != nil {
			t.Fatal(err)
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
	if s, err = Open(path); err != nil {
		t.Fatal(err)
	}
	if got := len(dump()); got < len(before) || got > len(before)+1 {
		t.Errorf("重新打开后 %d 行，应为 %d 行左右", got, len(before))
	}
}
