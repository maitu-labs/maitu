package web

import (
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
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
		ref     float64
		want    holdingMark
		amounts bool
	}{
		{"实时报价", LiveQuote{Price: 10.5, PreClose: 10.2, Time: "2026-12-21 10:00:00"}, true, "600000", 10.2,
			holdingMark{Price: 10.5, PreClose: 10.2, Time: "2026-12-21 10:00:00"}, true},
		{"引擎标出的待核按本地收盘", LiveQuote{PreClose: 4.05, Suspect: true}, true, "510300", 4.05,
			holdingMark{Price: 4.05, PreClose: 4.05, Suspect: true}, true},
		{"10 倍价进待核", LiveQuote{Price: 41, PreClose: 40.5}, true, "510300", 4.05,
			holdingMark{Price: 4.05, PreClose: 4.05, Suspect: true}, true},
		{"现价偏离昨收进待核", LiveQuote{Price: 41, PreClose: 4.05}, true, "510300", 4.05,
			holdingMark{Price: 4.05, PreClose: 4.05, Suspect: true}, true},
		{"上市第 2 天涨 80% 不拦", LiveQuote{Price: 36, PreClose: 20}, true, "301999", 20,
			holdingMark{Price: 36, PreClose: 20}, true},
		{"没有本地日线不核对", LiveQuote{Price: 36, PreClose: 20}, true, "301999", 0,
			holdingMark{Price: 36, PreClose: 20}, true},
		{"缺实时报价用全市场扫描", LiveQuote{}, false, "600001", 10,
			holdingMark{Price: 11, PreClose: 10, Time: "2026-12-21 10:00:00"}, true},
		{"扫描的价同样过护栏", LiveQuote{}, false, "600002", 9.9,
			holdingMark{Price: 9.9, PreClose: 9.9, Suspect: true}, true},
		{"都取不到", LiveQuote{}, false, "600003", 10, holdingMark{}, false},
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

func TestHoldingRefClose(t *testing.T) {
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, ds.Shanghai)
	if got := holdingRefClose(4.05, "2026-12-18", now); got != 4.05 {
		t.Fatalf("recent ref = %v", got)
	}
	if got := holdingRefClose(4.05, "2026-11-30", now); got != 0 {
		t.Fatalf("stale ref (21 days) must not be used: %v", got)
	}
	if got := holdingRefClose(0, "2026-12-18", now); got != 0 {
		t.Fatalf("no close: %v", got)
	}
	if got := (mydayBase{closes: []float64{3.9, 4.05}, lastDay: "2026-12-18"}).refClose(now); got != 4.05 {
		t.Fatalf("base ref = %v", got)
	}
	if got := (mydayBase{}).refClose(now); got != 0 {
		t.Fatalf("empty base ref = %v", got)
	}
}
