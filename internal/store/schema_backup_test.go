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

func TestSchemaBackupRestartBeforeUpgradeMarker(t *testing.T) {
	path := newSchemaFixture(t)
	editMeta(t, path, `DELETE FROM meta WHERE key='schema_version'`)
	// 备份已经发布，但指定的旧盘口库不存在，升级还没写入开始标记。
	if st, err := OpenWithTick(path, filepath.Join(t.TempDir(), "missing.db")); err == nil {
		st.Close()
		t.Fatal("应在写入升级标记前失败")
	}
	if got := schemaStateOf(t, path); got != (schemaState{}) {
		t.Fatalf("已有升级标记: %+v", got)
	}
	backup := path + ".before-v0"
	before, err := os.Stat(backup)
	if err != nil {
		t.Fatal(err)
	}
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	assertFixtureData(t, st)
	if after, err := os.Stat(backup); err != nil || !os.SameFile(before, after) {
		t.Fatalf("没有复用备份: %v", err)
	}
}

// 备份好了但没升级成，用旧版又跑了一阵再升级：以前会沿用旧备份，这段时间的改动就没有备份。
func TestSchemaBackupRedoneAfterSourceChanged(t *testing.T) {
	path := newSchemaFixture(t)
	editMeta(t, path, `DELETE FROM meta WHERE key='schema_version'`)
	failUpgrade := func() {
		t.Helper()
		if st, err := OpenWithTick(path, filepath.Join(t.TempDir(), "missing.db")); err == nil {
			st.Close()
			t.Fatal("应在写入升级标记前失败")
		}
	}
	has := func(file, key string) bool {
		t.Helper()
		db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(file)+"?mode=ro&immutable=1")
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		var n int
		if err := db.QueryRow(`SELECT count(*) FROM meta WHERE key=?`, key).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n == 1
	}
	backup := path + ".before-v0"
	failUpgrade()
	editMeta(t, path, `INSERT INTO meta(key,value) VALUES('later-1','x')`)
	failUpgrade()
	if !has(backup, "later-1") || checkBackupReceipt(backup) != nil {
		t.Fatal("源库变过之后应重做备份")
	}
	if has(backup+retiredSuffix, "later-1") || checkBackupReceiptAs(backup+retiredSuffix, backup) != nil {
		t.Fatal("原来那份应改名留着")
	}
	// 只剩登记且和留底对不上，必须保留原件，不能给上一份留底换登记。
	if err := os.Remove(backup); err != nil {
		t.Fatal(err)
	}
	editMeta(t, path, `INSERT INTO meta(key,value) VALUES('later-2','x')`)
	if st, err := Open(path); err == nil {
		st.Close()
		t.Fatal("登记找不到对应的副本，不能继续")
	}
	if err := checkBackupReceiptAs(backup+retiredSuffix, backup); err != nil {
		t.Fatalf("不能破坏留底的原登记：%v", err)
	}
	if err := os.Rename(backup+receiptSuffix, backup+".saved"); err != nil {
		t.Fatal(err)
	}
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	assertFixtureData(t, st)
	if !has(backup, "later-2") || checkBackupReceipt(backup) != nil {
		t.Fatal("登记文件过时也应重做备份")
	}
}

func TestSchemaBackupRetireConflict(t *testing.T) {
	for _, suffix := range []string{retiredSuffix, retiredSuffix + receiptSuffix, receiptSuffix} {
		t.Run(suffix, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "mt.db")
			editMeta(t, path, "CREATE TABLE x(a)")
			check := func() error {
				_, err := checkSchemaBeforeOpen(t.Context(), path)
				return err
			}
			if err := check(); err != nil {
				t.Fatal(err)
			}
			backup := path + ".before-v0"
			if suffix == receiptSuffix {
				// 只有陌生的登记文件也不能把它当作断点。
				if err := os.Remove(backup); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(backup+suffix, []byte("keep"), 0o600); err != nil {
				t.Fatal(err)
			}
			editMeta(t, path, "INSERT INTO x VALUES(1)")
			if err := check(); err == nil || !strings.Contains(err.Error(), "移到别处") {
				t.Errorf("同名文件无法核实时应停止并说明如何保留原件：%v", err)
			}
			if raw, err := os.ReadFile(backup + suffix); err != nil || string(raw) != "keep" {
				t.Fatalf("未登记文件被覆盖：%v", err)
			}
			if suffix != receiptSuffix {
				if err := checkBackupReceipt(backup); err != nil {
					t.Fatalf("正式副本也不能挪走：%v", err)
				}
			}
		})
	}
}

