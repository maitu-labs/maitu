package store

import (
	"path/filepath"
	"testing"

	"market-thermometer/internal/store/storetest"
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
	note := AlertObserveExtra{PricePrefix: "$", Note: "美东 10:31 · 北京 23:31"}
	for _, tc := range []struct {
		a     PriceAlert
		value float64
		extra AlertObserveExtra
		want  string
	}{
		{PriceAlert{Kind: "us", Code: "AAPL", Name: "苹果", Metric: "price", Threshold: 230}, 231.456, note, "苹果 AAPL，价格 $231.46（阈值 $230） · 美东 10:31 · 北京 23:31"},
		{PriceAlert{Kind: "us", Code: "SNDL", Name: "", Metric: "price", Threshold: 0.5}, 0.51234, note, "SNDL，价格 $0.5123（阈值 $0.5） · 美东 10:31 · 北京 23:31"},
		{PriceAlert{Kind: "us", Code: "SPX", Name: "标普500", Metric: "price", Threshold: 6000}, 6012.3, AlertObserveExtra{Note: "美东 10:31 · 北京 23:31"}, "标普500 SPX，价格 6,012.30（阈值 6,000） · 美东 10:31 · 北京 23:31"},
		{PriceAlert{Kind: "us", Code: "AAPL", Name: "苹果", Metric: "change_pct", Threshold: -5}, -5.123, note, "苹果 AAPL，当日涨跌幅 -5.12%（阈值 -5%） · 美东 10:31 · 北京 23:31"},
		// A 股（不传 extra）：名称在前、代码在后，价格带千分位（v7 终审 P2-5）。
		{PriceAlert{Kind: "stock", Code: "600519", Name: "贵州茅台", Metric: "price", Threshold: 1500}, 1501, AlertObserveExtra{}, "贵州茅台 600519，价格 1,501（阈值 1,500）"},
		{PriceAlert{Kind: "stock", Code: "300750", Name: "宁德时代", Metric: "price", Threshold: 212.12}, 212.12, AlertObserveExtra{}, "宁德时代 300750，价格 212.12（阈值 212.12）"},
		{PriceAlert{Kind: "stock", Code: "000858", Name: "五 粮 液", Metric: "change_pct", Threshold: -5}, -5.12, AlertObserveExtra{}, "五粮液 000858，涨跌幅 (%) -5.12（阈值 -5）"},
		{PriceAlert{Kind: "crypto", Code: "BTCUSDT", Name: "BTCUSDT", Metric: "price", Threshold: 90000}, 90123.45, AlertObserveExtra{}, "BTCUSDT，价格 90,123.45（阈值 90,000）"},
	} {
		if got := priceAlertMessage(tc.a, tc.value, tc.extra); got != tc.want {
			t.Errorf("message = %q, want %q", got, tc.want)
		}
	}
}

// 触发记录里既有旧写法（代码在前）也有新写法（名称在前），取正文时两种都要认。
func TestAlertMessageBody(t *testing.T) {
	for _, tc := range []struct{ message, code, name string }{
		{"贵州茅台 600519，价格 1,501（阈值 1,500）", "600519", "贵州茅台"},
		{"600519 贵州茅台，价格 1,501（阈值 1,500）", "600519", "贵州茅台"},
		{"SNDL，价格 1,501（阈值 1,500）", "SNDL", ""},
		{"SNDL ，价格 1,501（阈值 1,500）", "SNDL", ""},
	} {
		if got := AlertMessageBody(tc.message, tc.code, tc.name); got != "价格 1,501（阈值 1,500）" {
			t.Errorf("%q → %q", tc.message, got)
		}
	}
	if got := AlertMessageBody("复合告警：混合", "混合", "混合"); got != "复合告警：混合" {
		t.Errorf("复合告警原样返回：%q", got)
	}
}

// 改文案之前写进库里的触发记录（代码在前）读出来也是名称在前；复合告警原样。
func TestPriceAlertLogsOldWording(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "mt.db"), Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for _, r := range [][4]string{{"composite", "混合", "混合", "复合告警：混合"}, {"stock", "300750", "宁德时代", "300750 宁德时代，价格 212.12（阈值 212.12）"}} {
		if _, err := st.db.Exec(`INSERT INTO price_alert_log(alert_id,kind,code,name,metric,value,message,triggered_at) VALUES(1,?,?,?,'price',1,?,1)`, r[0], r[1], r[2], r[3]); err != nil {
			t.Fatal(err)
		}
	}
	logs, err := st.PriceAlertLogs(t.Context(), 10)
	if err != nil || len(logs) != 2 || logs[0].Message != "宁德时代 300750，价格 212.12（阈值 212.12）" || logs[1].Message != "复合告警：混合" {
		t.Fatalf("logs = %+v %v", logs, err)
	}
}
