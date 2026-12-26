package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"market-thermometer/internal/config"
	ds "market-thermometer/internal/datasource"
)

// 本文件为 mt doctor 提供只读诊断：不调用 Open（Open 会建库、跑迁移、转换分析库文件，
// CGO=1 时还会和运行中的 serve 争 DuckDB 文件锁），只读文件头与 mt.db 的少量元数据。

// AnalyticalPaths 按与 OpenWithTick 相同的规则推导投研主库与高频盘口库路径。
func AnalyticalPaths(path, tickOverride string) (duckPath, tickPath string) {
	duckPath = DefaultDuckPath(path)
	tickPath = DefaultTickDuckPath(path)
	if strings.HasSuffix(strings.ToLower(strings.TrimSpace(tickOverride)), ".duckdb") {
		tickPath = strings.TrimSpace(tickOverride)
	}
	return duckPath, tickPath
}

func explicitLegacyTick(override string) string {
	path := strings.TrimSpace(override)
	if strings.HasSuffix(strings.ToLower(path), ".duckdb") {
		return ""
	}
	return path
}

// 旧程序迁移后会把默认文件改名，配置却可能仍指向原来的路径。
// 必须有完成标记和可识别的目标文件，不能因为旁边有个备份就忽略新来源缺失。
func legacyTickCompleted(path, legacy, target string) bool {
	abs, err := filepath.Abs(legacy)
	if err != nil {
		return false
	}
	if f, err := sniffAnalyticalFile(target); err != nil || f == analyticalFileUnknown {
		return false
	}
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path)+"?mode=ro")
	if err != nil {
		return false
	}
	defer db.Close()
	var source string
	var complete bool
	err = db.QueryRow(`SELECT
  COALESCE((SELECT value FROM meta WHERE key=?),''),
  (SELECT value FROM meta WHERE key=?)='1' AND
  (SELECT value FROM meta WHERE key=?)='1' AND
  NOT EXISTS(SELECT 1 FROM meta WHERE key=? AND value='1')`,
		"duckdb.legacy_tick_source", "duckdb.migrated_v1", "duckdb.tick_split_v1", "duckdb.legacy_tick_pending").Scan(&source, &complete)
	if err != nil || !complete {
		return false
	}
	if source != "" {
		return source == abs
	}
	def, err := filepath.Abs(DefaultLegacyTickSQLitePath(path))
	if err != nil || abs != def {
		return false
	}
	f, err := sniffAnalyticalFile(abs + ".migrated.bak")
	return err == nil && f == analyticalFileSQLite
}

// 诊断状态，与 internal/doctor 的状态取值一致。
const (
	DiagOK   = "ok"
	DiagWarn = "warn"
	DiagFail = "fail"
)

// FileDiagnosis 是单个数据文件的检查结果。
type FileDiagnosis struct {
	Role   string `json:"role"` // meta / market / tick
	Path   string `json:"path"`
	Exists bool   `json:"exists"`
	Bytes  int64  `json:"bytes"`  // 含 WAL
	Format string `json:"format"` // sqlite / duckdb / unknown
	Status string `json:"status"`
	Detail string `json:"detail"`
}

// DiagnoseFiles 检查三库文件是否存在、文件格式与当前分析引擎（AnalyticalEngine）是否匹配，
// 以及有没有上次转换遗留的备份或半成品。读文件头，指定的旧盘口库缺失时只读查询元库的迁移记录。
func DiagnoseFiles(path, tickOverride string) []FileDiagnosis {
	duckPath, tickPath := AnalyticalPaths(path, tickOverride)
	out := []FileDiagnosis{diagnoseMetaFile(path)}
	for _, f := range []struct{ role, path string }{{"market", duckPath}, {"tick", tickPath}} {
		out = append(out, diagnoseAnalyticalFile(f.role, f.path))
	}
	if legacy := explicitLegacyTick(tickOverride); legacy != "" {
		d := diagnoseMetaFile(legacy)
		d.Role = "legacy-tick"
		if !d.Exists && d.Status == DiagWarn {
			if legacyTickCompleted(path, legacy, tickPath) {
				d.Status, d.Detail = DiagOK, "指定的旧盘口库已迁移，可移除 -tick-db 配置"
			} else {
				d.Status, d.Detail = DiagFail, "未找到指定的旧盘口库，请核对 -tick-db 配置"
			}
		}
		out = append(out, d)
	}
	return out
}

func diagnoseMetaFile(path string) FileDiagnosis {
	d := FileDiagnosis{Role: "meta", Path: path, Format: analyticalFileUnknown.String()}
	exists, err := fileExists(path)
	if err != nil {
		d.Status, d.Detail = DiagFail, "无法读取："+err.Error()
		return d
	}
	if !exists {
		d.Status, d.Detail = DiagWarn, "不存在：首次运行 mt serve 时会创建"
		return d
	}
	d.Exists, d.Bytes = true, fileWithWALSize(path)
	format, err := sniffAnalyticalFile(path)
	if err != nil {
		d.Status, d.Detail = DiagFail, "读取文件头失败："+err.Error()
		return d
	}
	d.Format = format.String()
	if format != analyticalFileSQLite {
		d.Status, d.Detail = DiagFail, "不是 SQLite 文件，主库无法打开"
		return d
	}
	d.Status, d.Detail = DiagOK, "SQLite"
	return d
}

