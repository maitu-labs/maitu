package store

import (
	"context"
	"errors"
	"math"
	"slices"
	"sort"
	"strings"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/screen"
)

// 选股器筛选的唯一实现：选股页（/api/screener）与多因子回测的逐期股票池过滤共用。

// BoardNotFoundError 表示筛选条件中的行业 / 板块在本地板块表中不存在。
type BoardNotFoundError struct{ Key string }

func (e *BoardNotFoundError) Error() string {
	return "未找到板块：" + e.Key + "（先在数据页同步通达信板块）"
}

// ScreenerIndustryStat 是一只股票的主行业与行业内估值分位（0–100）。
type ScreenerIndustryStat struct {
	Board        Board
	PEPct, PBPct *float64
}

// minIndustrySample 是计算行业内分位所需的最少有效样本数。
const minIndustrySample = 5

// ScreenerIndustryStats 在全市场（仅股票、PE/PB > 0 为有效样本）上按主行业计算 PE、PB 分位，必须在任何筛选之前调用。
// 分位为中位秩：(比它低的数量 + (相同数量 − 1) / 2) / (样本数 − 1) × 100，越低越便宜；样本 <5 时为 nil。
func ScreenerIndustryStats(rows []ScreenerRow, primary map[string]Board) map[string]ScreenerIndustryStat {
	out := map[string]ScreenerIndustryStat{}
	type sample struct {
		code  string
		value float64
	}
	pe, pb := map[string][]sample{}, map[string][]sample{}
	for _, r := range rows {
		if r.Kind != "stock" {
			continue
		}
		b, ok := primary[r.Code]
		if !ok {
			continue
		}
		out[r.Code] = ScreenerIndustryStat{Board: b}
		if r.PETTM != nil && *r.PETTM > 0 {
			pe[b.Code] = append(pe[b.Code], sample{r.Code, *r.PETTM})
		}
		if r.PB != nil && *r.PB > 0 {
			pb[b.Code] = append(pb[b.Code], sample{r.Code, *r.PB})
		}
	}
	rank := func(groups map[string][]sample, set func(st *ScreenerIndustryStat, v float64)) {
		for _, list := range groups {
			if len(list) < minIndustrySample {
				continue
			}
			values := make([]float64, len(list))
			for i, s := range list {
				values[i] = s.value
			}
			sort.Float64s(values)
			n := float64(len(values) - 1)
			for _, s := range list {
				lo, _ := slices.BinarySearch(values, s.value)
				hi := lo
				for hi < len(values) && values[hi] == s.value {
					hi++
				}
				pct := (float64(lo) + float64(hi-lo-1)/2) / n * 100
				st := out[s.code]
				set(&st, math.Round(pct*100)/100)
				out[s.code] = st
			}
		}
	}
	rank(pe, func(st *ScreenerIndustryStat, v float64) { st.PEPct = &v })
	rank(pb, func(st *ScreenerIndustryStat, v float64) { st.PBPct = &v })
	return out
}

// ScreenerMatcher 是解析好的筛选条件：行业 / 板块已解析成板块与成分，自选已展开成集合。
type ScreenerMatcher struct {
	f            screen.Filter
	kind         string
	keyword      string
	Industry     *Board  // 行业条件解析出的板块（未设置为 nil）
	Board        *Board  // 板块条件解析出的板块（未设置为 nil）
	Excluded     []Board // 要去掉的行业 / 概念
	boardMembers map[string]bool
	// 二级行业按主行业判断（与“只要某行业”同一口径），其余按成分判断。
	excludedIndustry, excludedStock map[string]bool
	watched                         map[string]bool
	prefixes                        []string
	markets                         []string
}

var ErrValuationPercentilesPending = errors.New("个股估值历史重算中，暂不能按五年 PE 或 PB 分位筛选")

// NewScreenerMatcher 解析筛选条件；watched 为自选集合（键为 kind:code），nil 表示没有自选。
// 行业 / 板块不存在时返回 *BoardNotFoundError。
func (s *Store) NewScreenerMatcher(ctx context.Context, f screen.Filter, watched map[string]bool) (*ScreenerMatcher, error) {
	if f.UsesValuationPercentiles() {
		if pending, err := s.ValuationHistoryPending(ctx); err != nil {
			return nil, err
		} else if pending {
			return nil, ErrValuationPercentilesPending
		}
	}
	m := &ScreenerMatcher{f: f, kind: f.Kind, keyword: strings.ToLower(strings.TrimSpace(f.Q)), watched: watched,
		prefixes: screen.SplitList(f.Prefix), markets: screen.SplitList(f.Market)}
	if m.kind == "" {
		m.kind = "stock"
	}
	for _, c := range []struct {
		key, kind string
		dst       **Board
	}{{strings.TrimSpace(f.Industry), BoardIndustry, &m.Industry}, {strings.TrimSpace(f.Board), "", &m.Board}} {
		if c.key == "" {
			continue
		}
		b, ok, err := s.FindBoard(ctx, c.key, c.kind)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, &BoardNotFoundError{Key: c.key}
		}
		*c.dst = &b
	}
	if m.Board != nil {
		members, err := s.BoardMembers(ctx, m.Board.Code)
		if err != nil {
			return nil, err
		}
		m.boardMembers = make(map[string]bool, len(members))
		for _, c := range members {
			m.boardMembers[c] = true
		}
	}
	excluded, err := s.ExcludeBoards(ctx, screen.SplitList(f.Exclude))
	if err != nil {
		return nil, err
	}
	m.Excluded, m.excludedIndustry, m.excludedStock = excluded, map[string]bool{}, map[string]bool{}
	for _, b := range excluded {
		if b.Kind == BoardIndustry {
			m.excludedIndustry[b.Code] = true
			continue
		}
		members, err := s.BoardMembers(ctx, b.Code)
		if err != nil {
			return nil, err
		}
		for _, c := range members {
			m.excludedStock[c] = true
		}
	}
	return m, nil
}

