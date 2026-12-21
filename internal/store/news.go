package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	ds "market-thermometer/internal/datasource"
)

type NewsRetention struct {
	DefaultDays      int `json:"defaultDays" yaml:"default_days"`
	ImportantDays    int `json:"importantDays" yaml:"important_days"`
	AnnouncementDays int `json:"announcementDays" yaml:"announcement_days"`
}

func DefaultNewsRetention() NewsRetention {
	return NewsRetention{DefaultDays: 7, ImportantDays: 365, AnnouncementDays: 365}
}

type NewsRecord struct {
	ds.NewsItem
	Sources []string `json:"sources"`
	// V11：Read 已读（显式标记、早于“全部已读”水位、超过 24 小时或无关的 0 级公告都算已读）；
	// Mine 关联自选或持仓；Names 关联证券代码 → 名称（web 层填充）。
	Read  bool              `json:"read"`
	Mine  bool              `json:"mine"`
	Names map[string]string `json:"names,omitempty"`
	// v4 P10：AI 摘要与影响判断（同簇任意来源已有的摘要）；没有摘要为 nil。是否展示由 web 层按 AI 开关决定。
	AI *NewsAIDigest `json:"ai,omitempty"`
}

type NewsQuery struct {
	Since         int64
	SinceTS       int64
	After         int64
	AfterID       string
	Before        int64
	BeforeID      string
	Limit         int
	Codes         []string
	Watched       bool
	MinImportance int
	Market        string
	Kind          string
	Collapse      string
	// V11 资讯页：Category 为分类或 mine（与我相关）；HideNoise 隐藏与我无关的 0 级公告（“全部”视图）；
	// Q 搜索标题与正文；Unread 只看未读；Now 计算未读窗口用（0 取当前时间）。
	Category  string
	HideNoise bool
	Q         string
	Unread    bool
	Now       int64
	IDs       []string // 按 id 精确查找（资讯详情深链）
	Sources   []string // 只看这些来源
}

