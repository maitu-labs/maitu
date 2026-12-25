package store

import (
	"context"
	"math"
	"testing"

	ds "market-thermometer/internal/datasource"
)

// v4 P4：市值换算基数取截至扫描日最近一个有估值的交易日（两种分析库引擎同一 SQL）。
func TestMarketCapBases(t *testing.T) {
	st := openBoardsStore(t)
	ctx := context.Background()
	for _, q := range []string{
		`INSERT INTO stock_bar(code,d,close,mult,source) VALUES ('600519',20261209,1500,1,'t'),('600519',20261210,1520,1,'t'),('600519',20261211,1530,1,'t'),('000001',20261210,12,1,'t')`,
		`INSERT INTO stock_daily_ext(code,d,total_mv,float_mv) VALUES ('600519',20261209,1.5e12,1.5e12),('600519',20261210,1.52e12,1.52e12),('600519',20261211,1.53e12,1.53e12),('000001',20261210,2.4e11,NULL),('000002',20261001,1e10,1e10)`,
	} {
		if _, err := st.duck.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	bases, err := st.MarketCapBases(ctx, "2026-12-11")
	if err != nil {
		t.Fatal(err)
	}
	if b := bases["600519"]; b.Day != 20261211 || b.TotalMV != 1.53e12 || b.Close != 1530 {
		t.Fatalf("应优先取扫描日的市值和收盘价：%+v", b)
	}
	if b := bases["000001"]; b.Day != 20261210 || b.FloatMV != 0 {
		t.Fatalf("流通市值缺失应为 0：%+v", b)
	}
	if _, ok := bases["000002"]; ok {
		t.Fatal("超过 30 天没更新的估值不应给市值")
	}
	total, float := IntradayCaps(bases["600519"], 1550.4, 1520)
	if math.Abs(total-1.53e12*1550.4/1530) > 1 || math.Abs(float-total) > 1 {
		t.Fatalf("市值换算：%v %v", total, float)
	}
	// 停牌（现价 0）按昨收；基数日收盘缺失时退回按昨收比例。
	if total, _ := IntradayCaps(MarketCapBase{TotalMV: 100, Close: 10}, 0, 10); total != 100 {
		t.Fatalf("停牌按昨收：%v", total)
	}
	if total, _ := IntradayCaps(MarketCapBase{TotalMV: 100}, 11, 10); math.Abs(total-110) > 1e-9 {
		t.Fatalf("无基数收盘价：%v", total)
	}
	if total, _ := IntradayCaps(MarketCapBase{TotalMV: 100}, 0, 0); total != 0 {
		t.Fatalf("没有价格不给市值：%v", total)
	}
}

func TestIntradayCapsOnExDate(t *testing.T) {
	ctx := t.Context()
	st := openOHLCStore(t)
	shares := map[string][]ds.ShareChange{
		"600000": {{Date: "2026-12-11", Bonus: 1}},
		"600001": {{Date: "2026-12-11", Cash: 1}, {Date: "2026-12-12", Bonus: 1}},
		"600002": {{Date: "2026-12-11", Bonus: 1}, {Date: "2026-12-11", Total: 210, Float: 90}},
	}
	if err := st.SaveShareChanges(ctx, shares); err != nil {
		t.Fatal(err)
	}
	for code := range shares {
		if err := st.SaveStockBatch(ctx, map[string]map[string][]ds.StockBar{"tdx": {code: {{Date: "2026-12-10", Close: 10, Mult: 1}}}},
			map[string][]ds.StockExt{code: {{Date: "2026-12-10", TotalMV: vf(1000), FloatMV: vf(500)}}}); err != nil {
			t.Fatal(err)
		}
	}
	bases, err := st.MarketCapBases(ctx, "2026-12-11")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		code            string
		px, total, free float64
	}{{"600000", 5, 1000, 500}, {"600001", 9, 900, 450}, {"600002", 5, 1050, 450}} {
		if total, free := IntradayCaps(bases[tc.code], tc.px, tc.px); total != tc.total || free != tc.free {
			t.Errorf("%s 得 %v %v", tc.code, total, free)
		}
	}
}

func TestMarketCapUnconfirmedSameDaySplit(t *testing.T) {
	ctx := t.Context()
	st := openOHLCStore(t)
	if err := st.SaveStockBatch(ctx, map[string]map[string][]ds.StockBar{"tdx": {"600000": {{Date: "2026-12-10", Close: 10, Mult: 1}, {Date: "2026-12-11", Close: 5, Mult: 1}}}},
		map[string][]ds.StockExt{"600000": {{Date: "2026-12-11", TotalMV: vf(500)}}}); err != nil {
		t.Fatal(err)
	}
	verify := func(want float64) {
		t.Helper()
		bases, err := st.MarketCapBases(ctx, "2026-12-11")
		if err != nil {
			t.Fatal(err)
		}
		if mv, _ := IntradayCaps(bases["600000"], 5, 5); mv != want {
			t.Fatalf("得到 %v 希望 %v", mv, want)
		}
	}
	verify(0)
	if err := st.SaveShareChanges(ctx, map[string][]ds.ShareChange{"600000": {{Date: "2025-01-02", Total: 100}, {Date: "2026-12-11", Bonus: 1}}}); err != nil {
		t.Fatal(err)
	}
	verify(1000)
}
