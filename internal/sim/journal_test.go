package sim

import (
	"fmt"
	"math"
	"testing"
	"time"
)

func TestJournalTwoSalesSameDay(t *testing.T) {
	in := Input{
		Cash: 10000, Calendar: []string{"2026-12-10", "2026-12-11", "2026-12-14", "2026-12-15"},
		Orders: []Order{
			{ID: 1, Code: "000333", Side: Buy, Status: StatusFilled, FillDate: "2026-12-10", Qty: 100, Amount: 1000, Fee: 5},
			{ID: 2, Code: "000333", Side: Buy, Status: StatusFilled, FillDate: "2026-12-11", Qty: 300, Amount: 3300, Fee: 5},
			{ID: 3, Code: "000333", Side: Sell, Status: StatusFilled, FillDate: "2026-12-15", Qty: 150, Amount: 1650, Fee: 5},
			{ID: 4, Code: "000333", Side: Sell, Status: StatusFilled, FillDate: "2026-12-15", Qty: 250, Amount: 2500, Fee: 5},
			{ID: 5, Code: "000333", Side: Sell, Status: StatusCanceled, Qty: 100},
		},
	}
	_, state := Replay(in)
	sales := TradeJournal(in).Sales
	if len(sales) != 2 || sales[3].HoldDays != 2.25 || sales[4].HoldDays != 2.25 {
		t.Fatalf("同日卖出要分开，按股数加权持有天数：%+v", sales)
	}
	// 平均成本含买费 (1005+3305)/400，卖出各扣 5 元。
	if math.Abs(sales[3].PnL-28.75) > 1e-8 || math.Abs(sales[4].PnL+198.75) > 1e-8 ||
		math.Abs(sales[3].PnL+sales[4].PnL-state.Realized) > 1e-8 {
		t.Fatalf("逐笔净额与账户不符：%+v，账户 %v", sales, state.Realized)
	}
}

func TestTradeJournalUsesSettledFillsAndHoldBoundaries(t *testing.T) {
	var calendar []string
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := range 65 {
		calendar = append(calendar, start.AddDate(0, 0, i).Format(time.DateOnly))
	}
	var orders []Order
	for i, hold := range []int{5, 6, 20, 21, 60, 61} {
		code := fmt.Sprint(i)
		orders = append(orders, Order{ID: int64(2*i + 1), Code: code, Side: Buy, Status: StatusFilled, FillDate: calendar[0], Qty: 10, Amount: 100, Fee: 5, ReviewTags: "信号"})
		amount := 130.0
		if i == 1 {
			amount = 90
		}
		orders = append(orders, Order{ID: int64(2*i + 2), Code: code, Side: Sell, Status: StatusFilled, FillDate: calendar[hold], Qty: 10, Amount: amount, Fee: 5, ReviewTags: "信号"})
	}
	orders = append(orders, Order{ID: 13, Code: "pending", Side: Buy, Status: StatusPending, ReviewTags: "忽略"})
	stats := TradeJournal(Input{Start: calendar[0], Cash: 10000, Calendar: calendar, Orders: orders})
	for i, want := range []int{1, 2, 2, 1} {
		if stats.Holds[i].Sales != want {
			t.Fatalf("bucket %d: %+v", i, stats.Holds[i])
		}
	}
	if stats.Holds[1].PnL != 0 || *stats.Holds[1].WinRate != 0.5 {
		t.Fatalf("mixed wins and losses: %+v", stats.Holds[1])
	}
	if len(stats.Tags) != 1 || stats.Tags[0].Fills != 12 || stats.Tags[0].Sales != 6 || stats.Tags[0].PnL != 80 || *stats.Tags[0].WinRate != 5.0/6 {
		t.Fatalf("tags: %+v", stats.Tags)
	}
	if len(stats.Months) != 2 || stats.Months[0].Label != "2026-01" || stats.Months[0].PnL != 40 || stats.Months[1].Label != "2026-03" || stats.Months[1].PnL != 40 {
		t.Fatalf("months: %+v", stats.Months)
	}
}
