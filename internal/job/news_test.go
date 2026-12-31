package job

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

type countingNewsSource struct {
	name  string
	calls atomic.Int32
}

func (s *countingNewsSource) Name() string { return s.name }
func (s *countingNewsSource) Fetch(context.Context, string) ([]ds.NewsItem, string, error) {
	s.calls.Add(1)
	return []ds.NewsItem{{ID: s.name + ":1", Source: s.name, Title: s.name, TS: time.Now().UnixMilli()}}, "", nil
}

type fakeNewsSource struct {
	name  string
	items []ds.NewsItem
}

func (f fakeNewsSource) Name() string { return f.name }
func (f fakeNewsSource) Fetch(context.Context, string) ([]ds.NewsItem, string, error) {
	return f.items, "", nil
}

func TestNewsHubDedupAndImportance(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "mt.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.UnixMilli(2_000_000_000_000)
	a := ds.NewsItem{ID: "a:1", Source: "a", TS: now.UnixMilli(), Title: "【央行】宣布降准", Codes: []string{"sh600000"}, Market: "cn"}
	b := a
	b.ID = "b:1"
	b.Source = "b"
	b.Title = "央行宣布降准"
	h := NewNewsHub(st, []ds.NewsSource{fakeNewsSource{"a", []ds.NewsItem{a}}, fakeNewsSource{"b", []ds.NewsItem{b}}})
	h.now = func() time.Time { return now }
	if _, err := h.FetchOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	items, err := st.News(context.Background(), store.NewsQuery{Limit: 10})
	if err != nil || len(items) != 2 {
		t.Fatalf("items=%d err=%v", len(items), err)
	}
	if items[0].ClusterID == "" || items[1].ClusterID != items[0].ClusterID {
		t.Fatalf("cluster mismatch %+v", items)
	}
	if items[0].Importance < 2 {
		t.Fatalf("importance=%d tags=%v", items[0].Importance, items[0].Tags)
	}
}

func TestNewsHubPublishesOnlyNewOrUpgradedItems(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "mt.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.UnixMilli(2_000_000_000_000)
	item := ds.NewsItem{ID: "source:1", Source: "source", TS: now.UnixMilli(), Title: "普通消息", Market: "cn", FirstSeen: now.UnixMilli()}
	h := NewNewsHub(st, []ds.NewsSource{fakeNewsSource{name: "source", items: []ds.NewsItem{item}}})
	h.now = func() time.Time { return now }
	count := 0
	h.SetPublisher(func(ds.NewsItem) { count++ })
	if _, err := h.FetchOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := h.FetchOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("duplicate publishes=%d", count)
	}
	item.Importance = 2
	h.sources = []ds.NewsSource{fakeNewsSource{name: "source", items: []ds.NewsItem{item}}}
	if _, err := h.FetchOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if count != 2 {
		t.Fatalf("upgrade publishes=%d", count)
	}
}

func TestNewsTitleSimilarityUsesBigramsAndRejectsOppositeActions(t *testing.T) {
	if jaccard(normalizeNewsTitle("宣布下调存准"), normalizeNewsTitle("宣布上调存准")) >= 0.8 {
		t.Fatal("opposite policy actions must not be clustered")
	}
	if normalizeNewsTitle("快讯：央行降准") != normalizeNewsTitle("央行降准") {
		t.Fatalf("prefix was not removed: %q", normalizeNewsTitle("快讯：央行降准"))
	}
	if normalizeNewsTitle("A公司：回购进展公告") == normalizeNewsTitle("B公司：回购进展公告") {
		t.Fatal("different company prefixes must remain distinct")
	}
	if jaccard(normalizeNewsTitle("公司暂停回购"), normalizeNewsTitle("公司继续回购")) >= 0.8 {
		t.Fatal("negated actions must not be clustered")
	}
}

