package web

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

func newStreamTestServer(t *testing.T) (*Server, http.Handler) {
	t.Helper()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "stream-mux.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	hub, err := datasource.NewHub(datasource.Env{}, []string{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte("correct-horse"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	srv := New(Options{PasswordHash: string(hash), Crypto: job.NewCryptoSyncer(st, nil, nil, nil, 0)}, st, hub, job.NewRunner(st, hub, market.CN, time.Now()))
	return srv, srv.Handler()
}

type sseFrame struct {
	event string
	data  string
}

// openStream 发起 SSE 请求；200 时读取首个注释帧，返回逐帧读取器与关闭函数。
// v4 P1：mux 连接的 hello 帧（连接 id）不进逐帧读取器，需要时用 openStreamHello。
func openStream(t *testing.T, ts *httptest.Server, cookie *http.Cookie, query string) (int, <-chan sseFrame, func()) {
	t.Helper()
	code, frames, _, closeStream := openStreamHello(t, ts, cookie, query)
	return code, frames, closeStream
}

// openStreamHello 同 openStream，另返回 hello 帧的通道（mux 连接建立后推送一次，data 为 {"topic":"","data":{"id":…}}）。
func openStreamHello(t *testing.T, ts *httptest.Server, cookie *http.Cookie, query string) (int, <-chan sseFrame, <-chan string, func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/stream?"+query, nil)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	req.AddCookie(cookie)
	resp, err := ts.Client().Do(req)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		cancel()
		return resp.StatusCode, nil, nil, func() {}
	}
	frames := make(chan sseFrame, 64)
	hello := make(chan string, 1)
	var wg sync.WaitGroup
	wg.Go(func() {
		defer close(frames)
		scanner := bufio.NewScanner(resp.Body)
		scanner.Buffer(make([]byte, 64*1024), 1<<20)
		var frame sseFrame
		for scanner.Scan() {
			line := scanner.Text()
			switch {
			case line == "":
				if frame.event == "hello" {
					select {
					case hello <- frame.data:
					default:
					}
				} else if frame.event != "" || frame.data != "" {
					frames <- frame
				}
				frame = sseFrame{}
			case strings.HasPrefix(line, "event: "):
				frame.event = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				frame.data = strings.TrimPrefix(line, "data: ")
			}
		}
	})
	return resp.StatusCode, frames, hello, func() {
		cancel()
		resp.Body.Close()
		wg.Wait()
	}
}

// P9-B1：单条 mux 连接同时订阅 news / news:important / alerts / pm，事件按来源主题打包且互不干扰。
func TestStreamMuxFansOutAllTopicsOnOneConnection(t *testing.T) {
	srv, h := newStreamTestServer(t)
	cookies := testAdminCookies(t, h)
	ts := httptest.NewServer(h)
	defer ts.Close()
	code, frames, closeStream := openStream(t, ts, cookies[0], "topics=news,news:important,alerts,pm&mux=1")
	defer closeStream()
	if code != http.StatusOK {
		t.Fatalf("mux stream status=%d", code)
	}
	type envelope struct {
		Topic string          `json:"topic"`
		Data  json.RawMessage `json:"data"`
	}
	seen := map[string]int{}
	next := func() (string, envelope) {
		select {
		case frame, ok := <-frames:
			if !ok {
				t.Fatal("stream closed early")
			}
			var env envelope
			if err := json.Unmarshal([]byte(frame.data), &env); err != nil {
				t.Fatalf("frame %q not an envelope: %v", frame.data, err)
			}
			return frame.event, env
		case <-time.After(3 * time.Second):
			t.Fatalf("timed out waiting for frame; seen=%v", seen)
		}
		return "", envelope{}
	}
	event, env := next()
	if event != "tick" || env.Topic != "pm" || !strings.Contains(string(env.Data), `"at"`) {
		t.Fatalf("first frame should be pm tick, got %s %+v", event, env)
	}
	srv.liveQuotes.Publish("alerts", job.LiveEvent{Type: "alert_triggered", Data: map[string]any{"id": 7}})
	srv.liveQuotes.PublishNews(datasource.NewsItem{ID: "n1", Title: "重要", FirstSeen: 3, Importance: 2})
	for len(seen) < 3 {
		event, env := next()
		if event == "tick" {
			continue
		}
		key := event + "@" + env.Topic
		seen[key]++
		switch key {
		case "alert_triggered@alerts":
			if !strings.Contains(string(env.Data), `"id":7`) {
				t.Fatalf("alert payload %s", env.Data)
			}
		case "news@news", "news@news:important":
			if !strings.Contains(string(env.Data), `"id":"n1"`) {
				t.Fatalf("news payload %s", env.Data)
			}
		default:
			t.Fatalf("unexpected frame %s", key)
		}
	}
	for key, count := range seen {
		if count != 1 {
			t.Fatalf("%s delivered %d times", key, count)
		}
	}
}

