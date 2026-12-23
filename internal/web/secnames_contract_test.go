package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/datasource/tdx"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

// V1 契约：凡是返回证券的接口，每一项都带非空 name 且不等于代码（名称缺失时 name 为空并后台补名）。
// 新增返回证券的接口时，把它加进 secNameEndpoints。

type secNameEndpoint struct {
	path    string
	extract func(resp any) []map[string]any // 取出响应中的证券项
}

func listAt(keys ...string) func(any) []map[string]any {
	return func(resp any) []map[string]any {
		cur := resp
		for _, k := range keys {
			m, _ := cur.(map[string]any)
			cur = m[k]
		}
		arr, _ := cur.([]any)
		out := make([]map[string]any, 0, len(arr))
		for _, x := range arr {
			if m, ok := x.(map[string]any); ok {
				out = append(out, m)
			}
		}
		return out
	}
}

var secNameEndpoints = []secNameEndpoint{
	{"/api/tdx/unusual?limit=50", listAt("items")},
	{"/api/tdx/top-board?type=rise", listAt("items")},
	{"/api/stocks/watch", listAt()},
	{"/api/securities/search?q=600519", listAt("items")},
	{"/api/screener?kind=all&limit=10", listAt("items")},
	{"/api/portfolios", func(resp any) []map[string]any {
		var out []map[string]any
		for _, p := range listAt()(resp) {
			out = append(out, listAt("items")(p)...)
		}
		return out
	}},
	{"/api/industry/attribution?portfolio=1", listAt("holdings")},
	{"/api/calendar/events", func(resp any) []map[string]any {
		var out []map[string]any
		for _, it := range listAt("items")(resp) {
			if it["code"] != nil { // 只看个股事件（预测市场事件没有代码）
				out = append(out, it)
			}
		}
		return out
	}},
}

func newSecNameServer(t *testing.T, f tdx.MonitorClient) (http.Handler, *store.Store, *job.NameKeeper) {
	t.Helper()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "secname.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	hub, err := ds.NewHub(ds.Env{}, []string{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	mon := job.NewTDXMonitor(st)
	mon.SetNewClient(func() (tdx.MonitorClient, error) { return f, nil })
	runner := job.NewRunner(st, hub, market.CN, time.Now())
	keeper := job.NewNameKeeper(runner, st) // 不启动 Run：只观察补名请求，不联网
	hash, _ := bcrypt.GenerateFromPassword([]byte("correct-horse"), bcrypt.MinCost)
	h := New(Options{PasswordHash: string(hash), TDXMonitor: mon, Names: keeper}, st, hub, runner).Handler()
	t.Cleanup(func() { mon.Close(); st.Close() })
	return h, st, keeper
}

func seedSecNames(t *testing.T, st *store.Store, codes ...string) {
	t.Helper()
	ctx := t.Context()
	now := time.Now()
	if err := st.UpsertStockList(ctx, []ds.Stock{{Code: "600519", Kind: ds.KindStock}, {Code: "510300", Kind: ds.KindFund}}, now); err != nil {
		t.Fatal(err)
	}
	for _, w := range []store.Security{{Kind: store.SecStock, Code: "600519"}, {Kind: store.SecStock, Code: "920000"}, {Kind: store.SecFund, Code: "510300"}} {
		if err := st.WatchStock(ctx, w.Kind, w.Code, now); err != nil {
			t.Fatal(err)
		}
	}
	eventDay := now.In(ds.Shanghai).AddDate(0, 0, 5).Format(time.DateOnly)
	if err := st.ImportCorporateEvents(ctx, []store.CorporateEvent{
		{Kind: store.SecStock, Code: "600519", Type: "earnings", Date: eventDay, Title: "业绩预告", Source: "csv"},
		{Kind: store.SecStock, Code: "920000", Type: "unlock", Date: eventDay, Title: "限售解禁", Source: "csv"},
	}, now); err != nil {
		t.Fatal(err)
	}
	// 选股截面：两只证券各一根日线
	day := now.In(ds.Shanghai).AddDate(0, 0, -1).Format(time.DateOnly)
	if err := st.SaveStockBars(ctx, "fixture", map[string][]ds.StockBar{
		"600519": {{Date: day, Close: 1500, Mult: 1}}, "510300": {{Date: day, Close: 4, Mult: 1}},
	}); err != nil {
		t.Fatal(err)
	}
	// 组合（id=1）：股票、场内基金、北交所股票
	if _, err := st.SavePortfolio(ctx, store.Portfolio{Name: "契约", Items: []store.PortfolioItem{
		{Kind: store.SecStock, Code: "600519", Weight: 1}, {Kind: store.SecFund, Code: "510300", Weight: 1}, {Kind: store.SecStock, Code: "920000", Weight: 1},
	}}, now); err != nil {
		t.Fatal(err)
	}
	all := map[string]string{"600519": "贵州茅台", "510300": "沪深300ETF", "920000": "安徽凤凰"}
	names := map[string]string{}
	for _, c := range codes {
		names[c] = all[c]
	}
	if err := st.SaveNames(ctx, names, now); err != nil {
		t.Fatal(err)
	}
}

