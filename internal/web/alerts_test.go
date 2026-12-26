package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"market-thermometer/internal/store"
)

func TestPriceAlertsCRUDAndValidation(t *testing.T) {
	h := newTestServer(t)
	cookies := testAdminCookies(t, h)
	const origin = "http://mt.local"
	const endpoint = "/api/alerts"
	const rule = `{"kind":"stock","code":"600519","name":"贵州茅台","metric":"pe_pct","op":"lte","threshold":20}`
	for _, input := range []string{
		strings.Replace(rule, `"600519"`, `"ABCXYZ"`, 1),
		strings.Replace(rule, `"stock"`, `"fund"`, 1),
		strings.Replace(rule, `"lte"`, `"xor"`, 1),
		strings.Replace(rule, `:20`, `:120`, 1),
		rule + rule,
	} {
		if w := do(h, "POST", endpoint, input, cookies, origin); w.Code != http.StatusBadRequest {
			t.Fatalf("invalid rule: %d %s", w.Code, w.Body)
		}
	}
	w := do(h, "POST", endpoint, rule, cookies, origin)
	var created store.PriceAlert
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil || w.Code != http.StatusCreated || created.ID <= 0 || !created.Enabled || created.CooldownMin != 60 {
		t.Fatalf("create: %d %s, %v", w.Code, w.Body, err)
	}
	path := fmt.Sprintf("%s/%d", endpoint, created.ID)
	updated := strings.TrimSuffix(rule, "}") + `,"enabled":false,"cooldownMin":5}`
	if w := do(h, "PUT", path, updated, cookies, origin); w.Code != http.StatusOK {
		t.Fatalf("update: %d %s", w.Code, w.Body)
	}
	var items []store.PriceAlert
	w = do(h, "GET", endpoint, "", cookies, origin)
	if err := json.Unmarshal(w.Body.Bytes(), &items); err != nil || w.Code != http.StatusOK || len(items) != 1 || items[0].Enabled || items[0].CooldownMin != 5 {
		t.Fatalf("list: %d %s, %v", w.Code, w.Body, err)
	}
	for _, tc := range []struct {
		method, path, body string
		status             int
	}{
		{"GET", endpoint + "/logs", "", http.StatusOK},
		{"GET", endpoint + "/logs?limit=201", "", http.StatusBadRequest},
		{"DELETE", path, "", http.StatusOK},
		{"DELETE", path, "", http.StatusNotFound},
		{"PUT", path, rule, http.StatusNotFound},
	} {
		if w := do(h, tc.method, tc.path, tc.body, cookies, origin); w.Code != tc.status {
			t.Fatalf("%s %s: %d %s", tc.method, tc.path, w.Code, w.Body)
		}
	}
}

func TestPriceAlertLogsForSecurity(t *testing.T) {
	h, st := newTestServerStore(t)
	cookies := testAdminCookies(t, h)
	ctx := t.Context()
	now := time.Now()
	trigger := func(kind, code string, count int) store.PriceAlertLog {
		a, err := st.SavePriceAlert(ctx, store.PriceAlert{Kind: kind, Code: code, Metric: "price", Op: "gte", Threshold: 10, Enabled: true, CooldownMin: 1}, now)
		if err != nil {
			t.Fatal(err)
		}
		var result store.PriceAlertLog
		for range count {
			for _, price := range []float64{9, 11} {
				now = now.Add(time.Minute)
				entry, err := st.ObservePriceAlert(ctx, a, price, now, now)
				if err != nil {
					t.Fatal(err)
				}
				if entry != nil {
					result = *entry
				}
			}
		}
		return result
	}
	first := trigger("stock", "600519", 1)
	last := trigger("fund", "510300", 51)
	if first.ID == 0 || last.ID-first.ID != 51 {
		t.Fatal("unexpected log fixture")
	}
	read := func(query string) []store.PriceAlertLog {
		t.Helper()
		w := do(h, "GET", "/api/alerts/logs?"+query, "", cookies, "")
		var logs []store.PriceAlertLog
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &logs) != nil || logs == nil {
			t.Fatalf("%s: %d %s", query, w.Code, w.Body)
		}
		return logs
	}
	const stock, fund = "kind=stock&code=600519", "kind=fund&code=510300"
	id := fmt.Sprintf("&id=%d", first.ID)
	for _, query := range []string{stock + "&limit=1", stock + id} {
		if logs := read(query); len(logs) != 1 || logs[0].ID != first.ID {
			t.Errorf("lost earlier stock alert: %s", query)
		}
	}
	if len(read(fund+id)) != 0 || len(read(stock+"&id=999999")) != 0 {
		t.Error("missing or mismatched ID must not fall back to another log")
	}
	if logs := read("limit=50"); len(logs) != 50 || logs[0].ID != last.ID {
		t.Error("global log order changed")
	}
	for _, query := range []string{"kind=stock", "code=510300", "id=1", stock + "&id=0", fund + "&id=x", "kind=stock&code=510300", "kind=us&code=ABC"} {
		if w := do(h, "GET", "/api/alerts/logs?"+query, "", cookies, ""); w.Code != http.StatusBadRequest {
			t.Errorf("accepted %s", query)
		}
	}
	reasons := alertReasons([]store.PriceAlertLog{first}, map[string]bool{first.Code: true}, 0)
	if got := reasons[first.Code][0].Href; got != fmt.Sprintf("#/watch?kind=stock&code=600519&alertLog=%d", first.ID) {
		t.Errorf("unexpected alert destination %q", got)
	}
}

