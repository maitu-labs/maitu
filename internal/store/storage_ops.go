package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	ds "market-thermometer/internal/datasource"
)

// SnapshotInfo 描述本地已导出的一个 Parquet 投研数据快照包。
type SnapshotInfo struct {
	Name      string         `json:"name"`
	CreatedAt string         `json:"createdAt"`
	Bytes     int64          `json:"bytes"`
	Tables    map[string]int `json:"tables"`
}

// CompactReport 是执行三库空间回收（SQLite VACUUM + DuckDB CHECKPOINT）的结果。
type CompactReport struct {
	BeforeBytes int64 `json:"beforeBytes"`
	AfterBytes  int64 `json:"afterBytes"`
	SavedBytes  int64 `json:"savedBytes"`
	ElapsedMs   int64 `json:"elapsedMs"`
	// Market 是行情库这次做了什么（Compact* 常量）；内存库为空。
	Market string `json:"market,omitempty"`
}

func (s *Store) totalStorageBytes() int64 {
	return fileWithWALSize(s.path) + fileWithWALSize(s.duckPath) + fileWithWALSize(s.tickPath)
}

// CompactStorage 对 SQLite 元数据库执行 VACUUM + WAL 截断，并对两个 DuckDB 库执行 CHECKPOINT 刷盘合并；
// 普通版的行情库是 SQLite，改成按主键聚簇存放并回收空间（clustered.go），全市场数据要十几分钟，期间可以看、不能写入新行情。
// 磁盘不够时返回 *DiskSpaceError，什么都不动。
func (s *Store) CompactStorage(ctx context.Context) (CompactReport, error) {
	began := time.Now()
	before := s.totalStorageBytes()
	onFile, sqliteMarket := !isMemoryPath(s.path), AnalyticalEngine != "duckdb" && !isMemoryPath(s.duckPath)
	var plan marketCompactPlan
	if sqliteMarket {
		// 从检查磁盘到整理完一直占着写锁：中间不能有大批写入把空间用掉。
		s.duckWriteMu.Lock()
		defer s.duckWriteMu.Unlock()
		var err error
		if plan, err = s.planMarketCompact(ctx); err != nil {
			return CompactReport{}, fmt.Errorf("整理行情库: %w", err)
		}
	}
	if onFile {
		need := plan.need + 2*fileWithWALSize(s.path)
		if free, ok := diskFree(filepath.Dir(s.path)); ok && free < need {
			return CompactReport{}, &DiskSpaceError{Need: need, Free: free}
		}
		restore, err := s.useDataDirForTemp(ctx)
		if err != nil {
			return CompactReport{}, fmt.Errorf("设置临时目录: %w", err)
		}
		defer restore()
	}

	market := ""
	if onFile {
		if _, err := s.db.ExecContext(ctx, `VACUUM`); err != nil {
			return CompactReport{}, fmt.Errorf("sqlite vacuum: %w", err)
		}
		_, _ = s.db.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`)
	}
	if AnalyticalEngine == "duckdb" {
		s.duckWriteMu.Lock()
		_, e1 := s.duck.ExecContext(ctx, `CHECKPOINT`)
		s.duckWriteMu.Unlock()
		if e1 != nil {
			return CompactReport{}, fmt.Errorf("market duckdb checkpoint: %w", e1)
		}
		s.tickWriteMu.Lock()
		_, e2 := s.tick.ExecContext(ctx, `CHECKPOINT`)
		s.tickWriteMu.Unlock()
		if e2 != nil {
			return CompactReport{}, fmt.Errorf("tick duckdb checkpoint: %w", e2)
		}
		market = CompactCheckpoint
	}
	if sqliteMarket {
		var err error
		if market, err = s.compactSQLiteMarket(ctx, plan); err != nil {
			return CompactReport{}, fmt.Errorf("整理行情库: %w", err)
		}
	}
	after := s.totalStorageBytes()
	saved := max(int64(0), before-after)
	return CompactReport{
		BeforeBytes: before,
		AfterBytes:  after,
		SavedBytes:  saved,
		ElapsedMs:   time.Since(began).Milliseconds(),
		Market:      market,
	}, nil
}

// PruneTickHistory 仅显式指定 0 时清空全部高频历史。
func (s *Store) PruneTickHistory(ctx context.Context, keepDays int, now time.Time) (int64, error) {
	var n int64
	var err error
	switch {
	case keepDays < 0:
		return 0, errors.New("保留天数不能为负数")
	case keepDays == 0:
		n, err = s.pruneTicks(ctx, "")
	default:
		n, err = s.PrunePMBooks(ctx, now.AddDate(0, 0, -keepDays).UnixMilli())
	}
	if err != nil {
		return n, err
	}
	if AnalyticalEngine == "duckdb" {
		s.tickWriteMu.Lock()
		_, _ = s.tick.ExecContext(ctx, `CHECKPOINT`)
		s.tickWriteMu.Unlock()
	}
	return n, nil
}

// BackupMetaTo 使用 SQLite VACUUM INTO 在线生成一份干净紧凑的元数据库备份文件（含配置、自选、组合、模拟盘、笔记、选股预设）。
func (s *Store) BackupMetaTo(ctx context.Context, dstFile string) error {
	if dir := filepath.Dir(dstFile); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	_ = os.Remove(dstFile)
	_, err := s.db.ExecContext(ctx, `VACUUM INTO ?`, filepath.ToSlash(dstFile))
	return err
}

func (s *Store) snapshotsDir() string {
	if s.path == "" || s.path == ":memory:" || strings.HasPrefix(s.path, "file::memory:") {
		return ""
	}
	return filepath.Join(filepath.Dir(s.path), "snapshots")
}

var reSnapshotName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{1,62}[A-Za-z0-9_-]$`)

func snapshotPath(root, name string) (string, error) {
	if !reSnapshotName.MatchString(name) {
		return "", errors.New("非法的快照包名称")
	}
	path := filepath.Join(root, name)
	rel, err := filepath.Rel(root, path)
	if err != nil || rel != name || rel == "." || !filepath.IsLocal(rel) {
		return "", errors.New("非法的快照包路径")
	}
	return path, nil
}

var parquetTables = []struct {
	name string
	pk   string
}{
	{"raw_metric", "metric, trade_date, source"},
	{"stock_bar", "code, d"},
	{"stock_daily_ext", "code, d"},
	{"breadth_count", "trade_date"},
	{"fund_nav", "code, d"},
	{"crypto_bar", "venue, market, symbol, interval, t"},
}

// ListSnapshots 列出本地 data/snapshots/ 下已导出的全部 Parquet 投研数据包。
func (s *Store) ListSnapshots() ([]SnapshotInfo, error) {
	root := s.snapshotsDir()
	if root == "" {
		return nil, nil
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	out := make([]SnapshotInfo, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() || !reSnapshotName.MatchString(e.Name()) {
			continue
		}
		dir := filepath.Join(root, e.Name())
		manifestPath := filepath.Join(dir, "manifest.json")
		raw, err := os.ReadFile(manifestPath)
		if err != nil {
			continue
		}
		var info SnapshotInfo
		if json.Unmarshal(raw, &info) != nil {
			continue
		}
		info.Name = e.Name()
		var sum int64
		if files, err := os.ReadDir(dir); err == nil {
			for _, f := range files {
				if st, err := f.Info(); err == nil {
					sum += st.Size()
				}
			}
		}
		info.Bytes = sum
		out = append(out, info)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt > out[j].CreatedAt })
	return out, nil
}

// SnapshotSupported 报告这个版本能不能导出、导入行情快照：普通版没有 DuckDB，写不了也读不了 Parquet。
const SnapshotSupported = AnalyticalEngine == "duckdb"

// errSnapshotNeedsDuckDB 直接显示给用户。
var errSnapshotNeedsDuckDB = errors.New("行情快照要用 DuckDB 版，现在运行的是普通版。换法：先备份 data 目录，再把镜像 :latest 换成 :latest-duckdb 重建容器，第一次启动会自动转换行情库；换过去以后不能直接换回来")

// ExportParquetSnapshot 利用 DuckDB 原生 ZSTD 压缩 Parquet 极速导出核心投研时序库快照。
func (s *Store) ExportParquetSnapshot(ctx context.Context, label string, now time.Time) (SnapshotInfo, error) {
	if !SnapshotSupported {
		return SnapshotInfo{}, errSnapshotNeedsDuckDB
	}
	root := s.snapshotsDir()
	if root == "" {
		return SnapshotInfo{}, errors.New("内存数据库不支持磁盘快照导出")
	}
	name := now.Format("20060102-150405")
	if clean := strings.TrimSpace(label); reSnapshotName.MatchString(clean) && reSnapshotName.MatchString(name+"-"+clean) {
		name = name + "-" + clean
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return SnapshotInfo{}, err
	}
	final := filepath.Join(root, name)
	if _, err := os.Lstat(final); !os.IsNotExist(err) {
		return SnapshotInfo{}, errors.New("快照包已存在或路径不可用")
	}
	dir, err := os.MkdirTemp(root, ".export-")
	if err != nil {
		return SnapshotInfo{}, err
	}
	defer os.RemoveAll(dir)
	tx, err := s.duck.BeginTx(ctx, nil)
	if err != nil {
		return SnapshotInfo{}, err
	}
	defer tx.Rollback()
	tables := map[string]int{}
	for _, tbl := range parquetTables {
		var cnt int
		if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+tbl.name).Scan(&cnt); err != nil {
			return SnapshotInfo{}, err
		}
		if cnt == 0 {
			continue
		}
		path := parquetPath(dir, tbl.name)
		if _, err := tx.ExecContext(ctx, "COPY "+tbl.name+" TO "+path+" (FORMAT PARQUET, COMPRESSION ZSTD)"); err != nil {
			return SnapshotInfo{}, fmt.Errorf("导出 %s 失败: %w", tbl.name, err)
		}
		if err := checkParquet(ctx, tx, tbl.name, path, cnt); err != nil {
			return SnapshotInfo{}, err
		}
		tables[tbl.name] = cnt
	}
	if err := tx.Commit(); err != nil {
		return SnapshotInfo{}, err
	}

	info := SnapshotInfo{
		Name:      name,
		CreatedAt: now.Format(time.RFC3339),
		Tables:    tables,
	}
	raw, _ := json.MarshalIndent(info, "", "  ")
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), raw, 0o644); err != nil {
		return SnapshotInfo{}, err
	}
	var sum int64
	if files, err := os.ReadDir(dir); err == nil {
		for _, f := range files {
			if st, err := f.Info(); err == nil {
				sum += st.Size()
			}
		}
	}
	info.Bytes = sum
	if err := os.Rename(dir, final); err != nil {
		return SnapshotInfo{}, err
	}
	return info, nil
}

