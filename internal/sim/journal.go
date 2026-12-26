package sim

import (
	"math"
	"slices"
	"strings"
)

type JournalGroup struct {
	Label   string   `json:"label"`
	Fills   int      `json:"fills"`
	Sales   int      `json:"sales"`
	PnL     float64  `json:"pnl"`
	AvgPnL  *float64 `json:"avgPnl"`
	WinRate *float64 `json:"winRate"`
	wins    int
}

type JournalStats struct {
	Tags   []JournalGroup        `json:"tags"`
	Holds  []JournalGroup        `json:"holds"`
	Months []JournalGroup        `json:"months"`
	Sales  map[int64]JournalSale `json:"sales,omitempty"`
}

type JournalSale struct {
	PnL      float64      `json:"pnl"`
	HoldDays float64      `json:"holdDays"`
	Move     *JournalMove `json:"move,omitempty"`
}

// JournalMove 只比较卖出日与之后第五个市场交易日的收盘，不参与账户回放。
type JournalMove struct {
	Days  int      `json:"days"`
	To    string   `json:"to,omitempty"`
	Stock *float64 `json:"stock,omitempty"`
	Bench *float64 `json:"bench,omitempty"`
	Note  string   `json:"note,omitempty"`
}

type journalAccumulator struct {
	tags, months map[string]*JournalGroup
	holds        []JournalGroup
	sales        map[int64]JournalSale
}

// TradeJournal replays settled fills only, using the same fees and cost basis as the account.
func TradeJournal(in Input) JournalStats {
	in.Orders = slices.DeleteFunc(slices.Clone(in.Orders), func(o Order) bool { return o.Status != StatusFilled })
	journal := journalAccumulator{
		sales: map[int64]JournalSale{},
		tags:  map[string]*JournalGroup{}, months: map[string]*JournalGroup{},
		holds: []JournalGroup{{Label: "1–5 日"}, {Label: "6–20 日"}, {Label: "21–60 日"}, {Label: ">60 日"}},
	}
	replay(in, &journal)
	return JournalStats{Tags: journalGroups(journal.tags), Holds: journal.holds, Months: journalGroups(journal.months), Sales: journal.sales}
}

func (j *journalAccumulator) record(o *Order, sale bool, holdDays, pnl float64) {
	for tag := range strings.SplitSeq(o.ReviewTags, ",") {
		if tag != "" {
			journalGroup(j.tags, tag).add(sale, pnl)
		}
	}
	if !sale {
		return
	}
	j.sales[o.ID] = JournalSale{PnL: pnl, HoldDays: holdDays}
	// 成交日是 YYYY-MM-DD，按成交自然月确认已实现盈亏。
	if len(o.FillDate) >= len("2006-01") {
		month := o.FillDate[:len("2006-01")]
		journalGroup(j.months, month).add(true, pnl)
	}
	// 加权持有交易日按最近整数分桶，卖出样本的最小桶从 1 日起。
	days := math.Round(holdDays)
	switch {
	case days <= 5:
		j.holds[0].add(true, pnl)
	case days <= 20:
		j.holds[1].add(true, pnl)
	case days <= 60:
		j.holds[2].add(true, pnl)
	default:
		j.holds[3].add(true, pnl)
	}
}

func (g *JournalGroup) add(sale bool, pnl float64) {
	g.Fills++
	if sale {
		g.Sales++
		g.PnL += pnl
		if pnl > 0 {
			g.wins++
		}
		g.AvgPnL = new(g.PnL / float64(g.Sales))
		g.WinRate = new(float64(g.wins) / float64(g.Sales))
	}
}

func journalGroup(groups map[string]*JournalGroup, label string) *JournalGroup {
	if groups[label] == nil {
		groups[label] = &JournalGroup{Label: label}
	}
	return groups[label]
}

func journalGroups(groups map[string]*JournalGroup) []JournalGroup {
	rows := make([]JournalGroup, 0, len(groups))
	for _, row := range groups {
		rows = append(rows, *row)
	}
	slices.SortFunc(rows, func(a, b JournalGroup) int { return strings.Compare(a.Label, b.Label) })
	return rows
}
