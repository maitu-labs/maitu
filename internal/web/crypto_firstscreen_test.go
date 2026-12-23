package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

// blockingSource 的 Klines 无视 ctx，一直阻塞到 release 关闭（模拟数据源不遵守 ctx）。
type blockingSource struct {
	release chan struct{}
}

func (blockingSource) Name() string { return "okx" }
func (b blockingSource) Klines(context.Context, string, string, int64, int64) ([]ds.Kline, error) {
	<-b.release // 故意无视 ctx，复现数据源不遵守超时的场景。
	return nil, nil
}
func (blockingSource) Price(context.Context, string) (float64, error) { return 0, nil }

func firstScreenServer(t *testing.T, src ds.KlineSource) (*store.Store, http.Handler, []*http.Cookie, time.Time) {
	t.Helper()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "firstscreen.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	hour := time.Hour.Milliseconds()
	if err := st.SaveKlinesMarket(context.Background(), "okx", "spot", "BTCUSDT", "1h", []ds.Kline{
		{T: now.UnixMilli() - 4*hour, Close: 1}, {T: now.UnixMilli() - 3*hour, Close: 2},
	}); err != nil {
		t.Fatal(err)
	}
	syncer := job.NewCryptoSyncer(st, []ds.KlineSource{src}, []string{"BTCUSDT"}, map[string]int{"1h": 7}, 0)
	hub, err := ds.NewHub(ds.Env{}, []string{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	hash, _ := bcrypt.GenerateFromPassword([]byte("correct-horse"), bcrypt.MinCost)
	srv := New(Options{PasswordHash: string(hash), Crypto: syncer}, st, hub, job.NewRunner(st, hub, market.CN, time.Now()))
	srv.now = func() time.Time { return now }
	h := srv.Handler()
	return st, h, testAdminCookies(t, h), now
}

// RP1：数据源阻塞超过 ctx 时，首屏仍须在预算内返回本地已有数据。
func TestCryptoKlinesFirstScreenBlockingSource(t *testing.T) {
	release := make(chan struct{})
	st, h, cookies, _ := firstScreenServer(t, blockingSource{release: release})
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/crypto/klines?symbol=BTCUSDT&interval=1h&venue=okx&to=0&live=1", nil)
		req.AddCookie(cookies[0])
		resp := httptest.NewRecorder()
		h.ServeHTTP(resp, req)
		done <- resp
		close(done) // 正文取走结果后，收尾里的 <-done 不必再等满 5 秒
	}()
	t.Cleanup(func() {
		close(release)
		select {
		case <-done:
		case <-time.After(5 * time.Second):
		}
		st.Close()
	})
	select {
	case resp := <-done:
		if resp.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", resp.Code, resp.Body.String())
		}
		var body struct {
			Klines []ds.Kline `json:"klines"`
		}
		if err := json.Unmarshal(resp.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if len(body.Klines) != 2 {
			t.Fatalf("应返回本地 2 根，实际 %d", len(body.Klines))
		}
	case <-time.After(7 * time.Second):
		t.Fatal("首屏超出 7 秒预算（数据源阻塞）")
	}
}

// RP1：写锁被占用（启动预热）时，首屏仍须在预算内返回本地数据，补拉在后台落盘。
func TestCryptoKlinesFirstScreenHeldWriteLock(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	freshT := now.UnixMilli() - time.Hour.Milliseconds()
	var mu sync.Mutex
	var calls []string
	src := venueStubSource{name: "okx", mu: &mu, calls: &calls, ks: []ds.Kline{{T: freshT, Close: 99}}}
	st, h, cookies, _ := firstScreenServer(t, src)
	release := st.HoldDuckWriteLock()
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/crypto/klines?symbol=BTCUSDT&interval=1h&venue=okx&to=0&live=1", nil)
		req.AddCookie(cookies[0])
		resp := httptest.NewRecorder()
		h.ServeHTTP(resp, req)
		done <- resp
		close(done) // 正文取走结果后，收尾里的 <-done 不必再等满 5 秒
	}()
	t.Cleanup(func() {
		release()
		// 等后台补拉落盘后再关库，避免关闭时写入仍在进行。
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			last, _ := st.KlineLastForVenue(context.Background(), "okx", "spot", "BTCUSDT", "1h")
			if last >= freshT {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		select {
		case <-done:
		case <-time.After(5 * time.Second):
		}
		st.Close()
	})
	select {
	case resp := <-done:
		if resp.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", resp.Code, resp.Body.String())
		}
		var body struct {
			Klines []ds.Kline `json:"klines"`
		}
		if err := json.Unmarshal(resp.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if len(body.Klines) != 2 {
			t.Fatalf("写锁占用时应返回本地 2 根，实际 %d", len(body.Klines))
		}
		for _, k := range body.Klines {
			if k.T == freshT {
				t.Fatal("写锁未释放时不应返回尚未落盘的新根")
			}
		}
	case <-time.After(7 * time.Second):
		t.Fatal("首屏超出 7 秒预算（写锁被占用）")
	}
}
