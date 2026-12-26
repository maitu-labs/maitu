package store

import (
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
)

// 方案 M1：intl_* 三张表在两种引擎（CGO=1 DuckDB / CGO=0 SQLite 回退）下都能建表、写入、读出；重复 Open 幂等、数据保留。
func TestIntlTablesRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, now := t.Context(), time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)

	n, err := s.UpsertIntlSecurities(ctx, []IntlSecurity{
		{Market: "US", Symbol: "AAPL", Exchange: "NASDAQ", NameEN: "Apple Inc.", Type: "stock", Currency: "usd"},
		{Market: "US", Symbol: "BRK.B", Exchange: "NYSE", NameCN: "伯克希尔哈撒韦B", NameEN: "Berkshire Hathaway Inc. Class B", Type: "stock", Currency: "USD", Lot: 1},
		{Market: "US", Symbol: "600519", Exchange: "NYSE", Type: "stock"}, // A 股 6 位代码不进美股主表
		{Market: "CN", Symbol: "AAPL", Type: "stock"},                     // A 股不走 intl 表
		{Market: "US", Symbol: "aapl", Type: "stock"},                     // 代码必须是大写统一写法
	}, now)
	if err != nil || n != 2 {
		t.Fatalf("upsert securities n=%d err=%v", n, err)
	}
	// 补中文名：空名称不覆盖已有名称
	if _, err := s.UpsertIntlSecurities(ctx, []IntlSecurity{{Market: "US", Symbol: "AAPL", Exchange: "NASDAQ", NameCN: "苹果", Type: "stock", Currency: "USD", Lot: 1}}, now); err != nil {
		t.Fatal(err)
	}
	sec, ok, err := s.IntlSecurity(ctx, "US", "AAPL")
	if err != nil || !ok || sec.NameCN != "苹果" || sec.NameEN != "Apple Inc." || sec.Currency != "USD" || sec.Lot != 1 || sec.Delisted {
		t.Fatalf("security = %+v ok=%v err=%v", sec, ok, err)
	}
	if _, ok, err := s.IntlSecurity(ctx, "US", "MSFT"); err != nil || ok {
		t.Fatalf("不存在的代码应 found=false：ok=%v err=%v", ok, err)
	}
	list, err := s.IntlSecurities(ctx, "US")
	if err != nil || len(list) != 2 || list[0].Symbol != "AAPL" || list[1].Symbol != "BRK.B" {
		t.Fatalf("securities = %+v err=%v", list, err)
	}
	// 批量清单跨多条多行 VALUES 语句（每条 400 行）；同一批重复代码只保留最后一条
	bulk := make([]IntlSecurity, 0, 902)
	for i := 0; i < 901; i++ {
		bulk = append(bulk, IntlSecurity{Market: "XX", Symbol: fmt.Sprintf("Z%04d", i), Exchange: "NYSE", NameEN: "Old", Type: "stock", Currency: "USD"})
	}
	bulk = append(bulk, IntlSecurity{Market: "XX", Symbol: "Z0000", Exchange: "NASDAQ", NameEN: "New", Type: "etf", Currency: "USD"})
	if n, err := s.UpsertIntlSecurities(ctx, bulk, now); err != nil || n != 901 {
		t.Fatalf("bulk upsert n=%d err=%v", n, err)
	}
	if all, err := s.IntlSecurities(ctx, "XX"); err != nil || len(all) != 901 || all[0].Exchange != "NASDAQ" || all[0].NameEN != "New" || all[0].Type != "etf" {
		t.Fatalf("bulk = %d %+v err=%v", len(all), all[0], err)
	}

	bars := []IntlBar{
		{Date: "2026-12-16", Open: 190, High: 189, Low: 186, Close: 188, Volume: 5e7, Amount: 9.4e9}, // 高价低于开盘：夹紧到 190
		{Date: "2026-12-17", Close: 191.5},                                                   // 只有收盘价
		{Date: "2026-12-18", Close: math.NaN()},                                              // 非有限收盘价跳过
		{Date: "2026/12/19", Close: 192},                                                     // 非法日期跳过
		{Date: "2026-12-15", Open: math.Inf(1), High: 187, Low: 185, Close: 186, Volume: -1}, // 开盘非有限存 NULL，负成交量存 NULL
	}
	if n, err := s.UpsertIntlBars(ctx, "US", "AAPL", "fixture", bars); err != nil || n != 3 {
		t.Fatalf("upsert bars n=%d err=%v", n, err)
	}
	if _, err := s.UpsertIntlBars(ctx, "US", "600519", "fixture", bars); err == nil {
		t.Fatal("A 股代码写入 intl_bar 应报错")
	}
	got, err := s.IntlBars(ctx, "US", "AAPL", "", "")
	if err != nil || len(got) != 3 {
		t.Fatalf("bars = %+v err=%v", got, err)
	}
	if b := got[0]; b.Date != "2026-12-15" || b.Open != 0 || b.High != 187 || b.Low != 185 || b.Volume != 0 {
		t.Fatalf("bar0 = %+v", b)
	}
	if b := got[1]; b.Open != 190 || b.High != 190 || b.Low != 186 || b.Close != 188 || b.Volume != 5e7 || b.Amount != 9.4e9 || b.Source != "fixture" {
		t.Fatalf("bar1 = %+v", b)
	}
	if b := got[2]; b.Open != 0 || b.High != 0 || b.Low != 0 || b.Close != 191.5 {
		t.Fatalf("bar2 = %+v", b)
	}
	if r, err := s.IntlBars(ctx, "US", "AAPL", "2026-12-16", "2026-12-16"); err != nil || len(r) != 1 {
		t.Fatalf("按日期区间读：%+v %v", r, err)
	}
	// 覆盖写：同一天以新数据为准
	if _, err := s.UpsertIntlBars(ctx, "US", "AAPL", "fixture2", []IntlBar{{Date: "2026-12-17", Open: 190, High: 193, Low: 189, Close: 192}}); err != nil {
		t.Fatal(err)
	}

	acts := []IntlAction{
		{ExDate: "2020-08-31", SplitRatio: 4},
		{ExDate: "2026-11-10", CashDiv: 0.26},
		{ExDate: "2026-11-11"},                      // 都缺失：跳过
		{ExDate: "bad", SplitRatio: 2},              // 非法日期：跳过
		{ExDate: "2026-05-11", CashDiv: math.NaN()}, // 非有限：跳过
	}
	if n, err := s.UpsertIntlActions(ctx, "US", "AAPL", "fixture", acts); err != nil || n != 2 {
		t.Fatalf("upsert actions n=%d err=%v", n, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	s, err = Open(path)
	if err != nil {
		t.Fatalf("重复 Open: %v", err)
	}
	defer s.Close()
	ga, err := s.IntlActions(ctx, "US", "AAPL")
	if err != nil || len(ga) != 2 || ga[0].SplitRatio != 4 || ga[0].CashDiv != 0 || ga[1].CashDiv != 0.26 || ga[1].SplitRatio != 0 {
		t.Fatalf("actions = %+v err=%v", ga, err)
	}
	got, err = s.IntlBars(ctx, "US", "AAPL", "2026-12-17", "2026-12-17")
	if err != nil || len(got) != 1 || got[0].Close != 192 || got[0].High != 193 || got[0].Source != "fixture2" {
		t.Fatalf("重开后 bars = %+v err=%v", got, err)
	}
	// A 股日线表不受影响
	if a, err := s.StockBars(ctx, "AAPL", ""); err != nil || len(a) != 0 {
		t.Fatalf("stock_bar 不应出现美股：%+v %v", a, err)
	}
}

func TestMarketCalendarStore(t *testing.T) {
	s, ctx, now := openTemp(t), t.Context(), time.Now()
	days := []ds.MarketDay{
		{Date: "2026-11-26", Open: false, Note: "感恩节"},
		{Date: "2026-11-27", Open: true, EarlyClose: "13:00", Note: "感恩节次日"},
		{Date: "2026-11-30", Open: true},
	}
	if err := s.UpsertMarketCalendar(ctx, "us", days, "rules", now); err != nil {
		t.Fatal(err)
	}
	got, err := s.MarketCalendarDays(ctx, "US", "2026-11-01", "2026-11-30")
	if err != nil || len(got) != 3 || got[0].Open || got[0].Note != "感恩节" || got[1].EarlyClose != "13:00" || got[2].EarlyClose != "" || got[2].Source != "rules" {
		t.Fatalf("days = %+v err=%v", got, err)
	}
	// 手动补临时休市：覆盖规则生成的那天
	if err := s.UpsertMarketCalendar(ctx, "US", []ds.MarketDay{{Date: "2026-11-30", Open: false, Note: "临时休市"}}, "manual", now); err != nil {
		t.Fatal(err)
	}
	d, ok, err := s.MarketCalendarDay(ctx, "US", "2026-11-30")
	if err != nil || !ok || d.Open || d.Source != "manual" {
		t.Fatalf("day = %+v ok=%v err=%v", d, ok, err)
	}
	// U2：规则或插件同步不覆盖手动补录的行；手动写入可以再改它
	if err := s.UpsertMarketCalendar(ctx, "US", []ds.MarketDay{{Date: "2026-11-30", Open: true}}, "rules", now); err != nil {
		t.Fatal(err)
	}
	if d, _, _ := s.MarketCalendarDay(ctx, "US", "2026-11-30"); d.Open || d.Source != MarketCalendarManual || d.Note != "临时休市" {
		t.Fatalf("规则同步冲掉了手动补录：%+v", d)
	}
	if err := s.UpsertMarketCalendar(ctx, "US", []ds.MarketDay{{Date: "2026-11-30", Open: true, EarlyClose: "12:00"}}, MarketCalendarManual, now); err != nil {
		t.Fatal(err)
	}
	if d, _, _ := s.MarketCalendarDay(ctx, "US", "2026-11-30"); !d.Open || d.EarlyClose != "12:00" {
		t.Fatalf("手动写入应能改手动行：%+v", d)
	}
	if _, ok, err := s.MarketCalendarDay(ctx, "US", "2026-12-01"); err != nil || ok {
		t.Fatalf("没有记录应 found=false：ok=%v err=%v", ok, err)
	}
	// 整批校验：任一行不合法整批拒写；A 股不走这张表
	for name, bad := range map[string][]ds.MarketDay{
		"非法日期":    {{Date: "2026-12-01", Open: true}, {Date: "2026-12-32", Open: true}},
		"非法钟点":    {{Date: "2026-12-24", Open: true, EarlyClose: "25:00"}},
		"休市却提前收盘": {{Date: "2026-12-25", Open: false, EarlyClose: "13:00"}},
	} {
		if err := s.UpsertMarketCalendar(ctx, "US", bad, "rules", now); err == nil {
			t.Fatalf("%s 应拒写", name)
		}
	}
	if _, ok, _ := s.MarketCalendarDay(ctx, "US", "2026-12-01"); ok {
		t.Fatal("拒写的批次不应留下任何行")
	}
	if err := s.UpsertMarketCalendar(ctx, "CN", days, "rules", now); err == nil {
		t.Fatal("A 股日历应继续用 trade_calendar")
	}
	if err := s.UpsertMarketCalendar(ctx, "US", days, "", now); err == nil {
		t.Fatal("缺少来源应报错")
	}
}

// 方案 8.8：资讯“与我相关”按代码把 news_code 与 stock_watch 求交集（newsMineSQL）。news_code 只收 6 位数字代码，
// 美股代码（字母打头）永远不会进去，所以自选里的 us 类别不会误匹配 A 股资讯；这里把这条前提钉住。
func TestNewsCodesNeverContainUSSymbols(t *testing.T) {
	got := canonicalNewsCodes([]string{"AAPL", "BRK.B", "QQQ", "sh600519", "000858", "US600519"})
	if len(got) != 2 || got[0] != "600519" || got[1] != "000858" {
		t.Fatalf("news_code 只应收 6 位 A 股代码：%v", got)
	}
	for _, c := range got {
		if IsIntlSymbol(c) {
			t.Fatalf("%s 不应同时是美股代码", c)
		}
	}
}

func TestIntlLastTwoBarsBounded(t *testing.T) {
	st := openBoardsStore(t)
	ctx := t.Context()
	var bars []IntlBar
	for i := range 300 {
		bars = append(bars, IntlBar{Date: time.Date(2025, 1, 1+i*2, 0, 0, 0, 0, time.UTC).Format(time.DateOnly), Close: 100 + float64(i)})
	}
	if _, err := st.UpsertIntlBars(ctx, "US", "AAA", "fixture", bars); err != nil {
		t.Fatal(err)
	}
	for _, date := range []string{"2024-12-31", "2025-01-01", "2025-01-04", bars[250].Date, ""} {
		full, err := st.IntlBars(ctx, "US", "AAA", "", date)
		if err != nil {
			t.Fatal(err)
		}
		got, err := st.IntlLastTwoBars(ctx, "US", "AAA", date)
		if err != nil || len(got) > 2 || !slices.Equal(got, full[max(0, len(full)-2):]) {
			t.Fatalf("%s: read %d / %d bars, err=%v", date, len(got), len(full), err)
		}
	}
}
