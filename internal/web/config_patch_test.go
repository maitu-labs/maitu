package web

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"market-thermometer/internal/config"
	"market-thermometer/internal/store"
)

type configPatchResponse struct {
	OK              bool          `json:"ok"`
	Changed         []string      `json:"changed"`
	Config          config.Config `json:"config"`
	HotApplied      []string      `json:"hotApplied"`
	RestartRequired bool          `json:"restartRequired"`
	RestartKeys     []string      `json:"restartKeys"`
	Error           string        `json:"error"`
}

func patchConfig(t *testing.T, h http.Handler, cookie *http.Cookie, body string) (int, configPatchResponse) {
	t.Helper()
	rec := do(h, http.MethodPatch, "/api/config", body, []*http.Cookie{cookie}, "http://localhost")
	var resp configPatchResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	return rec.Code, resp
}

func storedConfigJSON(t *testing.T, st *store.Store) string {
	t.Helper()
	cfg, _, _, ok, err := st.LoadAppConfig(t.Context())
	if err != nil || !ok {
		t.Fatalf("load config ok=%v err=%v", ok, err)
	}
	b, _ := json.Marshal(cfg)
	return string(b) + "|key=" + cfg.AI.APIKey
}

func patchAudits(t *testing.T, st *store.Store) []store.AuditEntry {
	t.Helper()
	items, err := st.RecentAudits(t.Context(), "config.patch", 50)
	if err != nil {
		t.Fatal(err)
	}
	return items
}

// 改一个资讯源开关：落库、GET 读回、写审计；AI 密钥与插件不受影响。
func TestConfigPatchNewsSourcePersists(t *testing.T) {
	h, cookie, st := newConfigTestServer(t, func(context.Context) error { return nil })
	seed, _, _, _, _ := st.LoadAppConfig(t.Context())
	seed.AI.APIKey = "sk-fixture-secret"
	if err := st.SaveAppConfigWithAIKey(t.Context(), seed, "db", time.Now()); err != nil {
		t.Fatal(err)
	}
	before := getConfig(t, h, cookie).Config
	if len(before.News.Sources) < 2 {
		t.Fatalf("default news sources too short for the fixture: %v", before.News.Sources)
	}
	want := before.News.Sources[1:]
	body, _ := json.Marshal(map[string]any{"news": map[string]any{"sources": want}})
	code, resp := patchConfig(t, h, cookie, string(body))
	if code != http.StatusOK || !resp.OK {
		t.Fatalf("patch status=%d resp=%+v", code, resp)
	}
	if !slices.Equal(resp.Changed, []string{"news.sources"}) || resp.RestartRequired || !slices.Contains(resp.HotApplied, "runtime") {
		t.Fatalf("unexpected patch response: %+v", resp)
	}
	after := getConfig(t, h, cookie).Config
	if !slices.Equal(after.News.Sources, want) {
		t.Fatalf("news.sources after reload = %v, want %v", after.News.Sources, want)
	}
	// 其余设置保持原样。
	if after.Listen != before.Listen || after.Crypto.Primary != before.Crypto.Primary || after.News.Enabled != before.News.Enabled {
		t.Fatalf("unrelated settings changed: before=%+v after=%+v", before, after)
	}
	loaded, _, _, _, _ := st.LoadAppConfig(t.Context())
	if loaded.AI.APIKey != "sk-fixture-secret" {
		t.Fatal("PATCH must keep the stored AI key")
	}
	if len(loaded.Plugins) != 1 || loaded.Plugins[0].Dir != "/safe/plugin" {
		t.Fatalf("PATCH must keep stored plugins: %+v", loaded.Plugins)
	}
	audits := patchAudits(t, st)
	if len(audits) != 1 {
		t.Fatalf("want 1 config.patch audit, got %d", len(audits))
	}
	if paths, _ := json.Marshal(audits[0].Detail["paths"]); string(paths) != `["news.sources"]` {
		t.Fatalf("audit paths = %s", paths)
	}
	if strings.Contains(string(mustJSON(t, audits[0].Detail)), "sk-fixture-secret") {
		t.Fatal("audit must not contain the AI key")
	}
}

// 关掉资讯采集并清空资讯源：不能被 Normalize 回填成默认源。
func TestConfigPatchKeepsExplicitEmptyNewsSources(t *testing.T) {
	h, cookie, st := newConfigTestServer(t, nil)
	code, resp := patchConfig(t, h, cookie, `{"news":{"enabled":false,"sources":[]}}`)
	if code != http.StatusOK {
		t.Fatalf("patch status=%d resp=%+v", code, resp)
	}
	loaded, _, _, _, _ := st.LoadAppConfig(t.Context())
	if loaded.News.Enabled || len(loaded.News.Sources) != 0 {
		t.Fatalf("explicit empty news sources reverted: %+v", loaded.News)
	}
}