func diagnoseAnalyticalFile(role, path string) FileDiagnosis {
	d := FileDiagnosis{Role: role, Path: path, Format: analyticalFileUnknown.String()}
	if isMemoryPath(path) {
		d.Status, d.Detail = DiagOK, "内存库"
		return d
	}
	f, err := inspectAnalyticalFile(path)
	if err != nil {
		d.Status, d.Detail = DiagFail, "无法读取："+err.Error()
		return d
	}
	if !f.exists && f.backup {
		d.Status, d.Detail = DiagFail, "转换中断，请保留唯一原件。用 DuckDB 版重启续转，或停机后将 "+f.restoreHint()+"，再用普通版启动"
		return d
	}
	if f.backup && f.format == analyticalFileUnknown {
		d.Exists, d.Bytes = true, fileWithWALSize(path)
		d.Status, d.Detail = DiagFail, "主文件为空或格式未知，请保留转换备份和主文件。停机后另存整个目录，移开异常主文件再检查或续转"
		return d
	}
	var notes []string
	hasBackup := f.backup
	if hasBackup {
		notes = append(notes, "存在转换备份 "+filepath.Base(path+sqliteFallbackBackupSuffix)+"，确认数据无误后可删除")
	}
	if ok, _ := fileExists(path + convertingSuffix); ok {
		notes = append(notes, "存在未完成的转换文件 "+filepath.Base(path+convertingSuffix)+"，下次启动会重做转换")
	}
	finish := func(status, detail string) FileDiagnosis {
		if len(notes) > 0 {
			detail += "；" + strings.Join(notes, "；")
			if status == DiagOK {
				status = DiagWarn
			}
		}
		d.Status, d.Detail = status, detail
		return d
	}
	if !f.exists {
		return finish(DiagWarn, "不存在：首次运行 mt serve 时会创建")
	}
	d.Exists, d.Bytes = true, fileWithWALSize(path)
	format := f.format
	d.Format = format.String()
	switch {
	case format == analyticalFileUnknown:
		return finish(DiagWarn, "空文件或无法识别的格式")
	case AnalyticalEngine == "duckdb" && format == analyticalFileDuckDB,
		AnalyticalEngine != "duckdb" && format == analyticalFileSQLite:
		return finish(DiagOK, "格式与当前引擎一致")
	case AnalyticalEngine == "duckdb" && hasBackup:
		return finish(DiagFail, "SQLite 回退格式，但转换备份已存在：DuckDB 版本会拒绝启动以免覆盖备份，请确认后移走其中一个文件")
	case AnalyticalEngine == "duckdb":
		return finish(DiagWarn, "SQLite 回退格式：DuckDB 版本下次启动时会先备份再自动转换")
	default:
		return finish(DiagFail, "DuckDB 格式：当前是纯 Go SQLite 回退版本（CGO_ENABLED=0），无法读取。请继续用 DuckDB 版，或恢复转换前的整目录备份和当时的普通版，见 docs/deploy.md 第 3 节")
	}
}

// MetaDiagnosis 是从 mt.db 只读取出的诊断信息。Config 只给调用方取代理与数据源开关，
// 不含 AI 密钥与口令哈希（不读 ai_secret 等表），调用方也不得原样输出。
type MetaDiagnosis struct {
	Exists       bool              `json:"exists"`
	JournalMode  string            `json:"journalMode"`
	Tables       int               `json:"tables"`
	ConfigSource string            `json:"configSource"` // 空表示库里还没有配置
	Config       *config.Config    `json:"-"`
	Schema       int               `json:"schemaVersion"` // 0 表示没有记录（v9 L10 之前的程序写的库）
	SchemaErr    error             `json:"-"`             // 非 nil 时本程序会拒绝打开这个库
	SourceHealth []ds.SourceHealth `json:"sourceHealth"`
}

// InspectMeta 以只读方式（query_only）打开 mt.db，读取日志模式、表数量、配置与库内数据源健康统计。
// 文件不存在时不创建，返回 Exists=false。
func InspectMeta(ctx context.Context, path string) (MetaDiagnosis, error) {
	var d MetaDiagnosis
	if isMemoryPath(path) {
		return d, nil
	}
	exists, err := fileExists(path)
	if err != nil || !exists {
		return d, err
	}
	d.Exists = true
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path)+"?_pragma=busy_timeout(5000)&_pragma=query_only(1)")
	if err != nil {
		return d, err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if err := db.QueryRowContext(ctx, `PRAGMA journal_mode`).Scan(&d.JournalMode); err != nil {
		return d, fmt.Errorf("读取 mt.db：%w", err)
	}
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type='table'`).Scan(&d.Tables); err != nil {
		return d, fmt.Errorf("读取 mt.db 表结构：%w", err)
	}
	schema, err := readSchemaState(ctx, db)
	if err == nil {
		err = schema.check(SchemaVersion)
	}
	d.Schema, d.SchemaErr = schema.version, err
	if sqliteHasTable(ctx, db, "app_config") {
		var raw, source string
		err := db.QueryRowContext(ctx, `SELECT value_json, source FROM app_config WHERE key='main'`).Scan(&raw, &source)
		switch {
		case errors.Is(err, sql.ErrNoRows):
		case err != nil:
			return d, fmt.Errorf("读取配置：%w", err)
		default:
			cfg := &config.Config{}
			if err := json.Unmarshal([]byte(raw), cfg); err != nil {
				return d, fmt.Errorf("解析配置：%w", err)
			}
			_ = cfg.Normalize() // 只用于读取代理与开关，校验失败不影响诊断
			d.Config, d.ConfigSource = cfg, source
		}
	}
	if sqliteHasTable(ctx, db, "source_health") {
		if d.SourceHealth, err = querySourceHealth(ctx, db); err != nil {
			return d, fmt.Errorf("读取数据源健康：%w", err)
		}
	}
	return d, nil
}
