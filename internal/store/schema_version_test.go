package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
)

// editMeta 在库关闭时直接改 mt.db，模拟别的版本的程序留下的状态。
func editMeta(t *testing.T, path string, stmts ...string) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path)+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	for _, stmt := range stmts {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
}

func schemaStateOf(t *testing.T, path string) schemaState {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path)+"?_pragma=query_only(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	st, err := readSchemaState(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// newSchemaFixture 建一个三库都有数据的数据目录并关闭。
func newSchemaFixture(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "mt.db")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`INSERT INTO param_set(version,name,params_json,created_at) VALUES('keep-me','旧参数','{}','2026-01-01')`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertPoints(t.Context(), "test_metric", "test", []ds.Point{{Date: "2026-01-05", Value: 42}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func assertFixtureData(t *testing.T, st *Store) {
	t.Helper()
	var name string
	if err := st.db.QueryRow(`SELECT name FROM param_set WHERE version='keep-me'`).Scan(&name); err != nil || name != "旧参数" {
		t.Fatalf("param_set row lost: %q %v", name, err)
	}
	p, ok, err := st.LatestPoint(t.Context(), "test_metric")
	if err != nil || !ok || p.Value != 42 {
		t.Fatalf("raw_metric row lost: %+v %v %v", p, ok, err)
	}
}

func dirDigest(t *testing.T, dir string) map[string][32]byte {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][32]byte{}
	for _, e := range entries {
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		out[e.Name()] = sha256.Sum256(b)
	}
	return out
}

func TestSchemaVersionNewDatabase(t *testing.T) {
	path := newSchemaFixture(t)
	if _, err := os.Stat(path + ".before-v0"); !os.IsNotExist(err) {
		t.Fatalf("新装不应备份: %v", err)
	}
	want := schemaState{version: SchemaVersion}
	if got := schemaStateOf(t, path); got != want {
		t.Fatalf("new database schema = %+v, want %+v", got, want)
	}
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	assertFixtureData(t, st)
}

func TestSchemaVersionUpgradesUnversionedDatabase(t *testing.T) {
	path := newSchemaFixture(t)
	// v9 L10 之前的程序写的库：没有版本号，也还没有后来才加的表。
	editMeta(t, path, `DELETE FROM meta WHERE key='schema_version'`, `DROP TABLE ai_insight`)
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	assertFixtureData(t, st)
	if !sqliteHasTable(t.Context(), st.db, "ai_insight") {
		t.Fatal("migration did not run")
	}
	if got := schemaStateOf(t, path); got != (schemaState{version: SchemaVersion}) {
		t.Fatalf("upgraded schema = %+v", got)
	}
}

// 新库给旧程序开：拒绝，并且三个文件一个字节都不动（包括不触发分析库的格式转换）。
func TestSchemaVersionRefusesNewerDatabase(t *testing.T) {
	next := strconv.Itoa(SchemaVersion + 1)
	for name, tc := range map[string]struct {
		stmt        string
		interrupted bool
		say         string
	}{
		"upgraded":    {`UPDATE meta SET value='` + next + `' WHERE key='schema_version'`, false, "已经被更新版本的程序升级过"},
		"interrupted": {`INSERT INTO meta(key,value) VALUES('schema_upgrading_to','` + next + `')`, true, "没有做完"},
	} {
		t.Run(name, func(t *testing.T) {
			path := newSchemaFixture(t)
			editMeta(t, path, tc.stmt)
			duck, _ := AnalyticalPaths(path, "")
			for _, f := range []string{duck, duck + ".wal", duck + "-wal", duck + "-shm"} {
				if err := os.Remove(f); err != nil && !errors.Is(err, os.ErrNotExist) {
					t.Fatal(err)
				}
			}
			writeSQLiteFallbackFile(t, duck, `CREATE TABLE x(a INTEGER)`) // DuckDB 引擎遇到它本来会改名并转换
			before := dirDigest(t, filepath.Dir(path))

			st, err := Open(path)
			if err == nil {
				st.Close()
				t.Fatal("newer database must be refused")
			}
			tooNew, ok := errors.AsType[*SchemaTooNewError](err)
			if !ok || tooNew.Found != SchemaVersion+1 || tooNew.Known != SchemaVersion || tooNew.Interrupted != tc.interrupted {
				t.Fatalf("err = %#v", err)
			}
			for _, want := range []string{tc.say, "换回更新版本的程序", "升级前的备份", "docs/deploy.md"} {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("message lacks %q: %v", want, err)
				}
			}
			after := dirDigest(t, filepath.Dir(path))
			if len(after) != len(before) {
				t.Fatalf("files changed: %d -> %d", len(before), len(after))
			}
			for f, sum := range before {
				if after[f] != sum {
					t.Fatalf("%s was modified", f)
				}
			}
		})
	}
}

