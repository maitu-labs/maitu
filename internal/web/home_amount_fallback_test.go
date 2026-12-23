package web

import (
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
)

func at(day string, hh, mm int) time.Time {
	d, _ := time.ParseInLocation(time.DateOnly, day, ds.Shanghai)
	return time.Date(d.Year(), d.Month(), d.Day(), hh, mm, 0, 0, ds.Shanghai)
}

func fp(v float64) *float64 { return &v }

// 成交额“较上一交易日”兜底：没有上一交易日的分钟曲线时用本地日线的上一交易日全天；周末扫到的是周五收盘，和周四比；收盘后标 final。
func TestHomeBreadthPrevDayFallback(t *testing.T) {
	srv, _, st := newTestServerWithStore(t)
	srv.home.dailyMin = 1 // 只种一两只股票，不测“只数够不够”（见 home_amount_filling_test.go）
	row := func(date string, amount float64) ds.StockExt {
		return ds.StockExt{Date: date, Open: 10, High: 11, Low: 9, Volume: 1e6, Amount: amount}
	}
	if err := st.SaveStockExt(t.Context(), map[string][]ds.StockExt{
		"600000": {row("2026-12-10", 6e11), row("2026-12-11", 7e11)}, "000001": {row("2026-12-10", 5e11), row("2026-12-11", 5e11)}, "920000": {row("2026-12-10", 9e11)},
	}); err != nil {
		t.Fatal(err)
	}
	snap := &job.HomeMarketSnapshot{AsOf: at("2026-12-11", 10, 30), Day: "2026-12-11",
		Breadth: job.HomeBreadth{AmountSH: 3e11, AmountSZ: 2e11}}
	srv.now = func() time.Time { return at("2026-12-11", 10, 30) }
	amount, _ := srv.homeBreadthView(snap)["amount"].(map[string]any)
	if amount["prevSource"] != "daily" || amount["prevTotal"] != 11e11 || amount["prevDay"] != "2026-12-10" || amount["comparable"] != false {
		t.Fatalf("盘中用日线兜底上一交易日全天（只算沪深 A 股）：%v", amount)
	}
	if _, final := amount["final"]; final {
		t.Fatalf("盘中不是全天：%v", amount)
	}
	closed := &job.HomeMarketSnapshot{AsOf: at("2026-12-11", 15, 2), Day: "2026-12-11", Breadth: snap.Breadth}
	if amount, _ = srv.homeBreadthView(closed)["amount"].(map[string]any); amount["final"] != true {
		t.Fatalf("收盘后标 final：%v", amount)
	}
	weekend := &job.HomeMarketSnapshot{AsOf: at("2026-12-12", 10, 0), Day: "2026-12-12", Breadth: snap.Breadth}
	srv.now = func() time.Time { return at("2026-12-12", 10, 0) }
	if amount, _ = srv.homeBreadthView(weekend)["amount"].(map[string]any); amount["prevDay"] != "2026-12-10" || amount["prevTotal"] != 11e11 || amount["final"] != true {
		t.Fatalf("周六扫到的是周五收盘（已是全天），和周四全天比，不和周五自己比：%v", amount)
	}
}

// v4 P17：云图左栏“较昨日同时”与今日页市场带同一兜底：周六打开时云图不再写“暂无上一交易日数据”，
// 而是和今日页一样比上一交易日全天（final）；盘中只给上一交易日全天，不比放量缩量。
func TestCloudAmountComparePrevDayFallback(t *testing.T) {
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
	breadth := job.HomeBreadth{AmountSH: 7e11, AmountSZ: 5e11}
	srv.now = func() time.Time { return at("2026-12-11", 10, 30) }
	cmp := srv.cloudAmountCompare(&job.HomeMarketSnapshot{AsOf: at("2026-12-11", 10, 30), Day: "2026-12-11", Breadth: breadth})
	if cmp["prevSource"] != "daily" || cmp["prevTotal"] != 11e11 || cmp["comparable"] != false || cmp["final"] != nil {
		t.Fatalf("盘中只给上一交易日全天：%v", cmp)
	}
	srv.now = func() time.Time { return at("2026-12-12", 10, 0) }
	cmp = srv.cloudAmountCompare(&job.HomeMarketSnapshot{AsOf: at("2026-12-12", 10, 0), Day: "2026-12-12", Breadth: breadth})
	if cmp["prevDay"] != "2026-12-10" || cmp["prevTotal"] != 11e11 || cmp["final"] != true || cmp["today"] != 12e11 {
		t.Fatalf("周六：周五全天和周四全天比：%v", cmp)
	}
}
