package web

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/sim"
	"market-thermometer/internal/store"
)

// v7 W6：持仓估值价的取法与护栏（方案 7.1 下表第 2 条：正常、缺报价、10 倍价进待核、上市第 2 天涨 80% 不拦）。
func TestMarkHolding(t *testing.T) {
	snap := &job.HomeMarketSnapshot{AsOf: time.Date(2026, 12, 21, 2, 0, 0, 0, time.UTC), Stocks: map[string]job.HomeStock{
		"600001": {Price: 11, PreClose: 10},
		"600002": {Price: 100, PreClose: 99}, // 扫描给了 10 倍的价
	}}
	cases := []struct {
		name    string
		q       LiveQuote
		quoted  bool
		code    string
		ref     holdingRef
		want    holdingMark
		amounts bool
	}{
		{"实时报价", LiveQuote{Price: 10.5, PreClose: 10.2, Time: "2026-12-21 10:00:00"}, true, "600000", holdingRef{Close: 10.2},
			holdingMark{Price: 10.5, PreClose: 10.2, Time: "2026-12-21 10:00:00"}, true},
		{"引擎标出的待核按本地收盘", LiveQuote{PreClose: 4.05, Suspect: true}, true, "510300", holdingRef{Close: 4.05},
			holdingMark{Price: 4.05, PreClose: 4.05, Suspect: true}, true},
		{"10 倍价进待核", LiveQuote{Price: 41, PreClose: 40.5}, true, "510300", holdingRef{Close: 4.05},
			holdingMark{Price: 4.05, PreClose: 4.05, Suspect: true}, true},
		{"现价偏离昨收进待核", LiveQuote{Price: 41, PreClose: 4.05}, true, "510300", holdingRef{Close: 4.05},
			holdingMark{Price: 4.05, PreClose: 4.05, Suspect: true}, true},
		{"上市第 2 天涨 80% 不拦", LiveQuote{Price: 36, PreClose: 20}, true, "301999", holdingRef{Close: 20},
			holdingMark{Price: 36, PreClose: 20}, true},
		{"没有本地日线不核对", LiveQuote{Price: 36, PreClose: 20}, true, "301999", holdingRef{Close: 0},
			holdingMark{Price: 36, PreClose: 20}, true},
		{"缺实时报价用全市场扫描", LiveQuote{}, false, "600001", holdingRef{Close: 10},
			holdingMark{Price: 11, PreClose: 10, Time: "2026-12-21 10:00:00"}, true},
		{"扫描的价同样过护栏", LiveQuote{}, false, "600002", holdingRef{Close: 9.9},
			holdingMark{Price: 9.9, PreClose: 9.9, Suspect: true}, true},
		{"都取不到", LiveQuote{}, false, "600003", holdingRef{Close: 10}, holdingMark{}, false},
		// #150：本地日线落后 5 个交易日、其间连续涨停，昨收是本地收盘的 1.61 倍：按落后天数放宽后不拦（与引擎护栏一致）
		{"本地日线落后 5 天的连板股不拦", LiveQuote{Price: 17.7, PreClose: 16.1}, true, "600004", holdingRef{Close: 10, Lag: 5, Limit: 0.10},
			holdingMark{Price: 17.7, PreClose: 16.1}, true},
		{"落后再多天 10 倍价仍拦", LiveQuote{Price: 101, PreClose: 100}, true, "600004", holdingRef{Close: 10, Lag: 30, Limit: 0.10},
			holdingMark{Price: 10, PreClose: 10, Suspect: true}, true},
	}
	for _, c := range cases {
		got := markHolding(c.q, c.quoted, snap, c.code, c.ref)
		if got != c.want {
			t.Errorf("%s: got %+v, want %+v", c.name, got, c.want)
		}
		if _, _, _, ok := got.amounts(100); ok != c.amounts {
			t.Errorf("%s: amounts ok = %v", c.name, ok)
		}
	}
	v, d, pv, ok := holdingMark{Price: 10.5, PreClose: 10}.amounts(200)
	if !ok || v != 2100 || d != 100 || pv != 2000 {
		t.Fatalf("amounts = %v %v %v %v", v, d, pv, ok)
	}
}