// P9-B1：固定主题不计入 16 个 A 股行情主题配额；超过 16 个行情主题仍拒绝。
func TestStreamQuotaExcludesFixedTopics(t *testing.T) {
	_, h := newStreamTestServer(t)
	cookies := testAdminCookies(t, h)
	ts := httptest.NewServer(h)
	defer ts.Close()
	quotes := func(n int) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = fmt.Sprintf("quote:stock:%06d", 600000+i)
		}
		return out
	}
	fixed := []string{"news", "news:important", "alerts", "pm"}
	code, _, closeStream := openStream(t, ts, cookies[0], "mux=1&topics="+strings.Join(append(quotes(16), fixed...), ","))
	closeStream()
	if code != http.StatusOK {
		t.Fatalf("16 quote topics + fixed topics status=%d", code)
	}
	code, _, closeStream = openStream(t, ts, cookies[0], "mux=1&topics="+strings.Join(append(quotes(17), "news"), ","))
	closeStream()
	if code != http.StatusBadRequest {
		t.Fatalf("17 quote topics status=%d", code)
	}
	code, _, closeStream = openStream(t, ts, cookies[0], "topics=pm,bogus&mux=1")
	closeStream()
	if code != http.StatusBadRequest {
		t.Fatalf("invalid topic status=%d", code)
	}
}

// P9-B1：并发 SSE 连接数受单会话与全局上限保护，超限 429，断开后释放名额。
func TestStreamConnectionLimits(t *testing.T) {
	srv, h := newStreamTestServer(t)
	srv.streamSlots.sessionLimit = 2
	srv.streamSlots.totalLimit = 3
	a := testAdminCookies(t, h)[0]
	b := testAdminCookies(t, h)[0]
	if a.Value == b.Value {
		t.Fatal("expected two distinct sessions")
	}
	ts := httptest.NewServer(h)
	defer ts.Close()
	var closers []func()
	open := func(cookie *http.Cookie, want int) {
		t.Helper()
		code, _, closeStream := openStream(t, ts, cookie, "topics=alerts&mux=1")
		if code != want {
			closeStream()
			t.Fatalf("status=%d want %d", code, want)
		}
		closers = append(closers, closeStream)
	}
	open(a, http.StatusOK)
	open(a, http.StatusOK)
	open(a, http.StatusTooManyRequests) // 单会话上限
	open(b, http.StatusOK)
	open(b, http.StatusTooManyRequests) // 全局上限
	// 旧版 PM tick 路径同样计数。
	if code, _, closeStream := openStream(t, ts, b, "topics=pm"); code != http.StatusTooManyRequests {
		closeStream()
		t.Fatalf("legacy pm stream status=%d", code)
	}
	closers[0]()
	waitSlots := func(key string, wantSession, wantTotal int) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for {
			session, total := srv.streamSlots.counts(key)
			if session == wantSession && total == wantTotal {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("slots session=%d total=%d want %d/%d", session, total, wantSession, wantTotal)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	waitSlots(a.Value, 1, 2)
	open(b, http.StatusOK)
	for _, closeStream := range closers[1:] {
		closeStream()
	}
	waitSlots(a.Value, 0, 0)
	waitSlots(b.Value, 0, 0)
}

func TestStreamLimiterConcurrentAcquireRelease(t *testing.T) {
	var limiter streamLimiter
	limiter.sessionLimit = 4
	limiter.totalLimit = 6
	var wg sync.WaitGroup
	var mu sync.Mutex
	maxTotal := 0
	for i := range 32 {
		wg.Go(func() {
			key := fmt.Sprintf("s%d", i%3)
			for range 50 {
				release, ok := limiter.acquire(key)
				if !ok {
					continue
				}
				session, total := limiter.counts(key)
				mu.Lock()
				if total > maxTotal {
					maxTotal = total
				}
				mu.Unlock()
				if session > 4 || total > 6 {
					t.Errorf("limit exceeded session=%d total=%d", session, total)
				}
				release()
				release() // 幂等
			}
		})
	}
	wg.Wait()
	if _, total := limiter.counts("s0"); total != 0 {
		t.Fatalf("total after release=%d", total)
	}
	if maxTotal == 0 {
		t.Fatal("no slot was ever acquired")
	}
}

// v4 P18（复评 P2-6）：jobs 主题是固定主题（不占行情配额），订阅后推一次当前任务状态（与 GET /api/jobs/current 同一数据），
// 之后只在变化时推。
func TestStreamJobsTopicPushesCurrentJob(t *testing.T) {
	_, h := newStreamTestServer(t)
	cookies := testAdminCookies(t, h)
	ts := httptest.NewServer(h)
	defer ts.Close()
	code, frames, closeStream := openStream(t, ts, cookies[0], "topics=jobs,news&mux=1")
	defer closeStream()
	if code != http.StatusOK {
		t.Fatalf("jobs topic status=%d", code)
	}
	deadline := time.After(5 * time.Second)
	for {
		select {
		case frame, ok := <-frames:
			if !ok {
				t.Fatal("stream closed early")
			}
			if frame.event != "job_status" {
				continue
			}
			var env struct {
				Topic string          `json:"topic"`
				Data  json.RawMessage `json:"data"`
			}
			if err := json.Unmarshal([]byte(frame.data), &env); err != nil || env.Topic != "jobs" {
				t.Fatalf("job_status frame %q: %v", frame.data, err)
			}
			if string(env.Data) != "null" {
				t.Fatalf("idle server should push null, got %s", env.Data)
			}
			return
		case <-deadline:
			t.Fatal("no job_status frame within 5s")
		}
	}
}
