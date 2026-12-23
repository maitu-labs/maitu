package job

// v8-G4：美股价格告警（方案 4.8、Y8）。时钟全部注入：告警引擎的 e.now 与美股服务的 u.now 各自设好，不依赖真实时段。

import (
	"context"
	"math"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

var usNY = func() *time.Location {
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		panic(err)
	}
	return loc
}()

func nyTime(y int, m time.Month, d, hh, mm int) time.Time {
	return time.Date(y, m, d, hh, mm, 0, 0, usNY)
}

func bjTime(y int, m time.Month, d, hh, mm int) time.Time {
	return time.Date(y, m, d, hh, mm, 0, 0, ds.Shanghai)
}

// 三个条件：常规时段内、报价 session=regular、报价时间不早于当天开盘。涨跌幅是百分数，不再乘 100。
func TestUSAlertSampleConditions(t *testing.T) {
	open := nyTime(2026, 12, 21, 9, 30)
	now := nyTime(2026, 12, 21, 10, 31)
	regular := USQuote{Symbol: "AAPL", Price: 210, PrevClose: 200, Change: 10, Pct: 5, TS: nyTime(2026, 12, 21, 10, 31).UnixMilli(), Session: "regular"}

	price, change, at, ok := usAlertSample(regular, now, open, true)
	if !ok || price != 210 || change == nil || *change != 5 || !at.Equal(nyTime(2026, 12, 21, 10, 31)) {
		t.Fatalf("regular sample = %v %v %v %v, want price 210 change 5 (percent, not 500)", price, change, at, ok)
	}

	// 盘前、盘后插件给的是上一次常规时段的收盘价（session=closed），不参与评估。
	closed := regular
	closed.Session = "closed"
	if _, _, _, ok := usAlertSample(closed, now, open, true); ok {
		t.Fatal("closed-session quote must not be sampled")
	}
	// 订阅时回放的上一帧：session 虽是 regular，时间却是昨天收盘前——早于今天开盘，不参与。
	yesterday := regular
	yesterday.TS = nyTime(2026, 12, 18, 15, 59).UnixMilli()
	if _, _, _, ok := usAlertSample(yesterday, now, open, true); ok {
		t.Fatal("quote older than today's open must not be sampled")
	}
	// 不在常规时段（盘前）：哪怕插件把它标成 regular 也不评估。
	if _, _, _, ok := usAlertSample(regular, nyTime(2026, 12, 21, 9, 20), time.Time{}, false); ok {
		t.Fatal("outside the regular session nothing is sampled")
	}
	// 延迟 15 分钟的报价照常判断（不按 2 分钟丢弃）。
	delayed := regular
	delayed.TS = nyTime(2026, 12, 21, 10, 16).UnixMilli()
	delayed.Delayed, delayed.DelaySec = true, 900
	if _, _, _, ok := usAlertSample(delayed, now, open, true); !ok {
		t.Fatal("delayed quote should still be evaluated")
	}
	// 时间戳比现在晚 1 分钟以上：丢弃。
	future := regular
	future.TS = now.Add(2 * time.Minute).UnixMilli()
	if _, _, _, ok := usAlertSample(future, now, open, true); ok {
		t.Fatal("future timestamp must be rejected")
	}
	// 昨收缺失：涨跌幅算不出（NaN，不是 0），价格照常参与。
	noPrev := regular
	noPrev.PrevClose, noPrev.Change, noPrev.Pct = 0, 0, 0
	if _, change, _, ok := usAlertSample(noPrev, now, open, true); !ok || change == nil || !math.IsNaN(*change) {
		t.Fatalf("missing prevClose should give NaN change, got %v %v", change, ok)
	}
	// 0 价或 NaN 价不参与。
	for _, p := range []float64{0, -1, math.NaN(), math.Inf(1)} {
		bad := regular
		bad.Price = p
		if _, _, _, ok := usAlertSample(bad, now, open, true); ok {
			t.Fatalf("price %v must be rejected", p)
		}
	}
}

