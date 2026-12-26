package store

import (
	"math"
	"slices"
	"sort"

	ds "market-thermometer/internal/datasource"
)

// 选股、逐期回测、看盘共用。正值样本里不高于当前值的比例，含相等值和当天。
func valuationPercentile(current float64, le, n int) *float64 {
	if current <= 0 || n < 60 {
		return nil
	}
	return new(math.Round(float64(le)/float64(n)*1000) / 10)
}

type ValuationBand struct {
	From string  `json:"from"`
	Last float64 `json:"last"`
	Pct  float64 `json:"pct"`
	P20  float64 `json:"p20"`
	P50  float64 `json:"p50"`
	P80  float64 `json:"p80"`
}

type ValuationWindow struct {
	To string         `json:"to"`
	PE *ValuationBand `json:"pe,omitempty"`
	PB *ValuationBand `json:"pb,omitempty"`
}

// ValuationWindows 用 StockExt 的日期升序原始行，与选股一样在最近两年内找最新估值日。
// 在对齐 K 线前统计，避免日线缺口漏掉估值，或最后一条只有成交量时挪动窗口。
func ValuationWindows(rows []ds.StockExt, asOf string) map[string]ValuationWindow {
	day := dateInt(asOf)
	for len(rows) > 0 {
		last := rows[len(rows)-1]
		d := dateInt(last.Date)
		if d < day-20000 {
			return nil
		}
		if d <= day && (last.PETTM != nil || last.PB != nil || last.TotalMV != nil) {
			break
		}
		rows = rows[:len(rows)-1]
	}
	if len(rows) == 0 {
		return nil
	}
	to := rows[len(rows)-1].Date
	out := make(map[string]ValuationWindow, 3)
	for key, years := range map[string]int{"3y": 3, "5y": 5, "all": 0} {
		sample := rows
		if years > 0 {
			from := intDate(dateInt(to) - years*10000)
			sample = rows[sort.Search(len(rows), func(i int) bool { return rows[i].Date >= from }):]
		}
		out[key] = ValuationWindow{
			To: to,
			PE: valuationBand(sample, func(e ds.StockExt) *float64 { return e.PETTM }),
			PB: valuationBand(sample, func(e ds.StockExt) *float64 { return e.PB }),
		}
	}
	return out
}

func valuationBand(rows []ds.StockExt, value func(ds.StockExt) *float64) *ValuationBand {
	current := value(rows[len(rows)-1])
	if current == nil || *current <= 0 {
		return nil
	}
	vals := make([]float64, 0, len(rows))
	var from string
	le := 0
	for _, row := range rows {
		v := value(row)
		if v == nil || *v <= 0 {
			continue
		}
		if from == "" {
			from = row.Date
		}
		if *v <= *current {
			le++
		}
		vals = append(vals, *v)
	}
	pct := valuationPercentile(*current, le, len(vals))
	if pct == nil {
		return nil
	}
	slices.Sort(vals)
	q := func(p int) float64 { return vals[(len(vals)-1)*p/100] }
	return &ValuationBand{From: from, Last: *current, Pct: *pct, P20: q(20), P50: q(50), P80: q(80)}
}
