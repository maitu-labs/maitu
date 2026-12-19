package web

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"market-thermometer/internal/engine"
)

// v6 A1：生效方案是“只看估值仓位”（position.rule = valuation）时，回测页预览旧的“方案C+昂贵卖顶”方案。
// 后端把请求参数合并到生效参数上，position.rule 为空时不进 JSON，缺这个键就会继承生效方案的 valuation，
// 回测结果和版本号都和生效方案一样（模板高亮弹回生效方案，“切不过去”）。前端因此显式发送空 rule；
// 这里锁住后端合并口径：缺键继承生效值，显式空值按分层持仓回测。
func TestBacktestPreviewLegacySetWhileValuationRuleActive(t *testing.T) {
	h, st := newTestServerStore(t)
	ctx := context.Background()
	active := engine.CalibratedParams()
	legacy := engine.LegacyCalibratedParams()
	if active.Version() == legacy.Version() {
		t.Fatal("calibrated and legacy params must differ")
	}
	if err := st.SaveParams(ctx, "方案C+昂贵卖顶（默认校准）", legacy, false, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveParams(ctx, "只看估值仓位（V14b 默认）", active, true, time.Now()); err != nil {
		t.Fatal(err)
	}
	ck := do(h, "POST", "/api/auth/login", `{"password":"correct-horse"}`, nil, "").Result().Cookies()

	legacyJSON, err := json.Marshal(legacy) // 与 GET /api/params 返回的一样：rule 为空时没有这个键
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	if err := json.Unmarshal(legacyJSON, &raw); err != nil {
		t.Fatal(err)
	}
	if _, ok := raw["position"].(map[string]any)["rule"]; ok {
		t.Fatal("legacy params unexpectedly serialise position.rule")
	}

	version := func(params map[string]any) (string, string) {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"params": params, "config": map[string]any{"from": "2019-06-01", "split": "2020-01-01"}})
		w := do(h, "POST", "/api/backtest", string(body), ck, "http://mt.local")
		if w.Code != 200 {
			t.Fatalf("backtest: %d %s", w.Code, w.Body)
		}
		var out struct {
			ParamsVersion string `json:"paramsVersion"`
			ActiveVersion string `json:"activeVersion"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out.ParamsVersion, out.ActiveVersion
	}

	if got, act := version(raw); got != active.Version() || act != active.Version() {
		t.Fatalf("missing rule key should inherit the active rule (documented merge): got %s active %s", got, act)
	}

	raw["position"].(map[string]any)["rule"] = ""
	raw["valuationMode"] = "erp"
	if got, act := version(raw); got != legacy.Version() || act != active.Version() {
		t.Fatalf("explicit empty rule should preview the legacy set: got %s want %s (active %s)", got, legacy.Version(), act)
	}
}
