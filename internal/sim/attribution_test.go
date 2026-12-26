package sim

import (
	"math"
	"testing"

	ds "market-thermometer/internal/datasource"
)

func TestHoldingAttributionReconcilesWithAccountEquity(t *testing.T) {
	dates := []string{"2026-01-05", "2026-01-06", "2026-01-07", "2026-01-08", "2026-01-09"}
	params := DefaultParams()
	params.StampDuty = .001
	in := Input{Start: dates[0], Cash: 20000, Calendar: dates, Params: params,
		Bars: map[string][]ds.StockBar{
			"600000": {{Date: dates[0], Close: 10, Mult: 1}, {Date: dates[1], Close: 5.5, Mult: 2}, {Date: dates[2], Close: 6, Mult: 1}, {Date: dates[4], Close: 6.5, Mult: 1}},
			"510300": {{Date: dates[1], Close: 2, Mult: 1}, {Date: dates[3], Close: 1.8, Mult: 1}},
		}, Orders: []Order{
			{ID: 1, Code: "600000", Kind: "stock", Side: Buy, Qty: 1000, Amount: 10000, Fee: 5, Status: StatusFilled, FillDate: dates[0], FillPrice: 10},
			{ID: 2, Code: "510300", Kind: "fund", Side: Buy, Qty: 500, Amount: 1000, Fee: 5, Status: StatusFilled, FillDate: dates[1], FillPrice: 2},
			{ID: 3, Code: "600000", Kind: "stock", Side: Sell, Qty: 1000, Amount: 6000, Fee: 11, Status: StatusFilled, FillDate: dates[2], FillPrice: 6},
			{ID: 4, Code: "510300", Kind: "fund", Side: Sell, Qty: 500, Amount: 900, Fee: 5, Status: StatusFilled, FillDate: dates[3], FillPrice: 1.8},
			{ID: 5, Code: "510310", Kind: "fund", Side: Buy, Qty: 500, Status: StatusCanceled},
		},
	}
	_, state := Replay(in)
	if len(state.Attribution) != 2 {
		t.Fatalf("attribution: %+v", state.Attribution)
	}
	fund, stock := state.Attribution[0], state.Attribution[1]
	if stock.Realized != 986.5 || stock.Unrealized != 1497.5 || stock.StampDuty != 6 || stock.Commission != 10 || *stock.WinRate != 1 || *stock.AvgHoldDays != 2 {
		t.Fatalf("stock attribution after share split and partial sale: %+v", stock)
	}
	if fund.Realized != -110 || fund.Unrealized != 0 || fund.StampDuty != 0 || fund.Commission != 10 || *fund.WinRate != 0 || *fund.AvgHoldDays != 2 {
		t.Fatalf("closed ETF attribution: %+v", fund)
	}
	if net := fund.Realized + stock.Realized + stock.Unrealized; math.Abs(net-(state.Equity-in.Cash)) > 1e-9 {
		t.Fatalf("per-holding contributions %.2f do not reconcile with account equity %.2f", net, state.Equity-in.Cash)
	}
	if math.Abs(*fund.Contribution+*stock.Contribution-1) > 1e-9 || fund.Commission+stock.Commission+stock.StampDuty != state.Fees {
		t.Fatalf("contribution and fee totals do not reconcile: %+v", state)
	}
	// 以上一收盘为起点，当天先送转再估值。区间内部分卖出、买入又清仓，停牌沿用前收。
	for _, tt := range []struct {
		from                         string
		stock, fund, fees, base, sum float64
		count                        int
	}{
		{dates[0], 2484, -110, 26, 20000, 2374, 2},
		{dates[1], 2489, -110, 21, 19995, 2379, 2},
		{dates[2], 1489, -105, 16, 20990, 1384, 2},
		{dates[4], 500, 0, 0, 21874, 500, 1},
		{"2026-01-12", 0, 0, 0, 22374, 0, 0},
	} {
		in.AttributionFrom = tt.from
		_, s := Replay(in)
		if len(s.Attribution) != tt.count || s.AttributionBase != tt.base || s.Equity != state.Equity {
			t.Fatalf("%s 基点或条数错误：%+v", tt.from, s)
		}
		net := map[string]float64{}
		var fees, sum float64
		for _, row := range s.Attribution {
			net[row.Code] = row.Realized + row.Unrealized
			fees += row.Commission + row.StampDuty
			sum += net[row.Code]
			if row.Contribution == nil || math.Abs(*row.Contribution-net[row.Code]/tt.sum) > 1e-9 {
				t.Fatalf("%s 贡献占比：%+v", tt.from, row)
			}
		}
		if net["600000"] != tt.stock || net["510300"] != tt.fund || fees != tt.fees || sum != tt.sum || sum != s.Equity-s.AttributionBase {
			t.Fatalf("%s 逐票 %v 费用 %v 共 %v", tt.from, net, fees, sum)
		}
	}
}
