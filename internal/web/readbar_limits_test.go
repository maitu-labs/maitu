package web

import (
	"testing"

	"market-thermometer/internal/store"
)

// 读盘的涨跌停幅度和模拟盘、回测用同一条规则：创业板、科创板 ETF 是 20%，其他基金 10%，价格都是 3 位小数。
func TestReadbarLimitsFunds(t *testing.T) {
	for _, c := range []struct {
		code, name string
		want       float64
	}{
		{"159915", "创业板ETF易方达", .2}, {"588000", "科创50ETF华夏", .2}, {"510300", "沪深300ETF华泰柏瑞", .1},
	} {
		rate, digits, on := readbarLimits(store.SecFund, c.code, c.name)
		if rate != c.want || digits != 3 || on("2026-12-24") != c.want || on("2020-08-21") != .1 {
			t.Fatalf("%+v: rate=%v digits=%d on=%v", c, rate, digits, on("2026-12-24"))
		}
	}
	if rate, digits, _ := readbarLimits(store.SecStock, "600519", "贵州茅台"); rate != .1 || digits != 2 {
		t.Fatalf("stock: %v %d", rate, digits)
	}
}
