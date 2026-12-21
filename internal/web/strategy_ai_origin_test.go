package web

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"market-thermometer/internal/backtest"
	"market-thermometer/internal/store"
)

// v7-W5：AI 来源加固。模型产出的规则（草稿接口记过指纹）保存时把来源改成“我的”再提交，服务端仍记为 AI；
// 改回测区间和成本不影响命中；手改过一个数就不算模型原样产出。“我的”策略存成模型产出的新一版、旧接口保存都被拒绝。
func TestAIDraftSpecForcesAISource(t *testing.T) {
	model := &chatModel{}
	model.respond = func(n int, w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"model": "stub-model", "choices": []any{map[string]any{"message": map[string]any{"content": draftModelReplies["正常"]}}}})
	}
	srv := model.start(t)
	h, cookies, st, _ := newChatServer(t, srv.URL, nil)
	seedDraftSecurities(t, st)

	out := postDraft(t, h, cookies, map[string]any{"text": "神秘正常策略", "mode": "auto"})
	if out.Via != "model" || !out.Complete {
		t.Fatalf("model draft = %+v", out)
	}
	var spec map[string]any
	if err := json.Unmarshal(out.Spec, &spec); err != nil {
		t.Fatal(err)
	}
	create := func(name string, spec map[string]any, origin map[string]any) (int, string, string) {
		t.Helper()
		body := map[string]any{"kind": "rule", "name": name, "spec": spec}
		if origin != nil {
			body["origin"] = origin
		}
		raw, _ := json.Marshal(body)
		rec := do(h, http.MethodPost, "/api/strategies", string(raw), cookies, "http://mt.local")
		var v struct {
			Key      string `json:"key"`
			Strategy struct {
				Source string `json:"source"`
				Origin *struct {
					Type  string `json:"type"`
					Model string `json:"model"`
				} `json:"origin"`
			} `json:"strategy"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &v)
		originType := ""
		if v.Strategy.Origin != nil {
			originType = v.Strategy.Origin.Type
		}
		return rec.Code, v.Key, v.Strategy.Source + "|" + originType
	}

	// 1. 前端把来源写成“我的”（不带 origin）：仍记为 AI。
	code, aiKey, src := create("改成我的", spec, nil)
	if code != http.StatusCreated || src != "ai|ai" {
		t.Fatalf("模型产出的规则应记为 AI：%d %s", code, src)
	}
	// 2. 带 template 来历、只改了回测区间和成本：仍命中。
	shifted := clone(spec)
	shifted["from"], shifted["costBps"] = "2016-01-01", 3
	if code, _, src := create("改了区间", shifted, map[string]any{"type": "template"}); code != http.StatusCreated || src != "ai|ai" {
		t.Fatalf("只改回测口径仍应记为 AI：%d %s", code, src)
	}
	// 3. 手改了止损：不是模型原样产出，按请求记为“我的”。
	edited := clone(spec)
	edited["stopLossPct"] = 9
	code, userKey, src := create("手改过", edited, nil)
	if code != http.StatusCreated || src != "user|" {
		t.Fatalf("手改过的规则按请求记来源：%d %s", code, src)
	}
	// 4. “我的”策略的新一版是模型原样产出的规则：拒绝，提示另存为 AI 策略。
	raw, _ := json.Marshal(map[string]any{"spec": spec})
	if rec := do(h, http.MethodPut, "/api/strategies/"+userKey, string(raw), cookies, "http://mt.local"); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "另存为一条 AI 策略") {
		t.Fatalf("我的策略存成 AI 规则 = %d %s", rec.Code, rec.Body)
	}
	// 库里这条“我的”策略的规则本来就和模型产出一样（例如先手写、后来模型碰巧给出同一条）：只改名称、重发同一份规则不拒绝。
	var same backtest.CustomSpec
	if err := json.Unmarshal(out.Spec, &same); err != nil || backtest.ValidateCustomSpec(&same) != nil {
		t.Fatalf("spec: %v", err)
	}
	id, err := st.CreateCustomStrategy(t.Context(), store.CustomStrategyItem{Name: "先手写", Spec: same}, store.StrategySourceUser, nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	sameRaw, _ := json.Marshal(map[string]any{"name": "改个名", "spec": spec})
	if rec := do(h, http.MethodPut, "/api/strategies/cs:"+strconv.FormatInt(id, 10), string(sameRaw), cookies, "http://mt.local"); rec.Code != http.StatusOK {
		t.Fatalf("规则没变的改名 = %d %s", rec.Code, rec.Body)
	}
	// AI 策略自己的新一版照常保存。
	if rec := do(h, http.MethodPut, "/api/strategies/"+aiKey, string(raw), cookies, "http://mt.local"); rec.Code != http.StatusOK {
		t.Fatalf("AI 策略的新一版 = %d %s", rec.Code, rec.Body)
	}
	// 5. 旧接口保存同一条规则：拒绝。
	raw, _ = json.Marshal(map[string]any{"name": "旧接口", "spec": spec})
	if rec := do(h, http.MethodPost, "/api/custom-strategies", string(raw), cookies, "http://mt.local"); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "AI 生成") {
		t.Fatalf("旧接口保存 AI 规则 = %d %s", rec.Code, rec.Body)
	}
	raw, _ = json.Marshal(map[string]any{"name": "旧接口手改", "spec": edited})
	if rec := do(h, http.MethodPost, "/api/custom-strategies", string(raw), cookies, "http://mt.local"); rec.Code != http.StatusOK {
		t.Fatalf("旧接口保存手改过的规则 = %d %s", rec.Code, rec.Body)
	}
	// 旧接口更新已有策略：库里规则本来就和模型产出一样，只改名称、规则不变，不拦（Fable 评审 #148 建议）；
	// 把另一条手写策略改成模型原样产出的规则，仍然拦。
	raw, _ = json.Marshal(map[string]any{"name": "旧接口改名", "spec": spec})
	if rec := do(h, http.MethodPut, "/api/custom-strategies/"+strconv.FormatInt(id, 10), string(raw), cookies, "http://mt.local"); rec.Code != http.StatusOK {
		t.Fatalf("旧接口规则没变的更新 = %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, http.MethodPut, "/api/custom-strategies/"+strings.TrimPrefix(userKey, "cs:"), string(raw), cookies, "http://mt.local"); rec.Code != http.StatusConflict {
		t.Fatalf("旧接口把手写策略改成 AI 规则 = %d %s", rec.Code, rec.Body)
	}
}

func clone(m map[string]any) map[string]any {
	b, _ := json.Marshal(m)
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	return out
}

// 指纹只看规则：标的显示名、回测区间、成本、执行延迟不同也一样；轮动标的池顺序不影响；规则数值不同就不同。
func TestSpecFingerprintIgnoresBacktestSettings(t *testing.T) {
	base := backtest.CustomSpec{Target: backtest.CustomTarget{Kind: "index", Code: "000905", Name: "中证500"}, BuyLogic: "and", SellLogic: "or",
		BuyRules: []backtest.CustomRule{{Type: "price_ma", Op: "gt", Param1: 120}}, SellRules: []backtest.CustomRule{{Type: "price_ma", Op: "lt", Param1: 120}}}
	other := base
	other.Target.Name, other.From, other.To, other.Split, other.CostBps, other.ExecLag = "", "2016-01-01", "2024-12-31", "2020-01-01", 3, 1
	if customSpecFingerprint(base) != customSpecFingerprint(other) {
		t.Fatal("回测口径不同不应改变指纹")
	}
	changed := base
	changed.BuyRules = []backtest.CustomRule{{Type: "price_ma", Op: "gt", Param1: 121}}
	if customSpecFingerprint(base) == customSpecFingerprint(changed) {
		t.Fatal("规则数值不同指纹应不同")
	}
	a := backtest.RotationSpec{Universe: []string{"510300", "159915"}, Lookback: 60, Factor: "roc", Frequency: "monthly", Top: 1}
	b := a
	b.Universe, b.CostBps = []string{"159915", "510300"}, 8
	if rotationSpecFingerprint(a) != rotationSpecFingerprint(b) {
		t.Fatal("标的池顺序和成本不应改变轮动指纹")
	}
	if customSpecFingerprint(backtest.CustomSpec{Rotation: &a}) != rotationSpecFingerprint(a) {
		t.Fatal("旧接口里的轮动按轮动指纹算")
	}
}
