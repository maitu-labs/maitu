package store

import (
	"path/filepath"
	"slices"
	"testing"
	"time"

	"market-thermometer/internal/store/storetest"
)

func TestCleanSecurityName(t *testing.T) {
	for in, want := range map[string]string{
		"五 粮 液": "五粮液", " 柳　 工 ": "柳工", "万 科Ａ": "万科Ａ", "万家 180": "万家 180", "TCL 科技": "TCL 科技", "": "", "　": "",
	} {
		if got := CleanSecurityName(in); got != want {
			t.Errorf("CleanSecurityName(%q) = %q, want %q", in, got, want)
		}
	}
}

// 新写入的名称去空格；库里已有的带空格名称在下次打开时改掉；去掉空格后搜得到。
func TestSecurityNamesWithoutPadding(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mt.db")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if err := st.SaveNames(ctx, map[string]string{"000858": "五 粮 液", "519180": "万家 180"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`INSERT INTO security_name(code,name,updated_at) VALUES('000088','盐 田 港','2026-01-01')`); err != nil {
		t.Fatal(err)
	}
	st.Close()
	if st, err = Open(path); err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for code, want := range map[string]string{"000858": "五粮液", "000088": "盐田港", "519180": "万家 180"} {
		var got string
		if err := st.db.QueryRow(`SELECT name FROM security_name WHERE code=?`, code).Scan(&got); err != nil || got != want {
			t.Errorf("%s = %q (%v), want %q", code, got, err, want)
		}
	}
}

// 指数成分、板块成分里缺名称的证券也交给后台补名，不只看自选和在市清单。
func TestMissingNameCodesIncludesMembers(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "mt.db"), Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.db.Exec(`INSERT INTO index_member(index_code,stock_code) VALUES('399006','302132')`); err != nil {
		t.Fatal(err)
	}
	got, err := st.MissingNameCodes(t.Context(), 10)
	if err != nil || !slices.Contains(got, "302132") {
		t.Fatalf("got %v err %v", got, err)
	}
}
