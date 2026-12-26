package job

import (
	"context"
	"errors"
	"fmt"

	"market-thermometer/internal/store"
)

// ErrMarketFilling 表示正式股票池还在回填，后台任务先不写成绩，等下一轮再算。
var ErrMarketFilling = errors.New("全市场日线或估值还没同步完")

// FormalMarketDay 是留档、回测、调仓共用的正式截面截止日。新装时预备名单不能代表正式库，
// FullMarketDay 只在已有日线的股票中选日期，所以还要把清单里一根都没取到的股票算进覆盖率。
// 没有全市场清单、也没在初始化的小样本库返回空日期，仍可按导入数据研究，不作全市场留档。
func FormalMarketDay(ctx context.Context, st *store.Store) (string, error) {
	c, err := st.FreshStockCoverage(ctx, "")
	if err != nil {
		return "", err
	}
	if c.Total >= store.StockUniverseMin && (c.Covered < store.StockUniverseMin || float64(c.Covered) < store.StockCoverageOK*float64(c.Total)) {
		return "", fmt.Errorf("%w（沪深在市股票 %d / %d 只有日线）", ErrMarketFilling, c.Covered, c.Total)
	}
	var init InitStatus
	if _, err := st.LoadJSON(ctx, SettingInitState, &init); err != nil {
		return "", err
	}
	if init.State == InitRunning || init.State == InitPaused {
		for _, p := range init.Phases {
			if (p.Key == "stocks" || p.Key == "valuation") && (p.State == PhasePending || p.State == PhaseRunning || p.State == PhasePartial) {
				return "", ErrMarketFilling
			}
		}
	}
	if c.Total < store.StockUniverseMin {
		return "", nil
	}
	return c.Latest, nil
}
