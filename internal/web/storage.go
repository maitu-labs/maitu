package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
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
		"compact":          s.compact.status(),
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

// compactWait：整理超过这么久就先告诉页面“在后台继续”，不让请求一直挂着；结果由 GET /api/storage 的 compact 查询。
var compactWait = 10 * time.Second

// compactStatus 是最近一次“整理空间”的状态：正在做、做完了（report）、还是没做成（error，可以直接给用户看）。
type compactStatus struct {
	State      string               `json:"state"` // running | done | failed；程序启动后还没整理过为空
	StartedAt  string               `json:"startedAt,omitempty"`
	FinishedAt string               `json:"finishedAt,omitempty"`
	Report     *store.CompactReport `json:"report,omitempty"`
	Error      string               `json:"error,omitempty"`
}

type compactJob struct {
	mu sync.Mutex
	st compactStatus
}

func (c *compactJob) status() compactStatus {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.st
}

// start 登记开始；已经在做时返回 false。
func (c *compactJob) start(now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.st.State == "running" {
		return false
	}
	c.st = compactStatus{State: "running", StartedAt: now.UTC().Format(time.RFC3339)}
	return true
}

func (c *compactJob) finish(now time.Time, rep store.CompactReport, errText string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.st.State, c.st.FinishedAt = "done", now.UTC().Format(time.RFC3339)
	if errText != "" {
		c.st.State, c.st.Error = "failed", errText
		return
	}
	c.st.Report = &rep
}

// compactErrorText 把整理失败的原因写成用户能看懂的话；细节在日志里。
func compactErrorText(err error) string {
	var space *store.DiskSpaceError
	switch {
	case errors.As(err, &space):
		return space.Error()
	case errors.Is(err, context.Canceled):
		return "程序退出，整理没有做完。数据没有丢，重新启动后再点一次即可"
	case store.IsDiskFull(err):
		return "整理到一半磁盘写满了，没有做完。数据没有丢，清理磁盘后再试"
	}
	return "整理没有做完，数据没有丢，可以再试一次；原因见程序日志"
}

// storageCompact 执行三库空间整理（SQLite VACUUM + DuckDB CHECKPOINT；普通版的旧库还会改造行情库的存法，全市场数据要十几分钟）。
// 在后台跑完：页面中途关掉也不白做，程序退出时取消并退回原样。很快做完就直接返回结果，否则返回 running，页面再查状态。
func (s *Server) storageCompact(w http.ResponseWriter, r *http.Request) {
	if !s.compact.start(s.now()) {
		writeJSON(w, http.StatusAccepted, map[string]any{"compact": s.compact.status()})
		return
	}
	done := make(chan struct{})
	if !s.goBackground(func(ctx context.Context) {
		defer close(done)
		rep, err := s.store.CompactStorage(ctx)
		detail, errText := map[string]any{"savedBytes": rep.SavedBytes, "elapsedMs": rep.ElapsedMs, "market": rep.Market}, ""
		if err != nil {
			log.Printf("web: 整理存储失败：%v", err)
			errText = compactErrorText(err)
			detail = map[string]any{"error": errText}
		}
		s.compact.finish(s.now(), rep, errText)
		s.audit(ctx, "storage.compact", "all", detail) // 页面不在了、程序正在退出，也要在操作记录里留下结果
	}) {
		s.compact.finish(s.now(), store.CompactReport{}, "服务正在关闭，没有开始整理")
		writeErr(w, http.StatusServiceUnavailable, "服务正在关闭")
		return
	}
	code := http.StatusOK
	select {
	case <-done:
	case <-time.After(compactWait):
		code = http.StatusAccepted
	case <-r.Context().Done():
		return
	}
	writeJSON(w, code, map[string]any{"compact": s.compact.status(), "engineStats": s.store.EngineStats()})
}

// storagePruneTick 独立清理高频盘口库（tick.duckdb）历史数据。
func (s *Server) storagePruneTick(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var req struct {
		KeepDays *int `json:"keepDays"`
	}
	if !decodeJSON(w, r, &req, 0) {
		return
	}
	if req.KeepDays == nil || *req.KeepDays < 0 {
		writeErr(w, http.StatusBadRequest, "请明确指定非负保留天数")
		return
	}
	deleted, err := s.store.PruneTickHistory(ctx, *req.KeepDays, s.now())
	if err != nil {
		writeInternal(w, http.StatusInternalServerError, err)
		return
	}
	s.audit(ctx, "storage.prune_tick", "tick.duckdb", map[string]any{"keepDays": *req.KeepDays, "deleted": deleted})
	tickStats, _ := s.store.PMBookStatsAll(ctx)
	writeJSON(w, http.StatusOK, map[string]any{
		"deleted":     deleted,
		"engineStats": s.store.EngineStats(),
		"tickStats":   tickStats,
	})
}

// storageBackupMeta 在线生成并下载个人配置元数据库（mt.db）快照备份。
// 必须再次输入登录口令；默认剔除 AI 密钥、推送渠道与会话等密钥数据，显式 includeSecrets 才导出完整库。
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
	result, err := s.store.ImportSnapshot(ctx, strings.TrimSpace(req.Name), s.now())
	if result.Imported != nil {
		// 行情已提交。跨库补齐元数据失败时也要使旧缓存失效。
		s.invalidateScreenerCache()
		s.invalidateMarketBreadth()
	}
	if err != nil {
		writeInternal(w, http.StatusBadRequest, err)
		return
	}

	s.audit(ctx, "storage.import_parquet", req.Name, map[string]any{"imported": result.Imported, "skipped": result.Skipped})
	writeJSON(w, http.StatusOK, map[string]any{
		"imported": result.Imported, "skipped": result.Skipped,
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
