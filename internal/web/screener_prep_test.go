package web

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"market-thermometer/internal/ai/tools"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/store"
)

// 新装时发布的预备截面只有选股页“最新一天”的截面用，并且只在它的日期仍是最新一个交易日、正式数据还建不出
// 同一天的完整截面时才用；同一天的场内基金从正式数据并进来。用到留空的列（近 5 年分位、股息率、综合排名）时
// 不给名单并说明原因。历史截面、AI / MCP 的 query_screener 不读它。过了日期或正式数据够全之后删掉。
func TestScreenerPageUsesPublishedPrepSection(t *testing.T) {
	srv, h, st := newTestServerWithStore(t)
	ctx := t.Context()
	srv.now = func() time.Time { return at("2026-12-31", 15, 29) }
	latest := ds.LatestFinalDate(srv.now())
	at, _ := time.Parse(time.DateOnly, latest)
	day, err := st.PrevTradingDay(ctx, at.AddDate(0, 0, 1).Format(time.DateOnly))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertStockList(ctx, []ds.Stock{{Code: "600001", Kind: ds.KindStock}, {Code: "600002", Kind: ds.KindStock}, {Code: "510300", Kind: ds.KindFund}}, srv.now()); err != nil {
		t.Fatal(err)
	}
	// 正式数据里只有一只场内基金（核心 ETF 在预备之前就取了）
	if err := st.SaveStockBars(ctx, "tdx", map[string][]ds.StockBar{"510300": {{Date: day, Close: 4, Mult: 1}}}); err != nil {
		t.Fatal(err)
	}
	mv := 500.0
	prep := []store.ScreenerRow{{Code: "600001", Kind: ds.KindStock, Date: day, Close: 10, TotalMV: &mv}, {Code: "600002", Kind: ds.KindStock, Date: day, Close: 20, TotalMV: &mv}}
	cookies := do(h, http.MethodPost, "/api/auth/login", `{"password":"correct-horse"}`, nil, "").Result().Cookies()
	get := func(query string) map[string]any {
		t.Helper()
		w := do(h, http.MethodGet, "/api/screener?"+query, "", cookies, "")
		var out map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || w.Code != http.StatusOK {
			t.Fatalf("%s：%d %s", query, w.Code, w.Body)
		}
		return out
	}
	if out := get("kind=all&limit=9"); out["prep"] != nil || out["total"] != float64(1) {
		t.Fatalf("没发布预备截面时只有正式的那只基金：%v", out)
	}
	if err := st.PublishPrepScreener(ctx, day, prep); err != nil {
		t.Fatal(err)
	}
	// 选股页最新一天：两只股票来自预备截面，同一天的基金来自正式数据
	if out := get("kind=all&limit=9"); out["prep"] != true || out["total"] != float64(3) || out["backtestWait"] == nil || out["asOf"] != day || out["historyLacking"] != nil {
		t.Fatalf("预备截面加正式的基金：%v", out)
	}
	if out := get("kind=fund&limit=9"); out["total"] != float64(1) {
		t.Fatalf("只看基金：%v", out)
	}
	// 用到留空的列：不给名单，说明原因
	for name, query := range map[string]string{
		"PE 分位条件": "pePctMax=50", "PB 分位条件": "pbPctMax=50", "按 PE 分位排序": "sort=pePct", "按 PB 分位排序": "sort=pbPct",
		"股息率条件": "divYieldMin=3", "按股息率排序": "sort=divYieldTtm", "综合排名": "factorWeights=" + url.QueryEscape(`{"momentum":100}`),
	} {
		out := get("kind=all&limit=9&" + query)
		items, _ := out["items"].([]any)
		if lacking, _ := out["historyLacking"].(string); out["prep"] != true || lacking == "" || out["total"] != float64(0) || len(items) != 0 {
			t.Fatalf("%s：应不给名单并说明原因：%v", name, out)
		}
	}
	// 被拦过之后，普通的查询照常给名单（拦截只对那一次请求）
	if out := get("kind=all&limit=9&sort=ret20"); out["prep"] != true || out["total"] != float64(3) || out["historyLacking"] != nil {
		t.Fatalf("不用留空列的排序应照常给名单：%v", out)
	}
	// 历史截面、AI / MCP 的 query_screener：不读预备截面
	if out := get("kind=all&limit=9&asOf=" + day); out["prep"] != nil || out["total"] != float64(1) {
		t.Fatalf("历史截面不该读预备截面：%v", out)
	}
	res, err := (aiToolBackend{s: srv}).QueryScreener(ctx, tools.ScreenerQuery{Kind: "all", Limit: 10})
	if raw, _ := json.Marshal(res); err != nil || !strings.Contains(string(raw), `"total":1`) {
		t.Fatalf("AI 工具不该读预备截面：%s %v", raw, err)
	}
	// 正式数据建得出同一天、够全的截面（两只股票都有日线和市值）：用正式的，预备截面删掉
	bars, ext := map[string][]ds.StockBar{}, map[string][]ds.StockExt{}
	total := 5e10
	for _, code := range []string{"600001", "600002"} {
		bars[code] = []ds.StockBar{{Date: day, Close: 11, Mult: 1}}
		ext[code] = []ds.StockExt{{Date: day, Open: 11, High: 11, Low: 11, Volume: 1, Amount: 1, TotalMV: &total}}
	}
	if err := st.SaveStockBatch(ctx, map[string]map[string][]ds.StockBar{"tdx": bars}, ext); err != nil {
		t.Fatal(err)
	}
	srv.invalidateScreenerCache()
	if out := get("kind=all&limit=9"); out["prep"] != nil || out["total"] != float64(3) {
		t.Fatalf("正式数据够全之后应用正式的：%v", out)
	}
	if _, _, ok, _ := st.LoadPrepScreener(ctx); ok {
		t.Fatal("正式数据够全之后预备截面应删掉")
	}
	// 过了日期的预备截面：不用，删掉
	if err := st.PublishPrepScreener(ctx, "2020-01-02", prep); err != nil {
		t.Fatal(err)
	}
	if out := get("kind=all&limit=9"); out["prep"] != nil {
		t.Fatalf("过了日期的预备截面不该用：%v", out)
	}
	if _, _, ok, _ := st.LoadPrepScreener(ctx); ok {
		t.Fatal("过了日期的预备截面应删掉")
	}
}
