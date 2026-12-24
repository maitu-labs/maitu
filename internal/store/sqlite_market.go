package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"math"
	"slices"
	"strconv"
	"time"
)

// 各条全市场查询的逐只取数实现（只给 SQLite 用，见 sqlite_scan.go）。每个函数对应的原 SQL 在调用处，DuckDB 版仍用它；
// 两边结果相同由 sqlite_market_test.go 用同一组数据核对。

// maxDay 返回 stock_bar 里不晚于 upTo 的最大交易日；没有时为 0。
func (c *sqliteScan) maxDay(ctx context.Context, upTo int) (int, error) {
	codes, err := c.codes(ctx, "stock_bar")
	if err != nil || len(codes) == 0 {
		return 0, err
	}
	list, err := json.Marshal(codes)
	if err != nil {
		return 0, err
	}
	var d sql.NullInt64
	err = c.db.QueryRowContext(ctx, `SELECT MAX((SELECT MAX(d) FROM stock_bar WHERE code=c.value AND d<=?)) FROM json_each(?) c`, upTo, string(list)).Scan(&d)
	return int(d.Int64), err
}

// monthEnds 返回 codes 在 [from, to] 内每个月最后一个有有效收盘价的交易日（键为 YYYYMM）：逐只逐月用索引定位，不扫整张表。
func (c *sqliteScan) monthEnds(ctx context.Context, codes []string, from, to int) (map[int]int, error) {
	var months [][2]int
	for ym := from / 100; ym <= to/100; ym++ {
		if ym%100 == 13 {
			ym += 88 // 202613 → 202701
		}
		months = append(months, [2]int{max(from, ym*100), min(to, ym*100+99)})
	}
	perCode := make([][]int, len(codes))
	err := c.each(ctx, codes, func(ctx context.Context, tx *sql.Tx) (func(int, string) error, error) {
		st, err := prepareAll(ctx, tx, `SELECT d FROM stock_bar WHERE code=? AND d BETWEEN ? AND ? AND close>0 AND `+sqliteFinite("close")+` ORDER BY d DESC LIMIT 1`)
		if err != nil {
			return nil, err
		}
		return func(i int, code string) error {
			// 从最近的月份往前找：找到 d 就跳到它所在的月，中间没有数据的月份不用逐个查。
			hi := to
			for m := len(months) - 1; m >= 0; m-- {
				if months[m][0] > hi {
					continue
				}
				var d int
				err := st[0].QueryRowContext(ctx, code, from, min(hi, months[m][1])).Scan(&d)
				if err == sql.ErrNoRows {
					return nil
				}
				if err != nil {
					return err
				}
				perCode[i] = append(perCode[i], d)
				hi = d/100*100 - 1
			}
			return nil
		}, nil
	})
	if err != nil {
		return nil, err
	}
	best := map[int]int{}
	for _, days := range perCode {
		for _, d := range days {
			best[d/100] = max(best[d/100], d)
		}
	}
	return best, nil
}

// daysAfter 返回 after 之后全市场出现过的前 limit 个交易日。每只证券自己的前 limit 天一定包含它参与的那些日子，合起来去重即可。
func (c *sqliteScan) daysAfter(ctx context.Context, after, limit int) ([]int, error) {
	codes, err := c.codes(ctx, "stock_bar")
	if err != nil {
		return nil, err
	}
	perCode := make([][]int, len(codes))
	err = c.each(ctx, codes, func(ctx context.Context, tx *sql.Tx) (func(int, string) error, error) {
		st, err := prepareAll(ctx, tx, `SELECT d FROM stock_bar WHERE code=? AND d>? ORDER BY d LIMIT ?`)
		if err != nil {
			return nil, err
		}
		return func(i int, code string) error {
			return queryEach(ctx, st[0], func(r *sql.Rows) error {
				var d int
				if err := r.Scan(&d); err != nil {
					return err
				}
				perCode[i] = append(perCode[i], d)
				return nil
			}, code, after, limit)
		}, nil
	})
	if err != nil {
		return nil, err
	}
	seen := map[int]bool{}
	for _, days := range perCode {
		for _, d := range days {
			seen[d] = true
		}
	}
	out := make([]int, 0, len(seen))
	for d := range seen {
		out = append(out, d)
	}
	slices.Sort(out)
	return out[:min(limit, len(out))], nil
}