func TestSchemaBackupRetireInterrupted(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mt.db")
	editMeta(t, path, "CREATE TABLE x(a)")
	check := func() {
		t.Helper()
		if _, err := checkSchemaBeforeOpen(t.Context(), path); err != nil {
			t.Fatal(err)
		}
	}
	check()
	backup := path + ".before-v0"
	old := backup + retiredSuffix
	if err := os.Rename(backup, old); err != nil {
		t.Fatal(err)
	}
	editMeta(t, path, "INSERT INTO x VALUES(1)")
	check()
	if err := checkBackupReceiptAs(old, backup); err != nil {
		t.Fatalf("断在挪走副本后，应补上 .old 的登记：%v", err)
	}
	editMeta(t, path, "INSERT INTO x VALUES(2)")
	check()
	if err := checkBackupReceiptAs(old, backup); err != nil {
		t.Fatalf("已核实的留底应能继续轮换：%v", err)
	}
	if err := checkBackupReceipt(backup); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(old, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	editMeta(t, path, "INSERT INTO x VALUES(3)")
	if _, err := checkSchemaBeforeOpen(t.Context(), path); err == nil {
		t.Fatal("登记存在但 .old 已被替换，不应继续")
	}
	if raw, err := os.ReadFile(old); err != nil || string(raw) != "keep" {
		t.Fatalf("被替换的留底丢失：%v", err)
	}
}

func TestSchemaBackupReceipt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mt.db")
	editMeta(t, path, `CREATE TABLE x(a)`)
	check := func() error {
		_, err := checkSchemaBeforeOpen(t.Context(), path)
		return err
	}
	if err := check(); err != nil {
		t.Fatal(err)
	}
	backup := path + ".before-v0"
	// 模拟只写完了登记文件。
	if err := os.Remove(backup); err != nil {
		t.Fatal(err)
	}
	if err := check(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(backup)
	if err != nil {
		t.Fatal(err)
	}
	b[len(b)-1] ^= 1
	if err := os.WriteFile(backup, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := check(); err == nil || !strings.Contains(err.Error(), "登记") {
		t.Fatalf("同大小但内容被替换的副本必须拒绝: %v", err)
	}
}

func TestSchemaBackupRetention(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mt.db")
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE x(a)`); err != nil {
		t.Fatal(err)
	}
	prefix := path + ".before-v"
	if err := os.WriteFile(prefix+"0", []byte("manual"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, v := range []int{1, 2, 9, 10} {
		if err := backupBeforeUpgrade(t.Context(), db, path, v); err != nil {
			t.Fatal(err)
		}
		if v == 2 {
			// 已登记的备份被替换，后续轮换应告警并跳过，不能影响新备份。
			if err := os.WriteFile(prefix+"2", []byte("changed"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	for suffix, want := range map[string]string{"0": "manual", "2": "changed"} {
		if b, err := os.ReadFile(prefix + suffix); err != nil || string(b) != want {
			t.Fatalf("误删或覆盖文件 %s: %v", suffix, err)
		}
	}
	for _, suffix := range []string{"1", "1" + receiptSuffix} {
		if _, err := os.Stat(prefix + suffix); !os.IsNotExist(err) {
			t.Fatalf("未清理旧副本 %s: %v", suffix, err)
		}
	}
	for _, suffix := range []string{"9", "10"} {
		if err := checkBackupReceipt(prefix + suffix); err != nil {
			t.Fatal(err)
		}
	}
}
