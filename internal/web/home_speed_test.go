package web

import (
	"math"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
)

func speedQuote(at time.Time, price float64) LiveQuote {
	return LiveQuote{Price: price, PreClose: 10.2, Volume: 1000, Open: 10, ExchangeTime: true, Date: at.Format(time.DateOnly), Time: at.Format(time.DateTime)}
}

func TestMyDaySpeedMinutes(t *testing.T) {
	var series speedSeries
	start := time.Date(2026, 12, 31, 11, 4, 0, 0, ds.Shanghai)
	for i := 0; i <= 39; i++ {
		now := start.Add(time.Duration(i) * time.Minute)
		if i > 26 {
			now = now.Add(90 * time.Minute)
		}
		s := series.add(now, speedQuote(now, 100+float64(i)))
		if s == nil || (s.Five != nil) != (i >= 5) || (s.Thirty != nil) != (i >= 30) {
			t.Fatalf("第 %d 分钟：%+v", i, s)
		}
		if i == 30 && (s.From != "11:04" || s.At != "13:04:00" || math.Abs(*s.Thirty-0.3) > 1e-9 || math.Abs(*s.Five-0.04) > 1e-9) {
			t.Fatalf("午休不计入涨速 %+v", s)
		}
	}
	if len(series) > 36 {
		t.Fatal("保留了过长的历史", len(series))
	}
	now := start.Add(135 * time.Minute)
	if s := series.add(now, speedQuote(now, 30)); s.Five != nil || s.From != "13:19" {
		t.Fatal("断流后重新积累", s)
	}
}

func TestMyDaySpeedRejectsInvalid(t *testing.T) {
	now := time.Date(2026, 12, 31, 10, 0, 0, 0, ds.Shanghai)
	for _, change := range []func(*LiveQuote){
		func(q *LiveQuote) { q.ExchangeTime = false },
		func(q *LiveQuote) { q.Halted = true },
		func(q *LiveQuote) { q.Suspect = true },
		func(q *LiveQuote) { q.Price = 0 },
		func(q *LiveQuote) { q.Volume = 0 },
		func(q *LiveQuote) { q.Time = "2026-12-31 09:58:00" },
		func(q *LiveQuote) { q.Time = "2026-12-30 10:00:00" },
		func(q *LiveQuote) { q.Date = "2026-12-30" },
	} {
		var series speedSeries
		q := speedQuote(now, 10)
		change(&q)
		if s := series.add(now, q); s != nil || len(series) != 0 {
			t.Fatalf("无效样本：%+v", q)
		}
	}
	for _, hm := range []string{"09:20", "09:29", "12:30", "14:59", "15:01"} {
		var series speedSeries
		at, _ := time.ParseInLocation("2006-01-02 15:04", "2026-12-31 "+hm, ds.Shanghai)
		if s := series.add(at, speedQuote(at, 10)); s != nil {
			t.Fatal(hm, s)
		}
	}
}

func TestMyDaySpeedPush(t *testing.T) {
	f := newHoldingsFixture(t)
	now := f.marketOpen()
	f.srv.now = func() time.Time { return now }
	for i := 0; i <= 5; i++ {
		f.quotes["600000"] = speedQuote(now, 10)
		item := f.stockPush(t)
		s, ok := item["speed"].(*mydaySpeed)
		if !ok || s == nil || i == 5 && (s.Five == nil || *s.Five != 0) {
			t.Fatal("同价有成交也要记", item)
		}
		now = now.Add(time.Minute)
	}
	f.quotes["600000"] = speedQuote(now, 101)
	if item := f.stockPush(t); item["speed"] != nil || item["quoteNote"] != "报价待核" {
		t.Fatal("待核仍显示涨速", item)
	}
}

func TestMyDaySpeedCloseAndMidnight(t *testing.T) {
	var series speedSeries
	at := time.Date(2026, 12, 31, 14, 55, 0, 0, ds.Shanghai)
	for _, i := range []int{0, 1, 5} {
		now := at.Add(time.Duration(i) * time.Minute)
		s := series.add(now, speedQuote(now, 10))
		if i == 5 && (s == nil || s.Five == nil || *s.Five != 0) {
			t.Fatal("收盘成交应与 14:55 对比", s)
		}
	}
	if series.add(at.AddDate(0, 0, 1), speedQuote(at, 10)) != nil || len(series) > 0 {
		t.Fatal("跨日仍保留昨天的记录")
	}
}
