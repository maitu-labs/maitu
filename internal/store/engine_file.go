package store

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// 分析库（market.duckdb / tick.duckdb）两种引擎的数据文件互不兼容：
//   - CGO=0 的 SQLite 回退版本写出的 *.duckdb 实际是 SQLite 文件；
//   - CGO=1 的 DuckDB 版本写出的是 DuckDB 原生文件。
// 打开前先读文件头：CGO=0 遇到 DuckDB 文件、或只剩转换前的备份时拒绝启动；CGO=1 遇到 SQLite 文件则
// 备份为 *.sqlite-fallback.bak 后逐表转换为 DuckDB 文件。

type analyticalFileFormat int

const (
	analyticalFileUnknown analyticalFileFormat = iota // 不存在、空文件或无法识别：交给引擎自行处理
	analyticalFileSQLite
	analyticalFileDuckDB
)

func (f analyticalFileFormat) String() string {
	switch f {
	case analyticalFileSQLite:
		return "sqlite"
	case analyticalFileDuckDB:
		return "duckdb"
	default:
		return "unknown"
	}
}

var sqliteFileMagic = []byte("SQLite format 3\x00")

// sqliteFallbackBackupSuffix 是 CGO=1 转换 SQLite 回退分析库前保留原文件的后缀。
const sqliteFallbackBackupSuffix = ".sqlite-fallback.bak"

// convertingSuffix 是转换过程中 DuckDB 目标文件的临时后缀；转换成功后才改名为正式路径。
const convertingSuffix = ".converting"

// sniffAnalyticalFile 读取文件头判断格式：SQLite 以 "SQLite format 3\0" 开头，DuckDB 在偏移 8 处为 "DUCK"。
func sniffAnalyticalFile(path string) (analyticalFileFormat, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return analyticalFileUnknown, nil
	}
	if err != nil {
		return analyticalFileUnknown, err
	}
	defer f.Close()
	head := make([]byte, 16)
	n, err := io.ReadFull(f, head)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return analyticalFileUnknown, err
	}
	head = head[:n]
	switch {
	case bytes.HasPrefix(head, sqliteFileMagic):
		return analyticalFileSQLite, nil
	case len(head) >= 12 && string(head[8:12]) == "DUCK":
		return analyticalFileDuckDB, nil
	}
	return analyticalFileUnknown, nil
}

func isMemoryPath(path string) bool {
	return path == "" || path == ":memory:" || strings.HasPrefix(path, "file::memory:")
}

func fileExists(path string) (bool, error) {
	_, err := os.Stat(path)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return false, err
}

// BeforeConvert 在第一个文件开始转换之前调用一次（mt serve 借此在网页上提示“正在转换”）；返回错误时不转换，文件都不动。
var BeforeConvert func() error

// prepareAnalyticalFiles 在打开分析库前检测全部文件的格式与当前引擎是否匹配，必要时拒绝或转换。
// 两个文件一起看：拒绝时一次说全，不让人处理完一个再撞上另一个。
func prepareAnalyticalFiles(paths ...string) error {
	files := make([]analyticalFile, 0, len(paths))
	for _, path := range paths {
		if isMemoryPath(path) {
			continue
		}
		f, err := inspectAnalyticalFile(path)
		if err != nil {
			return fmt.Errorf("检测分析库文件格式 %s: %w", path, err)
		}
		files = append(files, f)
	}
	if AnalyticalEngine != "duckdb" {
		return checkFallbackFiles(files)
	}
	if BeforeConvert != nil && slices.ContainsFunc(files, analyticalFile.needsConvert) {
		if err := BeforeConvert(); err != nil {
			return err
		}
	}
	for _, f := range files {
		if err := convertSQLiteFallbackFile(f.path, f.format); err != nil {
			if failed, ok := errors.AsType[*convertStepError](err); ok {
				return convertFailure(files, failed.err)
			}
			return err
		}
	}
	return nil
}

// convertStepError 是搬数据、核对或落盘这一步出的错：备份已经留好，正式文件还没有生成。
type convertStepError struct{ err error }

