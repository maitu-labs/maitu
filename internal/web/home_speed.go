package web

import (
	"math"
	"sort"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/quote"
)

// 涨速只随 myday_quotes 推送。首尾时间均来自交易所，不能把推送时刻当成交时间。
type mydaySpeed struct {
	At     string   `json:"at"`
	From   string   `json:"from"`
	Five   *float64 `json:"five,omitempty"`
	Thirty *float64 `json:"thirty,omitempty"`
}

// 每只证券常规每 15 秒存 1 笔，单笔 16 字节。终场成交单独保留。
type speedPoint struct {
	unix  int64
	price float64
}

func (p speedPoint) at() time.Time { return time.Unix(p.unix, 0).In(ds.Shanghai) }

type speedSeries []speedPoint

// 11:30 和 13:00 是同一交易秒。排除收盘试撮，允许收盘成交。
func speedSecond(t time.Time) int {
	m := minuteOfDay(t)
	switch {
	case m >= 570 && m < 690:
		return (m-570)*60 + t.Second()
	case m == 690:
		return 7200
	case m >= 780 && m < 897:
		return (m-660)*60 + t.Second()
	case m == 900:
		return 14400
	}
	return -1
}

func speedSettled(now, at time.Time) bool {
	m, clock := minuteOfDay(at), minuteOfDay(now)
	return m == 690 && clock >= 690 && clock < 780 || m == 900 && clock >= 900
}

func (points speedSeries) change(sec int, price float64) *float64 {
	i := sort.Search(len(points), func(i int) bool { return speedSecond(points[i].at()) > sec }) - 1
	if i < 0 || sec-speedSecond(points[i].at()) > 30 {
		return nil
	}
	return floatPtr(price/points[i].price - 1)
}

func (points speedSeries) speed(at time.Time, price float64) *mydaySpeed {
	sec := speedSecond(at)
	return &mydaySpeed{
		At: at.Format("15:04:05"), From: points[0].at().Format("15:04"),
		Five: points.change(sec-300, price), Thirty: points.change(sec-1800, price),
	}
}

func (series *speedSeries) add(now time.Time, q LiveQuote) *mydaySpeed {
	now = now.In(ds.Shanghai)
	at, err := time.ParseInLocation(time.DateTime, q.Time, ds.Shanghai)
	day := now.Format(time.DateOnly)
	points := *series
	if len(points) != 0 && points[0].at().Format(time.DateOnly) != day {
		*series, points = nil, nil
	}
	// 交易段结束后，引擎可能只剩接收时间。只沿用当日已核实的终值。
	if len(points) > 0 {
		last := points[len(points)-1]
		if !q.Halted && !q.Suspect && speedSettled(now, last.at()) && (!q.ExchangeTime || !speedSettled(now, at)) {
			return points.speed(last.at(), last.price)
		}
	}
	sec := speedSecond(at)
	if err != nil || !q.ExchangeTime || q.Halted || q.Suspect || !(q.Price > 0) || math.IsInf(q.Price, 0) ||
		!(q.Volume > 0) || at.Format(time.DateOnly) != day || q.Date != "" && q.Date != day || at.After(now) ||
		sec < 0 || !speedSettled(now, at) && (speedSecond(now) < 0 || now.Sub(at) > 30*time.Second) {
		return nil
	}
	if len(points) > 0 {
		last := points[len(points)-1].at()
		if at.Before(last) {
			return nil
		}
		gap := sec - speedSecond(last)
		switch {
		case gap > 60 && !(sec == 14400 && minuteOfDay(last) == 896):
			points = nil
		case gap == 0:
			points = points[:len(points)-1]
		case gap < 15 && !speedSettled(now, at):
			return points.speed(at, q.Price)
		}
	}
	for len(points) > 0 && sec-speedSecond(points[0].at()) > 35*60 {
		points = points[1:]
	}
	points = append(points, speedPoint{at.Unix(), q.Price})
	*series = points
	return points.speed(at, q.Price)
}

// 仅由 homeLoop 调用。只续用原订阅，在已有批次里取带交易所时间的样本。
func (s *Server) speedSamples(mine []mydaySec, session holdingSession) map[quote.Key]quote.Quote {
	if s.quoteEngine == nil || session.day != session.now.In(ds.Shanghai).Format(time.DateOnly) || minuteOfDay(session.now) < 570 {
		return nil
	}
	keys := make([]quote.Key, 0, len(mine))
	for _, m := range mine {
		keys = append(keys, quote.Key{Kind: m.Kind, Code: m.Code})
	}
	return s.quoteEngine.StampedSamples(keys)
}