// 对象按键合并：只改一个分类的通知阈值，其余分类不动。
func TestConfigPatchMergesMapKeys(t *testing.T) {
	h, cookie, st := newConfigTestServer(t, nil)
	before, _, _, _, _ := st.LoadAppConfig(t.Context())
	code, resp := patchConfig(t, h, cookie, `{"news":{"notify":{"thresholds":{"crypto":2}}}}`)
	if code != http.StatusOK {
		t.Fatalf("patch status=%d resp=%+v", code, resp)
	}
	after, _, _, _, _ := st.LoadAppConfig(t.Context())
	for key, v := range before.News.Notify.Thresholds {
		want := v
		if key == "crypto" {
			want = 2
		}
		if after.News.Notify.Thresholds[key] != want {
			t.Fatalf("threshold %s = %d, want %d", key, after.News.Notify.Thresholds[key], want)
		}
	}
}

// 白名单之外、null、类型不对、校验不过：整体拒绝，一项都不写，也不写审计。
func TestConfigPatchRejectsWithoutWriting(t *testing.T) {
	h, cookie, st := newConfigTestServer(t, nil)
	seed, _, _, _, _ := st.LoadAppConfig(t.Context())
	seed.AI.APIKey = "sk-fixture-secret"
	seed.HTTPProxy = "http://user:pass@127.0.0.1:7890"
	if err := st.SaveAppConfigWithAIKey(t.Context(), seed, "db", time.Now()); err != nil {
		t.Fatal(err)
	}
	before := storedConfigJSON(t, st)
	cases := map[string]string{
		"listen":                 `{"listen":"0.0.0.0:80"}`,
		"allowedHosts":           `{"allowedHosts":["evil.example"]}`,
		"httpProxy":              `{"httpProxy":"http://127.0.0.1:1"}`,
		"ai key":                 `{"ai":{"apiKey":"sk-evil"}}`,
		"ai baseUrl":             `{"ai":{"baseUrl":"https://evil.example/v1"}}`,
		"ai enabled":             `{"ai":{"enabled":true}}`,
		"plugins":                `{"plugins":[{"dir":"/evil","command":["sh"]}]}`,
		"dbPath":                 `{"dbPath":"/tmp/x.db"}`,
		"crypto options secret":  `{"crypto":{"options":{"okx":{"apiKey":"x"}}}}`,
		"stocks":                 `{"stocks":{"concurrency":8}}`,
		"news proxy":             `{"news":{"proxy":true}}`,
		"news push dryRun":       `{"news":{"push":{"dryRun":true}}}`,
		"pm book":                `{"polymarket":{"book":{"everyMs":100}}}`,
		"pm shadow":              `{"polymarket":{"strategy":{"shadow":false}}}`,
		"realtime":               `{"realtime":{"disabled":true}}`,
		"mixed allowed + denied": `{"news":{"enabled":false},"listen":"0.0.0.0:80"}`,
		"null subtree":           `{"crypto":null}`,
		"null leaf":              `{"news":{"notify":null}}`,
		"null in list":           `{"news":{"sources":[null]}}`,
		"scalar over object":     `{"news":"off"}`,
		"object over leaf":       `{"news":{"sources":{"cls":true}}}`,
		"unknown threshold key":  `{"news":{"notify":{"thresholds":{"evil":1}}}}`,
		"wrong type":             `{"news":{"enabled":"yes"}}`,
		"normalize error":        `{"crypto":{"primary":"ftx"}}`,
		"bad backfill":           `{"backfillStart":"yesterday"}`,
		"empty object":           `{}`,
		"not an object":          `["news"]`,
		"null body":              `null`,
	}
	for name, body := range cases {
		code, resp := patchConfig(t, h, cookie, body)
		if code != http.StatusBadRequest {
			t.Fatalf("%s: status=%d resp=%+v, want 400", name, code, resp)
		}
		if resp.Error == "" {
			t.Fatalf("%s: rejection must explain why", name)
		}
		if got := storedConfigJSON(t, st); got != before {
			t.Fatalf("%s: rejected patch changed the stored config", name)
		}
	}
	if audits := patchAudits(t, st); len(audits) != 0 {
		t.Fatalf("rejected patches must not be audited: %+v", audits)
	}
	if code, resp := patchConfig(t, h, cookie, `{"listen":"0.0.0.0:80","ai":{"apiKey":"x"}}`); code != http.StatusBadRequest || !strings.Contains(resp.Error, "ai.apiKey") || !strings.Contains(resp.Error, "listen") {
		t.Fatalf("rejection should name every denied path: %d %+v", code, resp)
	}
}

