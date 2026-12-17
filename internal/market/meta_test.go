package market_test

import (
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/indicator/readbar"
	"market-thermometer/internal/market"
	"market-thermometer/internal/quote"
	"market-thermometer/internal/sim"
)

// A 股元数据必须与现有代码逐位一致：逐分钟扫一整周（含周末），对照行情引擎与数据源的交易时段判断和日线定稿口径。
func TestCNMetaMatchesExistingSessionCode(t *testing.T) {
	m := &market.CNMeta
	start := time.Date(2026, 12, 13, 0, 0, 0, 0, ds.Shanghai) // 周日
	for ts := start; ts.Before(start.AddDate(0, 0, 8)); ts = ts.Add(time.Minute) {
		in := m.InQuoteWindow(ts)
		if in != quote.InSession(ts) || in != ds.InCNTradingSession(ts) {
			t.Fatalf("%s：InQuoteWindow=%v quote.InSession=%v ds.InCNTradingSession=%v", ts, in, quote.InSession(ts), ds.InCNTradingSession(ts))
		}
		if got, want := m.LatestFinalDate(ts), ds.LatestFinalDate(ts); got != want {
			t.Fatalf("%s：LatestFinalDate=%s，datasource=%s", ts, got, want)
		}
	}
	// 用 UTC 时间传入也要按北京时间判断
	if !m.InQuoteWindow(time.Date(2026, 12, 14, 2, 0, 0, 0, time.UTC)) { // 北京 10:00 周一
		t.Fatal("UTC 02:00 = 北京 10:00 应在交易时段")
	}
}

func TestCNMetaMatchesExistingRules(t *testing.T) {
	m := &market.CNMeta
	if m.LotSize != readbar.LotSize || m.LotSize != sim.DefaultParams().LotSize {
		t.Fatalf("一手股数 %d，readbar %d，模拟盘 %d", m.LotSize, readbar.LotSize, sim.DefaultParams().LotSize)
	}
	if !m.HasPriceLimit() || m.SameDaySell || !m.StampDuty || m.Currency != "CNY" || m.Palette != market.PaletteRedUp {
		t.Fatalf("A 股规则不符: %+v", m)
	}
	if m.PriceDigits("stock", 12.3) != 2 || m.PriceDigits("fund", 1.234) != 3 || m.PriceDigits("stock", 0.5) != 2 {
		t.Fatal("A 股价格小数位应为股票 2、场内基金 3")
	}
	if m.Location().String() != ds.Shanghai.String() {
		t.Fatalf("A 股时区 %s", m.Location())
	}
	// 常规时段 = 9:30–11:30、13:00–15:00 共 240 分钟（quote/session.go 的 sessionMinutes）
	total := 0
	for _, iv := range m.SessionsOn(market.Day{Date: "2026-12-14", Open: true}) {
		total += int(iv.Close.Sub(iv.Open).Minutes())
	}
	if total != 240 {
		t.Fatalf("A 股常规时段 %d 分钟，应为 240", total)
	}
}

func TestUSMetaRules(t *testing.T) {
	m := &market.USMeta
	if m.LotSize != 1 || m.HasPriceLimit() || !m.SameDaySell || m.StampDuty || m.Currency != "USD" || m.Kind != "us" {
		t.Fatalf("美股规则不符: %+v", m)
	}
	if m.PriceDigits("us", 187.5) != 2 || m.PriceDigits("us", 1) != 2 || m.PriceDigits("us", 0.5123) != 4 {
		t.Fatal("美股最小价位：≥1 美元 0.01，<1 美元 0.0001")
	}
	if got, ok := market.MetaForKind("us"); !ok || got.ID != "US" {
		t.Fatal("us 类别应属于美股")
	}
	for _, k := range []string{"stock", "fund", "ofund", "index"} {
		if got, ok := market.MetaForKind(k); !ok || got.ID != "CN" {
			t.Fatalf("%s 类别应属于 A 股", k)
		}
	}
	if _, ok := market.MetaForKind("crypto"); ok {
		t.Fatal("未知类别不应匹配市场")
	}
	if got, ok := market.MetaFor("us"); !ok || got != &market.USMeta {
		t.Fatal("MetaFor 应大小写不敏感")
	}
}

