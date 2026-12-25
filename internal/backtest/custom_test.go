package backtest

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"
)

func makeSyntheticSeries(n int) []CustomSeriesPoint {
	pts := make([]CustomSeriesPoint, n)
	start := time.Date(2020, 1, 2, 0, 0, 0, 0, time.UTC)
	d := start
	for i := 0; i < n; i++ {
		for d.Weekday() == time.Saturday || d.Weekday() == time.Sunday {
			d = d.AddDate(0, 0, 1)
		}
		// 周期波浪走势 + 温和上升趋势，保证均线/RSI/温度计都能稳定触发买卖
		wave := math.Sin(float64(i)/18.0)*20 + float64(i)*0.12
		closeVal := 100 + wave
		tsVal := 50 + 35*math.Sin(float64(i)/18.0)
		pts[i] = CustomSeriesPoint{
			Date:     d.Format("2006-01-02"),
			Close:    closeVal,
			ThermoTS: tsVal,
			ThermoV:  tsVal,
			PE:       15 + 5*math.Sin(float64(i)/25.0),
			PB:       1.8,
		}
		d = d.AddDate(0, 0, 1)
	}
	return pts
}

func TestRunCustomDualMAAndSplit(t *testing.T) {
	pts := makeSyntheticSeries(500)
	spec := CustomSpec{
		Target:      CustomTarget{Kind: "index", Code: "000300", Name: "沪深300"},
		BuyLogic:    "and",
		BuyRules:    []CustomRule{{Type: "ma_cross", Op: "cross_up", Param1: 5, Param2: 20}},
		SellLogic:   "or",
		SellRules:   []CustomRule{{Type: "ma_cross", Op: "cross_down", Param1: 5, Param2: 20}},
		PositionPct: 1.0,
		TrailingPct: 8,
		From:        pts[40].Date,
		Split:       pts[280].Date,
		CostBps:     5,
	}
	if err := ValidateCustomSpec(&spec); err != nil {
		t.Fatal(err)
	}
	res := RunCustom(pts, spec)
	if res.Days != 460 || len(res.Equity) != 460 || len(res.BenchEquity) != 460 {
		t.Fatalf("unexpected days/equity len: %d %d", res.Days, len(res.Equity))
	}
	if len(res.Trades) == 0 || len(res.Marks) == 0 {
		t.Fatalf("expected trades & marks, got %d / %d", len(res.Trades), len(res.Marks))
	}
	if res.InSample == nil || res.OutSample == nil {
		t.Fatalf("expected in/out sample metrics")
	}
	if res.InSample.Days+res.OutSample.Days != res.Days {
		t.Fatalf("split days mismatch: %d + %d != %d", res.InSample.Days, res.OutSample.Days, res.Days)
	}
}

func TestRunCustomThermoAndStopLoss(t *testing.T) {
	pts := makeSyntheticSeries(300)
	spec := CustomSpec{
		Target:      CustomTarget{Kind: "fund", Code: "513180", Name: "恒生科技ETF"},
		BuyLogic:    "and",
		BuyRules:    []CustomRule{{Type: "thermo", Op: "lte", Value: 25}},
		SellLogic:   "or",
		SellRules:   []CustomRule{{Type: "thermo", Op: "gte", Value: 75}},
		PositionPct: 0.8,
		StopLossPct: 5,
		From:        pts[10].Date,
	}
	if err := ValidateCustomSpec(&spec); err != nil {
		t.Fatal(err)
	}
	res := RunCustom(pts, spec)
	if len(res.Trades) == 0 {
		t.Fatalf("expected thermo trades")
	}
	for i, date := range res.Dates {
		for _, mark := range res.Marks {
			if mark.Side == "buy" && mark.Date == date && res.Position[i] > 0.8001 {
				t.Fatalf("bought beyond target 0.8: %v", res.Position[i])
			}
		}
	}
}

func TestPhasedEntryUsesShareWeightedCostForTakeProfit(t *testing.T) {
	points := []CustomSeriesPoint{
		{Date: "2026-11-24", Close: 10, PE: 3},
		{Date: "2026-11-25", Close: 10, PE: 1},
		{Date: "2026-11-26", Close: 5, PE: 1},
		{Date: "2026-11-27", Close: 8.1, PE: 1},
	}
	spec := CustomSpec{PositionPct: 1, BuyStepPct: 0.5, TakeProfitPct: 20,
		BuyRules: []CustomRule{{Type: "pe", Op: "lt", Value: 2}}}
	result := RunCustom(points, spec)
	if len(result.Trades) != 1 {
		t.Fatalf("expected one trade: %+v", result.Trades)
	}
	trade := result.Trades[0]
	if trade.BuyPrice != 6.6667 || trade.SellDate != points[3].Date || trade.Open || trade.Ret != .215 {
		t.Fatalf("expected break at +21.5%% from cost 6.6667: %+v", trade)
	}
}