func (e *convertStepError) Error() string { return e.err.Error() }
func (e *convertStepError) Unwrap() error { return e.err }

// analyticalFile 是一个分析库文件在打开之前的样子。
type analyticalFile struct {
	path   string
	format analyticalFileFormat
	exists bool
	backup bool // 有转换前留下的 *.sqlite-fallback.bak
}

func inspectAnalyticalFile(path string) (f analyticalFile, err error) {
	f.path = path
	if f.format, err = sniffAnalyticalFile(path); err != nil {
		return f, err
	}
	if f.exists, err = fileExists(path); err != nil {
		return f, err
	}
	f.backup, err = fileExists(path + sqliteFallbackBackupSuffix)
	return f, err
}

// needsConvert：DuckDB 版要转换这个文件（SQLite 格式），或接着做上次没做完的转换（只剩备份）。两者都在时会报错，不转换。
func (f analyticalFile) needsConvert() bool {
	return f.format == analyticalFileSQLite && !f.backup || !f.exists && f.backup
}

func (f analyticalFile) restoreHint() string {
	name := filepath.Base(f.path)
	return name + sqliteFallbackBackupSuffix + " 改名为 " + name
}

// checkFallbackFiles 是普通版（SQLite）启动前的检查：
//   - 有 DuckDB 格式的文件：读不了，拒绝启动；
//   - 正式文件不在、只剩转换前的备份：转换没做完。拒绝启动，不能不声不响新建空库，那样看起来像数据全丢了；
//   - 正式文件能用、旁边还有备份：照常启动，日志里提醒一句。
func checkFallbackFiles(files []analyticalFile) error {
	var duck, orphan, restore []string
	for _, f := range files {
		name := filepath.Base(f.path)
		switch {
		case f.format == analyticalFileDuckDB:
			duck = append(duck, name)
		case !f.exists && f.backup:
			orphan = append(orphan, name)
		case f.backup:
			log.Printf("注意：数据目录里还有转换前的文件 %s。数据正常就不用管它；如果行情数据看起来是空的，多半是换过版本后新建了空库，请用转换前的整目录备份恢复，不要只换回这一个文件，步骤见 docs/deploy.md 第 3 节",
				name+sqliteFallbackBackupSuffix)
		}
		// 正在用的好文件不列进来：照着改名会把它覆盖掉。
		if f.backup && (f.format == analyticalFileDuckDB || !f.exists) {
			restore = append(restore, f.restoreHint())
		}
	}
	if len(duck)+len(orphan) == 0 {
		return nil
	}
	dir := filepath.Dir(files[0].path)
	var b strings.Builder
	if len(duck) > 0 {
		fmt.Fprintf(&b, "行情库是 DuckDB 版写的，现在运行的是普通版（SQLite），读不了，没有启动，也没有改动任何文件。\n  数据目录 %s 里读不了的文件：%s\n", dir, strings.Join(duck, "、"))
	} else {
		fmt.Fprintf(&b, "行情库上次转换成 DuckDB 没有做完，普通版没有启动，免得新建空库、看起来像数据全丢了。\n  数据都在备份里（数据目录 %s）\n", dir)
	}
	b.WriteString("  办法一：换回 DuckDB 版启动（镜像标签带 -duckdb）")
	if len(orphan) == 0 && len(restore) > 0 {
		// 转换早就完成，DuckDB 版已经在用：三个库一起往前走过，只把 .bak 改回原名会和 mt.db 对不上。
		b.WriteString("，现在的数据都在。\n" +
			"  办法二：换回普通版。停掉程序，用转换成 DuckDB 之前的整目录备份恢复整个数据目录，并换回当时的普通版镜像，步骤见 docs/deploy.md 第 3 节。" +
			"不要只把 .bak 文件改名：三个库要一起换。没有整目录备份时，请继续用 DuckDB 版。")
		return errors.New(b.String())
	}
	if len(orphan) > 0 {
		b.WriteString("，会从备份重新转换")
	}
	b.WriteString("。\n  办法二：继续用普通版。先停掉程序")
	if len(duck) > 0 {
		fmt.Fprintf(&b, "，把 %s（连同同名的 .wal）一起移出数据目录", strings.Join(duck, "、"))
	}
	if len(restore) > 0 {
		// 转换没做完：DuckDB 版还没打开过 mt.db，备份和它仍是同一时刻的，可以改回原名。
		fmt.Fprintf(&b, "，再把转换前的备份改回原名：%s。", strings.Join(restore, "，"))
	} else {
		// 一直用 DuckDB 版、没有转换过，也就没有转换前的备份。
		b.WriteString("，再启动会新建空库，要重新同步行情。")
	}
	return errors.New(b.String())
}

