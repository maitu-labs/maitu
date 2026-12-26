package web

import (
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/sim"
)

// v9 L13-A（v7 终审 P2-19）：收盘后到零点，持仓页继续给当天的金额；当天日线入库前后结果一致。
// 主实例 2026-12-22 18:54 日线已入库，账户视图仍停在 12-21（回放只到昨天），所以同步后也要由 /live 给当天的数。

func todayBar(now time.Time, close, mult float64) []ds.StockBar {
	return []ds.StockBar{{Date: now.Format(time.DateOnly), Close: close, Mult: mult}}
}

func (f *holdingsFixture) syncBars(t *testing.T, bars map[string][]ds.StockBar) {
	t.Helper()
	if err := f.st.SaveStockBars(t.Context(), "fixture", bars); err != nil {
		t.Fatal(err)
	}
	f.srv.home.myday.invalidateBase("")
}

// 一天各时段：哪些时段给金额、写什么口径。
func TestSimLiveBasisByPhase(t *testing.T) {
	f := newHoldingsFixture(t)
	days := recentWeekdays(time.Now(), 3)
	day := liveClock(days, 0, 0)
	today := day.Format(time.DateOnly)
	saturday := day
	for saturday.Weekday() != time.Saturday {
		saturday = saturday.AddDate(0, 0, 1)
	}
	for _, c := range []struct {
		name      string
		now       time.Time
		quoteTime string
		basis     any
		estimated bool
	}{
		{"盘前", day.Add(9 * time.Hour), "", nil, false},
		{"集合竞价", day.Add(9*time.Hour + 20*time.Minute), "09:20:00", nil, false},
		{"盘中", day.Add(10 * time.Hour), "10:00:00", "live", true},
		{"午休", day.Add(12 * time.Hour), "11:30:00", "live", true},
		{"刚收盘、收盘价还没出来", day.Add(15*time.Hour + 2*time.Second), "14:59:58", "live", true},
		{"刚收盘、收盘价已出来", day.Add(15*time.Hour + 6*time.Second), "15:00:03", "close", false},
		{"收盘后未同步", day.Add(16 * time.Hour), "15:00:03", "close", false},
		{"非交易日", saturday.Add(10 * time.Hour), "15:00:03", nil, false},
	} {
		f.srv.now = func() time.Time { return c.now }
		for code, q := range map[string]LiveQuote{"600000": {Price: 10.5, PreClose: 10.2}, "510300": {Price: 4.1, PreClose: 4.05}} {
			q.Date, q.Time = today, today+" "+c.quoteTime
			f.quotes[code] = q
		}
		resp := f.live(t)
		if resp["basis"] != c.basis || resp["estimated"] != c.estimated || (resp["dayPnL"] != nil) != (c.basis != nil) {
			t.Fatalf("%s：basis=%v estimated=%v dayPnL=%v", c.name, resp["basis"], resp["estimated"], resp["dayPnL"])
		}
		if c.basis != nil {
			wantNum(t, c.name+" 今日盈亏", resp["dayPnL"], 1000*0.3+10000*0.05)
		}
	}
}

