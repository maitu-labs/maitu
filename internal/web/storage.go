package web

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/store"
)

// storageState 返回三库冷热分层存储统计、高频盘口统计与本地 Parquet 快照列表。
func (s *Server) storageState(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	stats := s.store.EngineStats()
	tickStats, _ := s.store.PMBookStatsAll(ctx)
	backups, err := s.store.MigrationBackups()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "无法读取迁移备份列表")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"engineStats":      stats,
		"tickStats":        tickStats,
		"migrationBackups": backups,
	})
}

func (s *Server) storageCleanupBackups(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Names []string `json:"names"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "请选择要清理的迁移备份")
		return
	}
	report, err := s.store.CleanupMigrationBackups(req.Names)
	if err != nil {
		writeInternal(w, http.StatusBadRequest, err)
		return
	}
	s.audit(r.Context(), "storage.cleanup_backups", "migration", map[string]any{"deleted": report.Deleted, "bytes": report.Bytes, "failed": report.Failed})
	writeJSON(w, http.StatusOK, report)
}

// compactWait：整理超过这么久就先告诉页面“在后台继续”，不让请求一直挂到超时。
const compactWait = 100 * time.Second

// storageCompact 执行三库空间整理（SQLite VACUUM + DuckDB CHECKPOINT；普通版第一次整理还会改造行情库的存法，全市场数据要十来分钟）。
// 在后台跑完：页面中途关掉也不白做，程序退出时取消并退回原样。
func (s *Server) storageCompact(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if !s.compacting.CompareAndSwap(false, true) {
		writeJSON(w, http.StatusAccepted, map[string]any{"running": true})
		return
	}
	var rep store.CompactReport
	var err error
	done := make(chan struct{})
	if !s.goBackground(func(ctx context.Context) {
		defer close(done)
		defer s.compacting.Store(false)
		rep, err = s.store.CompactStorage(ctx)
		if err != nil {
			log.Printf("web: 整理存储失败：%v", err)
		}
	}) {
		s.compacting.Store(false)
		writeErr(w, http.StatusServiceUnavailable, "服务正在关闭")
		return
	}
	select {
	case <-done:
	case <-time.After(compactWait):
		writeJSON(w, http.StatusAccepted, map[string]any{"running": true})
		return
	case <-ctx.Done():
		return
	}
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	s.audit(ctx, "storage.compact", "all", map[string]any{"savedBytes": rep.SavedBytes, "elapsedMs": rep.ElapsedMs})
	writeJSON(w, http.StatusOK, map[string]any{
		"report":      rep,
		"engineStats": s.store.EngineStats(),
	})
}

// storagePruneTick 独立清理高频盘口库（tick.duckdb）历史数据。
func (s *Server) storagePruneTick(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var req struct {
		KeepDays int `json:"keepDays"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad request")
		return
	}
	deleted, err := s.store.PruneTickHistory(ctx, req.KeepDays, s.now())
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	s.audit(ctx, "storage.prune_tick", "tick.duckdb", map[string]any{"keepDays": req.KeepDays, "deleted": deleted})
	tickStats, _ := s.store.PMBookStatsAll(ctx)
	writeJSON(w, http.StatusOK, map[string]any{
		"deleted":     deleted,
		"engineStats": s.store.EngineStats(),
		"tickStats":   tickStats,
	})
}

// storageBackupMeta 在线生成并下载个人配置元数据库（mt.db）快照备份。
// 必须再次输入管理员口令；默认剔除 AI 密钥、推送渠道与会话等密钥数据，显式 includeSecrets 才导出完整库。
func (s *Server) storageBackupMeta(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var req struct {
		Password       string `json:"password"`
		IncludeSecrets bool   `json:"includeSecrets"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad request")
		return
	}
	if !s.verifyAdminPassword(w, r, req.Password, reauthPrompt) {
		return
	}
	tmpDir, err := os.MkdirTemp("", "mt-meta-backup-*")
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	defer os.RemoveAll(tmpDir)

	suffix := ""
	if req.IncludeSecrets {
		suffix = "-full"
	}
	fileName := fmt.Sprintf("maitu-meta-%s%s.db", s.now().In(ds.Shanghai).Format("20060102-150405"), suffix)
	dstFile := filepath.Join(tmpDir, fileName)
	backup := s.store.BackupMetaRedactedTo
	if req.IncludeSecrets {
		backup = s.store.BackupMetaTo
	}
	if err := backup(ctx, dstFile); err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	s.audit(ctx, "storage.backup_meta", fileName, map[string]any{"includeSecrets": req.IncludeSecrets})
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", fileName))
	w.Header().Set("Cache-Control", "no-store")
	http.ServeFile(w, r, dstFile)
}

// storageExportParquet 导出核心投研时序数据为压缩 Parquet 快照包。
func (s *Server) storageExportParquet(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var req struct {
		Label string `json:"label"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	info, err := s.store.ExportParquetSnapshot(ctx, strings.TrimSpace(req.Label), s.now().In(ds.Shanghai))
	if err != nil {
		writeInternal(w, http.StatusBadRequest, err)
		return
	}
	s.audit(ctx, "storage.export_parquet", info.Name, map[string]any{"bytes": info.Bytes, "tables": info.Tables})
	writeJSON(w, http.StatusOK, map[string]any{
		"snapshot":    info,
		"engineStats": s.store.EngineStats(),
	})
}

// storageImportParquet 从本地 Parquet 快照包极速导入时序数据并自动重算大盘温度。
func (s *Server) storageImportParquet(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var req struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.Name) == "" {
		writeErr(w, http.StatusBadRequest, "请指定要导入的快照包名称")
		return
	}
	imported, err := s.store.ImportParquetSnapshot(ctx, strings.TrimSpace(req.Name), s.now())
	if err != nil {
		writeInternal(w, http.StatusBadRequest, err)
		return
	}
	// 清空选股器缓存使新导入的数据立即生效
	s.invalidateScreenerCache()
	s.invalidateMarketBreadth()

	s.audit(ctx, "storage.import_parquet", req.Name, map[string]any{"imported": imported})
	writeJSON(w, http.StatusOK, map[string]any{
		"imported":    imported,
		"engineStats": s.store.EngineStats(),
	})
}

// storageDeleteSnapshot 删除指定的本地 Parquet 快照包。
func (s *Server) storageDeleteSnapshot(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.PathValue("name"))
	if err := s.store.DeleteSnapshot(name); err != nil {
		writeInternal(w, http.StatusBadRequest, err)
		return
	}
	s.audit(r.Context(), "storage.delete_snapshot", name, nil)
	writeJSON(w, http.StatusOK, map[string]any{"engineStats": s.store.EngineStats()})
}
