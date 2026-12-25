package store

import (
	"context"
	"database/sql"

	"market-thermometer/internal/valuation"
)

// markReportChanges 只比较影响估值的字段。文件哈希可能天天变，不能据此重算整季所有股票。
// 首次补到用公告日。已有数字发生变化时留存两版，不知道更正公告日就按本次取得日生效。
func markReportChanges(ctx context.Context, tx *sql.Tx, rows [][]any, today int) error {
	type previous struct {
		pub                    string
		known                  int
		profit, equity, shares any
	}
	type key struct {
		code   string
		period int
	}
	old := map[key]previous{}
	periods := map[int]bool{}
	for _, r := range rows {
		periods[r[1].(int)] = true
	}
	for period := range periods {
		rs, err := tx.QueryContext(ctx, `SELECT f.code,f.published,f.np_parent,f.equity_parent,f.total_shares,COALESCE(v.last_day,0)
			FROM stock_fin_report f LEFT JOIN (SELECT code, MAX(known_on) AS last_day FROM stock_fin_revision WHERE period=? GROUP BY code) v
			ON v.code=f.code WHERE f.period=?`, period, period)
		if err != nil {
			return err
		}
		for rs.Next() {
			var code string
			var p previous
			if err := rs.Scan(&code, &p.pub, &p.profit, &p.equity, &p.shares, &p.known); err != nil {
				rs.Close()
				return err
			}
			old[key{code, period}] = p
		}
		rs.Close()
		if err := rs.Err(); err != nil {
			return err
		}
	}
	dirty := map[string]int{}
	var history [][]any
	for _, r := range rows {
		code, period, pub := r[0].(string), r[1].(int), r[2].(string)
		day := valuation.EffectiveDate(intDate(period), pub)
		if p, ok := old[key{code, period}]; ok {
			prev := valuation.EffectiveDate(intDate(period), p.pub)
			if p.profit == r[3] && p.equity == r[4] && p.shares == r[5] {
				if prev == day || p.known != 0 {
					continue
				}
				day = min(prev, day) // 只有公告日改动，旧、新区间都要重算
			} else {
				last := max(prev, p.known)
				if day != dateInt(pub) || day <= last {
					day = max(last, today)
				}
				if p.known == 0 && day > prev {
					history = append(history, []any{code, period, prev, p.profit, p.equity, p.shares})
				}
				history = append(history, []any{code, period, day, r[3], r[4], r[5]})
			}
		}
		if v, ok := dirty[code]; !ok || day < v {
			dirty[code] = day
		}
	}
	if err := bulkUpsert(ctx, tx, `INSERT INTO stock_fin_revision(code,period,known_on,np_parent,equity_parent,total_shares) VALUES `,
		` ON CONFLICT(code,period,known_on) DO UPDATE SET np_parent=excluded.np_parent,equity_parent=excluded.equity_parent,total_shares=excluded.total_shares`, 6, history, duckBulkChunk); err != nil {
		return err
	}
	var pending [][]any
	for c, d := range dirty {
		pending = append(pending, []any{c, d, 1})
	}
	return queueValuation(ctx, tx, pending, true)
}

// queueValuation 合并待算区间，只有财报变化才使已经完成的最新截面失效。
func queueValuation(ctx context.Context, tx *sql.Tx, pending [][]any, reportChanged bool) error {
	update := ` ON CONFLICT(code) DO UPDATE SET after_day=CASE WHEN excluded.after_day<valuation_pending.after_day THEN excluded.after_day ELSE valuation_pending.after_day END`
	if reportChanged {
		update += `, latest_day=0, revision=valuation_pending.revision+1`
	}
	return bulkUpsert(ctx, tx, `INSERT INTO valuation_pending(code,after_day,revision) VALUES `, update, 3, pending, duckBulkChunk)
}
