package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/store/storetest"
)

func openNewsReadStore(t *testing.T) (*Store, time.Time) {
	t.Helper()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "mt.db"), Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	ctx := context.Background()
	now := time.Now()
	ms := func(d time.Duration) int64 { return now.Add(-d).UnixMilli() }
	items := []ds.NewsItem{
		// 同一事件两个来源（簇 c1），宏观，重要。
		{ID: "cls:1", Source: "cls_telegraph", TS: ms(10 * time.Minute), FirstSeen: ms(10 * time.Minute), Title: "央行：下调存款准备金率", Importance: 2, ClusterID: "c1", Market: "cn"},
		{ID: "sina:1", Source: "sina_724", TS: ms(9 * time.Minute), FirstSeen: ms(9 * time.Minute), Title: "央行下调存款准备金率", Importance: 2, ClusterID: "c1", Market: "cn"},
		// 关联自选的公告，一般。
		{ID: "em:1", Source: "eastmoney_notice", TS: ms(20 * time.Minute), FirstSeen: ms(20 * time.Minute), Title: "贵州茅台：回购进展公告", Importance: 1, Codes: []string{"600519"}, ClusterID: "c2", Market: "cn"},
		// 与我无关的 0 级公告（噪声）。
		{ID: "em:2", Source: "eastmoney_notice", TS: ms(30 * time.Minute), FirstSeen: ms(30 * time.Minute), Title: "某公司股东大会决议公告", Codes: []string{"000001"}, ClusterID: "c3", Market: "cn"},
		// 紧急，海外。
		{ID: "ws:1", Source: "wallstreetcn", TS: ms(5 * time.Minute), FirstSeen: ms(5 * time.Minute), Title: "美股盘前纳指期货跳水", Importance: 3, ClusterID: "c4", Market: "global"},
		// 超过 24 小时：总是已读。
		{ID: "sina:old", Source: "sina_724", TS: ms(30 * time.Hour), FirstSeen: ms(30 * time.Hour), Title: "光伏组件价格企稳", Importance: 2, ClusterID: "c5", Market: "cn"},
	}
	if _, err := st.SaveNews(ctx, items); err != nil {
		t.Fatal(err)
	}
	if err := st.WatchStock(ctx, SecStock, "600519", now); err != nil {
		t.Fatal(err)
	}
	return st, now
}

func newsIDs(items []NewsRecord) map[string]NewsRecord {
	out := map[string]NewsRecord{}
	for _, item := range items {
		out[item.ID] = item
	}
	return out
}

