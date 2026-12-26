package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/sim"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

func TestInitAPI(t *testing.T) {
	// 未接入初始化器：只读状态可用，操作返回 503。
	h := newTestServer(t)
	ck := do(h, "POST", "/api/auth/login", `{"password":"correct-horse"}`, nil, "").Result().Cookies()
	if w := do(h, "GET", "/api/init", "", ck, ""); w.Code != http.StatusOK {
		t.Fatalf("status without initializer: %d %s", w.Code, w.Body)
	}
	if w := do(h, "POST", "/api/init/start", "", ck, "http://mt.local"); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("start without initializer: %d %s", w.Code, w.Body)
	}

	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "init.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	hub, err := ds.NewHub(ds.Env{}, []string{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	runner := job.NewRunner(st, hub, market.CN, time.Now())
	hash, _ := bcrypt.GenerateFromPassword([]byte("correct-horse"), bcrypt.MinCost)
	h = New(Options{PasswordHash: string(hash), Init: job.NewInitializer(runner)}, st, hub, runner).Handler()
	ck = do(h, "POST", "/api/auth/login", `{"password":"correct-horse"}`, nil, "").Result().Cookies()
	if w := do(h, "GET", "/api/init", "", nil, ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("init status requires login: %d", w.Code)
	}
	var status job.InitStatus
	before := do(h, "GET", "/api/init", "", ck, "")
	if json.Unmarshal(before.Body.Bytes(), &status) != nil || status.State != job.InitIdle || !status.Needed || status.AutoStarting {
		t.Fatalf("手动启动前应等待初始化：%s", before.Body)
	}
	for _, step := range []struct{ action, want string }{{"start", job.InitRunning}, {"pause", job.InitPaused}, {"resume", job.InitRunning}} {
		w := do(h, "POST", "/api/init/"+step.action, "", ck, "http://mt.local")
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &status) != nil || status.State != step.want || len(status.Phases) != 9 {
			t.Fatalf("%s: %d %s", step.action, w.Code, w.Body)
		}
	}
	if w := do(h, "POST", "/api/init/explode", "", ck, "http://mt.local"); w.Code != http.StatusNotFound {
		t.Fatalf("unknown action: %d", w.Code)
	}
	w := do(h, "GET", "/api/init", "", ck, "")
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &status) != nil || status.State != job.InitRunning || status.Phases[0].Key != "core" || status.Phases[4].Key != "prep" || status.Phases[5].Key != "stocks" {
		t.Fatalf("status: %d %s", w.Code, w.Body)
	}
}

func TestRestoredAccountWaitsForCore(t *testing.T) {
	h, st := newTestServerStore(t)
	req := strategyRequester(t, h)
	now := time.Now()
	id, err := st.CreateSimAccount(t.Context(), store.SimAccount{Name: "恢复测试", Cash: 100000, Start: "2026-11-30", Params: sim.DefaultParams()}, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ReplaceSimBindings(t.Context(), id, []store.SimBinding{{StrategyKey: "builtin:ma200", AllocPct: 0.5, Mode: store.SimFollowProposal}}, now); err != nil {
		t.Fatal(err)
	}
	var day mydayResponse
	if err := json.Unmarshal(req("GET", "/api/home/my-day", "", 200), &day); err != nil {
		t.Fatal(err)
	}
	if got := day.Holdings; got.Accounts != 1 || !got.Pending || got.Available || got.Value != nil || got.StockWeight != nil {
		t.Fatalf("缺指标时仍有账户，不能当作空仓：%+v", got)
	}
	for _, suffix := range []string{"", "/bindings"} {
		body := req("GET", fmt.Sprintf("/api/sim/accounts/%d%s", id, suffix), "", 400)
		var problem struct{ Reason string }
		if json.Unmarshal(body, &problem) != nil || problem.Reason != "missing-core" {
			t.Fatalf("应指向初始化：%s", body)
		}
	}
}
