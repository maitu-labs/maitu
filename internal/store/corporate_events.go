package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

const CorporateEventSource = "eastmoney_events"

type CorporateEvent struct {
	ReportPeriod  string `json:"-"`
	ReportType    string `json:"-"`
	ReminderName  string `json:"-"`
	ReminderGroup string `json:"-"`
	ID            int64  `json:"id"`
	Kind          string `json:"kind"`
	Code          string `json:"code"`
	Type          string `json:"type"`
	Date          string `json:"date"`
	Title         string `json:"title"`
	Source        string `json:"source"`
	UpdatedAt     string `json:"updatedAt"`
}

func (s *Store) migrateCorporateEvents() error {
	_, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS corporate_event (id INTEGER PRIMARY KEY AUTOINCREMENT,kind TEXT NOT NULL,code TEXT NOT NULL,event_type TEXT NOT NULL,event_date TEXT NOT NULL,title TEXT NOT NULL,source TEXT NOT NULL,updated_at TEXT NOT NULL,UNIQUE(kind,code,event_type,event_date,title))`)
	if err != nil {
		return err
	}
	if _, err = s.db.Exec(appointmentSchema); err != nil {
		return err
	}
	if err = s.addColumnIfMissing("corporate_event", "reminder_name", "TEXT"); err != nil {
		return err
	}
	return s.addColumnIfMissing("corporate_event", "reminder_group", "TEXT")
}

func (s *Store) ImportCorporateEvents(ctx context.Context, events []CorporateEvent, now time.Time) error {
	_, err := s.ImportCorporateEventsCount(ctx, events, now)
	return err
}

func (s *Store) ImportCorporateEventsCount(ctx context.Context, events []CorporateEvent, now time.Time) (int, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO corporate_event(kind,code,event_type,event_date,title,source,updated_at) VALUES(?,?,?,?,?,?,?) ON CONFLICT(kind,code,event_type,event_date,title) DO UPDATE SET source=excluded.source,updated_at=excluded.updated_at`)
	if err != nil {
		return 0, err
	}
	defer stmt.Close()
	imported := 0
	for _, event := range events {
		if event.Kind != SecStock && event.Kind != SecFund || event.Code == "" || event.Date == "" || event.Type == "" {
			continue
		}
		if _, err := stmt.ExecContext(ctx, event.Kind, event.Code, event.Type, event.Date, event.Title, event.Source, ts(now)); err != nil {
			return 0, err
		}
		imported++
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return imported, nil
}

