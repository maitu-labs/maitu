package store

import (
	"testing"
)

// v8-G4：美股告警的规则校验与触发文案。
func TestPriceAlertValidateUS(t *testing.T) {
	ok := []struct{ in, want string }{
		{"aapl", "AAPL"},
		{" brk-b ", "BRK.B"},
		{"BRK/B", "BRK.B"},
		{"SPX", "SPX"},
	}
	for _, tc := range ok {
		a := PriceAlert{Kind: "us", Code: tc.in, Metric: "price", Op: "gte", Threshold: 200}
		if err := a.Validate(); err != nil || a.Code != tc.want {
			t.Fatalf("%q: code=%q err=%v, want %q", tc.in, a.Code, err, tc.want)
		}
	}
	for _, code := range []string{"^GSPC", "600519", "1AAPL", "TOOLONGSYMBOL1", ""} {
		a := PriceAlert{Kind: "us", Code: code, Metric: "price", Op: "gte", Threshold: 200}
		if err := a.Validate(); err == nil {
			t.Fatalf("%q should be rejected", code)
		}
	}
	// 本轮美股只支持价格和当日涨跌幅（日线指标、PE 分位不支持）。
	for _, metric := range []string{"rsi14", "pe_pct"} {
		a := PriceAlert{Kind: "us", Code: "AAPL", Metric: metric, Op: "gte", Threshold: 50}
		if err := a.Validate(); err == nil {
			t.Fatalf("metric %s should be rejected for US", metric)
		}
	}
	a := PriceAlert{Kind: "us", Code: "AAPL", Metric: "change_pct", Op: "lte", Threshold: -5}
	if err := a.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestPriceAlertMessageUS(t *testing.T) {
	note := AlertMessageExtra{PricePrefix: "$", Note: "美东 10:31 · 北京 23:31"}
	for _, tc := range []struct {
		a     PriceAlert
		value float64
		extra AlertMessageExtra
		want  string
	}{
		{PriceAlert{Kind: "us", Code: "AAPL", Name: "苹果", Metric: "price", Threshold: 230}, 231.456, note, "AAPL 苹果，价格 $231.46（阈值 $230） · 美东 10:31 · 北京 23:31"},
		{PriceAlert{Kind: "us", Code: "SNDL", Name: "", Metric: "price", Threshold: 0.5}, 0.51234, note, "SNDL ，价格 $0.5123（阈值 $0.5） · 美东 10:31 · 北京 23:31"},
		{PriceAlert{Kind: "us", Code: "SPX", Name: "标普500", Metric: "price", Threshold: 6000}, 6012.3, AlertMessageExtra{Note: "美东 10:31 · 北京 23:31"}, "SPX 标普500，价格 6012.30（阈值 6000） · 美东 10:31 · 北京 23:31"},
		{PriceAlert{Kind: "us", Code: "AAPL", Name: "苹果", Metric: "change_pct", Threshold: -5}, -5.123, note, "AAPL 苹果，当日涨跌幅 -5.12%（阈值 -5%） · 美东 10:31 · 北京 23:31"},
		// A 股文案不变（不传 extra）。
		{PriceAlert{Kind: "stock", Code: "600519", Name: "贵州茅台", Metric: "price", Threshold: 1500}, 1501, AlertMessageExtra{}, "600519 贵州茅台，价格 1501（阈值 1500）"},
	} {
		if got := priceAlertMessage(tc.a, tc.value, tc.extra); got != tc.want {
			t.Errorf("message = %q, want %q", got, tc.want)
		}
	}
}