// recentBars 取每只证券 [from, to] 内最近 limit 根日线，按日期升序。
func (c *sqliteScan) recentBars(ctx context.Context, codes []string, from, to, limit int) (map[string][]screenerBar, error) {
	perCode := make([][]screenerBar, len(codes))
	err := c.each(ctx, codes, func(ctx context.Context, tx *sql.Tx) (func(int, string) error, error) {
		st, err := prepareAll(ctx, tx, `SELECT d, close, mult FROM stock_bar WHERE code=? AND d>=? AND d<=? ORDER BY d DESC LIMIT ?`)
		if err != nil {
			return nil, err
		}
		return func(i int, code string) error {
			var bars []screenerBar
			if err := queryEach(ctx, st[0], func(r *sql.Rows) error {
				var b screenerBar
				if err := r.Scan(&b.d, &b.c, &b.m); err != nil {
					return err
				}
				bars = append(bars, b)
				return nil
			}, code, from, to, limit); err != nil {
				return err
			}
			slices.Reverse(bars)
			perCode[i] = bars
			return nil
		}, nil
	})
	if err != nil {
		return nil, err
	}
	out := make(map[string][]screenerBar, len(codes))
	for i, bars := range perCode {
		if len(bars) > 0 {
			out[codes[i]] = bars
		}
	}
	return out, nil
}

// screenerExt 取每只证券截至 asOf 最近一次估值、最近一次成交，以及近 5 年 PE / PB 分位的计数（withPct 为 false 时不算）。
func (c *sqliteScan) screenerExt(ctx context.Context, codes []string, asOf int, withPct bool) (map[string]screenerExt, error) {
	recent, window := asOf-20000, asOf-70000
	perCode := make([]*screenerExt, len(codes))
	err := c.each(ctx, codes, func(ctx context.Context, tx *sql.Tx) (func(int, string) error, error) {
		st, err := prepareAll(ctx, tx,
			`SELECT d, pe_ttm, pb, total_mv, float_mv FROM stock_daily_ext WHERE code=? AND d>=? AND d<=?
				AND (pe_ttm IS NOT NULL OR pb IS NOT NULL OR total_mv IS NOT NULL) ORDER BY d DESC LIMIT 1`,
			`SELECT d, amount, volume FROM stock_daily_ext WHERE code=? AND d>=? AND d<=? AND amount>0 ORDER BY d DESC LIMIT 1`,
			// 当前值为空或不为正时比较结果是空，不计数，与原 SQL 的 lv1.pe_ttm > 0 条件相同（参数已按此处理）。
			`SELECT COUNT(CASE WHEN pe_ttm>0 AND pe_ttm<=? THEN 1 END), COUNT(CASE WHEN pe_ttm>0 THEN 1 END),
				COUNT(CASE WHEN pb>0 AND pb<=? THEN 1 END), COUNT(CASE WHEN pb>0 THEN 1 END)
				FROM stock_daily_ext WHERE code=? AND d>=? AND d<=?`)
		if err != nil {
			return nil, err
		}
		positive := func(v sql.NullFloat64) any {
			if v.Valid && v.Float64 > 0 {
				return v.Float64
			}
			return nil
		}
		return func(i int, code string) error {
			var e screenerExt
			err := st[1].QueryRowContext(ctx, code, recent, asOf).Scan(&e.amtD, &e.amount, &e.volume)
			if err != nil && err != sql.ErrNoRows {
				return err
			}
			err = st[0].QueryRowContext(ctx, code, recent, asOf).Scan(&e.valD, &e.pe, &e.pb, &e.totalMV, &e.floatMV)
			if err != nil && err != sql.ErrNoRows {
				return err
			}
			if withPct && err == nil && (e.pe.Valid || e.pb.Valid) {
				last := int(e.valD.Int64)
				if err := st[2].QueryRowContext(ctx, positive(e.pe), positive(e.pb), code, max(window, last-50000), last).
					Scan(&e.peLE, &e.peN, &e.pbLE, &e.pbN); err != nil {
					return err
				}
			}
			perCode[i] = &e
			return nil
		}, nil
	})
	if err != nil {
		return nil, err
	}
	out := make(map[string]screenerExt, len(codes))
	for i, e := range perCode {
		out[codes[i]] = *e
	}
	return out, nil
}

