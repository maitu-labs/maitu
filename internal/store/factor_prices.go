package store

import (
	"context"
	"database/sql"
	"math"
	"slices"
	"strconv"
)

// 月末当天须有有效收盘价。所有标的共用市场日历，未到期的目标日为零。
type factorCalendar map[int][12]int

func factorTargets(ctx context.Context, db *sql.DB, from, to int) (factorCalendar, error) {
	rows, err := db.QueryContext(ctx, `SELECT DISTINCT b.d FROM `+sqlByCode("stock_bar", "b")+`
 WHERE b.d BETWEEN ? AND ? AND b.close>0 AND `+sqliteFinite("b.close")+` ORDER BY b.d`, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var days []int
	for rows.Next() {
		var d int
		if err := rows.Scan(&d); err != nil {
			return nil, err
		}
		days = append(days, d)
	}
	out := factorCalendar{}
	for i, d := range days {
		if i+1 < len(days) && d/100 == days[i+1]/100 {
			continue
		}
		var targets [12]int
		for m := range targets {
			k := i + 20*(m+1)
			if k >= len(days) {
				break
			}
			targets[m] = days[k]
		}
		out[d] = targets
	}
	return out, rows.Err()
}

type factorPrice struct {
	d           int
	close, mult float64
	pe, pb      sql.NullFloat64
}

// 两种引擎共用同一段复权与窗口计算，避免浮点末位差异打散并列秩。
// 只保留一只股票的日线。停牌或退市后按目标日之前最后的复权价估值，仍计入样本。
func (cal factorCalendar) appendRows(out []factorResearchRow, code string, bars []factorPrice) []factorResearchRow {
	adj := make([]float64, len(bars))
	var logs kahanSum
	mult := 1.0
	for i, b := range bars {
		if b.mult > 0 && b.mult != 1 && finite(b.mult) {
			logs.step(math.Log(b.mult))
			mult = math.Exp(logs.value())
		}
		adj[i] = b.close * mult
	}
	for i, b := range bars {
		targets, ok := cal[b.d]
		if !ok || adj[i] <= 0 || !finite(adj[i]) {
			continue
		}
		r := factorResearchRow{code: code, date: strconv.Itoa(b.d), close: b.close}
		r.values[0], r.values[1] = b.pe, b.pb
		if i >= 60 && adj[i-20] > 0 && adj[i-60] > 0 {
			r.values[6] = sql.NullFloat64{Float64: ((adj[i]/adj[i-20] - 1) + (adj[i]/adj[i-60] - 1)) / 2, Valid: true}
		}
		var sum, squares kahanSum
		for j := max(1, i-19); j <= i; j++ {
			if adj[j-1] > 0 {
				ret := adj[j]/adj[j-1] - 1
				sum.add(ret)
				squares.add(float64(ret * ret))
			}
		}
		if sum.n > 1 {
			variance := (squares.value() - sum.value()*sum.avg()) / float64(sum.n-1)
			r.values[5] = sql.NullFloat64{Float64: math.Sqrt(max(0, variance) * 252), Valid: true}
		}
		j := i
		for m, target := range targets {
			if target == 0 {
				break
			}
			for j+1 < len(bars) && bars[j+1].d <= target {
				j++
			}
			if adj[j] > 0 && finite(adj[j]) {
				r.returns[m] = sql.NullFloat64{Float64: adj[j]/adj[i] - 1, Valid: true}
			}
		}
		out = append(out, r)
	}
	return out
}

// DuckDB 分批顺序读取，避免每只股票各扫一次列存表。只连接月末估值。
func (s *Store) factorRowsSQL(ctx context.Context, codes []string, from, to int) ([]factorResearchRow, error) {
	cal, err := factorTargets(ctx, s.duckRead, from, to)
	if err != nil || len(cal) == 0 {
		return nil, err
	}
	months := make([]any, 0, len(cal))
	for d := range cal {
		months = append(months, d)
	}
	var out []factorResearchRow
	for batch := range slices.Chunk(codes, 600) {
		args := append(months, from, to)
		for _, code := range batch {
			args = append(args, code)
		}
		rows, err := s.duckRead.QueryContext(ctx, `SELECT b.code,b.d,b.close,b.mult,e.pe_ttm,e.pb
 FROM stock_bar b LEFT JOIN stock_daily_ext e ON e.code=b.code AND e.d=b.d AND e.d IN (`+placeholders(len(months))+`)
 WHERE b.d BETWEEN ? AND ? AND b.close>0 AND `+sqlIsFinite("b.close")+`
 AND b.code IN (`+placeholders(len(batch))+`) ORDER BY b.code,b.d`, args...)
		if err != nil {
			return nil, err
		}
		var last string
		var bars []factorPrice
		for rows.Next() {
			var code string
			var b factorPrice
			if err := rows.Scan(&code, &b.d, &b.close, &b.mult, &b.pe, &b.pb); err != nil {
				rows.Close()
				return nil, err
			}
			if code != last {
				out = cal.appendRows(out, last, bars)
				bars = bars[:0]
				last = code
			}
			bars = append(bars, b)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
		out = cal.appendRows(out, last, bars)
	}
	return out, nil
}

// 普通版按主键逐只取数，只对月末查询估值。
func (c *sqliteScan) factorRows(ctx context.Context, codes []string, from, to int) ([]factorResearchRow, error) {
	cal, err := factorTargets(ctx, c.db, from, to)
	if err != nil || len(cal) == 0 {
		return nil, err
	}
	perCode := make([][]factorResearchRow, len(codes))
	err = c.each(ctx, codes, func(ctx context.Context, tx *sql.Tx) (func(int, string) error, error) {
		st, err := prepareAll(ctx, tx, `SELECT d,close,mult FROM stock_bar WHERE code=? AND d BETWEEN ? AND ? AND close>0 AND `+sqliteFinite("close")+` ORDER BY d`,
			`SELECT pe_ttm,pb FROM stock_daily_ext WHERE code=? AND d=?`)
		if err != nil {
			return nil, err
		}
		var bars []factorPrice
		return func(i int, code string) error {
			bars = bars[:0]
			if err := queryEach(ctx, st[0], func(rows *sql.Rows) error {
				var b factorPrice
				if err := rows.Scan(&b.d, &b.close, &b.mult); err != nil {
					return err
				}
				bars = append(bars, b)
				return nil
			}, code, from, to); err != nil {
				return err
			}
			for j := range bars {
				b := &bars[j]
				if _, ok := cal[b.d]; ok {
					if err := st[1].QueryRowContext(ctx, code, b.d).Scan(&b.pe, &b.pb); err != nil && err != sql.ErrNoRows {
						return err
					}
				}
			}
			perCode[i] = cal.appendRows(nil, code, bars)
			return nil
		}, nil
	})
	if err != nil {
		return nil, err
	}
	return slices.Concat(perCode...), nil
}