// 夏令时切换日的时段换算：2026 年 3 月 8 日（3 月第二个周日）开始夏令时，11 月 1 日（11 月第一个周日）结束。
func TestUSSessionAcrossDSTSwitch(t *testing.T) {
	m := &market.USMeta
	bj := ds.Shanghai
	cases := []struct {
		date        string
		open, close time.Time // 北京时间
	}{
		{"2026-03-06", time.Date(2026, 3, 6, 22, 30, 0, 0, bj), time.Date(2026, 3, 7, 5, 0, 0, 0, bj)},  // 切换前周五：冬令时 UTC−5
		{"2026-03-09", time.Date(2026, 3, 9, 21, 30, 0, 0, bj), time.Date(2026, 3, 10, 4, 0, 0, 0, bj)}, // 切换后周一：夏令时 UTC−4
		{"2026-10-30", time.Date(2026, 10, 30, 21, 30, 0, 0, bj), time.Date(2026, 10, 31, 4, 0, 0, 0, bj)},
		{"2026-11-02", time.Date(2026, 11, 2, 22, 30, 0, 0, bj), time.Date(2026, 11, 3, 5, 0, 0, 0, bj)},
		{"2027-03-15", time.Date(2027, 3, 15, 21, 30, 0, 0, bj), time.Date(2027, 3, 16, 4, 0, 0, 0, bj)}, // 2027 年 3 月 14 日切换
		{"2027-11-08", time.Date(2027, 11, 8, 22, 30, 0, 0, bj), time.Date(2027, 11, 9, 5, 0, 0, 0, bj)}, // 2027 年 11 月 7 日切换
	}
	for _, c := range cases {
		day, err := market.NYSEDay(c.date)
		if err != nil || !day.Open {
			t.Fatalf("%s 应开市: %+v %v", c.date, day, err)
		}
		ivs := m.SessionsOn(day)
		if len(ivs) != 1 || !ivs[0].Open.Equal(c.open) || !ivs[0].Close.Equal(c.close) {
			t.Fatalf("%s 时段 = %v，想要北京 %s–%s", c.date, ivs, c.open, c.close)
		}
		if !m.InRegularSession(c.open, day) || m.InRegularSession(c.close, day) || m.InRegularSession(c.open.Add(-time.Minute), day) {
			t.Fatalf("%s 开收盘边界判断错误", c.date)
		}
	}
	// 切换当天（周日）休市
	for _, d := range []string{"2026-03-08", "2026-11-01"} {
		day, _ := market.NYSEDay(d)
		if day.Open || m.SessionsOn(day) != nil {
			t.Fatalf("%s 是周日，应休市", d)
		}
	}
}

func TestUSEarlyCloseAndLocalDate(t *testing.T) {
	m := &market.USMeta
	day, _ := market.NYSEDay("2026-11-27") // 感恩节次日 13:00 收盘（冬令时，北京 02:00）
	ivs := m.SessionsOn(day)
	want := time.Date(2026, 11, 28, 2, 0, 0, 0, ds.Shanghai)
	if len(ivs) != 1 || !ivs[0].Close.Equal(want) {
		t.Fatalf("提前收盘 = %v，想要北京 %s", ivs, want)
	}
	if m.InRegularSession(want.Add(30*time.Minute), day) {
		t.Fatal("提前收盘后不应在交易时段")
	}
	// 美股日线按美东当地日期：北京 12 月 18 日 04:59 仍是美东 12 月 17 日那根
	bjMorning := time.Date(2026, 12, 18, 4, 59, 0, 0, ds.Shanghai)
	if got := m.LocalDate(bjMorning); got != "2026-12-17" {
		t.Fatalf("LocalDate = %s，想要 2026-12-17", got)
	}
	if m.InRegularSession(bjMorning, market.Day{Date: "2026-12-18", Open: true}) {
		t.Fatal("日历日期与当地日期不符时不应判为交易时段")
	}
	// 美东 16:00 收盘，当天成交量收盘后约 30 分钟才补齐：17:00 前都不算定稿
	for _, bj := range []time.Time{time.Date(2026, 12, 18, 5, 0, 0, 0, ds.Shanghai), time.Date(2026, 12, 18, 5, 30, 0, 0, ds.Shanghai), time.Date(2026, 12, 18, 5, 59, 0, 0, ds.Shanghai)} {
		if got := m.LatestFinalDate(bj); got != "2026-12-16" {
			t.Fatalf("北京 %s（美东 17:00 前）不应定稿：LatestFinalDate = %s", bj.Format("15:04"), got)
		}
	}
	if got := m.LatestFinalDate(time.Date(2026, 12, 18, 6, 0, 0, 0, ds.Shanghai)); got != "2026-12-17" {
		t.Fatalf("美东 17:00 后定稿：LatestFinalDate = %s", got)
	}
	// 夏令时：北京 04:30 = 美东 16:30 还没定稿，北京 05:00 = 美东 17:00 定稿
	if got := m.LatestFinalDate(time.Date(2026, 6, 18, 4, 30, 0, 0, ds.Shanghai)); got != "2026-06-16" {
		t.Fatalf("夏令时 16:30 不应定稿：LatestFinalDate = %s", got)
	}
	if got := m.LatestFinalDate(time.Date(2026, 6, 18, 5, 0, 0, 0, ds.Shanghai)); got != "2026-06-17" {
		t.Fatalf("夏令时 17:00 定稿：LatestFinalDate = %s", got)
	}
	if !m.InQuoteWindow(time.Date(2026, 6, 17, 21, 30, 0, 0, ds.Shanghai)) || m.InQuoteWindow(time.Date(2026, 12, 17, 21, 30, 0, 0, ds.Shanghai)) {
		t.Fatal("轮询窗口应随夏令时切换：6 月北京 21:30 开盘，12 月 21:30 还没开盘")
	}
}