func (s *Store) migrateNews() error {
	_, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS news_item (
 id TEXT PRIMARY KEY, source TEXT NOT NULL, ts INTEGER NOT NULL, title TEXT NOT NULL,
 content TEXT NOT NULL, url TEXT NOT NULL, codes TEXT NOT NULL, tags TEXT NOT NULL,
 importance INTEGER NOT NULL DEFAULT 0, cluster_id TEXT NOT NULL, market TEXT NOT NULL,
 first_seen INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS news_item_ts ON news_item(ts);
CREATE INDEX IF NOT EXISTS news_item_importance ON news_item(importance);
CREATE INDEX IF NOT EXISTS news_item_cluster ON news_item(cluster_id);
	CREATE INDEX IF NOT EXISTS news_item_first_seen ON news_item(first_seen);
	CREATE TABLE IF NOT EXISTS news_code (code TEXT NOT NULL, market TEXT NOT NULL DEFAULT '', id TEXT NOT NULL, ts INTEGER NOT NULL, PRIMARY KEY(code,id));
CREATE INDEX IF NOT EXISTS news_code_ts ON news_code(code,ts);`)
	if err != nil {
		return err
	}
	if _, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS news_llm_usage (day TEXT PRIMARY KEY, calls INTEGER NOT NULL DEFAULT 0)`); err != nil {
		return err
	}
	if err := s.migrateNewsLLMColumns(); err != nil {
		return err
	}
	if err := s.migrateNewsAIColumns(); err != nil {
		return err
	}
	rows, err := s.db.Query(`PRAGMA table_info(news_code)`)
	if err != nil {
		return err
	}
	hasMarket := false
	for rows.Next() {
		var cid, notnull, pk int
		var name, typ string
		var def any
		if err := rows.Scan(&cid, &name, &typ, &notnull, &def, &pk); err != nil {
			rows.Close()
			return err
		}
		if name == "market" {
			hasMarket = true
		}
	}
	rows.Close()
	if !hasMarket {
		if _, err := s.db.Exec(`ALTER TABLE news_code ADD COLUMN market TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
	}
	if err := s.migrateNewsItemCodes(); err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM news_code WHERE code LIKE '%BK%'`); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE OR IGNORE news_code SET market=substr(code,1,2), code=substr(code,3) WHERE length(code)=8 AND substr(code,1,2) IN ('sh','sz','bj')`); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE news_code SET market=CASE WHEN code LIKE '6%' THEN 'sh' WHEN code LIKE '4%' OR code LIKE '8%' OR code LIKE '92%' THEN 'bj' ELSE 'sz' END WHERE length(code)=6 AND code NOT GLOB '*[^0-9]*'`); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM news_code WHERE (length(code)=8 AND substr(code,1,2) IN ('sh','sz','bj')) OR length(code)<>6 OR code GLOB '*[^0-9]*'`); err != nil {
		return err
	}
	return tx.Commit()
}

// migrateNewsLLMColumns 为 news_item 增加 LLM 标签列（只加列，旧库兼容，幂等）。
func (s *Store) migrateNewsLLMColumns() error {
	rows, err := s.db.Query(`PRAGMA table_info(news_item)`)
	if err != nil {
		return err
	}
	has := map[string]bool{}
	for rows.Next() {
		var cid, notnull, pk int
		var name, typ string
		var def any
		if err := rows.Scan(&cid, &name, &typ, &notnull, &def, &pk); err != nil {
			rows.Close()
			return err
		}
		has[name] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, col := range []struct{ name, ddl string }{
		{"llm_sentiment", `ALTER TABLE news_item ADD COLUMN llm_sentiment TEXT NOT NULL DEFAULT ''`},
		{"llm_sectors", `ALTER TABLE news_item ADD COLUMN llm_sectors TEXT NOT NULL DEFAULT '[]'`},
		{"llm_confidence", `ALTER TABLE news_item ADD COLUMN llm_confidence REAL NOT NULL DEFAULT 0`},
	} {
		if !has[col.name] {
			if _, err := s.db.Exec(col.ddl); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Store) SaveNews(ctx context.Context, items []ds.NewsItem) (int, error) {
	changed, err := s.SaveNewsChanges(ctx, items)
	return len(changed), err
}

// SaveNewsChanges 返回首次插入或重要度上升的条目，供实时推送使用。
func (s *Store) SaveNewsChanges(ctx context.Context, items []ds.NewsItem) ([]ds.NewsItem, error) {
	if len(items) == 0 {
		return nil, nil
	}
	// 行业板块名必须在开事务之前取：主库是单连接，事务内再查会自锁。
	industry := s.newsIndustryNames(ctx)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	changed := []ds.NewsItem{}
	for _, item := range items {
		if item.ID == "" || item.Source == "" || item.TS <= 0 {
			continue
		}
		item.Title = trimNewsText(item.Title, 4000)
		item.Content = trimNewsText(item.Content, 4000)
		item.URL = safeNewsURL(item.URL)
		if item.Market == "" {
			item.Market = "global"
		}
		if item.FirstSeen == 0 {
			item.FirstSeen = item.TS
		}
		item.Codes = canonicalNewsCodes(item.Codes)
		item.Tags = uniqueStrings(item.Tags)
		var oldTS, oldImportance, oldFirstSeen int64
		var oldTitle, oldContent, oldURL, oldCodes, oldTags, oldCluster, oldMarket, oldSectors string
		row := tx.QueryRowContext(ctx, `SELECT ts,title,content,url,codes,tags,importance,cluster_id,market,first_seen,llm_sectors FROM news_item WHERE id=?`, item.ID)
		queryErr := row.Scan(&oldTS, &oldTitle, &oldContent, &oldURL, &oldCodes, &oldTags, &oldImportance, &oldCluster, &oldMarket, &oldFirstSeen, &oldSectors)
		isNew := queryErr == sql.ErrNoRows
		if queryErr != nil && !isNew {
			return nil, queryErr
		}
		if !isNew {
			var oldCodeList, oldTagList []string
			_ = json.Unmarshal([]byte(oldCodes), &oldCodeList)
			_ = json.Unmarshal([]byte(oldTags), &oldTagList)
			item.Codes = uniqueStrings(append(oldCodeList, item.Codes...))
			item.Tags = uniqueStrings(append(oldTagList, item.Tags...))
			item.TS, item.FirstSeen = oldTS, oldFirstSeen
			item.Importance = maxInt(int(oldImportance), clampImportance(item.Importance))
			if oldCluster != "" {
				item.ClusterID = oldCluster
			}
			if item.Title == "" {
				item.Title = oldTitle
			}
			if item.Content == "" {
				item.Content = oldContent
			}
			if item.URL == "" {
				item.URL = oldURL
			}
			if item.Market == "" {
				item.Market = oldMarket
			}
			if len(item.LLMsectors) == 0 {
				_ = json.Unmarshal([]byte(oldSectors), &item.LLMsectors)
			}
		}
		// V11：分类在合并标签与代码之后计算（重复抓取补上公告标签时会改判）。
		item.Category = ClassifyNews(item, industry)
		codes, _ := json.Marshal(item.Codes)
		tags, _ := json.Marshal(item.Tags)
		_, err = tx.ExecContext(ctx, `INSERT INTO news_item(id,source,ts,title,content,url,codes,tags,importance,cluster_id,market,first_seen,category)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET source=excluded.source,title=excluded.title,content=excluded.content,url=excluded.url,codes=excluded.codes,tags=excluded.tags,importance=excluded.importance,cluster_id=excluded.cluster_id,market=excluded.market,category=excluded.category`,
			item.ID, item.Source, item.TS, item.Title, item.Content, item.URL, string(codes), string(tags), clampImportance(item.Importance), item.ClusterID, item.Market, item.FirstSeen, item.Category)
		if err != nil {
			return nil, err
		}
		for _, code := range canonicalNewsCodes(item.Codes) {
			if _, err = tx.ExecContext(ctx, `INSERT INTO news_code(code,market,id,ts) VALUES(?,?,?,?) ON CONFLICT(code,id) DO UPDATE SET market=excluded.market,ts=excluded.ts`, code, codeMarket(code), item.ID, item.TS); err != nil {
				return nil, err
			}
		}
		if isNew || item.Importance > int(oldImportance) {
			item.Sources = []string{item.Source}
			changed = append(changed, item)
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	// v7 N2b：这一批里新到或改过关联代码的资讯，重算是否因模拟盘持仓而与我相关（事务已提交，主库单连接不自锁）。
	ids := make([]string, 0, len(items))
	for _, item := range items {
		if item.ID != "" {
			ids = append(ids, item.ID)
		}
	}
	s.refreshNewsMineHeldAfter(ctx, ids)
	return changed, nil
}

func (s *Store) News(ctx context.Context, q NewsQuery) ([]NewsRecord, error) {
	if q.Limit <= 0 || q.Limit > 500 {
		if q.Limit <= 0 {
			q.Limit = 50
		} else {
			q.Limit = 500
		}
	}
	// 已读判定的时间下限直接拼进 SQL（服务端算出的整数，不来自请求），避免折叠查询里参数顺序错位。
	readFloor := s.newsReadFloor(ctx, q.Now)
	where := []string{"1=1"}
	args := []any{}
	if q.Since > 0 {
		where = append(where, "n.first_seen>=?")
		args = append(args, q.Since)
	}
	if q.SinceTS > 0 {
		where = append(where, "n.ts>=?")
		args = append(args, q.SinceTS)
	}
	if q.After > 0 {
		where = append(where, "(n.first_seen>? OR (n.first_seen=? AND n.id>?))")
		args = append(args, q.After, q.After, q.AfterID)
	}
	if q.MinImportance > 0 {
		where = append(where, "n.importance>=?")
		args = append(args, q.MinImportance)
	}
	if q.Market != "" {
		where = append(where, "n.market=?")
		args = append(args, q.Market)
	}
	if q.Kind == "flash" {
		where = append(where, `(n.tags NOT LIKE '%"announcement"%' OR n.importance>=2 OR `+newsMineSQL+`)`)
	} else if q.Kind == "announcement" {
		where = append(where, `n.tags LIKE '%"announcement"%'`)
	}
	if len(q.Codes) > 0 {
		q.Codes = canonicalNewsCodes(q.Codes)
		ph := strings.TrimSuffix(strings.Repeat("?,", len(q.Codes)), ",")
		where = append(where, "EXISTS (SELECT 1 FROM news_code c WHERE c.id=n.id AND c.code IN ("+ph+"))")
		for _, code := range q.Codes {
			args = append(args, code)
		}
	}
	if sources := cleanNewsIDs(q.Sources); len(sources) > 0 {
		where = append(where, "n.source IN ("+strings.TrimSuffix(strings.Repeat("?,", len(sources)), ",")+")")
		for _, source := range sources {
			args = append(args, source)
		}
	}
	if ids := cleanNewsIDs(q.IDs); len(ids) > 0 {
		where = append(where, "n.id IN ("+strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")+")")
		for _, id := range ids {
			args = append(args, id)
		}
	}
	if q.Watched || q.Category == NewsCatMine {
		where = append(where, newsMineFilterSQL)
	} else if IsNewsCategory(q.Category) {
		where = append(where, "n.category=?")
		args = append(args, q.Category)
	}
	if q.HideNoise {
		where = append(where, "NOT "+newsNoiseSQL)
	}
	if term := newsSearchTerm(q.Q); term != "" {
		where = append(where, `(n.title LIKE ? ESCAPE '\' OR n.content LIKE ? ESCAPE '\')`)
		args = append(args, term, term)
	}
	if q.Unread {
		where = append(where, "NOT "+newsReadSQL(readFloor))
	}
	beforeWhere := ""
	beforeArgs := []any{}
	if q.Before > 0 {
		if q.BeforeID != "" {
			beforeWhere = " AND (ts<? OR (ts=? AND id<?))"
			beforeArgs = []any{q.Before, q.Before, q.BeforeID}
		} else {
			beforeWhere = " AND ts<?"
			beforeArgs = []any{q.Before}
		}
	}
	order := "n.ts DESC,n.id DESC"
	if q.Since > 0 || q.After > 0 {
		order = "n.first_seen ASC,n.id ASC"
	}
	collapse := q.Collapse == "cluster" && q.Since == 0 && q.After == 0
	cols := `n.id,n.source,n.ts,n.title,n.content,n.url,n.codes,n.tags,n.importance,n.cluster_id,n.market,n.first_seen,n.llm_sentiment,n.llm_sectors,n.llm_confidence,n.category,` +
		newsReadSQL(readFloor) + `,` + newsMineSQL + `,` + newsDigestSQL
	query := `SELECT ` + cols + `
FROM news_item n WHERE ` + strings.Join(where, " AND ")
	if collapse {
		// v4 P18（复评 P2-4）：以前用窗口函数给整张表的每个簇排名再取前 N（每次都扫全表，50 条要 100ms 以上）。
		// 现在按时间倒序分批扫，每个簇第一次出现的那条就是它的最新一条（与原来 rn=1 同一口径），凑够 N 个簇就停。
		ids, err := s.newsCollapsedIDs(ctx, strings.Join(where, " AND "), args, q)
		if err != nil {
			return nil, err
		}
		if len(ids) == 0 {
			return []NewsRecord{}, nil
		}
		query += ` AND n.id IN (` + strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",") + `)`
		args = append(args, ids...)
	} else {
		query += beforeWhere
		args = append(args, beforeArgs...)
	}
	query += ` ORDER BY ` + order + ` LIMIT ?`
	args = append(args, q.Limit)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []NewsRecord{}
	for rows.Next() {
		var item ds.NewsItem
		var codes, tags, llmSectors, digest string
		var read, mine bool
		if err := rows.Scan(&item.ID, &item.Source, &item.TS, &item.Title, &item.Content, &item.URL, &codes, &tags, &item.Importance, &item.ClusterID, &item.Market, &item.FirstSeen, &item.LLMSentiment, &llmSectors, &item.LLMConfidence, &item.Category, &read, &mine, &digest); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(codes), &item.Codes)
		_ = json.Unmarshal([]byte(tags), &item.Tags)
		_ = json.Unmarshal([]byte(llmSectors), &item.LLMsectors)
		out = append(out, NewsRecord{NewsItem: item, Read: read, Mine: mine, AI: parseNewsDigest(digest)})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := s.fillNewsSources(ctx, out); err != nil {
		return nil, err
	}
	return out, nil
}

