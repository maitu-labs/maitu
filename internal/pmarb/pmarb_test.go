package pmarb

import (
	"math"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
)

func TestScanBinaryAndNegRisk(t *testing.T) {
	ev := ds.PMEvent{Slug: "btc-test", Title: "BTC Test"}
	m := ds.PMMarket{ConditionID: "c1", Outcomes: []string{"Up", "Down"}, Tokens: []string{"t0", "t1"}, FeeRate: 0.01}
	// Up ask 0.45, Up bid 0.50 -> Down ask = 1 - 0.50 = 0.50; sum = 0.95 < 1.00
	book := ds.Book{
		Bids: []ds.BookLevel{{Price: 0.50, Size: 100}},
		Asks: []ds.BookLevel{{Price: 0.45, Size: 100}},
	}
	opp, ok := ScanBinary(ev, m, book, 50)
	if !ok || opp.Shares != 50 || opp.RawSumAsk != 0.95 || opp.NetProfit <= 0 {
		t.Fatalf("binary arb %+v %v", opp, ok)
	}

	// NegRisk 3 个互斥结果，卖一合计 0.92，无手续费 -> 每份净利 0.08
	nrEv := ds.PMEvent{
		Slug: "fed-rate", Title: "Fed Rate", NegRisk: true,
		Markets: []ds.PMMarket{
			{ConditionID: "m1", GroupTitle: "Cut", Outcomes: []string{"Yes", "No"}, Tokens: []string{"a1", "no-a1"}},
			{ConditionID: "m2", GroupTitle: "Hold", Outcomes: []string{"Yes", "No"}, Tokens: []string{"a2", "no-a2"}},
			{ConditionID: "m3", GroupTitle: "Hike", Outcomes: []string{"Yes", "No"}, Tokens: []string{"a3", "no-a3"}},
		},
	}
	books := map[string]ds.Book{
		"a1": {Token: "a1", Asks: []ds.BookLevel{{Price: 0.30, Size: 40}}},
		"a2": {Token: "a2", Asks: []ds.BookLevel{{Price: 0.50, Size: 60}}},
		"a3": {Token: "a3", Asks: []ds.BookLevel{{Price: 0.12, Size: 80}}},
	}
	nr, ok := ScanNegRisk(nrEv, books, 50, time.Unix(1, 0))
	if !ok || nr.Shares != 40 || math.Abs(nr.NetPerUnit-0.08) > 1e-6 {
		t.Fatalf("negrisk arb %+v %v", nr, ok)
	}
	// 缺一条腿的盘口不能误报
	delete(books, "a3")
	if _, ok := ScanNegRisk(nrEv, books, 50, time.Unix(1, 0)); ok {
		t.Fatal("should reject incomplete negrisk books")
	}
}

func TestNegRiskRequiresCoverageAndMinimum(t *testing.T) {
	ev := ds.PMEvent{NegRisk: true, Markets: []ds.PMMarket{{Outcomes: []string{"Yes", "No"}, Tokens: []string{"a", "no-a"}}, {Outcomes: []string{"Yes", "No"}, Tokens: []string{"b", "no-b"}}, {Closed: true, Winner: 0, Tokens: []string{"c", "no-c"}, Outcomes: []string{"Yes", "No"}}}}
	books := map[string]ds.Book{"a": {Token: "a", Asks: []ds.BookLevel{{Price: .1, Size: 20}}}, "b": {Token: "b", Asks: []ds.BookLevel{{Price: .2, Size: 20}}}}
	for _, winner := range []int{0, -1, 1} {
		ev.Markets[2].Winner = winner
		if _, ok := ScanNegRisk(ev, books, 10, time.Unix(1, 0)); ok != (winner == 1) {
			t.Errorf("winner=%d, got %t", winner, ok)
		}
	}
	valid := books["a"]
	for _, token := range []string{"", "no-a"} {
		mismatched := valid
		mismatched.Token = token
		books["a"] = mismatched
		if _, ok := ScanNegRisk(ev, books, 10, time.Unix(1, 0)); ok {
			t.Error("missing or mismatched token")
		}
	}
	books["a"] = valid
	ev.Markets[0].MinSize = 11
	if _, ok := ScanNegRisk(ev, books, 10, time.Unix(1, 0)); ok {
		t.Error("below minimum")
	}
}

func TestNegRiskRejectsUnverifiedLegs(t *testing.T) {
	yesNo := []string{"Yes", "No"}
	tokens := []string{"a", "no-a"}
	books := map[string]ds.Book{"a": {Token: "a", Asks: []ds.BookLevel{{Price: .1, Size: 20}}}, "b": {Token: "b", Asks: []ds.BookLevel{{Price: .2, Size: 20}}}}
	for _, leg := range []ds.PMMarket{
		{Tokens: tokens, Outcomes: []string{"No", "Yes"}},
		{Tokens: tokens},
		{Tokens: []string{"a"}, Outcomes: yesNo},
		{Tokens: []string{"a", ""}, Outcomes: yesNo},
		{Tokens: []string{"a", "a"}, Outcomes: yesNo},
		{Tokens: []string{"a", "b"}, Outcomes: yesNo},
		{Tokens: tokens, Outcomes: yesNo, End: time.Unix(1, 0)},
	} {
		ev := ds.PMEvent{NegRisk: true, Markets: []ds.PMMarket{leg, {Tokens: []string{"b", "no-b"}, Outcomes: yesNo}}}
		if opp, ok := ScanNegRisk(ev, books, 10, time.Unix(1, 0)); ok {
			t.Errorf("invalid leg %+v: %+v", leg, opp)
		}
	}
}
