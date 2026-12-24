package web

import (
	"math"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
)

// v5：今日页指数带（homeBreadthView → amountCompareShort）与今日速览（todayBriefFacts）用同一份成交额对比。
// 主实例 2026-12-19（周六）13:36：指数带“放量 +36.3%”（周五全天 ÷ 周五 13:36），今日速览“全天放量 0.00%”（周五全天 ÷ 周五全天），
// 都应是周五全天较周四全天。
func TestHomeAmountSameOnBandAndBriefOnHoliday(t *testing.T) {
	srv, _, st := newTestServerWithStore(t)
	srv.home.dailyMin = 1 // 只种一两只股票，不测“只数够不够”（见 home_amount_filling_test.go）
	row := func(date string, amount float64) ds.StockExt {
		return ds.StockExt{Date: date, Open: 10, High: 11, Low: 9, Volume: 1e6, Amount: amount}
	}
	if err := st.SaveStockExt(t.Context(), map[string][]ds.StockExt{
		"600000": {row("2026-12-10", 6e11), row("2026-12-11", 7e11)}, "000001": {row("2026-12-10", 5e11), row("2026-12-11", 5e11)},
	}); err != nil {
		t.Fatal(err)
	}
	pts := func(total float64) []job.AmountPoint {
		return []job.AmountPoint{{Minute: 10 * 60, Amount: total / 3}, {Minute: 13*60 + 36, Amount: total * 0.7}, {Minute: 15 * 60, Amount: total}}
	}
	sat := at("2026-12-12", 13, 36)
	srv.now = func() time.Time { return sat }
	snap := &job.HomeMarketSnapshot{AsOf: sat, Day: "2026-12-12", Breadth: job.HomeBreadth{AmountSH: 6e11, AmountSZ: 7.5e11}}

	check := func(name string, wantPrevDay string, wantPrevTotal float64, wantDaily bool) {
		t.Helper()
		amount, _ := srv.homeBreadthView(snap)["amount"].(map[string]any)
		if amount["final"] != true || amount["comparable"] != false || amount["prevDay"] != wantPrevDay || amount["prevTotal"] != wantPrevTotal || amount["dataDay"] != "2026-12-11" {
			t.Fatalf("%s 指数带：周六是周五全天较上一交易日全天：%v", name, amount)
		}
		if _, daily := amount["prevSource"]; daily != wantDaily {
			t.Fatalf("%s 指数带基准来源：%v", name, amount)
		}
		want := (1.35e12/wantPrevTotal - 1) * 100
		in := todayBriefInput{Phase: briefPhasePost, HasMarket: true, AsOf: "2026-12-12 13:36"}
		srv.briefAmountInput(&in, snap, false)
		p := todayBriefFacts(in)
		var full *float64
		for _, f := range p.Facts {
			switch f.Label {
			case tbFullChg:
				v := f.Value
				full = &v
			case tbSameChg:
				t.Fatalf("%s 今日速览：休市日不写“同一时刻”：%+v", name, f)
			}
		}
		if full == nil || math.Abs(*full-want) > 0.006 {
			t.Fatalf("%s 今日速览全天对比：%v，想要 %.2f（与指数带同一基准）", name, full, want)
		}
		if r, ok := srv.homeAmountFor(snap).Change(); !ok || math.Abs(r*100-want) > 1e-9 {
			t.Fatalf("%s 同一份对比：%v %v", name, r, ok)
		}
	}
	// 没重启：周五是“今天”、周四是“上一条”曲线。
	srv.home.market.SeedAmountCurves("2026-12-11", pts(1.35e12), "2026-12-10", pts(1.2e12))
	check("没重启", "2026-12-10", 1.2e12, false)
	// 周末重启：只剩周五自己的曲线，不能和自己比，用日线的周四全天兜底。
	srv.home.market.SeedAmountCurves("", nil, "2026-12-11", pts(1.35e12))
	check("周末重启", "2026-12-10", 11e11, true)

	// 周一盘中：周五的曲线是上一交易日，比同一时刻；指数带与今日速览同一个比例。
	mon := at("2026-12-14", 13, 36)
	srv.now = func() time.Time { return mon }
	live := &job.HomeMarketSnapshot{AsOf: mon, Day: "2026-12-14", Breadth: job.HomeBreadth{AmountSH: 5e11, AmountSZ: 5e11}}
	amount, _ := srv.homeBreadthView(live)["amount"].(map[string]any)
	if amount["comparable"] != true || amount["prevDay"] != "2026-12-11" || amount["prevSame"] != 1.35e12*0.7 || amount["final"] != nil {
		t.Fatalf("周一盘中与周五同一时刻比：%v", amount)
	}
	in := todayBriefInput{Phase: briefPhaseLive, HasMarket: true}
	srv.briefAmountInput(&in, live, false)
	if in.SameChg == nil || math.Abs(*in.SameChg-(1e12/(1.35e12*0.7)-1)*100) > 0.006 {
		t.Fatalf("今日速览同一时刻对比：%v", in.SameChg)
	}
}

