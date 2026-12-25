package store

import (
	"path/filepath"
	"testing"
)

func TestBarAuditReadOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mt.db")
	ctx := t.Context()
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.duck.Exec("INSERT INTO stock_bar(code,d,close,mult,source) VALUES ('600000',20251201,5,1,'tencent')"); err != nil {
		t.Fatal(err)
	}
	st.Close()
	st, err = OpenBarAudit(ctx, path, false)
	if err != nil {
		t.Fatal(err)
	}
	if bars, _, err := st.AuditBars(ctx, "600000", "2025-12-01", "2025-12-01"); err != nil || len(bars) != 1 {
		t.Fatalf("预览 %v %v", bars, err)
	}
	if _, err := st.db.Exec("DELETE FROM meta"); err == nil {
		t.Fatal("可写元库")
	}
	fix := map[string]float64{"2025-12-01": 2}
	if err := st.RepairBars(ctx, "600000", fix, nil); err == nil {
		t.Fatal("可写行情库")
	}
	st.Close()
	st, err = OpenBarAudit(ctx, path, true)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.RepairBars(ctx, "600000", fix, nil); err != nil {
		t.Fatal(err)
	}
	if bars, _, err := st.AuditBars(ctx, "600000", "2025-12-01", "2025-12-01"); err != nil || bars["2025-12-01"].Mult != 2 {
		t.Fatalf("修复 %v %v", bars, err)
	}
}