// NewsByIDs 按 id 取资讯（含已读与“与我相关”标记）。
func (s *Store) NewsByIDs(ctx context.Context, ids []string) ([]NewsRecord, error) {
	ids = cleanNewsIDs(ids)
	if len(ids) == 0 {
		return []NewsRecord{}, nil
	}
	return s.News(ctx, NewsQuery{IDs: ids, Limit: len(ids)})
}

func (s *Store) SecurityNews(ctx context.Context, code string, limit int) ([]NewsRecord, error) {
	return s.News(ctx, NewsQuery{Codes: []string{code}, Limit: limit})
}

// KeyNews 返回时间窗内 importance>=2 的簇主条目（与 collapse=cluster 同一排名口径），
// 按「关联自选或持仓优先 → 重要度降序 → 时间降序」排序，供盘后简报「当日关键新闻」。
func (s *Store) KeyNews(ctx context.Context, fromTS, toTS int64, limit int) ([]NewsRecord, error) {
	if limit <= 0 || limit > 50 {
		limit = 10
	}
	query := `WITH ranked AS (
 SELECT n.*, ROW_NUMBER() OVER (PARTITION BY COALESCE(NULLIF(n.cluster_id,''),n.id) ORDER BY n.ts DESC,n.id DESC) AS rn
 FROM news_item n WHERE n.importance>=2 AND n.ts>=? AND n.ts<=?
)
SELECT n.id,n.source,n.ts,n.title,n.content,n.url,n.codes,n.tags,n.importance,n.cluster_id,n.market,n.first_seen
FROM ranked n WHERE n.rn=1
ORDER BY (EXISTS (SELECT 1 FROM news_code c JOIN stock_watch w ON w.code=c.code WHERE c.id=n.id) OR EXISTS (SELECT 1 FROM news_code c JOIN portfolio_item p ON p.code=c.code WHERE c.id=n.id)) DESC, n.importance DESC, n.ts DESC, n.id DESC
LIMIT ?`
	rows, err := s.db.QueryContext(ctx, query, fromTS, toTS, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []NewsRecord{}
	for rows.Next() {
		var item ds.NewsItem
		var codes, tags string
		if err := rows.Scan(&item.ID, &item.Source, &item.TS, &item.Title, &item.Content, &item.URL, &codes, &tags, &item.Importance, &item.ClusterID, &item.Market, &item.FirstSeen); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(codes), &item.Codes)
		_ = json.Unmarshal([]byte(tags), &item.Tags)
		out = append(out, NewsRecord{NewsItem: item})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := s.fillNewsSources(ctx, out); err != nil {
		return nil, err
	}
	return out, nil
}

// fillNewsSources 批量补齐簇来源列表（一次查询，避免 N+1）。
func (s *Store) fillNewsSources(ctx context.Context, out []NewsRecord) error {
	clusterIDs := []string{}
	seenClusters := map[string]bool{}
	for _, item := range out {
		if item.ClusterID != "" && !seenClusters[item.ClusterID] {
			seenClusters[item.ClusterID] = true
			clusterIDs = append(clusterIDs, item.ClusterID)
		}
	}
	if len(clusterIDs) == 0 {
		return nil
	}
	ph := strings.TrimSuffix(strings.Repeat("?,", len(clusterIDs)), ",")
	clusterArgs := make([]any, len(clusterIDs))
	for i, id := range clusterIDs {
		clusterArgs[i] = id
	}
	rows, err := s.db.QueryContext(ctx, `SELECT cluster_id,source FROM news_item WHERE cluster_id IN (`+ph+`) GROUP BY cluster_id,source ORDER BY cluster_id,source`, clusterArgs...)
	if err != nil {
		return err
	}
	defer rows.Close()
	byCluster := map[string][]string{}
	for rows.Next() {
		var cluster, source string
		if err := rows.Scan(&cluster, &source); err != nil {
			return err
		}
		byCluster[cluster] = append(byCluster[cluster], source)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for i := range out {
		out[i].Sources = byCluster[out[i].ClusterID]
	}
	return nil
}

// SaveNewsLLMTag 写入 LLM 标签（只更新标签列，不触碰新闻正文与重要度）。
func (s *Store) SaveNewsLLMTag(ctx context.Context, id, sentiment string, sectors []string, confidence float64) error {
	raw, err := json.Marshal(sectors)
	if err != nil {
		return err
	}
	// V11：板块标签晚于入库到达；规则里只有“市场”排在“行业”之后，所以带板块的“市场”条目改判为“行业”。
	hasSectors := 0
	if len(sectors) > 0 {
		hasSectors = 1
	}
	_, err = s.db.ExecContext(ctx, `UPDATE news_item SET llm_sentiment=?, llm_sectors=?, llm_confidence=?,
		category=CASE WHEN category=? AND ?=1 THEN ? ELSE category END WHERE id=?`, sentiment, string(raw), confidence, NewsCatMarket, hasSectors, NewsCatIndustry, id)
	return err
}

// NewsLLMSentiment 返回已有标签的情感（空串为未标注），供跳过重复模型调用。
func (s *Store) NewsLLMSentiment(ctx context.Context, id string) (string, error) {
	var sentiment string
	err := s.db.QueryRowContext(ctx, `SELECT llm_sentiment FROM news_item WHERE id=?`, id).Scan(&sentiment)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return sentiment, err
}

// TakeNewsLLMQuota 原子领取当日一次调用额度；达到上限返回 false。计数存库，跨进程重启不重置。
func (s *Store) TakeNewsLLMQuota(ctx context.Context, day string, limit int) (bool, error) {
	if limit <= 0 {
		return false, nil
	}
	res, err := s.db.ExecContext(ctx, `INSERT INTO news_llm_usage(day,calls) VALUES(?,1) ON CONFLICT(day) DO UPDATE SET calls=calls+1 WHERE calls<?`, day, limit)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

func (s *Store) CleanupNews(ctx context.Context, now time.Time, retention NewsRetention, batch int) (int64, error) {
	if retention.DefaultDays <= 0 {
		retention = DefaultNewsRetention()
	}
	if batch <= 0 {
		batch = 500
	}
	if err := s.cleanupNewsRead(ctx, now); err != nil {
		return 0, err
	}
	cutoff := now.UnixMilli() - int64(retention.DefaultDays)*24*60*60*1000
	importantCutoff := now.UnixMilli() - int64(maxInt(retention.ImportantDays, retention.DefaultDays))*24*60*60*1000
	announcementCutoff := now.UnixMilli() - int64(maxInt(retention.AnnouncementDays, retention.DefaultDays))*24*60*60*1000
	var total int64
	for {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return total, err
		}
		rows, err := tx.QueryContext(ctx, `SELECT n.id FROM news_item n
WHERE (n.source IN ('eastmoney_notice','okx_announce','cninfo_notice') AND n.ts<?)
   OR (n.importance>=2 AND n.ts<?)
   OR (n.importance<2 AND n.source NOT IN ('eastmoney_notice','okx_announce','cninfo_notice') AND n.ts<?
   AND NOT EXISTS (SELECT 1 FROM news_code c JOIN stock_watch w ON w.code=c.code WHERE c.id=n.id)
   AND NOT EXISTS (SELECT 1 FROM news_code c JOIN portfolio_item p ON p.code=c.code WHERE c.id=n.id))
   OR (n.importance<2 AND n.source NOT IN ('eastmoney_notice','okx_announce','cninfo_notice') AND n.ts<?
   AND (EXISTS (SELECT 1 FROM news_code c JOIN stock_watch w ON w.code=c.code WHERE c.id=n.id)
     OR EXISTS (SELECT 1 FROM news_code c JOIN portfolio_item p ON p.code=c.code WHERE c.id=n.id))) LIMIT ?`, announcementCutoff, importantCutoff, cutoff, importantCutoff, batch)
		if err != nil {
			tx.Rollback()
			return total, err
		}
		ids := []string{}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				tx.Rollback()
				return total, err
			}
			ids = append(ids, id)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			tx.Rollback()
			return total, err
		}
		rows.Close()
		if len(ids) == 0 {
			tx.Rollback()
			return total, nil
		}
		ph := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
		deleteArgs := make([]any, len(ids))
		for i, id := range ids {
			deleteArgs[i] = id
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM news_code WHERE id IN (`+ph+`)`, deleteArgs...); err != nil {
			tx.Rollback()
			return total, err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM news_item WHERE id IN (`+ph+`)`, deleteArgs...); err != nil {
			tx.Rollback()
			return total, err
		}
		if err := tx.Commit(); err != nil {
			return total, err
		}
		total += int64(len(ids))
		if len(ids) < batch {
			return total, nil
		}
	}
}

