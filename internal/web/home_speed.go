package web

import (
	"math"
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

type speedPoint struct {
	at     time.Time
	minute int
	price  float64
}

type speedSeries []speedPoint

// 11:30 和 13:00 是同一个交易分钟边界。收盘试撮不参与，15:00 的成交可作终点。
func speedMinute(t time.Time) int {
	m := minuteOfDay(t)
	switch {
	case m >= 570 && m <= 690:
		return m - 570
	case m >= 780 && (m < 897 || m == 900):
		return m - 660
	}
	return -1
}

func (series *speedSeries) add(now time.Time, q LiveQuote) *mydaySpeed {
	now = now.In(ds.Shanghai)
	at, err := time.ParseInLocation(time.DateTime, q.Time, ds.Shanghai)
	day := now.Format(time.DateOnly)
	if p := *series; len(p) != 0 && p[0].at.Format(time.DateOnly) != day {
		*series = nil
	}
	if err != nil || !q.ExchangeTime || q.Halted || q.Suspect || !(q.Price > 0) || math.IsInf(q.Price, 0) ||
		!(q.Volume > 0) || at.Format(time.DateOnly) != day || q.Date != "" && q.Date != day || at.After(now) {
		return nil
	}
	m := speedMinute(at)
	// 午休、盘后只接受当日最后的成交，盘中不可沿用断流前的价格。
	clock := minuteOfDay(now)
	settled := m == 120 && clock >= 690 && clock < 780 || m == 240 && clock >= 900
	if m < 0 || !settled && (speedMinute(now) < 0 || now.Sub(at) > 30*time.Second) {
		return nil
	}
	points := *series
	if len(points) > 0 {
		last := points[len(points)-1]
		if at.Before(last.at) {
			return nil
		}
		if m-last.minute > 1 && !(m == 240 && last.minute == 236) {
			points = nil
		} else if m == last.minute {
			points = points[:len(points)-1]
		}
	}
	for len(points) > 0 && m-points[0].minute > 35 {
		points = points[1:]
	}
	points = append(points, speedPoint{at, m, q.Price})
	*series = points
	s := &mydaySpeed{At: at.Format("15:04:05"), From: points[0].at.Format("15:04")}
	for _, p := range points {
		switch m - p.minute {
		case 5:
			s.Five = floatPtr(q.Price/p.price - 1)
		case 30:
			s.Thirty = floatPtr(q.Price/p.price - 1)
		}
	}
	return s
}

// 仅由 homeLoop 调用。只续用原订阅，在已有批次里取带交易所时间的样本。
func (s *Server) speedSamples(mine []mydaySec, session holdingSession) map[quote.Key]quote.Quote {
	if s.quoteEngine == nil || session.day != session.now.In(ds.Shanghai).Format(time.DateOnly) || speedMinute(session.now) < 0 {
		return nil
	}
	keys := make([]quote.Key, 0, len(mine))
	for _, m := range mine {
		keys = append(keys, quote.Key{Kind: m.Kind, Code: m.Code})
	}
	return s.quoteEngine.StampedSamples(keys)
}
