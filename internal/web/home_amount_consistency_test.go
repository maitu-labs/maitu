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
