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
	q := "SELECT b.code FROM " + sqlByCode("stock_bar", "b") + " WHERE b.d=?"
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
		q = "SELECT b.code FROM " + sqlByCode("stock_bar", "b") + " JOIN stock_daily_ext e ON e.code=b.code AND e.d=b.d WHERE b.d=?" + condition
	}
	for d > 0 {
		r, err := s.duckRead.QueryContext(ctx, q, d)
		if err != nil {
			return "", err
		}
		count := 0
		for r.Next() {
			var code string
			if err := r.Scan(&code); err != nil {
				r.Close()
				return "", err
			}
			if listed[code] {
				count++
			}
		}
		r.Close()
		if err := r.Err(); err != nil {
			return "", err
		}
		if count >= required {
			return intDate(d), nil
		}
		if on != "" {
			break
		}
		// 日线到了、估值没到时跳过还没有估值的日期，不逐天回扫整个历史。
		if condition != "" {
			var prev int
			err = s.duckRead.QueryRowContext(ctx, "SELECT COALESCE(("+sqlEdgeDay("MAX", "stock_daily_ext", "d<?"+condition)+"),0)", d).Scan(&prev)
			if err != nil {
				return "", err
			}
			d = prev
		} else if d, err = s.maxBarDay(ctx, d-1); err != nil {
			return "", err
		}
	}
	if condition != "" {
		return "", fmt.Errorf("当日估值或市值%w", ErrMarketFilling)
	}
	return "", fmt.Errorf("全市场日线%w", ErrMarketFilling)
}