func TestNewsReadStateAndUnreadWindow(t *testing.T) {
	st, now := openNewsReadStore(t)
	ctx := context.Background()
	all, err := st.News(ctx, NewsQuery{Limit: 50, Collapse: "cluster", HideNoise: true, Now: now.UnixMilli()})
	if err != nil {
		t.Fatal(err)
	}
	got := newsIDs(all)
	if _, ok := got["em:2"]; ok {
		t.Fatalf("“全部”不应包含与我无关的 0 级公告：%v", got)
	}
	if len(got) != 4 { // c1 折叠成 1 条 + em:1 + ws:1 + sina:old
		t.Fatalf("collapsed=%d %v", len(got), got)
	}
	if got["sina:old"].Read != true || got["ws:1"].Read || got["em:1"].Read {
		t.Fatalf("read flags=%+v", got)
	}
	if !got["em:1"].Mine || got["ws:1"].Mine {
		t.Fatalf("mine flags=%+v", got)
	}
	// 噪声在“公司公告”分类里照常列出，但算已读。
	ann, err := st.News(ctx, NewsQuery{Limit: 50, Category: NewsCatAnnouncement, Now: now.UnixMilli()})
	if err != nil {
		t.Fatal(err)
	}
	annByID := newsIDs(ann)
	if len(ann) != 2 || !annByID["em:2"].Read || annByID["em:1"].Read {
		t.Fatalf("announcement=%+v", ann)
	}
	// 按簇标已读：标其中一个来源，整簇已读。
	if n, err := st.MarkNewsRead(ctx, []string{"sina:1"}, now); err != nil || n != 1 {
		t.Fatalf("mark n=%d err=%v", n, err)
	}
	unread, err := st.News(ctx, NewsQuery{Limit: 50, Collapse: "cluster", HideNoise: true, Unread: true, Now: now.UnixMilli()})
	if err != nil {
		t.Fatal(err)
	}
	if u := newsIDs(unread); len(u) != 2 || u["em:1"].ID == "" || u["ws:1"].ID == "" {
		t.Fatalf("unread=%v", u)
	}
	// 撤销已读。
	if err := st.MarkNewsUnread(ctx, []string{"cls:1"}); err != nil {
		t.Fatal(err)
	}
	counts, err := st.NewsCounts(ctx, now, 0)
	if err != nil {
		t.Fatal(err)
	}
	// 值得提醒：c1（重要）、c4（紧急）、c2（一般但与我相关）。
	if counts.All.Total != 3 || counts.All.Unread != 3 || counts.All.Important != 2 || counts.All.Urgent != 1 || counts.All.UnreadNotable != 3 {
		t.Fatalf("all counts=%+v", counts.All)
	}
	if counts.NotableSince != 3 {
		t.Fatalf("since=0 时 notableSince 应等于全部值得提醒的未读：%d", counts.NotableSince)
	}
	// 铃铛只数 since 之后到达的：ws:1（5 分钟前）在 7 分钟前之后，c1（9–10 分钟前）与 c2（20 分钟前）不算。
	if recent, _ := st.NewsCounts(ctx, now, now.Add(-7*time.Minute).UnixMilli()); recent.NotableSince != 1 || recent.All.UnreadNotable != 3 {
		t.Fatalf("notableSince=%d unreadNotable=%d", recent.NotableSince, recent.All.UnreadNotable)
	}
	if counts.Mine.Total != 1 || counts.Mine.Unread != 1 {
		t.Fatalf("mine counts=%+v", counts.Mine)
	}
	if c := counts.Categories[NewsCatMacro]; c.Total != 1 || c.Unread != 1 {
		t.Fatalf("macro counts=%+v", c)
	}
	if c := counts.Categories[NewsCatAnnouncement]; c.Total != 1 {
		t.Fatalf("announcement counts（不含噪声）=%+v", c)
	}
	if c := counts.Categories[NewsCatOverseas]; c.Urgent != 1 {
		t.Fatalf("overseas counts=%+v", c)
	}
	// 按分类全部已读：只影响该分类。
	if err := st.MarkNewsReadAll(ctx, 0, NewsCatMine, now); err != nil {
		t.Fatal(err)
	}
	counts, _ = st.NewsCounts(ctx, now, 0)
	if counts.Mine.Unread != 0 || counts.All.Unread != 2 {
		t.Fatalf("after mine read-all=%+v / %+v", counts.Mine, counts.All)
	}
	// 全部已读：推进水位，之后到达的仍是未读。
	if err := st.MarkNewsReadAll(ctx, now.UnixMilli(), "", now); err != nil {
		t.Fatal(err)
	}
	counts, _ = st.NewsCounts(ctx, now, 0)
	if counts.All.Unread != 0 {
		t.Fatalf("after read-all=%+v", counts.All)
	}
	later := now.Add(time.Minute)
	if _, err := st.SaveNews(ctx, []ds.NewsItem{{ID: "cls:2", Source: "cls_telegraph", TS: later.UnixMilli(), FirstSeen: later.UnixMilli(), Title: "国常会召开", Importance: 2, ClusterID: "c6", Market: "cn"}}); err != nil {
		t.Fatal(err)
	}
	counts, _ = st.NewsCounts(ctx, later, 0)
	if counts.All.Unread != 1 || counts.Categories[NewsCatMacro].Unread != 1 {
		t.Fatalf("new item after watermark=%+v", counts)
	}
}

func TestNewsSearchAndCategoryFilter(t *testing.T) {
	st, now := openNewsReadStore(t)
	ctx := context.Background()
	hits, err := st.News(ctx, NewsQuery{Limit: 50, Q: "存款准备金", Now: now.UnixMilli()})
	if err != nil || len(hits) != 2 {
		t.Fatalf("search hits=%d err=%v", len(hits), err)
	}
	// LIKE 通配符按字面匹配。
	if hits, err := st.News(ctx, NewsQuery{Limit: 50, Q: "%", Now: now.UnixMilli()}); err != nil || len(hits) != 0 {
		t.Fatalf("literal %% hits=%d err=%v", len(hits), err)
	}
	mine, err := st.News(ctx, NewsQuery{Limit: 50, Category: NewsCatMine, Now: now.UnixMilli()})
	if err != nil || len(mine) != 1 || mine[0].ID != "em:1" {
		t.Fatalf("mine=%+v err=%v", mine, err)
	}
	overseas, err := st.News(ctx, NewsQuery{Limit: 50, Category: NewsCatOverseas, Now: now.UnixMilli()})
	if err != nil || len(overseas) != 1 || overseas[0].ID != "ws:1" {
		t.Fatalf("overseas=%+v err=%v", overseas, err)
	}
}

func TestNewsReadCleanup(t *testing.T) {
	st, now := openNewsReadStore(t)
	ctx := context.Background()
	if _, err := st.MarkNewsRead(ctx, []string{"cls:1"}, now.Add(-72*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := st.MarkNewsRead(ctx, []string{"ws:1"}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CleanupNews(ctx, now, DefaultNewsRetention(), 500); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM news_read`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("news_read rows=%d err=%v", n, err)
	}
}