// lastValuationDays 取每只证券最后一天有估值（总市值）的日期，没有的不在结果里。
func (c *sqliteScan) lastValuationDays(ctx context.Context, codes []string) (map[string]int, error) {
	return c.lastDays(ctx, codes, `SELECT d FROM stock_daily_ext WHERE code=? AND total_mv IS NOT NULL ORDER BY d DESC LIMIT 1`)
}

// lastBarDays 取 from 起有日线的证券各自的最后一天。
func (c *sqliteScan) lastBarDays(ctx context.Context, from int) (map[string]int, error) {
	codes, err := c.codes(ctx, "stock_bar")
	if err != nil {
		return nil, err
	}
	return c.lastDays(ctx, codes, `SELECT d FROM stock_bar WHERE code=? AND d>=? ORDER BY d DESC LIMIT 1`, from)
}

func (c *sqliteScan) lastDays(ctx context.Context, codes []string, query string, args ...any) (map[string]int, error) {
	days := make([]int, len(codes))
	err := c.each(ctx, codes, func(ctx context.Context, tx *sql.Tx) (func(int, string) error, error) {
		st, err := prepareAll(ctx, tx, query)
		if err != nil {
			return nil, err
		}
		return func(i int, code string) error {
			if err := st[0].QueryRowContext(ctx, append([]any{code}, args...)...).Scan(&days[i]); err != nil && err != sql.ErrNoRows {
				return err
			}
			return nil
		}, nil
	})
	if err != nil {
		return nil, err
	}
	out := make(map[string]int, len(codes))
	for i, d := range days {
		if d > 0 {
			out[codes[i]] = d
		}
	}
	return out, nil
}

// multEvents 取 [from, to] 内除权乘数不为 1 的交易日与前一根日线的收盘价（前收也只在这个区间里找，找不到为 0）。
func (c *sqliteScan) multEvents(ctx context.Context, from, to int, add func(code string, d int, mult, prev float64)) error {
	codes, err := c.codes(ctx, "stock_bar")
	if err != nil {
		return err
	}
	type event struct {
		d          int
		mult, prev float64
	}
	perCode := make([][]event, len(codes))
	err = c.each(ctx, codes, func(ctx context.Context, tx *sql.Tx) (func(int, string) error, error) {
		st, err := prepareAll(ctx, tx,
			`SELECT d, mult FROM stock_bar WHERE code=? AND d>=? AND d<=? AND mult<>1 AND mult>0 AND ABS(mult-1)>1e-9 ORDER BY d`,
			`SELECT COALESCE(close,0) FROM stock_bar WHERE code=? AND d>=? AND d<? ORDER BY d DESC LIMIT 1`)
		if err != nil {
			return nil, err
		}
		return func(i int, code string) error {
			var list []event
			if err := queryEach(ctx, st[0], func(r *sql.Rows) error {
				var e event
				if err := r.Scan(&e.d, &e.mult); err != nil {
					return err
				}
				list = append(list, e)
				return nil
			}, code, from, to); err != nil {
				return err
			}
			for k := range list {
				if err := st[1].QueryRowContext(ctx, code, from, list[k].d).Scan(&list[k].prev); err != nil && err != sql.ErrNoRows {
					return err
				}
			}
			perCode[i] = list
			return nil
		}, nil
	})
	if err != nil {
		return err
	}
	for i, list := range perCode {
		for _, e := range list {
			add(codes[i], e.d, e.mult, e.prev)
		}
	}
	return nil
}

