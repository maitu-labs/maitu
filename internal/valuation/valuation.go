// Package valuation 按点时口径（不用未来数据）计算个股每日估值：总市值、流通市值、PE(TTM)、PB。
// 口径见 docs/valuation.md：
//
//   - 总市值 = 当日不复权收盘价 × 当日总股本；流通市值 = 收盘价 × 当日流通股本。股本取日期不晚于当日的最近一条
//     股本记录；送转 / 配股除权日起按比例放大，直到下一条股本记录（新股登记一般晚一天上市，避免除权当天市值“腰斩”）。
//     没有股本记录时退回最近一期已公告财报的期末总股本（流通市值为空）。
//   - 财报自公告日的下一天起可用（公告日当天收盘时还不算已知）；公告日缺失或早于报告期末时按法定披露截止日
//     （一季报 4-30、半年报 8-31、三季报 10-31、年报次年 4-30）处理。
//   - PE(TTM) = 总市值 ÷ 最近四个季度归母净利润。四季度合计 = 最新累计值 + 上年年报 − 上年同期累计值（最新为年报时即年报）；
//     上年数据当日还不可用时退回更早一期能算出 TTM 的报告（不早于最新报告期一年）。TTM ≤ 0（亏损）时 PE 为空，不填 0。
//   - PB = 总市值 ÷ 最近一期已公告财报的归母净资产；净资产 ≤ 0 时为空。
package valuation

import (
	"sort"
	"time"

	ds "market-thermometer/internal/datasource"
)

// Bar 是一根不复权日线（d 为 YYYYMMDD 整数）。
type Bar struct {
	D     int
	Close float64
}

// Row 是一天的估值；字段为空表示算不出来（不是 0）。
type Row struct {
	D       int
	TotalMV *float64 // 元
	FloatMV *float64 // 元
	PETTM   *float64
	PB      *float64
	Loss    bool // 最近四个季度归母净利润 ≤ 0（PE 因亏损为空）
}

type report struct {
	period    int // YYYYMMDD
	effective int // 自该日（不含）之后可用
	np, eq    float64
	hasNP     bool
	shares    float64
}

type shareRec struct {
	d            int
	total, float float64
	bonus        float64
}

// Compute 计算 bars（按日期升序）每一天的估值。shares、reports 不要求排序。
func Compute(bars []Bar, shares []ds.ShareChange, reports []ds.FinReport) []Row {
	reps := prepareReports(reports)
	capital := shareCursor{recs: prepareShares(shares)}
	out := make([]Row, 0, len(bars))
	byPeriod := map[int]report{}
	var avail []report // 已可用的报告，按报告期升序
	ri := 0
	// reps 按 effective 升序，逐日推进
	for _, b := range bars {
		total, float := capital.at(b.D)
		changed := false
		for ri < len(reps) && reps[ri].effective < b.D {
			byPeriod[reps[ri].period] = reps[ri]
			ri++
			changed = true
		}
		if changed {
			avail = avail[:0]
			for _, r := range byPeriod {
				avail = append(avail, r)
			}
			sort.Slice(avail, func(i, j int) bool { return avail[i].period < avail[j].period })
		}
		row := Row{D: b.D}
		mvShares := total
		if mvShares <= 0 && len(avail) > 0 {
			mvShares = avail[len(avail)-1].shares
		}
		if b.Close > 0 && mvShares > 0 {
			row.TotalMV = ptr(b.Close * mvShares)
			if total > 0 && float > 0 {
				row.FloatMV = ptr(b.Close * float)
			}
		}
		if row.TotalMV != nil && len(avail) > 0 {
			mv := *row.TotalMV
			if eq := latestEquity(avail); eq > 0 {
				row.PB = ptr(mv / eq)
			}
			if ttm, ok := ttmProfit(avail, byPeriod); ok {
				if ttm > 0 {
					row.PETTM = ptr(mv / ttm)
				} else {
					row.Loss = true
				}
			}
		}
		out = append(out, row)
	}
	return out
}

type shareCursor struct {
	recs         []shareRec
	i            int
	total, float float64
}

func (s *shareCursor) at(day int) (float64, float64) {
	for s.i < len(s.recs) && s.recs[s.i].d <= day {
		r := s.recs[s.i]
		if r.bonus == 0 {
			s.total, s.float = r.total, r.float
		} else if !alreadyApplied(s.recs, s.i) {
			s.total *= 1 + r.bonus
			s.float *= 1 + r.bonus
		}
		s.i++
	}
	return s.total, s.float
}

// SharesFromBase 与日线估值共用送转与登记日去重规则。基数日收盘后只应用后续事件。
func SharesFromBase(changes []ds.ShareChange, base, day int, total, float float64) (float64, float64) {
	c := shareCursor{recs: prepareShares(changes)}
	c.at(base)
	if total > 0 {
		c.total, c.float = total, float
	}
	return c.at(day)
}

func ptr(v float64) *float64 { return &v }