func parquetPath(dir, table string) string {
	return "'" + strings.ReplaceAll(filepath.ToSlash(filepath.Join(dir, table+".parquet")), "'", "''") + "'"
}

// 快照只接受白名单中的表，按列名与类型校验，防止列顺序变化时把同类型的数据写错位置。
func checkParquet(ctx context.Context, tx *sql.Tx, table, path string, want int) error {
	var count int
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM read_parquet("+path+")").Scan(&count); err != nil {
		return fmt.Errorf("检查 %s 失败: %w", table, err)
	}
	if count != want {
		return fmt.Errorf("%s 行数与快照清单不符", table)
	}
	columns := func(from string) ([]*sql.ColumnType, error) {
		rows, err := tx.QueryContext(ctx, "SELECT * FROM "+from+" LIMIT 0")
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		return rows.ColumnTypes()
	}
	dst, err := columns(table)
	if err != nil {
		return err
	}
	src, err := columns("read_parquet(" + path + ")")
	if err != nil {
		return err
	}
	if len(src) != len(dst) {
		return fmt.Errorf("%s 列数不符", table)
	}
	for i, c := range src {
		if c.Name() != dst[i].Name() || c.DatabaseTypeName() != dst[i].DatabaseTypeName() {
			return fmt.Errorf("%s 第 %d 列与本地结构不符", table, i+1)
		}
	}
	return nil
}