// 重复键不能绕过白名单：校验用的 map 里后者覆盖前者，写配置时也只能用校验过的那份。
func TestConfigPatchDuplicateKeysCannotBypassWhitelist(t *testing.T) {
	h, cookie, st := newConfigTestServer(t, nil)
	before, _, _, _, _ := st.LoadAppConfig(t.Context())
	cases := []string{
		`{"news":{"llmTags":true},"ai":{"baseUrl":"https://evil.example/v1"},"ai":{}}`,
		`{"news":{"llmTags":true},"polymarket":{"book":{"everyMs":100},"strategy":{"shadow":false}},"polymarket":{"everyMin":12}}`,
		`{"news":{"proxy":true,"llmTags":true},"news":{"llmTags":true}}`,
	}
	for _, body := range cases {
		code, resp := patchConfig(t, h, cookie, body)
		if code != http.StatusOK {
			t.Fatalf("%s: status=%d resp=%+v", body, code, resp)
		}
		if resp.RestartRequired || len(resp.RestartKeys) != 0 {
			t.Fatalf("%s: restart-only keys leaked through duplicate keys: %+v", body, resp.RestartKeys)
		}
	}
	after, _, _, _, _ := st.LoadAppConfig(t.Context())
	if after.AI.BaseURL != before.AI.BaseURL {
		t.Fatalf("ai.baseUrl changed through a duplicate key: %q", after.AI.BaseURL)
	}
	if after.Polymarket.Book.EveryMs != before.Polymarket.Book.EveryMs || after.Polymarket.Strategy.Shadow != before.Polymarket.Strategy.Shadow {
		t.Fatalf("polymarket.book / shadow changed through a duplicate key: %+v %+v", after.Polymarket.Book, after.Polymarket.Strategy)
	}
	if after.News.Proxy != before.News.Proxy {
		t.Fatal("news.proxy changed through a duplicate key")
	}
	if !after.News.LLMTags || after.Polymarket.EveryMin != 12 {
		t.Fatalf("the validated (last) values should be applied: llmTags=%v everyMin=%d", after.News.LLMTags, after.Polymarket.EveryMin)
	}
}

func TestConfigPatchRequiresLogin(t *testing.T) {
	h, _, _ := newConfigTestServer(t, nil)
	if rec := do(h, http.MethodPatch, "/api/config", `{"news":{"enabled":false}}`, nil, "http://localhost"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous PATCH status=%d", rec.Code)
	}
}

// 覆盖全部白名单路径的一次 PATCH：同步器能热生效，主系列变化时提示重启监听器，且这份样例确实覆盖了每条白名单——新增白名单必须补样例。
const configPatchAllPaths = `{
  "backfillStart": "2010-01-04",
  "news": {
    "enabled": true, "sources": ["cls"], "llmTags": false,
    "retention": {"defaultDays": 10, "importantDays": 200, "announcementDays": 200},
    "push": {"enabled": false, "minImportance": 3, "watchedMinImportance": 2, "quietStart": "22:00", "quietEnd": "07:00"},
    "notify": {"thresholds": {"macro": 1}, "mineBoost": true, "perMinute": 4, "quietStart": "23:00", "quietEnd": "07:30"}
  },
  "crypto": {
    "collect": "on", "sources": ["okx"], "primary": "okx", "symbols": ["BTCUSDT"], "history": {"1d": 100}, "everyMin": 20,
    "perp": {"enabled": true, "venues": ["okx"], "symbols": ["BTCUSDT"], "history": {"1h": 10}, "fundingDays": 30, "oiPeriod": "1H", "oiDays": 10}
  },
  "polymarket": {
    "collect": "on",
    "source": "polymarket", "series": ["btc-up-or-down-15m"], "historyDays": 7, "everyMin": 15,
    "strategy": {"minEdge": 0.05, "df": 6}
  }
}`

func TestConfigPatchWhitelistIsHotReloadable(t *testing.T) {
	var patch map[string]any
	if err := json.Unmarshal([]byte(configPatchAllPaths), &patch); err != nil {
		t.Fatal(err)
	}
	leaves, err := configPatchLeaves(patch)
	if err != nil {
		t.Fatal(err)
	}
	for _, pattern := range configPatchPaths {
		covered := false
		for _, leaf := range leaves {
			if configPatchMatches(pattern, strings.Split(leaf, ".")) {
				covered = true
				break
			}
		}
		if !covered {
			t.Fatalf("whitelist path %s has no sample in configPatchAllPaths", pattern)
		}
	}
	h, cookie, st := newConfigTestServer(t, func(context.Context) error { return nil })
	code, resp := patchConfig(t, h, cookie, configPatchAllPaths)
	if code != http.StatusOK {
		t.Fatalf("patch status=%d resp=%+v", code, resp)
	}
	if !resp.RestartRequired || !slices.Equal(resp.RestartKeys, []string{"polymarket.book", "polymarket.arb"}) || !slices.Contains(resp.HotApplied, "runtime") {
		t.Fatalf("expected hot reload and collector restart: %+v", resp.RestartKeys)
	}
	loaded, _, _, _, _ := st.LoadAppConfig(t.Context())
	if loaded.BackfillStart != "2010-01-04" || loaded.Crypto.Primary != "okx" || !loaded.Crypto.Perp.Enabled ||
		loaded.Polymarket.EveryMin != 15 || loaded.Polymarket.Strategy.MinEdge != 0.05 || loaded.News.Notify.PerMinute != 4 {
		t.Fatalf("patched values not persisted: %+v", loaded)
	}
	// 配置元数据里声明“需重启”的键，一个都不能出现在白名单里。
	for _, key := range configRestartKeys {
		for _, pattern := range configPatchPaths {
			if pattern == key || strings.HasPrefix(pattern, key+".") {
				t.Fatalf("restart-only key %s is whitelisted as %s", key, pattern)
			}
		}
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
