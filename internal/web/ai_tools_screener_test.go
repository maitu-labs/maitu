package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"market-thermometer/internal/ai"
	"market-thermometer/internal/ai/tools"
	"market-thermometer/internal/config"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/mcpserver"
	"market-thermometer/internal/store"
)

type screenToolOut struct {
	Summary    string   `json:"summary"`
	Total      int      `json:"total"`
	Returned   int      `json:"returned"`
	NextOffset int      `json:"nextOffset"`
	PriceBasis string   `json:"priceBasis"`
	PriceTime  string   `json:"priceTime"`
	NoTrade    int      `json:"noTradeCount"`
	Notes      []string `json:"notes"`
	Columns    []string `json:"columns"`
	Rows       [][]any  `json:"rows"`
}

// seedScreenTool 写入 230 只 00 开头主板（价格 3.51–5.80，每只差 1 分）、几只其他板块，以及一只停牌股。
func seedScreenTool(t *testing.T, st *store.Store) {
	t.Helper()
	const day = "2026-12-11"
	var list []ds.Stock
	names := map[string]string{}
	bars := map[string][]ds.StockBar{}
	add := func(code string, price float64, days ...string) {
		list = append(list, ds.Stock{Kind: ds.KindStock, Code: code})
		names[code] = "很长的测试证券" + code
		for _, d := range days {
			bars[code] = append(bars[code], ds.StockBar{Date: d, Close: price, Mult: 1})
		}
	}
	for i := range 230 {
		add(fmt.Sprintf("%06d", i+1), float64(351+i)/100, "2026-12-10", day)
	}
	add("002999", 4, "2026-12-09") // 停牌两天
	for _, code := range []string{"300001", "600001", "688001"} {
		add(code, 4, "2026-12-10", day)
	}
	if err := st.UpsertStockList(t.Context(), list, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveNames(t.Context(), names, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveStockBars(t.Context(), "fixture", bars); err != nil {
		t.Fatal(err)
	}
}

func callScreenTool(t *testing.T, srv *Server, args string) screenToolOut {
	t.Helper()
	text, err := srv.AIToolRegistry().Call(t.Context(), "query_screener", json.RawMessage(args))
	if err != nil {
		t.Fatalf("%s: %v", args, err)
	}
	var out screenToolOut
	if len(text) > tools.MaxOutputBytes || json.Unmarshal([]byte(text), &out) != nil {
		t.Fatalf("%s: output is not one complete JSON document (%d bytes): %s", args, len(text), text)
	}
	return out
}

func codesOf(rows [][]any) []string {
	out := []string{}
	for _, r := range rows {
		out = append(out, r[0].(string))
	}
	return out
}

func TestScreenerToolPriceRangePagesAndTotals(t *testing.T) {
	srv, st := newToolServer(t)
	seedScreenTool(t, st)
	// 3.51–4.50 共 100 只，加停牌的 002999。
	const cond = `"priceMin":3.5,"priceMax":4.5,"prefix":"00","market":"main","sort":"price","asc":true,"limit":100`
	var all []string
	offset, pages := 0, 0
	for {
		out := callScreenTool(t, srv, fmt.Sprintf(`{%s,"offset":%d}`, cond, offset))
		if out.Total != 101 || out.Returned != len(out.Rows) || out.Returned == 0 {
			t.Fatalf("page %d: %+v", pages, out)
		}
		if want := fmt.Sprintf("共 101 只，已给 %d 只", out.Returned); !strings.HasPrefix(out.Summary, want) {
			t.Fatalf("summary %q, want prefix %q", out.Summary, want)
		}
		if !strings.Contains(out.PriceBasis, "2026-12-11 的收盘价") || out.PriceTime != "2026-12-11" || out.NoTrade != 1 {
			t.Fatalf("basis %q %q noTrade=%d", out.PriceBasis, out.PriceTime, out.NoTrade)
		}
		all = append(all, codesOf(out.Rows)...)
		pages++
		if out.NextOffset == 0 {
			break
		}
		if !strings.Contains(out.Summary, "没有列全") {
			t.Fatalf("partial page must say so: %q", out.Summary)
		}
		offset = out.NextOffset
	}
	if pages < 2 {
		t.Fatal("fixture should not fit in one page")
	}
	want := []string{"002999"}
	for i := range 100 {
		want = append(want, fmt.Sprintf("%06d", i+1))
	}
	got := slices.Clone(all)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("pages repeat or miss rows: %d rows %v", len(got), got)
	}
	if all[0] != "000001" || all[len(all)-1] != "000100" {
		t.Fatalf("ascending price order: first %s last %s", all[0], all[len(all)-1])
	}

	// 停牌股标明是哪天的收盘价，涨跌幅留空。
	halted := callScreenTool(t, srv, `{"prefix":"002999"}`)
	if len(halted.Rows) != 1 || halted.Summary != "共 1 只，已给 1 只，已列全" {
		t.Fatalf("%+v", halted)
	}
	row := halted.Rows[0]
	if note, _ := row[len(row)-1].(string); !strings.Contains(note, "停牌或当天无成交") || !strings.Contains(note, "2026-12-09") || row[slices.Index(halted.Columns, "涨跌幅(%)")] != nil {
		t.Fatalf("halted row %v / %v", halted.Columns, row)
	}
	if out := callScreenTool(t, srv, `{"priceMin":1,"priceMax":2}`); out.Total != 0 || len(out.Rows) != 0 || !strings.Contains(out.Summary, "共 0 只") {
		t.Fatalf("empty range %+v", out)
	}
	if out := callScreenTool(t, srv, `{"market":"bse"}`); out.Total != 0 || len(out.Notes) != 1 || !strings.Contains(out.Notes[0], "北交所") {
		t.Fatalf("missing market data must be explained: %+v", out)
	}
	if out := callScreenTool(t, srv, `{"priceMin":4,"priceMax":4,"market":"chinext,star","sort":"chg"}`); !slices.Equal(codesOf(out.Rows), []string{"300001", "688001"}) {
		t.Fatalf("markets %v", out.Rows)
	}
	for args, msg := range map[string]string{
		`{"priceMin":5,"priceMax":4}`: "价格下限 5 高于上限 4",
		`{"prefix":"abc"}`:            "代码前缀",
		`{"offset":-1}`:               "offset",
	} {
		if _, err := srv.AIToolRegistry().Call(t.Context(), "query_screener", json.RawMessage(args)); err == nil || !strings.Contains(err.Error(), msg) {
			t.Errorf("%s: %v, want %q", args, err, msg)
		}
	}
}

// AI / MCP 的排除：说明去掉了哪些、有几只没有行业信息；认不出的名称报错，不悄悄忽略。
func TestScreenerToolExclude(t *testing.T) {
	srv, st := newToolServer(t)
	seedScreenTool(t, st)
	if err := st.ReplaceBoardSync(t.Context(), store.BoardSyncResult{
		Boards:       []store.Board{{Code: "881386", Name: "全国性银行", Kind: store.BoardIndustry}, {Code: "881418", Name: "房地产开发", Kind: store.BoardIndustry}, {Code: "880952", Name: "新能源车", Kind: store.BoardConcept}},
		Members:      map[string][]string{"881386": {"600001"}, "881418": {"300001"}, "880952": {"688001"}},
		SyncedBoards: []string{"881386", "881418", "880952"}, CompleteKinds: []string{store.BoardIndustry, store.BoardConcept}, UpdatedAt: 1,
	}); err != nil {
		t.Fatal(err)
	}
	out := callScreenTool(t, srv, `{"exclude":"银行、地产","prefix":"3,6","sort":"price"}`)
	if !slices.Equal(codesOf(out.Rows), []string{"688001"}) || len(out.Notes) != 1 || !strings.Contains(out.Notes[0], "已排除：全国性银行、房地产开发；有 1 只没有行业信息，已保留") || !slices.Contains(out.Columns, "行业") {
		t.Fatalf("%+v", out)
	}
	if out := callScreenTool(t, srv, `{"industry":"房地产开发","exclude":"银行"}`); !slices.Equal(codesOf(out.Rows), []string{"300001"}) || strings.Contains(out.Notes[0], "没有行业信息") {
		t.Fatalf("%+v", out)
	}
	if _, err := srv.AIToolRegistry().Call(t.Context(), "query_screener", json.RawMessage(`{"exclude":"新能源"}`)); err == nil || !strings.Contains(err.Error(), "没识别出要排除的“新能源”，相近的有：新能源车") {
		t.Fatalf("unknown name: %v", err)
	}
}

// 盘中：用扫描的实时价和时间；没有成交的保留更早的收盘价并标出；当天日线已入库后回到收盘价。
func TestPriceScreenerRowsLiveAndNoTrade(t *testing.T) {
	rows := []store.ScreenerRow{
		{Code: "000001", Kind: "stock", Date: "2026-12-10", Close: 4, Ret1: new(0.01)},
		{Code: "000002", Kind: "stock", Date: "2026-12-10", Close: 4, Ret1: new(0.01)},
		{Code: "000003", Kind: "stock", Date: "2026-12-11", Close: 4.1, Ret1: new(0.02)},
		{Code: "000004", Kind: "stock", Date: "2026-12-10", Close: 4},
		{Code: "510300", Kind: "fund", Date: "2026-12-10", Close: 4},
	}
	snap := &job.HomeMarketSnapshot{Day: "2026-12-11", AsOf: time.Date(2026, 12, 11, 10, 30, 5, 0, ds.Shanghai), Stocks: map[string]job.HomeStock{
		"000001": {Price: 4.4, PreClose: 4, Amount: 1e6}, "000002": {Price: 4, PreClose: 4}, "000003": {Price: 9, PreClose: 4, Amount: 1},
	}}
	got, pricing := priceScreenerRows(rows, snap, "2026-12-11")
	if pricing.Basis != "live" || pricing.At != "2026-12-11 10:30:05" || pricing.Section != "2026-12-10" {
		t.Fatalf("pricing %+v", pricing)
	}
	if r := got[0]; r.Price != 4.4 || r.PriceAt != pricing.At || r.NoTrade || r.Ret1 == nil || *r.Ret1 != 0.1 {
		t.Errorf("live row %+v", r)
	}
	if r := got[1]; r.Price != 4 || r.PriceAt != "2026-12-10" || !r.NoTrade || r.Ret1 != nil {
		t.Errorf("no-trade row must keep the earlier close: %+v", r)
	}
	if r := got[2]; r.Price != 4.1 || r.PriceAt != "2026-12-11" || r.NoTrade {
		t.Errorf("synced row keeps its close: %+v", r)
	}
	q := tools.ScreenerQuery{Sort: "turnover", Limit: 10}
	if cols := buildAIScreenResult(&screenResult{Universe: len(got), Matched: got, Pricing: pricing}, got, q, q.Filter(), nil).Columns; !slices.Contains(cols, "换手率(%) 12-10") {
		t.Errorf("turnover column must carry its own day: %v", cols)
	}
	if got[4].PriceAt != "2026-12-10" || got[4].NoTrade {
		t.Errorf("fund %+v", got[4])
	}
	if rows[0].Price != 0 || *rows[0].Ret1 != 0.01 {
		t.Error("shared cache rows must not be modified")
	}
	if !strings.Contains(pricingText(pricing), "盘中实时价") || !strings.Contains(pricingText(pricing), "10:30:05") {
		t.Errorf("text %q", pricingText(pricing))
	}
}

// 日线全部入库、只剩停牌股不在今天：整次仍按收盘价，正常行没有备注，列名不带日期。
func TestPriceScreenerRowsAllSyncedExceptHalted(t *testing.T) {
	rows := []store.ScreenerRow{
		{Code: "000001", Kind: "stock", Date: "2026-12-11", Close: 4.4, Ret1: new(0.1)},
		{Code: "000002", Kind: "stock", Date: "2026-12-11", Close: 5, Ret1: new(0.0)},
		{Code: "000003", Kind: "stock", Date: "2026-12-11", Close: 6, Ret1: new(0.0)},
		{Code: "000004", Kind: "stock", Date: "2026-12-09", Close: 4, Ret1: new(0.01)}, // 停牌
	}
	snap := &job.HomeMarketSnapshot{Day: "2026-12-11", AsOf: time.Date(2026, 12, 11, 15, 5, 30, 0, ds.Shanghai), Stocks: map[string]job.HomeStock{
		"000001": {Price: 4.4, PreClose: 4, Amount: 1}, "000002": {Price: 5, PreClose: 5, Amount: 1}, "000003": {Price: 6, PreClose: 6, Amount: 1},
		"000004": {Price: 4, PreClose: 4},
	}}
	got, pricing := priceScreenerRows(rows, snap, "2026-12-11")
	if want := (screenPricing{Basis: "close", At: "2026-12-11", Section: "2026-12-11"}); pricing != want {
		t.Fatalf("pricing %+v, want %+v", pricing, want)
	}
	if r := got[3]; !r.NoTrade || r.Price != 4 || r.PriceAt != "2026-12-09" || r.Ret1 != nil {
		t.Errorf("halted row %+v", r)
	}
	q := tools.ScreenerQuery{Sort: "turnover", Limit: 10}
	normal := buildAIScreenResult(&screenResult{Universe: 4, Matched: got[:3], Pricing: pricing}, got[:3], q, q.Filter(), nil)
	if slices.Contains(normal.Columns, "备注") || !slices.Contains(normal.Columns, "换手率(%)") || !strings.Contains(normal.PriceBasis, "2026-12-11 的收盘价") {
		t.Errorf("synced day must read as closing prices: %v %q", normal.Columns, normal.PriceBasis)
	}
	// 个别股票当天日线没同步到：它自己用报价并写明时间，不改整次的口径。
	delete(snap.Stocks, "000004")
	rows[2].Date = "2026-12-10"
	got, pricing = priceScreenerRows(rows, snap, "2026-12-11")
	if pricing.Basis != "close" || got[2].PriceAt != "2026-12-11 15:05:30" {
		t.Fatalf("%+v %+v", pricing, got[2])
	}
	one := buildAIScreenResult(&screenResult{Universe: 4, Matched: got[2:3], Pricing: pricing}, got[2:3], q, q.Filter(), nil)
	if note, _ := one.Rows[0][len(one.Columns)-1].(string); !strings.Contains(note, "15:05:30 的报价") {
		t.Errorf("unsynced row must carry its own time: %v", one.Rows[0])
	}
}

func TestScreenLiveDayGates(t *testing.T) {
	srv, _ := newToolServer(t)
	for _, c := range []struct {
		at   time.Time
		want string
	}{
		{time.Date(2026, 12, 11, 9, 24, 59, 0, ds.Shanghai), ""}, // 周五 9:25 前还是上一交易日的数据
		{time.Date(2026, 12, 11, 9, 25, 0, 0, ds.Shanghai), "2026-12-11"},
		{time.Date(2026, 12, 11, 20, 0, 0, 0, ds.Shanghai), "2026-12-11"},
		{time.Date(2026, 12, 12, 10, 0, 0, 0, ds.Shanghai), ""}, // 周六扫到的是周五收盘
	} {
		snap := &job.HomeMarketSnapshot{AsOf: c.at, Day: c.at.Format(time.DateOnly)}
		if got := srv.screenLiveDay(t.Context(), snap); got != c.want {
			t.Errorf("%s: %q, want %q", c.at, got, c.want)
		}
	}
}

// 盘中翻页：第一页之后价格全变了，后面几页仍沿用第一页那一刻的名单；过期或被挤掉后按最新价格重算并说明。
func TestScreenerToolPagesSurviveMovingPrices(t *testing.T) {
	srv, st := newToolServer(t)
	seedScreenTool(t, st)
	now := time.Date(2026, 12, 14, 10, 0, 30, 0, ds.Shanghai)
	srv.now = func() time.Time { return now }
	quote := func(at time.Time, price func(i int) float64) {
		stocks := map[string]job.HomeStock{}
		for i := range 230 {
			stocks[fmt.Sprintf("%06d", i+1)] = job.HomeStock{Price: price(i), PreClose: 4, Amount: 1e6}
		}
		srv.home.market.SeedSnapshot(&job.HomeMarketSnapshot{Day: "2026-12-14", AsOf: at, Stocks: stocks})
	}
	page := func(offset int) screenToolOut {
		return callScreenTool(t, srv, fmt.Sprintf(`{"priceMin":3.5,"priceMax":4.5,"prefix":"0000,0001,0002","sort":"price","asc":true,"limit":40,"offset":%d}`, offset))
	}
	up := func(i int) float64 { return float64(351+i) / 100 }
	down := func(i int) float64 { return float64(351+229-i) / 100 }
	want := func(price func(int) float64) (codes []string) {
		for i := range 230 {
			if p := price(i); p >= 3.5 && p <= 4.5 {
				codes = append(codes, fmt.Sprintf("%06d", i+1))
			}
		}
		return codes
	}

	quote(now, up)
	first := page(0)
	if first.Total != 100 || first.PriceTime != "2026-12-14 10:00:30" {
		t.Fatalf("%+v", first)
	}
	got := codesOf(first.Rows)
	now = now.Add(time.Minute)
	quote(now, down) // 涨跌互换：原来的名单此刻全在区间外
	for offset := first.NextOffset; offset != 0; {
		out := page(offset)
		if out.PriceTime != first.PriceTime || len(out.Notes) != 0 {
			t.Fatalf("offset %d must stay on the first page's list: %q %v", offset, out.PriceTime, out.Notes)
		}
		got = append(got, codesOf(out.Rows)...)
		offset = out.NextOffset
	}
	if !slices.Equal(got, want(up)) {
		t.Fatalf("pages repeat or miss rows after prices moved: %v", got)
	}
	for _, it := range srv.aiScreens.items {
		if it.res.Rows != nil || it.res.Universe != 234 {
			t.Fatalf("cache must keep the list and the count only: rows=%d universe=%d", len(it.res.Rows), it.res.Universe)
		}
	}

	stale := func(name string, out screenToolOut) {
		t.Helper()
		if out.PriceTime != now.Format("2006-01-02 15:04:05") || len(out.Notes) != 1 || !strings.Contains(out.Notes[0], "按最新价格重新筛过") {
			t.Fatalf("%s: %q %v", name, out.PriceTime, out.Notes)
		}
	}
	// 过期：第一页 10 分钟后再翻。
	now = now.Add(aiScreenKeep)
	quote(now, down)
	stale("expired", page(40))
	if out := page(80); len(out.Notes) != 0 {
		t.Fatalf("the recomputed list serves the following pages: %v", out.Notes)
	}
	// 淘汰：又查了别的条件，这一条被挤掉。
	for i := range aiScreenMax {
		now = now.Add(time.Second)
		callScreenTool(t, srv, fmt.Sprintf(`{"priceMin":%d}`, i+1))
	}
	if len(srv.aiScreens.items) != aiScreenMax {
		t.Fatalf("cache holds %d lists", len(srv.aiScreens.items))
	}
	quote(now, down)
	stale("evicted", page(40))
}

func TestScreenerAPIPriceRange(t *testing.T) {
	h, st := newTestServerStore(t)
	seedScreenTool(t, st)
	cookies := do(h, http.MethodPost, "/api/auth/login", `{"password":"correct-horse"}`, nil, "").Result().Cookies()
	w := do(h, http.MethodGet, "/api/screener?priceMin=3.5&priceMax=4.5&prefix=00&market=main&sort=price&desc=0", "", cookies, "")
	var resp struct {
		Total   int
		Pricing screenPricing
		Items   []store.ScreenerRow
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil || w.Code != http.StatusOK || resp.Total != 101 || resp.Pricing.At != "2026-12-11" || resp.Items[0].Price != 3.51 {
		t.Fatalf("%d %v %+v", w.Code, err, resp.Pricing)
	}
	if w := do(h, http.MethodGet, "/api/screener?priceMin=5&priceMax=4", "", cookies, ""); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "价格下限 5 高于上限 4") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

// 回放桩：模型用价格、前缀、板块一次筛准，拿到的是完整 JSON；同一工具经 MCP 调用结果一致。
func TestAgentAndMCPShareScreenerTool(t *testing.T) {
	clearAIEnv(t)
	srv, st := newToolServer(t)
	seedScreenTool(t, st)
	const args = `{"priceMin":3.5,"priceMax":4.5,"prefix":"00","market":"main"}`
	var toolText string
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []ai.Message `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		msg := map[string]any{"role": "assistant", "content": "共 101 只"}
		if last := body.Messages[len(body.Messages)-1]; last.Role == "tool" {
			toolText = last.Content
		} else {
			msg = map[string]any{"role": "assistant", "content": "", "tool_calls": []ai.ToolCall{{ID: "t1", Type: "function", Function: ai.ToolFunction{Name: "query_screener", Arguments: args}}}}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": msg}}})
	}))
	defer model.Close()
	cfg := config.DefaultAI()
	cfg.Enabled, cfg.BaseURL, cfg.Model = true, model.URL+"/v1", "m"
	srv.ai.Apply(cfg, "")
	res, err := srv.ai.RunAgent(t.Context(), ai.AgentRequest{Messages: []ai.Message{{Role: "user", Content: "找 4 元左右、00 开头的主板股票"}}, Tools: srv.AIToolRegistry(), NoStream: true})
	if err != nil || len(res.Trace) != 1 || !res.Trace[0].OK || res.Trace[0].Args != args {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	var out screenToolOut
	if err := json.Unmarshal([]byte(toolText), &out); err != nil || out.Total != 101 {
		t.Fatalf("%v %s", err, toolText)
	}
	reply := mcpserver.NewHandler(srv.AIToolRegistry(), "t", "1").Handle(t.Context(), mcpserver.Request{
		JSONRPC: "2.0", ID: json.RawMessage(`1`), Method: "tools/call", Params: json.RawMessage(`{"name":"query_screener","arguments":` + args + `}`)})
	raw, _ := json.Marshal(reply.Result)
	var call struct {
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(raw, &call); err != nil || len(call.Content) != 1 || call.Content[0].Text != toolText {
		t.Fatalf("MCP result differs from the copilot's: %v %s", err, raw)
	}
}
