package store

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	ds "market-thermometer/internal/datasource"
)

// V11 资讯已读状态与分类计数（方案 9.3）。
//
// 已读按“同一事件”（簇键 COALESCE(NULLIF(cluster_id,''),id)，与列表折叠同一口径）记录在 news_read；
// 未读只在最近 24 小时内计算：更早的资讯、早于“全部已读”水位的资讯、与我无关的 0 级公告（全市场公告的长尾）一律算已读，
// 这样首次部署或隔几天再打开时，未读数不会是几千条。

// NewsUnreadWindow 是计算未读的时间窗。
const NewsUnreadWindow = 24 * time.Hour

const newsReadWatermarkKey = "news_read_watermark"

// newsMineSQL：关联自选或持仓（查询时求交集，不落库）。
// v7 N2b：另加模拟盘持仓（news_mine_held，场内基金只收带它名称或代码的资讯，见 news_mine_held.go）。
const newsMineSQL = `(EXISTS (SELECT 1 FROM news_code c JOIN stock_watch w ON w.code=c.code WHERE c.id=n.id) OR EXISTS (SELECT 1 FROM news_code c JOIN portfolio_item p ON p.code=c.code WHERE c.id=n.id) OR EXISTS (SELECT 1 FROM news_mine_held h WHERE h.id=n.id))`

// newsMineFilterSQL 与 newsMineSQL 同一口径（关联代码在自选或持仓里），写成不相关子查询：SQLite 只算一次结果集，
// 每行只做一次查找；作筛选条件时比逐行执行两个 EXISTS 快得多（v4 P18：资讯“与我相关”一万多条里只有几十条）。
const newsMineFilterSQL = `(n.id IN (SELECT c.id FROM news_code c WHERE c.code IN (SELECT w.code FROM stock_watch w UNION SELECT p.code FROM portfolio_item p)) OR n.id IN (SELECT h.id FROM news_mine_held h))`

// newsNoiseSQL：与我无关的 0 级公告。资讯页“全部”里不显示，也不计未读；“公司公告”分类里照常列出（显示为已读）。
const newsNoiseSQL = `(n.importance=0 AND n.category='announcement' AND NOT ` + newsMineSQL + `)`

const newsClusterKeySQL = `COALESCE(NULLIF(n.cluster_id,''),n.id)`

func newsReadSQL(floor int64) string {
	return `(n.first_seen<=` + strconv.FormatInt(floor, 10) + ` OR ` + newsNoiseSQL +
		` OR EXISTS (SELECT 1 FROM news_read r WHERE r.cluster_id=` + newsClusterKeySQL + `))`
}

// newsReadFloor 返回“在此之前一律算已读”的时间（毫秒）：max(全部已读水位, now-24h)。
func (s *Store) newsReadFloor(ctx context.Context, now int64) int64 {
	if now <= 0 {
		now = time.Now().UnixMilli()
	}
	floor := now - NewsUnreadWindow.Milliseconds()
	if raw, err := s.Meta(ctx, newsReadWatermarkKey); err == nil && raw != "" {
		if mark, err := strconv.ParseInt(raw, 10, 64); err == nil && mark > floor {
			floor = mark
		}
	}
	return floor
}

// newsSearchTerm 把搜索词转成 LIKE 模式（转义 % _ \，最长 64 个字）；空串表示不搜索。
func newsSearchTerm(q string) string {
	q = strings.TrimSpace(q)
	if q == "" {
		return ""
	}
	if r := []rune(q); len(r) > 64 {
		q = string(r[:64])
	}
	q = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(q)
	return "%" + q + "%"
}

