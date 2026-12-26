package store

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"
)

// MarketNeeds 只列当天必须到齐的字段。财报、分红按公告日使用，不要求每天更新。
type MarketNeeds struct {
	MV, Valuation, PB bool
	Research          bool // 允许仅导入了小样本的库做研究
}

var ErrMarketFilling = errors.New("还没同步完")

// FormalMarketDay 给出这套条件能用的最近一天。on 非空表示当日留档或调仓，不能退到昨天。
func (s *Store) FormalMarketDay(ctx context.Context, needs MarketNeeds, on string) (string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT code, COALESCE(last_date,0) FROM stock_list
		WHERE kind='stock' AND delisted=0`+notBeijingSQL+` ORDER BY last_date DESC`)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	listed := make(map[string]bool)
	var dates []int
	for rows.Next() {
		var code string
		var d int
		if err := rows.Scan(&code, &d); err != nil {
			return "", err
		}
		listed[code] = true
		if d > 0 {
			dates = append(dates, d)
		}
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	if len(listed) < StockUniverseMin && needs.Research {
		return "", nil
	}
	if len(listed) < StockUniverseMin || len(dates) < breadthMinStocks {
		return "", fmt.Errorf("全市场日线%w", ErrMarketFilling)
	}
	// 与 fullMarketDay 同样剔除长期停牌。清单上从未取到日线的股票仍然算在分母里。
	anchor, _ := time.Parse(time.DateOnly, intDate(dates[breadthNeed(len(dates))-1]))
	total := len(listed)
	for _, d := range dates {
		if staleDays(anchor, d) > screenerMaxStaleDays {
			total--
		}
	}
	required := int(math.Ceil(StockCoverageOK * float64(total)))
	if total < StockUniverseMin || len(dates) < required {
		return "", fmt.Errorf("全市场日线%w（有日线 %d / %d 只）", ErrMarketFilling, len(dates), total)
	}
	// 这里只求可能的上界，不能把昨天有日线、今天有估值的两只股票凑成一只。
	d := dates[required-1]
	if on != "" && d < dateInt(on) {
		return "", fmt.Errorf("%s 的全市场日线%w（完整的到 %s），同步做完后再试", on, ErrMarketFilling, intDate(d))
	}
	if on != "" {
		d = dateInt(on)
	}
	from := sqlByCode("stock_bar", "b")
	condition := ""
	if needs.MV {
		condition += " AND total_mv IS NOT NULL"
	}
	if needs.PB {
		condition += " AND pb IS NOT NULL"
	} else if needs.Valuation {
		// 亏损股没有 PE 属正常情况；同日 PB 证明估值已经写过。
		condition += " AND (pe_ttm IS NOT NULL OR pb IS NOT NULL)"
	}
	if condition != "" {
		from += " JOIN stock_daily_ext e ON e.code=b.code AND e.d=b.d"
	}
	// 先只查候选日。留档、调仓和预备页面指定了当天，绝不为它们扫描历史。
	query := "SELECT b.code,b.d FROM " + from + " WHERE b.d BETWEEN ? AND ?" + condition
	latest := func(lo, hi int) (int, error) {
		r, err := s.duckRead.QueryContext(ctx, query, lo, hi)
		if err != nil {
			return 0, err
		}
		defer r.Close()
		counts := map[int]int{}
		best := 0
		for r.Next() {
			var code string
			var day int
			if err := r.Scan(&code, &day); err != nil {
				return 0, err
			}
			if listed[code] {
				counts[day]++
				if counts[day] >= required {
					best = max(day, best)
				}
			}
		}
		return best, r.Err()
	}
	missing := fmt.Errorf("全市场日线%w", ErrMarketFilling)
	if condition != "" {
		missing = fmt.Errorf("当日估值或市值%w", ErrMarketFilling)
	}
	if found, err := latest(d, d); err != nil {
		return "", err
	} else if found != 0 {
		return intDate(found), nil
	}
	if on != "" {
		return "", missing
	}
	// 回测最多核对最近 30 个交易日。十年估值只写到几只时，先按不同股票数排除，
	// 其余情况只批量读一次这个区间，不按历史日期逐日查询。
	day, _ := time.Parse(time.DateOnly, intDate(d))
	cal, err := s.TradingCalendar(ctx, day.AddDate(0, 0, -90).Format(time.DateOnly), intDate(d))
	if err != nil {
		return "", err
	}
	lo := intDate(d)
	for range 29 {
		lo = cal.Previous(lo)
	}
	start := dateInt(lo)
	if start == 0 {
		return "", missing
	}
	if condition != "" {
		var stocks int
		err := s.duckRead.QueryRowContext(ctx, "SELECT COUNT(DISTINCT e.code) FROM "+sqlByCode("stock_daily_ext", "e")+" WHERE e.d BETWEEN ? AND ?"+condition, start, d-1).Scan(&stocks)
		if err != nil {
			return "", err
		}
		if stocks < required {
			return "", missing
		}
	}
	prev, err := latest(start, d-1)
	if err != nil {
		return "", err
	}
	if prev == 0 {
		return "", missing
	}
	return intDate(prev), nil
}