// breadth 计算市场广度的逐只统计，口径见 MarketBreadthDetail 里的 SQL。
func (c *sqliteScan) breadth(ctx context.Context, market, cutoff int, themes []string) ([]breadthRow, error) {
	all, err := c.codes(ctx, "stock_bar")
	if err != nil {
		return nil, err
	}
	stocks := slices.DeleteFunc(slices.Clone(all), func(code string) bool { return !isActiveMarketStock(code) })
	lastDay := make([]int, len(stocks))
	valid := ` AND close>0 AND ` + sqliteFinite("close")
	if err := c.each(ctx, stocks, func(ctx context.Context, tx *sql.Tx) (func(int, string) error, error) {
		st, err := prepareAll(ctx, tx, `SELECT d FROM stock_bar WHERE code=? AND d<=?`+valid+` ORDER BY d DESC LIMIT 1`)
		if err != nil {
			return nil, err
		}
		return func(i int, code string) error {
			if err := st[0].QueryRowContext(ctx, code, market).Scan(&lastDay[i]); err != nil && err != sql.ErrNoRows {
				return err
			}
			return nil
		}, nil
	}); err != nil {
		return nil, err
	}
	// 只统计市场最新一天有有效收盘价的股票；主题 ETF 各取自己的最新一天。
	marketDay := 0
	for _, d := range lastDay {
		marketDay = max(marketDay, d)
	}
	var codes []string
	for i, code := range stocks {
		if marketDay > 0 && lastDay[i] == marketDay {
			codes = append(codes, code)
		}
	}
	nStock := len(codes)
	codes = append(codes, themes...)
	rows := make([]breadthRow, len(codes))
	err = c.each(ctx, codes, func(ctx context.Context, tx *sql.Tx) (func(int, string) error, error) {
		st, err := prepareAll(ctx, tx, `SELECT d, close, mult FROM stock_bar WHERE code=? AND d<=?`+valid+` ORDER BY d DESC LIMIT ?`)
		if err != nil {
			return nil, err
		}
		calc, err := newSQLMath(ctx, tx)
		if err != nil {
			return nil, err
		}
		return func(i int, code string) error {
			upTo, limit := marketDay, 200
			if i >= nStock {
				upTo, limit = cutoff, 21
			}
			row := breadthRow{code: code, stock: i < nStock}
			var logs kahanSum // 更近的交易日的 ln(mult) 之和
			var averages [3]kahanSum
			var ln float64
			if err := queryEach(ctx, st[0], func(r *sql.Rows) error {
				var d int
				var closeV, mult float64
				if err := r.Scan(&d, &closeV, &mult); err != nil {
					return err
				}
				if row.count > 0 {
					logs.step(ln)
				}
				factor, err := calc.expOf(-logs.value())
				if err != nil {
					return err
				}
				adjusted := float64(closeV * factor)
				if ln = 0; mult > 0 && finite(mult) {
					if ln, err = calc.lnMult(mult); err != nil {
						return err
					}
				}
				row.count++
				switch row.count {
				case 1:
					row.date, row.current = d, adjusted
				case 2:
					row.previous = sql.NullFloat64{Float64: adjusted, Valid: true}
				case 6:
					row.fifth = sql.NullFloat64{Float64: adjusted, Valid: true}
				case 21:
					row.twentieth = sql.NullFloat64{Float64: adjusted, Valid: true}
				}
				for k, n := range [3]int{20, 60, math.MaxInt} {
					if row.count <= n {
						averages[k].add(adjusted)
					}
				}
				return nil
			}, code, upTo, limit); err != nil {
				return err
			}
			if row.count > 0 {
				for k := range averages {
					row.averages[k] = averages[k].avg()
				}
			}
			rows[i] = row
			return nil
		}, nil
	})
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(rows, func(r breadthRow) bool { return r.count == 0 }), nil
}

