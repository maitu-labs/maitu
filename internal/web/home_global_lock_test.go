package web

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/store"
)

// v8-G6：首页接入美股和加密之前先锁住 /api/home/my-day（方案 4.10、5.2）。
//
//   - 字段名：顶层、counts、行、原因、持仓合计各有哪些字段，和接入前一模一样；
//   - 数值：同一份 A 股数据，加进美股自选、美股财报、美股和加密的告警记录前后，除取数时间外逐字节相同。
func TestMyDayUnchangedByUSAndCrypto(t *testing.T) {
	f := newHoldingsFixture(t)
	ctx := t.Context()
	now := time.Now()
	f.srv.now = func() time.Time { return now }
	f.quotes["600000"] = LiveQuote{Price: 10.8, PreClose: 10.2, Open: 10.3, Volume: 1e5, Time: "2026-12-21 10:00:00", Date: "2026-12-21", Trading: true}
	f.quotes["510300"] = LiveQuote{Price: 4.1, PreClose: 4.05, Open: 4.06, Volume: 1e5, Time: "2026-12-21 10:00:00", Date: "2026-12-21", Trading: true}
	if err := f.st.WatchStock(ctx, store.SecStock, "600519", now); err != nil {
		t.Fatal(err)
	}
	trigger := func(kind, code, name string, from, to float64) {
		t.Helper()
		a, err := f.st.SavePriceAlert(ctx, store.PriceAlert{Kind: kind, Code: code, Name: name, Metric: "price", Op: "gte", Threshold: (from + to) / 2, CooldownMin: 60, Enabled: true}, now)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.st.ObservePriceAlert(ctx, a, from, now.Add(-2*time.Second), now); err != nil {
			t.Fatal(err)
		}
		if log, err := f.st.ObservePriceAlert(ctx, a, to, now.Add(-time.Second), now); err != nil || log == nil {
			t.Fatalf("告警没有触发：%v %v", log, err)
		}
	}
	trigger("stock", "600000", "浦发银行", 10, 11)

	read := func() (string, map[string]any) {
		t.Helper()
		resp := f.myDay(t)
		delete(resp, "asOf")
		raw, err := json.Marshal(resp)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw), resp
	}
	before, resp := read()

	keys := func(m map[string]any) string {
		var out []string
		for k := range m {
			out = append(out, k)
		}
		slices.Sort(out)
		return strings.Join(out, " ")
	}
	want := func(label string, m map[string]any, fields string) {
		t.Helper()
		if got := keys(m); got != fields {
			t.Errorf("%s 的字段变了：\n得到 %s\n应为 %s", label, got, fields)
		}
	}
	want("顶层", resp, "counts holdings rows sources")
	want("counts", resp["counts"].(map[string]any), "flagged hold mine watch")
	want("holdings", resp["holdings"].(map[string]any), "accounts available count dayPnL dayPnLPct equity stockWeight value")
	rows := mydayRowsByCode(resp)
	if len(rows) != 3 {
		t.Fatalf("应有 2 只持仓和 1 只自选：%v", rows)
	}
	want("持仓行", rows["600000"], "code dayPnL flagged group kind name pct preClose price qty quoteTime reasons sev summary value")
	want("自选行", rows["600519"], "code flagged group kind name pct preClose price reasons sev")
	reasons := listAt("reasons")(rows["600000"])
	if len(reasons) < 2 || reasons[0]["kind"] != "alert" {
		t.Fatalf("600000 应有告警和大涨两个原因：%v", reasons)
	}
	want("告警原因", reasons[0], "href kind sev text time tone")

	// 加进美股自选、财报、告警和加密告警
	for _, code := range []string{"AAPL", "NVDA"} {
		if err := f.st.WatchStock(ctx, store.SecUS, code, now); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.st.UpsertIntlSecurities(ctx, []store.IntlSecurity{{Market: job.USMarketID, Symbol: "AAPL", NameCN: "苹果", Type: "stock"}}, now); err != nil {
		t.Fatal(err)
	}
	day := now.AddDate(0, 0, 2).Format(time.DateOnly)
	if _, err := f.st.ReplaceIntlEarnings(ctx, job.USMarketID, "AAPL", now.AddDate(0, 0, -1).Format(time.DateOnly),
		[]ds.MarketEvent{{Symbol: "AAPL", Type: "earnings", Date: day, Timing: "amc", Source: "yahoo"}}, now); err != nil {
		t.Fatal(err)
	}
	trigger("us", "AAPL", "苹果", 200, 240)
	trigger("crypto", "BTCUSDT", "BTCUSDT", 90000, 99000)
	mountFakeUS(t, webFakeUS{})
	// loadMine 有 60 秒缓存：清掉，确认重新读自选后仍然没有美股
	f.srv.home.myday.mu.Lock()
	f.srv.home.myday.mine = nil
	f.srv.home.myday.mu.Unlock()

	after, _ := read()
	if after != before {
		t.Fatalf("加进美股、加密之后 my-day 变了：\n前 %s\n后 %s", before, after)
	}
	for _, s := range []string{"AAPL", "NVDA", "BTCUSDT", "苹果"} {
		if strings.Contains(after, s) {
			t.Fatalf("my-day 里出现了 %s：%s", s, after)
		}
	}
}
