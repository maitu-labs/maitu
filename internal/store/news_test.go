package store

import (
	"context"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/store/storetest"
)

func TestNewsStorageAndRetention(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "mt.db"), Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	now := time.UnixMilli(2_000_000_000_000)
	items := []ds.NewsItem{
		{ID: "s:a", Source: "sina_724", TS: now.Add(-8 * 24 * time.Hour).UnixMilli(), Title: "普通", Content: "正文", URL: "javascript:bad", Codes: []string{"sh600000"}, Market: "cn"},
		{ID: "s:b", Source: "sina_724", TS: now.Add(-30 * 24 * time.Hour).UnixMilli(), Title: "重要", Importance: 2, ClusterID: "cluster-1", Market: "cn"},
		{ID: "s:c", Source: "eastmoney_notice", TS: now.Add(-200 * 24 * time.Hour).UnixMilli(), Title: "公告", Market: "cn"},
		{ID: "o:b", Source: "okx_announce", TS: now.Add(-30 * 24 * time.Hour).UnixMilli(), Title: "同簇来源", ClusterID: "cluster-1", Market: "crypto"},
	}
	if _, err := st.SaveNews(ctx, items); err != nil {
		t.Fatal(err)
	}
	got, err := st.News(ctx, NewsQuery{Codes: []string{"sh600000"}, Limit: 10})
	if err != nil || len(got) != 1 || got[0].URL != "" {
		t.Fatalf("news query=%+v err=%v", got, err)
	}
	cluster, err := st.News(ctx, NewsQuery{MinImportance: 2, Limit: 10})
	if err != nil || len(cluster) != 1 || len(cluster[0].Sources) != 2 {
		t.Fatalf("cluster sources=%+v err=%v", cluster, err)
	}
	deleted, err := st.CleanupNews(ctx, now, DefaultNewsRetention(), 1)
	if err != nil || deleted != 1 {
		t.Fatalf("deleted=%d err=%v", deleted, err)
	}
	left, err := st.News(ctx, NewsQuery{Limit: 20})
	if err != nil || len(left) != 3 {
		t.Fatalf("remaining=%d err=%v", len(left), err)
	}
}

func TestNewsSaveIsIdempotentAndPreservesClusterImportance(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "mt.db"), Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	ts := time.Now().UnixMilli()
	item := ds.NewsItem{ID: "source:1", Source: "source", TS: ts, Title: "标题", Importance: 3, ClusterID: "cluster-a", Codes: []string{"sh600000"}, FirstSeen: ts, Market: "cn"}
	changed, err := st.SaveNewsChanges(ctx, []ds.NewsItem{item})
	if err != nil || len(changed) != 1 {
		t.Fatalf("first changed=%d err=%v", len(changed), err)
	}
	item.TS += 999999
	item.Importance = 0
	item.ClusterID = "cluster-b"
	item.Tags = []string{"new"}
	changed, err = st.SaveNewsChanges(ctx, []ds.NewsItem{item})
	if err != nil || len(changed) != 0 {
		t.Fatalf("duplicate changed=%d err=%v", len(changed), err)
	}
	got, err := st.News(ctx, NewsQuery{Codes: []string{"600000"}, Limit: 10})
	if err != nil || len(got) != 1 || got[0].Importance != 3 || got[0].ClusterID != "cluster-a" || got[0].TS != ts {
		t.Fatalf("preserved=%+v err=%v", got, err)
	}
}

func TestNewsCompoundCursorAndRetentionDeletesCodes(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "mt.db"), Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	now := time.Now()
	items := []ds.NewsItem{
		{ID: "a", Source: "a", TS: now.Add(-24 * time.Hour).UnixMilli(), FirstSeen: now.UnixMilli(), Title: "a"},
		{ID: "b", Source: "a", TS: now.Add(-24 * time.Hour).UnixMilli(), FirstSeen: now.UnixMilli() + 1, Title: "b"},
	}
	if _, err := st.SaveNews(ctx, items); err != nil {
		t.Fatal(err)
	}
	page, err := st.News(ctx, NewsQuery{Limit: 1})
	if err != nil || len(page) != 1 {
		t.Fatalf("page=%+v err=%v", page, err)
	}
	next, err := st.News(ctx, NewsQuery{Limit: 10, Before: page[0].TS, BeforeID: page[0].ID})
	if err != nil || len(next) != 1 || next[0].ID == page[0].ID {
		t.Fatalf("next=%+v err=%v", next, err)
	}
	old := ds.NewsItem{ID: "old", Source: "a", TS: now.Add(-10 * 24 * time.Hour).UnixMilli(), FirstSeen: now.Add(-10 * 24 * time.Hour).UnixMilli(), Title: "old", Codes: []string{"600000"}}
	if _, err := st.SaveNews(ctx, []ds.NewsItem{old}); err != nil {
		t.Fatal(err)
	}
	if deleted, err := st.CleanupNews(ctx, now, DefaultNewsRetention(), 10); err != nil || deleted != 1 {
		t.Fatalf("deleted=%d err=%v", deleted, err)
	}
	left, err := st.News(ctx, NewsQuery{Codes: []string{"600000"}, Limit: 10})
	if err != nil || len(left) != 0 {
		t.Fatalf("orphan news=%+v err=%v", left, err)
	}
}

