package job

import (
	"context"
	"math"
	"slices"
	"strings"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/portfolio"
	"market-thermometer/internal/store"
)

type StyleLeg struct {
	Code string `json:"code"`
	Name string `json:"name"`
	Kind string `json:"kind"`
}

type StyleGroup struct {
	ID         string     `json:"id"`
	Title      string     `json:"title"`
	Left       StyleLeg   `json:"left"`
	Right      StyleLeg   `json:"right"`
	ETFPool    []string   `json:"etfPool"`
	AsOf       string     `json:"asOf"`
	Stale      bool       `json:"stale"`
	Behind     int        `json:"behindTradingDays"`
	Momentum20 *float64   `json:"momentum20"`
	Momentum60 *float64   `json:"momentum60"`
	Percentile float64    `json:"percentile"`
	Samples    int        `json:"samples"`
	Leader     string     `json:"leader"`
	Series     []ds.Point `json:"series"`
}

type stylePair struct {
	left, right StyleLeg
	pool        []string
}

const styleIndex = "index"

var styleGroups = []struct {
	id, title string
	pairs     []stylePair
}{
	{"size", "大盘 / 小盘", []stylePair{{StyleLeg{"000300", "大盘", styleIndex}, StyleLeg{"000852", "小盘", styleIndex}, []string{"510300", "512100"}}}},
	{"growth", "成长 / 红利", []stylePair{
		{StyleLeg{"399006", "成长", styleIndex}, StyleLeg{"515080", "红利", store.SecFund}, []string{"159915", "515080"}},
		{StyleLeg{"159915", "成长", store.SecFund}, StyleLeg{"510880", "红利", store.SecFund}, []string{"159915", "510880"}},
	}},
	{"technology", "科技 / 核心", []stylePair{{StyleLeg{"000688", "科技", styleIndex}, StyleLeg{"000300", "核心", styleIndex}, []string{"588000", "510300"}}}},
	{"bonds", "股票 / 国债", []stylePair{{StyleLeg{"510300", "股票", store.SecFund}, StyleLeg{"511010", "国债", store.SecFund}, []string{"510300", "511010"}}}},
	{"gold", "股票 / 黄金", []stylePair{{StyleLeg{"510300", "股票", store.SecFund}, StyleLeg{"518880", "黄金", store.SecFund}, []string{"510300", "518880"}}}},
}

func LoadStyleCompass(ctx context.Context, st *store.Store, route []string, now time.Time) ([]StyleGroup, error) {
	to := ds.LatestFinalDate(now)
	end, err := time.Parse(time.DateOnly, to)
	if err != nil {
		return nil, err
	}
	from := end.AddDate(-5, 0, 0)
	calendar, err := tradingCalendar(ctx, st, from, end)
	if err != nil {
		return nil, err
	}
	cache := map[StyleLeg]map[string]float64{}
	load := func(leg StyleLeg) (map[string]float64, error) {
		key := StyleLeg{Code: leg.Code, Kind: leg.Kind}
		if data, ok := cache[key]; ok {
			return data, nil
		}
		prices, err := stylePrices(ctx, st, route, leg, from, to)
		if err != nil {
			return nil, err
		}
		cache[key] = prices
		return prices, nil
	}
	groups := make([]StyleGroup, 0, len(styleGroups))
	for _, def := range styleGroups {
		for _, pair := range def.pairs {
			left, err := load(pair.left)
			if err != nil {
				return nil, err
			}
			right, err := load(pair.right)
			if err != nil {
				return nil, err
			}
			group, ok := calculateStyle(left, right, end.AddDate(-1, 0, 0).Format(time.DateOnly), pair)
			if ok {
				group.ID, group.Title = def.id, def.title
				for _, date := range calendar {
					if date > group.AsOf {
						group.Behind++
					}
				}
				group.Stale = group.Behind > 2
				groups = append(groups, group)
				break
			}
		}
	}
	return groups, nil
}