// 时段只用 market.USMeta 与美股日历：夏令时两次切换前后、节假日、提前收盘（北京时间看）。
func TestUSRegularOpenAcrossDSTAndHolidays(t *testing.T) {
	u, _, _ := newUSTest(t, time.Now())
	ctx := t.Context()
	for _, tc := range []struct {
		name string
		at   time.Time
		open bool
	}{
		{"冬令时开盘 北京 22:30", bjTime(2026, 12, 21, 22, 30), true},
		{"冬令时开盘前一分钟", bjTime(2026, 12, 21, 22, 29), false},
		{"冬令时收盘前一分钟 北京 04:59", bjTime(2026, 12, 22, 4, 59), true},
		{"冬令时收盘 北京 05:00", bjTime(2026, 12, 22, 5, 0), false},
		// 2027-03-14（周日）美国进入夏令时：周五还是北京 22:30 开盘，周一起改为 21:30。
		{"夏令时切换前的周五 北京 21:30 未开盘", bjTime(2027, 3, 12, 21, 30), false},
		{"夏令时切换前的周五 北京 22:30 开盘", bjTime(2027, 3, 12, 22, 30), true},
		{"夏令时切换后的周一 北京 21:30 开盘", bjTime(2027, 3, 15, 21, 30), true},
		{"夏令时切换后的周一 北京 21:29 未开盘", bjTime(2027, 3, 15, 21, 29), false},
		{"夏令时收盘 北京 04:00", bjTime(2027, 3, 16, 4, 0), false},
		{"夏令时收盘前一分钟 北京 03:59", bjTime(2027, 3, 16, 3, 59), true},
		// 2026-11-01（周日）美国回到冬令时：周五北京 21:30 开盘，周一起改为 22:30。
		{"冬令时切换前的周五 北京 21:30 开盘", bjTime(2026, 10, 30, 21, 30), true},
		{"冬令时切换后的周一 北京 21:30 未开盘", bjTime(2026, 11, 2, 21, 30), false},
		{"冬令时切换后的周一 北京 22:30 开盘", bjTime(2026, 11, 2, 22, 30), true},
		{"圣诞节休市", bjTime(2026, 12, 25, 23, 0), false},
		{"周六", bjTime(2026, 12, 26, 23, 0), false},
		// 平安夜 13:00（美东）提前收盘：北京 12-25 01:59 还在，02:00 已收。
		{"平安夜提前收盘前", bjTime(2026, 12, 25, 1, 59), true},
		{"平安夜提前收盘后", bjTime(2026, 12, 25, 2, 0), false},
	} {
		open, ok := usRegularOpen(ctx, u, tc.at)
		if ok != tc.open {
			t.Errorf("%s: in session = %v, want %v", tc.name, ok, tc.open)
			continue
		}
		if ok && open.In(usNY).Format("15:04") != "09:30" {
			t.Errorf("%s: open = %s, want 09:30 美东", tc.name, open.In(usNY))
		}
	}
	if _, ok := usRegularOpen(ctx, nil, bjTime(2026, 12, 21, 23, 0)); ok {
		t.Fatal("nil USMarket must not report a session")
	}
}

// 美股规则订阅 us:quote:{代码}，不能落进 A 股的 quote:{kind}:{code}；只在美股常规时段、装了插件时订阅。
func TestUSAlertTopicsFollowUSSessionOnly(t *testing.T) {
	cnTrading := false
	u, _, _ := newUSTest(t, time.Now())
	hub := NewLiveQuoteHub(nil, nil, func() bool { return cnTrading })
	t.Cleanup(hub.Close)
	hub.SetUSMarket(u)
	now := bjTime(2026, 12, 21, 23, 31) // 美股常规时段，A 股休市
	engine := NewAlertEngine(nil, hub, nil, func() time.Time { return now })
	alerts := []store.PriceAlert{
		{ID: 1, Kind: "us", Code: "AAPL", Metric: "price", Op: "gte", Threshold: 230, Enabled: true},
		{ID: 2, Kind: "stock", Code: "600519", Metric: "price", Op: "gte", Threshold: 1500, Enabled: true},
	}
	configured := engine.alertTopics(alerts, nil)
	if _, ok := configured["us:quote:AAPL"]; !ok {
		t.Fatalf("US rule must subscribe us:quote:AAPL, got %v", keys(configured))
	}
	if _, ok := configured["quote:us:AAPL"]; ok {
		t.Fatal("US rule must not go to the A-share quote poller")
	}
	ctx := t.Context()
	active := engine.activeAlertTopics(ctx, configured)
	if _, ok := active["us:quote:AAPL"]; !ok {
		t.Fatalf("US topic should be active during the US session, got %v", keys(active))
	}
	if _, ok := active["quote:stock:600519"]; ok {
		t.Fatal("A-share topic must stay inactive outside A-share hours")
	}
	// A 股交易时段（北京白天）美股休市：只订阅 A 股主题。
	now, cnTrading = bjTime(2026, 12, 22, 10, 0), true
	active = engine.activeAlertTopics(ctx, configured)
	if _, ok := active["us:quote:AAPL"]; ok {
		t.Fatal("US topic must be released outside the US regular session")
	}
	if _, ok := active["quote:stock:600519"]; !ok {
		t.Fatal("A-share topic should be active during A-share hours")
	}
	// 美股时段内但插件没装：不订阅（规则保留，规则表显示“已暂停”）。
	now, cnTrading = bjTime(2026, 12, 21, 23, 31), false
	u.source = func() (ds.MarketSource, string, bool) { return nil, "", false }
	if _, ok := engine.activeAlertTopics(ctx, configured)["us:quote:AAPL"]; ok {
		t.Fatal("US topic must not be subscribed without the US plugin")
	}
}