func TestAlertWatchStatusSnapshotIsAvailablePerTopic(t *testing.T) {
	h := newTestServer(t)
	cookies := testAdminCookies(t, h)
	w := do(h, http.MethodGet, "/api/alerts/watch-status", "", cookies, "")
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != "[]" {
		t.Fatalf("empty watch status snapshot: %d %s", w.Code, w.Body)
	}
}

func TestCompositeAlertsEmptyListIsJSONArray(t *testing.T) {
	h := newTestServer(t)
	cookies := testAdminCookies(t, h)
	w := do(h, http.MethodGet, "/api/alerts/composite", "", cookies, "")
	if w.Code != http.StatusOK {
		t.Fatalf("list composite alerts: %d %s", w.Code, w.Body)
	}
	if got := strings.TrimSpace(w.Body.String()); got != "[]" {
		t.Fatalf("empty composite alerts = %s, want []", got)
	}
}

func TestCompositeAlertCreatePreservesExplicitDisabledState(t *testing.T) {
	h := newTestServer(t)
	cookies := testAdminCookies(t, h)
	body := `{"name":"创建即禁用","logic":"and","enabled":false,"conditions":[{"kind":"stock","code":"600519","metric":"price","op":"gte","threshold":1},{"kind":"stock","code":"600519","metric":"price","op":"lte","threshold":200000}],"cooldownMin":5}`
	w := do(h, http.MethodPost, "/api/alerts/composite", body, cookies, "")
	if w.Code != http.StatusOK {
		t.Fatalf("create composite alert: %d %s", w.Code, w.Body)
	}
	var created store.CompositeAlert
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.Enabled {
		t.Fatal("explicit enabled=false was changed to true")
	}
	w = do(h, http.MethodGet, "/api/alerts/composite", "", cookies, "")
	if w.Code != http.StatusOK {
		t.Fatalf("list composite alerts: %d %s", w.Code, w.Body)
	}
	var listed []store.CompositeAlert
	if err := json.Unmarshal(w.Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed) != 1 || listed[0].Enabled {
		t.Fatalf("listed composite alert = %+v, want disabled", listed)
	}
}

func TestCompositeAlertUpdatePreservesEnabledWhenOmitted(t *testing.T) {
	h := newTestServer(t)
	cookies := testAdminCookies(t, h)
	base := `{"name":"沿用启用状态","logic":"and","conditions":[{"kind":"stock","code":"600519","metric":"price","op":"gte","threshold":1},{"kind":"stock","code":"600519","metric":"price","op":"lte","threshold":200000}],"cooldownMin":5}`

	created := do(h, http.MethodPost, "/api/alerts/composite", base, cookies, "")
	if created.Code != http.StatusOK {
		t.Fatalf("create enabled composite alert: %d %s", created.Code, created.Body)
	}
	var enabled store.CompositeAlert
	if err := json.Unmarshal(created.Body.Bytes(), &enabled); err != nil {
		t.Fatal(err)
	}
	updated := do(h, http.MethodPut, fmt.Sprintf("/api/alerts/composite/%d", enabled.ID), `{"name":"沿用启用状态（更新）","logic":"and","conditions":[{"kind":"stock","code":"600519","metric":"price","op":"gte","threshold":2},{"kind":"stock","code":"600519","metric":"price","op":"lte","threshold":200000}],"cooldownMin":5}`, cookies, "")
	if updated.Code != http.StatusOK {
		t.Fatalf("update enabled composite alert: %d %s", updated.Code, updated.Body)
	}
	var enabledAfter store.CompositeAlert
	if err := json.Unmarshal(updated.Body.Bytes(), &enabledAfter); err != nil {
		t.Fatal(err)
	}
	if !enabledAfter.Enabled {
		t.Fatal("omitted enabled must preserve an enabled rule")
	}

	disabledBody := strings.Replace(base, `"name":"沿用启用状态"`, `"name":"沿用禁用状态"`, 1)
	disabledBody = strings.TrimSuffix(disabledBody, "}") + `,"enabled":false}`
	disabled := do(h, http.MethodPost, "/api/alerts/composite", disabledBody, cookies, "")
	if disabled.Code != http.StatusOK {
		t.Fatalf("create disabled composite alert: %d %s", disabled.Code, disabled.Body)
	}
	var disabledAlert store.CompositeAlert
	if err := json.Unmarshal(disabled.Body.Bytes(), &disabledAlert); err != nil {
		t.Fatal(err)
	}
	updated = do(h, http.MethodPut, fmt.Sprintf("/api/alerts/composite/%d", disabledAlert.ID), strings.Replace(disabledBody, `,"enabled":false`, "", 1), cookies, "")
	if updated.Code != http.StatusOK {
		t.Fatalf("update disabled composite alert: %d %s", updated.Code, updated.Body)
	}
	var disabledAfter store.CompositeAlert
	if err := json.Unmarshal(updated.Body.Bytes(), &disabledAfter); err != nil {
		t.Fatal(err)
	}
	if disabledAfter.Enabled {
		t.Fatal("omitted enabled must preserve a disabled rule")
	}
}

func TestCompositeAlertUpdateMissingRuleReturnsNotFound(t *testing.T) {
	h := newTestServer(t)
	cookies := testAdminCookies(t, h)
	body := `{"name":"不存在的规则","logic":"and","conditions":[{"kind":"stock","code":"600519","metric":"price","op":"gte","threshold":1},{"kind":"stock","code":"600519","metric":"price","op":"lte","threshold":200000}],"cooldownMin":5}`
	if w := do(h, http.MethodPut, "/api/alerts/composite/999999", body, cookies, ""); w.Code != http.StatusNotFound {
		t.Fatalf("missing composite alert update: %d %s", w.Code, w.Body)
	}
}
