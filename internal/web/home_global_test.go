package web

import (
	"context"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"market-thermometer/internal/config"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

// fakeGlobalUS：按代码给报价的假美股插件；代码不在表里就不返回；err 非空时报价失败。
type fakeGlobalUS struct {
	webFakeUS
	quotes map[string]ds.Quote
	err    error
}

func (f fakeGlobalUS) Quotes(_ context.Context, _ string, symbols []string) (ds.QuoteSnapshot, error) {
	if f.err != nil {
		return ds.QuoteSnapshot{}, f.err
	}
	var items []ds.Quote
	for _, s := range symbols {
		if q, ok := f.quotes[s]; ok {
			q.Symbol = s
			items = append(items, q)
		}
	}
	return ds.QuoteSnapshot{Items: items}, nil
}

func mountGlobalUS(t *testing.T, f fakeGlobalUS) {
	t.Helper()
	ds.UpsertMarket(f.Name(), func(ds.Env) (ds.MarketSource, error) { return f, nil })
	t.Cleanup(func() { ds.UnregisterMarket(f.Name()) })
}

type globalFixture struct {
	t   *testing.T
	srv *Server
	h   http.Handler
	st  *store.Store
	now time.Time
}

func newGlobalFixture(t *testing.T, now time.Time) *globalFixture {
	t.Helper()
	srv, h, st := newTestServerWithStore(t)
	srv.now = func() time.Time { return now }
	return &globalFixture{t: t, srv: srv, h: h, st: st, now: now}
}

func (f *globalFixture) watch(code, name, typ string) {
	f.t.Helper()
	if _, err := f.st.UpsertIntlSecurities(f.t.Context(), []store.IntlSecurity{{Market: job.USMarketID, Symbol: code, NameCN: name, Type: typ}}, f.now); err != nil {
		f.t.Fatal(err)
	}
	if err := f.st.WatchStock(f.t.Context(), store.SecUS, code, f.now); err != nil {
		f.t.Fatal(err)
	}
}

// earnings 写一次财报；date 为空时只写同步状态。
func (f *globalFixture) earnings(code, date, timing string, est *bool, status string) {
	f.t.Helper()
	if date != "" {
		if _, err := f.st.ReplaceIntlEarnings(f.t.Context(), job.USMarketID, code, market.USMeta.LocalDate(f.now),
			[]ds.MarketEvent{{Symbol: code, Type: "earnings", Date: date, Timing: timing, Estimated: est, Source: "yahoo"}}, f.now); err != nil {
			f.t.Fatal(err)
		}
	}
	if err := f.st.SetIntlFetchState(f.t.Context(), job.USMarketID, code, store.IntlDatasetEvents, status, "", "", f.now); err != nil {
		f.t.Fatal(err)
	}
}

func (f *globalFixture) trigger(kind, code, name string, from, to float64, at time.Time) {
	f.t.Helper()
	a, err := f.st.SavePriceAlert(f.t.Context(), store.PriceAlert{Kind: kind, Code: code, Name: name, Metric: "price", Op: "gte", Threshold: 130, CooldownMin: 60, Enabled: true}, at)
	if err != nil {
		f.t.Fatal(err)
	}
	extra := store.AlertObserveExtra{}
	if kind == store.SecUS {
		extra = store.AlertObserveExtra{PricePrefix: "$", Note: "美东 10:31 · 北京 23:31"}
	}
	for i, v := range []float64{from, to} {
		if _, err := f.st.ObservePriceAlertWith(f.t.Context(), a, v, at.Add(time.Duration(i-2)*time.Second), at, extra); err != nil {
			f.t.Fatal(err)
		}
	}
}

func (f *globalFixture) get() map[string]any {
	f.t.Helper()
	return getJSON(f.t, f.h, testAdminCookies(f.t, f.h), "/api/home/global").(map[string]any)
}

func globalTexts(row map[string]any) string {
	var out []string
	for _, r := range listAt("reasons")(row) {
		out = append(out, r["text"].(string))
	}
	return strings.Join(out, " | ")
}

func globalCodes(rows []map[string]any) string {
	var out []string
	for _, r := range rows {
		out = append(out, r["code"].(string))
	}
	return strings.Join(out, " ")
}

// 没装插件、没配加密：两个数组都是空的（不是 null），没有别的字段；未登录 401。
func TestHomeGlobalEmpty(t *testing.T) {
	f := newGlobalFixture(t, time.Date(2026, 12, 22, 9, 0, 0, 0, ds.Shanghai))
	if err := f.st.WatchStock(t.Context(), store.SecUS, "AAPL", f.now); err != nil { // 卸载插件后库里还留着自选
		t.Fatal(err)
	}
	w := do(f.h, http.MethodGet, "/api/home/global", "", testAdminCookies(t, f.h), "")
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != `{"asOf":"2026-12-22T09:00:00+08:00","us":[],"crypto":[]}` {
		t.Fatalf("应为空：%d %s", w.Code, w.Body)
	}
	if code := do(f.h, http.MethodGet, "/api/home/global", "", nil, "").Code; code != http.StatusUnauthorized {
		t.Fatalf("未登录应 401：%d", code)
	}
}

// 北京早上（美东 12-21 收盘后）：各条件、原因顺序、日期写法、行的先后。
func TestHomeGlobalUSMorning(t *testing.T) {
	now := time.Date(2026, 12, 22, 9, 0, 0, 0, ds.Shanghai) // 美东 12-21 20:00
	f := newGlobalFixture(t, now)
	closeTS := time.Date(2026, 12, 21, 20, 59, 0, 0, time.UTC).UnixMilli() // 美东 12-21 15:59
	q := func(price, prev float64) ds.Quote {
		return ds.Quote{Price: price, PrevClose: prev, TS: closeTS, Session: "closed", Source: "tencent"}
	}
	mountGlobalUS(t, fakeGlobalUS{quotes: map[string]ds.Quote{
		"AAPL": q(202, 200), "TSLA": q(93.8, 100), "NVDA": q(106.21, 100), "MSFT": q(105, 100), "PAYX": q(101, 100), "SPX": q(6400, 6000), "AMZN": q(99, 100), "GOOGL": q(100, 100),
	}})
	f.watch("AAPL", "苹果", "stock")
	f.watch("TSLA", "特斯拉", "stock")
	f.watch("NVDA", "英伟达", "stock")
	f.watch("MSFT", "微软", "stock")
	f.watch("PAYX", "沛齐", "stock")
	f.watch("SPX", "标普500", "index")
	f.watch("AMZN", "亚马逊", "stock")
	f.watch("GOOGL", "谷歌-A", "stock")
	yes, no := true, false
	f.earnings("AAPL", "2026-12-28", "amc", &yes, store.IntlFetchOK) // 正好 7 天
	f.earnings("PAYX", "2026-12-22", "bmo", &no, store.IntlFetchOK)
	f.earnings("AMZN", "2026-12-29", "amc", &no, store.IntlFetchOK) // 8 天：不算
	f.earnings("NVDA", "2026-12-24", "", nil, store.IntlFetchOK)
	f.trigger("us", "TSLA", "特斯拉", 120, 131.2, time.Date(2026, 12, 21, 23, 31, 0, 0, ds.Shanghai))
	f.trigger("us", "GOOGL", "谷歌-A", 120, 131.2, now.Add(-25*time.Hour)) // 超过 24 小时

	resp := f.get()
	rows := listAt("us")(resp)
	if got := globalCodes(rows); got != "TSLA PAYX NVDA AAPL SPX" {
		t.Fatalf("行的先后：%s", got)
	}
	want := map[string]string{
		"TSLA": "告警 北京 12-21 23:31 · 价格 $131.20（阈值 $130） | 隔夜 −6.2%（美东 12-21）",
		"PAYX": "美东 12-22 盘前财报",
		"NVDA": "美东 12-24 财报（时点未定） · 日期待确认 | 隔夜 +6.2%（美东 12-21）",
		"AAPL": "美东 12-28 盘后财报 · 预估",
		"SPX":  "隔夜 +6.7%（美东 12-21）",
	}
	for _, r := range rows {
		code := r["code"].(string)
		if got := globalTexts(r); got != want[code] {
			t.Errorf("%s：%s\n应为 %s", code, got, want[code])
		}
		if r["priceLabel"] != "美东 12-21 收盘" || r["price"] == nil || r["name"] == "" {
			t.Errorf("%s 价格与口径：%v", code, r)
		}
	}
	if len(listAt("crypto")(resp)) != 0 {
		t.Fatalf("不该有加密：%v", resp)
	}
	wantNum(t, "TSLA pct 是百分数", rows[0]["pct"], -6.2)
	if d := listAt("reasons")(rows[3])[0]["detail"].(string); d != "7 天后 · 北京 12-29 清晨 · Yahoo 12-22 取" {
		t.Fatalf("悬停写北京时间：%s", d)
	}
}

// 报价取不到：用本地日线的最后两根；日线也没有时只留原因、不给价格字段。
func TestHomeGlobalUSQuoteFallback(t *testing.T) {
	f := newGlobalFixture(t, time.Date(2026, 12, 22, 9, 0, 0, 0, ds.Shanghai))
	mountGlobalUS(t, fakeGlobalUS{err: context.DeadlineExceeded})
	f.watch("TSLA", "特斯拉", "stock")
	f.watch("AAPL", "苹果", "stock")
	if _, err := f.st.UpsertIntlBars(t.Context(), job.USMarketID, "TSLA", "t", []store.IntlBar{{Date: "2026-12-18", Close: 100}, {Date: "2026-12-21", Close: 90}}); err != nil {
		t.Fatal(err)
	}
	f.earnings("AAPL", "2026-12-23", "amc", nil, store.IntlFetchOK)
	rows := listAt("us")(f.get())
	if globalCodes(rows) != "AAPL TSLA" || globalTexts(rows[1]) != "隔夜 −10.0%（美东 12-21）" {
		t.Fatalf("应回落到本地日线：%v", rows)
	}
	for _, k := range []string{"price", "pct", "priceLabel"} {
		if _, ok := rows[0][k]; ok {
			t.Fatalf("拿不到价格时不给 %s：%v", k, rows[0])
		}
	}
}

// 盘中：写现价和“盘中”；昨天那一场的大跌写“上个交易日”。周末看周五那一场也不写“隔夜”。
func TestHomeGlobalUSSessionAndWeekend(t *testing.T) {
	now := time.Date(2026, 12, 22, 23, 31, 0, 0, ds.Shanghai) // 美东 12-22 10:31
	f := newGlobalFixture(t, now)
	live := func(price, prev float64) ds.Quote {
		return ds.Quote{Price: price, PrevClose: prev, TS: now.UnixMilli(), Session: "regular", Delayed: true, DelaySec: 900}
	}
	mountGlobalUS(t, fakeGlobalUS{quotes: map[string]ds.Quote{"NVDA": live(92, 100), "TSLA": live(91, 90)}})
	f.watch("NVDA", "英伟达", "stock")
	f.watch("TSLA", "特斯拉", "stock")
	if _, err := f.st.UpsertIntlBars(t.Context(), job.USMarketID, "TSLA", "t", []store.IntlBar{{Date: "2026-12-18", Close: 100}, {Date: "2026-12-21", Close: 90}}); err != nil {
		t.Fatal(err)
	}
	rows := listAt("us")(f.get())
	if globalCodes(rows) != "NVDA TSLA" || globalTexts(rows[0]) != "盘中 −8.0%（美东 12-22）" || globalTexts(rows[1]) != "上个交易日 −10.0%（美东 12-21）" {
		t.Fatalf("盘中：%v", rows)
	}
	if rows[1]["priceLabel"] != "盘中" || rows[1]["priceTip"] != "美东 12-22 10:31 · 北京 23:31，行情延迟约 15 分钟" {
		t.Fatalf("盘中价格的说法：%v", rows[1])
	}
	wantNum(t, "TSLA 现价", rows[1]["price"], 91)

	f = newGlobalFixture(t, time.Date(2026, 12, 20, 20, 0, 0, 0, ds.Shanghai)) // 周日
	mountGlobalUS(t, fakeGlobalUS{err: context.DeadlineExceeded})
	f.watch("TSLA", "特斯拉", "stock")
	if _, err := f.st.UpsertIntlBars(t.Context(), job.USMarketID, "TSLA", "t", []store.IntlBar{{Date: "2026-12-17", Close: 100}, {Date: "2026-12-18", Close: 90}}); err != nil {
		t.Fatal(err)
	}
	if rows := listAt("us")(f.get()); len(rows) != 1 || globalTexts(rows[0]) != "上个交易日 −10.0%（美东 12-18）" {
		t.Fatalf("周末：%v", rows)
	}
}

// 财报日取不到：有上次取到的日期就照写并注明；没有日期的首页不写，一直取不到时由数据健康报（us_earnings_health_test.go）。
func TestHomeGlobalEarningsFailed(t *testing.T) {
	f := newGlobalFixture(t, time.Date(2026, 12, 22, 9, 0, 0, 0, ds.Shanghai))
	mountGlobalUS(t, fakeGlobalUS{err: context.DeadlineExceeded})
	yes := true
	f.watch("AAPL", "苹果", "stock")
	f.earnings("AAPL", "2026-12-24", "amc", &yes, store.IntlFetchFailed)
	f.watch("MSFT", "微软", "stock")
	f.earnings("MSFT", "2027-01-28", "amc", &yes, store.IntlFetchFailed) // 上次取到的日期还远：不算取不到
	f.watch("QQQ", "纳指100ETF", "etf")
	f.earnings("QQQ", "", "", nil, store.IntlFetchNone)
	f.watch("NIO", "蔚来", "adr") // 预估区间已经开始
	if _, err := f.st.ReplaceIntlEarnings(t.Context(), job.USMarketID, "NIO", "2026-12-21",
		[]ds.MarketEvent{{Symbol: "NIO", Type: "earnings", Date: "2026-12-20", DateEnd: "2026-12-26", Estimated: &yes, Source: "yahoo"}}, f.now); err != nil {
		t.Fatal(err)
	}
	f.earnings("NIO", "", "", nil, store.IntlFetchOK)
	resp := f.get()
	rows := listAt("us")(resp)
	if len(rows) != 2 || rows[0]["code"] != "NIO" || globalTexts(rows[0]) != "美东 12-20 至 12-26 财报 · 预估" {
		t.Fatalf("预估区间内：%v", rows)
	}
	rows = rows[1:]
	if globalCodes(rows) != "AAPL" || globalTexts(rows[0]) != "美东 12-24 盘后财报 · 预估（上次取到）" {
		t.Fatalf("有上次的日期：%v", resp)
	}
	for _, c := range [][2]string{{"TSLA", "特斯拉"}, {"NVDA", "英伟达"}, {"AMZN", "亚马逊"}} {
		f.watch(c[0], c[1], "stock")
		f.earnings(c[0], "", "", nil, store.IntlFetchFailed)
	}
	if resp := f.get(); globalCodes(listAt("us")(resp)) != "NIO AAPL" || len(resp) != 3 {
		t.Fatalf("没有日期的不列，也没有说明字段：%v", resp)
	}
}

func globalCryptoFixture(t *testing.T, now time.Time) *globalFixture {
	t.Helper()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "g.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	hub, err := ds.NewHub(ds.Env{}, []string{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	hash, _ := bcrypt.GenerateFromPassword([]byte("correct-horse"), bcrypt.MinCost)
	syncer := job.NewCryptoSyncer(st, []ds.KlineSource{perpTestSpotSource{}}, []string{"BTCUSDT", "ETHUSDT", "SOLUSDT", "DOGEUSDT"}, map[string]int{"1h": 7}, 0)
	perp := enabledPerpCfg()
	perp.Symbols = []string{"BTCUSDT", "ETHUSDT", "SOLUSDT"}
	perp.Venues = []string{"okx", "binance"}
	syncer.ReconfigurePerp(perp, nil)
	srv := New(Options{PasswordHash: string(hash), Crypto: syncer}, st, hub, job.NewRunner(st, hub, market.CN, time.Now()))
	srv.now = func() time.Time { return now }
	return &globalFixture{t: t, srv: srv, h: srv.Handler(), st: st, now: now}
}

// spot 写两根现货 1 小时线：24 小时前收 100，最后一根收 last；最后一根在 now 之前 age 收盘。
func (f *globalFixture) spot(sym string, last float64, age time.Duration) {
	f.t.Helper()
	hour := time.Hour.Milliseconds()
	end := f.now.Add(-age).UnixMilli() - hour
	if err := f.st.SaveKlinesMarket(f.t.Context(), "okx", "spot", sym, "1h", []ds.Kline{{T: end - 24*hour, Close: 100}, {T: end, Close: last}}); err != nil {
		f.t.Fatal(err)
	}
}

// 加密：过热、冰点、24 小时大涨跌、告警（含复合告警）；没有情况的不出现；涨跌正好 8% 不算。
func TestHomeGlobalCrypto(t *testing.T) {
	now := time.Date(2026, 12, 22, 8, 0, 0, 0, time.UTC)
	f := globalCryptoFixture(t, now)
	ctx := t.Context()
	hour := time.Hour.Milliseconds()
	n := now.UnixMilli()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	// BTC 过热（OKX）：年化 0.0004×3×365 ≈ 44%，持仓量 +20%，基差走阔
	check(f.st.SaveFundingRates(ctx, "okx", "BTCUSDT", []ds.FundingRate{{T: n - 8*hour, Rate: 0.0004}, {T: n, Rate: 0.0004}}))
	check(f.st.SaveOpenInterest(ctx, "okx", "BTCUSDT", "1H", []ds.OpenInterest{{T: n - 25*hour, OIUSD: 100}, {T: n - hour, OIUSD: 120}}))
	check(f.st.SaveKlinesMarket(ctx, "okx", "perp", "BTCUSDT", "1h", []ds.Kline{{T: n - 25*hour, Close: 100.05}, {T: n - hour, Close: 102}}))
	f.spot("BTCUSDT", 101, 0)
	// ETH 冰点（币安）
	check(f.st.SaveFundingRates(ctx, "binance", "ETHUSDT", []ds.FundingRate{{T: n - 8*hour, Rate: -0.0005}, {T: n, Rate: -0.0005}}))
	f.spot("ETHUSDT", 90, 0)
	f.spot("SOLUSDT", 108, 0)  // 正好 8%，也没有资金费率（insufficient 不算冰点）
	f.spot("DOGEUSDT", 109, 0) // 没开永续，涨 9%
	rows := listAt("crypto")(f.get())
	if globalCodes(rows) != "ETHUSDT BTCUSDT DOGEUSDT" {
		t.Fatalf("行：%v", rows)
	}
	want := []string{"冰点 · 单期资金费率 -0.0500% | 24 小时 −10.0%", "杠杆过热 · 资金费率年化 44%", "24 小时 +9.0%"}
	for i, r := range rows {
		if got := globalTexts(r); got != want[i] {
			t.Errorf("%v：%s\n应为 %s", r["code"], got, want[i])
		}
		if r["priceLabel"] != "24 小时" || r["price"] == nil {
			t.Errorf("价格：%v", r)
		}
	}
	if rows[0]["venue"] != "binance" || rows[1]["venue"] != "okx" || rows[2]["venue"] != nil {
		t.Fatalf("交易所：%v", rows)
	}
	if d := listAt("reasons")(rows[1])[0]["detail"].(string); !strings.HasPrefix(d, "OKX：资金费率年化 44%；持仓量 24 小时增长 20.0%") || !strings.HasSuffix(d, "数据到北京 12-22 16:00") {
		t.Fatalf("悬停：%s", d)
	}

	// 告警排最前；复合告警算到条件里的交易对上
	f.trigger("crypto", "DOGEUSDT", "DOGEUSDT", 120, 131, now.Add(-time.Hour))
	rule, err := f.st.SaveCompositeAlert(ctx, store.CompositeAlert{Name: "SOL 过热", Logic: "and", CooldownMin: 60, Enabled: true, EnabledSet: true,
		Conditions: []store.AlertCondition{{Kind: "crypto", Code: "SOLUSDT", Metric: "price", Op: "gte", Threshold: 1}, {Kind: "crypto", Code: "SOLUSDT", Metric: "change_pct", Op: "gte", Threshold: 1}}}, now)
	check(err)
	_, err = f.st.RecordCompositeAlert(ctx, rule, now.Add(-2*time.Hour))
	check(err)
	rows = listAt("crypto")(f.get())
	if listAt("reasons")(rows[0])[0]["market"] != "spot" || listAt("reasons")(rows[1])[0]["market"] != nil {
		t.Fatalf("仅普通加密告警标注现货：%v", rows)
	}
	if listAt("reasons")(rows[2])[0]["venue"] != "binance" || listAt("reasons")(rows[3])[0]["venue"] != "okx" {
		t.Fatalf("合约信号应有各自的交易所：%v", rows)
	}
	if globalCodes(rows) != "DOGEUSDT SOLUSDT ETHUSDT BTCUSDT" || globalTexts(rows[0]) != "告警 现货 15:00 · 价格 131（阈值 130） | 24 小时 +9.0%" || globalTexts(rows[1]) != "告警 14:00 · SOL 过热" {
		t.Fatalf("告警：%v", rows)
	}

	// 同步停了：信号不算亮着，价格和 24 小时涨跌也不给
	f.srv.now = func() time.Time { return now.Add(20 * time.Hour) }
	for _, r := range listAt("crypto")(f.get()) {
		if r["price"] != nil || !strings.HasPrefix(globalTexts(r), "告警") || strings.Contains(globalTexts(r), "|") {
			t.Fatalf("过期数据不该算有情况：%v", r)
		}
	}
}

// 告警时间：美股行标“北京”（旁边写着美东日期），今天触发的只写钟点也要标；加密行不标。复合告警也一样。
func TestHomeGlobalAlertTimezone(t *testing.T) {
	now := time.Date(2026, 12, 22, 9, 0, 0, 0, ds.Shanghai)
	at := func(ts time.Time) store.PriceAlertLog {
		return store.PriceAlertLog{Code: "NVDA", Name: "英伟达", Message: "NVDA 英伟达，价格 $131.20（阈值 $130） · 美东 10:56 · 北京 23:56", TriggeredAt: ts.UnixMilli()}
	}
	last, today := time.Date(2026, 12, 21, 23, 56, 0, 0, ds.Shanghai), time.Date(2026, 12, 22, 1, 5, 0, 0, ds.Shanghai)
	for _, c := range []struct {
		ts    time.Time
		zoned bool
		want  string
	}{
		{last, true, "告警 北京 12-21 23:56 · 价格 $131.20（阈值 $130）"},
		{today, true, "告警 北京 01:05 · 价格 $131.20（阈值 $130）"},
		{last, false, "告警 12-21 23:56 · 价格 $131.20（阈值 $130）"},
	} {
		if got := homeGlobalAlertReason(at(c.ts), now, c.zoned).Text; got != c.want {
			t.Errorf("得到 %s\n应为 %s", got, c.want)
		}
	}

	f := newGlobalFixture(t, now)
	rule, err := f.st.SaveCompositeAlert(t.Context(), store.CompositeAlert{Name: "混合", Logic: "and", CooldownMin: 60, Enabled: true, EnabledSet: true,
		Conditions: []store.AlertCondition{{Kind: "crypto", Code: "BTCUSDT", Metric: "price", Op: "gte", Threshold: 1}, {Kind: "crypto", Code: "ETHUSDT", Metric: "price", Op: "gte", Threshold: 1}}}, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.RecordCompositeAlert(t.Context(), rule, today); err != nil {
		t.Fatal(err)
	}
	f.trigger("us", "NVDA", "英伟达", 120, 131.2, last)
	got := f.srv.homeGlobalAlerts(t.Context(), now)
	if got["us"]["NVDA"].Text != "告警 北京 12-21 23:56 · 价格 $131.20（阈值 $130）" || got["crypto"]["BTCUSDT"].Text != "告警 01:05 · 混合" {
		t.Fatalf("两类告警的时间写法：%+v", got)
	}
}

// 永续没开：不出过热、冰点；没有情况时数组为空。
func TestHomeGlobalCryptoPerpOff(t *testing.T) {
	now := time.Date(2026, 12, 22, 8, 0, 0, 0, time.UTC)
	f := globalCryptoFixture(t, now)
	f.srv.opt.Crypto.ReconfigurePerp(config.CryptoPerp{}, nil)
	if err := f.st.SaveFundingRates(t.Context(), "okx", "BTCUSDT", []ds.FundingRate{{T: now.UnixMilli() - 8*time.Hour.Milliseconds(), Rate: -0.001}, {T: now.UnixMilli(), Rate: -0.001}}); err != nil {
		t.Fatal(err)
	}
	f.spot("BTCUSDT", 101, 0)
	if resp := f.get(); len(listAt("crypto")(resp)) != 0 || len(listAt("us")(resp)) != 0 {
		t.Fatalf("应为空：%v", resp)
	}
}
