package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	ds "market-thermometer/internal/datasource"
)

// pm_event / pm_market / pm_watch 元数据存 SQLite (s.db)，价格历史 pm_price 存 DuckDB (s.duck)。
const pmSchema = `
CREATE TABLE IF NOT EXISTS pm_event (
  id TEXT PRIMARY KEY, slug TEXT NOT NULL, title TEXT NOT NULL, series TEXT NOT NULL DEFAULT '', tags TEXT NOT NULL DEFAULT '[]',
  start_t INT NOT NULL DEFAULT 0, end_t INT NOT NULL DEFAULT 0, closed INT NOT NULL DEFAULT 0, neg_risk INT NOT NULL DEFAULT 0,
  volume REAL NOT NULL DEFAULT 0, volume24h REAL NOT NULL DEFAULT 0, liquidity REAL NOT NULL DEFAULT 0, updated_at TEXT NOT NULL
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS pm_event_series ON pm_event(series, end_t);
CREATE UNIQUE INDEX IF NOT EXISTS pm_event_slug ON pm_event(slug);
CREATE TABLE IF NOT EXISTS pm_market (
  condition_id TEXT PRIMARY KEY, event_id TEXT NOT NULL, data TEXT NOT NULL,
  start_t INT NOT NULL DEFAULT 0, end_t INT NOT NULL DEFAULT 0, closed INT NOT NULL DEFAULT 0, winner INT NOT NULL DEFAULT -1
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS pm_market_event ON pm_market(event_id);
CREATE TABLE IF NOT EXISTS pm_watch (slug TEXT PRIMARY KEY, added_at TEXT NOT NULL) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS pm_series_sync (series TEXT PRIMARY KEY, since INT NOT NULL, through INT NOT NULL) WITHOUT ROWID;
`