func trimNewsText(value string, max int) string {
	value = strings.TrimSpace(value)
	runes := []rune(value)
	if len(runes) > max {
		return string(runes[:max])
	}
	return value
}

func codeMarket(code string) string {
	if strings.HasPrefix(code, "6") {
		return "sh"
	}
	if strings.HasPrefix(code, "4") || strings.HasPrefix(code, "8") || strings.HasPrefix(code, "92") {
		return "bj"
	}
	return "sz"
}

// CanonicalNewsCodes 是资讯关联代码的规范写法（去 sh/sz/bj 前缀，只留 6 位数字，去重），与入库时同一规则。
func CanonicalNewsCodes(codes []string) []string { return canonicalNewsCodes(codes) }

func canonicalNewsCodes(codes []string) []string {
	out := make([]string, 0, len(codes))
	for _, code := range codes {
		code = strings.TrimSpace(code)
		if len(code) == 8 && (strings.HasPrefix(code, "sh") || strings.HasPrefix(code, "sz") || strings.HasPrefix(code, "bj")) {
			code = code[2:]
		}
		if len(code) == 6 && allDigits(code) {
			out = append(out, code)
		}
	}
	return uniqueStrings(out)
}
func allDigits(value string) bool {
	for _, r := range value {
		if r < '0' || r > '9' {
			return false
		}
	}
	return value != ""
}