func TestTodaySnapshot(t *testing.T) {
	snap := &job.HomeMarketSnapshot{Day: "2026-12-21"}
	if todaySnapshot(snap, "2026-12-21") != snap {
		t.Fatal("same-day scan must be used")
	}
	if todaySnapshot(snap, "2026-12-22") != nil {
		t.Fatal("yesterday's scan must not price today's PnL")
	}
	snap.QuoteDay = "2026-12-18"
	if todaySnapshot(snap, "2026-12-21") != nil {
		t.Fatal("扫描时间是今天，但报价日是昨天")
	}
	if todaySnapshot(nil, "2026-12-21") != nil {
		t.Fatal("nil scan")
	}
}

func TestHoldingRefFor(t *testing.T) {
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, ds.Shanghai)
	cal := store.TradingCalendar{"2026-12-17": true, "2026-12-18": true}
	if got := holdingRefFor("fund", "510300", 4.05, "2026-12-18", now, cal); got != (holdingRef{Close: 4.05, Lag: 0, Limit: 0.10}) {
		t.Fatalf("recent ref = %+v", got)
	}
	if got := holdingRefFor("stock", "300750", 200, "2026-12-16", now, cal); got != (holdingRef{Close: 200, Lag: 2, Limit: 0.20}) {
		t.Fatalf("ChiNext ref two sessions behind = %+v", got)
	}
	if got := holdingRefFor("fund", "510300", 4.05, "2026-11-30", now, cal); got.Close != 0 {
		t.Fatalf("stale ref (21 days) must not be used: %+v", got)
	}
	if got := holdingRefFor("stock", "600000", 0, "2026-12-18", now, cal); got.Close != 0 {
		t.Fatalf("no close: %+v", got)
	}
	if got := (mydayBase{kind: "fund", closes: []float64{3.9, 4.05}, lastDay: "2026-12-18"}).ref("510300", now, cal); got.Close != 4.05 || got.Limit != 0.10 {
		t.Fatalf("base ref = %+v", got)
	}
	if got := (mydayBase{}).ref("600000", now, cal); got.Close != 0 {
		t.Fatalf("empty base ref = %+v", got)
	}
}

// 方案 7.1 下表第 3 条：现在下单的成交日。撮合条件是“提交日 < 撮合日”，不分盘中盘后。
func TestNextMatchDate(t *testing.T) {
	closed := map[string]bool{"2026-10-01": true, "2026-10-02": true, "2026-10-05": true, "2026-10-06": true, "2026-10-07": true}
	isOpen := func(date string) bool {
		d, _ := time.Parse(time.DateOnly, date)
		return d.Weekday() != time.Saturday && d.Weekday() != time.Sunday && !closed[date]
	}
	at := func(s string) time.Time {
		t, err := time.ParseInLocation("2006-01-02 15:04", s, ds.Shanghai)
		if err != nil {
			panic(err)
		}
		return t
	}
	for _, c := range []struct{ now, want string }{
		{"2026-12-18 10:00", "2026-12-21"}, // 周五盘中 → 下周一
		{"2026-12-18 16:00", "2026-12-21"}, // 周五收盘后 → 同样是下周一
		{"2026-12-19 10:00", "2026-12-21"}, // 周六
		{"2026-12-21 09:00", "2026-12-22"}, // 周一盘前 → 周二（当天提交、次日收盘成交）
		{"2026-09-30 14:00", "2026-10-08"}, // 国庆前最后一个交易日 → 节后第一天
		{"2026-12-18 23:30", "2026-12-21"}, // 北京时间仍是周五
	} {
		if got := nextMatchDate(at(c.now), isOpen); got != c.want {
			t.Errorf("nextMatchDate(%s) = %s, want %s", c.now, got, c.want)
		}
	}
	// UTC 时间换到北京时间再算：UTC 周五 17:00 是北京时间周六 01:00
	if got := nextMatchDate(time.Date(2026, 12, 18, 17, 0, 0, 0, time.UTC), isOpen); got != "2026-12-21" {
		t.Errorf("UTC input = %s", got)
	}
}