func TestNewsImportanceDoesNotTreatEveryCodeAsSecurityInterest(t *testing.T) {
	got, tags := scoreNews(ds.NewsItem{Title: "普通消息", Codes: []string{"600000"}}, nil, 1, false)
	if got != 0 || slices.Contains(tags, "reason:security") {
		t.Fatalf("ordinary code association should not add security importance: score=%d tags=%v", got, tags)
	}
	got, tags = scoreNews(ds.NewsItem{Title: "普通消息", Codes: []string{"600000"}}, nil, 1, true)
	if got != 1 || !slices.Contains(tags, "reason:security") {
		t.Fatalf("watched code association should add security importance: score=%d tags=%v", got, tags)
	}
}

func TestNewsTitleSimilarityUsesOverlapForDifferentLengths(t *testing.T) {
	if !titlesCluster("央行宣布降息并扩大", "央行宣布降息", nil, nil) {
		t.Fatal("short title should cluster when overlap coefficient and length ratio pass")
	}
	if titlesCluster("中国平安补充流动资金公告", "中国中铁补充流动资金公告", []string{"601318"}, []string{"601390"}) {
		t.Fatal("different security codes must not cluster")
	}
}

func TestNewsHubBackfillsImportanceToExistingClusterMembers(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "importance-cluster.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.UnixMilli(2_000_000_000_000)
	if _, err := st.SaveNews(context.Background(), []ds.NewsItem{{ID: "old:1", Source: "a", TS: now.UnixMilli(), FirstSeen: now.UnixMilli(), Title: "央行降息", ClusterID: "cluster-a", Market: "cn"}}); err != nil {
		t.Fatal(err)
	}
	h := NewNewsHub(st, nil)
	h.now = func() time.Time { return now }
	prepared := h.prepare(context.Background(), []ds.NewsItem{{ID: "new:1", Source: "b", TS: now.UnixMilli(), FirstSeen: now.UnixMilli(), Title: "央行降息", Importance: 2, ClusterID: "", Market: "cn"}})
	found := false
	for _, item := range prepared {
		if item.ID == "old:1" && item.Importance >= 2 {
			found = true
		}
	}
	if !found {
		t.Fatalf("existing cluster member was not upgraded: %+v", prepared)
	}
}

func TestNewsInterestErrorsDoNotCacheEmptySet(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "interest-error.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	h := NewNewsHub(st, nil)
	_ = st.Close()
	got := h.interestedCodes(context.Background())
	if len(got) != 0 || h.interest != nil || !h.interestAt.IsZero() {
		t.Fatalf("failed lookup cached empty interest: got=%v interest=%v at=%v", got, h.interest, h.interestAt)
	}
}

func TestNewsReportsExposeConfiguredUnknownSource(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "reports.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	h := NewNewsHub(st, nil)
	h.SetConfiguredSources([]string{"missing_source"})
	reports := h.Reports()
	if len(reports) != 1 || reports[0].Source != "missing_source" || reports[0].Error == "" {
		t.Fatalf("reports=%+v", reports)
	}
}

func TestEastmoneyColumnsShareOneNewsSourceFamily(t *testing.T) {
	if sourceFamily("eastmoney_101") != sourceFamily("eastmoney_102") {
		t.Fatal("eastmoney columns must not count as independent sources")
	}
}

func TestNewsHubReconfigureStopsOldSourceAndStartsNewSource(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "mt.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	oldSource := &countingNewsSource{name: "old"}
	newSource := &countingNewsSource{name: "new"}
	h := NewNewsHub(st, []ds.NewsSource{oldSource})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { h.Run(ctx); close(done) }()
	deadline := time.After(2 * time.Second)
	for oldSource.calls.Load() == 0 {
		select {
		case <-deadline:
			t.Fatal("old source did not start")
		default:
			time.Sleep(10 * time.Millisecond)
		}
	}
	h.Reconfigure([]ds.NewsSource{newSource})
	deadline = time.After(2 * time.Second)
	for newSource.calls.Load() == 0 {
		select {
		case <-deadline:
			t.Fatal("new source did not start after reconfigure")
		default:
			time.Sleep(10 * time.Millisecond)
		}
	}
	oldCalls := oldSource.calls.Load()
	time.Sleep(100 * time.Millisecond)
	if oldSource.calls.Load() != oldCalls {
		t.Fatalf("old source continued after reconfigure: %d -> %d", oldCalls, oldSource.calls.Load())
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("NewsHub did not stop")
	}
}

