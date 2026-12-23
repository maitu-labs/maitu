package web

import (
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

// v4 P18（复评 P2-4）：/api/overview 按数据版本缓存。同一版本回放同样的字节；写指标、改参数、任何非 GET 的 API 请求、
// 跨过“应有的最近交易日”切换点，版本都会变，下一次请求重算。
func TestOverviewCacheInvalidatesOnDataConfigAndTime(t *testing.T) {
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
	now := time.Date(2026, 12, 11, 7, 0, 0, 0, time.UTC) // 北京 15:00，收盘后切换点之前
	srv := New(Options{PasswordHash: string(hash)}, st, hub, job.NewRunner(st, hub, market.CN, now))
	srv.now = func() time.Time { return now }
	h := srv.Handler()
	ck := testAdminCookies(t, h)

	get := func() string {
		w := do(h, http.MethodGet, "/api/overview?recent=60", "", ck, "")
		if w.Code != http.StatusOK {
			t.Fatalf("overview: %d %s", w.Code, w.Body)
		}
		return w.Body.String()
	}
	p, err := st.ActiveParams(t.Context(), now)
	if err != nil {
		t.Fatal(err)
	}
	version := func() string { return srv.overviewVersion(p.Version(), ds.LatestFinalDate(now)) }

	first := get()
	v0 := version()
	if second := get(); second != first {
		t.Fatal("same version must replay the same bytes")
	}
	// 写指标原始值：库写入版本变
	if _, err := st.UpsertPoints(t.Context(), ds.CNHS300Close, "test", []ds.Point{{Date: "2026-12-10", Value: 3900}}, now); err != nil {
		t.Fatal(err)
	}
	v1 := version()
	if v1 == v0 {
		t.Fatal("UpsertPoints must change the data version")
	}
	// 非 GET 的 API 请求（改配置、加自选……）：配置写入次数变
	do(h, http.MethodPost, "/api/watchlist-nope", "{}", ck, "http://mt.local")
	v2 := version()
	if v2 == v1 {
		t.Fatal("a non-GET API request must change the version")
	}
	// GET 不改版本
	get()
	if version() != v2 {
		t.Fatal("GET requests must not change the version")
	}
	// 跨过收盘后的切换点：应有的最近交易日变
	later := now.Add(12 * time.Hour)
	if ds.LatestFinalDate(later) == ds.LatestFinalDate(now) {
		t.Fatal("test needs a later time with a newer final date")
	}
	if srv.overviewVersion(p.Version(), ds.LatestFinalDate(later)) == v2 {
		t.Fatal("the final trading date must be part of the version")
	}
	if !strings.Contains(first, "paramsVersion") {
		t.Fatalf("overview body: %s", first)
	}
}

func TestAPIWriteIgnoredPaths(t *testing.T) {
	for path, want := range map[string]bool{
		"/api/stream/topics": true, "/api/auth/login": true, "/api/news/read": true, "/api/ai/chat": true,
		"/api/config": false, "/api/params": false, "/api/stocks/watch": false, "/api/jobs/sync": false,
	} {
		if got := apiWriteIgnored(path); got != want {
			t.Errorf("apiWriteIgnored(%q) = %v, want %v", path, got, want)
		}
	}
}

func TestBriefPositionCacheFollowsVersion(t *testing.T) {
	var c briefPositionCache
	if _, ok := c.get("v1"); ok {
		t.Fatal("empty cache must miss")
	}
	w := &briefPosition{Weight: 1}
	c.put("v1", w)
	if got, ok := c.get("v1"); !ok || got != w {
		t.Fatal("same version must hit")
	}
	if _, ok := c.get("v2"); ok {
		t.Fatal("new data version must miss")
	}
	c.put("v2", nil) // 算不出仓位（缺数据）也缓存，版本变了再算
	if got, ok := c.get("v2"); !ok || got != nil {
		t.Fatal("nil result is cached for its version")
	}
}

func TestDataVersionCachesExpire(t *testing.T) {
	var c overviewCache
	c.put("v1", "v1#60", []byte("x"))
	if _, ok := c.get("v1#60"); !ok {
		t.Fatal("fresh entry must hit")
	}
	e := c.entries["v1#60"]
	e.at = time.Now().Add(-dataVersionMaxAge)
	c.entries["v1#60"] = e
	if _, ok := c.get("v1#60"); ok {
		t.Fatal("entry older than dataVersionMaxAge must miss")
	}
	var b briefPositionCache
	b.put("v1", &briefPosition{Weight: 1})
	b.at = time.Now().Add(-dataVersionMaxAge)
	if _, ok := b.get("v1"); ok {
		t.Fatal("brief position older than dataVersionMaxAge must miss")
	}
}
