package web

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/store"
)

func settingsSQL(t *testing.T, st *store.Store, query string) {
	t.Helper()
	path, _ := st.Paths()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(query); err != nil {
		t.Fatal(err)
	}
}

func TestSaveNetworkValidation(t *testing.T) {
	h, c, st := newConfigTestServer(t, nil)
	before := storedConfigJSON(t, st)
	for _, body := range []string{`{"listen":"localhost:70000"}`, `{"listen":"localhost:abc"}`, `{"httpProxy":"localhost:7890"}`, `{"httpProxy":"file://localhost"}`, `{"httpProxy":"http://localhost:65536"}`} {
		if r := do(h, "PUT", "/api/config", body, []*http.Cookie{c}, "http://localhost"); r.Code != 400 || storedConfigJSON(t, st) != before {
			t.Errorf("invalid network settings saved, status %d", r.Code)
		}
	}
	cfg := getConfig(t, h, c).Config
	cfg.HTTPProxy = "  http://localhost  "
	if got := putConfig(t, h, c, cfg).Config.HTTPProxy; got != "http://localhost" {
		t.Errorf("proxy not trimmed")
	}
}

func TestSavePMRestart(t *testing.T) {
	h, c, _ := newConfigTestServer(t, nil)
	code, r := patchConfig(t, h, c, `{"polymarket":{"series":["other"]}}`)
	check := func(keys []string) {
		t.Helper()
		for _, k := range []string{"polymarket.book", "polymarket.arb"} {
			if !slices.Contains(keys, k) {
				t.Errorf("missing %s in %v", k, keys)
			}
		}
	}
	if code != 200 {
		t.Fatal(code)
	}
	check(r.RestartKeys)
	cfg := r.Config
	cfg.HTTPProxy = "http://localhost"
	cfg.Polymarket.Proxy = true
	check(putConfig(t, h, c, cfg).RestartKeys)
	rec := do(h, "POST", "/api/config/reset", "{}", []*http.Cookie{c}, "http://localhost")
	var reset configSaveResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &reset); err != nil || rec.Code != 200 {
		t.Fatal(err, rec.Code)
	}
	check(reset.RestartKeys)
}

func TestSaveNotifyAtomic(t *testing.T) {
	h, c, st := newConfigTestServer(t, nil)
	check := func(body string, want int) {
		t.Helper()
		if r := do(h, "POST", "/api/notify/settings", body, []*http.Cookie{c}, "http://localhost"); r.Code != want {
			t.Fatalf("status %d", r.Code)
		}
		for _, k := range []string{job.SettingDaily, job.SettingSignals, job.SettingSignalsSince, job.SettingScheduleStart, job.SettingScheduleDeadline} {
			if v, err := st.Setting(t.Context(), k); err != nil || v != "" {
				t.Errorf("%s changed on failure: %v", k, err)
			}
		}
	}
	check(`{"daily":true,"scheduleStart":"23:00"}`, 400)
	settingsSQL(t, st, `CREATE TRIGGER fail_end BEFORE INSERT ON meta WHEN NEW.key='schedule.deadline' BEGIN SELECT RAISE(ABORT,'stop'); END`)
	check(`{"signals":true,"daily":true,"scheduleStart":"16:30","scheduleDeadline":"19:00"}`, 500)
}

func TestDailySyncConfiguredWindow(t *testing.T) {
	_, _, st := newConfigTestServer(t, nil)
	ctx := t.Context()
	if err := st.SetSettings(ctx, map[string]string{job.SettingScheduleStart: "16:30", job.SettingScheduleDeadline: "19:00"}); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 21, 16, 40, 0, 0, ds.Shanghai)
	id, err := st.JobStart(ctx, fastSyncJob, at)
	if err != nil {
		t.Fatal(err)
	}
	if err = st.JobFinish(ctx, id, "failed", "", at); err != nil {
		t.Fatal(err)
	}
	s := &Server{store: st}
	if d := s.dailySyncHealth(ctx, at); d.Fix == nil || !strings.Contains(d.Recover, "19:00") {
		t.Errorf("wrong retry: %s %s", d.Detail, d.Recover)
	}
	if d := s.dailySyncHealth(ctx, at.Add(3*time.Hour)); d.Fix == nil || d.Recover != "" {
		t.Errorf("after deadline: %s", d.Recover)
	}
}

func TestSaveConfigUnreadableKey(t *testing.T) {
	h, c, st := newConfigTestServer(t, nil)
	settingsSQL(t, st, `INSERT INTO app_config(key,value_json,updated_at) VALUES('ai_secret','{','')`)
	if r := do(h, "PUT", "/api/config", "{}", []*http.Cookie{c}, "http://localhost"); r.Code != 200 {
		t.Fatal(r.Code)
	}
	if _, err := st.LoadAIAPIKey(t.Context()); err == nil {
		t.Fatal("unrelated save deleted key")
	}
	for _, path := range []string{"/api/config", "/api/ai/config"} {
		body := "{}"
		if path == "/api/config" {
			body = `{"ai":{}}`
		}
		if r := do(h, "PUT", path, body, []*http.Cookie{c}, "http://localhost"); r.Code != 500 {
			t.Errorf("merged unreadable key %s: %d", path, r.Code)
		}
	}
	if _, err := st.LoadAIAPIKey(t.Context()); err == nil {
		t.Fatal("lost unreadable row")
	}
}

func TestNetworkSnapshotKeepsBrokenKeyAndLegacyPort(t *testing.T) {
	h, c, st := newConfigTestServer(t, nil)
	cfg := getConfig(t, h, c).Config
	cfg.Listen = "localhost:70000"
	cfg.AI.Model = "preserve"
	if err := st.SaveAppConfig(t.Context(), &cfg, "db", time.Now()); err != nil {
		t.Fatal(err)
	}
	settingsSQL(t, st, `INSERT INTO app_config(key,value_json,updated_at) VALUES('ai_secret','{','')`)
	snapshot := func() map[string]any {
		rec := do(h, "GET", "/api/config", "", []*http.Cookie{c}, "http://localhost")
		var resp struct {
			Config map[string]any `json:"config"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || rec.Code != 200 || resp.Config["ai"] == nil {
			t.Fatal("GET failed")
		}
		delete(resp.Config, "ai")
		return resp.Config
	}
	req := snapshot()
	req["httpProxy"] = "http://localhost"
	putConfig(t, h, c, req)
	req = snapshot()
	if req["listen"] != cfg.Listen || req["httpProxy"] != "http://localhost" {
		t.Fatal("unchanged legacy port blocked proxy update")
	}
	req["listen"] = "localhost:9001"
	if !putConfig(t, h, c, req).RestartRequired {
		t.Error("corrected port needs restart")
	}
	got, _, _, ok, err := st.LoadAppConfig(t.Context())
	if err != nil || !ok || got.Listen != req["listen"] || got.AI.Model != cfg.AI.Model || !got.AI.APIKeyReadFailed {
		t.Fatal("network save did not preserve AI settings")
	}
	path, _ := st.Paths()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var raw string
	if err = db.QueryRow(`SELECT value_json FROM app_config WHERE key='ai_secret'`).Scan(&raw); err != nil || raw != "{" {
		t.Fatal("changed broken secret row")
	}
}