type SnapshotImport struct {
	Imported map[string]int `json:"imported"`
	Skipped  map[string]int `json:"skipped"`
}

func (s *Store) ImportParquetSnapshot(ctx context.Context, name string, now time.Time) (map[string]int, error) {
	result, err := s.ImportSnapshot(ctx, name, now)
	return result.Imported, err
}

// ImportSnapshot 在同一事务中导入全部行情。元数据失败后可重导同一份快照补齐。
func (s *Store) ImportSnapshot(ctx context.Context, name string, now time.Time) (SnapshotImport, error) {
	var report SnapshotImport
	if !SnapshotSupported {
		return report, errSnapshotNeedsDuckDB
	}
	root := s.snapshotsDir()
	if root == "" {
		return report, errors.New("内存数据库不支持磁盘快照导入")
	}
	dir, err := snapshotPath(root, name)
	if err != nil {
		return report, err
	}
	raw, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	var info SnapshotInfo
	if err != nil || json.Unmarshal(raw, &info) != nil || info.Name != name || info.Tables == nil {
		return report, errors.New("快照包不存在或清单已损坏")
	}
	day := 0
	err = s.writeMarketChanges(ctx, &day, func(tx *sql.Tx) error {
		day = -1
		report, err = s.importSnapshotTables(ctx, tx, dir, info.Tables, &day)
		return err
	}, func() error {
		s.bumpData()
		if info.Tables["stock_bar"] > 0 {
			if err := s.syncSnapshotStocks(ctx, now); err != nil {
				day = 0 // 清单不完整，旧快照无法继续使用。
				return fmt.Errorf("行情已导入，证券清单未更新，请重新导入同一快照: %w", err)
			}
		}
		return nil
	})
	return report, err
}

