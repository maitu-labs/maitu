package sim

import (
	"math"
	"slices"
	"strings"
)

type HoldingAttribution struct {
	Code         string   `json:"code"`
	Kind         string   `json:"kind"`
	Name         string   `json:"name"` // 由接口层按本地证券名称填写
	Realized     float64  `json:"realized"`
	Unrealized   float64  `json:"unrealized"`
	Commission   float64  `json:"commission"`
	StampDuty    float64  `json:"stampDuty"`
	Sales        int      `json:"sales"`
	WinRate      *float64 `json:"winRate"`
	AvgHoldDays  *float64 `json:"avgHoldDays"`
	Contribution *float64 `json:"contribution"`
}

type holdingStats struct {
	HoldingAttribution
	wins            int
	sold, shareDays float64
}

// 区间净盈亏 = 区间内已实现 + 期末浮盈 − 期初浮盈。已清仓的票期末浮盈为零。
func openingAttribution(ps map[string]*pos) map[string]*holdingStats {
	rows := make(map[string]*holdingStats)
	for code, p := range ps {
		if p.qty > 1e-9 {
			rows[code] = &holdingStats{HoldingAttribution: HoldingAttribution{
				Code: code, Kind: p.kind, Unrealized: p.cost - p.qty*p.lastPrice,
			}}
		}
	}
	return rows
}

func tallySimFill(positions map[string]*pos, stats map[string]*holdingStats, o *Order, day int, params Params, journal *journalAccumulator) (float64, float64) {
	row := stats[o.Code]
	if row == nil {
		row = &holdingStats{HoldingAttribution: HoldingAttribution{Code: o.Code, Kind: o.Kind}}
		stats[o.Code] = row
	}
	var previousQty, entryDay float64
	if p := positions[o.Code]; p != nil {
		previousQty, entryDay = p.qty, p.entryDay
	}
	cash, realized := applyFill(positions, o)
	if journal != nil {
		journal.record(o, o.Side == Sell && previousQty > 0, float64(day)-entryDay, realized)
	}
	stamp := 0.0
	if o.Side == Sell {
		if o.Kind == "stock" {
			stamp = min(o.Fee, round(o.Amount*params.StampDuty, 2))
		}
		row.Sales++
		if realized > 0 {
			row.wins++
		}
		row.Realized += realized
		if previousQty > 0 {
			qty := min(o.Qty, previousQty)
			row.sold += qty
			row.shareDays += qty * max(0, float64(day)-entryDay)
		}
	} else if p := positions[o.Code]; p.qty > 0 {
		p.entryDay = (entryDay*previousQty + float64(day)*o.Qty) / p.qty
	}
	row.StampDuty += stamp
	row.Commission += o.Fee - stamp
	return cash, realized
}

func holdingAttributions(stats map[string]*holdingStats, accountPnL float64) []HoldingAttribution {
	out := make([]HoldingAttribution, 0, len(stats))
	for _, stats := range stats {
		row := stats.HoldingAttribution
		if row.Sales > 0 {
			row.WinRate = new(float64(stats.wins) / float64(row.Sales))
		}
		if stats.sold > 0 {
			row.AvgHoldDays = new(stats.shareDays / stats.sold)
		}
		if math.Abs(accountPnL) >= 0.005 {
			row.Contribution = new((row.Realized + row.Unrealized) / accountPnL)
		}
		out = append(out, row)
	}
	slices.SortFunc(out, func(a, b HoldingAttribution) int { return strings.Compare(a.Code, b.Code) })
	return out
}
