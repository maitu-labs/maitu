package web

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// v6.1 P2b（Fable 评审 #138 建议 3）：模型说转不成规则时，本地规则解析已经认出的部分留给页面（“已识别 / 没识别”两行）。
func TestStrategyDraftUnsupportedKeepsRecognized(t *testing.T) {
	model := &chatModel{}
	model.respond = func(n int, w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"model": "stub-model", "choices": []any{map[string]any{"message": map[string]any{
			"content": `{"unsupported":"no_strategy","note":"没有卖出条件，后半句也不是策略"}`}}}})
	}
	srv := model.start(t)
	h, cookies, st, _ := newChatServer(t, srv.URL, nil)
	seedDraftSecurities(t, st)

	post := func(body map[string]any) map[string]json.RawMessage {
		t.Helper()
		raw, _ := json.Marshal(body)
		rec := do(h, http.MethodPost, "/api/ai/strategy-draft", string(raw), cookies, "http://mt.local")
		if rec.Code != http.StatusOK {
			t.Fatalf("draft = %d %s", rec.Code, rec.Body)
		}
		var out map[string]json.RawMessage
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return out
	}
	str := func(m map[string]json.RawMessage, k string) string {
		var v string
		_ = json.Unmarshal(m[k], &v)
		return v
	}
	// 本地认出了买入条件（缺卖出，不完整），其余是闲话：保留“已识别”的白话和“没识别”的片段。
	out := post(map[string]any{"text": "沪深300 站上 120 日均线买入，顺便讲个笑话", "mode": "auto"})
	if str(out, "unsupported") != "no_strategy" || str(out, "via") != "model" || string(out["complete"]) != "false" {
		t.Fatalf("unsupported = %v", out)
	}
	if rec := str(out, "recognized"); !strings.Contains(rec, "120 日均线") || !strings.Contains(rec, "买入") {
		t.Fatalf("recognized = %q", rec)
	}
	if ig := string(out["ignored"]); !strings.Contains(ig, "笑话") {
		t.Fatalf("ignored = %s", ig)
	}
	// 本地什么都没认出：不给“已识别”。
	out = post(map[string]any{"text": "给我讲个关于股市的笑话", "mode": "auto"})
	if str(out, "unsupported") != "no_strategy" || str(out, "recognized") != "" {
		t.Fatalf("nothing recognized = %v", out)
	}
	// 在一版上修改时不给（页面保留当前版本）。
	base := map[string]any{"target": map[string]any{"kind": "index", "code": "000300"}, "buyLogic": "and", "sellLogic": "or",
		"buyRules": []any{map[string]any{"type": "thermo", "op": "lt", "value": 30}}, "sellRules": []any{}}
	out = post(map[string]any{"text": "站上 60 日线再买，顺便讲个笑话", "mode": "auto", "base": base})
	if str(out, "unsupported") != "no_strategy" || str(out, "recognized") != "" {
		t.Fatalf("refine = %v", out)
	}
}
