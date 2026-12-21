package ext

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
)

// v8-G0：market_source 新增四个能力（events / estimates / news / financials）的契约测试。
// 覆盖方案 4.1 节的四种版本搭配、不可信输入校验、批量方法“每个代码恰好落在四个列表之一”，以及四个标准错误码。

var (
	oldMarketCaps = []string{"meta", "calendar", "securities", "search", "quotes", "bars.daily", "bars.intraday", "actions", "fundamentals"}
	v8MarketCaps  = []string{ds.MarketCapEvents, ds.MarketCapEstimates, ds.MarketCapNews, ds.MarketCapFinancials}
)

// TestHelperV8Process 不是真正的测试：v8 假插件（GO_EXT_V8_HELPER=1）。
// 配置项：caps（逗号分隔，缺省为旧 9 个 + 新 4 个）、mode（返回哪种不合法数据）、fail（“方法:错误码”，让该方法返回标准错误码）。
func TestHelperV8Process(t *testing.T) {
	if os.Getenv("GO_EXT_V8_HELPER") != "1" {
		t.Skip("helper process")
	}
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 64<<10), 8<<20)
	cfg := map[string]string{}
	calls := 0
	for in.Scan() {
		var req struct {
			ID     int64           `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		_ = json.Unmarshal(in.Bytes(), &req)
		var params struct {
			Symbols []string `json:"symbols"`
			Symbol  string   `json:"symbol"`
			Limit   int      `json:"limit"`
		}
		_ = json.Unmarshal(req.Params, &params)
		send := func(resp map[string]any) {
			resp["jsonrpc"], resp["id"] = "2.0", req.ID
			b, _ := json.Marshal(resp)
			fmt.Println(string(b))
		}
		ok := func(result any) { send(map[string]any{"result": result}) }
		if req.Method != "initialize" && req.Method != "calls" {
			calls++
		}
		if m, code, found := strings.Cut(cfg["fail"], ":"); found && m == req.Method {
			n, _ := strconv.Atoi(code)
			send(map[string]any{"error": map[string]any{"code": n, "message": "模拟错误", "data": map[string]any{"retryAfterSec": 600, "upstream": "query2.finance.yahoo.com"}}})
			continue
		}
		mode := cfg["mode"]
		switch req.Method {
		case "initialize":
			var p struct {
				Config map[string]string `json:"config"`
			}
			_ = json.Unmarshal(req.Params, &p)
			cfg = p.Config
			caps := append(slices.Clone(oldMarketCaps), v8MarketCaps...)
			if c, set := cfg["caps"]; set {
				caps = strings.Split(c, ",")
			}
			ok(map[string]any{"protocolVersion": 2, "capabilities": caps, "markets": []string{"US"}})
		case "calls":
			ok(map[string]any{"calls": calls})
		case "quotes.snapshot":
			var items []map[string]any
			for _, sym := range params.Symbols {
				items = append(items, map[string]any{"symbol": sym, "price": 100, "ts": 1797454801000, "delayed": false})
			}
			ok(map[string]any{"asOf": 1797454802000, "items": items})
		case "events.upcoming":
			res := map[string]any{"items": []map[string]any{}}
			var items []map[string]any
			var none, pending []string
			var failed []map[string]any
			for _, sym := range params.Symbols {
				switch sym {
				case "AAPL":
					ev := map[string]any{"symbol": sym, "type": "earnings", "date": "2027-01-28", "dateEnd": "2027-02-01", "estimated": false, "timing": "amc", "asOf": "2026-12-21T02:00:00+08:00", "source": "yahoo\u0007"}
					items = append(items, ev, ev) // 重复的一条去掉
				case "MSFT": // 两条都不合法：一条 timing 不在枚举里，一条类型不认识 → 宿主记进 failed
					items = append(items, map[string]any{"symbol": sym, "type": "earnings", "date": "2027-01-27", "estimated": true, "timing": "during"},
						map[string]any{"symbol": sym, "type": "dividend", "date": "2027-02-10", "estimated": false})
				case "NVDA": // 一条合法、一条日期不对：整只记进 failed（剩下那条不一定是最近的一次）
					items = append(items, map[string]any{"symbol": sym, "type": "earnings", "date": "2027-02-25", "estimated": false, "timing": "", "asOf": "昨天"},
						map[string]any{"symbol": sym, "type": "earnings", "date": "2027/03/01", "estimated": false})
				case "QQQ":
					none = append(none, sym)
				case "TSLA":
					pending = append(pending, sym)
				case "BABA":
					failed = append(failed, map[string]any{"symbol": sym, "reason": "Yahoo crumb 失效", "at": "2026-12-21T13:05:00Z"})
				case "AMD": // 插件漏报 → 宿主记进 failed
				}
			}
			switch mode {
			case "unrequested":
				items = append(items, map[string]any{"symbol": "ZZZZ", "type": "earnings", "date": "2027-01-01", "estimated": false})
			case "twolists":
				none = append(none, "AAPL")
			case "toomany":
				for i := range 5 {
					items = append(items, map[string]any{"symbol": "AAPL", "type": "earnings", "date": fmt.Sprintf("2027-0%d-01", i+1), "estimated": false})
				}
			}
			if items != nil {
				res["items"] = items
			}
			if none != nil {
				res["none"] = none
			}
			if pending != nil {
				res["pending"] = pending
			}
			if failed != nil {
				res["failed"] = failed
			}
			ok(res)
		case "estimates.snapshot":
			var items []map[string]any
			var none []string
			for _, sym := range params.Symbols {
				switch sym {
				case "AAPL":
					items = append(items, map[string]any{"symbol": sym, "period": "2026-12-31", "epsEstimate": -0.5, "revenueEstimate": 1.38e11, "currency": "USD",
						"ratings":    map[string]any{"strongBuy": 8, "buy": 18, "hold": 12, "sell": 4, "strongSell": 2},
						"targetMean": 310, "targetHigh": 360, "targetLow": -1, "targetCurrency": "USD", "asOf": "2026-12-20T18:00:00+08:00", "source": "yahoo"})
				case "BABA": // 预期按 CNY、目标价按 USD；空评级、不合法的币种与日期
					items = append(items, map[string]any{"symbol": sym, "period": "Q4", "epsEstimate": 21.3, "currency": "CNY", "targetCurrency": "usd",
						"ratings": map[string]any{"strongBuy": 0, "buy": 0, "hold": 0, "sell": 0, "strongSell": 0}, "targetMean": 150, "asOf": nil, "source": nil})
				case "QQQ":
					none = append(none, sym)
				}
			}
			if mode == "dupest" {
				items = append(items, items[0])
			}
			ok(map[string]any{"items": items, "none": none})
		case "news.list":
			long := strings.Repeat("长", 300)
			items := []map[string]any{
				{"id": "n1", "title": "苹果\u0007发布新品", "url": "javascript:alert(1)", "source": "腾讯新闻", "publishedAt": 1797810000000, "lang": "ZH", "mentions": []string{"002416.SZ", "AAPL", "AAPL", "bad sym!"}},
				{"id": "n1", "title": "重复的 id", "publishedAt": 1797810000000},
				{"id": "n2", "title": long, "url": "https://news.qq.com/a/n2", "publishedAt": 1797820000, "lang": "zh-CN"}, // 秒级时间戳
				{"id": "n3", "title": "   ", "publishedAt": 1797830000000},
				{"id": "n4", "title": "最早的一条", "publishedAt": 1797700000000},
				{"id": "n5", "title": "没有时间", "publishedAt": 0},
			}
			query := map[string]any{"nameCn": "苹果", "symbol": params.Symbol}
			switch mode {
			case "wrongsym":
				query["symbol"] = "MSFT"
			case "toomany":
				for i := range 31 {
					items = append(items, map[string]any{"id": fmt.Sprintf("x%d", i), "title": "x", "publishedAt": 1797810000000})
				}
			}
			ok(map[string]any{"items": items, "query": query})
		case "financials.quarterly":
			rows := []map[string]any{
				{"periodEnd": "2026-06-27", "periodType": "Q", "revenue": 9.4e10, "currency": "USD", "source": "eastmoney"},
				{"periodEnd": "2026-09-26", "periodType": "FY", "revenue": 4.7883e11, "currency": "USD"},
				{"periodEnd": "2026-09-26", "periodType": "Q", "revenue": 1.14477e11, "revenueYoY": 8.2, "roe": 41.3, "grossMargin": nil, "currency": "usd"},
				{"periodEnd": "2026-09-26", "periodType": "H1", "revenue": 1},     // 分不清 → 丢
				{"periodEnd": "2026-9-26", "periodType": "Q", "revenue": 1},       // 日期不对 → 丢
				{"periodEnd": "2026-03-28", "periodType": "Q", "revenue": 9.5e10}, // 同期同类型两行 → 都丢
				{"periodEnd": "2026-03-28", "periodType": "Q", "revenue": 2.0e11},
			}
			if mode == "toomany" {
				for range 6 {
					rows = append(rows, rows[0])
				}
			}
			ok(map[string]any{"items": rows})
		default:
			send(map[string]any{"error": map[string]any{"code": CodeMethodNotFound, "message": "不支持的方法：" + req.Method}})
		}
	}
	os.Exit(0)
}

func v8Plugin(t *testing.T, name string, manifestCaps []string, cfg map[string]string) (*Process, *marketSource) {
	t.Helper()
	caps, _ := json.Marshal(manifestCaps)
	manifest := `{"name":"` + name + `","kind":"market_source","version":"0.2.0","protocolVersion":2,"markets":["US"],"maxBatch":10,"capabilities":` + string(caps) + `,"config":[{"key":"caps"},{"key":"mode"},{"key":"fail"}]}`
	spec := helperSpec(t, manifest, 5*time.Second)
	spec.Command = []string{os.Args[0], "-test.run=^TestHelperV8Process$"}
	spec.Env = []string{"GO_EXT_V8_HELPER=1"}
	p, err := Load(spec)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	if cfg != nil {
		p.SetConfig(cfg)
	}
	return p, &marketSource{p: p}
}

func allCaps() []string { return append(slices.Clone(oldMarketCaps), v8MarketCaps...) }

// assertPartition：请求的每个代码恰好落在 items、none、pending、failed 四者之一。
func assertPartition(t *testing.T, requested []string, items []string, st ds.MarketBatchStatus) map[string]string {
	t.Helper()
	where := map[string]string{}
	put := func(sym, list string) {
		if prev, dup := where[sym]; dup && !(prev == "items" && list == "items") {
			t.Fatalf("%s 同时在 %s 和 %s", sym, prev, list)
		}
		where[sym] = list
	}
	for _, s := range items {
		put(s, "items")
	}
	for _, s := range st.None {
		put(s, "none")
	}
	for _, s := range st.Pending {
		put(s, "pending")
	}
	for _, f := range st.Failed {
		put(f.Symbol, "failed")
	}
	for _, s := range requested {
		if where[s] == "" {
			t.Fatalf("%s 没有落在任何一个列表里：%+v", s, st)
		}
	}
	if len(where) != len(requested) {
		t.Fatalf("列表里有没请求的代码：%v", where)
	}
	return where
}

// ---- 四种版本搭配 ----

// 新主程序 × 新插件（0.2）：四个方法都能用，返回值按不可信输入清洗。
func TestMarketV8NewHostNewPlugin(t *testing.T) {
	fakeClock(t)
	_, s := v8Plugin(t, "v8_new_new", allCaps(), nil)
	ctx := t.Context()

	req := []string{"AAPL", "MSFT", "NVDA", "QQQ", "TSLA", "BABA", "AMD"}
	ev, err := s.Events(ctx, "US", req)
	if err != nil {
		t.Fatal(err)
	}
	var syms []string
	for _, e := range ev.Items {
		syms = append(syms, e.Symbol)
	}
	where := assertPartition(t, req, syms, ev.MarketBatchStatus)
	if len(ev.Items) != 1 || ev.Items[0].Symbol != "AAPL" {
		t.Fatalf("events items: %+v", ev.Items)
	}
	aapl := ev.Items[0]
	if !aapl.Estimated || aapl.DateEnd != "2027-02-01" || aapl.Timing != "amc" || aapl.AsOf != "2026-12-20T18:00:00Z" || aapl.Source != "yahoo" {
		t.Fatalf("AAPL 财报日：%+v（给了区间就一定是预估；asOf 统一成 UTC；source 去控制字符）", aapl)
	}
	if where["QQQ"] != "none" || where["TSLA"] != "pending" || where["BABA"] != "failed" || where["MSFT"] != "failed" || where["NVDA"] != "failed" || where["AMD"] != "failed" {
		t.Fatalf("partition: %v", where)
	}
	for _, f := range ev.Failed {
		switch f.Symbol {
		case "BABA":
			if f.Reason != "Yahoo crumb 失效" || f.At != "2026-12-21T13:05:00Z" {
				t.Fatalf("plugin failure: %+v", f)
			}
		case "MSFT", "NVDA":
			if !strings.Contains(f.Reason, "不合法") || f.At != "2026-12-17T10:00:00Z" {
				t.Fatalf("dropped items must become a failure, not “no earnings”: %+v", f)
			}
		case "AMD":
			if f.Reason != "插件没有回报这只" {
				t.Fatalf("missing symbol: %+v", f)
			}
		}
	}

	est, err := s.Estimates(ctx, "US", []string{"AAPL", "BABA", "QQQ", "TSLA"})
	if err != nil {
		t.Fatal(err)
	}
	var estSyms []string
	for _, e := range est.Items {
		estSyms = append(estSyms, e.Symbol)
	}
	if w := assertPartition(t, []string{"AAPL", "BABA", "QQQ", "TSLA"}, estSyms, est.MarketBatchStatus); w["TSLA"] != "failed" || w["QQQ"] != "none" {
		t.Fatalf("estimates partition: %v", w)
	}
	a, b := est.Items[0], est.Items[1]
	if a.EpsEstimate == nil || *a.EpsEstimate != -0.5 || a.TargetLow != nil || *a.TargetMean != 310 || a.Ratings == nil || a.Ratings.Buy != 18 ||
		a.Period != "2026-12-31" || a.AsOf != "2026-12-20T10:00:00Z" || a.Currency != "USD" || a.TargetCurrency != "USD" {
		t.Fatalf("AAPL 一致预期：%+v", a)
	}
	if b.Period != "" || b.Ratings != nil || b.Currency != "CNY" || b.TargetCurrency != "" || b.RevenueEstimate != nil || b.AsOf != "" || b.Source != "" {
		t.Fatalf("BABA 一致预期（缺的不能变成 0，币种不猜）：%+v", b)
	}

	news, err := s.News(ctx, "US", "AAPL", 3)
	if err != nil {
		t.Fatal(err)
	}
	if news.Query.NameCn != "苹果" || news.Query.Symbol != "AAPL" || len(news.Items) != 3 {
		t.Fatalf("news: %+v", news)
	}
	n1, n2 := news.Items[1], news.Items[0] // n2 秒级时间戳换算后最新
	if n2.ID != "n2" || n2.PublishedAt != 1797820000000 || len([]rune(n2.Title)) != maxMarketNewsTitle+1 || n2.Lang != "" || n2.URL != "https://news.qq.com/a/n2" {
		t.Fatalf("n2: %+v", n2)
	}
	if n1.ID != "n1" || n1.URL != "" || strings.ContainsRune(n1.Title, '\a') || n1.Lang != "zh" || !slices.Equal(n1.Mentions, []string{"002416.SZ", "AAPL"}) {
		t.Fatalf("n1 not sanitized: %+v", n1)
	}
	if news.Items[2].ID != "n4" {
		t.Fatalf("按时间从新到旧并截到 limit：%+v", news.Items)
	}

	fin, err := s.Financials(ctx, "US", "AAPL", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(fin) != 3 || fin[0].PeriodEnd != "2026-09-26" || fin[0].PeriodType != "Q" || fin[1].PeriodType != "FY" || fin[2].PeriodEnd != "2026-06-27" {
		t.Fatalf("financials order / filtering: %+v", fin)
	}
	if *fin[0].Revenue != 1.14477e11 || fin[0].GrossMargin != nil || fin[0].Currency != "" || *fin[0].ROE != 41.3 {
		t.Fatalf("2026-09-26 单季：%+v", fin[0])
	}
	if one, err := s.Financials(ctx, "US", "AAPL", 1); err != nil || len(one) != 1 {
		t.Fatalf("limit: %+v %v", one, err)
	}
}

// 新主程序 × 老插件（0.1.1，只声明旧 9 个能力）：四个新方法返回 ErrNotSupported，不碰插件；旧方法照旧。
func TestMarketV8NewHostOldPlugin(t *testing.T) {
	p, s := v8Plugin(t, "v8_new_old", oldMarketCaps, map[string]string{"caps": strings.Join(oldMarketCaps, ",")})
	ctx := t.Context()
	if _, err := s.Quotes(ctx, "US", []string{"AAPL"}); err != nil {
		t.Fatal(err)
	}
	before := pluginCalls(t, p)
	if _, err := s.Events(ctx, "US", []string{"AAPL"}); !errors.Is(err, ds.ErrNotSupported) {
		t.Fatalf("events: %v", err)
	}
	if _, err := s.Estimates(ctx, "US", []string{"AAPL"}); !errors.Is(err, ds.ErrNotSupported) {
		t.Fatalf("estimates: %v", err)
	}
	if _, err := s.News(ctx, "US", "AAPL", 10); !errors.Is(err, ds.ErrNotSupported) {
		t.Fatalf("news: %v", err)
	}
	if _, err := s.Financials(ctx, "US", "AAPL", 8); !errors.Is(err, ds.ErrNotSupported) {
		t.Fatalf("financials: %v", err)
	}
	if n := pluginCalls(t, p); n != before {
		t.Fatalf("undeclared v8 capability reached the plugin (%d → %d calls)", before, n)
	}
	if !slices.Equal(p.Capabilities(), oldMarketCaps) {
		t.Fatalf("caps: %v", p.Capabilities())
	}
}

// 老主程序 × 新插件：老主程序不认识新能力名。这里用一个本版主程序也不认识的能力名 future.x 代表这种情况：
// 清单校验通过、握手保留它、不会因此调用任何方法，旧 9 个方法照常工作——所以插件 minHostVersion 不用抬。
func TestMarketV8OldHostNewPlugin(t *testing.T) {
	caps := append(allCaps(), "future.x")
	p, s := v8Plugin(t, "v8_old_new", caps, map[string]string{"caps": strings.Join(caps, ",")})
	ctx := t.Context()
	snap, err := s.Quotes(ctx, "US", []string{"AAPL", "QQQ"})
	if err != nil || len(snap.Items) != 2 {
		t.Fatalf("quotes: %+v %v", snap, err)
	}
	if !p.HasCapability("future.x") || !p.HasCapability(ds.MarketCapEvents) {
		t.Fatalf("negotiation dropped capability names: %v", p.Capabilities())
	}
	if n := pluginCalls(t, p); n != 1 {
		t.Fatalf("unknown capability triggered calls: plugin saw %d", n)
	}
}

// 老主程序 × 老插件不变：TestMarketSourceAdapter（protocol_v2_test.go）一行不改照样通过。

// ---- 批量方法的校验 ----

func TestMarketV8BatchRejectsContradictions(t *testing.T) {
	ctx := t.Context()
	for mode, want := range map[string]string{"unrequested": "没有请求的代码", "twolists": "同时出现在", "toomany": "超过"} {
		_, s := v8Plugin(t, "v8_batch_"+mode, allCaps(), map[string]string{"mode": mode})
		if _, err := s.Events(ctx, "US", []string{"AAPL"}); err == nil || !strings.Contains(err.Error(), "不合法") || !strings.Contains(err.Error(), want) {
			t.Errorf("events mode %s accepted: %v", mode, err)
		}
	}
	_, s := v8Plugin(t, "v8_batch_dupest", allCaps(), map[string]string{"mode": "dupest"})
	if _, err := s.Estimates(ctx, "US", []string{"AAPL", "QQQ"}); err == nil || !strings.Contains(err.Error(), "重复") {
		t.Fatalf("duplicate estimate accepted: %v", err)
	}
	_, s = v8Plugin(t, "v8_batch_news", allCaps(), map[string]string{"mode": "wrongsym"})
	if _, err := s.News(ctx, "US", "AAPL", 10); err == nil || !strings.Contains(err.Error(), "MSFT") {
		t.Fatalf("news query for another symbol accepted: %v", err)
	}
	_, s = v8Plugin(t, "v8_batch_news_many", allCaps(), map[string]string{"mode": "toomany"})
	if _, err := s.News(ctx, "US", "AAPL", 10); err == nil || !strings.Contains(err.Error(), "上限") {
		t.Fatalf("news cap not enforced: %v", err)
	}
	_, s = v8Plugin(t, "v8_batch_fin_many", allCaps(), map[string]string{"mode": "toomany"})
	if _, err := s.Financials(ctx, "US", "AAPL", 8); err == nil || !strings.Contains(err.Error(), "上限") {
		t.Fatalf("financials cap not enforced: %v", err)
	}
	// 请求参数先在宿主校验：maxBatch、代码格式。
	if _, err := s.Events(ctx, "US", strings.Split("A,B,C,D,E,F,G,H,I,J,K", ",")); err == nil || !strings.Contains(err.Error(), "maxBatch") {
		t.Fatalf("maxBatch not enforced: %v", err)
	}
	if _, err := s.News(ctx, "US", "AAPL;rm", 10); err == nil {
		t.Fatal("bad symbol accepted")
	}
}

func TestCleanBatchStatusUnit(t *testing.T) {
	now := time.Date(2026, 12, 21, 13, 0, 0, 0, time.UTC)
	st := ds.MarketBatchStatus{None: []string{"QQQ"}, Failed: []ds.MarketFetchFailure{{Symbol: "BABA", Reason: " \u0007 ", At: "not a time"}}}
	if err := cleanBatchStatus([]string{"QQQ", "BABA", "AMD"}, &st, nil, nil, now); err != nil {
		t.Fatal(err)
	}
	if st.Failed[0].Reason != "插件没有说明原因" || st.Failed[0].At != "" || st.Failed[1].Symbol != "AMD" || st.Failed[1].At != "2026-12-21T13:00:00Z" {
		t.Fatalf("failed: %+v", st.Failed)
	}
	if cleanRFC3339("昨天") != "" || cleanRFC3339("2026-12-21T02:00:00+08:00") != "2026-12-20T18:00:00Z" {
		t.Fatal("cleanRFC3339")
	}
	dup := ds.MarketBatchStatus{None: []string{"QQQ"}, Pending: []string{"QQQ"}}
	if err := cleanBatchStatus([]string{"QQQ"}, &dup, nil, nil, now); err == nil {
		t.Fatal("symbol in none and pending accepted")
	}
}

// ---- 标准错误码 ----

func TestMarketV8ErrorCodes(t *testing.T) {
	ctx := t.Context()
	call := func(s *marketSource, method string) error {
		switch method {
		case "events.upcoming":
			_, err := s.Events(ctx, "US", []string{"AAPL"})
			return err
		case "estimates.snapshot":
			_, err := s.Estimates(ctx, "US", []string{"AAPL"})
			return err
		case "news.list":
			_, err := s.News(ctx, "US", "AAPL", 10)
			return err
		default:
			_, err := s.Financials(ctx, "US", "AAPL", 8)
			return err
		}
	}
	methods := []string{"events.upcoming", "estimates.snapshot", "news.list", "financials.quarterly"}
	for i, method := range methods {
		// -32601 方法不存在、-32004 不支持：都当作“这个来源不提供”。
		for _, code := range []int{CodeMethodNotFound, CodeNotSupported} {
			_, s := v8Plugin(t, fmt.Sprintf("v8_ns_%d_%d", i, -code), allCaps(), map[string]string{"fail": fmt.Sprintf("%s:%d", method, code)})
			if err := call(s, method); !errors.Is(err, ds.ErrNotSupported) {
				t.Errorf("%s %d: %v", method, code, err)
			}
		}
		// -32001 未配置。
		_, s := v8Plugin(t, fmt.Sprintf("v8_nc_%d", i), allCaps(), map[string]string{"fail": fmt.Sprintf("%s:%d", method, CodeNotConfigured)})
		if err := call(s, method); !errors.Is(err, ErrNotConfigured) {
			t.Errorf("%s not configured: %v", method, err)
		}
		// -32002 无权限：按方法记，报价不受影响。
		p, s := v8Plugin(t, fmt.Sprintf("v8_ua_%d", i), allCaps(), map[string]string{"fail": fmt.Sprintf("%s:%d", method, CodeUnauthorized)})
		for range 2 {
			if err := call(s, method); !errors.Is(err, ErrUnauthorized) {
				t.Errorf("%s unauthorized: %v", method, err)
			}
		}
		if _, err := s.Quotes(ctx, "US", []string{"AAPL"}); err != nil {
			t.Errorf("%s 的 -32002 挡住了报价：%v", method, err)
		}
		if n := pluginCalls(t, p); n != 2 {
			t.Errorf("%s unauthorized not remembered: plugin saw %d calls", method, n)
		}
	}
}

// -32029、-32003 的冷却是整个插件进程共用的（protocol.go 现状，本包不改）。这里把现状钉住：
// 新方法（多半是 Yahoo、东财）限流或连续不可用时，同一进程的 quotes.snapshot 也会进冷却。见 PR 的风险说明。
func TestMarketV8CooldownIsProcessWide(t *testing.T) {
	now := fakeClock(t)
	saved := upstreamBackoff
	upstreamBackoff = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}
	defer func() { upstreamBackoff = saved }()
	ctx := t.Context()

	_, s := v8Plugin(t, "v8_rl", allCaps(), map[string]string{"fail": fmt.Sprintf("events.upcoming:%d", CodeRateLimited)})
	if _, err := s.Events(ctx, "US", []string{"AAPL"}); !errors.Is(err, ErrRateLimited) || RetryAfter(err) != 600*time.Second {
		t.Fatalf("rate limited: %v", err)
	}
	if _, err := s.Quotes(ctx, "US", []string{"AAPL"}); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("现状：限流冷却覆盖整个插件，报价也应被挡住：%v", err)
	}

	p, s := v8Plugin(t, "v8_down", allCaps(), map[string]string{"fail": fmt.Sprintf("news.list:%d", CodeUpstreamDown)})
	if _, err := s.News(ctx, "US", "AAPL", 10); !errors.Is(err, ErrUpstreamDown) {
		t.Fatalf("upstream down: %v", err)
	}
	if n := pluginCalls(t, p); n != 4 { // 首次 + 1、3、10 秒三次退避重试
		t.Fatalf("want 4 attempts, plugin saw %d", n)
	}
	if _, err := s.News(ctx, "US", "AAPL", 10); !errors.Is(err, ErrUpstreamDown) {
		t.Fatal(err)
	}
	if _, err := s.Quotes(ctx, "US", []string{"AAPL"}); !errors.Is(err, ErrUpstreamDown) {
		t.Fatalf("现状：连续 5 次 -32003 后整个插件冷却 10 分钟，报价也应被挡住：%v", err)
	}
	*now = now.Add(11 * time.Minute)
	if _, err := s.Quotes(ctx, "US", []string{"AAPL"}); err != nil {
		t.Fatalf("after cooldown: %v", err)
	}
}

// Schema 里新方法的每个字段都要在宿主结构体里（反之亦然），防止 G1 照 Schema 写的字段被宿主悄悄丢掉。
func TestMarketV8SchemaFieldsMatchStructs(t *testing.T) {
	defs, _ := readSchema(t, "market_source.schema.json")["$defs"].(map[string]any)
	itemOf := func(def, list string) map[string]any {
		props := defs[def].(map[string]any)["properties"].(map[string]any)
		return props[list].(map[string]any)["items"].(map[string]any)
	}
	cases := []struct {
		obj  map[string]any
		typ  reflect.Type
		name string
	}{
		{itemOf("events.upcoming.result", "items"), reflect.TypeFor[ds.MarketEvent](), "events item"},
		{itemOf("events.upcoming.result", "failed"), reflect.TypeFor[ds.MarketFetchFailure](), "failed item"},
		{itemOf("estimates.snapshot.result", "items"), reflect.TypeFor[ds.MarketEstimate](), "estimates item"},
		{itemOf("news.list.result", "items"), reflect.TypeFor[ds.MarketNewsItem](), "news item"},
		{defs["news.list.result"].(map[string]any)["properties"].(map[string]any)["query"].(map[string]any), reflect.TypeFor[ds.MarketNewsQuery](), "news query"},
		{itemOf("financials.quarterly.result", "items"), reflect.TypeFor[ds.MarketFinancial](), "financials item"},
	}
	for _, c := range cases {
		if got, want := schemaProps(c.obj), jsonTags(c.typ); !slices.Equal(got, want) {
			t.Errorf("%s：Schema 字段 %v 与 %s %v 不一致", c.name, got, c.typ, want)
		}
	}
	for _, def := range []string{"events.upcoming.result", "estimates.snapshot.result"} {
		got := schemaProps(defs[def].(map[string]any))
		if !slices.Equal(got, []string{"failed", "items", "none", "pending"}) {
			t.Errorf("%s 顶层字段 %v", def, got)
		}
	}
}