func (s *Store) migrateNewsItemCodes() error {
	var done string
	if err := s.db.QueryRow(`SELECT value FROM meta WHERE key='news_item_codes_v2'`).Scan(&done); err == nil && done == "1" {
		var pending int
		if err := s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM news_item WHERE codes GLOB '*[A-Za-z]*')`).Scan(&pending); err == nil && pending == 0 {
			return nil
		}
	}
	rows, err := s.db.Query(`SELECT id,codes FROM news_item`)
	if err != nil {
		return err
	}
	type itemCodes struct{ id, raw string }
	var items []itemCodes
	for rows.Next() {
		var item itemCodes
		if err := rows.Scan(&item.id, &item.raw); err != nil {
			rows.Close()
			return err
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, item := range items {
		var codes []string
		_ = json.Unmarshal([]byte(item.raw), &codes)
		canonical, _ := json.Marshal(canonicalNewsCodes(codes))
		if _, err := tx.Exec(`UPDATE news_item SET codes=? WHERE id=?`, string(canonical), item.id); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`INSERT INTO meta(key,value) VALUES('news_item_codes_v2','1') ON CONFLICT(key) DO UPDATE SET value=excluded.value`); err != nil {
		return err
	}
	return tx.Commit()
}
func safeNewsURL(value string) string {
	if strings.HasPrefix(value, "http://") || strings.HasPrefix(value, "https://") {
		return value
	}
	return ""
}
func clampImportance(v int) int {
	if v < 0 {
		return 0
	}
	if v > 3 {
		return 3
	}
	return v
}
func uniqueStrings(values []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(values))
	for _, v := range values {
		if v != "" && !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}
func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// MaxNewsImportance 返回时间窗 [fromMS, toMS] 内关联该证券的新闻 / 公告最高重要度；没有新闻时为 0。只读本地库。
func (s *Store) MaxNewsImportance(ctx context.Context, code string, fromMS, toMS int64) (int, error) {
	codes := canonicalNewsCodes([]string{code})
	if len(codes) == 0 {
		return 0, nil
	}
	var v int
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(n.importance),0) FROM news_code c JOIN news_item n ON n.id=c.id
		WHERE c.code=? AND c.ts>=? AND c.ts<=?`, codes[0], fromMS, toMS).Scan(&v)
	return v, err
}