// factorRows 计算每只股票在各月末的因子取值与之后各期限的复权收益，口径见 factorRowsSQL。
// 月末是全部证券合计的当月最后一个有收盘价的交易日：每只股票先按自己当月最后一天算，读完以后才知道全市场的月末，
// 再去掉对不上的行（当月提前停牌的）。这样不用为找月末把每只股票另查一遍，只有 codes 之外的证券（基金等）要逐月定位。
func (c *sqliteScan) factorRows(ctx context.Context, codes []string, from, to int) ([]factorResearchRow, error) {
	all, err := c.codes(ctx, "stock_bar")
	if err != nil {
		return nil, err
	}
	others := slices.DeleteFunc(all, func(code string) bool { _, ok := slices.BinarySearch(codes, code); return ok })
	ends, err := c.monthEnds(ctx, others, from, to)
	if err != nil {
		return nil, err
	}
	perCode := make([][]factorResearchRow, len(codes))
	lastDays := make([]map[int]int, len(codes)) // 每只股票自己的月末；复权价无效时没有行，但月末照算
	err = c.each(ctx, codes, func(ctx context.Context, tx *sql.Tx) (func(int, string) error, error) {
		st, err := prepareAll(ctx, tx,
			`SELECT d, close, mult FROM stock_bar WHERE code=? AND d BETWEEN ? AND ? AND close>0 AND `+sqliteFinite("close")+` ORDER BY d`,
			`SELECT pe_ttm, pb FROM stock_daily_ext WHERE code=? AND d=?`)
		if err != nil {
			return nil, err
		}
		calc, err := newSQLMath(ctx, tx)
		if err != nil {
			return nil, err
		}
		var root252 float64
		if err := tx.QueryRowContext(ctx, `SELECT SQRT(252)`).Scan(&root252); err != nil {
			return nil, err
		}
		var days []int
		var closes, adj, rets []float64
		return func(i int, code string) error {
			days, closes, adj, rets = days[:0], closes[:0], adj[:0], rets[:0]
			var logs kahanSum
			if err := queryEach(ctx, st[0], func(r *sql.Rows) error {
				var d int
				var closeV, mult float64
				if err := r.Scan(&d, &closeV, &mult); err != nil {
					return err
				}
				if mult > 0 && finite(mult) && mult != 1 {
					ln, err := calc.lnMult(mult)
					if err != nil {
						return err
					}
					logs.step(ln)
				}
				factor, err := calc.expOf(logs.value())
				if err != nil {
					return err
				}
				days, closes, adj = append(days, d), append(closes, closeV), append(adj, float64(closeV*factor))
				return nil
			}, code, from, to); err != nil {
				return err
			}
			n := len(days)
			lastDays[i] = map[int]int{}
			var sum, squares kahanSum // 最近 20 行的日收益与其平方；滑出窗口的一行在下一行进来之前移除
			for k := range n {
				ret := math.NaN() // NaN 表示空值
				if k > 0 && adj[k-1] > 0 {
					ret = adj[k]/adj[k-1] - 1
				}
				rets = append(rets, ret)
				if k >= 20 && !math.IsNaN(rets[k-20]) {
					old := rets[k-20]
					sum.remove(old)
					squares.remove(float64(old * old))
				}
				if !math.IsNaN(ret) {
					sum.add(ret)
					squares.add(float64(ret * ret))
				}
				if k+1 < n && days[k+1]/100 == days[k]/100 {
					continue
				}
				lastDays[i][days[k]/100] = days[k]
				if !(adj[k] > 0) {
					continue
				}
				row := factorResearchRow{code: code, date: strconv.Itoa(days[k]), close: closes[k]}
				if sum.n > 1 {
					total, count := sum.value(), float64(sum.n)
					mean := float64(total*total) / count
					row.values[5] = sql.NullFloat64{Float64: float64(math.Sqrt(max(0, (squares.value()-mean)/(count-1))) * root252), Valid: true}
				}
				if k >= 60 && adj[k-20] > 0 && adj[k-60] > 0 {
					row.values[6] = sql.NullFloat64{Float64: ((adj[k]/adj[k-20] - 1) + (adj[k]/adj[k-60] - 1)) / 2, Valid: true}
				}
				for m := range row.returns {
					if ahead := k + 20*(m+1); ahead < n && adj[ahead] > 0 {
						row.returns[m] = sql.NullFloat64{Float64: adj[ahead]/adj[k] - 1, Valid: true}
					}
				}
				if err := st[1].QueryRowContext(ctx, code, days[k]).Scan(&row.values[0], &row.values[1]); err != nil && err != sql.ErrNoRows {
					return err
				}
				perCode[i] = append(perCode[i], row)
			}
			return nil
		}, nil
	})
	if err != nil {
		return nil, err
	}
	for _, days := range lastDays {
		for month, d := range days {
			ends[month] = max(ends[month], d)
		}
	}
	return slices.DeleteFunc(slices.Concat(perCode...), func(r factorResearchRow) bool {
		d, _ := strconv.Atoi(r.date)
		return d != ends[d/100]
	}), nil
}