// 基准日按交易日历定：本地日线晚同步一天时，不拿更早的一天凑数；上一交易日那天没扫到收盘的曲线不当全天用。
func TestHomeAmountBasisFollowsCalendar(t *testing.T) {
	srv, _, st := newTestServerWithStore(t)
	srv.home.dailyMin = 1 // 只种一两只股票，不测“只数够不够”（见 home_amount_filling_test.go）
	row := func(date string, amount float64) ds.StockExt {
		return ds.StockExt{Date: date, Open: 10, High: 11, Low: 9, Volume: 1e6, Amount: amount}
	}
	// 日线只到周四（周五的每日同步失败了）。
	if err := st.SaveStockExt(t.Context(), map[string][]ds.StockExt{"600000": {row("2026-12-09", 9e11), row("2026-12-10", 11e11)}}); err != nil {
		t.Fatal(err)
	}
	full := []job.AmountPoint{{Minute: 10 * 60, Amount: 4e11}, {Minute: 13*60 + 36, Amount: 9e11}, {Minute: 15 * 60, Amount: 1.35e12}}
	mon := at("2026-12-14", 13, 36)
	srv.now = func() time.Time { return mon }
	live := &job.HomeMarketSnapshot{AsOf: mon, Day: "2026-12-14", Breadth: job.HomeBreadth{AmountSH: 5e11, AmountSZ: 5e11}}
	srv.home.market.SeedAmountCurves("", nil, "2026-12-11", full)
	a := srv.homeAmountFor(live)
	if !a.Comparable || a.PrevDay != "2026-12-11" || a.PrevSame != 9e11 || a.PrevTotal != 1.35e12 || a.Daily {
		t.Fatalf("日线晚一天时仍用周五的曲线（以前因为日线最新是周四而丢掉它）：%+v", a)
	}
	// 周五的曲线也没有：日线最新的周四不是上一交易日，不给对比（不拿周四冒充）。
	srv.home.market.SeedAmountCurves("", nil, "", nil)
	if a := srv.homeAmountFor(live); a.PrevDay != "" || a.PrevTotal != 0 || a.Comparable {
		t.Fatalf("没有上一交易日的数据时不比：%+v", a)
	}
	amount, _ := srv.homeBreadthView(live)["amount"].(map[string]any)
	if _, has := amount["prevTotal"]; has || amount["comparable"] != false {
		t.Fatalf("指数带不写基准：%v", amount)
	}

	// 周六：周四那天扫描在 14:00 就中断了（曲线没到收盘），全天用日线的周四。
	sat := at("2026-12-12", 13, 36)
	srv.now = func() time.Time { return sat }
	snap := &job.HomeMarketSnapshot{AsOf: sat, Day: "2026-12-12", Breadth: job.HomeBreadth{AmountSH: 6e11, AmountSZ: 7.5e11}}
	srv.home.market.SeedAmountCurves("2026-12-11", full, "2026-12-10", []job.AmountPoint{{Minute: 10 * 60, Amount: 3e11}, {Minute: 14 * 60, Amount: 8e11}})
	if a := srv.homeAmountFor(snap); !a.Final || a.PrevDay != "2026-12-10" || a.PrevTotal != 11e11 || !a.Daily {
		t.Fatalf("没扫到收盘的曲线不当全天：%+v", a)
	}
}