// Apply 先在全部 rows 上计算行业内估值分位，再富集自选标记与行业信息并返回通过筛选的行（不修改入参）。
// primary 为「个股 → 通达信主行业」，可为 nil（不富集行业，行业类条件全部不通过）。
func (m *ScreenerMatcher) Apply(rows []ScreenerRow, primary map[string]Board) ([]ScreenerRow, map[string]ScreenerIndustryStat) {
	stats := ScreenerIndustryStats(rows, primary)
	matched := make([]ScreenerRow, 0, 256)
	for _, row := range rows {
		row.Watched = m.watched[row.Kind+":"+row.Code]
		if st, ok := stats[row.Code]; ok && row.Kind == "stock" {
			row.Industry, row.IndustryCode, row.IndustryPEPct, row.IndustryPBPct = st.Board.Name, st.Board.Code, st.PEPct, st.PBPct
		}
		if m.Match(row) {
			matched = append(matched, row)
		}
	}
	return matched, stats
}

// Match 判断一行（已富集自选与行业信息）是否通过全部条件；缺失数据的行不通过设置了该项的条件。
func (m *ScreenerMatcher) Match(row ScreenerRow) bool {
	f := &m.f
	if f.Watched && !row.Watched {
		return false
	}
	if m.Industry != nil && (row.Kind != "stock" || row.IndustryCode != m.Industry.Code) {
		return false
	}
	if m.boardMembers != nil && (row.Kind != "stock" || !m.boardMembers[row.Code]) {
		return false
	}
	if row.Kind == "stock" && (m.excludedStock[row.Code] || row.IndustryCode != "" && m.excludedIndustry[row.IndustryCode]) {
		return false
	}
	if f.IndustryPEPctMax != nil && (row.IndustryPEPct == nil || *row.IndustryPEPct > *f.IndustryPEPctMax) {
		return false
	}
	if m.kind != "all" && row.Kind != m.kind {
		return false
	}
	if m.keyword != "" && !strings.Contains(strings.ToLower(row.Code), m.keyword) && !strings.Contains(strings.ToLower(row.Name), m.keyword) {
		return false
	}
	if len(m.prefixes) > 0 && !slices.ContainsFunc(m.prefixes, func(p string) bool { return strings.HasPrefix(row.Code, p) }) {
		return false
	}
	if len(m.markets) > 0 && (row.Kind != "stock" || !slices.Contains(m.markets, ds.ListingBoard(row.Code))) {
		return false
	}
	pct := func(p *float64) *float64 { // 涨跌为小数，条件为百分数；取整避免 0.07×100 这类误差漏掉端点
		if p == nil {
			return nil
		}
		return new(round4(*p * 100))
	}
	var price *float64
	if v := row.EffectivePrice(); v > 0 {
		price = new(round4(v))
	}
	for _, c := range []struct {
		value, limit *float64
		upper        bool
	}{
		{row.PETTM, f.PEMin, false}, {row.PETTM, f.PEMax, true},
		{row.PB, f.PBMin, false}, {row.PB, f.PBMax, true},
		{row.PEPct5Y, f.PEPctMax, true}, {row.PBPct5Y, f.PBPctMax, true},
		{row.TotalMV, f.MVMin, false}, {row.TotalMV, f.MVMax, true},
		{row.Amount, f.AmtMin, false}, {row.Amount, f.AmtMax, true},
		{price, f.PriceMin, false}, {price, f.PriceMax, true},
		{pct(row.Ret1), f.ChgMin, false}, {pct(row.Ret1), f.ChgMax, true},
		{row.Turnover, f.TurnoverMin, false}, {row.Turnover, f.TurnoverMax, true},
		{pct(row.Ret20), f.Ret20Min, false}, {pct(row.Ret20), f.Ret20Max, true},
		{row.ROE, f.ROEMin, false}, {row.DivYieldTTM, f.DivYieldMin, false}, {row.ProfitYoY, f.ProfitYoYMin, false},
		{row.DebtRatio, f.DebtRatioMax, true}, {row.Vol20, f.Vol20Max, true},
	} {
		if c.limit == nil {
			continue
		}
		if c.value == nil || (c.upper && *c.value > *c.limit) || (!c.upper && *c.value < *c.limit) {
			return false
		}
	}
	if f.AboveMA200 == "1" && (row.AboveMA200 == nil || !*row.AboveMA200) {
		return false
	}
	if f.AboveMA200 == "0" && (row.AboveMA200 == nil || *row.AboveMA200) {
		return false
	}
	return true
}
