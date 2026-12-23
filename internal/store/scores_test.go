package store

import (
	"path/filepath"
	"testing"
	"time"

	"market-thermometer/internal/engine"
	"market-thermometer/internal/store/storetest"
)

func TestSaveParamsKeepsExistingNameAndActivationOnVersionConflict(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "scores.db"), Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	p := engine.DefaultParams()
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	if err := st.SaveParams(t.Context(), "原始候选", p, false, now); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveParams(t.Context(), "覆盖名称", p, true, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	items, err := st.ListParams(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range items {
		if item.Version == p.Version() && (item.Name != "原始候选" || !item.Active) {
			t.Fatalf("conflicting save changed existing metadata: %+v", item)
		}
	}
}