// crossSection 计算多因子截面的逐只行情与估值，口径见 MultiFactorSource.CrossSection 里的 SQL。
func (c *sqliteScan) crossSection(ctx context.Context, codes []string, at time.Time) ([]crossRow, error) {
	d := dateInt(at.Format(time.DateOnly))
	winStart := dateInt(at.AddDate(0, 0, -130).Format(time.DateOnly))
	amtStart := dateInt(at.AddDate(0, 0, -30).Format(time.DateOnly))
	rows := make([]crossRow, len(codes))
	err := c.each(ctx, codes, func(ctx context.Context, tx *sql.Tx) (func(int, string) error, error) {
		st, err := prepareAll(ctx, tx,
			`SELECT d, close, mult FROM stock_bar WHERE code=? AND d>? AND d<=? AND close>0 ORDER BY d`,
			`SELECT pe_ttm, pb, amount FROM stock_daily_ext WHERE code=? AND d>? AND d<=? ORDER BY d DESC`)
		if err != nil {
			return nil, err
		}
		calc, err := newSQLMath(ctx, tx)
		if err != nil {
			return nil, err
		}
		var adj []float64
		return func(i int, code string) error {
			row := crossRow{code: code}
			adj = adj[:0]
			var logs kahanSum
			if err := queryEach(ctx, st[0], func(r *sql.Rows) error {
				var closeV, mult float64
				if err := r.Scan(&row.lastD, &closeV, &mult); err != nil {
					return err
				}
				if mult > 0 && mult != 1 {
					ln, err := calc.lnMult(mult)
					if err != nil {
						return err
					}
					logs.step(ln)
				}
				factor, err := calc.expOf(logs.value())
				if err != nil {
					return err
				}
				row.close = closeV
				adj = append(adj, float64(closeV*factor))
				return nil
			}, code, winStart, d); err != nil {
				return err
			}
			n := len(adj)
			if n == 0 {
				return nil // 窗口内没有日线：不进截面
			}
			row.p0 = adj[n-1]
			if n >= 21 {
				row.p20 = sql.NullFloat64{Float64: adj[n-21], Valid: true}
			}
			if n >= 61 {
				row.p60 = sql.NullFloat64{Float64: adj[n-61], Valid: true}
			}
			var sum, squares kahanSum
			for k := max(1, n-20); k < n; k++ {
				ret := adj[k]/adj[k-1] - 1
				sum.add(ret)
				squares.add(float64(ret * ret))
			}
			if row.n20 = sum.n; sum.n > 0 {
				mean := sum.avg()
				row.var20 = sql.NullFloat64{Float64: squares.avg() - float64(mean*mean), Valid: true}
			}
			var amounts []float64
			if err := queryEach(ctx, st[1], func(r *sql.Rows) error {
				var pe, pb, amount sql.NullFloat64
				if err := r.Scan(&pe, &pb, &amount); err != nil {
					return err
				}
				if !row.pe.Valid {
					row.pe = pe
				}
				if !row.pb.Valid {
					row.pb = pb
				}
				if amount.Valid && amount.Float64 > 0 {
					amounts = append(amounts, amount.Float64)
				}
				return nil
			}, code, amtStart, d); err != nil {
				return err
			}
			if len(amounts) > 0 {
				var total kahanSum
				for _, v := range amounts {
					total.add(v)
				}
				row.amount = sql.NullFloat64{Float64: total.avg(), Valid: true}
			}
			rows[i] = row
			return nil
		}, nil
	})
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(rows, func(r crossRow) bool { return r.lastD == 0 }), nil
}