func TestNewsSinceOrdersByFirstSeenAndCanCollapseClusters(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "mt.db"), Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	items := []ds.NewsItem{
		{ID: "late", Source: "a", TS: 30, FirstSeen: 3, Title: "late", ClusterID: "c"},
		{ID: "early", Source: "b", TS: 20, FirstSeen: 2, Title: "early", ClusterID: "c"},
	}
	if _, err := st.SaveNews(ctx, items); err != nil {
		t.Fatal(err)
	}
	got, err := st.News(ctx, NewsQuery{Since: 1, Limit: 10, Collapse: "cluster", Kind: "flash"})
	if err != nil || len(got) != 2 || got[0].ID != "early" || got[1].ID != "late" {
		t.Fatalf("since=%+v err=%v", got, err)
	}
}

func TestNewsCollapseBeforeDeduplicatesBeforeApplyingLimit(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "news-collapse.db"), Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	if _, err := st.SaveNews(ctx, []ds.NewsItem{
		{ID: "a-new", Source: "a", TS: 30, Title: "a-new", ClusterID: "cluster-a"},
		{ID: "a-old", Source: "b", TS: 20, Title: "a-old", ClusterID: "cluster-a"},
		{ID: "b", Source: "c", TS: 10, Title: "b", ClusterID: "cluster-b"},
	}); err != nil {
		t.Fatal(err)
	}
	first, err := st.News(ctx, NewsQuery{Limit: 1, Collapse: "cluster"})
	if err != nil || len(first) != 1 || first[0].ID != "a-new" {
		t.Fatalf("first=%+v err=%v", first, err)
	}
	next, err := st.News(ctx, NewsQuery{Limit: 1, Collapse: "cluster", Before: first[0].TS, BeforeID: first[0].ID})
	if err != nil || len(next) != 1 || next[0].ID != "b" {
		t.Fatalf("next=%+v err=%v", next, err)
	}
}

func TestNewsAfterCursorAdvancesWithinSharedFirstSeen(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "news-after.db"), Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	items := []ds.NewsItem{
		{ID: "a", Source: "a", TS: 1, FirstSeen: 100, Title: "a"},
		{ID: "b", Source: "a", TS: 2, FirstSeen: 100, Title: "b"},
		{ID: "c", Source: "a", TS: 3, FirstSeen: 100, Title: "c"},
	}
	if _, err := st.SaveNews(ctx, items); err != nil {
		t.Fatal(err)
	}
	page, err := st.News(ctx, NewsQuery{Since: 100, Limit: 2})
	if err != nil || len(page) != 2 || page[0].ID != "a" || page[1].ID != "b" {
		t.Fatalf("first page=%+v err=%v", page, err)
	}
	next, err := st.News(ctx, NewsQuery{After: page[1].FirstSeen, AfterID: page[1].ID, Limit: 2})
	if err != nil || len(next) != 1 || next[0].ID != "c" {
		t.Fatalf("next page=%+v err=%v", next, err)
	}
}

func TestNewsSinceTSOrdersRecentRowsByTimestamp(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "news-recent-order.db"), Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.SaveNews(context.Background(), []ds.NewsItem{
		{ID: "old-first", Source: "a", TS: 200, FirstSeen: 100, Title: "old-first"},
		{ID: "new-first", Source: "a", TS: 300, FirstSeen: 50, Title: "new-first"},
	}); err != nil {
		t.Fatal(err)
	}
	rows, err := st.News(context.Background(), NewsQuery{SinceTS: 1, Limit: 2})
	if err != nil || len(rows) != 2 || rows[0].ID != "new-first" {
		t.Fatalf("rows=%+v err=%v", rows, err)
	}
}