// v7 终审 P2-2：交易日开盘前扫到的成交额是上一交易日全天，记在那一天名下；周末、盘中、收盘后不变。
func TestHomeAmountDataDayBeforeOpen(t *testing.T) {
	srv, _, _ := newTestServerWithStore(t)
	for _, c := range []struct {
		name    string
		asOf    time.Time
		dataDay string
		final   bool
	}{
		{"周二 01:05（凌晨部署后补扫）", at("2026-12-22", 1, 5), "2026-12-21", true},
		{"周一 08:28（上一交易日是周五）", at("2026-12-21", 8, 28), "2026-12-18", true},
		{"周日快照留到周一盘前", at("2026-12-20", 10, 0), "2026-12-18", true},
		{"竞价撮合后 09:26", at("2026-12-22", 9, 26), "2026-12-22", false},
		{"盘中 10:00", at("2026-12-22", 10, 0), "2026-12-22", false},
		{"午休 12:00", at("2026-12-22", 12, 0), "2026-12-22", false},
		{"收盘后 15:06", at("2026-12-22", 15, 6), "2026-12-22", true},
		{"周六 10:00", at("2026-12-19", 10, 0), "2026-12-18", true},
	} {
		srv.now = func() time.Time { return c.asOf }
		snap := &job.HomeMarketSnapshot{AsOf: c.asOf, Day: c.asOf.Format(time.DateOnly), Breadth: job.HomeBreadth{AmountSH: 6e11, AmountSZ: 7.6e11}}
		a := srv.homeAmountFor(snap)
		if a.DataDay != c.dataDay || a.Final != c.final || a.Today != 1.36e12 {
			t.Errorf("%s：%+v，数据日应为 %s、全天=%v", c.name, a, c.dataDay, c.final)
		}
	}
}

// v1.0.0 验收：零点后重启、补扫了一轮，行情还是上一交易日的，成交额仍和它的上一交易日比，不能因为过了零点就没了。
func TestHomeAmountComparesAfterMidnightRescan(t *testing.T) {
	srv, _, _ := newTestServerWithStore(t)
	pts := func(total float64) []job.AmountPoint {
		return []job.AmountPoint{{Minute: 10 * 60, Amount: total / 3}, {Minute: 15 * 60, Amount: total}}
	}
	srv.home.market.SeedAmountCurves("2026-12-24", pts(1.2e12), "2026-12-23", pts(1.3128e12))
	snap := func(asOf time.Time) *job.HomeMarketSnapshot {
		srv.now = func() time.Time { return asOf }
		return &job.HomeMarketSnapshot{AsOf: asOf, Day: asOf.Format(time.DateOnly), QuoteDay: "2026-12-24", Breadth: job.HomeBreadth{AmountSH: 5e11, AmountSZ: 7e11}}
	}
	for _, asOf := range []time.Time{at("2026-12-24", 21, 32), at("2026-12-25", 0, 20), at("2026-12-25", 9, 10)} {
		a := srv.homeAmountFor(snap(asOf))
		if !a.Final || a.Comparable || a.DataDay != "2026-12-24" || a.PrevDay != "2026-12-23" || a.PrevTotal != 1.3128e12 {
			t.Errorf("%s：%+v", asOf.Format(time.DateTime), a)
		}
		if cmp := srv.cloudAmountCompare(snap(asOf)); cmp["final"] != true || cmp["prevTotal"] != 1.3128e12 {
			t.Errorf("%s 云图：%v", asOf.Format(time.DateTime), cmp)
		}
	}
}
