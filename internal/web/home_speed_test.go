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
}

func TestMyDaySpeedTwoMinuteGap(t *testing.T) {
	var series speedSeries
	// 10:00 至 10:02 断流。两个区间的参考点先后经过缺口，互不影响。
	for i := -30; i <= 32; i++ {
		if i == 1 {
			continue
		}
		now := liveClock(10, 0).Add(time.Duration(i) * time.Minute)
		price := 100 + float64(i)
		s := series.add(now, speedQuote(now, price))
		if i < 2 {
			continue
		}
		for minutes, change := range map[int]*float64{5: s.Five, 30: s.Thirty} {
			ref := i - minutes
			if ref == 1 {
				if change != nil {
					t.Fatalf("%v 近 %d 分的参考点落在缺口，应缺数", now, minutes)
				}
			} else if change == nil || math.Abs(*change-(price/(100+float64(ref))-1)) > 1e-9 {
				t.Fatalf("%v 近 %d 分应能使用缺口外的报价", now, minutes)
			}
		}
	}
}

func TestMyDaySpeedMissingPushKeepsHistory(t *testing.T) {
	f := newHoldingsFixture(t)
	now := liveClock(10, 0)
	f.srv.now = func() time.Time { return now }
	for i := 0; i <= 5; i++ {
		f.quotes["600000"] = speedQuote(now, 10)
		if i == 4 {
			delete(f.quotes, "600000")
		}
		s, _ := f.stockPush(t)["speed"].(*mydaySpeed)
		if i == 4 && s != nil {
			t.Fatal("缺报时不应推送旧涨速")
		}
		if i == 5 && (s == nil || s.Five == nil || *s.Five != 0) {
			t.Fatal("恢复报价后应能使用缺报前的有效样本")
		}
		now = now.Add(time.Minute)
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

func TestMyDaySpeedTradingSeconds(t *testing.T) {
	for _, start := range []time.Time{liveClock(10, 0), liveClock(11, 28)} {
		var series speedSeries
		// 首笔在第 55 秒，此后每秒一笔，第二组跨过午休。
		for sec := 55; sec <= 1855; sec++ {
			now := start.Add(time.Duration(sec) * time.Second)
			if now.After(liveClock(11, 30)) {
				now = now.Add(90 * time.Minute)
			}
			s := series.add(now, speedQuote(now, float64(sec)))
			if s == nil || (s.Five != nil) != (sec >= 355) || (s.Thirty != nil) != (sec >= 1855) {
				t.Fatalf("首笔 %v: 第 %d 秒的区间错误 %+v", start, sec, s)
			}
			if sec == 355 && math.Abs(*s.Five-(355.0/55-1)) > 1e-9 ||
				sec == 1855 && math.Abs(*s.Thirty-(1855.0/55-1)) > 1e-9 {
				t.Fatal("不能用同一分钟较晚的报价覆盖首笔", s)
			}
		}
		if len(series) > 143 {
			t.Fatal("保留样本过多", len(series))
		}
	}
}

func TestMyDaySpeedReferenceAge(t *testing.T) {
	var series speedSeries
	for _, sec := range []int{0, 15, 45, 105, 165, 225, 285, 331, 345, 376} {
		now := liveClock(10, 0).Add(time.Duration(sec) * time.Second)
		s := series.add(now, speedQuote(now, 100+float64(sec)))
		if sec == 331 && (s.Five == nil || math.Abs(*s.Five-(431.0/115-1)) > 1e-9) {
			t.Fatal("要取目标时刻之前最近一笔", s)
		}
		if sec == 376 && s.Five != nil {
			t.Fatal("早于目标 31 秒的报价不能代替基准")
		}
	}
}

func TestMyDaySpeedSettledPush(t *testing.T) {
	f := newHoldingsFixture(t)
	for _, end := range []time.Time{liveClock(11, 30), liveClock(15, 0)} {
		now := end.Add(-5 * time.Minute)
		f.srv.now = func() time.Time { return now }
		for ; !now.After(end); now = now.Add(time.Minute) {
			f.quotes["600000"] = speedQuote(now, 10)
			f.stockPush(t)
		}
		// 终值已核实，后续报价只有接收时间，不能拿来重算。
		for _, d := range []time.Duration{time.Minute, time.Hour} {
			now = end.Add(d)
			q := speedQuote(now, 10.1)
			q.ExchangeTime = false
			f.quotes["600000"] = q
			s, _ := f.stockPush(t)["speed"].(*mydaySpeed)
			if s == nil || s.At != end.Format("15:04:05") || s.Five == nil || *s.Five != 0 {
				t.Fatalf("%v 终值丢失或变化 %+v", now, s)
			}
		}
		now = liveClock(13, 0)
		if end.Hour() == 15 {
			now = now.AddDate(0, 0, 1)
		}
		if f.stockPush(t)["speed"] != nil {
			t.Fatal("沿用上一交易段的终值")
		}
	}
}
