package web

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

// newTestServerWithStore 返回 *Server 本身（可改 now、直接调内部方法），以及挂好路由的 Handler。
func newTestServerWithStore(t *testing.T) (*Server, http.Handler, *store.Store) {
	t.Helper()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "t.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	hub, err := ds.NewHub(ds.Env{}, []string{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	hash, _ := bcrypt.GenerateFromPassword([]byte("correct-horse"), bcrypt.MinCost)
	srv := New(Options{PasswordHash: string(hash)}, st, hub, job.NewRunner(st, hub, market.CN, time.Now()))
	return srv, srv.Handler(), st
}

func TestNewsCountsCacheTTLAndInvalidation(t *testing.T) {
	srv, h, st := newTestServerWithStore(t)
	ctx := context.Background()
	base := time.Now()
	clock := base
	srv.now = func() time.Time { return clock }
	save := func(id string, importance int) {
		t.Helper()
		ms := base.Add(-time.Minute).UnixMilli()
		if _, err := st.SaveNews(ctx, []ds.NewsItem{{ID: id, Source: "cls_telegraph", TS: ms, FirstSeen: ms, Title: id, Importance: importance, ClusterID: id, Market: "cn"}}); err != nil {
			t.Fatal(err)
		}
	}
	cookies := testAdminCookies(t, h)
	unread := func() int {
		t.Helper()
		w := do(h, http.MethodGet, "/api/news/counts", "", cookies, "")
		var counts store.NewsCounts
		if err := json.Unmarshal(w.Body.Bytes(), &counts); w.Code != http.StatusOK || err != nil {
			t.Fatalf("counts: %d %s", w.Code, w.Body)
		}
		return counts.All.Unread
	}

	save("a", 2)
	if got := unread(); got != 1 {
		t.Fatalf("first read: %d", got)
	}
	// 绕过 NewsHub 直接入库：10 秒内仍是缓存值
	save("b", 2)
	if got := unread(); got != 1 {
		t.Fatalf("within TTL the cached count must be served: %d", got)
	}
	clock = clock.Add(newsCountsTTL + time.Second)
	if got := unread(); got != 2 {
		t.Fatalf("after TTL the count must refresh: %d", got)
	}
	// 资讯入库发布（NewsHub 的发布回调）与标记已读都让缓存立即失效
	save("c", 2)
	srv.newsCountsCache.invalidate()
	if got := unread(); got != 3 {
		t.Fatalf("after invalidate: %d", got)
	}
	if w := do(h, http.MethodPost, "/api/news/read", `{"ids":["a"]}`, cookies, "http://mt.local"); w.Code != http.StatusOK {
		t.Fatalf("mark read: %d %s", w.Code, w.Body)
	}
	if got := unread(); got != 2 {
		t.Fatalf("mark read must invalidate the cached count: %d", got)
	}

	// since 不同的请求分开缓存（notableSince 只数 since 之后新到的）
	newer, err := srv.cachedNewsCounts(ctx, base.UnixMilli())
	if err != nil {
		t.Fatal(err)
	}
	older, err := srv.cachedNewsCounts(ctx, base.Add(-time.Hour).UnixMilli())
	if err != nil {
		t.Fatal(err)
	}
	if newer.NotableSince != 0 || older.NotableSince != 2 {
		t.Fatalf("since-keyed entries: newer=%d older=%d", newer.NotableSince, older.NotableSince)
	}
}

func TestNewsHubPublishInvalidatesCountsCache(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "t.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	hub, err := ds.NewHub(ds.Env{}, []string{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UnixMilli()
	news := job.NewNewsHub(st, []ds.NewsSource{countsCacheNewsSource{ds.NewsItem{ID: "src:1", Source: "src", TS: now, FirstSeen: now, Title: "新消息", Market: "cn"}}})
	srv := New(Options{News: news}, st, hub, job.NewRunner(st, hub, market.CN, time.Now()))
	if _, err := srv.cachedNewsCounts(context.Background(), 0); err != nil {
		t.Fatal(err)
	}
	srv.newsCountsCache.mu.Lock()
	gen := srv.newsCountsCache.gen
	cached := len(srv.newsCountsCache.entries)
	srv.newsCountsCache.mu.Unlock()
	if cached != 1 {
		t.Fatalf("expected one cached entry, got %d", cached)
	}
	if _, err := news.FetchOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	srv.newsCountsCache.mu.Lock()
	defer srv.newsCountsCache.mu.Unlock()
	if srv.newsCountsCache.gen == gen || len(srv.newsCountsCache.entries) != 0 {
		t.Fatal("publishing a news item must invalidate the counts cache")
	}
}

type countsCacheNewsSource struct{ item ds.NewsItem }

func (f countsCacheNewsSource) Name() string { return f.item.Source }
func (f countsCacheNewsSource) Fetch(context.Context, string) ([]ds.NewsItem, string, error) {
	return []ds.NewsItem{f.item}, "", nil
}
