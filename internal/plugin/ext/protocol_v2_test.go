package ext

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/plugin"
)

// TestHelperV2Process 不是真正的测试：协议 v2 的假插件（GO_EXT_V2_HELPER=1），覆盖协商、多角色、标准错误码、
// health.check，以及 market_source / dataset_source / news_source 的全部方法。
func TestHelperV2Process(t *testing.T) {
	if os.Getenv("GO_EXT_V2_HELPER") != "1" {
		t.Skip("helper process")
	}
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 64<<10), 8<<20)
	cfg := map[string]string{}
	var initParams json.RawMessage
	calls, healthN := 0, 0
	for in.Scan() {
		var req struct {
			ID     int64           `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		_ = json.Unmarshal(in.Bytes(), &req)
		var params map[string]any
		_ = json.Unmarshal(req.Params, &params)
		send := func(resp map[string]any) {
			resp["jsonrpc"], resp["id"] = "2.0", req.ID
			b, _ := json.Marshal(resp)
			fmt.Println(string(b))
		}
		ok := func(result any) { send(map[string]any{"result": result}) }
		fail := func(code int, msg string, data map[string]any) {
			e := map[string]any{"code": code, "message": msg}
			if data != nil {
				e["data"] = data
			}
			send(map[string]any{"error": e})
		}
		switch req.Method {
		case "initialize", "init.echo", "calls":
		default:
			calls++
		}
		switch req.Method {
		case "initialize":
			var p struct {
				Config map[string]string `json:"config"`
			}
			_ = json.Unmarshal(req.Params, &p)
			cfg, initParams = p.Config, req.Params
			switch cfg["mode"] {
			case "v1reply":
				ok(map[string]any{})
			case "badproto":
				ok(map[string]any{"protocolVersion": 3})
			default:
				caps := []string{"meta", "calendar", "securities", "search", "quotes", "bars.daily", "bars.intraday", "actions", "fundamentals"}
				if c, set := cfg["caps"]; set {
					caps = strings.Split(c, ",")
				}
				ok(map[string]any{"protocolVersion": 2, "capabilities": caps, "markets": []string{"US", "JP"}})
			}
		case "init.echo":
			ok(initParams)
		case "calls":
			ok(map[string]any{"calls": calls})
		case "ok":
			ok(map[string]any{})
		case "fail":
			code := int(params["code"].(float64))
			data := map[string]any{}
			for _, k := range []string{"retryAfterSec", "capability", "upstream"} {
				if v, set := params[k]; set {
					data[k] = v
				}
			}
			msg := "模拟错误"
			if m, set := params["message"].(string); set {
				msg = m
			}
			fail(code, msg, data)
		case "health.check":
			healthN++
			if cfg["mode"] == "badhealth" {
				ok(map[string]any{"status": "great"})
				continue
			}
			ok(map[string]any{"status": "degraded", "message": "一个上游慢", "unauthorized": []string{"cn.auction_snapshot"},
				"upstreams": []map[string]any{
					{"host": "api.example.com", "requests": 10 * healthN, "failures": healthN, "forbidden": 0, "lastStatus": 200, "lastMs": 120, "lastAt": "2026-12-17T14:40:00Z"},
					{"host": "!!!", "requests": 5}, // 清洗后为空，丢弃
				}})
		case "market.meta":
			ok(map[string]any{"market": params["market"], "timezone": "America/New_York", "currency": "USD",
				"sessions": []map[string]string{{"name": "regular", "open": "09:30", "close": "16:00"}}, "lotSize": 1,
				"priceTicks": []map[string]any{{"below": 1, "tick": 0.0001}, {"tick": 0.01}}, "limitRule": "none", "sameDayExit": true, "colorConvention": "green_up"})
		case "market.calendar":
			ok(map[string]any{"days": []map[string]any{{"date": "2026-11-27", "open": true, "earlyClose": "13:00"}, {"date": "2026-11-26", "open": false, "note": "感恩节"}, {"date": "2025-01-01", "open": false}}})
		case "securities.list":
			next := "p2"
			items := []map[string]any{{"symbol": "AAPL", "exchange": "NASDAQ", "nameCn": "苹果", "type": "stock"}}
			if params["cursor"] == "p2" {
				items = []map[string]any{{"symbol": "BRK.B", "type": "weird", "currency": "usd"}}
			}
			ok(map[string]any{"items": items, "nextCursor": next})
		case "securities.search":
			ok(map[string]any{"items": []map[string]any{{"symbol": "AAPL", "nameCn": "苹果", "type": "stock"}, {"symbol": "AAPL", "type": "stock"}}})
		case "quotes.snapshot":
			var items []map[string]any
			for i, sym := range params["symbols"].([]any) {
				items = append(items, map[string]any{"symbol": sym, "price": 100 + i, "open": 99, "high": 50, "low": 98, "ts": 1797454801000, "delayed": false, "session": "regular", "source": "yahoo"})
			}
			if cfg["mode"] == "extra" {
				items = append(items, map[string]any{"symbol": "MSFT", "price": 1, "ts": 1, "delayed": false})
			}
			ok(map[string]any{"asOf": 1797454802000, "pollHintSec": 1, "items": items})
		case "bars.daily":
			bars := []map[string]any{
				{"date": "2026-12-16", "o": 10, "h": 9, "l": 11, "c": 10.5, "v": 100},
				{"date": "2026-12-15", "o": 9, "h": 10, "l": 8, "c": 9.5, "v": 100},
				{"date": "2020-01-01", "o": 1, "h": 1, "l": 1, "c": 1, "v": 1},
			}
			if cfg["mode"] == "dupbars" {
				bars = append(bars, bars[0])
			}
			if cfg["mode"] == "negprice" {
				bars[0]["c"] = -1
			}
			ok(map[string]any{"bars": bars})
		case "bars.intraday":
			ok(map[string]any{"bars": []map[string]any{{"t": 1797431520000, "o": 1, "h": 1, "l": 1, "c": 1, "v": 1}, {"t": 1797431460000, "o": 1, "h": 2, "l": 1, "c": 2, "v": 1}}})
		case "corporate.actions":
			ok(map[string]any{"items": []map[string]any{{"exDate": "2026-11-10", "cashDiv": 0.26}, {"exDate": "2020-08-31", "split": 4}}})
		case "fundamentals.snapshot":
			ok(map[string]any{"items": []map[string]any{{"symbol": "AAPL", "marketCap": 4.8e12, "peTtm": 39.2, "pb": nil, "asOf": "bad"}}})
		case "dataset.list":
			ok(map[string]any{"datasets": []map[string]any{{"id": "cn.limit_up_pool", "history": "date"}, {"id": "xx.unknown"}, {"id": "cn.board_list", "history": "weird"}}})
		case "dataset.fetch":
			if params["dataset"] == "cn.limit_up_pool" && cfg["mode"] == "unauth" {
				fail(CodeUnauthorized, "当前凭据未获该能力授权", map[string]any{"capability": "涨停池"})
				continue
			}
			code := "600519"
			if cfg["mode"] == "badrows" {
				code = "ABC"
			}
			ok(map[string]any{"rows": []map[string]any{{"date": "2026-12-17", "code": code, "name": "贵州茅台", "reason": "提价", "boardCount": 2, "evil": "DROP TABLE"}}, "nextCursor": "2", "asOf": 1797500000000})
		case "news.fetch":
			ok(map[string]any{"items": []map[string]any{
				{"id": "n1", "ts": 1797500000, "title": "标题\u0007带控制符", "content": "正文", "url": "javascript:alert(1)", "codes": []string{"600519", "bad"}, "importance": 9, "source": "cls", "category": "伪造"},
				{"id": "n1", "ts": 1797500000000, "title": "重复"},
				{"id": "n2", "ts": 1797500000000, "title": "第二条", "url": "https://example.com/a"},
			}, "nextCursor": "c2"})
		case "broker.place":
			fail(CodeUpstreamDown, "柜台不可用", nil)
		case "shutdown":
			ok(map[string]any{})
			os.Exit(0)
		default:
			fail(CodeMethodNotFound, "不支持的方法："+req.Method, nil)
		}
	}
	os.Exit(0)
}

func v2Spec(t *testing.T, manifest string) Spec {
	t.Helper()
	spec := helperSpec(t, manifest, 5*time.Second)
	spec.Command = []string{os.Args[0], "-test.run=^TestHelperV2Process$"}
	spec.Env = []string{"GO_EXT_V2_HELPER=1"}
	return spec
}

func v2Manifest(name string, extra string) string {
	return `{"name":"` + name + `","kind":"market_source","version":"0.1.0","protocolVersion":2,"markets":["US","HK"],"maxBatch":3,` +
		`"capabilities":["meta"]` + extra + `}`
}

func loadV2(t *testing.T, manifest string, cfg map[string]string) *Process {
	t.Helper()
	p, err := Load(v2Spec(t, manifest))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	if cfg != nil {
		p.SetConfig(cfg)
	}
	return p
}

func pluginCalls(t *testing.T, p *Process) int {
	t.Helper()
	var res struct{ Calls int }
	if err := p.callOnce(t.Context(), "calls", nil, &res); err != nil {
		t.Fatal(err)
	}
	return res.Calls
}

func fakeClock(t *testing.T) *time.Time {
	t.Helper()
	cur := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	clock = func() time.Time { return cur }
	t.Cleanup(func() { clock = time.Now })
	return &cur
}

// ---- 协商 ----

func TestV1InitializeIsByteForByteUnchanged(t *testing.T) {
	p, err := Load(helperSpec(t, `{"name":"v1_init","kind":"strategy","version":"1"}`, 3*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	var echo map[string]json.RawMessage
	if err := p.Call(t.Context(), "init.echo", nil, &echo); err != nil {
		t.Fatal(err)
	}
	keys := make([]string, 0, len(echo))
	for k := range echo {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	if !slices.Equal(keys, []string{"config", "protocol"}) || string(echo["protocol"]) != "1" || string(echo["config"]) != "{}" {
		t.Fatalf("v1 initialize params changed: %v", echo)
	}
	if st := p.Status(); st.Protocol != 1 || p.isV2() {
		t.Fatalf("v1 plugin negotiated %d", st.Protocol)
	}
	// v1 插件返回 v2 错误码时不进入冷却：每次都真正调用插件，错误文字与以前一致。
	for range 2 {
		err := unwrapRPC(p.Call(t.Context(), "nope", nil, nil))
		if err == nil || err.Error() != "method not found" {
			t.Fatalf("v1 error text changed: %v", err)
		}
	}
}

func TestV2Negotiation(t *testing.T) {
	plugin.SetHostVersion("v1.9.0")
	defer plugin.SetHostVersion("dev")
	p := loadV2(t, v2Manifest("v2_nego", ""), nil)
	var echo struct {
		Protocol    int               `json:"protocol"`
		HostVersion string            `json:"hostVersion"`
		Config      map[string]string `json:"config"`
	}
	if err := p.Call(t.Context(), "init.echo", nil, &echo); err != nil {
		t.Fatal(err)
	}
	if echo.Protocol != 2 || echo.HostVersion != "v1.9.0" || echo.Config == nil {
		t.Fatalf("v2 initialize params: %+v", echo)
	}
	st := p.Status()
	if st.Protocol != 2 || !slices.Equal(st.Markets, []string{"US"}) || !slices.Contains(st.Capabilities, "quotes") {
		t.Fatalf("negotiated: %+v", st)
	}
	if !strings.Contains(strings.Join(st.Stderr, "\n"), "JP") {
		t.Fatalf("dropped market not logged: %v", st.Stderr)
	}
}

func TestV2ManifestButV1ReplyFallsBack(t *testing.T) {
	p := loadV2(t, v2Manifest("v2_fallback", ""), map[string]string{"mode": "v1reply"})
	if err := p.Call(t.Context(), "ok", nil, nil); err != nil {
		t.Fatal(err)
	}
	if p.Protocol() != 1 || p.isV2() || !slices.Equal(p.Capabilities(), []string{"meta"}) || !slices.Equal(p.Markets(), []string{"US", "HK"}) {
		t.Fatalf("fallback: protocol=%d caps=%v markets=%v", p.Protocol(), p.Capabilities(), p.Markets())
	}
	// 按 v1 处理：限流码不触发冷却。
	for range 2 {
		_ = p.Call(t.Context(), "fail", map[string]any{"code": CodeRateLimited}, nil)
	}
	if n := pluginCalls(t, p); n != 3 {
		t.Fatalf("v1 fallback should not short-circuit, plugin saw %d calls", n)
	}
	bad := loadV2(t, v2Manifest("v2_badproto", ""), map[string]string{"mode": "badproto"})
	if err := bad.Call(t.Context(), "ok", nil, nil); err == nil || !strings.Contains(err.Error(), "协议 v3") {
		t.Fatalf("unknown protocol accepted: %v", err)
	}
}

// ---- 标准错误码 ----

func TestV2NotConfigured(t *testing.T) {
	p := loadV2(t, v2Manifest("v2_notcfg", ""), map[string]string{"mode": "x"})
	err := p.Call(t.Context(), "fail", map[string]any{"code": CodeNotConfigured}, nil)
	if !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("want ErrNotConfigured, got %v", err)
	}
	if code, ok := ErrorCode(unwrapRPC(err)); !ok || code != CodeNotConfigured {
		t.Fatalf("ErrorCode after unwrap: %d %v", code, ok)
	}
	if err := p.Call(t.Context(), "ok", nil, nil); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("not short-circuited: %v", err)
	}
	if n := pluginCalls(t, p); n != 1 {
		t.Fatalf("plugin saw %d calls, want 1", n)
	}
	if st := p.Status(); st.NotConfigured == "" {
		t.Fatal("status lacks notConfigured")
	}
	// health.check 不受影响：插件要能报告 not_configured。
	if err := p.Call(t.Context(), "health.check", nil, nil); err != nil {
		t.Fatalf("health.check blocked: %v", err)
	}
	p.SetConfig(map[string]string{"mode": "y"}) // 填了 Key
	if err := p.Call(t.Context(), "ok", nil, nil); err != nil {
		t.Fatalf("after reconfigure: %v", err)
	}
}

func TestV2RateLimitedCooldown(t *testing.T) {
	now := fakeClock(t)
	p := loadV2(t, v2Manifest("v2_ratelimit", ""), nil)
	err := p.Call(t.Context(), "fail", map[string]any{"code": CodeRateLimited, "retryAfterSec": 600, "upstream": "push2his.eastmoney.com"}, nil)
	if !errors.Is(err, ErrRateLimited) || RetryAfter(err) != 600*time.Second {
		t.Fatalf("want rate limited 600s, got %v (%v)", err, RetryAfter(err))
	}
	if err := p.Call(t.Context(), "ok", nil, nil); !errors.Is(err, ErrRateLimited) || !strings.Contains(err.Error(), "push2his") {
		t.Fatalf("cooldown not applied: %v", err)
	}
	if st := p.Status(); st.CooldownUntil == "" || !strings.Contains(st.CooldownReason, "限流") {
		t.Fatalf("status: %+v", st)
	}
	*now = now.Add(601 * time.Second)
	if err := p.Call(t.Context(), "ok", nil, nil); err != nil {
		t.Fatalf("after cooldown: %v", err)
	}
	if n := pluginCalls(t, p); n != 2 {
		t.Fatalf("plugin saw %d calls, want 2", n)
	}
}

func TestV2UpstreamDownBackoffAndCooldown(t *testing.T) {
	now := fakeClock(t)
	saved := upstreamBackoff
	upstreamBackoff = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}
	defer func() { upstreamBackoff = saved }()
	p := loadV2(t, v2Manifest("v2_down", ""), nil)
	down := map[string]any{"code": CodeUpstreamDown}
	if err := p.Call(t.Context(), "fail", down, nil); !errors.Is(err, ErrUpstreamDown) {
		t.Fatalf("want upstream down, got %v", err)
	}
	if n := pluginCalls(t, p); n != 4 { // 首次 + 1、3、10 秒三次退避重试
		t.Fatalf("want 4 attempts, plugin saw %d", n)
	}
	// 第 5 次连续失败进入 10 分钟冷却，不再重试。
	if err := p.Call(t.Context(), "fail", down, nil); !errors.Is(err, ErrUpstreamDown) {
		t.Fatal(err)
	}
	if err := p.Call(t.Context(), "ok", nil, nil); !errors.Is(err, ErrUpstreamDown) {
		t.Fatalf("cooldown not applied: %v", err)
	}
	if n := pluginCalls(t, p); n != 5 {
		t.Fatalf("plugin saw %d calls, want 5", n)
	}
	*now = now.Add(11 * time.Minute)
	if err := p.Call(t.Context(), "ok", nil, nil); err != nil {
		t.Fatalf("after cooldown: %v", err)
	}
}

func TestV2MethodNotFoundRemembered(t *testing.T) {
	p := loadV2(t, v2Manifest("v2_missing", ""), nil)
	for range 3 {
		if err := p.Call(t.Context(), "no.such", nil, nil); !errors.Is(err, ErrMethodNotFound) {
			t.Fatalf("want method not found, got %v", err)
		}
	}
	if n := pluginCalls(t, p); n != 1 {
		t.Fatalf("plugin saw %d calls, want 1", n)
	}
}

func TestV2UnauthorizedPerDataset(t *testing.T) {
	now := fakeClock(t)
	p := loadV2(t, `{"name":"v2_unauth","kind":"dataset_source","version":"0.1.0","protocolVersion":2,"markets":["CN"]}`, map[string]string{"mode": "unauth"})
	src := &datasetSource{p: p}
	for range 2 {
		if _, err := src.Fetch(t.Context(), ds.DatasetRequest{Dataset: "cn.limit_up_pool", Date: "2026-12-17"}); !errors.Is(err, ErrUnauthorized) {
			t.Fatalf("want unauthorized, got %v", err)
		}
	}
	// 其他数据集照常调用插件（假插件返回的是涨停池结构，缺 boardId，按宿主 schema 整页拒绝）。
	if _, err := src.Fetch(t.Context(), ds.DatasetRequest{Dataset: "cn.board_list"}); err == nil || errors.Is(err, ErrUnauthorized) || !strings.Contains(err.Error(), "boardId") {
		t.Fatalf("other dataset: %v", err)
	}
	if n := pluginCalls(t, p); n != 2 {
		t.Fatalf("plugin saw %d calls, want 2", n)
	}
	if st := p.Status(); !slices.Equal(st.Unauthorized, []string{"涨停池"}) {
		t.Fatalf("unauthorized list: %v", st.Unauthorized)
	}
	*now = now.Add(25 * time.Hour)
	if _, err := src.Fetch(t.Context(), ds.DatasetRequest{Dataset: "cn.limit_up_pool", Date: "2026-12-17"}); !errors.Is(err, ErrUnauthorized) {
		t.Fatal(err)
	}
	if n := pluginCalls(t, p); n != 3 {
		t.Fatalf("24h retry did not call the plugin again (calls=%d)", n)
	}
}

// ---- 多角色 ----

func TestV2MultiRoleMount(t *testing.T) {
	manifest := `{"name":"v2_multi","kind":"dataset_source","version":"0.1.0","protocolVersion":2,"markets":["CN"],
		"provides":["dataset_source","stock_source","news_source"]}`
	p, err := Install(v2Spec(t, manifest))
	if err != nil {
		t.Fatal(err)
	}
	defer Uninstall(p.Manifest().ID())
	for _, id := range []string{"dataset_source/v2_multi", "stock_source/v2_multi", "news_source/v2_multi"} {
		if Get(id) != p {
			t.Fatalf("role %s not resolved", id)
		}
	}
	if _, err := ds.BuildStock("v2_multi", ds.Env{}); err != nil {
		t.Fatal(err)
	}
	if _, err := ds.BuildDataset("v2_multi", ds.Env{}); err != nil {
		t.Fatal(err)
	}
	if _, err := ds.BuildNews("v2_multi", ds.Env{}); err != nil {
		t.Fatal(err)
	}
	// 升级时去掉 news_source 角色：旧角色要注销。
	upgraded := strings.Replace(manifest, `,"news_source"]`, `]`, 1)
	if _, err := InstallOrReplace(v2Spec(t, upgraded)); err != nil {
		t.Fatal(err)
	}
	if _, err := ds.BuildNews("v2_multi", ds.Env{}); err == nil || Get("news_source/v2_multi") != nil {
		t.Fatal("dropped role still mounted")
	}
	Uninstall("dataset_source/v2_multi")
	if _, err := ds.BuildStock("v2_multi", ds.Env{}); err == nil || Get("stock_source/v2_multi") != nil {
		t.Fatal("secondary role left after uninstall")
	}
}

func TestV2SecondaryRoleCannotShadowBuiltin(t *testing.T) {
	builtin := plugin.Manifest{Name: "v2_shadow", Kind: plugin.KindStock, Version: "1", Builtin: true}
	if err := plugin.Register(builtin); err != nil {
		t.Fatal(err)
	}
	defer plugin.Unregister(builtin.ID())
	manifest := `{"name":"v2_shadow","kind":"dataset_source","version":"0.1.0","protocolVersion":2,"markets":["CN"],"provides":["dataset_source","stock_source"]}`
	if p, err := Install(v2Spec(t, manifest)); err == nil {
		Uninstall(p.Manifest().ID())
		t.Fatal("secondary role replaced a built-in")
	}
	if _, err := ds.BuildDataset("v2_shadow", ds.Env{}); err == nil {
		t.Fatal("partially mounted after a rejected install")
	}
}

// ---- 版本 ----

func TestInstallRejectsNewerMinHostVersion(t *testing.T) {
	plugin.SetHostVersion("v1.0.0")
	defer plugin.SetHostVersion("dev")
	manifest := `{"name":"v2_minhost","kind":"market_source","version":"0.1.0","protocolVersion":2,"minHostVersion":"9.0.0","markets":["US"]}`
	_, err := Install(v2Spec(t, manifest))
	if err == nil || !strings.Contains(err.Error(), "需要主程序 9.0.0 或更高版本（当前 v1.0.0）") {
		t.Fatalf("want plain-language rejection, got %v", err)
	}
	found := false
	for _, inc := range IncompatiblePlugins() {
		found = found || inc.ID == "market_source/v2_minhost" && strings.Contains(inc.Reason, "请先升级主程序")
	}
	if !found {
		t.Fatalf("incompatible plugin not recorded: %v", IncompatiblePlugins())
	}
	Uninstall("market_source/v2_minhost")
	plugin.SetHostVersion("main-8bffea8") // 开发版视为最新版
	p, err := Install(v2Spec(t, manifest))
	if err != nil {
		t.Fatalf("dev build rejected: %v", err)
	}
	Uninstall(p.Manifest().ID())
}

// ---- health.check ----

func TestV2HealthCheck(t *testing.T) {
	fakeClock(t)
	name := fmt.Sprintf("v2_health_%d", time.Now().UnixNano()%100000)
	p := loadV2(t, v2Manifest(name, ""), nil)
	if _, checked := p.CheckHealth(t.Context()); checked || p.Status().Running {
		t.Fatal("health check started an idle plugin")
	}
	if err := p.Call(t.Context(), "ok", nil, nil); err != nil {
		t.Fatal(err)
	}
	st, checked := p.CheckHealth(t.Context())
	if !checked || st.Error != "" || st.Status != HealthDegraded || len(st.Upstreams) != 1 || st.Upstreams[0].Host != "api.example.com" {
		t.Fatalf("health: %+v checked=%v", st, checked)
	}
	if _, checked := p.CheckHealth(t.Context()); !checked {
		t.Fatal("second check skipped")
	}
	host := "plugin:" + name + "/api.example.com"
	var got ds.SourceHealth
	for _, h := range ds.SourceHealthSnapshot() {
		if h.Host == host {
			got = h
		}
	}
	// 两次累计值 10、20 → 增量 10 + 10；失败 1、2 → 1 + 1。
	if got.Requests != 20 || got.Failures != 2 || got.Successes != 18 || got.LastStatus != 200 {
		t.Fatalf("source health merge: %+v", got)
	}
	status := p.Status()
	if status.Health == nil || status.Health.Status != HealthDegraded || !slices.Contains(status.Health.Unauthorized, "cn.auction_snapshot") {
		t.Fatalf("status health: %+v", status.Health)
	}
	p.SetEnabled(false)
	if _, checked := p.CheckHealth(t.Context()); checked {
		t.Fatal("checked a disabled plugin")
	}

	bad := loadV2(t, v2Manifest(name+"b", ""), map[string]string{"mode": "badhealth"})
	_ = bad.Call(t.Context(), "ok", nil, nil)
	if st, _ := bad.CheckHealth(t.Context()); !strings.Contains(st.Error, "不合法") {
		t.Fatalf("invalid status accepted: %+v", st)
	}
	v1, err := Load(helperSpec(t, `{"name":"v1_health","kind":"strategy","version":"1"}`, 3*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	defer v1.Close()
	_ = v1.Call(t.Context(), "init.echo", nil, nil)
	if _, checked := v1.CheckHealth(t.Context()); checked {
		t.Fatal("health.check sent to a v1 plugin")
	}
}

// ---- market_source ----

func TestMarketSourceAdapter(t *testing.T) {
	p := loadV2(t, v2Manifest("v2_market", ""), nil)
	s := &marketSource{p: p}
	ctx := t.Context()
	meta, err := s.Meta(ctx, "US")
	if err != nil || meta.Timezone != "America/New_York" || meta.LotSize != 1 {
		t.Fatalf("meta %+v %v", meta, err)
	}
	if _, err := s.Meta(ctx, "HK"); err == nil {
		t.Fatal("market dropped during negotiation was accepted")
	}
	snap, err := s.Quotes(ctx, "US", []string{"AAPL", "QQQ", "AAPL"})
	if err != nil || len(snap.Items) != 2 || snap.PollHintSec != minPollHintSec || snap.Items[0].High != 100 || snap.Items[0].Low != 98 {
		t.Fatalf("quotes %+v %v", snap, err)
	}
	if _, err := s.Quotes(ctx, "US", []string{"A", "B", "C", "D"}); err == nil || !strings.Contains(err.Error(), "maxBatch") {
		t.Fatalf("maxBatch not enforced: %v", err)
	}
	bars, err := s.DailyBars(ctx, "US", "AAPL", "2026-01-01", "2026-12-31", "")
	if err != nil || len(bars) != 2 || bars[0].Date != "2026-12-15" || bars[1].High != 10.5 || bars[1].Low != 10 {
		t.Fatalf("daily %+v %v", bars, err)
	}
	ib, err := s.IntradayBars(ctx, "US", "AAPL", "1m", 1797431400000, 1797454800000)
	if err != nil || len(ib) != 2 || ib[0].T > ib[1].T {
		t.Fatalf("intraday %+v %v", ib, err)
	}
	days, err := s.Calendar(ctx, "US", "2026-11-01", "2026-11-30")
	if err != nil || len(days) != 2 || days[0].Date != "2026-11-26" || days[1].EarlyClose != "13:00" {
		t.Fatalf("calendar %+v %v", days, err)
	}
	all, err := ds.ListAllSecurities(ctx, s, "US")
	if err != nil || len(all) != 2 || all[1].Type != ds.SecurityOther || all[1].Currency != "" {
		t.Fatalf("securities %+v %v", all, err)
	}
	found, err := s.SearchSecurities(ctx, "US", "苹果", 5)
	if err != nil || len(found) != 1 {
		t.Fatalf("search %+v %v", found, err)
	}
	acts, err := s.Actions(ctx, "US", "AAPL", "2026-01-01")
	if err != nil || len(acts) != 1 || acts[0].CashDiv != 0.26 {
		t.Fatalf("actions %+v %v", acts, err)
	}
	fund, err := s.Fundamentals(ctx, "US", []string{"AAPL"})
	if err != nil || len(fund) != 1 || fund[0].PB != nil || fund[0].AsOf != "" || *fund[0].PeTTM != 39.2 {
		t.Fatalf("fundamentals %+v %v", fund, err)
	}

	// 没声明的能力不调用。
	limited := loadV2(t, v2Manifest("v2_market_caps", ""), map[string]string{"caps": "meta"})
	ls := &marketSource{p: limited}
	if _, err := ls.Meta(ctx, "US"); err != nil {
		t.Fatal(err)
	}
	before := pluginCalls(t, limited)
	if _, err := ls.Quotes(ctx, "US", []string{"AAPL"}); !errors.Is(err, ds.ErrNotSupported) {
		t.Fatalf("undeclared capability: %v", err)
	}
	if pluginCalls(t, limited) != before {
		t.Fatal("undeclared capability reached the plugin")
	}
	for mode, method := range map[string]string{"extra": "quotes", "dupbars": "daily", "negprice": "daily"} {
		bad := &marketSource{p: loadV2(t, v2Manifest("v2_market_"+mode, ""), map[string]string{"mode": mode})}
		var err error
		if method == "quotes" {
			_, err = bad.Quotes(ctx, "US", []string{"AAPL"})
		} else {
			_, err = bad.DailyBars(ctx, "US", "AAPL", "2026-01-01", "2026-12-31", "none")
		}
		if err == nil || !strings.Contains(err.Error(), "不合法") {
			t.Errorf("mode %s accepted: %v", mode, err)
		}
	}
}

// ---- dataset_source ----

func TestDatasetSourceAdapter(t *testing.T) {
	manifest := `{"name":"v2_dataset","kind":"dataset_source","version":"0.1.0","protocolVersion":2,"markets":["CN"]}`
	p := loadV2(t, manifest, nil)
	src := &datasetSource{p: p}
	list, err := src.Datasets(t.Context())
	if err != nil || len(list) != 2 || list[0].ID != "cn.limit_up_pool" || list[1].History != ds.DatasetHistoryNone {
		t.Fatalf("list %+v %v", list, err)
	}
	if _, err := src.Fetch(t.Context(), ds.DatasetRequest{Dataset: "xx.made_up_table"}); err == nil || !strings.Contains(err.Error(), "宿主没有定义") {
		t.Fatalf("unknown dataset: %v", err)
	}
	page, err := src.Fetch(t.Context(), ds.DatasetRequest{Dataset: "cn.limit_up_pool", Date: "2026-12-17"})
	if err != nil || len(page.Rows) != 1 || page.NextCursor != "2" || page.AsOf != 1797500000000 {
		t.Fatalf("fetch %+v %v", page, err)
	}
	row := page.Rows[0]
	if _, has := row["evil"]; has || row["code"] != "600519" || row["boardCount"] != int64(2) {
		t.Fatalf("row not cleaned: %v", row)
	}
	bad := &datasetSource{p: loadV2(t, strings.Replace(manifest, "v2_dataset", "v2_dataset_bad", 1), map[string]string{"mode": "badrows"})}
	if _, err := bad.Fetch(t.Context(), ds.DatasetRequest{Dataset: "cn.limit_up_pool"}); err == nil || !strings.Contains(err.Error(), "6 位数字") {
		t.Fatalf("bad rows accepted: %v", err)
	}
}

// ---- news_source ----

func TestNewsSourceAdapter(t *testing.T) {
	fakeClock(t)
	manifest := `{"name":"v2_news","kind":"news_source","version":"0.1.0"}`
	p, err := Install(v2Spec(t, manifest))
	if err != nil {
		t.Fatal(err)
	}
	defer Uninstall(p.Manifest().ID())
	src, err := ds.BuildNews("v2_news", ds.Env{})
	if err != nil {
		t.Fatal(err)
	}
	items, next, err := src.Fetch(t.Context(), "")
	if err != nil || next != "c2" || len(items) != 2 {
		t.Fatalf("news %+v next=%q err=%v", items, next, err)
	}
	first := items[0]
	if first.Source != "v2_news" || first.ID != "v2_news:n1" || first.URL != "" || first.TS != 1797500000000 || first.Importance != 5 ||
		first.Category != "" || strings.ContainsRune(first.Title, '\a') || !slices.Equal(first.Codes, []string{"600519"}) {
		t.Fatalf("news item not sanitized: %+v", first)
	}
	if items[1].URL != "https://example.com/a" {
		t.Fatalf("https url dropped: %+v", items[1])
	}
	if _, err := cleanNews("x", make([]newsWire, maxNewsItems+1), time.Now()); err == nil {
		t.Fatal("news item cap not enforced")
	}
}

// 改配置（如填了 Key）后重新握手：能力按新的协商结果判断，状态文字里抹掉密钥。
// Z1：填了 Key（改配置）之后，上一次的健康检查结果（例如 not_configured）不能留着，
// 否则插件页一直写“待填写设置”、数据健康页一直不显示这一行，要等下一次检查。
func TestV2SetConfigClearsLastHealth(t *testing.T) {
	fakeClock(t)
	p := loadV2(t, v2Manifest(fmt.Sprintf("v2_cfghealth_%d", time.Now().UnixNano()%100000), ""), nil)
	if err := p.Call(t.Context(), "ok", nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, checked := p.CheckHealth(t.Context()); !checked || p.Status().Health == nil {
		t.Fatal("health not recorded")
	}
	p.SetConfig(map[string]string{"mode": "y"})
	if h := p.Status().Health; h != nil {
		t.Fatalf("stale health kept after reconfigure: %+v", *h)
	}
}

func TestV2SetConfigRenegotiatesAndScrubsSecrets(t *testing.T) {
	manifest := `{"name":"v2_reneg","kind":"market_source","version":"0.1.0","protocolVersion":2,"markets":["US"],
		"config":[{"key":"api_key","label":"Key","secret":true},{"key":"caps"}]}`
	p := loadV2(t, manifest, map[string]string{"caps": "meta"})
	s := &marketSource{p: p}
	if _, err := s.Quotes(t.Context(), "US", []string{"AAPL"}); !errors.Is(err, ds.ErrNotSupported) {
		t.Fatalf("meta-only plugin: %v", err)
	}
	const key = "sk-test-0123456789"
	p.SetConfig(map[string]string{"api_key": key, "caps": "meta,quotes"})
	if _, err := s.Quotes(t.Context(), "US", []string{"AAPL"}); err != nil {
		t.Fatalf("capability added after reconfigure not used: %v", err)
	}
	// 插件把 Key 写进了错误说明：插件页状态里要抹掉。
	_ = p.Call(t.Context(), "fail", map[string]any{"code": CodeRateLimited, "upstream": "api?token=" + key}, nil)
	p.logStderr("debug key=" + key)
	st := p.Status()
	if strings.Contains(st.CooldownReason, key) || strings.Contains(strings.Join(st.Stderr, "\n"), key) || st.CooldownReason == "" {
		t.Fatalf("secret leaked in status: %q %v", st.CooldownReason, st.Stderr)
	}
	// 插件返回的错误文字（会进同步状态、交叉核对结果、宿主日志和接口响应）同样抹掉。
	p.SetConfig(map[string]string{"api_key": key, "caps": "meta,quotes"})
	err := p.Call(t.Context(), "fail", map[string]any{"code": -32000, "message": "上游拒绝 key=" + key}, nil)
	if err == nil || strings.Contains(err.Error(), key) || !strings.Contains(err.Error(), "上游拒绝") {
		t.Fatalf("secret leaked in rpc error: %v", err)
	}
}

func TestBrokerPlaceIsNotRetried(t *testing.T) {
	saved := upstreamBackoff
	upstreamBackoff = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}
	defer func() { upstreamBackoff = saved }()
	p := loadV2(t, `{"name":"v2_broker","kind":"broker","version":"0.1.0","protocolVersion":2}`, nil)
	if err := p.Call(t.Context(), "broker.place", map[string]any{}, nil); !errors.Is(err, ErrUpstreamDown) {
		t.Fatalf("want upstream down, got %v", err)
	}
	if n := pluginCalls(t, p); n != 1 {
		t.Fatalf("broker.place was retried: plugin saw %d attempts", n)
	}
}

func TestUSIntradayLocalRetrySeconds(t *testing.T) {
	for _, tc := range []struct{ code, seconds, want int }{
		{-32000, 3, 3}, {-32000, 13, 10}, {-32000, -1, 0}, {-32000, 0, 0},
		{CodeRateLimited, 45, 0}, {CodeUpstreamDown, 3, 0}, {CodeUnauthorized, 1, 0},
	} {
		err := unwrapRPC(&rpcError{Code: tc.code, Data: json.RawMessage(fmt.Sprintf(`{"retryAfterSec":%d}`, tc.seconds))})
		if got := LocalRetrySeconds(err); got != tc.want {
			t.Fatalf("%+v: got %d", tc, got)
		}
		if tc.code == CodeRateLimited && RetryAfter(err) != 45*time.Second {
			t.Fatal("上游冷却时间不能缩短")
		}
	}
}
