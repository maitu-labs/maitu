package store

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"market-thermometer/internal/store/storetest"
)

// dumpStore 列出三个库的全部表结构、索引和每张表的内容，用来比较两个库是否一样。
func dumpStore(t *testing.T, st *Store) string {
	t.Helper()
	var out []string
	query := func(label, q string) [][]string {
		db := st.db
		switch label {
		case "market":
			db = st.duck
		case "tick":
			db = st.tick
		}
		rows, err := db.QueryContext(t.Context(), q)
		if err != nil {
			t.Fatalf("%s: %s: %v", label, q, err)
		}
		defer rows.Close()
		cols, err := rows.Columns()
		if err != nil {
			t.Fatal(err)
		}
		var res [][]string
		for rows.Next() {
			vals, ptrs := make([]any, len(cols)), make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				t.Fatal(err)
			}
			row := make([]string, len(cols))
			for i, v := range vals {
				if b, ok := v.([]byte); ok {
					v = string(b)
				}
				row[i] = fmt.Sprint(v)
			}
			res = append(res, row)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return res
	}
	for _, label := range []string{"meta", "market", "tick"} {
		schema := `SELECT type, name, coalesce(sql,'') FROM sqlite_master`
		if label != "meta" && AnalyticalEngine == "duckdb" {
			schema = `SELECT 'table', table_name, sql FROM duckdb_tables() UNION ALL SELECT 'index', index_name, sql FROM duckdb_indexes()`
		}
		for _, obj := range query(label, schema) {
			out = append(out, label+" "+strings.Join(obj, " | "))
			if obj[0] != "table" {
				continue
			}
			for _, row := range query(label, `SELECT * FROM "`+obj[1]+`"`) {
				out = append(out, label+" "+obj[1]+": "+strings.Join(row, " | "))
			}
		}
	}
	sort.Strings(out)
	return strings.Join(out, "\n")
}

// 测试夹具复制出来的库必须和真正从零建的库一样：三个库的表结构、索引、初始数据逐行相同，而且真的是复制来的。
func TestStoretestTemplateMatchesFreshOpen(t *testing.T) {
	fresh, err := Open(filepath.Join(t.TempDir(), "mt.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.Close()
	want := dumpStore(t, fresh)
	for _, name := range []string{"mt.db", "other.db"} { // 两种派生文件名规则
		path := filepath.Join(t.TempDir(), name)
		opened := false
		st, err := storetest.Open(t, path, func(p string) (*Store, error) {
			if p == path {
				opened = true
				duck, tick := AnalyticalPaths(p, "")
				for _, f := range []string{p, duck, tick} {
					if fi, err := os.Stat(f); err != nil || fi.Size() == 0 {
						t.Errorf("打开前应已放好 %s：%v", filepath.Base(f), err)
					}
				}
			}
			return Open(p)
		})
		if err != nil {
			t.Fatal(err)
		}
		got := dumpStore(t, st)
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
		if !opened || got != want {
			t.Fatalf("%s：复制的库与全新建的库不一致\n得到：\n%s\n应为：\n%s", name, got, want)
		}
	}
}

// 路径上已有库时夹具不能覆盖它：关掉再开仍是原来的数据。
func TestStoretestKeepsExistingStore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "keep.db")
	for i := range 2 {
		st, err := storetest.Open(t, path, Open)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			if _, err := st.db.Exec(`INSERT INTO meta(key,value) VALUES('keep','1')`); err != nil {
				t.Fatal(err)
			}
		}
		var n int
		if err := st.db.QueryRow(`SELECT COUNT(*) FROM meta WHERE key='keep'`).Scan(&n); err != nil || n != 1 {
			t.Fatalf("第 %d 次打开：%d 行，%v", i+1, n, err)
		}
		st.Close()
	}
}
