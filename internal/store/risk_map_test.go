package store

import (
	"path/filepath"
	"testing"
	"time"

	"market-thermometer/internal/indicator/readbar"
	"market-thermometer/internal/store/storetest"
)

func TestRiskMapSettingsRoundTrip(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "mt.db"), Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	got, err := st.RiskMapSettings(t.Context())
	if err != nil || got != readbar.DefaultRiskSettings() {
		t.Fatalf("default = %+v, %v", got, err)
	}
	saved, err := st.SetRiskMapSettings(t.Context(), readbar.RiskSettings{Account: 250000, RiskPct: 0.5, ATRMult: 2, Target1R: 2, Target2R: 4}, time.Now())
	if err != nil || saved.Account != 250000 {
		t.Fatalf("save = %+v, %v", saved, err)
	}
	if _, err := st.SetRiskMapSettings(t.Context(), readbar.RiskSettings{Account: 300000, RiskPct: 99}, time.Now()); err != nil {
		t.Fatal(err)
	}
	got, err = st.RiskMapSettings(t.Context())
	if err != nil || got.Account != 300000 || got.RiskPct != 10 || got.ATRMult != 1.5 {
		t.Fatalf("reload = %+v, %v", got, err)
	}
}
