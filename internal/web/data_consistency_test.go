package web

import (
	"errors"
	"strings"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/store"
)

func TestCompareOverseasExplainsWhichSourceLags(t *testing.T) {
	idx := []ds.IndexDailyBar{{Date: "2026-12-11", Close: 7100}, {Date: "2026-12-14", Close: 7150}}
	us := []store.IntlBar{{Date: "2026-12-17", Close: 7196.6}, {Date: "2026-12-18", Close: 7301.33}}
	latest, issue, lags, ok := compareOverseas("标普500", idx, us, "2026-12-18")
	if latest != "2026-12-18" || !lags || ok || !strings.Contains(issue, "海外指数日线停在 2026-12-14，美股插件已到 2026-12-18") {
		t.Fatalf("海外指数落后：%s %q %v %v", latest, issue, lags, ok)
	}
	idx = append(idx, ds.IndexDailyBar{Date: "2026-12-18", Close: 7301.33})
	// 北京时间周六 05:00–08:00：插件已有 12-18，海外指数应有日期还是 12-17，停在 12-17 不算落后，比较 12-17 两边的收盘价。
	early := []ds.IndexDailyBar{{Date: "2026-12-17", Close: 7196.6}}
	if _, issue, lags, ok := compareOverseas("标普500", early, us, "2026-12-17"); !ok || lags || issue != "" {
		t.Fatalf("还没到海外指数的更新时间：%q", issue)
	}
	if _, issue, _, ok := compareOverseas("标普500", idx, us, "2026-12-18"); !ok || issue != "" {
		t.Fatalf("同一天收盘价一致：%q", issue)
	}
	idx[len(idx)-1].Close = 7400
	if _, issue, lags, ok := compareOverseas("标普500", idx, us, "2026-12-18"); ok || lags || !strings.Contains(issue, "收盘价对不上") {
		t.Fatalf("同一天收盘价差 1.4%%：%q", issue)
	}
	if _, issue, _, ok := compareOverseas("标普500", nil, us, "2026-12-18"); ok || issue != "" {
		t.Fatal("一边没有数据时不比")
	}
}

func TestZeroVolumeDomain(t *testing.T) {
	at := time.Date(2026, 12, 19, 11, 0, 0, 0, ds.Shanghai)
	if d := zeroVolumeDomain(zeroVolumeScan{}, at); d.Status != job.HealthIdle || d.Group != job.HealthGroupConsistency {
		t.Fatalf("还没检查完：%+v", d)
	}
	if d := zeroVolumeDomain(zeroVolumeScan{done: true, stockDay: "2026-12-18"}, at); d.Status != job.HealthOK {
		t.Fatalf("没有量为 0 的：%+v", d)
	}
	d := zeroVolumeDomain(zeroVolumeScan{done: true, crypto: []store.ZeroVolumeGroup{{Venue: "okx", Market: "spot", Symbol: "BTCUSDT", Interval: "1h", Count: 3}},
		stockDay: "2026-12-18", stockN: 1, stockCodes: []string{"600519"}}, at)
	if d.Status != job.HealthSuspect || !strings.Contains(d.Detail, "okx 现货 BTCUSDT 1h 3 根") || !strings.Contains(d.Detail, "600519") {
		t.Fatalf("量为 0 要标出来：%+v", d)
	}
}

func TestIntradayDomain(t *testing.T) {
	at := time.Date(2026, 12, 19, 11, 0, 0, 0, ds.Shanghai)
	if d := intradayDomain(nil, at); d.Status != job.HealthIdle {
		t.Fatalf("还没有结果：%+v", d)
	}
	full := []intradayCount{{Market: "A 股", Symbol: "000001", Day: "2026-12-18", Got: 240, Want: 240}, {Market: "美股", Symbol: "AAPL", Day: "2026-12-18", Got: 390, Want: 390}}
	if d := intradayDomain(full, at); d.Status != job.HealthOK || !strings.Contains(d.Detail, "AAPL 2026-12-18 390 / 390 根") {
		t.Fatalf("根数够：%+v", d)
	}
	short := []intradayCount{{Market: "美股", Symbol: "AAPL", Day: "2026-12-18", Got: 240, Want: 390}}
	if d := intradayDomain(short, at); d.Status != job.HealthSuspect || !strings.Contains(d.Detail, "只有 240 / 390 根") {
		t.Fatalf("美股分时只有 240 根要标出来：%+v", d)
	}
}

