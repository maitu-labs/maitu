package web

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"market-thermometer/internal/config"
	"market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

func TestStreamNewsReceivesCamelCasePayload(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "news-stream.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	hub, err := datasource.NewHub(datasource.Env{}, []string{}, nil, nil)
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
	ts := httptest.NewServer(h)
	defer ts.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/stream?topics=news", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(cookies[0])
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("stream status=%d", resp.StatusCode)
	}
	connected := make([]byte, len(": connected\n\n"))
	if _, err := io.ReadFull(resp.Body, connected); err != nil {
		t.Fatal(err)
	}
	srv.liveQuotes.PublishNews(datasource.NewsItem{ID: "n1", Title: "标题", ClusterID: "cluster-1", FirstSeen: 2, Importance: 2})
	buf := make([]byte, 4096)
	n, err := resp.Body.Read(buf)
	if err != nil {
		t.Fatal(err)
	}
	body := string(buf[:n])
	if !strings.Contains(body, `"clusterId":"cluster-1"`) || !strings.Contains(body, `"firstSeen":2`) || strings.Contains(body, `"cluster_id"`) {
		t.Fatalf("unexpected SSE payload: %s", body)
	}
}

func TestStreamLiveClosesAfterSessionDeletion(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "stream.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	hub, err := datasource.NewHub(datasource.Env{}, []string{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte("correct-horse"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	srv := New(Options{
		PasswordHash: string(hash),
		Crypto:       job.NewCryptoSyncer(st, nil, nil, nil, 0),
	}, st, hub, job.NewRunner(st, hub, market.CN, time.Now()))
	srv.sessionCheckInterval = 10 * time.Millisecond
	h := srv.Handler()
	cookies := testAdminCookies(t, h)
	if len(cookies) == 0 || cookies[0].Name != sessionCookie {
		t.Fatalf("login cookies = %d", len(cookies))
	}
	ts := httptest.NewServer(h)
	defer ts.Close()
	req, err := http.NewRequest(http.MethodGet, ts.URL+"/api/stream?topics=alerts", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(cookies[0])
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("stream status = %d", resp.StatusCode)
	}
	connected := make([]byte, len(": connected\n\n"))
	if _, err := io.ReadFull(resp.Body, connected); err != nil {
		t.Fatalf("connected event: %v", err)
	}
	if err := st.DeleteSession(context.Background(), cookies[0].Value); err != nil {
		t.Fatal(err)
	}
	closed := make(chan error, 1)
	go func() {
		_, err := io.Copy(io.Discard, resp.Body)
		closed <- err
	}()
	select {
	case <-closed:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("live stream remained open after session deletion")
	}
}

// X3：SSE 新主题白名单——crypto:VENUE:MARKET:SYM 合法，非法 venue/market/品种 400，旧主题仍兼容。
func TestStreamCryptoVenueTopics(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "venue-stream.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	hub, err := datasource.NewHub(datasource.Env{}, []string{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	hash, _ := bcrypt.GenerateFromPassword([]byte("correct-horse"), bcrypt.MinCost)
	syncer := job.NewCryptoSyncer(st, []datasource.KlineSource{perpTestSpotSource{}}, []string{"BTCUSDT"}, nil, 0)
	syncer.ReconfigurePerp(config.CryptoPerp{Enabled: true, Venues: []string{"okx"}, Symbols: []string{"BTCUSDT"}}, nil)
	srv := New(Options{PasswordHash: string(hash), Crypto: syncer}, st, hub, job.NewRunner(st, hub, market.CN, time.Now()))
	h := srv.Handler()
	cookies := testAdminCookies(t, h)
	for _, topic := range []string{"crypto:bybit:spot:BTCUSDT", "crypto:okx:swap:BTCUSDT", "crypto:okx:spot:ETHUSDT", "crypto:okx:perp:ETHUSDT"} {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/stream?topics="+topic, nil)
		req.AddCookie(cookies[0])
		resp := httptest.NewRecorder()
		h.ServeHTTP(resp, req)
		if resp.Code != http.StatusBadRequest {
			t.Fatalf("非法主题 %s status=%d", topic, resp.Code)
		}
	}
	ts := httptest.NewServer(h)
	defer ts.Close()
	for _, topic := range []string{"crypto:okx:perp:BTCUSDT", "crypto:binance:spot:BTCUSDT", "crypto:BTCUSDT"} {
		ctx, cancel := context.WithCancel(context.Background())
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/stream?topics="+topic, nil)
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		req.AddCookie(cookies[0])
		resp, err := ts.Client().Do(req)
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			cancel()
			t.Fatalf("主题 %s status=%d", topic, resp.StatusCode)
		}
		connected := make([]byte, len(": connected\n\n"))
		_, err = io.ReadFull(resp.Body, connected)
		resp.Body.Close()
		cancel()
		if err != nil || string(connected) != ": connected\n\n" {
			t.Fatalf("主题 %s 首包=%q err=%v", topic, connected, err)
		}
	}
}

// X4：强平主题 crypto:liq:VENUE:SYM 白名单——永续启用且品种已配置才放行，否则 400。
func TestStreamLiquidationTopics(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "liq-stream.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	hub, err := datasource.NewHub(datasource.Env{}, []string{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	hash, _ := bcrypt.GenerateFromPassword([]byte("correct-horse"), bcrypt.MinCost)
	syncer := job.NewCryptoSyncer(st, []datasource.KlineSource{perpTestSpotSource{}}, []string{"BTCUSDT"}, nil, 0)
	syncer.ReconfigurePerp(config.CryptoPerp{Enabled: true, Venues: []string{"okx"}, Symbols: []string{"BTCUSDT"}}, nil)
	srv := New(Options{PasswordHash: string(hash), Crypto: syncer}, st, hub, job.NewRunner(st, hub, market.CN, time.Now()))
	h := srv.Handler()
	cookies := testAdminCookies(t, h)
	status := func(topic string) int {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/stream?topics="+topic, nil)
		req.AddCookie(cookies[0])
		resp := httptest.NewRecorder()
		h.ServeHTTP(resp, req)
		return resp.Code
	}
	ts := httptest.NewServer(h)
	defer ts.Close()
	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/stream?topics=crypto:liq:okx:BTCUSDT", nil)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	req.AddCookie(cookies[0])
	resp, err := ts.Client().Do(req)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	connected := make([]byte, len(": connected\n\n"))
	_, err = io.ReadFull(resp.Body, connected)
	resp.Body.Close()
	cancel()
	if resp.StatusCode != http.StatusOK || err != nil || string(connected) != ": connected\n\n" {
		t.Fatalf("合法强平主题 status=%d 首包=%q err=%v", resp.StatusCode, connected, err)
	}
	for _, topic := range []string{"crypto:liq:okx:ETHUSDT", "crypto:liq:bybit:BTCUSDT", "crypto:liq:okx:BTCUSDT:extra"} {
		if code := status(topic); code != http.StatusBadRequest {
			t.Fatalf("非法强平主题 %s status=%d", topic, code)
		}
	}
	// 永续未启用：强平主题 400。
	syncer.ReconfigurePerp(config.CryptoPerp{}, nil)
	if code := status("crypto:liq:okx:BTCUSDT"); code != http.StatusBadRequest {
		t.Fatalf("永续未启用强平主题应 400 status=%d", code)
	}
}