func liveClock(hh, mm int) time.Time {
	return time.Date(2027, 1, 4, hh, mm, 0, 0, ds.Shanghai)
}

func (f *holdingsFixture) live(t *testing.T) map[string]any {
	t.Helper()
	h := f.srv.Handler()
	return getJSON(t, h, testAdminCookies(t, h), fmt.Sprintf("/api/sim/accounts/%d/live", f.account)).(map[string]any)
}

func liveRowsByCode(resp map[string]any) map[string]map[string]any {
	return mydayRowsByCode(resp)
}

// 方案 7.1 下表第 2 条：盘中估值——正常一只、10 倍价一只（进 suspect，合计不含它）；缺报价一只（missing，合计不含它）。
func TestSimLiveDuringSession(t *testing.T) {
	f := newHoldingsFixture(t)
	view, err := job.PreviewSim(t.Context(), f.st, f.srv.hub, market.CN, f.account, f.srv.now())
	if err != nil {
		t.Fatal(err)
	}
	cost := map[string]float64{}
	for _, p := range view.State.Positions {
		cost[p.Code] = p.Cost
	}
	days := holdingDays()
	now := liveClock(10, 0)
	f.srv.now = func() time.Time { return now }
	f.quotes["600000"] = LiveQuote{Price: 10.5, PreClose: 10.2, Time: now.Format(time.DateTime), Date: now.Format(time.DateOnly), Trading: true}
	f.quotes["510300"] = LiveQuote{Price: 41, PreClose: 40.5, Time: now.Format(time.DateTime), Date: now.Format(time.DateOnly), Trading: true}

	resp := f.live(t)
	if resp["estimated"] != true || resp["phase"] != "open" || resp["missing"] != float64(0) || resp["closeDate"] != days[2] {
		t.Fatalf("live = %v", resp)
	}
	if sus := resp["suspect"].([]any); len(sus) != 1 || sus[0] != "510300" || resp["atClose"] != float64(1) {
		t.Fatalf("suspect = %v atClose = %v", resp["suspect"], resp["atClose"])
	}
	// 报价待核的 510300 按本地收盘 4.05 计入市值、总资产和浮动盈亏，今日盈亏记 0、不进分母（Fable 评审 #153 第 1 条）
	etfClose := 10000 * 4.05
	value := 10500 + etfClose
	pnl := (10500 - cost["600000"]) + (etfClose - cost["510300"])
	wantNum(t, "cash", resp["cash"], view.State.Cash)
	wantNum(t, "value", resp["value"], value)
	wantNum(t, "dayPnL", resp["dayPnL"], 1000*(10.5-10.2))
	wantNum(t, "dayPnLPct", resp["dayPnLPct"], 1000*(10.5-10.2)/10200)
	wantNum(t, "equity", resp["equity"], view.State.Cash+value)
	wantNum(t, "pnl", resp["pnl"], pnl)
	wantNum(t, "pnlPct", resp["pnlPct"], pnl/(cost["600000"]+cost["510300"]))
	if want := nextMatchDate(now, func(d string) bool { return f.srv.cnTradingDay(t.Context(), d) }); resp["nextMatchDate"] != want || want <= now.Format(time.DateOnly) {
		t.Fatalf("nextMatchDate = %v, want %v", resp["nextMatchDate"], want)
	}
	rows := liveRowsByCode(resp)
	mt, etf := rows["600000"], rows["510300"]
	if mt["quoted"] != true || mt["name"] != "浦发银行" || mt["quoteTime"] != now.Format(time.DateTime) || mt["reason"] != nil {
		t.Fatalf("600000 row = %v", mt)
	}
	wantNum(t, "600000 price", mt["price"], 10.5)
	wantNum(t, "600000 pct", mt["pct"], 10.5/10.2-1)
	wantNum(t, "600000 value", mt["value"], 10500)
	wantNum(t, "600000 dayPnL", mt["dayPnL"], 300)
	wantNum(t, "600000 sellable", mt["sellable"], 1000)
	wantNum(t, "600000 close", mt["close"], 10.2)
	if etf["quoted"] != false || etf["suspect"] != true || etf["reason"] != "suspect" || etf["price"] != nil || etf["pct"] != nil || etf["dayPnL"] != nil {
		t.Fatalf("suspect row must show no live price: %v", etf)
	}
	wantNum(t, "510300 value at close", etf["value"], etfClose)
	wantNum(t, "510300 sellable", etf["sellable"], 10000)

	// 一只取不到报价：missing=1，同样按收盘价计入
	delete(f.quotes, "510300")
	resp = f.live(t)
	if resp["missing"] != float64(1) || len(resp["suspect"].([]any)) != 0 || resp["atClose"] != float64(1) {
		t.Fatalf("missing = %v", resp)
	}
	wantNum(t, "value with one missing", resp["value"], value)
	wantNum(t, "equity with one missing", resp["equity"], view.State.Cash+value)
	if resp["waiting"] != float64(1) || resp["dayPnL"] != nil || resp["dayPnLPct"] != nil {
		t.Fatalf("缺报不汇总：%v", resp)
	}
	if etf := liveRowsByCode(resp)["510300"]; etf["quoted"] != false || etf["suspect"] != nil || etf["reason"] != "missing" {
		t.Fatalf("missing row = %v", etf)
	}

	// 报价日期不是今天：待报价，按收盘价计
	f.quotes["510300"] = LiveQuote{Price: 4.05, PreClose: 4.0, Time: days[2] + " 15:00:00", Date: days[2]}
	resp = f.live(t)
	if etf := liveRowsByCode(resp)["510300"]; etf["reason"] != "stale" || etf["price"] != nil {
		t.Fatalf("stale row = %v", etf)
	}
	wantNum(t, "value with one stale", resp["value"], value)
	if resp["dayPnL"] != nil || resp["waiting"] != float64(1) {
		t.Fatalf("stale totals: %v", resp)
	}

	// 当天没有成交：价格是昨收，标 noTrade，页面写“无成交”而不是 0.00%；有成交的不标
	f.quotes["510300"] = LiveQuote{Kind: "fund", Price: 4.05, PreClose: 4.05, Time: now.Format(time.DateOnly) + " 10:00:00", Date: now.Format(time.DateOnly)}
	f.quotes["600000"] = LiveQuote{Kind: "stock", Price: 10.5, PreClose: 10.2, Open: 10.3, Volume: 100, Time: now.Format(time.DateOnly) + " 10:00:00", Date: now.Format(time.DateOnly)}
	resp = f.live(t)
	if rows := liveRowsByCode(resp); rows["510300"]["noTrade"] != true || rows["510300"]["quoted"] != true || rows["600000"]["noTrade"] != nil {
		t.Fatalf("no-trade rows = %v", rows)
	}

	// 一只都取不到：不出盘中合计，写固定文案（不带上游错误原文）
	delete(f.quotes, "510300")
	delete(f.quotes, "600000")
	resp = f.live(t)
	if resp["equity"] != nil || resp["value"] != nil || resp["missing"] != float64(2) || resp["waiting"] != float64(2) || resp["note"] != "实时报价暂时取不到，金额按收盘口径显示" {
		t.Fatalf("no quotes = %v", resp)
	}
	for _, r := range liveRowsByCode(resp) {
		if r["value"] != nil {
			t.Fatalf("no partial amounts when nothing is quoted: %v", r)
		}
	}
}