func TestCNIntradayProbeSkipsTheTradingDay(t *testing.T) {
	for now, want := range map[string]bool{
		"2026-12-21 08:50": true,  // 周一盘前：最新 240 根是上周五整段
		"2026-12-21 10:00": false, // 盘中
		"2026-12-21 12:00": false, // 午休：最新 240 根一半是今天的，会误报
		"2026-12-21 15:10": false, // 收盘竞价回报与盘后交易
		"2026-12-21 15:40": true,
		"2026-12-19 12:00": true, // 周六
	} {
		if got := cnIntradayProbeAllowed(shAt(t, now), testIsOpen); got != want {
			t.Errorf("%s：%v，想要 %v", now, got, want)
		}
	}
}

func TestAmountDomain(t *testing.T) {
	if d := amountDomain(nil, 0, 0); d.Status != job.HealthIdle {
		t.Fatalf("还没有扫描：%+v", d)
	}
	ok := homeAmount{Today: 1.35e12, DataDay: "2026-12-18", PrevDay: "2026-12-17", PrevTotal: 1.2e12, Final: true}
	if d := amountDomain(&ok, 1.21e12, 1.34e12); d.Status != job.HealthOK || !strings.Contains(d.Detail, "2026-12-18 全天较 2026-12-17 全天 +12.5%") {
		t.Fatalf("周五全天较周四全天：%+v", d)
	}
	// 主实例 12-19 的情形：基准日就是数据日自己。
	self := homeAmount{Today: 1.3465e12, DataDay: "2026-12-18", PrevDay: "2026-12-18", PrevTotal: 1.3465e12, Final: true}
	if d := amountDomain(&self, 0, 0); d.Status != job.HealthSuspect || !strings.Contains(d.Detail, "在和自己比") {
		t.Fatalf("和自己比要标出来：%+v", d)
	}
	// 同一天两个来源差 10%。
	if d := amountDomain(&ok, 0, 1.2e12); d.Status != job.HealthSuspect || !strings.Contains(d.Detail, "全市场扫描 13500 亿、本地日线 12000 亿") {
		t.Fatalf("扫描与日线对不上：%+v", d)
	}
	live := homeAmount{Today: 1e12, DataDay: "2026-12-21", PrevDay: "2026-12-18", PrevTotal: 1.35e12, PrevSame: 0.9e12, Comparable: true}
	if d := amountDomain(&live, 0, 0); d.Status != job.HealthOK || !strings.Contains(d.Detail, "同一时刻 +11.1%") {
		t.Fatalf("盘中同一时刻：%+v", d)
	}
}

func TestIndexOffDayDomain(t *testing.T) {
	at := time.Date(2026, 12, 19, 11, 0, 0, 0, ds.Shanghai)
	if d := indexOffDayDomain(zeroVolumeScan{}, at); d.Status != job.HealthIdle || d.Fix != nil {
		t.Fatalf("还没检查完：%+v", d)
	}
	clean := zeroVolumeScan{done: true, offDays: store.IndexOffDayReport{Checked: 5334, Reference: true, RefFirst: "2005-01-04", RefLast: "2026-12-18"}}
	if d := indexOffDayDomain(clean, at); d.Status != job.HealthOK || d.Fix != nil || !strings.Contains(d.Detail, "5334 行") {
		t.Fatalf("没有休市日行：%+v", d)
	}
	dirty := zeroVolumeScan{done: true, offDays: store.IndexOffDayReport{Checked: 5341, Reference: true,
		Rows: make([]store.IndexOffDayRow, 7),
		Groups: []store.IndexOffDayGroup{{Table: "raw_metric", Key: string(ds.CNHS300Close), Source: "csindex",
			Dates: []string{"2007-01-01", "2009-01-01", "2013-01-01", "2015-01-01", "2019-01-01", "2021-01-01", "2025-01-01"}}}}}
	d := indexOffDayDomain(dirty, at)
	if d.Status != job.HealthSuspect || d.Fix == nil || d.Fix.Action != "repair.index-offdays" ||
		!strings.Contains(d.Detail, "7 行") || !strings.Contains(d.Detail, "沪深300 收盘价（csindex）2007-01-01、2009-01-01、2013-01-01 等 7 天") {
		t.Fatalf("有休市日行要标出来并给清理按钮：%+v", d)
	}
}

