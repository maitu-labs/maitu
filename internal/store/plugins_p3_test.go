package store

import (
	"path/filepath"
	"testing"
	"time"

	"market-thermometer/internal/store/storetest"
)

// P3：固定的公钥不会被空值冲掉，serial 只增不减，签名状态只随新的缓存索引更新；安装记录带上一个版本。
func TestPluginSourcePinnedKeyAndSerial(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "p3.db"), Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := t.Context()
	get := func() PluginSourceRecord {
		t.Helper()
		srcs, err := st.ListPluginSources(ctx)
		if err != nil || len(srcs) != 1 {
			t.Fatalf("sources: %+v %v", srcs, err)
		}
		return srcs[0]
	}
	if err := st.SavePluginSource(ctx, PluginSourceRecord{ID: "s", Name: "n", URL: "https://x/registry.json", PubKey: "RWkey", CachedJSON: `{"serial":5}`, Serial: 5, Signed: true}); err != nil {
		t.Fatal(err)
	}
	if err := st.SavePluginSource(ctx, PluginSourceRecord{ID: "s", Name: "n2", URL: "https://x/registry.json", Serial: 3}); err != nil {
		t.Fatal(err)
	}
	if r := get(); r.PubKey != "RWkey" || r.Serial != 5 || !r.Signed || r.CachedJSON != `{"serial":5}` || r.Name != "n2" {
		t.Fatalf("pinned key / serial / cache lost: %+v", r)
	}
	if err := st.SavePluginSource(ctx, PluginSourceRecord{ID: "s", Name: "n2", URL: "https://x/registry.json", CachedJSON: `{"serial":7}`, Serial: 7}); err != nil {
		t.Fatal(err)
	}
	if r := get(); r.Serial != 7 || r.Signed {
		t.Fatalf("serial not raised or signed flag not updated with the cache: %+v", r)
	}
	if err := st.ResetPluginSourceCache(ctx, "s"); err != nil {
		t.Fatal(err)
	}
	if r := get(); r.CachedJSON != "" || r.Signed || r.Serial != 7 {
		t.Fatalf("reset cache: %+v", r)
	}

	rec := InstalledPluginRecord{ID: "strategy/x", SourceID: "s", Version: "1.1.0", InstallDir: "/d/1.1.0", Runtime: "binary",
		Command: []string{"/d/1.1.0/plugin"}, Enabled: true, PreviousVersion: "1.0.0", PreviousDir: "/d/1.0.0"}
	if err := st.SaveInstalledPlugin(ctx, rec, time.Now()); err != nil {
		t.Fatal(err)
	}
	got, ok, err := st.GetInstalledPlugin(ctx, rec.ID)
	if err != nil || !ok || got.PreviousVersion != "1.0.0" || got.PreviousDir != "/d/1.0.0" {
		t.Fatalf("previous version not stored: %+v %v", got, err)
	}
	list, err := st.ListInstalledPlugins(ctx)
	if err != nil || len(list) != 1 || list[0].PreviousVersion != "1.0.0" {
		t.Fatalf("list: %+v %v", list, err)
	}
}

// 老库没有 P3 新列：重新打开时幂等补列，旧记录照常可读。
func TestPluginStoreAddsColumnsToOldDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, col := range pluginStoreColumns {
		if _, err := st.db.Exec(`ALTER TABLE ` + col.table + ` DROP COLUMN ` + col.name); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.db.Exec(`INSERT INTO installed_plugin(id, source_id, version, install_dir, runtime, command_json, installed_at, updated_at) VALUES('strategy/old','s','1','/d','binary','[]','t','t')`); err != nil {
		t.Fatal(err)
	}
	st.Close()
	st, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for _, col := range pluginStoreColumns {
		if has, err := st.pluginTableHasColumn(col.table, col.name); err != nil || !has {
			t.Fatalf("%s.%s missing: %v", col.table, col.name, err)
		}
	}
	if rec, ok, err := st.GetInstalledPlugin(t.Context(), "strategy/old"); err != nil || !ok || rec.PreviousDir != "" {
		t.Fatalf("old record: %+v %v", rec, err)
	}
}
