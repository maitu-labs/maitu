package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"math"
	"slices"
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

// crossSection 计算一个决策日的多因子截面，口径见 crossRowsSQL。
func (c *sqliteScan) crossSection(ctx context.Context, codes []string, at time.Time) ([]crossRow, error) {
	out, err := c.crossSections(ctx, codes, []mfWindow{mfWindowOf(at)})
	if err != nil {
		return nil, err
	}
	return out[0], nil
}

// crossSections 计算多个决策日（升序）的多因子截面：每只证券把整段区间的日线和估值各取一次，再逐个决策日在内存里算。
// 每个决策日的算法与只取这一天时完全相同（复权价从各自窗口的第一天累乘），所以多期一起取和逐日取逐位一致。
func (c *sqliteScan) crossSections(ctx context.Context, codes []string, windows []mfWindow) ([][]crossRow, error) {
	out := make([][]crossRow, len(windows))
	if len(windows) == 0 {
		return out, nil
	}
	for k := range out {
		out[k] = make([]crossRow, len(codes))
	}
	barFrom, extFrom, to := windows[0].barFrom, windows[0].extFrom, windows[len(windows)-1].d
	err := c.each(ctx, codes, func(ctx context.Context, tx *sql.Tx) (func(int, string) error, error) {
		st, err := prepareAll(ctx, tx,
			`SELECT d, close, mult FROM stock_bar WHERE code=? AND d>? AND d<=? AND close>0 ORDER BY d`,
			`SELECT d, pe_ttm, pb, amount FROM stock_daily_ext WHERE code=? AND d>? AND d<=? ORDER BY d DESC`)
		if err != nil {
			return nil, err
		}
		calc, err := newSQLMath(ctx, tx)
		if err != nil {
			return nil, err
		}
		// 同一次除权会落进相邻几期的窗口：ln / exp 问过库的记下来
		lns, exps := map[float64]float64{}, map[float64]float64{}
		ln := func(mult float64) (float64, error) {
			if v, ok := lns[mult]; ok {
				return v, nil
			}
			v, err := calc.lnMult(mult)
			if err == nil {
				lns[mult] = v
			}
			return v, err
		}
		exp := func(x float64) (float64, error) {
			if v, ok := exps[x]; ok {
				return v, nil
			}
			v, err := calc.expOf(x)
			if err == nil {
				exps[x] = v
			}
			return v, err
		}
		var bars []panelBar
		var exts []panelExt // 日期降序
		var adj, amounts []float64
		return func(i int, code string) error {
			bars, exts = bars[:0], exts[:0]
			if err := queryEach(ctx, st[0], func(r *sql.Rows) error {
				var b panelBar
				if err := r.Scan(&b.d, &b.close, &b.mult); err != nil {
					return err
				}
				bars = append(bars, b)
				return nil
			}, code, barFrom, to); err != nil {
				return err
			}
			if len(bars) == 0 {
				return nil // 整段都没有日线：哪一期都不进截面
			}
			if err := queryEach(ctx, st[1], func(r *sql.Rows) error {
				var e panelExt
				if err := r.Scan(&e.d, &e.pe, &e.pb, &e.amount); err != nil {
					return err
				}
				exts = append(exts, e)
				return nil
			}, code, extFrom, to); err != nil {
				return err
			}
			for k, w := range windows {
				row := crossRow{code: code}
				adj = adj[:0]
				var logs kahanSum
				for _, b := range windowBars(bars, w) {
					if b.mult > 0 && b.mult != 1 {
						v, err := ln(b.mult)
						if err != nil {
							return err
						}
						logs.step(v)
					}
					factor, err := exp(logs.value())
					if err != nil {
						return err
					}
					row.lastD, row.close = b.d, b.close
					adj = append(adj, float64(b.close*factor))
				}
				n := len(adj)
				if n == 0 {
					continue // 窗口内没有日线：不进截面
				}
				row.p0 = adj[n-1]
				if n >= 21 {
					row.p20 = sql.NullFloat64{Float64: adj[n-21], Valid: true}
				}
				if n >= 61 {
					row.p60 = sql.NullFloat64{Float64: adj[n-61], Valid: true}
				}
				var sum, squares kahanSum
				for j := max(1, n-20); j < n; j++ {
					ret := adj[j]/adj[j-1] - 1
					sum.add(ret)
					squares.add(float64(ret * ret))
				}
				if row.n20 = sum.n; sum.n > 0 {
					mean := sum.avg()
					row.var20 = sql.NullFloat64{Float64: squares.avg() - float64(mean*mean), Valid: true}
				}
				amounts = amounts[:0]
				for _, e := range exts {
					if e.d > w.d || e.d <= w.extFrom {
						continue
					}
					if !row.pe.Valid {
						row.pe = e.pe
					}
					if !row.pb.Valid {
						row.pb = e.pb
					}
					if e.amount.Valid && e.amount.Float64 > 0 {
						amounts = append(amounts, e.amount.Float64)
					}
				}
				if len(amounts) > 0 {
					var total kahanSum
					for _, v := range amounts {
						total.add(v)
					}
					row.amount = sql.NullFloat64{Float64: total.avg(), Valid: true}
				}
				out[k][i] = row
			}
			return nil
		}, nil
	})
	if err != nil {
		return nil, err
	}
	for k := range out {
		out[k] = slices.DeleteFunc(out[k], func(r crossRow) bool { return r.lastD == 0 })
	}
	return out, nil
}