// 版本号写不进去：启动失败，库里留下“正在升级”，旧程序会拒绝它；原因消除后再启动会接着完成。
func TestSchemaVersionStampFailureIsRecoverable(t *testing.T) {
	path := newSchemaFixture(t)
	editMeta(t, path, `DELETE FROM meta WHERE key='schema_version'`,
		`CREATE TRIGGER no_stamp BEFORE INSERT ON meta WHEN NEW.key='schema_version' BEGIN SELECT RAISE(ABORT,'disk full'); END`)
	if st, err := Open(path); err == nil {
		st.Close()
		t.Fatal("Open must fail when the version cannot be written")
	}
	got := schemaStateOf(t, path)
	if got != (schemaState{upgradingTo: SchemaVersion}) {
		t.Fatalf("after failed stamp = %+v", got)
	}
	if err := got.check(SchemaVersion - 1); err == nil {
		t.Fatal("an older program must refuse a half-upgraded database")
	}
	backup := path + ".before-v0"
	before, err := os.ReadFile(backup)
	if err != nil {
		t.Fatal(err)
	}
	editMeta(t, path, `DROP TRIGGER no_stamp`)
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	assertFixtureData(t, st)
	if got := schemaStateOf(t, path); got != (schemaState{version: SchemaVersion}) {
		t.Fatalf("after retry = %+v", got)
	}
	if after, err := os.ReadFile(backup); err != nil || sha256.Sum256(before) != sha256.Sum256(after) {
		t.Fatalf("重启覆盖了升级前的备份: %v", err)
	}
}

func TestSchemaVersionRejectsUnreadableValue(t *testing.T) {
	path := newSchemaFixture(t)
	editMeta(t, path, `UPDATE meta SET value='abc' WHERE key='schema_version'`)
	if st, err := Open(path); err == nil {
		st.Close()
		t.Fatal("unreadable version must not be treated as an old database")
	} else if !strings.Contains(err.Error(), "无法识别") {
		t.Fatal(err)
	}
}

func TestInspectMetaReportsSchemaVersion(t *testing.T) {
	path := newSchemaFixture(t)
	d, err := InspectMeta(context.Background(), path)
	if err != nil || d.Schema != SchemaVersion || d.SchemaErr != nil {
		t.Fatalf("%+v %v", d, err)
	}
	editMeta(t, path, `UPDATE meta SET value='`+strconv.Itoa(SchemaVersion+1)+`' WHERE key='schema_version'`)
	d, err = InspectMeta(context.Background(), path)
	if err != nil || d.Schema != SchemaVersion+1 || d.SchemaErr == nil {
		t.Fatalf("%+v %v", d, err)
	}
}

func TestSchemaFingerprint(t *testing.T) {
	parts := []string{metaSchema, duckSchema, tickSchema, notifySchema}
	for _, m := range (&Store{}).migrations() {
		parts = append(parts, m.name)
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	if got := hex.EncodeToString(sum[:8]); got != schemaFingerprint {
		t.Fatalf(`建表语句或迁移名单变了，请在 internal/store/schema_version.go 里做两件事：
1. 判断上一版程序打开升级后的库会不会读错或写坏数据（删改表或列、改主键或约束、改字段含义或单位、一次性改写数据）：
   会，就把 SchemaVersion 加 1（现在是 %d）；只是新增表或可空列，或者只改了注释，就不用加。
2. 把 schemaFingerprint 改成 %q（现在是 %q）。`, SchemaVersion, got, schemaFingerprint)
	}
}
