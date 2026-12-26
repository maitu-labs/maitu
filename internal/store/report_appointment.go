package store

import (
	"context"
	"database/sql"
	"time"
)

// 独立增量表，旧版本不读取，和手工导入的同名日程互不覆盖。
const appointmentSchema = `CREATE TABLE IF NOT EXISTS report_appointment (
 id INTEGER PRIMARY KEY AUTOINCREMENT, code TEXT NOT NULL, period TEXT NOT NULL, report_type TEXT NOT NULL,
 first_date TEXT NOT NULL, changes TEXT NOT NULL, appointment_date TEXT NOT NULL,
 actual_date TEXT NOT NULL, published INTEGER NOT NULL, title TEXT NOT NULL,
 first_seen TEXT NOT NULL, checked_at TEXT NOT NULL,
 UNIQUE(code,period,report_type))`

type ReportAppointment struct {
	Code, Period, Type, First, Changes, Current, Actual, Title string
	Published                                                  bool
}

// PendingAppointments 供同步时复查移出查询窗的预约。已经披露的记录不再发起复查。
func (s *Store) PendingAppointments(ctx context.Context, from string) (map[string][]string, error) {
	rows, err := s.readDB.QueryContext(ctx, `SELECT period,code FROM report_appointment WHERE published=0 AND appointment_date>=? ORDER BY period,code`, from)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var period, code string
		if err := rows.Scan(&period, &code); err != nil {
			return nil, err
		}
		out[period] = append(out[period], code)
	}
	return out, rows.Err()
}

// SaveAppointments 只接受同一变更链的后续版本或实际披露，迟到旧页不能恢复倒计时。
// 返回被接受的下标（含未变化的日程），给提醒任务使用。
func (s *Store) SaveAppointments(ctx context.Context, items []ReportAppointment, now time.Time) ([]int, int, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, 0, err
	}
	defer tx.Rollback()
	var accepted []int
	changed := 0
	for i, a := range items {
		var oldTitle string
		err = tx.QueryRowContext(ctx, `SELECT title FROM report_appointment WHERE code=? AND period=? AND report_type=?`, a.Code, a.Period, a.Type).Scan(&oldTitle)
		if err != nil && err != sql.ErrNoRows {
			return nil, 0, err
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO report_appointment(code,period,report_type,first_date,changes,appointment_date,actual_date,published,title,first_seen,checked_at)
 VALUES(?,?,?,?,?,?,?,?,?,?,?)
 ON CONFLICT(code,period,report_type) DO UPDATE SET changes=excluded.changes,appointment_date=excluded.appointment_date,
 actual_date=excluded.actual_date,published=excluded.published,title=excluded.title,checked_at=excluded.checked_at
 WHERE (actual_date='' AND excluded.actual_date<>'') OR
 (published<=excluded.published AND actual_date=excluded.actual_date AND first_date=excluded.first_date
 AND (changes=excluded.changes AND appointment_date=excluded.appointment_date OR
 length(excluded.changes)>length(changes) AND substr(excluded.changes,1,length(changes))=changes))`,
			a.Code, a.Period, a.Type, a.First, a.Changes, a.Current, a.Actual, a.Published, a.Title, ts(now), ts(now))
		if err != nil {
			return nil, 0, err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return nil, 0, err
		}
		if n > 0 {
			accepted = append(accepted, i)
			if oldTitle != a.Title {
				changed++
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, 0, err
	}
	return accepted, changed, nil
}