func TestNewsRetentionProtectsPortfolioCodesForOneYear(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "mt.db"), Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	now := time.Now()
	old := ds.NewsItem{ID: "portfolio-news", Source: "a", TS: now.Add(-30 * 24 * time.Hour).UnixMilli(), FirstSeen: now.Add(-30 * 24 * time.Hour).UnixMilli(), Title: "old", Codes: []string{"600000"}}
	if _, err := st.SaveNews(ctx, []ds.NewsItem{old}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SavePortfolio(ctx, Portfolio{Name: "holdings", Items: []PortfolioItem{{Kind: SecStock, Code: "600000", Weight: 1}}}, now); err != nil {
		t.Fatal(err)
	}
	if deleted, err := st.CleanupNews(ctx, now, DefaultNewsRetention(), 10); err != nil || deleted != 0 {
		t.Fatalf("deleted=%d err=%v", deleted, err)
	}
}

func TestNewsRetentionDeletesProtectedItemsAfterOneYear(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "news-retention-year.db"), Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	now := time.Now()
	old := ds.NewsItem{ID: "portfolio-old", Source: "a", TS: now.Add(-366 * 24 * time.Hour).UnixMilli(), FirstSeen: now.Add(-366 * 24 * time.Hour).UnixMilli(), Title: "old", Codes: []string{"600000"}}
	if _, err := st.SaveNews(ctx, []ds.NewsItem{old}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SavePortfolio(ctx, Portfolio{Name: "holdings", Items: []PortfolioItem{{Kind: SecStock, Code: "600000", Weight: 1}}}, now); err != nil {
		t.Fatal(err)
	}
	if deleted, err := st.CleanupNews(ctx, now, DefaultNewsRetention(), 10); err != nil || deleted != 1 {
		t.Fatalf("deleted=%d err=%v", deleted, err)
	}
}

