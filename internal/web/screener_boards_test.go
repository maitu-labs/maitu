package web

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/store"
)

func TestScreenerFiltersByIndustryAndConceptBoard(t *testing.T) {
	h, st := newTestServerStore(t)
	ctx := t.Context()
	now := time.Now()
	day := "2026-11-30"
	codes := []string{"600001", "600002", "600003", "600004", "600005", "000001"}
	for i, code := range codes {
		pe := float64(10 * (i + 1))
		if err := st.UpsertStockList(ctx, []ds.Stock{{Code: code, Kind: ds.KindStock}}, now); err != nil {
			t.Fatal(err)
		}
		if err := st.SaveStockBars(ctx, "fixture", map[string][]ds.StockBar{code: {{Date: day, Close: 10, Mult: 1}}}); err != nil {
			t.Fatal(err)
		}
		if err := st.SaveStockExt(ctx, map[string][]ds.StockExt{code: {{Date: day, PETTM: &pe}}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.ReplaceBoardSync(ctx, store.BoardSyncResult{
		Boards: []store.Board{{Code: "880471", Name: "银行", Kind: store.BoardIndustry}, {Code: "880999", Name: "大行业", Kind: store.BoardIndustry},
			{Code: "880500", Name: "高股息", Kind: store.BoardConcept}},
		Members:      map[string][]string{"880471": codes[:5], "880999": codes, "880500": {"600002", "000001"}},
		SyncedBoards: []string{"880471", "880999", "880500"}, CompleteKinds: []string{store.BoardIndustry, store.BoardConcept}, UpdatedAt: now.UnixMilli(),
	}); err != nil {
		t.Fatal(err)
	}
	cookies := do(h, http.MethodPost, "/api/auth/login", `{"password":"correct-horse"}`, nil, "").Result().Cookies()
	get := func(query string) (int, struct {
		Total int
		Items []store.ScreenerRow
	}) {
		t.Helper()
		w := do(h, http.MethodGet, "/api/screener?"+query, "", cookies, "")
		var out struct {
			Total int
			Items []store.ScreenerRow
		}
		if w.Code == http.StatusOK {
			if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
				t.Fatal(err)
			}
		}
		return w.Code, out
	}
	code, all := get("sort=pe&desc=0")
	if code != http.StatusOK || all.Total != 6 {
		t.Fatalf("all: %d %+v", code, all)
	}
	for _, row := range all.Items {
		switch row.Code {
		case "000001": // 只属于「大行业」，行业样本不足 5
			if row.Industry != "大行业" || row.IndustryPEPct != nil {
				t.Errorf("000001 industry=%q pct=%v", row.Industry, row.IndustryPEPct)
			}
		case "600001":
			if row.Industry != "银行" || row.IndustryPEPct == nil || *row.IndustryPEPct != 0 {
				t.Errorf("600001 industry=%q pct=%v", row.Industry, row.IndustryPEPct)
			}
		case "600005":
			if row.IndustryPEPct == nil || *row.IndustryPEPct != 100 {
				t.Errorf("600005 pct=%v", row.IndustryPEPct)
			}
		}
	}
	if code, res := get("industry=" + "%E9%93%B6%E8%A1%8C"); code != http.StatusOK || res.Total != 5 {
		t.Fatalf("industry by name: %d total=%d", code, res.Total)
	}
	if code, res := get("industry=880999"); code != http.StatusOK || res.Total != 1 || res.Items[0].Code != "000001" {
		t.Fatalf("industry by code: %d %+v", code, res)
	}
	if code, res := get("exclude=" + "%E9%93%B6%E8%A1%8C"); code != http.StatusOK || res.Total != 1 || res.Items[0].Code != "000001" {
		t.Fatalf("exclude industry: %d %+v", code, res)
	}
	if code, res := get("board=880500&exclude=880471"); code != http.StatusOK || res.Total != 1 || res.Items[0].Code != "000001" {
		t.Fatalf("only first, then exclude: %d %+v", code, res)
	}
	if w := do(h, http.MethodGet, "/api/screener?exclude=%E5%85%83%E5%AE%87%E5%AE%99", "", cookies, ""); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "没识别出要排除的“元宇宙”") {
		t.Fatalf("unknown exclude must say so: %d %s", w.Code, w.Body)
	}
	if code, res := get("board=880500"); code != http.StatusOK || res.Total != 2 {
		t.Fatalf("concept board: %d total=%d", code, res.Total)
	}
	if code, res := get("industryPePctMax=30"); code != http.StatusOK || res.Total != 2 {
		t.Fatalf("industry pct filter: %d total=%d", code, res.Total)
	}
	if code, _ := get("board=不存在"); code != http.StatusBadRequest {
		t.Fatalf("unknown board status %d", code)
	}
	w := do(h, http.MethodGet, "/api/boards?kind=concept", "", cookies, "")
	var boards struct{ Items []store.BoardWithCount }
	if err := json.Unmarshal(w.Body.Bytes(), &boards); err != nil || len(boards.Items) != 1 || boards.Items[0].Members != 2 {
		t.Fatalf("boards list: %d %s", w.Code, w.Body)
	}
}
