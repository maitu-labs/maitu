package store

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"modernc.org/sqlite"
)

func TestSchemaBackupWAL(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mt.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0;
		CREATE TABLE watchlist(code TEXT); INSERT INTO watchlist VALUES('600000');
		CREATE TABLE sim_account(name TEXT); INSERT INTO sim_account VALUES('旧账户')`); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path + "-wal"); err != nil {
		t.Fatal(err)
	}
	if _, err := checkSchemaBeforeOpen(t.Context(), path); err != nil {
		t.Fatal(err)
	}
	backup := path + ".before-v0"
	info, err := os.Stat(backup)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("权限 %v", info.Mode())
	}
	restored := filepath.Join(t.TempDir(), "mt.db")
	if err := os.Rename(backup, restored); err != nil {
		t.Fatal(err)
	}
	copyDB, err := sql.Open("sqlite", restored)
	if err != nil {
		t.Fatal(err)
	}
	defer copyDB.Close()
	var code, name string
	if err := copyDB.QueryRow(`SELECT code,name FROM watchlist,sim_account`).Scan(&code, &name); err != nil || code != "600000" || name != "旧账户" {
		t.Fatalf("恢复后自选或模拟账户丢失: %q %q %v", code, name, err)
	}
	if err := verifyMetaBackup(t.Context(), "file:"+filepath.ToSlash(restored), 3); err == nil {
		t.Fatal("表数不符应拒绝")
	}
}

func TestSchemaBackupConflict(t *testing.T) {
	path := newSchemaFixture(t)
	editMeta(t, path, `DELETE FROM meta WHERE key='schema_version'`)
	backup := path + ".before-v0"
	if err := os.WriteFile(backup, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if st, err := Open(path); err == nil {
		st.Close()
		t.Fatal("已有备份应停止")
	} else if !strings.Contains(err.Error(), "MT_SKIP_UPGRADE_BACKUP=1") {
		t.Fatal(err)
	}
	if got := schemaStateOf(t, path); got != (schemaState{}) {
		t.Fatalf("备份失败修改了原库: %+v", got)
	}
	t.Setenv("MT_SKIP_UPGRADE_BACKUP", "1")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	assertFixtureData(t, st)
	if b, err := os.ReadFile(backup); err != nil || string(b) != "keep" {
		t.Fatalf("旧备份被修改: %v", err)
	}
}

func TestSchemaBackupStorageErrors(t *testing.T) {
	dir := t.TempDir()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE x(a); INSERT INTO x VALUES(zeroblob(65536))`); err != nil {
		t.Fatal(err)
	}
	// 限制目标库页数，让 SQLite 自己返回 SQLITE_FULL。
	err = onlineMetaBackup(t.Context(), db, "file:"+filepath.ToSlash(filepath.Join(dir, "full"))+"?_pragma=max_page_count(1)")
	var sqlErr *sqlite.Error
	if !errors.As(err, &sqlErr) || sqlErr.Code() != 13 {
		t.Fatalf("want SQLITE_FULL, got %v", err)
	}
	if runtime.GOOS == "linux" && os.Geteuid() == 0 {
		// /sys 在测试容器里即使以 root 运行也不能创建普通文件。
		dir = "/sys"
	} else {
		if runtime.GOOS == "windows" || os.Geteuid() == 0 {
			return
		}
		if err := os.Chmod(dir, 0o500); err != nil {
			t.Fatal(err)
		}
		defer os.Chmod(dir, 0o700)
	}
	if err := backupBeforeUpgrade(t.Context(), db, filepath.Join(dir, "mt.db"), 1); err == nil {
		t.Fatal("只读目录应拒绝备份")
	}
}

func TestSchemaBackupRetention(t *testing.T) {
	dir := t.TempDir()
	for _, suffix := range []string{"0", "2", "9", "10", "02", "9.keep"} {
		if err := os.WriteFile(filepath.Join(dir, "mt.db.before-v"+suffix), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := pruneSchemaBackups(filepath.Join(dir, "mt.db"), 10); err != nil {
		t.Fatal(err)
	}
	files := dirDigest(t, dir)
	for _, suffix := range []string{"9", "10", "02", "9.keep"} {
		if _, ok := files["mt.db.before-v"+suffix]; !ok || len(files) != 4 {
			t.Fatalf("保留的备份不对: %v", files)
		}
	}
}
