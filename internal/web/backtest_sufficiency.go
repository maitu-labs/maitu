package web

import (
	"market-thermometer/internal/backtest"
	"market-thermometer/internal/store"
)

// seriesSufficiency 是自定义、轮动、母组合回测共用的样本判定（方案 11.4）：
// 少于 backtestMinDays 个交易日时，年化收益、回撤与夏普只是噪声。subject 是“标的”“组合”等白话主语。
func seriesSufficiency(days int, subject string) store.Sufficiency {
	switch {
	case days >= backtestMinDays:
		return store.Enough()
	case days == 0:
		return store.Lacking("所选区间里%s没有可用的日线，请先同步相关标的的历史行情", subject)
	default:
		return store.Lacking("所选区间里%s只有 %d 个交易日的日线，至少需要 %d 个（约 1 年）才能得出可靠的收益与回撤统计", subject, days, backtestMinDays)
	}
}

// multiFactorSufficiency 判断多因子回测是否有足够的有效调仓期。候选股太少（通常是全市场日线还没回填）时，
// 净值几乎是一条直线，收益与回撤都是 0，不能当结论。
func multiFactorSufficiency(res backtest.MultiFactorResult) store.Sufficiency {
	eligible, largest := backtest.EligiblePeriods(res)
	if reason := backtest.MultiFactorSampleReason(res.Spec.TopN, eligible, largest, len(res.Dates)); reason != "" {
		return store.Lacking("%s", reason)
	}
	return store.Enough()
}
