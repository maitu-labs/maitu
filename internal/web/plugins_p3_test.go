package web

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	pmarket "market-thermometer/internal/plugin/market"
)

// P3：回滚与安装一样要再次输入管理员口令；插件目录里带内置官方源。
func TestPluginRollbackRequiresPasswordAndOfficialSourceListed(t *testing.T) {
	st := wp3Store(t)
	hash, _ := bcrypt.GenerateFromPassword([]byte("correct-horse"), bcrypt.MinCost)
	mgr := pmarket.NewManager(st, t.TempDir(), func() *http.Client { return &http.Client{Timeout: time.Second} }, func() string { return "" })
	if err := mgr.Init(t.Context()); err != nil {
		t.Fatal(err)
	}
	h := New(Options{PasswordHash: string(hash), PluginManager: mgr}, st, nil, nil).Handler()
	ck := testAdminCookies(t, h)
	if w := do(h, http.MethodPost, "/api/plugins/strategy/none/rollback", `{}`, ck, "http://localhost"); w.Code != http.StatusBadRequest {
		t.Fatalf("rollback without password = %d %s", w.Code, w.Body)
	}
	if w := do(h, http.MethodPost, "/api/plugins/strategy/none/rollback", `{"password":"wrong-password"}`, ck, "http://localhost"); w.Code != http.StatusForbidden {
		t.Fatalf("rollback with wrong password = %d %s", w.Code, w.Body)
	}
	w := do(h, http.MethodPost, "/api/plugins/strategy/none/rollback", `{"password":"correct-horse"}`, ck, "http://localhost")
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "尚未安装") {
		t.Fatalf("rollback of a missing plugin = %d %s", w.Code, w.Body)
	}
	w = do(h, http.MethodGet, "/api/plugins", "", ck, "")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), pmarket.OfficialRegistryURL) || !strings.Contains(w.Body.String(), `"builtin":true`) {
		t.Fatalf("catalog without the official source: %d %s", w.Code, w.Body)
	}
	if strings.Contains(w.Body.String(), "cached_json") {
		t.Fatal("catalog leaked the cached index")
	}
	// 官方源不能删除。
	if w := do(h, http.MethodDelete, "/api/plugins/sources/official", "", ck, "http://localhost"); w.Code != http.StatusBadRequest {
		t.Fatalf("delete official source = %d %s", w.Code, w.Body)
	}
}