// newsCollapseBatch 是按簇合并时第一批扫的行数下限（簇的平均条数不大，一两批就够；之后每批放大 4 倍）。
const newsCollapseBatch = 200

// newsCollapsedIDs 按 ts、id 倒序扫满足 where 的资讯，每个簇（cluster_id，没有就按自身 id）只留第一次遇到的那条——
// 也就是簇里最新的一条，与 ROW_NUMBER() OVER (PARTITION BY 簇 ORDER BY ts DESC,id DESC)=1 同一口径；
// 翻页游标（before）比的是这条代表的时间：簇里更新的一条在游标之前已经出现过，这个簇就不再出现。凑够 q.Limit 个就停。
func (s *Store) newsCollapsedIDs(ctx context.Context, where string, whereArgs []any, q NewsQuery) ([]any, error) {
	batch := max(newsCollapseBatch, q.Limit*3)
	seen := map[string]bool{}
	ids := make([]any, 0, q.Limit)
	var lastTS int64
	lastID := ""
	for {
		query := `SELECT n.id, n.ts, COALESCE(NULLIF(n.cluster_id,''),n.id) FROM news_item n WHERE ` + where
		args := append([]any(nil), whereArgs...)
		if lastID != "" {
			// 等价于 ts<T OR (ts=T AND id<ID)，写成 ts<=T 打头让 ts 索引可以按范围扫
			query += ` AND n.ts<=? AND (n.ts<? OR n.id<?)`
			args = append(args, lastTS, lastTS, lastID)
		}
		query += ` ORDER BY n.ts DESC,n.id DESC LIMIT ?`
		args = append(args, batch)
		rows, err := s.db.QueryContext(ctx, query, args...)
		if err != nil {
			return nil, err
		}
		n := 0
		for rows.Next() {
			var id, key string
			var ts int64
			if err := rows.Scan(&id, &ts, &key); err != nil {
				rows.Close()
				return nil, err
			}
			n++
			lastTS, lastID = ts, id
			if seen[key] {
				continue
			}
			seen[key] = true
			if q.Before > 0 && !(ts < q.Before || (q.BeforeID != "" && ts == q.Before && id < q.BeforeID)) {
				continue
			}
			if len(ids) < q.Limit {
				ids = append(ids, id)
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
		if len(ids) >= q.Limit || n < batch {
			return ids, nil
		}
		// 条件很稀（例如“与我相关”一万多条里只有几十条）时一批批地扫要几十个来回：每批放大 4 倍，几次就扫完。
		batch *= 4
	}
}