func keys(m map[string]alertWatchRules) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func feedUS(t *testing.T, engine *AlertEngine, rules []store.PriceAlert, quotes ...USQuote) {
	t.Helper()
	events := make(chan LiveEvent, len(quotes))
	for _, q := range quotes {
		events <- LiveEvent{Type: USQuoteEvent, Data: q}
	}
	close(events)
	healthy := false
	engine.watch(t.Context(), "us:quote:"+rules[0].Code, alertWatchRules{alerts: rules}, events, 1, &healthy)
}

// 端到端（注入时钟）：盘前拿到昨收、开盘后回放的昨天那一帧都不触发；常规时段内从 228 到 231 上穿 230 触发一次，
// 文案写 $、美东和北京两个时间、行情延迟；涨跌幅规则按百分数比较。
func TestUSPriceAlertTriggersOnlyInRegularSession(t *testing.T) {
	ctx := t.Context()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "us-alerts.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	u := NewUSMarket(st, ds.Env{})
	u.source = func() (ds.MarketSource, string, bool) { return &fakeUSSource{batch: 20}, "fake-us", true }
	hub := NewLiveQuoteHub(nil, nil, func() bool { return false })
	defer hub.Close()
	hub.SetUSMarket(u)
	var now time.Time
	engine := NewAlertEngine(st, hub, nil, func() time.Time { return now })
	u.now = func() time.Time { return now }

	created := bjTime(2026, 12, 21, 20, 0)
	priceRule, err := st.SavePriceAlert(ctx, store.PriceAlert{Kind: "us", Code: "AAPL", Name: "苹果", Metric: "price", Op: "gte", Threshold: 230, Enabled: true, CooldownMin: 60}, created)
	if err != nil {
		t.Fatal(err)
	}
	pctRule, err := st.SavePriceAlert(ctx, store.PriceAlert{Kind: "us", Code: "AAPL", Name: "苹果", Metric: "change_pct", Op: "lte", Threshold: -5, Enabled: true, CooldownMin: 60}, created)
	if err != nil {
		t.Fatal(err)
	}
	rules := []store.PriceAlert{priceRule, pctRule}
	q := func(price, pct float64, ts time.Time, session string) USQuote {
		prev := 240.0
		return USQuote{Symbol: "AAPL", Price: price, PrevClose: prev, Change: price - prev, Pct: pct, TS: ts.UnixMilli(), Session: session}
	}
	yClose := nyTime(2026, 12, 18, 15, 59) // 上一个交易日（周五）收盘前

	// 盘前（美东 09:20，北京 22:20）：插件给的是上一次常规时段的收盘价 231（closed）——不评估、不建基线。
	now = nyTime(2026, 12, 21, 9, 20)
	feedUS(t, engine, rules, q(231, -3.75, yClose, "closed"), q(228, -5, yClose, "regular"))
	// 开盘后：订阅时回放的昨收帧（closed，或 regular 但时间早于今天开盘）同样不评估。
	now = nyTime(2026, 12, 21, 9, 31)
	feedUS(t, engine, rules, q(228, -5, yClose, "closed"), q(228, -5, yClose, "regular"))
	if logs, _ := st.PriceAlertLogs(ctx, 10); len(logs) != 0 {
		t.Fatalf("no trigger expected before a regular-session quote, got %+v", logs)
	}
	// 第一帧常规时段报价 231 只建基线（如果盘前那帧 228 被当成基线，这里就会误触发）。
	now = nyTime(2026, 12, 21, 10, 30)
	feedUS(t, engine, rules, q(231, -3.75, nyTime(2026, 12, 21, 10, 30), "regular"))
	if logs, _ := st.PriceAlertLogs(ctx, 10); len(logs) != 0 {
		t.Fatalf("first regular quote is only a baseline, got %+v", logs)
	}
	// 228 → 231：上穿 230，触发一次；同时涨跌幅 −3.75% → −5% 下穿 −5，触发一次（按百分数比，不是比率）。
	now = nyTime(2026, 12, 21, 10, 31)
	delayed := q(228, -5, nyTime(2026, 12, 21, 10, 30).Add(30*time.Second), "regular")
	delayed.Delayed, delayed.DelaySec = true, 15
	feedUS(t, engine, rules, delayed)
	up := q(231, -3.75, nyTime(2026, 12, 21, 10, 31), "regular")
	up.Delayed, up.DelaySec = true, 15
	feedUS(t, engine, rules, up)
	logs, err := st.PriceAlertLogs(ctx, 10)
	if err != nil || len(logs) != 2 {
		t.Fatalf("want 2 triggers (change_pct then price), got %+v %v", logs, err)
	}
	var price, pct store.PriceAlertLog
	for _, l := range logs {
		if l.Metric == "price" {
			price = l
		} else {
			pct = l
		}
	}
	if price.Value != 231 || pct.Value != -5 {
		t.Fatalf("values = %v / %v, want 231 and -5 (percent)", price.Value, pct.Value)
	}
	for _, want := range []string{"苹果 AAPL，价格 $231.00（阈值 $230）", "报价 美东 10:31 · 北京 23:31", "行情延迟约 15 秒"} {
		if !strings.Contains(price.Message, want) {
			t.Fatalf("price message %q missing %q", price.Message, want)
		}
	}
	if !strings.Contains(pct.Message, "当日涨跌幅 -5.00%（阈值 -5%）") || !strings.Contains(pct.Message, "美东 10:30") {
		t.Fatalf("change message = %q", pct.Message)
	}
	if last, ok := engine.USLastSample("AAPL"); !ok || !last.Equal(now) {
		t.Fatalf("last sample = %v %v, want %v", last, ok, now)
	}
	// 美股不进“战绩”（战绩只记 6 位 A 股代码）。
	if recs, err := st.PendingSignals(ctx, 100, time.Time{}, 0, 0); err != nil || len(recs) != 0 {
		t.Fatalf("US alerts must not be recorded as track-record signals: %+v %v", recs, err)
	}
}

