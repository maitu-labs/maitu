package store

import (
	"context"
	"math"
)

// 本地日线某一天能代表全市场的门槛。数据健康的“全市场日线”、首页的上一交易日成交额用的也是这一组（见 job.HealthStock*）。
const (
	StockUniverseMin = 4000 // A 股在市约 5000 只以上，比这个少说明还没补齐
	StockCoverageOK  = 0.95 // 覆盖率门槛
)

// fullMarketDay 返回全市场日线够数的最近一个交易日（YYYYMMDD）：有人看过一只股票的 K 线、收盘同步只做到一半，
// 都不会让“最新交易日”提前变成当天。有日线的在市股票还不到 StockUniverseMin 只（刚新装、历史没补齐）时返回 0，由调用方照旧取最大日期。
// 只读 mt.db 里每只证券的最后日期（几千行），不碰一千多万行的日线表。
func (s *Store) fullMarketDay(ctx context.Context) (int, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT last_date, COUNT(*) FROM stock_list
		WHERE kind='stock' AND delisted=0 AND last_date>0 GROUP BY last_date ORDER BY last_date DESC`)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	var days, reached []int // reached[i]：最后日期不早于 days[i] 的股票数
	total := 0
	for rows.Next() {
		var d, n int
		if err := rows.Scan(&d, &n); err != nil {
			return 0, err
		}
		total += n
		days, reached = append(days, d), append(reached, total)
	}
	if err := rows.Err(); err != nil || total < StockUniverseMin {
		return 0, err
	}
	dayFor := func(need int) int {
		i := 0
		for reached[i] < need {
			i++
		}
		return days[i]
	}
	full := dayFor(max(StockUniverseMin, int(math.Ceil(StockCoverageOK*float64(total)))))
	// 一直取不到新数据的股票（退市后还留在清单里、数据源没有）超过 5% 时，上面会停在很久以前。
	// 所以最多比“市场广度够用”的那一天早一个交易日，再早就用那一天。
	usable := dayFor(breadthNeed(total))
	if usable == full {
		return full, nil
	}
	prev, err := s.PrevTradingDay(ctx, intDate(usable))
	if err != nil {
		return 0, err
	}
	if full < dateInt(prev) {
		return usable, nil
	}
	return full, nil
}

// marketCutoff 把全市场统计的截止日收到 fullMarketDay；还没补齐时原样返回。
func (s *Store) marketCutoff(ctx context.Context, upTo int) (int, error) {
	day, err := s.fullMarketDay(ctx)
	if err != nil || day == 0 {
		return upTo, err
	}
	return min(upTo, day), nil
}

// FullMarketDay 返回全市场日线够数的最近一个交易日；本地还没补齐时为空。
func (s *Store) FullMarketDay(ctx context.Context) (string, error) {
	day, err := s.fullMarketDay(ctx)
	if err != nil || day == 0 {
		return "", err
	}
	return intDate(day), nil
}