// alreadyApplied：送转除权日之前不久（15 天内）已有一条股本记录体现了这次扩股（登记早于除权日），不再重复放大。
func alreadyApplied(recs []shareRec, i int) bool {
	ex := recs[i]
	exT := intTime(ex.d)
	for j := i - 1; j >= 0; j-- {
		r := recs[j]
		if r.bonus > 0 {
			continue
		}
		if exT.Sub(intTime(r.d)) > 15*24*time.Hour {
			return false
		}
		// 找到这条记录之前的股本，看它是否就是这次扩股
		for k := j - 1; k >= 0; k-- {
			if recs[k].bonus == 0 && recs[k].total > 0 {
				ratio := r.total / recs[k].total
				want := 1 + ex.bonus
				return ratio > want*0.98 && ratio < want*1.02
			}
		}
		return false
	}
	return false
}

func prepareShares(in []ds.ShareChange) []shareRec {
	out := make([]shareRec, 0, len(in))
	for _, c := range in {
		d := dateInt(c.Date)
		if d == 0 {
			continue
		}
		switch {
		case c.Bonus > 0:
			out = append(out, shareRec{d: d, bonus: c.Bonus})
		case c.Total > 0:
			out = append(out, shareRec{d: d, total: c.Total, float: c.Float})
		}
	}
	// 同一天：送转事件在前，股本记录在后（股本记录是变动后的绝对值）
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].d != out[j].d {
			return out[i].d < out[j].d
		}
		return out[i].bonus > 0 && out[j].bonus == 0
	})
	return out
}

func prepareReports(in []ds.FinReport) []report {
	out := make([]report, 0, len(in))
	for _, r := range in {
		p := dateInt(r.Period)
		if p == 0 {
			continue
		}
		rep := report{period: p, effective: EffectiveDate(r.Period, r.Published)}
		if r.KnownOn > 0 {
			rep.effective = r.KnownOn
		}
		if r.NetProfitParent != nil {
			rep.np, rep.hasNP = *r.NetProfitParent, true
		}
		if r.EquityParent != nil {
			rep.eq = *r.EquityParent
		}
		if r.TotalShares != nil {
			rep.shares = *r.TotalShares
		}
		out = append(out, rep)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].effective != out[j].effective {
			return out[i].effective < out[j].effective
		}
		return out[i].period < out[j].period
	})
	return out
}

// EffectiveDate 返回财报可用的起点（YYYYMMDD，当天不可用、次日起可用）：公告日；
// 公告日缺失、早于报告期末或晚于报告期末两年（数据异常）时用法定披露截止日。
func EffectiveDate(period, published string) int {
	p, err := time.Parse(time.DateOnly, period)
	if err != nil {
		return 0
	}
	if pub, err := time.Parse(time.DateOnly, published); err == nil && !pub.Before(p) && pub.Before(p.AddDate(2, 0, 0)) {
		return timeInt(pub)
	}
	var deadline time.Time
	switch p.Month() {
	case time.March:
		deadline = time.Date(p.Year(), time.April, 30, 0, 0, 0, 0, time.UTC)
	case time.June:
		deadline = time.Date(p.Year(), time.August, 31, 0, 0, 0, 0, time.UTC)
	case time.September:
		deadline = time.Date(p.Year(), time.October, 31, 0, 0, 0, 0, time.UTC)
	default:
		deadline = time.Date(p.Year()+1, time.April, 30, 0, 0, 0, 0, time.UTC)
	}
	return timeInt(deadline)
}

// latestEquity：最近一期（报告期最新）有净资产的报告。
func latestEquity(avail []report) float64 {
	for i := len(avail) - 1; i >= 0; i-- {
		if avail[i].eq != 0 {
			return avail[i].eq
		}
	}
	return 0
}

// ttmProfit：从最新报告期往前找第一期能算出四季度合计的报告，最多回看一年。
func ttmProfit(avail []report, byPeriod map[int]report) (float64, bool) {
	latest := avail[len(avail)-1].period
	for i := len(avail) - 1; i >= 0; i-- {
		r := avail[i]
		if r.period < latest-10000 {
			break
		}
		if !r.hasNP {
			continue
		}
		year, md := r.period/10000, r.period%10000
		if md == 1231 {
			return r.np, true
		}
		prevAnnual, ok1 := byPeriod[(year-1)*10000+1231]
		prevSame, ok2 := byPeriod[(year-1)*10000+md]
		if ok1 && ok2 && prevAnnual.hasNP && prevSame.hasNP {
			return r.np + prevAnnual.np - prevSame.np, true
		}
	}
	return 0, false
}

func dateInt(s string) int {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		return 0
	}
	return timeInt(t)
}

func timeInt(t time.Time) int { return t.Year()*10000 + int(t.Month())*100 + t.Day() }

func intTime(d int) time.Time {
	return time.Date(d/10000, time.Month(d/100%100), d%100, 0, 0, 0, 0, time.UTC)
}