// U2：提前收盘按当天日历的实际钟点换算，不再一律按 13:00。
func TestUSEarlyCloseUsesActualClock(t *testing.T) {
	m := &market.USMeta
	cases := []struct {
		early string
		want  time.Time // 北京时间
	}{
		{"13:00", time.Date(2026, 11, 28, 2, 0, 0, 0, ds.Shanghai)},
		{"12:00", time.Date(2026, 11, 28, 1, 0, 0, 0, ds.Shanghai)},  // 插件或手动补录给了别的钟点
		{"14:30", time.Date(2026, 11, 28, 3, 30, 0, 0, ds.Shanghai)}, // 不一定早于规则默认
		{"bad", time.Date(2026, 11, 28, 2, 0, 0, 0, ds.Shanghai)},    // 钟点不合法：回落到规则 13:00
	}
	for _, c := range cases {
		ivs := m.SessionsOn(market.Day{Date: "2026-11-27", Open: true, EarlyClose: c.early})
		if len(ivs) != 1 || !ivs[0].Close.Equal(c.want) {
			t.Errorf("earlyClose=%q：收盘 = %v，想要北京 %s", c.early, ivs, c.want)
		}
	}
	// 夏令时的提前收盘：2026-07-02 不是规则日，但日历给了 13:00 → 北京 7 月 3 日 01:00
	ivs := m.SessionsOn(market.Day{Date: "2026-07-02", Open: true, EarlyClose: "13:00"})
	if len(ivs) != 1 || !ivs[0].Close.Equal(time.Date(2026, 7, 3, 1, 0, 0, 0, ds.Shanghai)) {
		t.Fatalf("夏令时提前收盘 = %v", ivs)
	}
	if c, ok := market.ParseClock("9:30"); ok {
		t.Fatalf("ParseClock 应要求两位数：%v", c)
	}
	if c, ok := market.ParseClock("09:30"); !ok || c.String() != "09:30" {
		t.Fatalf("ParseClock(09:30) = %v %v", c, ok)
	}
}

// U2：插件的 market.meta 只核对、不改宿主规则；宿主规则写成协议形状后与自己核对没有差异。
func TestPluginMetaMapping(t *testing.T) {
	us := &market.USMeta
	if diffs := market.CheckPluginMeta(us, us.Protocol()); diffs != nil {
		t.Fatalf("宿主规则与自己核对应无差异：%v", diffs)
	}
	if diffs := market.CheckPluginMeta(&market.CNMeta, market.CNMeta.Protocol()); diffs != nil {
		t.Fatalf("A 股规则与自己核对应无差异：%v", diffs)
	}
	// U1 插件的写法：多给盘前盘后、绿涨红跌惯例、带数据授权说明，都不算差异。
	plug := ds.MarketMeta{Market: "US", Timezone: "America/New_York", Currency: "USD", LotSize: 1, LimitRule: "none", SameDayExit: true,
		ColorConvention: "green_up", DataLicense: "非交易所授权数据",
		Sessions: []ds.MarketSession{{Name: "pre", Open: "04:00", Close: "09:30"}, {Name: "regular", Open: "09:30", Close: "16:00"}, {Name: "post", Open: "16:00", Close: "20:00"}}}
	if diffs := market.CheckPluginMeta(us, plug); diffs != nil {
		t.Fatalf("U1 口径不应有差异：%v", diffs)
	}
	plug.Timezone, plug.LotSize, plug.LimitRule = "Asia/Shanghai", 100, "percent"
	plug.Sessions = []ds.MarketSession{{Name: "regular", Open: "09:30", Close: "15:00"}}
	if diffs := market.CheckPluginMeta(us, plug); len(diffs) != 4 {
		t.Fatalf("应报出时区、时段、一手、涨跌停 4 处差异：%v", diffs)
	}
}