func (s *Store) CorporateEvents(ctx context.Context, codes map[string]string, from, to string) ([]CorporateEvent, error) {
	var out []CorporateEvent
	rows, err := s.db.QueryContext(ctx, `SELECT id,kind,code,event_type,event_date,title,source,updated_at,'','' FROM corporate_event WHERE event_date BETWEEN ?1 AND ?2
 UNION ALL SELECT -id,'stock',code,CASE WHEN published THEN 'report_published' ELSE 'appointment' END,
 CASE WHEN published THEN actual_date ELSE appointment_date END AS event_date,title,?3,checked_at,period,report_type FROM report_appointment
 WHERE CASE WHEN published THEN actual_date ELSE appointment_date END BETWEEN ?1 AND ?2
 ORDER BY event_date,code`, from, to, CorporateEventSource)
	if err != nil {
		return nil, err
	}
	// 旧缓存把解除限售总量标为实际可流通，且相同事件可能因市值变化有多条。
	// 成功同步前只显示解禁类型，原记录不动，CSV 不受影响。
	type legacyKey struct{ kind, code, day, title string }
	seen := map[legacyKey]bool{}
	for rows.Next() {
		var event CorporateEvent
		if err := rows.Scan(&event.ID, &event.Kind, &event.Code, &event.Type, &event.Date, &event.Title, &event.Source, &event.UpdatedAt, &event.ReportPeriod, &event.ReportType); err != nil {
			rows.Close()
			return nil, err
		}
		if event.Type == "lockup" && event.Source == CorporateEventSource {
			title, _, old := strings.Cut(event.Title, "，实际可流通 ")
			if !old {
				title, _, old = strings.Cut(event.Title, "（约 ")
			}
			if old {
				key := legacyKey{event.Kind, event.Code, event.Date, title}
				if seen[key] {
					continue
				}
				seen[key] = true
				event.Title = title
			}
		}
		if len(codes) == 0 {
			out = append(out, event)
		} else if _, ok := codes[event.Kind+":"+event.Code]; ok {
			out = append(out, event)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for key, kind := range codes {
		code := key
		if len(key) > len(kind)+1 && key[:len(kind)+1] == kind+":" {
			code = key[len(kind)+1:]
		}
		dividends, err := s.CashDividendsForStock(ctx, code)
		if err != nil {
			return nil, err
		}
		for _, dividend := range dividends {
			if dividend.ExDate >= from && dividend.ExDate <= to {
				out = append(out, CorporateEvent{Kind: kind, Code: code, Type: "dividend", Date: dividend.ExDate, Title: "除权除息", Source: "local"})
			}
		}
	}
	return out, nil
}

// InsertSyncedCorporateEvents 写入联网同步的事件（P10-A2）：同一 (kind,code,type,date,title) 已存在时
// 一律保留原记录（含用户 CSV 导入），只插入新行；返回新插入的条数。
func (s *Store) InsertSyncedCorporateEvents(ctx context.Context, events []CorporateEvent, now time.Time) (int, error) {
	if len(events) == 0 {
		return 0, nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	return insertSyncedEvents(ctx, tx, events, now)
}

// ReplaceSyncedEvents 只在查全后调用。按本次覆盖范围对账，保留未变化行的 ID 和时间。
// 同日多种解禁、同种多批均保留。CSV 与联网同名时仍以 CSV 为准。
func (s *Store) ReplaceSyncedEvents(ctx context.Context, typ string, codes map[string]string, from, to string, events []CorporateEvent, now time.Time) (int, error) {
	type key struct{ kind, code, date, title string }
	keep := make(map[key]bool, len(events))
	for _, e := range events {
		if e.Source != CorporateEventSource || e.Type != typ || e.Date < from || e.Date > to ||
			e.Code == "" || e.Title == "" || (e.Kind != SecStock && e.Kind != SecFund) ||
			(codes != nil && codes[e.Code] != e.Kind) {
			return 0, errors.New("联网事件超出更新范围")
		}
		keep[key{e.Kind, e.Code, e.Date, e.Title}] = true
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT id,kind,code,event_date,title FROM corporate_event WHERE source=? AND event_type=? AND event_date BETWEEN ? AND ?`, CorporateEventSource, typ, from, to)
	if err != nil {
		return 0, err
	}
	var stale []int64
	for rows.Next() {
		var id int64
		var k key
		if err := rows.Scan(&id, &k.kind, &k.code, &k.date, &k.title); err != nil {
			rows.Close()
			return 0, err
		}
		if (codes == nil || codes[k.code] == k.kind) && !keep[k] {
			stale = append(stale, id)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	for _, id := range stale {
		if _, err := tx.ExecContext(ctx, `DELETE FROM corporate_event WHERE id=?`, id); err != nil {
			return 0, err
		}
	}
	return insertSyncedEvents(ctx, tx, events, now)
}

func insertSyncedEvents(ctx context.Context, tx *sql.Tx, events []CorporateEvent, now time.Time) (int, error) {
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO corporate_event(kind,code,event_type,event_date,title,source,updated_at,reminder_name,reminder_group) VALUES(?,?,?,?,?,?,?,?,?) ON CONFLICT(kind,code,event_type,event_date,title) DO NOTHING`)
	if err != nil {
		return 0, err
	}
	defer stmt.Close()
	inserted := 0
	for _, event := range events {
		if event.Kind != SecStock && event.Kind != SecFund || event.Code == "" || event.Date == "" || event.Type == "" || event.Title == "" || event.Source == "" {
			continue
		}
		res, err := stmt.ExecContext(ctx, event.Kind, event.Code, event.Type, event.Date, event.Title, event.Source, ts(now), event.ReminderName, event.ReminderGroup)
		if err != nil {
			return 0, err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			inserted++
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return inserted, nil
}

// CorporateEventsUpdatedAt 返回事件表最近一次写入（联网同步或 CSV 导入）的时间；从未写入过时返回空串。
// 界面据此区分“还没同步过事件”和“时间窗内确实没有事件”。
func (s *Store) CorporateEventsUpdatedAt(ctx context.Context) (string, error) {
	var at sql.NullString
	if err := s.db.QueryRowContext(ctx, `SELECT MAX(updated_at) FROM (SELECT MAX(updated_at) AS updated_at FROM corporate_event UNION ALL SELECT MAX(checked_at) FROM report_appointment)`).Scan(&at); err != nil {
		return "", err
	}
	return at.String, nil
}

// ReminderEvents 读已同步的解禁、未披露的财报预约，排除 CSV，不额外查询各股分红。
func (s *Store) ReminderEvents(ctx context.Context, from, to string) ([]CorporateEvent, error) {
	rows, err := s.readDB.QueryContext(ctx, `SELECT code,event_date,title,COALESCE(reminder_name,''),COALESCE(reminder_group,''),'','' FROM corporate_event
 WHERE source=?1 AND kind='stock' AND event_type='lockup' AND event_date BETWEEN ?2 AND ?3
 UNION ALL SELECT code,appointment_date,title,'','',period,report_type FROM report_appointment
 WHERE published=0 AND appointment_date BETWEEN ?2 AND ?3`, CorporateEventSource, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CorporateEvent
	for rows.Next() {
		var ev CorporateEvent
		if err := rows.Scan(&ev.Code, &ev.Date, &ev.Title, &ev.ReminderName, &ev.ReminderGroup, &ev.ReportPeriod, &ev.ReportType); err != nil {
			return nil, err
		}
		out = append(out, ev)
	}
	return out, rows.Err()
}
