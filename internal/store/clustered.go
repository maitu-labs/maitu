package store

import (
	"context"
	"fmt"
	"strings"
)

// 普通版行情库里两张最大的表（日线、日线扩展）按主键 (code, d) 聚簇存放（SQLite 的 WITHOUT ROWID）。
// 普通的 SQLite 表把行按写入先后存，主键另放一份索引：同样的数据要多占约四成空间，取一只证券的连续几百天要在表里来回跳。
// 实测全市场 1,772 万行：3.2 GB → 2.3 GB，选股首次计算快约三分之一。
// 新建的库直接这样存；已有的库照常能用，由用户在“整理存储”里改造，不在启动时做（全市场要六七分钟）。读写语句不用区分两种存法。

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

// compactSQLiteMarket 把还是旧存法的大表改成聚簇存放，再回收空间。每张表在一个事务里换：
// 中途失败、取消或断电都会退回原样；磁盘要能再放下一份行情库。
func (s *Store) compactSQLiteMarket(ctx context.Context) error {
	s.duckWriteMu.Lock()
	defer s.duckWriteMu.Unlock()
	for _, table := range clusteredTables {
		var ddl string
		if err := s.duck.QueryRowContext(ctx, `SELECT sql FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&ddl); err != nil {
			return err
		}
		if strings.HasSuffix(ddl, withoutRowid) {
			continue
		}
		cols, err := sqliteTableColumns(ctx, s.duck, table)
		if err != nil {
			return err
		}
		if err := s.clusterTable(ctx, table, ddl[strings.Index(ddl, "("):], strings.Join(cols, ",")); err != nil {
			return fmt.Errorf("%s: %w", table, err)
		}
	}
	if _, err := s.duck.ExecContext(ctx, `VACUUM`); err != nil {
		return err
	}
	_, err := s.duck.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`)
	return err
}

// clusterTable 用 columns（建表语句里括号起的部分）新建聚簇表，按主键顺序搬过去后换名。
func (s *Store) clusterTable(ctx context.Context, table, columns, list string) error {
	tx, err := s.duck.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	tmp := table + "_clustered"
	for _, q := range []string{
		`CREATE TABLE ` + tmp + ` ` + columns + withoutRowid,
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