// convertSQLiteFallbackFile 把 SQLite 回退版本留下的分析库转换为 DuckDB 文件（仅 DuckDB 引擎调用）。
// 过程可重入：原文件先改名为 *.sqlite-fallback.bak，转换写入 *.converting，成功后才改名为正式路径；
// 中途失败时 .bak 保留、正式路径不存在，下次启动从头重做转换。
func convertSQLiteFallbackFile(path string, format analyticalFileFormat) error {
	bak := path + sqliteFallbackBackupSuffix
	bakExists, err := fileExists(bak)
	if err != nil {
		return err
	}
	if format == analyticalFileSQLite {
		if bakExists {
			return fmt.Errorf("分析库 %s 是 SQLite 回退格式，但备份 %s 已存在，为避免覆盖备份已停止转换。"+
				"请确认后把其中一个文件移出数据目录再启动", path, filepath.Base(bak))
		}
		if err := checkpointSQLiteFile(path); err != nil {
			return fmt.Errorf("转换前合并 SQLite 回退分析库 WAL（%s）: %w", path, err)
		}
		for _, sfx := range []string{"", "-wal", "-shm"} {
			if err := os.Rename(path+sfx, bak+sfx); err != nil && !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("备份 SQLite 回退分析库 %s: %w", path+sfx, err)
			}
		}
		log.Printf("store/duckdb: 检测到 %s 为 SQLite 回退格式，已备份为 %s，开始转换为 DuckDB …", path, bak)
		bakExists = true
	}
	if !bakExists {
		return nil
	}
	pathExists, err := fileExists(path)
	if err != nil || pathExists {
		return err // 正式路径已存在：之前的转换已完成（或用户已自行处理），无需再做
	}
	return importSQLiteFallbackBackup(path, bak)
}

// checkpointSQLiteFile 把 SQLite WAL 中尚未落盘的页合并回主文件，保证单独改名主文件不丢数据。
func checkpointSQLiteFile(path string) error {
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path)+"?_pragma=busy_timeout(5000)")
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
	if err != nil {
		return err
	}
	return db.Close()
}

// sqliteFallbackSkipTables 是转换时跳过的表（可随时重建的缓存）。
var sqliteFallbackSkipTables = map[string]bool{"factor_research_cache": true}

// importSQLiteFallbackBackup 从 .bak（SQLite）逐表复制到新的 DuckDB 文件。
// 表结构直接取自源库 sqlite_master：分析库的 DDL 本就是两种引擎共用的同一份文本，
// 这样连同 analytical_migration 一起搬过去，打开后的迁移步骤看到的就是与数据一致的结构与进度。
func importSQLiteFallbackBackup(path, bak string) error {
	ctx := context.Background()
	began := time.Now()
	tmp := path + convertingSuffix
	for _, sfx := range []string{"", ".wal"} {
		if err := os.Remove(tmp + sfx); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("清理上次未完成的转换文件 %s: %w", tmp+sfx, err)
		}
	}
	src, err := sql.Open("sqlite", "file:"+filepath.ToSlash(bak)+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := openAnalyticalDB(tmp, marketDB)
	if err != nil {
		return err
	}
	total, err := copySQLiteFallbackTables(ctx, src, dst, libraryLabel(path))
	if err == nil {
		// 改成正式名字之前，数据必须都在主文件里：主文件和 .wal 要分两次改名，中间断电的话正式文件会缺一截，却被当成已经转好。
		if _, err = dst.ExecContext(ctx, "CHECKPOINT"); err != nil {
			err = fmt.Errorf("落盘（CHECKPOINT）: %w", err)
		}
	}
	if cerr := dst.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = dropEmptyWAL(tmp + ".wal")
	}
	if err != nil {
		return &convertStepError{err}
	}
	if err := os.Rename(tmp, path); err != nil {
		return &convertStepError{err}
	}
	log.Printf("store/duckdb: %s 已由 SQLite 回退格式转换为 DuckDB，共 %d 行，耗时 %v；原文件保留在 %s，确认无误后可自行删除",
		path, total, time.Since(began).Round(time.Millisecond), bak)
	return nil
}