func (s *Store) importSnapshotTables(ctx context.Context, tx *sql.Tx, dir string, tables map[string]int, day *int) (SnapshotImport, error) {
	result := SnapshotImport{map[string]int{}, map[string]int{}}
	checked := 0
	for _, tbl := range parquetTables {
		n, declared := tables[tbl.name]
		file, err := os.Lstat(filepath.Join(dir, tbl.name+".parquet"))
		if !declared && os.IsNotExist(err) {
			continue
		}
		if !declared || n <= 0 || err != nil || !file.Mode().IsRegular() {
			return result, fmt.Errorf("快照文件 %s 缺失或与清单不符", tbl.name)
		}
		if err := checkParquet(ctx, tx, tbl.name, parquetPath(dir, tbl.name), n); err != nil {
			return result, err
		}
		checked++
	}
	if checked != len(tables) {
		return result, errors.New("快照清单含有未知表")
	}
	for _, tbl := range parquetTables {
		n := tables[tbl.name]
		if n == 0 {
			continue
		}
		// 与下方 DO NOTHING 用同一组主键，只统计本次真正补进选股和回测的数据。
		path := parquetPath(dir, tbl.name)
		missing := " FROM read_parquet(" + path + ") p ANTI JOIN " + tbl.name + " b USING (" + tbl.pk + ")"
		var err error
		switch tbl.name {
		case "stock_bar":
			err = queueSnapshotTencent(ctx, tx, missing, day)
		case "stock_daily_ext":
			_, err = changedDays(ctx, tx, day, "SELECT COALESCE(MIN(p.d),-1)"+missing)
		case "raw_metric":
			_, err = changedDays(ctx, tx, day, `SELECT COALESCE(MIN(CAST(REPLACE(p.trade_date,'-','') AS INTEGER)),-1)`+missing+
				` WHERE p.metric=? OR (p.metric=? AND p.source='csindex')`, string(ds.CNHS300Close), string(ds.CNHS300TRClose))
		}
		if err != nil {
			return result, err
		}
		count := "SELECT COUNT(*) FROM " + tbl.name
		var before, after int
		if err := tx.QueryRowContext(ctx, count).Scan(&before); err != nil {
			return result, err
		}
		q := fmt.Sprintf("INSERT INTO %s SELECT * FROM read_parquet(%s) ON CONFLICT (%s) DO NOTHING", tbl.name, path, tbl.pk)
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return result, fmt.Errorf("导入 %s 失败: %w", tbl.name, err)
		}
		if err := tx.QueryRowContext(ctx, count).Scan(&after); err != nil {
			return result, err
		}
		result.Imported[tbl.name] = after - before
		result.Skipped[tbl.name] = n - (after - before)
	}
	return result, nil
}

// 只登记即将插入的腾讯日线。旧库扫描只做一次，重导时也不能覆盖正在核对的任务。
func queueSnapshotTencent(ctx context.Context, tx *sql.Tx, missing string, day *int) error {
	rows, err := tx.QueryContext(ctx, `SELECT CASE WHEN p.source='tencent' THEN p.code ELSE '' END, MIN(p.d)`+missing+" GROUP BY 1")
	if err != nil {
		return err
	}
	defer rows.Close()
	codes := map[string]int{}
	for rows.Next() {
		var code string
		var d int
		if err := rows.Scan(&code, &d); err != nil {
			return err
		}
		if code != "" {
			codes[code] = d
		}
		if *day < 0 || d < *day {
			*day = d
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return queueTencent(ctx, tx, codes)
}

func (s *Store) syncSnapshotStocks(ctx context.Context, now time.Time) error {
	rows, err := s.duckRead.QueryContext(ctx, "SELECT code, MAX(d) FROM stock_bar GROUP BY code")
	if err != nil {
		return err
	}
	defer rows.Close()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for rows.Next() {
		var code string
		var maxD int
		if err := rows.Scan(&code, &maxD); err != nil {
			return err
		}
		kind := "stock"
		if ds.IsExchangeFund(code) {
			kind = "fund"
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO stock_list(code,kind,delisted,last_date,source,updated_at)
 VALUES(?,?,0,?,'parquet',?) ON CONFLICT(code) DO UPDATE SET last_date=MAX(COALESCE(stock_list.last_date,0),excluded.last_date),updated_at=excluded.updated_at`, code, kind, maxD, ts(now)); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return tx.Commit()
}

// DeleteSnapshot 删除指定的本地 Parquet 快照包。
func (s *Store) DeleteSnapshot(name string) error {
	root := s.snapshotsDir()
	path, err := snapshotPath(root, name)
	if err != nil {
		return err
	}
	if root == "" {
		return nil
	}
	return os.RemoveAll(path)
}