// 指数是点数：文案不写 $。
func TestUSIndexAlertMessageHasNoDollar(t *testing.T) {
	ctx := t.Context()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "us-index.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.UpsertIntlSecurities(ctx, []store.IntlSecurity{{Market: "US", Symbol: "SPX", NameCN: "标普500", Type: "index"}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	hub := NewLiveQuoteHub(nil, nil, func() bool { return false })
	defer hub.Close()
	engine := NewAlertEngine(st, hub, nil, time.Now)
	if got := engine.usPricePrefix(ctx, "SPX"); got != "" {
		t.Fatalf("index prefix = %q, want none", got)
	}
	if got := engine.usPricePrefix(ctx, "AAPL"); got != "$" {
		t.Fatalf("stock prefix = %q, want $", got)
	}
}

func TestUSAlertNote(t *testing.T) {
	at := nyTime(2026, 12, 21, 10, 31)
	soon := at.Add(20 * time.Second)
	for _, tc := range []struct {
		q    USQuote
		now  time.Time
		want string
	}{
		{USQuote{}, soon, ""},
		{USQuote{Delayed: true, DelaySec: 15}, soon, "行情延迟约 15 秒"},
		{USQuote{Delayed: true, DelaySec: 900}, at.Add(16 * time.Minute), "行情延迟约 15 分钟"},
		{USQuote{Delayed: true}, soon, "行情有延迟"},
		// 报价比现在早 15 分钟以上（不算插件标的延迟）：注明是几分钟前的报价，免得当成刚发生。
		{USQuote{}, at.Add(14 * time.Minute), ""},
		{USQuote{}, at.Add(62 * time.Minute), "报价为 62 分钟前"},
		{USQuote{Delayed: true, DelaySec: 900}, at.Add(31 * time.Minute), "行情延迟约 15 分钟 · 报价为 31 分钟前"},
	} {
		if got := usAlertNote(tc.q, at, tc.now); got != tc.want {
			t.Errorf("note = %q, want %q", got, tc.want)
		}
	}
	// 站内文案里的两个时间写明是报价的时间；夏令时美东 10:31 是北京 22:31。
	if got := usQuoteTime(at); got != "报价 美东 10:31 · 北京 23:31" {
		t.Errorf("quote time = %q", got)
	}
	if got := usQuoteTime(nyTime(2027, 6, 1, 10, 31)); got != "报价 美东 10:31 · 北京 22:31" {
		t.Errorf("DST quote time = %q", got)
	}
}