func TestStopLossCooldownAppliesWhileFlat(t *testing.T) {
	prices := []float64{10, 10, 8, 8, 8, 8}
	var points []CustomSeriesPoint
	for i, price := range prices {
		points = append(points, CustomSeriesPoint{Date: fmt.Sprintf("2026-11-%02d", 20+i), Close: price, PE: 1})
	}
	spec := CustomSpec{PositionPct: 1, StopLossPct: 10, CooldownDays: 3,
		BuyRules: []CustomRule{{Type: "pe", Op: "lt", Value: 2}}}
	result := RunCustom(points, spec)
	if len(result.Marks) != 3 || result.Marks[1].Side != "sell" || result.Marks[2].Date != points[5].Date {
		t.Fatalf("reentry should wait for the three-session cooldown: %+v", result.Marks)
	}
}

func TestLaggedCooldownUsesExecutionIntervals(t *testing.T) {
	points := []CustomSeriesPoint{
		{Date: "2026-11-20", Close: 10, PE: 3},
		{Date: "2026-11-21", Close: 10, PE: 1}, // 买入信号
		{Date: "2026-11-22", Close: 10, PE: 3},
		{Date: "2026-11-23", Close: 8, PE: 3}, // 止损信号
		{Date: "2026-11-24", Close: 8, PE: 3},
		{Date: "2026-11-25", Close: 8, PE: 1}, // 与止损信号相隔三根，应允许重新入场
		{Date: "2026-11-26", Close: 8, PE: 1},
		{Date: "2026-11-27", Close: 8, PE: 1},
	}
	spec := CustomSpec{Target: CustomTarget{Kind: "fund", Code: "513180"}, PositionPct: 1,
		StopLossPct: 10, CooldownDays: 3, ExecLag: 1,
		BuyRules: []CustomRule{{Type: "pe", Op: "lt", Value: 2}}}
	result := RunCustom(points, spec)
	if len(result.Marks) != 3 || result.Marks[1].Side != "sell" || result.Marks[2].Side != "buy" || result.Marks[2].Date != points[7].Date {
		t.Fatalf("constant lag should preserve the three-session interval: %+v", result.Marks)
	}
}

func TestATRPercentageUsesWilderSmoothing(t *testing.T) {
	var points []CustomSeriesPoint
	for _, tr := range []float64{2, 6, 2, 10} {
		points = append(points, CustomSeriesPoint{Close: 100, High: 100 + tr/2, Low: 100 - tr/2})
	}
	values := newIndicatorCache(points).getATRPct(2)
	if !math.IsNaN(values[0]) || values[1] != 4 || values[2] != 3 || values[3] != 6.5 {
		t.Fatalf("Wilder ATR= %v, want [NaN 4 3 6.5]", values)
	}
}

func TestStockBacktestDefersAnOrderFromLimitUp(t *testing.T) {
	points := []CustomSeriesPoint{
		{Date: "2026-11-23", Close: 10, High: 10, Low: 9.8, Volume: 1000, PE: 3},
		{Date: "2026-11-24", Close: 11, High: 11, Low: 10.5, Volume: 1000, PE: 1},
		{Date: "2026-11-25", Close: 11, High: 11, Low: 11, VolumeKnown: true, PE: 1},
		{Date: "2026-11-26", Close: 10.8, High: 11, Low: 10.5, Volume: 1000, PE: 1},
	}
	spec := CustomSpec{Target: CustomTarget{Kind: "stock", Code: "600000"}, PositionPct: 1,
		InitialCash: 2500, StopLossPct: 5, BuyRules: []CustomRule{{Type: "pe", Op: "lt", Value: 2}}}
	result := RunCustom(points, spec)
	if len(result.Marks) != 1 || result.Marks[0].Date != points[3].Date || result.Position[3] != .864 {
		t.Fatalf("expected two lots after limit-up and suspension: %+v, %v", result.Marks, result.Position)
	}
	spec.RoundLots = new(false)
	if full := RunCustom(points, spec); full.Position[3] != 1 {
		t.Fatalf("with lot sizing disabled the same order should reach full weight, got %v", full.Position)
	}
}

func TestStockBacktestDefersSaleFromLimitDown(t *testing.T) {
	points := []CustomSeriesPoint{
		{Date: "2026-11-23", Close: 10, PE: 3},
		{Date: "2026-11-24", Close: 10, PE: 1},
		{Date: "2026-11-25", Close: 9, High: 9.5, Low: 9, PE: 3},
		{Date: "2026-11-26", Close: 8.5, High: 9, Low: 8.2, PE: 3},
	}
	spec := CustomSpec{Target: CustomTarget{Kind: "stock", Code: "600000"}, PositionPct: 1,
		InitialCash: 2500, StopLossPct: 5, BuyRules: []CustomRule{{Type: "pe", Op: "lt", Value: 2}}}
	result := RunCustom(points, spec)
	if len(result.Marks) != 2 || result.Marks[1].Date != points[3].Date || result.Marks[1].Side != "sell" || result.Position[3] != 0 {
		t.Fatalf("expected deferred sell on next executable close: %+v, %v", result.Marks, result.Position)
	}
}