func TestNewsWatchedFilterMatchesWatchlistAndPortfolio(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "news-watched.db"), Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	if _, err := st.SaveNews(ctx, []ds.NewsItem{
		{ID: "watched", Source: "a", TS: 2, FirstSeen: 2, Title: "watched", Codes: []string{"600000"}},
		{ID: "other", Source: "a", TS: 1, FirstSeen: 1, Title: "other", Codes: []string{"600001"}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.WatchStock(ctx, SecStock, "600000", time.Now()); err != nil {
		t.Fatal(err)
	}
	items, err := st.News(ctx, NewsQuery{Watched: true, Limit: 10})
	if err != nil || len(items) != 1 || items[0].ID != "watched" {
		t.Fatalf("watched=%+v err=%v", items, err)
	}
}

func TestNewsCodeMigrationNormalizesLegacyPrefixesAndDropsBoards(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "mt.db"), Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.db.Exec(`DROP TABLE news_code; CREATE TABLE news_code(code TEXT NOT NULL,id TEXT NOT NULL,ts INTEGER NOT NULL,PRIMARY KEY(code,id)); INSERT INTO news_code(code,id,ts) VALUES('sh600000','a',1),('600000','a',1),('szBK0800','b',1),('000001','c',1)`); err != nil {
		t.Fatal(err)
	}
	if err := st.migrateNews(); err != nil {
		t.Fatal(err)
	}
	var code, market string
	if err := st.db.QueryRow(`SELECT code,market FROM news_code WHERE id='a'`).Scan(&code, &market); err != nil || code != "600000" || market != "sh" {
		t.Fatalf("legacy stock code=%s market=%s err=%v", code, market, err)
	}
	var count int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM news_code WHERE id='b'`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("board count=%d err=%v", count, err)
	}
}

func TestNewsMigrationNormalizesItemCodesAndDoesNotLeaveInvalidValues(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "mt.db"), Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.db.Exec(`INSERT INTO news_item(id,source,ts,title,content,url,codes,tags,importance,cluster_id,market,first_seen) VALUES('legacy','legacy',1,'t','','','["sh600000","BK0800","abc123"]','[]',0,'','cn',1)`); err != nil {
		t.Fatal(err)
	}
	if err := st.migrateNews(); err != nil {
		t.Fatal(err)
	}
	var raw string
	if err := st.db.QueryRow(`SELECT codes FROM news_item WHERE id='legacy'`).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if raw != `["600000"]` {
		t.Fatalf("codes=%s", raw)
	}
	if err := st.migrateNews(); err != nil {
		t.Fatal(err)
	}
	var marker string
	if err := st.db.QueryRow(`SELECT value FROM meta WHERE key='news_item_codes_v2'`).Scan(&marker); err != nil || marker != "1" {
		t.Fatalf("migration marker=%q err=%v", marker, err)
	}
}

// N8：KeyNews 时间窗、关联优先排序、同簇主条目与条数上限。
func TestKeyNewsWindowOrderDedupAndLimit(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "keynews.db"), Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	now := time.UnixMilli(2_000_000_000_000)
	if err := st.WatchStock(ctx, SecStock, "600000", now); err != nil {
		t.Fatal(err)
	}
	items := []ds.NewsItem{
		{ID: "a:1", Source: "sina_724", TS: 1_500_000, Title: "watched", Importance: 2, Codes: []string{"600000"}, Market: "cn"},
		{ID: "a:2", Source: "wallstreetcn", TS: 1_600_000, Title: "high", Importance: 3, Market: "global"},
		{ID: "a:3", Source: "sina_724", TS: 1_700_000, Title: "dup-main", Importance: 2, ClusterID: "c1", Market: "cn"},
		{ID: "a:4", Source: "ths_724", TS: 1_400_000, Title: "dup-old", Importance: 2, ClusterID: "c1", Market: "cn"},
		{ID: "a:5", Source: "sina_724", TS: 999_999, Title: "before-window", Importance: 3, Market: "cn"},
		{ID: "a:6", Source: "sina_724", TS: 2_000_001, Title: "after-window", Importance: 3, Market: "cn"},
		{ID: "a:7", Source: "sina_724", TS: 1_800_000, Title: "minor", Importance: 1, Market: "cn"},
	}
	if _, err := st.SaveNews(ctx, items); err != nil {
		t.Fatal(err)
	}
	got, err := st.KeyNews(ctx, 1_000_000, 2_000_000, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].ID != "a:1" || got[1].ID != "a:2" || got[2].ID != "a:3" {
		t.Fatalf("key news order=%+v", got)
	}
	if len(got[2].Sources) != 2 {
		t.Fatalf("cluster sources=%v", got[2].Sources)
	}
	empty, err := st.KeyNews(ctx, 3_000_000, 4_000_000, 10)
	if err != nil || len(empty) != 0 {
		t.Fatalf("empty window=%+v err=%v", empty, err)
	}
	more := make([]ds.NewsItem, 0, 12)
	for i := range 12 {
		more = append(more, ds.NewsItem{ID: "b:" + strconv.Itoa(i), Source: "sina_724", TS: 1_900_000 + int64(i), Title: "t", Importance: 2, Market: "cn"})
	}
	if _, err := st.SaveNews(ctx, more); err != nil {
		t.Fatal(err)
	}
	capped, err := st.KeyNews(ctx, 1_000_000, 2_000_000, 10)
	if err != nil || len(capped) != 10 {
		t.Fatalf("limit len=%d err=%v", len(capped), err)
	}
}

// N8：LLM 标签列只加列迁移，旧库数据保留，重复迁移幂等。
func TestNewsLLMColumnsMigrationKeepsLegacyRows(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "legacy-llm.db"), Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	for _, ddl := range []string{
		`ALTER TABLE news_item DROP COLUMN llm_sentiment`,
		`ALTER TABLE news_item DROP COLUMN llm_sectors`,
		`ALTER TABLE news_item DROP COLUMN llm_confidence`,
		`DROP TABLE news_llm_usage`,
	} {
		if _, err := st.db.Exec(ddl); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.db.Exec(`INSERT INTO news_item(id,source,ts,title,content,url,codes,tags,importance,cluster_id,market,first_seen) VALUES('legacy:s','sina_724',100,'旧闻','','','[]','[]',2,'','cn',100)`); err != nil {
		t.Fatal(err)
	}
	if err := st.migrateNews(); err != nil {
		t.Fatal(err)
	}
	if err := st.migrateNews(); err != nil {
		t.Fatal(err)
	}
	got, err := st.News(ctx, NewsQuery{Limit: 10})
	if err != nil || len(got) != 1 || got[0].Title != "旧闻" || got[0].LLMSentiment != "" {
		t.Fatalf("legacy row=%+v err=%v", got, err)
	}
	if err := st.SaveNewsLLMTag(ctx, "legacy:s", "利空", []string{"银行"}, 0.7); err != nil {
		t.Fatal(err)
	}
	got, err = st.News(ctx, NewsQuery{Limit: 10})
	if err != nil || got[0].LLMSentiment != "利空" || got[0].LLMConfidence != 0.7 || len(got[0].LLMsectors) != 1 || got[0].LLMsectors[0] != "银行" {
		t.Fatalf("tagged row=%+v err=%v", got, err)
	}
}
