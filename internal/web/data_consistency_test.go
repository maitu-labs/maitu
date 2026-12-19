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
	latest, issue, lags, ok := compareOverseas("标普500", idx, us)
	if latest != "2026-12-18" || !lags || ok || !strings.Contains(issue, "海外指数日线停在 2026-12-14，美股插件已到 2026-12-18") {
		t.Fatalf("海外指数落后：%s %q %v %v", latest, issue, lags, ok)
	}
	idx = append(idx, ds.IndexDailyBar{Date: "2026-12-18", Close: 7301.33})
	if _, issue, _, ok := compareOverseas("标普500", idx, us); !ok || issue != "" {
		t.Fatalf("同一天收盘价一致：%q", issue)
	}
	idx[len(idx)-1].Close = 7400
	if _, issue, lags, ok := compareOverseas("标普500", idx, us); ok || lags || !strings.Contains(issue, "收盘价对不上") {
		t.Fatalf("同一天收盘价差 1.4%%：%q", issue)
	}
	if _, issue, _, ok := compareOverseas("标普500", nil, us); ok || issue != "" {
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
