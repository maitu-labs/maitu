package web

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/store"
)

// v8-G2：美股估值快照接口（方案 4.5、Y1）。

// webFakeUSVal 在 webFakeUS 上加 fundamentals.snapshot：AAPL 四项都有（股息率已是百分数 0.33）；QQQ 只有市值；
// LOSS 是亏损股（PE 为负、腾讯对没有的股息率写 0）；SPX 什么都不给。
type webFakeUSVal struct {
	webFakeUS
	mu    *sync.Mutex
	calls *int
	fail  *bool
}

func (webFakeUSVal) Name() string { return "fake-us-val" }

func (f webFakeUSVal) Fundamentals(_ context.Context, _ string, symbols []string) ([]ds.MarketFundamental, error) {
	f.mu.Lock()
	*f.calls++
	fail := *f.fail
	f.mu.Unlock()
	if fail {
		return nil, errors.New("上游超时")
	}
	var out []ds.MarketFundamental
	for _, s := range symbols {
		switch s {
		case "AAPL":
			out = append(out, ds.MarketFundamental{Symbol: s, MarketCap: f64(3.9e12), PeTTM: f64(37.6), PB: f64(52.1), DividendYield: f64(0.33), AsOf: "2026-12-17"})
		case "QQQ":
			out = append(out, ds.MarketFundamental{Symbol: s, MarketCap: f64(3.1e11), PeTTM: f64(0), PB: nil, DividendYield: f64(0)})
		case "LOSS":
			out = append(out, ds.MarketFundamental{Symbol: s, MarketCap: f64(5e8), PeTTM: f64(-12.5), PB: f64(1.2), DividendYield: f64(0)})
		case "SPX":
			out = append(out, ds.MarketFundamental{Symbol: s})
		}
	}
	return out, nil
}

func TestSecurityUSValuation(t *testing.T) {
	_, h, st := newTestServerWithStore(t)
	cookies := testAdminCookies(t, h)
	get := func(code string) map[string]any {
		t.Helper()
		w := do(h, http.MethodGet, "/api/securities/us/"+code+"/valuation", "", cookies, "")
		if w.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", code, w.Code, w.Body)
		}
		return usDecode(t, w.Body.String())
	}
	// 没装插件：整条不出现
	if body := get("AAPL"); body["available"] != false || body["marketCap"] != nil {
		t.Fatalf("没装插件不应返回估值：%v", body)
	}

	var mu sync.Mutex
	calls, fail := 0, false
	f := webFakeUSVal{mu: &mu, calls: &calls, fail: &fail}
	ds.UpsertMarket(f.Name(), func(ds.Env) (ds.MarketSource, error) { return f, nil })
	t.Cleanup(func() { ds.UnregisterMarket(f.Name()) })
	if _, err := st.UpsertIntlSecurities(context.Background(), []store.IntlSecurity{{Market: job.USMarketID, Symbol: "NDX", Exchange: "INDEX", NameCN: "纳斯达克100", Type: "index"}}, time.Now()); err != nil {
		t.Fatal(err)
	}

	body := get("aapl")
	if body["available"] != true || body["marketCap"] != 3.9e12 || body["peTtm"] != 37.6 || body["pb"] != 52.1 || body["source"] != "tencent" || body["asOf"] != "2026-12-17" {
		t.Fatalf("AAPL 四项：%v", body)
	}
	if body["currency"] != "USD" {
		t.Fatalf("清单没同步时市值按美元：%v", body["currency"])
	}
	if body["dividendYieldPct"] != 0.33 {
		t.Fatalf("股息率插件给的已是百分数，不能再乘 100：%v", body["dividendYieldPct"])
	}
	// 10 分钟内同一只不再问插件
	get("AAPL")
	if calls != 1 {
		t.Fatalf("应命中缓存：插件被问了 %d 次", calls)
	}
	// QQQ 只给了市值：PE 为 0、股息率为 0 都当作没有，不出现 0
	body = get("QQQ")
	if body["available"] != true || body["marketCap"] != 3.1e11 || body["peTtm"] != nil || body["pb"] != nil || body["dividendYieldPct"] != nil {
		t.Fatalf("QQQ 只显示拿得到的项：%v", body)
	}
	// 亏损股：PE 不返回负数，标 loss
	body = get("LOSS")
	if body["peTtm"] != nil || body["loss"] != true || body["pb"] != 1.2 {
		t.Fatalf("亏损股：%v", body)
	}
	// 插件什么都没给（SPX）与清单里标了指数的（NDX，不问插件）：整条不出现
	if body = get("SPX"); body["available"] != false {
		t.Fatalf("SPX 不应有估值：%v", body)
	}
	before := calls
	if body = get("NDX"); body["available"] != false || calls != before {
		t.Fatalf("指数不应问插件：%v（调用 %d → %d）", body, before, calls)
	}
}

// 插件这次取不到：有上次的值就照常返回并标 stale；没有就整条不出现。插件卸载后缓存也不再返回。
func TestUSMarketValuationStaleAndUninstall(t *testing.T) {
	_, h, _ := newTestServerWithStore(t)
	cookies := testAdminCookies(t, h)
	var mu sync.Mutex
	calls, fail := 0, true
	f := webFakeUSVal{mu: &mu, calls: &calls, fail: &fail}
	ds.UpsertMarket(f.Name(), func(ds.Env) (ds.MarketSource, error) { return f, nil })
	w := do(h, http.MethodGet, "/api/securities/us/AAPL/valuation", "", cookies, "")
	if body := usDecode(t, w.Body.String()); body["available"] != false {
		t.Fatalf("取不到且没有上次的值：整条不出现：%v", body)
	}
	ds.UnregisterMarket(f.Name())
	w = do(h, http.MethodGet, "/api/securities/us/AAPL/valuation", "", cookies, "")
	if body := usDecode(t, w.Body.String()); body["available"] != false {
		t.Fatalf("卸载后不出现：%v", body)
	}
}
