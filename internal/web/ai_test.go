package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"market-thermometer/internal/backtest"
	ds "market-thermometer/internal/datasource"
)

func TestOfflineResearchBriefAndStrategyDraft(t *testing.T) {
	h := newTestServer(t)
	cookies := testAdminCookies(t, h)
	w := do(h, "POST", "/api/ai/research-brief", `{"model":false}`, cookies, "http://mt.local")
	var brief struct {
		Sections []briefSection `json:"sections"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &brief); err != nil || w.Code != 200 || len(brief.Sections) != 5 {
		t.Fatalf("research brief: %d %s %v", w.Code, w.Body, err)
	}
	w = do(h, "POST", "/api/ai/strategy-draft", `{"text":"MA20 上穿 MA60 买入，RSI14 高于 70 卖出，止损 8%"}`, cookies, "http://mt.local")
	var draft backtest.StrategyDraft
	if err := json.Unmarshal(w.Body.Bytes(), &draft); err != nil || w.Code != 200 || len(draft.BuyRules) != 1 || len(draft.SellRules) != 1 || draft.BuyRules[0].Param2 != 60 || draft.StopLossPct != 8 {
		t.Fatalf("strategy draft: %d %s %v", w.Code, w.Body, err)
	}
	if w := do(h, "POST", "/api/ai/strategy-draft", `{"text":"ROE大于10且神秘指标上涨买入，止损8%"}`, cookies, "http://mt.local"); w.Code != 400 {
		t.Fatalf("unknown clause accepted: %d %s", w.Code, w.Body)
	}
}

// 旧请求体 {text, model:true} 与新路径共用一道门：原话进分隔块、严格解码（未知字段、plugin 字段整份拒绝）、
// 取值范围、计次与缓存，只把结果摊平成旧的 StrategyDraft。
func TestOptionalResearchModelDraft(t *testing.T) {
	const valid = `{"buyLogic":"and","sellLogic":"or","buyRules":[{"type":"roe","op":"gte","value":12}],"sellRules":[],"stopLossPct":8}`
	results := map[string]string{
		"普通 JSON":    valid,
		"大写围栏":       "```JSON\r\n" + valid + "\r\n```",
		"普通围栏":       "```\n" + valid + "\n```",
		"附加字段":       strings.TrimSuffix(valid, "}") + `,"comment":"{附加说明}"}`,
		"插件字段":       strings.TrimSuffix(valid, "}") + `,"plugin":"evil"}`,
		"前后有说明":      "以下是策略草稿。\n```json\n" + valid + "\n```\n请核对规则。",
		"非法 JSON":    `{"buyRules":[{]}`,
		"数组":         "[" + valid + "]",
		"两个 JSON 对象": valid + "\n" + valid,
		"未知规则":       strings.Replace(valid, `"roe"`, `"unknown"`, 1),
		"轮动输出":       `{"kind":"rotation","rotation":{"universe":["510300","159915"],"lookback":20,"top":1}}`,
		"无可识别策略":     `{"unsupported":"no_strategy","note":"没有买卖条件"}`,
	}
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer local-test" {
			t.Errorf("model request: %s %s", r.URL.Path, r.Header.Get("Authorization"))
		}
		var req struct{ Messages []struct{ Content string } }
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Messages) != 2 {
			http.Error(w, "invalid model request", http.StatusBadRequest)
			return
		}
		calls.Add(1)
		user := req.Messages[1].Content
		if !strings.Contains(user, "<<<UNTRUSTED") {
			t.Errorf("user text not fenced: %s", user)
		}
		reply := "{}"
		for key, v := range results {
			if strings.Contains(user, key) {
				reply = v
			}
		}
		writeJSON(w, 200, map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": reply}}}})
	}))
	defer upstream.Close()
	t.Setenv("MT_RESEARCH_AI_BASE_URL", upstream.URL+"/v1")
	t.Setenv("MT_RESEARCH_AI_MODEL", "mock")
	t.Setenv("MT_RESEARCH_AI_API_KEY", "local-test")
	h, st := newTestServerStore(t)
	if err := st.UpsertStockList(t.Context(), []ds.Stock{{Code: "510300"}, {Code: "159915"}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	cookies := testAdminCookies(t, h)
	cases := []struct {
		name   string
		status int
		match  string
	}{
		{"普通 JSON", 200, `"type":"roe"`},
		{"大写围栏", 200, `"type":"roe"`},
		{"普通围栏", 200, `"type":"roe"`},
		{"附加字段", 400, "含未知字段 comment"},
		{"插件字段", 400, "含不允许的 plugin 字段"},
		{"前后有说明", 400, "没有按规则格式输出"},
		{"非法 JSON", 400, "规则格式不完整"},
		{"数组", 400, "没有按规则格式输出"},
		{"两个 JSON 对象", 400, "规则格式不完整"},
		{"未知规则", 400, "不在白名单"},
		{"轮动输出", 400, "轮动策略"},
		{"无可识别策略", 400, "没有可以回测的买卖规则"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body, _ := json.Marshal(map[string]any{"text": tc.name, "model": true})
			w := do(h, "POST", "/api/ai/strategy-draft", string(body), cookies, "http://mt.local")
			if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.match) {
				t.Fatalf("model draft: %d %s", w.Code, w.Body)
			}
			if w.Code == 200 && strings.Contains(w.Body.String(), `"kind"`) {
				t.Fatalf("legacy response must stay flat: %s", w.Body)
			}
		})
	}
	// 同一句话再来一次命中缓存，不再调模型。
	before := calls.Load()
	if w := do(h, "POST", "/api/ai/strategy-draft", `{"text":"普通 JSON","model":true}`, cookies, "http://mt.local"); w.Code != 200 || calls.Load() != before {
		t.Fatalf("legacy cache: %d calls %d→%d", w.Code, before, calls.Load())
	}
	// 每次真正调用模型都计入“一句话建策略”（不合格的输出也计次）。
	var usage aiUsageView
	_ = json.Unmarshal(do(h, http.MethodGet, "/api/ai/usage", "", cookies, "").Body.Bytes(), &usage)
	used := -1
	for _, k := range usage.Kinds {
		if k.Kind == strategyDraftKind {
			used = k.Used
		}
	}
	if used != len(cases) || int(calls.Load()) != len(cases) {
		t.Fatalf("usage = %d, calls = %d, want %d", used, calls.Load(), len(cases))
	}
}