func tradingCalendar(ctx context.Context, st *store.Store, from, to time.Time) ([]string, error) {
	known, err := st.TradingCalendar(ctx, from.Format(time.DateOnly), to.Format(time.DateOnly))
	if err != nil {
		return nil, err
	}
	dates := make([]string, 0, int(to.Sub(from).Hours()/24)+1)
	for day := from; !day.After(to); day = day.AddDate(0, 0, 1) {
		date := day.Format(time.DateOnly)
		if known.Open(day) {
			dates = append(dates, date)
		}
	}
	return dates, nil
}

func stylePrices(ctx context.Context, st *store.Store, route []string, leg StyleLeg, from time.Time, to string) (map[string]float64, error) {
	if leg.Kind == styleIndex {
		bars, _, err := st.IndexBars(ctx, leg.Code, from.Format(time.DateOnly), to)
		if err == nil && leg.Code == "000300" {
			bars, err = withLegacyHS300Closes(ctx, st, route, bars, from.Format(time.DateOnly), to)
		}
		if err != nil {
			return nil, err
		}
		prices := make(map[string]float64, len(bars))
		for _, bar := range bars {
			prices[bar.Date] = bar.Close
		}
		return prices, nil
	}
	bars, err := st.StockBars(ctx, leg.Code, from.AddDate(0, 0, -1).Format(time.DateOnly))
	if err != nil {
		return nil, err
	}
	dates, closes, mults := make([]string, 0, len(bars)), make([]float64, 0, len(bars)), make([]float64, 0, len(bars))
	for _, bar := range bars {
		if bar.Date > to || !positiveStylePrice(bar.Close) {
			continue
		}
		mult := bar.Mult
		if !positiveStylePrice(mult) {
			mult = 1
		}
		dates, closes, mults = append(dates, bar.Date), append(closes, bar.Close), append(mults, mult)
	}
	return portfolio.HFQ(dates, closes, mults), nil
}

func calculateStyle(left, right map[string]float64, plotFrom string, pair stylePair) (StyleGroup, bool) {
	points := make([]ds.Point, 0, min(len(left), len(right)))
	for date, a := range left {
		if b := right[date]; positiveStylePrice(a) && positiveStylePrice(b) && positiveStylePrice(a/b) {
			points = append(points, ds.Point{Date: date, Value: a / b})
		}
	}
	if len(points) == 0 {
		return StyleGroup{}, false
	}
	slices.SortFunc(points, func(a, b ds.Point) int { return strings.Compare(a.Date, b.Date) })
	last := points[len(points)-1]
	before, equal := 0, 0
	for _, point := range points {
		switch {
		case point.Value < last.Value:
			before++
		case point.Value == last.Value:
			equal++
		}
	}
	i, _ := slices.BinarySearchFunc(points, plotFrom, func(a ds.Point, date string) int { return strings.Compare(a.Date, date) })
	row := StyleGroup{Left: pair.left, Right: pair.right, ETFPool: pair.pool, AsOf: last.Date,
		Percentile: (float64(before) + float64(equal)/2) / float64(len(points)), Samples: len(points), Series: points[i:], Leader: "样本不足"}
	if len(points) > 60 {
		row.Momentum60 = new(last.Value/points[len(points)-61].Value - 1)
	}
	if len(points) > 20 {
		change := last.Value/points[len(points)-21].Value - 1
		row.Momentum20 = &change
		switch {
		case row.Momentum60 != nil && change**row.Momentum60 < 0:
			row.Leader = "分歧"
		case change > 0:
			row.Leader = pair.left.Name + "占优"
		case change < 0:
			row.Leader = pair.right.Name + "占优"
		default:
			row.Leader = "相对持平"
		}
	}
	return row, true
}

func positiveStylePrice(price float64) bool {
	return price > 0 && !math.IsInf(price, 0)
}