func TestBlockedPendingBuyExpiresWhenStopLossTriggers(t *testing.T) {
	points := []CustomSeriesPoint{
		{Date: "2026-11-23", Close: 10, High: 10, Low: 9.8, Volume: 1000, PE: 3},
		{Date: "2026-11-24", Close: 10, High: 10, Low: 9.8, Volume: 1000, PE: 1},
		{Date: "2026-11-25", Close: 12, High: 12, Low: 12, Volume: 1000, PE: 1},      // 创业板涨停，第二批买单顺延
		{Date: "2026-11-26", Close: 10, High: 10, Low: 10, VolumeKnown: true, PE: 1}, // 停牌
		{Date: "2026-11-27", Close: 9, High: 9, Low: 9, Volume: 1000, PE: 3},
	}
	spec := CustomSpec{Target: CustomTarget{Kind: "stock", Code: "300001"}, PositionPct: 1,
		BuyStepPct: .5, InitialCash: 2500, StopLossPct: 8,
		BuyRules: []CustomRule{{Type: "pe", Op: "lt", Value: 2}}}
	result := RunCustom(points, spec)
	var hasStopLoss bool
	for _, mark := range result.Marks {
		if mark.Side == "sell" && mark.Date == points[4].Date {
			hasStopLoss = true
		}
	}
	if !hasStopLoss || result.Position[4] != 0 {
		t.Fatalf("pending buy must not suppress stop loss: marks=%+v position=%v", result.Marks, result.Position)
	}
	var canceledBuy bool
	for _, mark := range result.Marks {
		if mark.Side == "cancel" && strings.Contains(mark.Reason, "止损/卖出优先") {
			canceledBuy = true
		}
	}
	if !canceledBuy {
		t.Fatalf("stop loss should mark the overridden pending buy: %+v", result.Marks)
	}
	if result.HasPending || result.PendingTargetWeight != 0 {
		t.Fatalf("cleared pending buy must not leave a follow target: pending=%v weight=%v", result.HasPending, result.PendingTargetWeight)
	}
}

func TestBlockedFinalSellExposesZeroPendingTarget(t *testing.T) {
	points := []CustomSeriesPoint{
		{Date: "2026-11-23", Close: 10, High: 10, Low: 10, PE: 3},
		{Date: "2026-11-24", Close: 10, High: 10, Low: 10, Volume: 1000, PE: 1},
		{Date: "2026-11-25", Close: 9, High: 9, Low: 9, Volume: 1000, PE: 3},
	}
	spec := CustomSpec{Target: CustomTarget{Kind: "stock", Code: "600000"}, PositionPct: 1,
		StopLossPct: 5, BuyRules: []CustomRule{{Type: "pe", Op: "lt", Value: 2}}}
	result := RunCustom(points, spec)
	if !result.HasPending || result.PendingTargetWeight != 0 {
		t.Fatalf("blocked final sell must preserve an explicit zero target: pending=%v weight=%v marks=%+v position=%v target=%v", result.HasPending, result.PendingTargetWeight, result.Marks, result.Position, result.TargetWeight)
	}
}

func TestValidateCustomSpecErrors(t *testing.T) {
	var empty CustomSpec
	if err := ValidateCustomSpec(&empty); err == nil {
		t.Fatal("expected error for empty buy rules")
	}
	noExit := CustomSpec{BuyRules: []CustomRule{{Type: "macd", Op: "cross_up"}}}
	if err := ValidateCustomSpec(&noExit); err == nil {
		t.Fatal("expected error when neither sell rules nor stop/take profit configured")
	}
}

func TestRunCustomPhasedScalingAndNewFactors(t *testing.T) {
	pts := makeSyntheticSeries(360)
	for i := range pts {
		pts[i].High = pts[i].Close * 1.02
		pts[i].Low = pts[i].Close * 0.98
		pts[i].Volume = 10000 + float64(i%7)*3000
	}
	spec := CustomSpec{
		Target:   CustomTarget{Kind: "stock", Code: "600519", Name: "示例"},
		BuyLogic: "or",
		BuyRules: []CustomRule{
			{Type: "bias", Op: "lte", Param1: 20, Value: -5},
			{Type: "drawdown", Op: "lte", Param1: 40, Value: 10},
			{Type: "kdj", Op: "cross_up", Param1: 9},
		},
		SellLogic: "or",
		SellRules: []CustomRule{
			{Type: "bias", Op: "gte", Param1: 20, Value: 8},
			{Type: "breakout", Op: "lt", Param1: 10},
		},
		PositionPct:  0.9,
		BuyStepPct:   0.3,
		SellStepPct:  0.5,
		CooldownDays: 4,
		AddDropPct:   3,
		From:         pts[45].Date,
	}
	if err := ValidateCustomSpec(&spec); err != nil {
		t.Fatal(err)
	}
	res := RunCustom(pts, spec)
	if len(res.Trades) == 0 {
		t.Fatalf("expected phased trades")
	}
	hasPartialPos := false
	for _, p := range res.Position {
		if p > 0.05 && p < 0.85 {
			hasPartialPos = true
			break
		}
	}
	if !hasPartialPos {
		t.Fatalf("expected phased partial positions between 0 and 0.9")
	}
}
