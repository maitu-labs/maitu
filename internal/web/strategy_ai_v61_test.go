package web

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"market-thermometer/internal/backtest"
)

// v6.1 P2-1、P2-5：模型可以说“转不成规则”（unsupported 白名单），页面只显示 AI 说明和句式示例；
// 被整份拒绝时写白话“模型给的规则不合规范”；想在多个标的之间切换时提示“暂不支持……”。
type draftUnsupportedResponse struct {
	draftResponse
	Unsupported     string `json:"unsupported"`
	UnsupportedText string `json:"unsupportedText"`
	Name            string `json:"name"`
}

func postDraftV61(t *testing.T, h http.Handler, cookies []*http.Cookie, body map[string]any) draftUnsupportedResponse {
	t.Helper()
	raw, _ := json.Marshal(body)
	rec := do(h, http.MethodPost, "/api/ai/strategy-draft", string(raw), cookies, "http://mt.local")
	if rec.Code != http.StatusOK {
		t.Fatalf("draft %v = %d %s", body, rec.Code, rec.Body)
	}
	var out draftUnsupportedResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestStrategyDraftUnsupported(t *testing.T) {
	// 按原话里的暗号选回答；暗号互不包含，免得匹配到别的。
	replies := []struct{ key, reply string }{
		{"暗号甲", `{"unsupported":"no_strategy","note":"不存在稳赚不赔的策略，这句话里没有买卖条件"}`},
		{"暗号乙", `{"unsupported":"multi_target","note":"要在红利和国债之间切换"}`},
		{"暗号丙", `{"unsupported":"no_strategy","kind":"rule","buyRules":[{"type":"thermo","op":"lt","value":30}]}`},
		{"暗号丁", `{"unsupported":"leverage"}`},
		{"暗号戊", `好的，下面是策略`},
		{"暗号己", `{"kind":"rule","target":{"kind":"index","code":"000300"},"buyRules":[{"type":"valuation","op":"lt","value":30}],"sellRules":[{"type":"valuation","op":"gt","value":70}]}`},
	}
	model := &chatModel{}
	model.respond = func(n int, w http.ResponseWriter, r *http.Request) {
		user := model.body(n - 1)["messages"].([]any)[1].(map[string]any)["content"].(string)
		reply := `{}`
		for _, x := range replies {
			if strings.Contains(user, x.key) {
				reply = x.reply
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"model": "stub-model", "choices": []any{map[string]any{"message": map[string]any{"content": reply}}}})
	}
	srv := model.start(t)
	h, cookies, st, _ := newChatServer(t, srv.URL, nil)
	seedDraftSecurities(t, st)

	// 1. 没有可识别的策略：via=model，不可回测，白话由服务端给，模型的 note 照常是纯文本 AI 说明。
	out := postDraftV61(t, h, cookies, map[string]any{"text": "帮我找一个稳赚不赔的神奇策略暗号甲", "mode": "auto"})
	if out.Via != "model" || out.Unsupported != "no_strategy" || out.Complete || out.Name != "" || out.Summary != "" ||
		!strings.Contains(out.UnsupportedText, "没有可以回测的买卖规则") || out.Note != "不存在稳赚不赔的策略，这句话里没有买卖条件" || out.Fallback != "" {
		t.Fatalf("no_strategy = %+v", out)
	}
	var spec backtest.CustomSpec
	if err := json.Unmarshal(out.Spec, &spec); err != nil || len(spec.BuyRules) != 0 || len(spec.SellRules) != 0 {
		t.Fatalf("no_strategy spec = %s", out.Spec)
	}
	// 同一句话再来一次走缓存，结果一样。
	if again := postDraftV61(t, h, cookies, map[string]any{"text": "帮我找一个稳赚不赔的神奇策略暗号甲", "mode": "auto"}); again.Via != "cache" || again.Unsupported != "no_strategy" {
		t.Fatalf("no_strategy cache = %+v", again)
	}
	// 2. 多个标的之间切换。
	out = postDraftV61(t, h, cookies, map[string]any{"text": "便宜时买红利ETF，贵了换成国债ETF暗号乙", "mode": "auto"})
	if out.Unsupported != "multi_target" || !strings.HasPrefix(out.UnsupportedText, "暂不支持在多个标的之间切换") || out.Complete {
		t.Fatalf("multi_target = %+v", out)
	}
	// 3、4、5. 自相矛盾、不在白名单、不是规则格式：整份拒绝，白话“模型给的规则不合规范”，括号里写哪一项。
	for key, reason := range map[string]string{"暗号丙": "说了转不成规则，又给了规则字段", "暗号丁": "unsupported=leverage 不在白名单", "暗号戊": "没有按规则格式输出"} {
		out := postDraftV61(t, h, cookies, map[string]any{"text": "随便说说" + key, "mode": "auto"})
		want := "模型给的规则不合规范（" + reason + "），已整份拒绝" + draftFallbackSuffix
		if out.Via != "rules" || out.Fallback != want || out.Unsupported != "" || strings.Contains(out.Fallback, "JSON") {
			t.Fatalf("%s = %+v", key, out)
		}
	}
	// 6. 本地规则解析已经完整、模型却说转不成规则：用本地的，写一行“模型认为……”。
	out = postDraftV61(t, h, cookies, map[string]any{"text": "温度低于30买入，高于70卖出，暗号甲", "mode": "auto"})
	if out.Via != "rules" || !out.Complete || out.Unsupported != "" || out.Fallback != "模型认为这句话里没有可以回测的买卖规则"+draftFallbackSuffix || out.Name != "沪深300 温度低于30" {
		t.Fatalf("local complete + unsupported = %+v", out)
	}
	// 7. 在一版上修改时模型说转不成规则：不退回 base，返回 unsupported，页面保留当前版本。
	base := map[string]any{"target": map[string]any{"kind": "index", "code": "000300"}, "buyLogic": "and", "sellLogic": "or",
		"buyRules": []any{map[string]any{"type": "thermo", "op": "lt", "value": 30}}, "sellRules": []any{map[string]any{"type": "thermo", "op": "gt", "value": 70}}}
	out = postDraftV61(t, h, cookies, map[string]any{"text": "今天天气怎么样暗号甲", "mode": "auto", "base": base})
	if out.Via != "model" || out.Unsupported != "no_strategy" || out.Complete {
		t.Fatalf("refine unsupported = %+v", out)
	}
	// 8. 模型给了一条只买卖一个标的的规则，但原话要在两只 ETF 之间切换：照常给规则，另加一行“暂不支持……”。
	out = postDraftV61(t, h, cookies, map[string]any{"text": "沪深300 估值便宜的时候买红利ETF，估值贵了就换成国债ETF暗号己", "mode": "auto"})
	if out.Via != "model" || !out.Complete || !strings.Contains(strings.Join(out.Warnings, ""), "暂不支持在多个标的之间切换") {
		t.Fatalf("switch hint (model) = %+v", out)
	}
	// 没配模型、只用规则解析时也提示；轮动句式（本来就是在几只之间换）不提示。
	out = postDraftV61(t, h, cookies, map[string]any{"text": "沪深300 估值便宜的时候买红利ETF，估值贵了就换成国债ETF", "mode": "rules"})
	if !strings.Contains(strings.Join(out.Warnings, ""), "暂不支持在多个标的之间切换") {
		t.Fatalf("switch hint (rules) = %+v", out)
	}
	// 在一版上修改时“把 A 换成 B”是换标的，不提示。
	out = postDraftV61(t, h, cookies, map[string]any{"text": "把沪深300ETF换成中证500ETF", "mode": "rules", "base": base})
	if strings.Contains(strings.Join(out.Warnings, ""), "暂不支持") {
		t.Fatalf("refine switch hint = %+v", out)
	}
	out = postDraftV61(t, h, cookies, map[string]any{"text": "从 510300、510500、159915、518880 里每月持有近 60 日涨幅最高的 1 只", "mode": "rules"})
	if out.Kind != "rotation" || strings.Contains(strings.Join(out.Warnings, ""), "暂不支持") || out.Name != "4只ETF月度轮动" {
		t.Fatalf("rotation = %+v", out)
	}
	// 系统提示写明可以不给规则，且轮动不算 multi_target。
	sys := model.body(0)["messages"].([]any)[0].(map[string]any)["content"].(string)
	if !strings.Contains(sys, `"unsupported"`) || !strings.Contains(sys, "不算 multi_target") {
		t.Fatalf("system prompt = %s", sys)
	}
}

func TestDraftWantsSwitch(t *testing.T) {
	for text, want := range map[string]bool{
		"沪深300 估值便宜的时候买红利ETF，估值贵了就换成国债ETF":              true,
		"跌多了买 510300，涨多了切换到 511010":                     true,
		"在沪深300、中证500、创业板和黄金这几只 ETF 之间，每个月换到最近走得最强的那一只": false, // 只提到一次 ETF，是轮动
		"止损换成 10%": false,
		"红利ETF 站上 120 日线买入，跌破卖出":        false,
		"沪深300ETF 和 中证500ETF 都可以，站上均线买": false, // 没有切换的说法
	} {
		if got := draftWantsSwitch(text); got != want {
			t.Errorf("draftWantsSwitch(%q) = %v, want %v", text, got, want)
		}
	}
}
