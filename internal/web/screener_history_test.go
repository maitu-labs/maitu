package web

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
)

// 长历史还没就绪（首次安装的第二遍没做完）：普通筛选照常；用到近 5 年分位的条件说明原因、不把空结果当结论；
// 历史截面不给。就绪之后都恢复。
func TestScreenerWhileLongHistoryPending(t *testing.T) {
	h, st := newTestServerStore(t)
	ctx := t.Context()
	day := "2026-11-30"
	for _, code := range []string{"600001", "600002", "600003"} {
		pe := 10.0
		if err := st.UpsertStockList(ctx, []ds.Stock{{Code: code, Kind: ds.KindStock}}, time.Now()); err != nil {
			t.Fatal(err)
		}
		if err := st.SaveStockBars(ctx, "fixture", map[string][]ds.StockBar{code: {{Date: day, Close: 10, Mult: 1}}}); err != nil {
			t.Fatal(err)
		}
		if err := st.SaveStockExt(ctx, map[string][]ds.StockExt{code: {{Date: day, PETTM: &pe}}}); err != nil {
			t.Fatal(err)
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
	if code, out := get("limit=5"); code != http.StatusOK || out["historyPending"] != nil || out["total"] != float64(3) {
		t.Fatalf("就绪时（老实例）：%d %v", code, out)
	}
	if err := st.MarkLongHistoryPending(ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	// 普通筛选照常，带上“历史还在补”
	code, out := get("limit=5&refresh=1")
	if code != http.StatusOK || out["total"] != float64(3) || out["historyPending"] == nil || out["historyLacking"] != nil {
		t.Fatalf("没就绪时的普通筛选：%d %v", code, out)
	}
	// 用到近 5 年分位：说明原因
	code, out = get("limit=5&pePctMax=50")
	if lacking, _ := out["historyLacking"].(string); code != http.StatusOK || !strings.Contains(lacking, "近 5 年估值分位") || !strings.Contains(lacking, "历史还在补") || out["total"] != float64(0) {
		t.Fatalf("没就绪时的分位条件：%d %v", code, out)
	}
	// 历史截面：不给
	code, out = get("limit=5&asOf=" + day)
	if msg, _ := out["error"].(string); code != http.StatusConflict || !strings.Contains(msg, "历史截面") {
		t.Fatalf("没就绪时的历史截面：%d %v", code, out)
	}
	// 就绪之后恢复
	if ready, err := st.SettleLongHistory(ctx, true); err != nil || !ready {
		t.Fatalf("没有只有近期一段的股票、也没有待重算的估值，应能就绪：%v %v", ready, err)
	}
	if code, out := get("limit=5&asOf=" + day); code != http.StatusOK || out["historyPending"] != nil {
		t.Fatalf("就绪后的历史截面：%d %v", code, out)
	}
}
