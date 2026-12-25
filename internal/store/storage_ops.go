package store

import (
	"context"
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

// PruneTickHistory 清理高频盘口库（tick.duckdb）中指定保留天数之前的数据；keepDays <= 0 时清空全部高频历史。
func (s *Store) PruneTickHistory(ctx context.Context, keepDays int, now time.Time) (int64, error) {
	var deleted int64
	if keepDays <= 0 {
		s.tickWriteMu.Lock()
		r, err := s.tick.ExecContext(ctx, `DELETE FROM pm_book`)
		if err == nil {
			deleted, _ = r.RowsAffected()
			_, _ = s.tick.ExecContext(ctx, `DELETE FROM pm_spot`)
			_, _ = s.tick.ExecContext(ctx, `DELETE FROM pm_book_token`)
			if AnalyticalEngine == "duckdb" {
				_, _ = s.tick.ExecContext(ctx, `CHECKPOINT`)
			}
		}
		s.tickWriteMu.Unlock()
		return deleted, err
	}
	cutoffMs := now.AddDate(0, 0, -keepDays).UnixMilli()
	n, err := s.PrunePMBooks(ctx, cutoffMs)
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
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return SnapshotInfo{}, err
	}

	tables := map[string]int{}
	for _, tbl := range parquetTables {
		var cnt int
		if err := s.duckRead.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+tbl.name).Scan(&cnt); err != nil || cnt == 0 {
			continue
		}
		outFile := filepath.ToSlash(filepath.Join(dir, tbl.name+".parquet"))
		escaped := strings.ReplaceAll(outFile, "'", "''")
		q := fmt.Sprintf("COPY %s TO '%s' (FORMAT PARQUET, COMPRESSION ZSTD)", tbl.name, escaped)
		if _, err := s.duck.ExecContext(ctx, q); err != nil {
			_ = os.RemoveAll(dir)
			return SnapshotInfo{}, fmt.Errorf("导出 %s 失败: %w", tbl.name, err)
		}
		tables[tbl.name] = cnt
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
	return info, nil
}

// ImportParquetSnapshot 从本地 data/snapshots/<name> 快速导入 Parquet 数据包并自动补齐证券列表元数据。
func (s *Store) ImportParquetSnapshot(ctx context.Context, name string, now time.Time) (imported map[string]int, err error) {
	if !SnapshotSupported {
		return nil, errSnapshotNeedsDuckDB
	}
	root := s.snapshotsDir()
	if root == "" {
		return nil, errors.New("内存数据库不支持磁盘快照导入")
	}
	dir, err := snapshotPath(root, name)
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(filepath.Join(dir, "manifest.json")); err != nil {
		return nil, errors.New("快照包不存在或已损坏")
	}

	s.duckWriteMu.Lock()
	defer s.duckWriteMu.Unlock()

	imported = map[string]int{}
	// 各表独立提交，后续导入失败也要让已写入的日线或估值生效。
	changed := false
	defer func() {
		if changed {
			err = errors.Join(err, s.bumpScreenerDataVersion(ctx, 0))
		}
	}()
	for _, tbl := range parquetTables {
		pFile := filepath.Join(dir, tbl.name+".parquet")
		if _, err := os.Stat(pFile); err != nil {
			continue
		}
		escaped := strings.ReplaceAll(filepath.ToSlash(pFile), "'", "''")
		q := fmt.Sprintf("INSERT INTO %s SELECT * FROM read_parquet('%s') ON CONFLICT (%s) DO NOTHING", tbl.name, escaped, tbl.pk)
		if _, err := s.duck.ExecContext(ctx, q); err != nil {
			return imported, fmt.Errorf("导入 %s 失败: %w", tbl.name, err)
		}
		if tbl.name == "stock_bar" || tbl.name == "stock_daily_ext" {
			changed = true
		}
		var cnt int
		_ = s.duckRead.QueryRowContext(ctx, fmt.Sprintf("SELECT COUNT(*) FROM read_parquet('%s')", escaped)).Scan(&cnt)
		imported[tbl.name] = cnt
	}

	// 若导入了 stock_bar，自动同步更新 SQLite stock_list 的最新交易日，确保选股器立即可用
	if imported["stock_bar"] > 0 {
		rows, err := s.duckRead.QueryContext(ctx, `SELECT code, MAX(d) FROM stock_bar GROUP BY code`)
		if err == nil {
			tx, txErr := s.db.BeginTx(ctx, nil)
			if txErr == nil {
				nowStr := ts(now)
				for rows.Next() {
					var code string
					var maxD int
					if rows.Scan(&code, &maxD) == nil {
						kind := "stock"
						if ds.IsExchangeFund(code) {
							kind = "fund"
						}
						_, _ = tx.ExecContext(ctx, `INSERT INTO stock_list(code,kind,delisted,last_date,source,updated_at)
							VALUES(?,?,0,?,'parquet',?)
							ON CONFLICT(code) DO UPDATE SET last_date=MAX(COALESCE(stock_list.last_date,0), excluded.last_date), updated_at=excluded.updated_at`,
							code, kind, maxD, nowStr)
					}
				}
				_ = tx.Commit()
			}
			rows.Close()
		}
	}
	_, _ = s.duck.ExecContext(ctx, `CHECKPOINT`)
	return imported, nil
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
