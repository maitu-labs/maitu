package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"syscall"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// 普通版行情库里两张最大的表（日线、日线扩展）按主键 (code, d) 聚簇存放（SQLite 的 WITHOUT ROWID）。
// 普通的 SQLite 表把行按写入先后存，主键另放一份索引：同样的数据要多占约四成空间，取一只证券的连续几百天要在表里来回跳。
// 实测全市场 1,772 万行：3.2 GB → 2.3 GB，选股首次计算快约三分之一。
// 新建的库直接这样存；已有的库照常能用，由用户在“整理空间”里改造，不在启动时做（全市场要十几分钟）。读写语句不用区分两种存法。

const withoutRowid = " WITHOUT ROWID"

var clusteredTables = []string{"stock_bar", "stock_daily_ext"}

// clusteredSchema 给建表语句里的大表加上 WITHOUT ROWID。
func clusteredSchema(schema string) string {
	for _, table := range clusteredTables {
		start := strings.Index(schema, "CREATE TABLE IF NOT EXISTS "+table+" (")
		if start < 0 {
			continue
		}
		end := start + strings.Index(schema[start:], "\n);") + len("\n)")
		schema = schema[:end] + withoutRowid + schema[end:]
	}
	return schema
}

// 已经是新存法的库，空闲页同时达到这两个门槛才整库重写：为几兆空间重写两个多 GB、挡住写入十来分钟不值得。
const (
	vacuumMinFree  = 16 << 20
	vacuumMinRatio = 10 // 空闲页至少占文件的 1/10
)

// 行情库这次整理做了什么（CompactReport.Market）。
const (
	CompactClustered  = "clustered"  // 改成了新存法，并回收空间
	CompactVacuumed   = "vacuumed"   // 已是新存法，回收了空闲空间
	CompactSkipped    = "skipped"    // 已是新存法，没有值得回收的空间，没有重写
	CompactCheckpoint = "checkpoint" // DuckDB 版：合并落盘
)

// marketCompactPlan 是整理普通版行情库之前看到的情况。
type marketCompactPlan struct {
	legacy []string // 还是旧存法的表
	vacuum bool     // 要不要整库重写
	need   int64    // 预计要多占的磁盘
}

// planMarketCompact 判断要做什么、要多少磁盘。VACUUM 时 -wal 与临时文件各放一份整理后的行情库；旧存法的库搬表时主文件还会先变大。
// 全量实测旧存法 3,079 MB 的库（整理后 2,179 MB）最多多占约 5.6 GB，是原数据量的 1.8 倍；新存法的库是 2 倍。统一按 2.1 倍算。
func (s *Store) planMarketCompact(ctx context.Context) (p marketCompactPlan, err error) {
	for _, table := range clusteredTables {
		var ddl string
		if err := s.duck.QueryRowContext(ctx, `SELECT sql FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&ddl); err != nil {
			return p, err
		}
		if !strings.HasSuffix(ddl, withoutRowid) {
			p.legacy = append(p.legacy, table)
		}
	}
	var pageSize, pages, free int64
	for _, q := range []struct {
		pragma string
		dst    *int64
	}{{"page_size", &pageSize}, {"page_count", &pages}, {"freelist_count", &free}} {
		if err := s.duck.QueryRowContext(ctx, `PRAGMA `+q.pragma).Scan(q.dst); err != nil {
			return p, err
		}
	}
	live := (pages - free) * pageSize
	switch {
	case len(p.legacy) > 0:
		p.vacuum = true
	case free*pageSize >= vacuumMinFree && free*vacuumMinRatio >= pages:
		p.vacuum = true
	}
	if p.vacuum {
		p.need = live * 21 / 10
	}
	return p, nil
}

// compactSQLiteMarket 把还是旧存法的大表改成聚簇存放，再回收空间；调用方持有写锁。每张表在一个事务里换：
// 中途失败、取消或断电都会退回原样，已经换好的表不受影响，下次整理接着做剩下的。
func (s *Store) compactSQLiteMarket(ctx context.Context, p marketCompactPlan) (string, error) {
	if !p.vacuum {
		return CompactSkipped, nil
	}
	for _, table := range p.legacy {
		if err := clusterSQLiteTable(ctx, s.duck, table); err != nil {
			return "", fmt.Errorf("%s: %w", table, err)
		}
	}
	if _, err := s.duck.ExecContext(ctx, `VACUUM`); err != nil {
		return "", err
	}
	if _, err := s.duck.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		return "", err
	}
	if len(p.legacy) > 0 {
		return CompactClustered, nil
	}
	return CompactVacuumed, nil
}

// clusterSQLiteTable 按原来的列与约束新建聚簇表，按主键顺序搬过去后换名。
func clusterSQLiteTable(ctx context.Context, db *sql.DB, table string) error {
	var ddl string
	if err := db.QueryRowContext(ctx, `SELECT sql FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&ddl); err != nil {
		return err
	}
	cols, err := sqliteTableColumns(ctx, db, table)
	if err != nil {
		return err
	}
	list, tmp := strings.Join(cols, ","), table+"_clustered"
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, q := range []string{
		`CREATE TABLE ` + tmp + ` ` + ddl[strings.Index(ddl, "("):] + withoutRowid,
		`INSERT INTO ` + tmp + `(` + list + `) SELECT ` + list + ` FROM ` + table + ` ORDER BY code, d`,
		`DROP TABLE ` + table,
		`ALTER TABLE ` + tmp + ` RENAME TO ` + table,
	} {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// DiskSpaceError：剩余磁盘不够整理，什么都没有动。Error() 直接给用户看。
type DiskSpaceError struct{ Need, Free int64 }

func (e *DiskSpaceError) Error() string {
	gb := func(n int64) string { return fmt.Sprintf("%.1f GB", float64(n)/(1<<30)) }
	return fmt.Sprintf("磁盘空间不够，没有开始整理，数据没有动：大约需要空出 %s，现在剩 %s，还差 %s。清理磁盘后再试", gb(e.Need), gb(e.Free), gb(e.Need-e.Free))
}

// diskFree 返回目录所在磁盘的可用空间；系统不支持查询时 ok=false。测试会替换它。
var diskFree = diskFreeBytes

// useDataDirForTemp 让 SQLite 的临时文件写在数据目录，返回还原函数。默认写系统临时目录：容器里那是 /tmp，不在数据卷上，
// VACUUM 要在那里放一整份行情库，检查过数据盘的空间也没有用。这个设置对整个进程生效（SQLite 内部有锁），
// 所以只在整理期间用，做完必须还原，不影响其他查询。
func (s *Store) useDataDirForTemp(ctx context.Context) (restore func(), err error) {
	set := func(ctx context.Context, dir string) error {
		_, err := s.db.ExecContext(ctx, `PRAGMA temp_store_directory='`+strings.ReplaceAll(dir, "'", "''")+`'`)
		return err
	}
	if err := set(ctx, filepath.ToSlash(filepath.Dir(s.path))); err != nil {
		return nil, err
	}
	return func() { _ = set(context.WithoutCancel(ctx), "") }, nil
}

// IsDiskFull 判断错误是不是磁盘写满。
func IsDiskFull(err error) bool {
	var se *sqlite.Error
	return errors.Is(err, syscall.ENOSPC) || errors.As(err, &se) && se.Code()&0xff == sqlite3.SQLITE_FULL
}
