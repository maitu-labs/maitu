package web

import (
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
