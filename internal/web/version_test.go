package web

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

// v6.1 P2-9：GET /api/version 返回构建时注入的版本号、提交号、构建时间和分析引擎；要登录。
func TestVersionEndpoint(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "v.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	hub, err := ds.NewHub(ds.Env{}, []string{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	hash, _ := bcrypt.GenerateFromPassword([]byte("correct-horse"), bcrypt.MinCost)
	srv := New(Options{PasswordHash: string(hash), Version: "v1.9.0", Commit: "abc1234", BuildDate: "2026-12-20T01:02:03Z"}, st, hub, job.NewRunner(st, hub, market.CN, time.Now()))
	t.Cleanup(srv.Close)
	h := srv.Handler()
	if w := do(h, http.MethodGet, "/api/version", "", nil, ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous version = %d %s", w.Code, w.Body)
	}
	w := do(h, http.MethodGet, "/api/version", "", testAdminCookies(t, h), "")
	var v versionView
	if err := json.Unmarshal(w.Body.Bytes(), &v); w.Code != http.StatusOK || err != nil {
		t.Fatalf("version = %d %s", w.Code, w.Body)
	}
	if v.Version != "v1.9.0" || v.Commit != "abc1234" || v.BuildDate != "2026-12-20T01:02:03Z" || v.Engine != store.AnalyticalEngine {
		t.Fatalf("version = %+v", v)
	}
	// 没注入时给出和 `mt version` 一样的占位值，不是空串。
	if got := (&Server{}).versionDefaults(); got.Version != "dev" || got.Commit != "none" || got.BuildDate != "unknown" {
		t.Fatalf("defaults = %+v", got)
	}
}