// 取不到报价时的提示只写固定文案（Fable 评审 #153 第 2 条）。
func TestSimLiveQuoteErrorNotLeaked(t *testing.T) {
	f := newHoldingsFixture(t)
	now := liveClock(10, 0)
	f.srv.now = func() time.Time { return now }
	f.srv.home.quotes = func(ctx context.Context, items []keyedQuote, now time.Time) (map[string]LiveQuote, error) {
		return nil, errors.New("dial tcp 10.0.0.1:7709: connection refused")
	}
	resp := f.live(t)
	if note, _ := resp["note"].(string); note != "实时报价暂时取不到，金额按收盘口径显示" {
		t.Fatalf("note = %q", note)
	}
}

// atCloseReason：一只持仓这一刻有没有可用的实时价（Fable 评审 #153 第 5、6 条：今日除权、停牌）。
func TestAtCloseReason(t *testing.T) {
	today := "2026-12-21"
	fresh := holdingRef{Close: 10, Lag: 0, Limit: 0.10}
	cases := []struct {
		name   string
		mark   holdingMark
		q      LiveQuote
		quoted bool
		ref    holdingRef
		want   string
	}{
		{"正常", holdingMark{Price: 10.3, PreClose: 10}, LiveQuote{Date: today}, true, fresh, ""},
		{"报价待核", holdingMark{Price: 10, PreClose: 10, Suspect: true}, LiveQuote{Date: today, Suspect: true}, true, fresh, "suspect"},
		{"报价日期不是今天：待报价", holdingMark{Price: 10, PreClose: 9.9}, LiveQuote{Date: "2026-12-18"}, true, fresh, "stale"},
		{"行情源标明停牌（日期是今天）", holdingMark{Price: 13.13, PreClose: 13.13}, LiveQuote{Date: today, Halted: true}, true, fresh, "halted"},
		{"没有日期不计入当日", holdingMark{Price: 10.3, PreClose: 10}, LiveQuote{}, true, fresh, "missing"},
		{"取不到", holdingMark{}, LiveQuote{}, false, fresh, "missing"},
		{"有价没昨收", holdingMark{Price: 10.3}, LiveQuote{Date: today}, true, fresh, "missing"},
		{"今日除权（10 送 3）", holdingMark{Price: 7.8, PreClose: 7.69}, LiveQuote{Date: today}, true, fresh, "exrights"},
		{"派息 0.3% 忽略", holdingMark{Price: 10.1, PreClose: 9.97}, LiveQuote{Date: today}, true, fresh, ""},
		{"本地日线落后时不按除权判", holdingMark{Price: 9.1, PreClose: 9.0}, LiveQuote{Date: today}, true, holdingRef{Close: 10, Lag: 1, Limit: 0.10}, ""},
		{"没有本地收盘不判除权", holdingMark{Price: 7.8, PreClose: 7.69}, LiveQuote{Date: today}, true, holdingRef{}, ""},
	}
	for _, c := range cases {
		if got := atCloseReason(c.mark, c.q, c.quoted, c.ref, today); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

// 收盘后：estimated=false，金额按收盘报价（basis=close），可卖数量与成交日照给；待成交的卖单从可卖里扣掉（与 sim.Checkers 同口径）。
func TestSimLiveAfterCloseAndSellable(t *testing.T) {
	f := newHoldingsFixture(t)
	days := holdingDays()
	now := liveClock(16, 0)
	f.srv.now = func() time.Time { return now }
	f.quotes["600000"] = LiveQuote{Price: 10.5, PreClose: 10.2, Time: now.Format(time.DateOnly) + " 15:00:00", Date: now.Format(time.DateOnly)}
	resp := f.live(t)
	// v9 L13-A：收盘后用收盘报价给当天的数；这只夹具里 510300 没有报价，按上一个收盘价计
	if resp["estimated"] != false || resp["phase"] != "closed" || resp["basis"] != "close" || resp["missing"] != float64(1) {
		t.Fatalf("after close = %v", resp)
	}
	if resp["waiting"] != float64(1) || resp["dayPnL"] != nil {
		t.Fatalf("收盘缺报不汇总：%v", resp)
	}
	if resp["nextMatchDate"] == "" || resp["nextMatchDate"].(string) <= now.Format(time.DateOnly) {
		t.Fatalf("nextMatchDate = %v", resp["nextMatchDate"])
	}
	mt := liveRowsByCode(resp)["600000"]
	if mt["price"] != 10.5 || mt["quoted"] != true || mt["closeDate"] != days[2] {
		t.Fatalf("after close row = %v", mt)
	}
	wantNum(t, "sellable", mt["sellable"], 1000)

	if _, err := f.st.InsertSimOrders(t.Context(), f.account, []sim.Order{
		{Code: "600000", Kind: ds.KindStock, Side: sim.Sell, Qty: 400, PlacedDate: now.Format(time.DateOnly), Source: "manual"},
	}, now); err != nil {
		t.Fatal(err)
	}
	mt = liveRowsByCode(f.live(t))["600000"]
	wantNum(t, "sellable after a pending sell", mt["sellable"], 600)
	wantNum(t, "qty unchanged", mt["qty"], 1000)
}

// 休市日（周六）同样不估算。
func TestSimLiveHoliday(t *testing.T) {
	f := newHoldingsFixture(t)
	days := holdingDays()
	d, _ := time.ParseInLocation(time.DateOnly, days[2], ds.Shanghai)
	for d.Weekday() != time.Saturday {
		d = d.AddDate(0, 0, 1)
	}
	now := time.Date(d.Year(), d.Month(), d.Day(), 10, 0, 0, 0, ds.Shanghai)
	f.srv.now = func() time.Time { return now }
	f.quotes["600000"] = LiveQuote{Price: 10.5, PreClose: 10.2}
	resp := f.live(t)
	if resp["estimated"] != false || resp["phase"] != "holiday" || resp["equity"] != nil {
		t.Fatalf("holiday = %v", resp)
	}
}

func TestSimReplayVersion(t *testing.T) {
	f := newHoldingsFixture(t)
	now := liveClock(16, 0)
	f.srv.now = func() time.Time { return now }
	h := f.srv.Handler()
	account := getJSON(t, h, testAdminCookies(t, h), fmt.Sprintf("/api/sim/accounts/%d", f.account)).(map[string]any)
	version := account["replayVersion"]
	if version == nil || version != f.live(t)["replayVersion"] {
		t.Fatal("account and valuation need the same replay version")
	}
	if _, err := f.st.InsertSimOrders(t.Context(), f.account, []sim.Order{
		{Code: "600000", Kind: ds.KindStock, Side: sim.Sell, Qty: 400, PlacedDate: now.Format(time.DateOnly), Source: "manual"},
	}, now); err != nil {
		t.Fatal(err)
	}
	next := f.live(t)["replayVersion"]
	if version == next {
		t.Fatal("pending sell must change version even if quantity is unchanged")
	}
	now = now.AddDate(0, 0, 1)
	if next == f.live(t)["replayVersion"] {
		t.Fatal("cutoff changed")
	}
}

func TestHoldingPriceAroundClosures(t *testing.T) {
	f := newHoldingsFixture(t)
	for _, tc := range []struct {
		name, closeDay, day string
		first, last         int
		want                string
	}{
		{"春节前", "2026-02-12", "2026-02-13", 15, 23, "exrights"},
		{"春节后", "2026-02-13", "2026-02-24", 15, 23, "exrights"},
		{"国庆后", "2026-09-30", "2026-10-08", 1, 7, "exrights"},
		{"临时休市", "2026-12-10", "2026-12-14", 11, 11, "exrights"},
		{"确实缺一天", "2026-12-09", "2026-12-14", 11, 11, ""},
		{"只隔周末", "2026-11-06", "2026-11-09", 0, 0, "exrights"},
		{"日历缺失", "2026-11-05", "2026-11-09", 0, 0, "suspect"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			d, err := time.ParseInLocation(time.DateOnly, tc.day, ds.Shanghai)
			if err != nil {
				t.Fatal(err)
			}
			if tc.first > 0 {
				installHoldingMonth(t, f.st, d, tc.first, tc.last)
			} else if _, err := f.st.IsTradingDay(ctx, "2026-11-06"); err != nil {
				t.Fatal(err) // 按工作日推算过也不能当成官方日历
			}
			sess := f.srv.holdingSession(ctx, d.Add(10*time.Hour), "open", nil)
			m := mydaySec{Kind: ds.KindStock, Code: "600000", Close: 10, CloseDate: tc.closeDay}
			_, reason, _ := f.srv.holdingPrice(ctx, sess, m, LiveQuote{Date: tc.day, Price: 10.1, PreClose: 9.8}, true)
			if reason != tc.want {
				t.Fatalf("reason = %q, want %q", reason, tc.want)
			}
		})
	}
}
