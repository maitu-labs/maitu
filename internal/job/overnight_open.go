package job

import (
	"context"
	"math"
	"slices"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
)

// OvernightSample 保留分子、分母，便于从当日开盘价核对除权后的开盘缺口。
type OvernightSample struct {
	Date string  `json:"date"`
	Open float64 `json:"open"`
	Prev float64 `json:"prev"`
	Mult float64 `json:"mult"`
	Gap  float64 `json:"gap"`
	Day  float64 `json:"day"`
}

type OvernightResult struct {
	Kind        string            `json:"kind"`
	Code        string            `json:"code"`
	Name        string            `json:"name"`
	Count       int               `json:"count"`
	Test        int               `json:"test"`
	Start       string            `json:"start,omitempty"`
	End         string            `json:"end,omitempty"`
	Status      string            `json:"status"` // few / unstable / stable
	Gap         float64           `json:"gap"`
	Normal      float64           `json:"normal"`
	Day         float64           `json:"day"`
	BaseMAE     float64           `json:"baseMae"`
	GroupMAE    float64           `json:"groupMae"`
	MissingBar  int               `json:"missingBar"`
	MissingOpen int               `json:"missingOpen"`
	Recent      []OvernightSample `json:"recent,omitempty"`
}

type openWindow struct {
	prev, date string
	change     float64
}

// 以待解释的开盘为上界，不含当天。只接受两次 A 股交易间恰有一次美股收盘的样本。
func openWindows(ctx context.Context, st *store.Store, open time.Time, tolerance float64) ([]openWindow, error) {
	start := open.AddDate(-3, 0, 0)
	from, to := start.AddDate(0, 0, -35).Format(time.DateOnly), open.AddDate(0, 0, -1).Format(time.DateOnly)
	cal, err := st.TradingCalendar(ctx, from, to)
	if err != nil {
		return nil, err
	}
	// 老库的交易日历可能缺月，只用有沪深 300 收盘的日期补缺，不把所有工作日都算开市。
	coverage, err := st.Coverage(ctx)
	if err != nil {
		return nil, err
	}
	for _, row := range coverage {
		if row.Metric != ds.CNHS300Close {
			continue
		}
		points, err := st.Series(ctx, row.Metric, row.Source, from, to)
		if err != nil {
			return nil, err
		}
		for _, p := range points {
			if _, known := cal[p.Date]; !known && p.Value > 0 {
				cal[p.Date] = true
			}
		}
	}
	index, _, err := st.IndexBars(ctx, "000300", from, to)
	if err != nil {
		return nil, err
	}
	for _, p := range index {
		if _, known := cal[p.Date]; !known && p.Close > 0 {
			cal[p.Date] = true
		}
	}
	overrides, err := st.MarketCalendarDays(ctx, USMarketID, from, to)
	if err != nil {
		return nil, err
	}
	days := map[string]market.Day{}
	for _, day := range overrides {
		days[day.Date] = day.MarketDay
	}
	bars, err := st.IntlBars(ctx, USMarketID, "NDX", from, to)
	if err != nil {
		return nil, err
	}
	global, _, err := st.IndexBars(ctx, "global:NDX", from, to)
	if err != nil {
		return nil, err
	}
	p, g := map[string]float64{}, map[string]float64{}
	for _, b := range bars {
		p[b.Date] = b.Close
	}
	for _, b := range global {
		g[b.Date] = b.Close
	}
	// 同一美东日期的收盘在次日北京时间凌晨。所以先处理今天的 A 股开盘，再加入当天美股场次。
	var windows []openWindow
	var previous, base, last string
	var closed time.Time
	count := 0
	for d := start.AddDate(0, 0, -35); d.Before(open); d = d.AddDate(0, 0, 1) {
		date := d.Format(time.DateOnly)
		if cal[date] {
			if !d.Before(start) && previous != "" && count == 1 && closed.Before(d) {
				if change, ok := singleNDX(base, last, p, g, tolerance); ok {
					windows = append(windows, openWindow{previous, date, change})
				}
			}
			previous, base, count = date, last, 0
		}
		day, ok := days[date]
		if !ok {
			day, err = market.NYSEDay(date)
			if err != nil {
				return nil, err
			}
		}
		if spans := market.USMeta.SessionsOn(day); len(spans) > 0 {
			last, closed = date, spans[len(spans)-1].Close
			count++
		}
	}
	return windows, nil
}