// 清理按钮：当场重新检查后删除，缓存里的检查结果跟着清空，删的只有休市日那几行。
func TestRepairIndexOffDays(t *testing.T) {
	srv, _, st := newTestServerWithStore(t)
	ctx := t.Context()
	var bars []ds.IndexDailyBar
	var closes []ds.Point
	for d := time.Date(2020, 1, 2, 0, 0, 0, 0, time.UTC); d.Year() < 2022; d = d.AddDate(0, 0, 1) {
		date := d.Format(time.DateOnly)
		if wd := d.Weekday(); wd == time.Saturday || wd == time.Sunday || date == "2021-01-01" {
			continue
		}
		bars = append(bars, ds.IndexDailyBar{Date: date, Close: 3000})
		closes = append(closes, ds.Point{Date: date, Value: 4000})
	}
	for _, code := range []string{"000001", "399001"} {
		if err := st.UpsertIndexBars(ctx, code, "tencent", bars, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	closes = append(closes, ds.Point{Date: "2021-01-01", Value: 5267.72})
	if _, err := st.UpsertPoints(ctx, ds.CNHS300Close, "csindex", closes, time.Now()); err != nil {
		t.Fatal(err)
	}
	srv.consistency.scan = srv.scanZeroVolume(ctx, time.Now())
	if d := indexOffDayDomain(srv.consistency.scan, time.Now()); d.Fix == nil {
		t.Fatalf("应当报出 2021-01-01：%+v", d)
	}
	// 策略库的回测缓存只按规格版本与数据日期失效；清理改了历史、最新日期没变，要主动清掉。
	if err := st.SaveStrategyBacktestStat(ctx, "builtin:thermo-layered", "v", "2021-12-31", []byte(`{"cagr":0.1}`), time.Now()); err != nil {
		t.Fatal(err)
	}
	srv.trackBacktest.key = "stale"
	res, err := srv.repairIndexOffDays(ctx, dataHealthFixResult{Domain: job.HealthDomainIndexOffDays})
	if stats, _ := st.StrategyStats(ctx, []string{"builtin:thermo-layered"}); len(stats["builtin:thermo-layered"]) != 0 || srv.trackBacktest.key != "" {
		t.Fatalf("清理后历史缓存应作废：%+v %q", stats, srv.trackBacktest.key)
	}
	if err != nil || res.Deleted != 1 || !strings.Contains(res.Message, "已删除 1 行") {
		t.Fatalf("清理：%+v %v", res, err)
	}
	// 审计明细带被删行的原值，误删后可以照着补回。
	if len(res.auditRows) != 1 || res.auditRows[0].Date != "2021-01-01" || res.auditRows[0].Value != 5267.72 ||
		res.auditRows[0].Key != string(ds.CNHS300Close) || res.auditRows[0].Source != "csindex" || res.auditRows[0].Reason != store.OffDayReference {
		t.Fatalf("审计行：%+v", res.auditRows)
	}
	if d := indexOffDayDomain(srv.consistency.scan, time.Now()); d.Status != job.HealthOK {
		t.Fatalf("清理后缓存结果应为正常：%+v", d)
	}
	pts, err := st.Series(ctx, ds.CNHS300Close, "csindex", "", "")
	if err != nil || len(pts) != len(bars) {
		t.Fatalf("真实交易日不该被删：%d %v", len(pts), err)
	}
}

// 要删的超过 200 行：拒绝执行、一行不删，数据健康里也不给按钮。
func TestRepairIndexOffDaysRefusesLargeBatches(t *testing.T) {
	srv, _, st := newTestServerWithStore(t)
	ctx := t.Context()
	var bars []ds.IndexDailyBar
	for d := time.Date(2020, 1, 4, 0, 0, 0, 0, time.UTC); len(bars) < 202; d = d.AddDate(0, 0, 7) {
		bars = append(bars, ds.IndexDailyBar{Date: d.Format(time.DateOnly), Close: 3000}) // 全是周六
	}
	if err := st.UpsertIndexBars(ctx, "000905", "tdx", bars, time.Now()); err != nil {
		t.Fatal(err)
	}
	_, err := srv.repairIndexOffDays(ctx, dataHealthFixResult{Domain: job.HealthDomainIndexOffDays})
	if !errors.Is(err, errFixUnavailable) || !strings.Contains(err.Error(), "202 行") {
		t.Fatalf("应拒绝执行：%v", err)
	}
	if got, _, _ := st.IndexBars(ctx, "000905", "2000-01-01", "2099-12-31"); len(got) != 202 {
		t.Fatalf("一行都不该删：%d", len(got))
	}
	scan := srv.scanZeroVolume(ctx, time.Now())
	if d := indexOffDayDomain(scan, time.Now()); d.Fix != nil || !strings.Contains(d.Detail, "超过 200 行") {
		t.Fatalf("超过上限不给按钮：%+v", d)
	}
}

func TestIndexOffDayDomainReportsReferenceGap(t *testing.T) {
	at := time.Date(2026, 12, 19, 11, 0, 0, 0, ds.Shanghai)
	scan := zeroVolumeScan{done: true, offDays: store.IndexOffDayReport{Checked: 100, Reference: true, RefGaps: []string{"2020-06-15"}, RefGapRows: 2}}
	d := indexOffDayDomain(scan, at)
	if d.Status != job.HealthSuspect || d.Fix != nil || !strings.Contains(d.Detail, "日线缺 2020-06-15") || !strings.Contains(d.Detail, "2 行指数日线不清理") {
		t.Fatalf("参考日线缺一天：%+v", d)
	}
}