func TestNewsHubStartsAfterReconfigureFromDisabledSources(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "mt.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	source := &countingNewsSource{name: "enabled"}
	h := NewNewsHub(st, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { h.Run(ctx); close(done) }()
	time.Sleep(30 * time.Millisecond)
	if got := source.calls.Load(); got != 0 {
		t.Fatalf("disabled hub fetched %d times", got)
	}
	h.Reconfigure([]ds.NewsSource{source})
	deadline := time.After(2 * time.Second)
	for source.calls.Load() == 0 {
		select {
		case <-deadline:
			t.Fatal("source did not start after reconfigure")
		default:
			time.Sleep(10 * time.Millisecond)
		}
	}
	h.Reconfigure(nil)
	oldCalls := source.calls.Load()
	time.Sleep(100 * time.Millisecond)
	if source.calls.Load() != oldCalls {
		t.Fatalf("source continued after disabling: %d -> %d", oldCalls, source.calls.Load())
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("NewsHub did not stop")
	}
}

func TestNewsHubReconfigureGenerationsStopWithinTimeout(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "generation.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	h := NewNewsHub(st, nil)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { h.Run(ctx); close(done) }()
	for i := 0; i < 5; i++ {
		source := &countingNewsSource{name: "generation"}
		h.Reconfigure([]ds.NewsSource{source})
		h.Reconfigure(nil)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("NewsHub generation did not stop within timeout")
	}
}

func TestNewsHubCleanupUsesCurrentRetention(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "cleanup.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.UnixMilli(2_000_000_000_000)
	old := ds.NewsItem{ID: "sina_724:old", Source: "sina_724", TS: now.Add(-10 * 24 * time.Hour).UnixMilli(), FirstSeen: now.Add(-10 * 24 * time.Hour).UnixMilli(), Title: "旧快讯", Market: "cn"}
	if _, err := st.SaveNews(context.Background(), []ds.NewsItem{old}); err != nil {
		t.Fatal(err)
	}
	h := NewNewsHub(st, nil)
	h.now = func() time.Time { return now }
	h.cleanupDelay = 5 * time.Millisecond
	h.cleanupEvery = 5 * time.Millisecond
	var mu sync.Mutex
	retention := store.NewsRetention{DefaultDays: 30, ImportantDays: 365, AnnouncementDays: 365}
	h.SetRetention(func() store.NewsRetention { mu.Lock(); defer mu.Unlock(); return retention })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { h.Run(ctx); close(done) }()
	time.Sleep(40 * time.Millisecond)
	if items, _ := st.News(context.Background(), store.NewsQuery{Limit: 10}); len(items) != 1 {
		t.Fatalf("30 天保留期提前删除了条目：%d", len(items))
	}
	mu.Lock()
	retention = store.NewsRetention{DefaultDays: 7, ImportantDays: 365, AnnouncementDays: 365}
	mu.Unlock()
	deadline := time.After(2 * time.Second)
	for {
		items, _ := st.News(context.Background(), store.NewsQuery{Limit: 10})
		if len(items) == 0 {
			break
		}
		select {
		case <-deadline:
			t.Fatal("清理没有使用缩短后的保留期")
		default:
			time.Sleep(5 * time.Millisecond)
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("NewsHub 清理循环未在超时内退出")
	}
}

func TestScoreNewsStockKeywordCapsAtTwoWithoutInterest(t *testing.T) {
	item := ds.NewsItem{Title: "剑桥科技收到上交所问询函", Importance: 2, Tags: []string{"source:wallstreetcn_score_2"}}
	got, tags := scoreNews(item, defaultNewsKeywords(), 1, false)
	if got != 2 {
		t.Fatalf("个股关键词未关联自选持仓不应到 3 分：%d %v", got, tags)
	}
	got, _ = scoreNews(item, defaultNewsKeywords(), 1, true)
	if got != 3 {
		t.Fatalf("关联自选持仓应允许 3 分：%d", got)
	}
}

func TestScoreNewsDigestTitlesNeverReachThree(t *testing.T) {
	item := ds.NewsItem{Title: "你需要了解的全球要闻", Importance: 3, Tags: []string{"source:wallstreetcn_score_3"}}
	if got, _ := scoreNews(item, nil, 1, false); got != 2 {
		t.Fatalf("汇总稿不应给 3 分：%d", got)
	}
	digest := ds.NewsItem{Title: "央行降准早报", Importance: 2}
	if got, _ := scoreNews(digest, defaultNewsKeywords(), 1, true); got != 2 {
		t.Fatalf("早报类汇总即使关联自选也不应给 3 分：%d", got)
	}
}

func TestNewsHubWallstreetcnClusterKeepsOnlyFirstScoreTwo(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "wscn-dedup.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.UnixMilli(2_000_000_000_000)
	h := NewNewsHub(st, nil)
	h.now = func() time.Time { return now }
	first := ds.NewsItem{ID: "wallstreetcn:1", Source: "wallstreetcn", TS: now.UnixMilli(), FirstSeen: now.UnixMilli(), Title: "比特币跌破90000美元", Importance: 2, Tags: []string{"source:wallstreetcn_score_2"}, Market: "global"}
	second := first
	second.ID = "wallstreetcn:2"
	second.TS = now.Add(time.Minute).UnixMilli()
	second.FirstSeen = second.TS
	second.Title = "比特币跌破89000美元"
	prepared := h.prepare(context.Background(), []ds.NewsItem{first, second})
	scores := map[string]int{}
	for _, item := range prepared {
		scores[item.ID] = item.Importance
	}
	if scores["wallstreetcn:1"] != 2 {
		t.Fatalf("簇内第一条应保留 2 分：%v", scores)
	}
	if scores["wallstreetcn:2"] != 0 {
		t.Fatalf("同源同簇后续条目不应再给源侧 2 分：%v", scores)
	}
}

func TestNewsHubWallstreetcnDedupAgainstExistingCluster(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "wscn-existing.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.UnixMilli(2_000_000_000_000)
	saved := ds.NewsItem{ID: "wallstreetcn:1", Source: "wallstreetcn", TS: now.Add(-2 * time.Minute).UnixMilli(), FirstSeen: now.Add(-2 * time.Minute).UnixMilli(), Title: "比特币跌破90000美元", Importance: 2, Tags: []string{"source:wallstreetcn_score_2"}, ClusterID: "news:wscn", Market: "global"}
	if _, err := st.SaveNews(context.Background(), []ds.NewsItem{saved}); err != nil {
		t.Fatal(err)
	}
	h := NewNewsHub(st, nil)
	h.now = func() time.Time { return now }
	incoming := ds.NewsItem{ID: "wallstreetcn:2", Source: "wallstreetcn", TS: now.UnixMilli(), FirstSeen: now.UnixMilli(), Title: "比特币跌破89000美元", Importance: 2, Tags: []string{"source:wallstreetcn_score_2"}, Market: "global"}
	prepared := h.prepare(context.Background(), []ds.NewsItem{incoming})
	for _, item := range prepared {
		if item.ID == "wallstreetcn:2" && item.Importance != 0 {
			t.Fatalf("已有同源 2 分条目时后续条目应降为 0：%+v", item)
		}
	}
	for _, item := range prepared {
		if item.ID == "wallstreetcn:1" && item.Importance < 2 {
			t.Fatalf("簇内第一条的 2 分不应被回补改动：%+v", item)
		}
	}
}

func TestNewsHubWallstreetcnRefetchDoesNotDedupItself(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "wscn-refetch.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.UnixMilli(2_000_000_000_000)
	saved := ds.NewsItem{ID: "wallstreetcn:1", Source: "wallstreetcn", TS: now.Add(-2 * time.Minute).UnixMilli(), FirstSeen: now.Add(-2 * time.Minute).UnixMilli(), Title: "比特币跌破90000美元", Importance: 2, Tags: []string{"source:wallstreetcn_score_2"}, ClusterID: "news:wscn", Market: "global"}
	if _, err := st.SaveNews(context.Background(), []ds.NewsItem{saved}); err != nil {
		t.Fatal(err)
	}
	h := NewNewsHub(st, nil)
	h.now = func() time.Time { return now }
	refetched := saved
	refetched.ClusterID = ""
	prepared := h.prepare(context.Background(), []ds.NewsItem{refetched})
	found := false
	for _, item := range prepared {
		if item.ID != "wallstreetcn:1" {
			continue
		}
		found = true
		if slices.Contains(item.Tags, "reason:wscn_cluster_dedup") {
			t.Fatalf("已入库条目再次抓取不应命中自身簇去重：%v", item.Tags)
		}
		if item.Importance != 2 {
			t.Fatalf("再次抓取重要度应保持 2：%d", item.Importance)
		}
	}
	if !found {
		t.Fatal("prepare 未返回再次抓取的条目")
	}
}

func TestScoreNewsStockKeywordCapRequiresOnlyStockKeywords(t *testing.T) {
	// 个股关键词排在词典前面：命中「减持」后仍须继续扫描，不能把混合命中当作纯个股类。
	mixed := ds.NewsItem{Title: "央行宣布降准 某公司股东减持", Importance: 2}
	got, tags := scoreNews(mixed, []string{"减持", "央行", "降准"}, 1, false)
	if got != 3 || slices.Contains(tags, "reason:stock_keyword_cap") {
		t.Fatalf("混合命中不应按个股类封顶：%d %v", got, tags)
	}
	// 普通关键词在前：结果不应依赖词典顺序。
	got, tags = scoreNews(mixed, []string{"央行", "降准", "减持"}, 1, false)
	if got != 3 || slices.Contains(tags, "reason:stock_keyword_cap") {
		t.Fatalf("词典顺序不应影响封顶判定：%d %v", got, tags)
	}
	// 仅命中个股类关键词时仍封顶 2 分。
	stockOnly := ds.NewsItem{Title: "某公司股东减持", Importance: 2}
	got, tags = scoreNews(stockOnly, defaultNewsKeywords(), 1, false)
	if got != 2 || !slices.Contains(tags, "reason:stock_keyword_cap") {
		t.Fatalf("纯个股类命中应封顶 2 分：%d %v", got, tags)
	}
}

type failingNewsSource struct {
	name  string
	calls atomic.Int32
}

func (s *failingNewsSource) Name() string { return s.name }
func (s *failingNewsSource) Fetch(context.Context, string) ([]ds.NewsItem, string, error) {
	s.calls.Add(1)
	return nil, "", errors.New("upstream 502")
}

// 常驻轮询的每一轮都要更新该源的最近结果；否则数据健康会把所有在正常拉取的源都当成“未知或未生效、拉取失败”。
func TestNewsRunLoopRecordsPerSourceReports(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "mt.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ok := &countingNewsSource{name: "ok_src"}
	bad := &failingNewsSource{name: "bad_src"}
	h := NewNewsHub(st, []ds.NewsSource{ok, bad})
	h.SetConfiguredSources([]string{"ok_src", "bad_src", "gone_src"})
	// 轮询还没跑：已生效的源不报“未知”，只有配置了却没生效的 gone_src 报
	if r := h.Reports(); len(r) != 1 || r[0].Source != "gone_src" || r[0].Error == "" {
		t.Fatalf("before run: %+v", r)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { h.Run(ctx); close(done) }()
	deadline := time.After(3 * time.Second)
	for {
		got := map[string]NewsSourceReport{}
		for _, r := range h.Reports() {
			got[r.Source] = r
		}
		if r, okSeen := got["ok_src"]; okSeen && got["bad_src"].Error != "" {
			if r.Error != "" || r.Fetched != 1 || !strings.Contains(got["bad_src"].Error, "502") || got["gone_src"].Error == "" || len(got) != 3 {
				t.Fatalf("reports = %+v", got)
			}
			break
		}
		select {
		case <-deadline:
			t.Fatalf("run loop did not record reports: %+v", got)
		default:
			time.Sleep(10 * time.Millisecond)
		}
	}
	cancel()
	<-done
}

func TestNewsHubClustersLateAndBracketedSources(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "late.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	t0 := time.UnixMilli(1_797_641_997_000) // 2026-12-19 10:19:57 北京时间，华尔街见闻先到
	const title = "三部门联合调查组发布“尊界V800事件”调查结果"
	saved := ds.NewsItem{ID: "wallstreetcn:1", Source: "wallstreetcn", TS: t0.UnixMilli(), FirstSeen: t0.UnixMilli(), Title: title, Codes: []string{"600418"}, ClusterID: "news:w", Market: "cn"}
	if _, err := st.SaveNews(context.Background(), []ds.NewsItem{saved}); err != nil {
		t.Fatal(err)
	}
	h := NewNewsHub(st, nil)
	// 东财晚 14 分钟才推送，发布时间却比见闻早 30 秒：以前按“现在往前 10 分钟”找不到见闻那一簇。
	h.now = func() time.Time { return t0.Add(14 * time.Minute) }
	late := ds.NewsItem{ID: "eastmoney_102:1", Source: "eastmoney_102", TS: t0.Add(-30 * time.Second).UnixMilli(), Title: title, Codes: []string{"600418"}, Market: "cn"}
	// 新浪的旧格式标题（整段“【标题】正文”）。
	sina := ds.NewsItem{ID: "sina_724:1", Source: "sina_724", TS: t0.Add(-8 * time.Second).UnixMilli(), Title: "【" + title + "】今天，工业和信息化部、中央网信办、市场监管总局联合成立的调查组公布了调查结果。", Market: "cn"}
	for _, item := range h.prepare(context.Background(), []ds.NewsItem{late, sina}) {
		if (item.ID == late.ID || item.ID == sina.ID) && item.ClusterID != "news:w" {
			t.Fatalf("%s 应并进已有的同一事件：%q", item.ID, item.ClusterID)
		}
	}
	// 簇的时间跨度按最早、最晚两端放宽：见闻 t0、第二条 t0+9 分，t0+15 分到的同题仍是同一事件。
	second := ds.NewsItem{ID: "cls_telegraph:1", Source: "cls_telegraph", TS: t0.Add(9 * time.Minute).UnixMilli(), FirstSeen: t0.Add(9 * time.Minute).UnixMilli(), Title: title, Codes: []string{"600418"}, ClusterID: "news:w", Market: "cn"}
	if _, err := st.SaveNews(context.Background(), []ds.NewsItem{second}); err != nil {
		t.Fatal(err)
	}
	h.now = func() time.Time { return t0.Add(16 * time.Minute) }
	third := ds.NewsItem{ID: "ths_724:1", Source: "ths_724", TS: t0.Add(15 * time.Minute).UnixMilli(), Title: title, Market: "cn"}
	for _, item := range h.prepare(context.Background(), []ds.NewsItem{third}) {
		if item.ID == third.ID && item.ClusterID != "news:w" {
			t.Fatalf("簇的最晚一条之后 10 分钟内仍算同一事件：%q", item.ClusterID)
		}
	}
}

func TestNewsHubClustersAcrossCodeSpellings(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "codes.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	t0 := time.UnixMilli(1_797_641_997_000)
	const title = "三部门联合调查组发布“尊界V800事件”调查结果"
	saved := ds.NewsItem{ID: "wallstreetcn:1", Source: "wallstreetcn", TS: t0.UnixMilli(), FirstSeen: t0.UnixMilli(), Title: title, Codes: []string{"600418"}, ClusterID: "news:w", Market: "cn"}
	if _, err := st.SaveNews(context.Background(), []ds.NewsItem{saved}); err != nil {
		t.Fatal(err)
	}
	h := NewNewsHub(st, nil)
	h.now = func() time.Time { return t0.Add(time.Minute) }
	// 带前缀与空串的代码：规范后是同一只，不能判成“代码不相交”另起一簇。
	for _, codes := range [][]string{{"sh600418"}, {""}, {"", "600418"}} {
		in := ds.NewsItem{ID: "cls_telegraph:x", Source: "cls_telegraph", TS: t0.Add(41 * time.Second).UnixMilli(), Title: title, Codes: codes, Market: "cn"}
		for _, item := range h.prepare(context.Background(), []ds.NewsItem{in}) {
			if item.ID == in.ID && item.ClusterID != "news:w" {
				t.Fatalf("代码写法 %q 时应并进同一事件：%q", codes, item.ClusterID)
			}
		}
	}
}

func TestNewsPollBackoffRecovery(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "mt.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	src := &failingNewsSource{name: "bad"}
	h := NewNewsHub(st, []ds.NewsSource{src})
	now := time.Now()
	h.now = func() time.Time { return now }
	for range 15 {
		_, _ = h.FetchOnce(t.Context())
		now = now.Add(6 * time.Hour)
	}
	now = now.Add(-6*time.Hour + 11*time.Minute)
	_, _, _ = h.fetchSource(t.Context(), src, false)
	if src.calls.Load() != 15 {
		t.Fatal("long outage still polling after 11 minutes")
	}
	now = now.Add(6 * time.Hour)
	h.Reconfigure([]ds.NewsSource{fakeNewsSource{name: "bad"}})
	if _, err := h.FetchOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	h.Reconfigure([]ds.NewsSource{src})
	for range 2 {
		_, _ = h.FetchOnce(t.Context())
		now = now.Add(time.Minute)
	}
	if src.calls.Load() != 17 {
		t.Fatal("success did not reset backoff")
	}
}

func TestNewsRetryDelay(t *testing.T) {
	now := time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		header string
		want   time.Duration
	}{
		{"86400", 24 * time.Hour},
		{"Sat, 26 Dec 2026 08:00:00 GMT", 8 * time.Hour},
		{"Fri, 25 Dec 2026 23:59:00 GMT", 10 * time.Minute},
		{"1", 10 * time.Minute},
		{"invalid", 10 * time.Minute},
	} {
		if got := newsRetryDelay(now, time.Minute, 1, &ds.HTTPError{Status: 429, RetryAfter: tc.header}); got != tc.want {
			t.Errorf("Retry-After %q: %s, want %s", tc.header, got, tc.want)
		}
	}
}

type limitedNewsSource struct {
	status     int
	retryAfter string
	calls      atomic.Int32
}

func (s *limitedNewsSource) Name() string { return "ths_724" }

func (s *limitedNewsSource) Fetch(context.Context, string) ([]ds.NewsItem, string, error) {
	s.calls.Add(1)
	if s.status < 0 {
		return nil, "", context.DeadlineExceeded
	}
	if s.status == 0 {
		return nil, "", nil
	}
	return nil, "", &ds.HTTPError{Status: s.status, RetryAfter: s.retryAfter}
}

func TestNewsRestrictionRecovery(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "mt.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	src := &limitedNewsSource{}
	h := NewNewsHub(st, []ds.NewsSource{src})
	now := time.Date(2026, 12, 30, 10, 0, 0, 0, ds.Shanghai)
	h.now = func() time.Time { return now }
	ask := func(status int, want time.Duration) {
		t.Helper()
		src.status = status
		_, r, err := h.fetchSource(t.Context(), src, false)
		if status == 0 {
			if err != nil || !r.RetryAt.IsZero() || r.Error != "" {
				t.Fatalf("恢复后仍报错：%+v", r)
			}
			return
		}
		if err == nil || r.RetryAt.Sub(now) != want {
			t.Errorf("http %d: wait %v, want %v", status, r.RetryAt.Sub(now), want)
		}
		now = r.RetryAt
	}
	ask(403, 10*time.Minute)
	// 重启后自动轮询仍遵守原来的退避时间。
	h = NewNewsHub(st, []ds.NewsSource{src})
	h.now = func() time.Time { return now.Add(-time.Minute) }
	src.status = 0
	if _, r, err := h.fetchSource(t.Context(), src, false); err == nil || !r.RetryAt.Equal(now) {
		t.Fatalf("重启丢失限流时间：%+v", r)
	}
	h.now = func() time.Time { return now }
	ask(0, 0)
	now = now.Add(time.Minute)
	ask(403, 20*time.Minute)
	ask(0, 0)
	for range 2 {
		ask(429, 40*time.Minute)
		ask(0, 0)
	}
	now = now.Add(2 * time.Hour)
	ask(403, 10*time.Minute)
	for _, wait := range []int{20, 40, 80, 160, 320, 640, 1280, 1440, 1440} {
		ask(429, time.Duration(wait)*time.Minute)
	}
}

func TestNewsIndependentBackoffAndManualRetry(t *testing.T) {
	ctx, st := t.Context(), openNamesStore(t)
	now := at("2026-12-30", "10:00")
	src := &limitedNewsSource{status: -1}
	sources := []ds.NewsSource{src}
	h := NewNewsHub(st, sources)
	h.now = func() time.Time { return now }
	for range 8 {
		_, report, _ := h.fetchSource(ctx, src, false)
		now = report.RetryAt
	}
	src.status = 403
	_, report, _ := h.fetchSource(ctx, src, false)
	if delay := report.RetryAt.Sub(now); delay != 10*time.Minute {
		t.Errorf("网络超时不应延长第一次受限等待：%v", delay)
	}
	src.status = 0
	if _, err := h.FetchOnce(ctx); err != nil || src.calls.Load() != 10 {
		t.Errorf("手动拉取应立即试一次：%v calls=%d", err, src.calls.Load())
	}
	src.status = 429
	_, _, _ = h.fetchSource(ctx, src, false)
	h.Reconfigure(sources)
	_, _, _ = h.fetchSource(ctx, src, false)
	if src.calls.Load() != 11 {
		t.Errorf("未切换开关不能重置轮询：%d", src.calls.Load())
	}
}

func TestNewsRetryAfterSurvivesRestartAndManualRetry(t *testing.T) {
	for _, status := range []int{429, 503} {
		ctx, st := t.Context(), openNamesStore(t)
		now := at("2026-12-30", "10:00")
		src := &limitedNewsSource{status: status, retryAfter: "90"}
		sources := []ds.NewsSource{src}
		h := NewNewsHub(st, sources)
		h.now = func() time.Time { return now }
		_, _, _ = h.fetchSource(ctx, src, false)
		h = NewNewsHub(st, sources)
		h.now = func() time.Time { return now }
		h.Reconfigure(nil)
		h.Reconfigure(sources)
		src.status = 0
		_, _, _ = h.fetchSource(ctx, src, false)
		_, _ = h.FetchOnce(ctx)
		if src.calls.Load() != 1 {
			t.Errorf("%d 重启或手动提前重试：%d", status, src.calls.Load())
		}
		now = now.Add(90 * time.Second)
		if _, err := h.FetchOnce(ctx); err != nil || src.calls.Load() != 2 {
			t.Errorf("%d 上游期限已过应允许手动重试：%v calls=%d", status, err, src.calls.Load())
		}
	}
	if got := newsRetryDelay(time.Now(), time.Minute, 1, &ds.HTTPError{Status: 501}); got != time.Minute {
		t.Errorf("501 属于普通失败：%v", got)
	}
}

func TestNewsManualRetryReschedulesPoll(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src := &limitedNewsSource{status: 403}
		h := NewNewsHub(openNamesStore(t), []ds.NewsSource{src})
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go h.Run(ctx)
		synctest.Wait()
		if src.calls.Load() != 1 {
			t.Fatalf("首次轮询次数 %d", src.calls.Load())
		}
		// 手动请求改为另一类错误，下一次应按 503 的 Retry-After，而非旧的 10 分钟。
		src.status, src.retryAfter = 503, "150"
		reports, _ := h.FetchOnce(ctx)
		if len(reports) != 1 || reports[0].RetryAt.Sub(h.now()) != 150*time.Second {
			t.Fatalf("手动请求后的重试时间：%+v", reports)
		}
		synctest.Wait()
		time.Sleep(149 * time.Second)
		synctest.Wait()
		if src.calls.Load() != 2 {
			t.Fatalf("未到来源指定时间就重试：%d", src.calls.Load())
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if src.calls.Load() != 3 {
			t.Fatalf("健康页显示的时间已到，却没有轮询：%d", src.calls.Load())
		}
	})
}