func singleNDX(a, b string, p, g map[string]float64, tolerance float64) (float64, bool) {
	for _, date := range []string{a, b} {
		if p[date] > 0 && g[date] > 0 && math.Abs(g[date]/p[date]-1) > tolerance {
			return 0, false
		}
	}
	for _, series := range []map[string]float64{p, g} {
		if series[a] > 0 && series[b] > 0 {
			return (series[b]/series[a] - 1) * 100, true
		}
	}
	return 0, false
}

func openMedian(x []float64) float64 {
	if len(x) == 0 {
		return 0
	}
	y := slices.Clone(x)
	slices.Sort(y)
	return (y[len(y)/2] + y[(len(y)-1)/2]) / 2
}

// 后一年逐日用严格早于当日的历史估计，平时包含所有有效单场日。缺口不是可交易收益。
func compareOpen(r *OvernightResult, windows []openWindow, bars map[string]ds.StockBar, ext map[string]ds.StockExt, split string, up bool) {
	var all, group, intraday []float64
	train, trained := 0, 0
	for _, w := range windows {
		prev, b, e := bars[w.prev].Close, bars[w.date], ext[w.date]
		match := (up && w.change >= 1) || (!up && w.change <= -1)
		if prev <= 0 || b.Close <= 0 || b.Mult <= 0 {
			if match {
				r.MissingBar++
			}
			continue
		}
		if e.Open <= 0 || e.Volume <= 0 {
			if match {
				r.MissingOpen++
			}
			continue
		}
		gap := (e.Open*b.Mult/prev - 1) * 100
		if w.date < split {
			train++
		}
		if match {
			if r.Start == "" {
				r.Start = w.date
			}
			r.End = w.date
			if w.date < split {
				trained++
			} else {
				r.Test++
				r.BaseMAE += math.Abs(gap - openMedian(all))
				r.GroupMAE += math.Abs(gap - openMedian(group))
			}
			day := (b.Close/e.Open - 1) * 100
			r.Recent = append(r.Recent, OvernightSample{w.date, e.Open, prev, b.Mult, gap, day})
			group, intraday = append(group, gap), append(intraday, day)
		}
		all = append(all, gap)
	}
	r.Count = len(group)
	r.Recent = r.Recent[max(0, len(group)-5):]
	slices.Reverse(r.Recent)
	r.Status = "few"
	if r.Count < 30 || r.Test < 10 || trained == 0 {
		return
	}
	r.BaseMAE /= float64(r.Test)
	r.GroupMAE /= float64(r.Test)
	early := openMedian(group[:trained]) - openMedian(all[:train])
	late := openMedian(group[trained:]) - openMedian(all[train:])
	r.Status = "unstable"
	if r.GroupMAE < r.BaseMAE && early*late > 0 {
		r.Status = "stable"
		r.Gap, r.Normal, r.Day = openMedian(group), openMedian(all), openMedian(intraday)
	}
}

// OvernightOpens 对当前这一页的持仓或自选做一次历史重建，行情只按代码及区间读取。
func OvernightOpens(ctx context.Context, st *store.Store, open time.Time, up bool, items []store.Security, tolerance float64) ([]OvernightResult, error) {
	windows, err := openWindows(ctx, st, open, tolerance)
	if err != nil {
		return nil, err
	}
	names, err := st.SecurityNames(ctx, items)
	if err != nil {
		return nil, err
	}
	out := make([]OvernightResult, 0, len(items))
	from := open.AddDate(-3, 0, -36).Format(time.DateOnly)
	for _, it := range items {
		bars, err := st.StockBars(ctx, it.Code, from)
		if err != nil {
			return nil, err
		}
		ext, err := st.StockExtAfter(ctx, it.Code, from)
		if err != nil {
			return nil, err
		}
		b, e := map[string]ds.StockBar{}, map[string]ds.StockExt{}
		for _, x := range bars {
			b[x.Date] = x
		}
		for _, x := range ext {
			e[x.Date] = x
		}
		r := OvernightResult{Kind: it.Kind, Code: it.Code, Name: names[it.Kind+":"+it.Code]}
		compareOpen(&r, windows, b, e, open.AddDate(-1, 0, 0).Format(time.DateOnly), up)
		out = append(out, r)
	}
	return out, nil
}