// 同步前后逐项相等：停牌、除权、小额派息各带一只；一只先入库时也不变，全部入库后口径换成 daily。
func TestSimLiveCloseMatchesDaily(t *testing.T) {
	f := newHoldingsFixture(t)
	days := recentWeekdays(time.Now(), 3)
	ctx := t.Context()
	flat := func(close float64) []ds.StockBar {
		out := make([]ds.StockBar, 0, len(days))
		for _, d := range days {
			out = append(out, ds.StockBar{Date: d, Close: close, Mult: 1})
		}
		return out
	}
	f.syncBars(t, map[string][]ds.StockBar{"600001": flat(20), "600002": flat(13), "600003": flat(10)})
	var orders []sim.Order
	for _, code := range []string{"600001", "600002", "600003"} {
		orders = append(orders, sim.Order{Code: code, Kind: ds.KindStock, Side: sim.Buy, Qty: 100, PlacedDate: days[0], Source: "manual"})
	}
	if _, err := f.st.InsertSimOrders(ctx, f.account, orders, time.Now()); err != nil {
		t.Fatal(err)
	}
	clock := liveClock(days, 16, 0)
	f.srv.now = func() time.Time { return clock }
	today := clock.Format(time.DateOnly)
	at15 := today + " 15:00:03"
	f.quotes["600000"] = LiveQuote{Price: 10.5, PreClose: 10.2, Date: today, Time: at15}
	f.quotes["510300"] = LiveQuote{Price: 4.1, PreClose: 4.05, Date: today, Time: at15}
	f.quotes["600001"] = LiveQuote{Price: 20, PreClose: 19.5, Date: days[2], Time: days[2] + " 15:00:03", Halted: true} // 停牌
	f.quotes["600002"] = LiveQuote{Price: 10.2, PreClose: 10, Date: today, Time: at15}                                  // 10 送 3
	f.quotes["600003"] = LiveQuote{Price: 10.1, PreClose: 9.97, Date: today, Time: at15}                                // 派息 0.3%

	before := f.live(t)
	if before["basis"] != "close" || before["day"] != today || before["atClose"] != float64(2) {
		t.Fatalf("before sync = %v", before)
	}
	wantNum(t, "今日盈亏", before["dayPnL"], 300+500+100*(10.1-9.97))
	reasons := func(resp map[string]any) [2]any {
		rows := liveRowsByCode(resp)
		return [2]any{rows["600001"]["reason"], rows["600002"]["reason"]}
	}
	if got := reasons(before); got != [2]any{"halted", "exrights"} {
		t.Fatalf("reasons = %v", got)
	}
	same := func(name string, resp map[string]any) {
		t.Helper()
		for _, k := range []string{"equity", "value", "dayPnL", "dayPnLPct", "pnl", "pnlPct"} {
			wantNum(t, name+" "+k, resp[k], before[k].(float64))
		}
		if reasons(resp) != reasons(before) || resp["atClose"] != before["atClose"] {
			t.Fatalf("%s：停牌、除权的处理变了：%v", name, reasons(resp))
		}
		was := liveRowsByCode(before)
		for code, r := range liveRowsByCode(resp) {
			for _, k := range []string{"price", "pct", "value", "dayPnL", "pnl"} {
				if was[code][k] == nil {
					if r[k] != nil {
						t.Fatalf("%s %s %s = %v，入库前为空", name, code, k, r[k])
					}
					continue
				}
				wantNum(t, name+" "+code+" "+k, r[k], was[code][k].(float64))
			}
		}
	}

	// 只同步到一只：逐只切换，合计不变，口径仍是收盘报价
	clock = liveClock(days, 17, 40)
	f.syncBars(t, map[string][]ds.StockBar{"600000": todayBar(clock, 10.5, 1)})
	part := f.live(t)
	if part["basis"] != "close" || liveRowsByCode(part)["600000"]["daily"] != true || liveRowsByCode(part)["510300"]["daily"] != nil {
		t.Fatalf("partly synced = %v", part)
	}
	same("同步到一只", part)

	// 全部入库（停牌的没有当天日线）：口径换成日线，数字不变
	clock = liveClock(days, 19, 0)
	f.syncBars(t, map[string][]ds.StockBar{"510300": todayBar(clock, 4.1, 1), "600002": todayBar(clock, 10.2, 1.3), "600003": todayBar(clock, 10.1, 10/9.97)})
	full := f.live(t)
	if full["basis"] != "daily" || full["estimated"] != false {
		t.Fatalf("synced = %v", full)
	}
	same("全部入库", full)

	// 入库后报价取不到也照样有当天的数（昨收由前一根收盘与除权乘数推出）；没有日线的停牌股按收盘价计
	clear(f.quotes)
	offline := f.live(t)
	if offline["basis"] != "daily" || liveRowsByCode(offline)["600002"]["reason"] != "exrights" {
		t.Fatalf("no quotes after sync = %v", offline)
	}
	wantNum(t, "没有报价时的今日盈亏", offline["dayPnL"], before["dayPnL"].(float64))
	wantNum(t, "没有报价时的总资产", offline["equity"], before["equity"].(float64))
}

// 报价待核：入库前按上一个收盘价计、今日盈亏不计（盘中规则）；当天日线入库后以日线为准。
func TestSimLiveCloseSuspect(t *testing.T) {
	f := newHoldingsFixture(t)
	days := recentWeekdays(time.Now(), 3)
	clock := liveClock(days, 16, 0)
	f.srv.now = func() time.Time { return clock }
	today := clock.Format(time.DateOnly)
	f.quotes["600000"] = LiveQuote{Price: 10.5, PreClose: 10.2, Date: today, Time: today + " 15:00:03"}
	f.quotes["510300"] = LiveQuote{Price: 41, PreClose: 40.5, Date: today, Time: today + " 15:00:03"}
	resp := f.live(t)
	if row := liveRowsByCode(resp)["510300"]; row["reason"] != "suspect" || row["price"] != nil {
		t.Fatalf("suspect row = %v", row)
	}
	wantNum(t, "待核不计今日盈亏", resp["dayPnL"], 300)
	clock = liveClock(days, 19, 0)
	f.syncBars(t, map[string][]ds.StockBar{"600000": todayBar(clock, 10.5, 1), "510300": todayBar(clock, 4.1, 1)})
	resp = f.live(t)
	if resp["basis"] != "daily" || len(resp["suspect"].([]any)) != 0 {
		t.Fatalf("after sync = %v", resp)
	}
	wantNum(t, "入库后以日线为准", resp["dayPnL"], 300+500)
	// 入库的价也离谱（单位错）时不用它
	f.syncBars(t, map[string][]ds.StockBar{"510300": todayBar(clock, 41, 1)})
	if row := liveRowsByCode(f.live(t))["510300"]; row["reason"] != "suspect" || row["daily"] != nil {
		t.Fatalf("insane bar must not be used: %v", row)
	}
}

// 收盘后一只报价都没有、日线也没入库：不给合计，写明原因；盘中那一轮扫描的价不当收盘价。
func TestSimLiveCloseNoQuotes(t *testing.T) {
	f := newHoldingsFixture(t)
	now := liveClock(recentWeekdays(time.Now(), 3), 16, 0)
	f.srv.now = func() time.Time { return now }
	resp := f.live(t)
	if resp["basis"] != nil || resp["equity"] != nil || resp["note"] != "今天的收盘报价暂时取不到，金额按上一个收盘价显示" {
		t.Fatalf("no quotes = %v", resp)
	}
}
