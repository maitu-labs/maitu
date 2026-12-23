package store

import "sort"

// ScreenerSortValue 返回选股行在排序键 key 上的取值；没有值时 ok=false。选股页与信号战绩的选股预设共用。
func ScreenerSortValue(r ScreenerRow, key string) (float64, bool) {
	switch key {
	case "compositeScore":
		if r.CompositeScore != nil {
			return *r.CompositeScore, true
		}
	case "roe":
		if r.ROE != nil {
			return *r.ROE, true
		}
	case "divYieldTtm":
		if r.DivYieldTTM != nil {
			return *r.DivYieldTTM, true
		}
	case "profitYoY":
		if r.ProfitYoY != nil {
			return *r.ProfitYoY, true
		}
	case "debtRatio":
		if r.DebtRatio != nil {
			return *r.DebtRatio, true
		}
	case "vol20":
		if r.Vol20 != nil {
			return *r.Vol20, true
		}
	case "pe":
		if r.PETTM != nil {
			return *r.PETTM, true
		}
	case "pb":
		if r.PB != nil {
			return *r.PB, true
		}
	case "pePct":
		if r.PEPct5Y != nil {
			return *r.PEPct5Y, true
		}
	case "pbPct":
		if r.PBPct5Y != nil {
			return *r.PBPct5Y, true
		}
	case "ret20":
		if r.Ret20 != nil {
			return *r.Ret20, true
		}
	case "ret60":
		if r.Ret60 != nil {
			return *r.Ret60, true
		}
	case "distMa200":
		if r.DistMA200 != nil {
			return *r.DistMA200, true
		}
	case "amount":
		if r.Amount != nil {
			return *r.Amount, true
		}
	case "industryPePct":
		if r.IndustryPEPct != nil {
			return *r.IndustryPEPct, true
		}
	case "industryPbPct":
		if r.IndustryPBPct != nil {
			return *r.IndustryPBPct, true
		}
	case "chg":
		if r.Ret1 != nil {
			return *r.Ret1, true
		}
	case "turnover":
		if r.Turnover != nil {
			return *r.Turnover, true
		}
	case "close", "price":
		v := r.EffectivePrice()
		return v, v > 0
	default: // mv
		if r.TotalMV != nil {
			return *r.TotalMV, true
		}
	}
	return 0, false
}

// SortScreenerRows 按排序键稳定排序：有值的排前面，同值与无值按代码升序。
func SortScreenerRows(rows []ScreenerRow, key string, desc bool) {
	sort.SliceStable(rows, func(i, j int) bool {
		vi, oki := ScreenerSortValue(rows[i], key)
		vj, okj := ScreenerSortValue(rows[j], key)
		if oki != okj {
			return oki // 有值的排前面
		}
		if !oki || vi == vj {
			return rows[i].Code < rows[j].Code
		}
		if desc {
			return vi > vj
		}
		return vi < vj
	})
}
