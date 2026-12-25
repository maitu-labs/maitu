package web

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"market-thermometer/internal/ai/tools"
	ds "market-thermometer/internal/datasource"
)

// 选股预备的临时表只有选股页“最新一天”的截面读：历史截面、AI / MCP 的 query_screener 都不读，和没有预备时一样。
// 预备期间条件用到近 5 年分位时写明原因；临时表删掉后选股页回到正式数据。
func TestScreenerPagePrefersPrepOnlyForLatestSection(t *testing.T) {
	srv, h, st := newTestServerWithStore(t)
	ctx := t.Context()
	if err := st.UpsertStockList(ctx, []ds.Stock{{Code: "600001", Kind: ds.KindStock}, {Code: "600002", Kind: ds.KindStock}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	bars := map[string][]ds.StockBar{}
	for _, code := range []string{"600001", "600002"} {
		for _, d := range []string{"2026-12-08", "2026-12-09", "2026-12-10"} {
			bars[code] = append(bars[code], ds.StockBar{Date: d, Close: 10, Mult: 1})
		}
	}
	cookies := do(h, http.MethodPost, "/api/auth/login", `{"password":"correct-horse"}`, nil, "").Result().Cookies()
	get := func(query string) (int, map[string]any) {
		t.Helper()
		w := do(h, http.MethodGet, "/api/screener?"+query, "", cookies, "")
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	if code, out := get("limit=5"); code != http.StatusOK || out["prep"] != nil || out["total"] != float64(0) {
		t.Fatalf("没有预备、也没有正式日线：%d %v", code, out)
	}
	if err := st.SaveScreenerPrepBars(ctx, bars, nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	// 选股页的最新一天：读临时表
	code, out := get("limit=5&refresh=1")
	if code != http.StatusOK || out["prep"] != true || out["total"] != float64(2) || out["asOf"] != "2026-12-10" || out["historyLacking"] != nil {
		t.Fatalf("预备期间的选股页：%d %v", code, out)
	}
	// 条件用到近 5 年分位：说明原因，不把空结果当结论
	code, out = get("limit=5&pePctMax=50")
	if lacking, _ := out["historyLacking"].(string); code != http.StatusOK || out["prep"] != true || !strings.Contains(lacking, "近 5 年估值分位") || out["total"] != float64(0) {
		t.Fatalf("预备期间的分位条件：%d %v", code, out)
	}
	// 历史截面：不读临时表，走正式数据（正式数据是空的）
	if code, out := get("limit=5&asOf=2026-12-10"); code != http.StatusOK || out["prep"] != nil || out["total"] != float64(0) {
		t.Fatalf("历史截面不该读临时表：%d %v", code, out)
	}
	// AI / MCP 的 query_screener：不读临时表
	res, err := (aiToolBackend{s: srv}).QueryScreener(ctx, tools.ScreenerQuery{Limit: 10})
	raw, _ := json.Marshal(res)
	if err != nil || !strings.Contains(string(raw), `"total":0`) {
		t.Fatalf("AI 工具不该读临时表：%s %v", raw, err)
	}
	// 临时表删掉：选股页回到正式数据
	if err := st.DropScreenerPrep(ctx); err != nil {
		t.Fatal(err)
	}
	srv.invalidateScreenerCache()
	if code, out := get("limit=5&refresh=1"); code != http.StatusOK || out["prep"] != nil || out["total"] != float64(0) {
		t.Fatalf("删掉临时表之后：%d %v", code, out)
	}
}