func secNameFake() *fakeTDXClient {
	return &fakeTDXClient{
		unusual: []tdx.Unusual{
			{Code: "600519", Market: tdx.MarketSH, Time: "10:00:00", Desc: "封涨停板", Value: "1800.00/100", Type: 20},
			{Code: "920000", Market: tdx.MarketBJ, Time: "10:01:00", Desc: "大单托盘", Value: "9.64/100", Type: 1},
		},
		top: tdx.TopBoard{Increase: []tdx.TopBoardItem{
			{Market: tdx.MarketBJ, Code: "920000", Price: 9.64, Value: 29.9},
			{Market: tdx.MarketSH, Code: "600519", Price: 1525.52, Value: 0.17},
		}},
	}
}

func getJSON(t *testing.T, h http.Handler, cookies []*http.Cookie, path string) any {
	t.Helper()
	w := do(h, "GET", path, "", cookies, "")
	if w.Code != http.StatusOK {
		t.Fatalf("%s: HTTP %d %s", path, w.Code, w.Body)
	}
	var resp any
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return resp
}

func TestSecurityEndpointsCarryNames(t *testing.T) {
	h, st, keeper := newSecNameServer(t, secNameFake())
	seedSecNames(t, st, "600519", "510300", "920000")
	cookies := testAdminCookies(t, h)
	for _, ep := range secNameEndpoints {
		items := ep.extract(getJSON(t, h, cookies, ep.path))
		if len(items) == 0 {
			t.Errorf("%s: 没有证券项，契约没有被检验", ep.path)
		}
		for _, it := range items {
			code, _ := it["code"].(string)
			name, _ := it["name"].(string)
			if code == "" || name == "" || name == code {
				t.Errorf("%s: 证券项名称不合规 code=%q name=%q（%v）", ep.path, code, name, it)
			}
		}
	}
	if n := keeper.Pending(); n != 0 {
		t.Fatalf("名称齐全时不应请求补名：%d", n)
	}
}

func TestSecurityEndpointsMissingNameIsEmptyAndQueued(t *testing.T) {
	h, st, keeper := newSecNameServer(t, secNameFake())
	seedSecNames(t, st, "600519", "510300") // 920000 缺名称
	cookies := testAdminCookies(t, h)
	for _, ep := range secNameEndpoints {
		for _, it := range ep.extract(getJSON(t, h, cookies, ep.path)) {
			code, _ := it["code"].(string)
			name, _ := it["name"].(string)
			if name == code {
				t.Errorf("%s: 不得用代码冒充名称：%v", ep.path, it)
			}
			if code == "920000" && name != "" {
				t.Errorf("%s: 缺名称时 name 应为空：%v", ep.path, it)
			}
		}
	}
	if n := keeper.Pending(); n != 1 {
		t.Fatalf("缺名称的 920000 应进入补名队列（去重后 1 个）：%d", n)
	}
	// 补名后立即可见（缓存失效）
	if err := st.SaveNames(t.Context(), map[string]string{"920000": "安徽凤凰"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	items := listAt("items")(getJSON(t, h, cookies, "/api/tdx/top-board?type=rise"))
	if fmt.Sprint(items[0]["name"]) != "安徽凤凰" {
		t.Fatalf("补名后应返回名称：%v", items)
	}
}

func TestScreenerFillsNamesMissingFromCachedSnapshot(t *testing.T) {
	h, st, keeper := newSecNameServer(t, secNameFake())
	seedSecNames(t, st) // 先不给任何名称：选股快照建好时名称为空
	cookies := testAdminCookies(t, h)
	items := listAt("items")(getJSON(t, h, cookies, "/api/screener?kind=all&limit=10"))
	if len(items) != 2 {
		t.Fatalf("items = %v", items)
	}
	for _, it := range items {
		if it["name"] != "" {
			t.Fatalf("缺名称时 name 应为空：%v", it)
		}
	}
	if keeper.Pending() != 2 {
		t.Fatalf("pending = %d", keeper.Pending())
	}
	if err := st.SaveNames(t.Context(), map[string]string{"600519": "贵州茅台", "510300": "沪深300ETF"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	// 快照仍是缓存的旧快照，结果页按最新名称补齐
	for _, it := range listAt("items")(getJSON(t, h, cookies, "/api/screener?kind=all&limit=10")) {
		if n, _ := it["name"].(string); n == "" || n == it["code"] {
			t.Fatalf("补名后应返回名称：%v", it)
		}
	}
}
