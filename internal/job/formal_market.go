package job

import (
	"context"

	"market-thermometer/internal/backtest"
	"market-thermometer/internal/screen"
	"market-thermometer/internal/store"
)

// MarketNeeds 按实际筛选和排序决定是否核对同日估值。财报、分红不需要日更。
func MarketNeeds(spec backtest.MultiFactorSpec) store.MarketNeeds {
	var f screen.Filter
	if spec.Screen != nil {
		f = *spec.Screen
	}
	var sort string
	if p, ok := screen.FindPreset(spec.PresetID); ok {
		f = p.Filter()
		sort, _ = p.Sort()
	}
	return store.MarketNeeds{
		MV:        f.MVMin != nil || f.MVMax != nil || sort == "mv",
		Valuation: spec.Weights["value"] > 0 || f.PEMin != nil || f.PEMax != nil || f.PEPctMax != nil || f.IndustryPEPctMax != nil || sort == "pe" || sort == "pePct",
		PB:        spec.Weights["pb"] > 0 || f.PBMin != nil || f.PBMax != nil || f.PBPctMax != nil || sort == "pb" || sort == "pbPct",
	}
}

// BacktestMarketDay 只给研究回测保留自行导入小样本的用法，初始化中的小清单不能当成导入。
func BacktestMarketDay(ctx context.Context, st *store.Store, spec backtest.MultiFactorSpec) (string, error) {
	needs := MarketNeeds(spec)
	needs.Research = !InitInProgress(ctx, st)
	return st.FormalMarketDay(ctx, needs, "")
}