// 端到端（引擎 Run + 推流中心 + 美股轮询器，注入时钟）：有美股规则时，没人开美股页，常规时段内轮询器照样在跑、
// 引擎收到报价；收盘后引擎退订，轮询器随之停下。
func TestUSAlertEngineKeepsPollerOnlyDuringSession(t *testing.T) {
	// 假插件的报价时间固定在 2026-12-17 20:59 UTC（美东周四 15:59）；时钟放在 15:59:30。
	var clock atomic.Int64
	clock.Store(nyTime(2026, 12, 17, 15, 59).Add(30 * time.Second).UnixMilli())
	nowFn := func() time.Time { return time.UnixMilli(clock.Load()) }
	u, src, st := newUSTest(t, time.Time{})
	u.now = nowFn
	src.session = "regular"
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if _, err := st.SavePriceAlert(ctx, store.PriceAlert{Kind: "us", Code: "AAPL", Name: "苹果", Metric: "price", Op: "gte", Threshold: 1000, Enabled: true, CooldownMin: 60}, nowFn()); err != nil {
		t.Fatal(err)
	}
	hub := NewLiveQuoteHub(nil, nil, func() bool { return false })
	defer hub.Close()
	hub.SetUSMarket(u)
	engine := NewAlertEngine(st, hub, nil, nowFn)
	done := make(chan struct{})
	go func() { defer close(done); engine.Run(ctx) }()
	defer func() { cancel(); <-done }()

	waitFor := func(what string, cond func() bool) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for !cond() {
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for %s", what)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	waitFor("engine to receive a US quote", func() bool { _, ok := engine.USLastSample("AAPL"); return ok })
	src.mu.Lock()
	reqs := len(src.quoteReqs)
	src.mu.Unlock()
	if reqs == 0 {
		t.Fatal("poller should call quotes.snapshot while a US rule is watched")
	}
	hub.mu.Lock()
	running := hub.usCancel != nil
	hub.mu.Unlock()
	if !running {
		t.Fatal("US poller should run during the regular session with no page open")
	}

	// 16:01 收盘后：引擎退订，轮询器停下。
	clock.Store(nyTime(2026, 12, 17, 16, 1).UnixMilli())
	engine.Reload()
	waitFor("US poller to stop after the close", func() bool {
		hub.mu.Lock()
		defer hub.mu.Unlock()
		return hub.usCancel == nil
	})
}

// Fable 评审必须改第 1 条：“当日涨跌幅”每天从 0 重新算。第一天收在 −6%（触发一次），第二天第一帧常规时段报价 −7% 应当再触发一次，
// 同一天后面的 −7.5% 不再触发。价格类规则不重置（昨天 339、今天开盘 330、阈值 337，照常按穿越触发）。
func TestUSChangePctAlertResetsBaselineEachSession(t *testing.T) {
	ctx := t.Context()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "us-two-days.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	u := NewUSMarket(st, ds.Env{})
	u.source = func() (ds.MarketSource, string, bool) { return &fakeUSSource{batch: 20}, "fake-us", true }
	hub := NewLiveQuoteHub(nil, nil, func() bool { return false })
	defer hub.Close()
	hub.SetUSMarket(u)
	var now time.Time
	engine := NewAlertEngine(st, hub, nil, func() time.Time { return now })
	created := nyTime(2026, 12, 17, 9, 0)
	pctRule, err := st.SavePriceAlert(ctx, store.PriceAlert{Kind: "us", Code: "AAPL", Name: "苹果", Metric: "change_pct", Op: "lte", Threshold: -5, Enabled: true, CooldownMin: 60}, created)
	if err != nil {
		t.Fatal(err)
	}
	priceRule, err := st.SavePriceAlert(ctx, store.PriceAlert{Kind: "us", Code: "AAPL", Name: "苹果", Metric: "price", Op: "lte", Threshold: 337, Enabled: true, CooldownMin: 60}, created)
	if err != nil {
		t.Fatal(err)
	}
	rules := []store.PriceAlert{pctRule, priceRule}
	frame := func(at time.Time, price, pct float64) {
		t.Helper()
		now = at.Add(10 * time.Second)
		feedUS(t, engine, rules, USQuote{Symbol: "AAPL", Price: price, PrevClose: price / (1 + pct/100), Pct: pct, TS: at.UnixMilli(), Session: "regular"})
	}
	count := func() (pct, price int) {
		t.Helper()
		logs, err := st.PriceAlertLogs(ctx, 20)
		if err != nil {
			t.Fatal(err)
		}
		for _, l := range logs {
			if l.Metric == "change_pct" {
				pct++
			} else {
				price++
			}
		}
		return
	}

	frame(nyTime(2026, 12, 17, 10, 0), 345, -3)  // 第一天：建基线
	frame(nyTime(2026, 12, 17, 15, 59), 339, -6) // 收在 −6%：涨跌幅规则触发
	if p, pr := count(); p != 1 || pr != 0 {
		t.Fatalf("day 1: change triggers %d, price triggers %d; want 1, 0", p, pr)
	}
	frame(nyTime(2026, 12, 18, 9, 31), 330, -7) // 第二天开盘直接 −7%：上一次按 0 算，再触发；价格 339 → 330 穿越 337
	if p, pr := count(); p != 2 || pr != 1 {
		t.Fatalf("day 2 open: change triggers %d, price triggers %d; want 2, 1", p, pr)
	}
	frame(nyTime(2026, 12, 18, 9, 40), 329, -7.5) // 同一天继续下跌：不再触发
	if p, pr := count(); p != 2 || pr != 1 {
		t.Fatalf("same day: change triggers %d, price triggers %d; want still 2, 1", p, pr)
	}
}

// v7 H5：A 股的“数据源还没换日”防护不作用于美股。美股只评估常规时段内、不早于开盘的报价，
// 次日开盘第一帧与前一天收盘的涨跌幅完全相等时照常按新的一个时段从 0 起算，推一次。
func TestUSChangePctAlertNotHeldByRolloverGuard(t *testing.T) {
	ctx := t.Context()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "us-equal-days.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	u := NewUSMarket(st, ds.Env{})
	u.source = func() (ds.MarketSource, string, bool) { return &fakeUSSource{batch: 20}, "fake-us", true }
	hub := NewLiveQuoteHub(nil, nil, func() bool { return false })
	defer hub.Close()
	hub.SetUSMarket(u)
	var now time.Time
	engine := NewAlertEngine(st, hub, nil, func() time.Time { return now })
	rule, err := st.SavePriceAlert(ctx, store.PriceAlert{Kind: "us", Code: "AAPL", Name: "苹果", Metric: "change_pct", Op: "lte", Threshold: -5, Enabled: true}, nyTime(2026, 12, 17, 9, 0))
	if err != nil {
		t.Fatal(err)
	}
	frame := func(at time.Time, price, pct float64) {
		t.Helper()
		now = at.Add(10 * time.Second)
		feedUS(t, engine, []store.PriceAlert{rule}, USQuote{Symbol: "AAPL", Price: price, PrevClose: price / (1 + pct/100), Pct: pct, TS: at.UnixMilli(), Session: "regular"})
	}
	count := func() int {
		t.Helper()
		logs, err := st.PriceAlertLogs(ctx, 20)
		if err != nil {
			t.Fatal(err)
		}
		return len(logs)
	}
	frame(nyTime(2026, 12, 17, 10, 0), 345, -3)
	frame(nyTime(2026, 12, 17, 15, 59), 339, -6)
	if n := count(); n != 1 {
		t.Fatalf("day 1: %d triggers, want 1", n)
	}
	frame(nyTime(2026, 12, 18, 9, 31), 320, -6) // 次日开盘第一帧与昨天收盘的 −6% 完全相等：照常推
	if n := count(); n != 2 {
		t.Fatalf("day 2 open: %d triggers, want 2", n)
	}
	frame(nyTime(2026, 12, 18, 9, 40), 319, -6)
	if n := count(); n != 2 {
		t.Fatalf("same day: %d triggers, want still 2", n)
	}
}

// 外发消息里只有一个时间，三个市场同一写法：触发时间写明北京，美股附美东；报价时间只留在站内记录，并写明是报价。
func TestAlertPushHasOneLabeledTime(t *testing.T) {
	ctx := t.Context()
	st, err := store.Open(filepath.Join(t.TempDir(), "push-time.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	hub := NewLiveQuoteHub(nil, nil, func() bool { return true })
	defer hub.Close()
	engine := NewAlertEngine(st, hub, nil, time.Now)
	var pushed []Outgoing
	engine.send = func(_ context.Context, o Outgoing) { pushed = append(pushed, o) }

	quoted := nyTime(2026, 12, 21, 10, 53) // 报价 23:53，触发在 23:54:10
	now := quoted.Add(70 * time.Second)
	extra := store.AlertObserveExtra{PricePrefix: "$", QuoteTime: usQuoteTime(quoted), Note: usAlertNote(USQuote{Delayed: true, DelaySec: 15}, quoted, now)}
	for _, tc := range []struct {
		kind, code, name string
		extra            store.AlertObserveExtra
		body, when       string
	}{
		{"us", "AAPL", "苹果", extra, "苹果 AAPL，价格 $101.00（阈值 $100） · 行情延迟约 15 秒", "触发时间：北京 12-21 23:54:10（美东 10:54）"},
		{"stock", "600519", "贵州茅台", store.AlertObserveExtra{}, "贵州茅台 600519，价格 101（阈值 100）", "触发时间：北京 12-21 23:54:10"},
		{"crypto", "BTCUSDT", "", store.AlertObserveExtra{}, "BTCUSDT，价格 101（阈值 100）", "触发时间：北京 12-21 23:54:10"},
	} {
		pushed = nil
		rule, err := st.SavePriceAlert(ctx, store.PriceAlert{Kind: tc.kind, Code: tc.code, Name: tc.name, Metric: "price", Op: "gte", Threshold: 100, CooldownMin: 60, Enabled: true}, now)
		if err != nil {
			t.Fatal(err)
		}
		for i, price := range []float64{99, 101} {
			if err := engine.observeWith(ctx, rule, price, quoted.Add(time.Duration(i-1)*time.Second), now, tc.extra); err != nil {
				t.Fatal(err)
			}
		}
		if len(pushed) != 1 || len(pushed[0].Message.Lines) != 2 || pushed[0].Message.Lines[0] != tc.body || pushed[0].Message.Lines[1] != tc.when {
			t.Fatalf("%s: %+v", tc.kind, pushed)
		}
		logs, err := st.PriceAlertLogs(ctx, 1)
		if err != nil || len(logs) != 1 || strings.Contains(logs[0].Message, "报价 美东 10:53 · 北京 23:53") != (tc.kind == "us") {
			t.Fatalf("%s 站内记录: %+v %v", tc.kind, logs, err)
		}
	}
	// 北京过了零点，美东还是前一天：带上日期。
	if got := alertTriggerTime(time.Date(2026, 12, 23, 0, 30, 0, 0, ds.Shanghai), true); got != "触发时间：北京 12-23 00:30:00（美东 12-22 11:30）" {
		t.Fatalf("after midnight: %q", got)
	}
}
