package web

import (
	"context"
	"encoding/json"
	"fmt"
	"golang.org/x/crypto/bcrypt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

func TestNewsAPIAuthPaginationAndStreamWhitelist(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "news-web.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Now().UnixMilli()
	items := []ds.NewsItem{{ID: "a:1", Source: "a", TS: now - 2000, Title: "older", ClusterID: "c1", Market: "cn"}, {ID: "a:2", Source: "a", TS: now - 1000, Title: "newer", ClusterID: "c2", Market: "cn"}}
	if _, err := st.SaveNews(context.Background(), items); err != nil {
		t.Fatal(err)
	}
	hub, err := ds.NewHub(ds.Env{}, []string{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte("correct-horse"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	srv := New(Options{PasswordHash: string(hash), Crypto: job.NewCryptoSyncer(st, nil, nil, nil, 0)}, st, hub, job.NewRunner(st, hub, market.CN, time.Now()))
	h := srv.Handler()
	unauth := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/news", nil)
	unauthResp := httptest.NewRecorder()
	h.ServeHTTP(unauthResp, unauth)
	if unauthResp.Code != http.StatusUnauthorized {
		t.Fatalf("unauth status=%d", unauthResp.Code)
	}
	cookies := testAdminCookies(t, h)
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/news?limit=1&before="+strconv.FormatInt(now, 10), nil)
	req.AddCookie(cookies[0])
	resp := httptest.NewRecorder()
	h.ServeHTTP(resp, req)
	if resp.Code != http.StatusOK {
		t.Fatalf("news status=%d body=%s", resp.Code, resp.Body.String())
	}
	var got []store.NewsRecord
	if err := json.Unmarshal(resp.Body.Bytes(), &got); err != nil || len(got) != 1 || got[0].Title != "newer" {
		t.Fatalf("news=%+v err=%v", got, err)
	}
	topics := "news"
	for i := 1; i <= 16; i++ {
		topics += ",quote:stock:" + fmt.Sprintf("%06d", i)
	}
	streamCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	streamReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/stream?topics="+topics, nil).WithContext(streamCtx)
	streamReq.AddCookie(cookies[0])
	streamResp := httptest.NewRecorder()
	done := make(chan struct{})
	go func() { h.ServeHTTP(streamResp, streamReq); close(done) }()
	time.Sleep(20 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("stream did not close")
	}
	if streamResp.Code != http.StatusOK {
		t.Fatalf("news topic whitelist status=%d body=%s", streamResp.Code, streamResp.Body.String())
	}
}

func TestNewsAPISinceUsesFirstSeenOrder(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "news-since.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	if _, err := st.SaveNews(ctx, []ds.NewsItem{
		{ID: "late", Source: "a", TS: 10, FirstSeen: 2, Title: "late"},
		{ID: "early", Source: "a", TS: 20, FirstSeen: 1, Title: "early"},
	}); err != nil {
		t.Fatal(err)
	}
	hub, err := ds.NewHub(ds.Env{}, []string{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte("correct-horse"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	srv := New(Options{PasswordHash: string(hash), Crypto: job.NewCryptoSyncer(st, nil, nil, nil, 0)}, st, hub, job.NewRunner(st, hub, market.CN, time.Now()))
	h := srv.Handler()
	cookies := testAdminCookies(t, h)
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/news?since=1&limit=2", nil)
	req.AddCookie(cookies[0])
	resp := httptest.NewRecorder()
	h.ServeHTTP(resp, req)
	if resp.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", resp.Code, resp.Body.String())
	}
	var got []store.NewsRecord
	if err := json.Unmarshal(resp.Body.Bytes(), &got); err != nil || len(got) != 2 || got[0].ID != "early" || got[1].ID != "late" {
		t.Fatalf("since result=%+v err=%v", got, err)
	}
}

// RL0a：旧前端把游标 id 双重编码（%253A 经 URL.Query 解码后仍为 %3A），
// 后端需再解一次，使 after/before 与明文游标结果一致。
func TestNewsCursorLegacyDoubleEncoding(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "news-cursor.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Now().UnixMilli()
	items := []ds.NewsItem{
		{ID: "wallstreetcn:1", Source: "wallstreetcn", TS: now, Title: "one", ClusterID: "c1", Market: "global"},
		{ID: "wallstreetcn:2", Source: "wallstreetcn", TS: now, Title: "two", ClusterID: "c2", Market: "global"},
		{ID: "wallstreetcn:3", Source: "wallstreetcn", TS: now, Title: "three", ClusterID: "c3", Market: "global"},
	}
	if _, err := st.SaveNews(context.Background(), items); err != nil {
		t.Fatal(err)
	}
	hub, err := ds.NewHub(ds.Env{}, []string{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte("correct-horse"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	srv := New(Options{PasswordHash: string(hash), Crypto: job.NewCryptoSyncer(st, nil, nil, nil, 0)}, st, hub, job.NewRunner(st, hub, market.CN, time.Now()))
	h := srv.Handler()
	cookies := testAdminCookies(t, h)
	fetch := func(after string) []store.NewsRecord {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/news?limit=50&after="+after, nil)
		req.AddCookie(cookies[0])
		resp := httptest.NewRecorder()
		h.ServeHTTP(resp, req)
		if resp.Code != http.StatusOK {
			t.Fatalf("after=%s status=%d body=%s", after, resp.Code, resp.Body.String())
		}
		var got []store.NewsRecord
		if err := json.Unmarshal(resp.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	plain := fetch(fmt.Sprintf("%d,wallstreetcn:1", now))
	legacy := fetch(fmt.Sprintf("%d,wallstreetcn%%253A1", now))
	if len(plain) != 2 || plain[0].ID != "wallstreetcn:2" || plain[1].ID != "wallstreetcn:3" {
		t.Fatalf("plain cursor result=%+v", plain)
	}
	if len(legacy) != len(plain) {
		t.Fatalf("legacy cursor result=%+v plain=%+v", legacy, plain)
	}
	for i := range plain {
		if legacy[i].ID != plain[i].ID {
			t.Fatalf("legacy[%d]=%s plain[%d]=%s", i, legacy[i].ID, i, plain[i].ID)
		}
	}
	beforeReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("http://127.0.0.1/api/news?limit=50&before=%d,wallstreetcn%%253A3", now), nil)
	beforeReq.AddCookie(cookies[0])
	beforeResp := httptest.NewRecorder()
	h.ServeHTTP(beforeResp, beforeReq)
	if beforeResp.Code != http.StatusOK {
		t.Fatalf("before status=%d body=%s", beforeResp.Code, beforeResp.Body.String())
	}
	var older []store.NewsRecord
	if err := json.Unmarshal(beforeResp.Body.Bytes(), &older); err != nil || len(older) != 2 || older[0].ID != "wallstreetcn:2" || older[1].ID != "wallstreetcn:1" {
		t.Fatalf("before result=%+v err=%v", older, err)
	}
}

// N8：REST 返回 LLM 标签的小驼峰字段（v4 P10：只在 AI 生效——模型已配置且资讯 AI 开关打开——时返回）。
func TestNewsAPIReturnsLLMTagCamelCase(t *testing.T) {
	h, _, st, _ := newChatServer(t, "http://127.0.0.1:9", nil)
	setNewsLLMTags(t, st, true)
	ctx := context.Background()
	if _, err := st.SaveNews(ctx, []ds.NewsItem{{ID: "s:1", Source: "sina_724", TS: time.Now().UnixMilli(), Title: "t", Importance: 2, Market: "cn"}}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveNewsLLMTag(ctx, "s:1", "利好", []string{"银行"}, 0.8); err != nil {
		t.Fatal(err)
	}
	w := do(h, http.MethodGet, "/api/news?limit=10", "", testAdminCookies(t, h), "")
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	if !strings.Contains(body, `"llmSentiment":"利好"`) || !strings.Contains(body, `"llmSectors":["银行"]`) || !strings.Contains(body, `"llmConfidence":0.8`) {
		t.Fatalf("REST 缺少小驼峰标签字段：%s", body)
	}
}