// dropEmptyWAL 确认落盘之后 .wal 已经不在或是空的；里面还有内容就报错。
func dropEmptyWAL(path string) error {
	st, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if st.Size() > 0 {
		return fmt.Errorf("落盘之后 %s 里还有 %d 字节没有并进主文件", filepath.Base(path), st.Size())
	}
	return os.Remove(path)
}

// libraryLabel 是日志和等待页上对这个文件的叫法。
func libraryLabel(path string) string {
	if strings.HasPrefix(filepath.Base(path), "tick") {
		return tickDB.String()
	}
	return marketDB.String()
}

func copySQLiteFallbackTables(ctx context.Context, src, dst *sql.DB, label string) (int64, error) {
	type object struct{ name, ddl string }
	load := func(kind string) ([]object, error) {
		rows, err := src.QueryContext(ctx, `SELECT name, sql FROM sqlite_master WHERE type=? AND sql IS NOT NULL AND name NOT LIKE 'sqlite_%' ORDER BY rowid`, kind)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var out []object
		for rows.Next() {
			var o object
			if err := rows.Scan(&o.name, &o.ddl); err != nil {
				return nil, err
			}
			out = append(out, o)
		}
		return out, rows.Err()
	}
	tables, err := load("table")
	if err != nil {
		return 0, err
	}
	indexes, err := load("index")
	if err != nil {
		return 0, err
	}
	type job struct {
		object
		cols []string
	}
	jobs, cells := make([]job, 0, len(tables)), int64(0)
	for _, t := range tables {
		if sqliteFallbackSkipTables[t.name] {
			continue
		}
		cols, err := sqliteTableColumns(ctx, src, t.name)
		if err != nil {
			return 0, err
		}
		rows, err := estimateRows(ctx, src, t.name)
		if err != nil {
			return 0, err
		}
		jobs, cells = append(jobs, job{t, cols}), cells+rows*int64(len(cols))
	}
	meter := newConvertMeter(label, cells)
	total := int64(0)
	for _, t := range jobs {
		if _, err := dst.ExecContext(ctx, strings.TrimSuffix(t.ddl, withoutRowid)); err != nil { // DuckDB 没有 WITHOUT ROWID
			return total, fmt.Errorf("建表 %s: %w", t.name, err)
		}
		if len(t.cols) == 0 {
			continue
		}
		began := time.Now()
		n, err := convertTable(ctx, src, dst, t.name, t.cols, label, func(rows int64) { meter.step(t.name, rows*int64(len(t.cols))) })
		if err != nil {
			return total, fmt.Errorf("表 %s: %w", t.name, err)
		}
		meter.done += n * int64(len(t.cols))
		total += n
		if n > 0 {
			log.Printf("store/duckdb: %s 已转换并核对 %d 行，用时 %v", t.name, n, time.Since(began).Round(100*time.Millisecond))
		}
	}
	for _, ix := range indexes {
		if _, err := dst.ExecContext(ctx, ix.ddl); err != nil {
			return total, fmt.Errorf("建索引 %s: %w", ix.name, err)
		}
	}
	return total, nil
}

// sqliteTableColumns 按建表顺序返回列名（没有加引号）。
func sqliteTableColumns(ctx context.Context, db *sql.DB, table string) ([]string, error) {
	rows, err := db.QueryContext(ctx, `SELECT name FROM pragma_table_info(?) ORDER BY cid`, table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var cols []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		cols = append(cols, name)
	}
	return cols, rows.Err()
}

func quoteIdent(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}