func (s *Store) migrateNewsCategory() error {
	rows, err := s.db.Query(`PRAGMA table_info(news_item)`)
	if err != nil {
		return err
	}
	has := false
	for rows.Next() {
		var cid, notnull, pk int
		var name, typ string
		var def any
		if err := rows.Scan(&cid, &name, &typ, &notnull, &def, &pk); err != nil {
			rows.Close()
			return err
		}
		if name == "category" {
			has = true
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if !has {
		if _, err := s.db.Exec(`ALTER TABLE news_item ADD COLUMN category TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
	}
	// news_code 主键是 (code,id)，按资讯 id 查关联证券（“与我相关”的 EXISTS 子查询）需要单独的 id 索引，否则每行全表扫。
	if _, err := s.db.Exec(`CREATE INDEX IF NOT EXISTS news_code_id ON news_code(id);
CREATE INDEX IF NOT EXISTS news_item_category ON news_item(category, first_seen);
CREATE TABLE IF NOT EXISTS news_read (cluster_id TEXT PRIMARY KEY, read_at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS news_read_at ON news_read(read_at);`); err != nil {
		return err
	}
	return s.backfillNewsCategory(context.Background())
}

// backfillNewsCategory 给旧库里还没有分类的资讯补分类（幂等：只处理分类为空的行）。
func (s *Store) backfillNewsCategory(ctx context.Context) error {
	industry := s.newsIndustryNames(ctx)
	type row struct {
		id       string
		item     ds.NewsItem
		category string
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id,source,title,content,tags,market,llm_sectors FROM news_item WHERE category=''`)
	if err != nil {
		return err
	}
	pending := []row{}
	for rows.Next() {
		var r row
		var tags, sectors string
		if err := rows.Scan(&r.id, &r.item.Source, &r.item.Title, &r.item.Content, &tags, &r.item.Market, &sectors); err != nil {
			rows.Close()
			return err
		}
		_ = json.Unmarshal([]byte(tags), &r.item.Tags)
		_ = json.Unmarshal([]byte(sectors), &r.item.LLMsectors)
		r.category = ClassifyNews(r.item, industry)
		pending = append(pending, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if len(pending) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.PrepareContext(ctx, `UPDATE news_item SET category=? WHERE id=?`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, r := range pending {
		if _, err := stmt.ExecContext(ctx, r.category, r.id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// MarkNewsRead 把若干条资讯（按 id 或簇 id）所在的事件标为已读，返回新写入的事件数。
func (s *Store) MarkNewsRead(ctx context.Context, ids []string, now time.Time) (int, error) {
	ids = cleanNewsIDs(ids)
	if len(ids) == 0 {
		return 0, nil
	}
	ph := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	args := []any{now.UnixMilli()}
	for range 2 {
		for _, id := range ids {
			args = append(args, id)
		}
	}
	res, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO news_read(cluster_id, read_at)
SELECT DISTINCT `+newsClusterKeySQL+`, ? FROM news_item n WHERE n.id IN (`+ph+`) OR n.cluster_id IN (`+ph+`)`, args...)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	return int(n), err
}

// MarkNewsUnread 撤销已读标记。超过 24 小时的资讯按规则总是已读，撤销对它们没有效果。
func (s *Store) MarkNewsUnread(ctx context.Context, ids []string) error {
	ids = cleanNewsIDs(ids)
	if len(ids) == 0 {
		return nil
	}
	ph := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	args := []any{}
	for range 2 {
		for _, id := range ids {
			args = append(args, id)
		}
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM news_read WHERE cluster_id IN (
SELECT `+newsClusterKeySQL+` FROM news_item n WHERE n.id IN (`+ph+`) OR n.cluster_id IN (`+ph+`))`, args...)
	return err
}

// MarkNewsReadAll 把 before（毫秒，含）之前的资讯标为已读。
// category 为空：整体推进“全部已读”水位（一条 meta 记录）；category 为分类或 mine：只把该分类 24 小时内的事件逐条记已读。
func (s *Store) MarkNewsReadAll(ctx context.Context, before int64, category string, now time.Time) error {
	if before <= 0 || before > now.UnixMilli() {
		before = now.UnixMilli()
	}
	if category == "" || category == "all" {
		current := int64(0)
		if raw, err := s.Meta(ctx, newsReadWatermarkKey); err == nil && raw != "" {
			current, _ = strconv.ParseInt(raw, 10, 64)
		}
		if before <= current {
			return nil
		}
		return s.SetMeta(ctx, newsReadWatermarkKey, strconv.FormatInt(before, 10))
	}
	filter := ""
	args := []any{now.UnixMilli(), before, now.Add(-NewsUnreadWindow).UnixMilli()}
	switch {
	case category == NewsCatMine:
		filter = " AND " + newsMineSQL
	case IsNewsCategory(category):
		filter = " AND n.category=?"
		args = append(args, category)
	default:
		return nil
	}
	_, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO news_read(cluster_id, read_at)
SELECT DISTINCT `+newsClusterKeySQL+`, ? FROM news_item n WHERE n.first_seen<=? AND n.first_seen>?`+filter, args...)
	return err
}

// NewsCount 是一个分类最近 24 小时的事件数（同一事件只算一次）。
type NewsCount struct {
	Total     int `json:"total"`
	Unread    int `json:"unread"`
	Important int `json:"important"` // 重要度 ≥2
	Urgent    int `json:"urgent"`    // 重要度 3
	// UnreadNotable 未读且值得提醒的事件数（重要度 ≥2 或与我相关），顶栏铃铛显示它：
	// 全部未读每天上千条，数字恒为 99+ 就失去了提醒作用。
	UnreadNotable int `json:"unreadNotable"`
}

// NewsCounts 是 GET /api/news/counts 的结果：全部、与我相关、各分类。口径与资讯页“全部”一致（不含与我无关的 0 级公告）。
type NewsCounts struct {
	WindowStart int64                `json:"windowStart"`
	All         NewsCount            `json:"all"`
	Mine        NewsCount            `json:"mine"`
	Categories  map[string]NewsCount `json:"categories"`
	// NotableSince 是 since 之后到达、仍未读且值得提醒（重要度 ≥2 或与我相关）的事件数：顶栏铃铛的数字，
	// 打开通知中心后由前端推进 since（不改变已读状态）。since 为 0 时等于 All.UnreadNotable。
	NotableSince int `json:"notableSince"`
}

func (s *Store) NewsCounts(ctx context.Context, now time.Time, since int64) (NewsCounts, error) {
	windowStart := now.Add(-NewsUnreadWindow).UnixMilli()
	readFloor := s.newsReadFloor(ctx, now.UnixMilli())
	out := NewsCounts{WindowStart: windowStart, Categories: map[string]NewsCount{}}
	for _, c := range NewsCategories {
		out.Categories[c] = NewsCount{}
	}
	// 每行的“与我相关”“已读”只算一次（子查询在 CTE 里），再按需聚合；噪声（与我无关的 0 级公告）不计。
	base := `WITH base AS (
 SELECT ` + newsClusterKeySQL + ` AS k, n.importance AS imp, n.category AS cat, n.first_seen AS fs, ` + newsMineSQL + ` AS mine,
  EXISTS (SELECT 1 FROM news_read r WHERE r.cluster_id=` + newsClusterKeySQL + `) AS marked
 FROM news_item n WHERE n.first_seen>?
), f AS (
 SELECT k, imp, cat, mine, fs, (fs<=` + strconv.FormatInt(readFloor, 10) + ` OR marked) AS rd FROM base WHERE NOT (imp=0 AND cat='announcement' AND NOT mine)
)
SELECT %s COUNT(DISTINCT k), COUNT(DISTINCT CASE WHEN NOT rd THEN k END),
 COUNT(DISTINCT CASE WHEN imp>=2 THEN k END), COUNT(DISTINCT CASE WHEN imp>=3 THEN k END),
 COUNT(DISTINCT CASE WHEN NOT rd AND (imp>=2 OR mine) THEN k END),
 COUNT(DISTINCT CASE WHEN NOT rd AND (imp>=2 OR mine) AND fs>` + strconv.FormatInt(max(since, 0), 10) + ` THEN k END)
FROM f %s`
	var ignore int
	scan := func(row interface{ Scan(...any) error }, c *NewsCount, since *int) error {
		return row.Scan(&c.Total, &c.Unread, &c.Important, &c.Urgent, &c.UnreadNotable, since)
	}
	if err := scan(s.readDB.QueryRowContext(ctx, fmt.Sprintf(base, "", ""), windowStart), &out.All, &out.NotableSince); err != nil {
		return out, err
	}
	if err := scan(s.readDB.QueryRowContext(ctx, fmt.Sprintf(base, "", "WHERE mine"), windowStart), &out.Mine, &ignore); err != nil {
		return out, err
	}
	rows, err := s.readDB.QueryContext(ctx, fmt.Sprintf(base, "cat,", "GROUP BY cat"), windowStart)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var cat string
		var c NewsCount
		if err := rows.Scan(&cat, &c.Total, &c.Unread, &c.Important, &c.Urgent, &c.UnreadNotable, &ignore); err != nil {
			return out, err
		}
		if !IsNewsCategory(cat) {
			cat = NewsCatMarket
		}
		prev := out.Categories[cat]
		out.Categories[cat] = NewsCount{Total: prev.Total + c.Total, Unread: prev.Unread + c.Unread, Important: prev.Important + c.Important, Urgent: prev.Urgent + c.Urgent, UnreadNotable: prev.UnreadNotable + c.UnreadNotable}
	}
	return out, rows.Err()
}

// cleanupNewsRead 删除没用的已读记录：资讯超过 24 小时后总是已读，记录保留 2 天足够。
func (s *Store) cleanupNewsRead(ctx context.Context, now time.Time) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM news_read WHERE read_at<?`, now.Add(-2*NewsUnreadWindow).UnixMilli())
	return err
}

func cleanNewsIDs(ids []string) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id != "" && len(id) <= 256 {
			out = append(out, id)
		}
	}
	out = uniqueStrings(out)
	if len(out) > 500 {
		out = out[:500]
	}
	return out
}
