package store

import "fmt"

// Sufficiency 是统计类接口的样本标志（方案 11.4）：样本不足以得出结论时 Sufficient=false，
// Reason 用白话写缺什么（含当前与需要的数量），接口不再用全零结构冒充结论。
// Sufficient 不带 omitempty：false 必须出现在 JSON 里，前端只认显式的 sufficient:false。
type Sufficiency struct {
	Sufficient bool   `json:"sufficient"`
	Reason     string `json:"reason,omitempty"`
}

// Enough 表示样本充足。
func Enough() Sufficiency { return Sufficiency{Sufficient: true} }

// Lacking 表示样本不足，reason 为白话原因。
func Lacking(format string, args ...any) Sufficiency {
	return Sufficiency{Reason: fmt.Sprintf(format, args...)}
}

// 因子研究的最低样本：单月横截面至少 factorResearchMinStocks 只股票，且这样的月份至少 factorResearchMinMonths 个，
// 否则 Rank IC、五分位收益只是噪声（方案 2.6）。
const (
	factorResearchMinStocks = 300
	factorResearchMinMonths = 24
)

func factorResearchSufficiency(maxStocks, eligibleMonths int) Sufficiency {
	if eligibleMonths >= factorResearchMinMonths {
		return Enough()
	}
	if maxStocks == 0 {
		return Lacking("因子研究需要至少 %d 只股票 × %d 个月的复权日线，本地还没有可用的个股日线",
			factorResearchMinStocks, factorResearchMinMonths)
	}
	return Lacking("因子研究需要至少 %d 只股票 × %d 个月的复权日线，当前只有 %d 个月满足（单月最多 %d 只股票）",
		factorResearchMinStocks, factorResearchMinMonths, eligibleMonths, maxStocks)
}

// 市场广度至少要覆盖 breadthMinStocks 只、且不少于在市个股的 breadthMinCoverage，
// 否则几只自选股的涨跌会被当成“全市场赚钱效应”。
// 覆盖率要求封顶 breadthMaxNeed：stock_list 的 delisted 只随证券清单更新，退市后从清单里消失的代码
// 可能一直留着 delisted=0，分母偏大；封顶保证全量同步后的库不会被误判为样本不足。
const (
	breadthMinStocks   = 1000
	breadthMinCoverage = 0.8
	breadthMaxNeed     = 4000
)

func breadthNeed(listed int) int {
	return max(breadthMinStocks, min(breadthMaxNeed, int(float64(listed)*breadthMinCoverage+0.999)))
}

func breadthSufficiency(compared, listed int) Sufficiency {
	need := breadthNeed(listed)
	if compared >= need {
		return Enough()
	}
	if compared == 0 {
		return Lacking("本地还没有全市场个股日线（至少需要 %d 只）", need)
	}
	if listed > 0 {
		return Lacking("全市场个股日线只覆盖 %d 只（在市 %d 只，至少需要 %d 只）", compared, listed, need)
	}
	return Lacking("全市场个股日线只覆盖 %d 只（至少需要 %d 只）", compared, need)
}

// 行业与主题 ETF 温度榜至少要 sectorETFMinRows 只 ETF 有 20 日以上的日线，否则排不出冷热。
const sectorETFMinRows = 5

// SectorETFSufficiency 判断行业 ETF 温度榜的样本是否足够。
func SectorETFSufficiency(items []SectorETFRow) Sufficiency {
	n := 0
	for _, item := range items {
		if item.Ret20D != nil {
			n++
		}
	}
	if n >= sectorETFMinRows {
		return Enough()
	}
	return Lacking("只有 %d 只行业 / 主题 ETF 有 20 个交易日以上的日线（至少需要 %d 只）", n, sectorETFMinRows)
}