func (s *Store) migratePM() error {
	if _, err := s.db.Exec(pmSchema); err != nil {
		return err
	}
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('pm_event') WHERE name='price_to_beat'`).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		if _, err := s.db.Exec(`ALTER TABLE pm_event ADD COLUMN price_to_beat REAL NOT NULL DEFAULT 0`); err != nil {
			return err
		}
	}
	return nil
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

func (s *Store) SavePMEvents(ctx context.Context, evs []ds.PMEvent, now time.Time) error {
	if len(evs) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	es, err := tx.PrepareContext(ctx, `INSERT INTO pm_event(id,slug,title,series,tags,start_t,end_t,closed,neg_risk,volume,volume24h,liquidity,updated_at,price_to_beat)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET slug=excluded.slug, title=excluded.title, series=excluded.series,
		tags=excluded.tags, start_t=excluded.start_t, end_t=excluded.end_t, closed=excluded.closed, neg_risk=excluded.neg_risk,
		volume=excluded.volume, volume24h=excluded.volume24h, liquidity=excluded.liquidity, updated_at=excluded.updated_at,
		price_to_beat=CASE WHEN excluded.price_to_beat<>0 THEN excluded.price_to_beat ELSE pm_event.price_to_beat END`)
	if err != nil {
		return err
	}
	defer es.Close()
	ms, err := tx.PrepareContext(ctx, `INSERT INTO pm_market(condition_id,event_id,data,start_t,end_t,closed,winner) VALUES(?,?,?,?,?,?,?)
		ON CONFLICT(condition_id) DO UPDATE SET event_id=excluded.event_id, data=excluded.data, start_t=excluded.start_t,
		end_t=excluded.end_t, closed=excluded.closed, winner=excluded.winner`)
	if err != nil {
		return err
	}
	defer ms.Close()
	for _, e := range evs {
		tags, _ := json.Marshal(e.Tags)
		if _, err := es.ExecContext(ctx, e.ID, e.Slug, e.Title, e.Series, string(tags), e.Start.Unix(), e.End.Unix(), b2i(e.Closed), b2i(e.NegRisk),
			e.Volume, e.Volume24h, e.Liquidity, ts(now), e.PriceToBeat); err != nil {
			return err
		}
		for _, m := range e.Markets {
			if m.ConditionID == "" {
				continue
			}
			js, _ := json.Marshal(m)
			if _, err := ms.ExecContext(ctx, m.ConditionID, e.ID, string(js), m.Start.Unix(), m.End.Unix(), b2i(m.Closed), m.Winner); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

type PMEventQuery struct {
	Series string
	Slug   string
	Closed *bool
	From   int64
	To     int64
	Asc    bool
	Limit  int
}

func (s *Store) PMEvents(ctx context.Context, q PMEventQuery) ([]ds.PMEvent, error) {
	return pmSimDB{s.db}.pmEvents(ctx, q)
}

func (db pmSimDB) pmEvents(ctx context.Context, q PMEventQuery) ([]ds.PMEvent, error) {
	where, args := "1=1", []any{}
	if q.Series != "" {
		where += " AND series=?"
		args = append(args, q.Series)
	}
	if q.Slug != "" {
		where += " AND slug=?"
		args = append(args, q.Slug)
	}
	if q.Closed != nil {
		where += " AND closed=?"
		args = append(args, b2i(*q.Closed))
	}
	if q.From > 0 {
		where += " AND end_t>=?"
		args = append(args, q.From)
	}
	if q.To > 0 {
		where += " AND end_t<?"
		args = append(args, q.To)
	}
	order := "DESC"
	if q.Asc {
		order = "ASC"
	}
	limit := q.Limit
	if limit <= 0 {
		limit = 200
	}
	args = append(args, limit)
	rows, err := db.db.QueryContext(ctx, `SELECT id, slug, title, series, tags, start_t, end_t, closed, neg_risk, volume, volume24h, liquidity, price_to_beat
		FROM pm_event WHERE `+where+` ORDER BY end_t `+order+` LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	out := []ds.PMEvent{}
	for rows.Next() {
		var e ds.PMEvent
		var tags string
		var st, et int64
		var closed, neg int
		if err := rows.Scan(&e.ID, &e.Slug, &e.Title, &e.Series, &tags, &st, &et, &closed, &neg, &e.Volume, &e.Volume24h, &e.Liquidity, &e.PriceToBeat); err != nil {
			rows.Close()
			return nil, err
		}
		_ = json.Unmarshal([]byte(tags), &e.Tags)
		e.Start, e.End, e.Closed, e.NegRisk = time.Unix(st, 0).UTC(), time.Unix(et, 0).UTC(), closed != 0, neg != 0
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	for i := range out {
		ms, err := db.pmMarkets(ctx, out[i].ID)
		if err != nil {
			return nil, err
		}
		out[i].Markets = ms
	}
	return out, nil
}

func (q pmSimDB) pmMarkets(ctx context.Context, eventID string) ([]ds.PMMarket, error) {
	rows, err := q.db.QueryContext(ctx, `SELECT data FROM pm_market WHERE event_id=? ORDER BY start_t, condition_id`, eventID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ds.PMMarket{}
	for rows.Next() {
		var js string
		if err := rows.Scan(&js); err != nil {
			return nil, err
		}
		var m ds.PMMarket
		if err := json.Unmarshal([]byte(js), &m); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Store) PMSeriesSync(ctx context.Context, series string) (since, through int64, err error) {
	return pmSimDB{s.db}.PMSeriesSync(ctx, series)
}

func (q pmSimDB) PMSeriesSync(ctx context.Context, series string) (since, through int64, err error) {
	err = q.db.QueryRowContext(ctx, `SELECT since, through FROM pm_series_sync WHERE series=?`, series).Scan(&since, &through)
	if err == sql.ErrNoRows {
		return 0, 0, nil
	}
	return since, through, err
}

func (s *Store) SetPMSeriesSync(ctx context.Context, series string, since, through int64) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO pm_series_sync(series,since,through) VALUES(?,?,?)
		ON CONFLICT(series) DO UPDATE SET since=excluded.since, through=excluded.through`, series, since, through)
	return err
}

type PMSeriesStats struct {
	Series   string `json:"series"`
	Events   int    `json:"events"`
	Closed   int    `json:"closed"`
	First    int64  `json:"first"`
	Last     int64  `json:"last"`
	WithHist int    `json:"withHistory"`
	Resolved int    `json:"resolved"`
	FirstWin int    `json:"firstWins"`
}

func (s *Store) PMSeriesStatsAll(ctx context.Context) ([]PMSeriesStats, error) {
	// 从 DuckDB 一次取出已有价格历史的 token 集合
	hasPrice := map[string]bool{}
	if tRows, err := s.duckRead.QueryContext(ctx, `SELECT DISTINCT token FROM pm_price`); err == nil {
		for tRows.Next() {
			var tok string
			if tRows.Scan(&tok) == nil {
				hasPrice[tok] = true
			}
		}
		tRows.Close()
	}

	rows, err := s.db.QueryContext(ctx, `SELECT e.series, COUNT(*), SUM(e.closed), COALESCE(MIN(CASE WHEN e.closed=1 THEN e.end_t END),0), COALESCE(MAX(CASE WHEN e.closed=1 THEN e.end_t END),0)
		FROM pm_event e WHERE e.series<>'' GROUP BY e.series ORDER BY e.series`)
	if err != nil {
		return nil, err
	}
	out := []PMSeriesStats{}
	idx := map[string]int{}
	for rows.Next() {
		var x PMSeriesStats
		if err := rows.Scan(&x.Series, &x.Events, &x.Closed, &x.First, &x.Last); err != nil {
			rows.Close()
			return nil, err
		}
		idx[x.Series] = len(out)
		out = append(out, x)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	if len(hasPrice) > 0 && len(out) > 0 {
		mRows, err := s.db.QueryContext(ctx, `SELECT e.series, e.id, COALESCE(json_extract(m.data,'$.tokens[0]'),'')
			FROM pm_market m JOIN pm_event e ON e.id=m.event_id WHERE e.series<>''`)
		if err == nil {
			countedEvent := map[string]bool{}
			for mRows.Next() {
				var ser, eid, tok string
				if mRows.Scan(&ser, &eid, &tok) == nil && hasPrice[tok] && !countedEvent[eid] {
					countedEvent[eid] = true
					if i, ok := idx[ser]; ok {
						out[i].WithHist++
					}
				}
			}
			mRows.Close()
		}
	}

	wins, err := s.db.QueryContext(ctx, `SELECT e.series, SUM(m.winner>=0), SUM(m.winner=0) FROM pm_market m JOIN pm_event e ON e.id=m.event_id
		WHERE e.series<>'' AND m.closed=1 GROUP BY e.series`)
	if err != nil {
		return nil, err
	}
	defer wins.Close()
	for wins.Next() {
		var series string
		var res, first int
		if err := wins.Scan(&series, &res, &first); err != nil {
			return nil, err
		}
		if i, ok := idx[series]; ok {
			out[i].Resolved, out[i].FirstWin = res, first
		}
	}
	return out, wins.Err()
}

func (s *Store) SavePMPrices(ctx context.Context, token string, pts []ds.PricePoint) error {
	if len(pts) == 0 {
		return nil
	}
	dedup := make([]ds.PricePoint, 0, len(pts))
	pos := make(map[int64]int, len(pts))
	for _, p := range pts {
		if idx, ok := pos[p.T]; ok {
			dedup[idx] = p
		} else {
			pos[p.T] = len(dedup)
			dedup = append(dedup, p)
		}
	}

	s.duckWriteMu.Lock()
	defer s.duckWriteMu.Unlock()

	tx, err := s.duck.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	const chunk = 600
	for i := 0; i < len(dedup); i += chunk {
		part := dedup[i:min(i+chunk, len(dedup))]
		var sb strings.Builder
		sb.WriteString(`INSERT INTO pm_price(token,t,p) VALUES `)
		args := make([]any, 0, len(part)*3)
		for j, p := range part {
			if j > 0 {
				sb.WriteByte(',')
			}
			sb.WriteString(`(?,?,?)`)
			args = append(args, token, p.T, p.P)
		}
		sb.WriteString(` ON CONFLICT(token,t) DO UPDATE SET p=excluded.p`)
		if _, err := tx.ExecContext(ctx, sb.String(), args...); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) PMPrices(ctx context.Context, token string, from, to int64) ([]ds.PricePoint, error) {
	if to == 0 {
		to = 1 << 62
	}
	rows, err := s.duckRead.QueryContext(ctx, `SELECT t, p FROM pm_price WHERE token=? AND t>=? AND t<=? ORDER BY t`, token, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ds.PricePoint{}
	for rows.Next() {
		var p ds.PricePoint
		if err := rows.Scan(&p.T, &p.P); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) HasPMPrices(ctx context.Context, token string) (bool, error) {
	var n int
	err := s.duckRead.QueryRowContext(ctx, `SELECT COUNT(*) FROM (SELECT 1 FROM pm_price WHERE token=? LIMIT 1) t`, token).Scan(&n)
	return n > 0, err
}

func (s *Store) PMUnresolved(ctx context.Context, series string, from, now int64, limit int) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT e.slug FROM pm_event e WHERE e.series=? AND e.end_t>=? AND (
		(e.closed=0 AND e.end_t<?) OR (e.closed=1 AND e.price_to_beat=0)
		OR EXISTS(SELECT 1 FROM pm_market m WHERE m.event_id=e.id AND m.closed=1 AND m.winner<0))
		ORDER BY e.end_t DESC LIMIT ?`, series, from, now, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var x string
		if err := rows.Scan(&x); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

func (s *Store) WatchPM(ctx context.Context, slug string, now time.Time) error {
	return pmSimDB{s.db}.WatchPM(ctx, slug, now)
}

func (q pmSimDB) WatchPM(ctx context.Context, slug string, now time.Time) error {
	_, err := q.db.ExecContext(ctx, `INSERT INTO pm_watch(slug,added_at) VALUES(?,?) ON CONFLICT(slug) DO NOTHING`, slug, ts(now))
	return err
}

func (s *Store) UnwatchPM(ctx context.Context, slug string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM pm_watch WHERE slug=?`, slug)
	return err
}

func (s *Store) PMWatched(ctx context.Context) ([]string, error) {
	rows, err := s.readDB.QueryContext(ctx, `SELECT slug FROM pm_watch ORDER BY added_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var x string
		if err := rows.Scan(&x); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

func (s *Store) PMEventBySlug(ctx context.Context, slug string) (ds.PMEvent, error) {
	return pmSimDB{s.readDB}.PMEventBySlug(ctx, slug)
}

func (q pmSimDB) PMEventBySlug(ctx context.Context, slug string) (ds.PMEvent, error) {
	evs, err := q.pmEvents(ctx, PMEventQuery{Slug: slug, Limit: 1})
	if err != nil {
		return ds.PMEvent{}, err
	}
	if len(evs) == 0 {
		return ds.PMEvent{}, sql.ErrNoRows
	}
	return evs[0], nil
}
