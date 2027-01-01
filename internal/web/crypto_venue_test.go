package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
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

// venueStubSource 是记录调用的现货桩源：按窗口返回固定 K 线，不发网络请求。
type venueStubSource struct {
	name  string
	mu    *sync.Mutex
	calls *[]string
	ks    []ds.Kline
}

func (v venueStubSource) Name() string { return v.name }
func (v venueStubSource) Klines(_ context.Context, _, _ string, from, to int64) ([]ds.Kline, error) {
	v.mu.Lock()
	*v.calls = append(*v.calls, v.name)
	v.mu.Unlock()
	var out []ds.Kline
	for _, k := range v.ks {
		if k.T >= from && k.T < to {
			out = append(out, k)
		}
	}
	return out, nil
}
func (v venueStubSource) Price(context.Context, string) (float64, error) { return 0, nil }

// X3：venue 参数单一交易所读取、回退规则、lastT 与元数据接口。
func TestCryptoKlinesVenueSelection(t *testing.T) {
	ctx := context.Background()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "venue-web.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	hour := time.Hour.Milliseconds()
	// okx 有 2 根（中间留缺口），binance 有 1 根正好在缺口上。
	if err := st.SaveKlinesMarket(ctx, "okx", "spot", "BTCUSDT", "1h", []ds.Kline{
		{T: now.UnixMilli() - 4*hour, Close: 1}, {T: now.UnixMilli() - 2*hour, Close: 3},
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveKlinesMarket(ctx, "binance", "spot", "BTCUSDT", "1h", []ds.Kline{
		{T: now.UnixMilli() - 3*hour, Close: 2},
	}); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var calls []string
	syncer := job.NewCryptoSyncer(st, []ds.KlineSource{
		venueStubSource{name: "okx", mu: &mu, calls: &calls},
		venueStubSource{name: "binance", mu: &mu, calls: &calls},
	}, []string{"BTCUSDT"}, map[string]int{"1h": 7}, 0)
	hub, err := ds.NewHub(ds.Env{}, []string{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	hash, _ := bcrypt.GenerateFromPassword([]byte("correct-horse"), bcrypt.MinCost)
	srv := New(Options{PasswordHash: string(hash), Crypto: syncer}, st, hub, job.NewRunner(st, hub, market.CN, time.Now()))
	srv.now = func() time.Time { return now }
	h := srv.Handler()

	unauth := httptest.NewRecorder()
	h.ServeHTTP(unauth, httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/crypto/klines?symbol=BTCUSDT&interval=1h&venue=okx", nil))
	if unauth.Code != http.StatusUnauthorized {
		t.Fatalf("未登录 status=%d", unauth.Code)
	}
	cookies := testAdminCookies(t, h)
	get := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1"+path, nil)
		req.AddCookie(cookies[0])
		resp := httptest.NewRecorder()
		h.ServeHTTP(resp, req)
		return resp
	}
	var body struct {
		Klines         []ds.Kline `json:"klines"`
		Venue          string     `json:"venue"`
		RequestedVenue string     `json:"requestedVenue"`
		Fallback       bool       `json:"fallback"`
		LastT          int64      `json:"lastT"`
		Source         string     `json:"source"`
	}
	decode := func(resp *httptest.ResponseRecorder) {
		t.Helper()
		if resp.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", resp.Code, resp.Body.String())
		}
		if err := json.Unmarshal(resp.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
	}

	// 来源恢复检查只读已落库数据，即使过期或缺失也不补拉。
	decode(get("/api/crypto/klines?symbol=BTCUSDT&interval=1h&venue=okx&local=1"))
	if len(body.Klines) != 2 || body.Venue != "okx" {
		t.Fatal("本地检查应返回已有的图")
	}
	decode(get("/api/crypto/klines?symbol=BTCUSDT&interval=1d&venue=binance&local=1"))
	if len(body.Klines) != 0 || !body.Fallback || len(calls) != 0 {
		t.Fatalf("空来源不应访问交易所：%+v %v", body, calls)
	}

	// venue=okx：只返回 okx 的 2 根，缺口不用 binance 补，也不调用 binance 源。
	decode(get("/api/crypto/klines?symbol=BTCUSDT&interval=1h&venue=okx"))
	if len(body.Klines) != 2 || body.Venue != "okx" || body.RequestedVenue != "okx" || body.Fallback || body.LastT != now.UnixMilli()-2*hour || body.Source != "okx" {
		t.Fatalf("venue=okx body=%+v", body)
	}
	mu.Lock()
	for _, c := range calls {
		if c == "binance" {
			mu.Unlock()
			t.Fatal("venue=okx 不应调用 binance 源")
		}
	}
	mu.Unlock()

	// to>0 左拖：本地见底也只向 okx 源拉取。
	decode(get("/api/crypto/klines?symbol=BTCUSDT&interval=1h&venue=okx&to=" + strconv.FormatInt(now.UnixMilli()-4*hour, 10) + "&limit=5"))
	mu.Lock()
	for _, c := range calls {
		if c == "binance" {
			mu.Unlock()
			t.Fatal("左拖不应调用 binance 源")
		}
	}
	mu.Unlock()

	// venue=binance：只返回 binance 的 1 根。
	decode(get("/api/crypto/klines?symbol=BTCUSDT&interval=1h&venue=binance"))
	if len(body.Klines) != 1 || body.Klines[0].Close != 2 || body.Venue != "binance" || body.Fallback {
		t.Fatalf("venue=binance body=%+v", body)
	}

	// venue=auto：合并 3 根。
	decode(get("/api/crypto/klines?symbol=BTCUSDT&interval=1h&venue=auto"))
	if len(body.Klines) != 3 || body.RequestedVenue != "auto" || body.Fallback {
		t.Fatalf("venue=auto body=%+v", body)
	}

	// 选定交易所一行数据都没有（perp 未同步）：回退 auto 结果并置 fallback=true。
	decode(get("/api/crypto/klines?symbol=BTCUSDT&interval=1h&venue=binance&market=perp"))
	if !body.Fallback || body.RequestedVenue != "binance" || len(body.Klines) != 0 {
		t.Fatalf("无数据应回退 body=%+v", body)
	}

	if resp := get("/api/crypto/klines?symbol=BTCUSDT&interval=1h&venue=bybit"); resp.Code != http.StatusBadRequest {
		t.Fatalf("非法 venue status=%d", resp.Code)
	}

	// 元数据：可选交易所、永续开关与品种、primary；SetPrimary 热生效。
	var meta struct {
		Configured  bool     `json:"configured"`
		Venues      []string `json:"venues"`
		PerpEnabled bool     `json:"perpEnabled"`
		PerpSymbols []string `json:"perpSymbols"`
		PerpVenues  []string `json:"perpVenues"`
		Primary     string   `json:"primary"`
	}
	resp := get("/api/crypto")
	if err := json.Unmarshal(resp.Body.Bytes(), &meta); err != nil || !meta.Configured || len(meta.Venues) != 2 || meta.PerpEnabled || len(meta.PerpVenues) != 0 || meta.Primary != "auto" {
		t.Fatalf("meta=%+v err=%v", meta, err)
	}
	syncer.SetPrimary("okx")
	st.SetCryptoPrimary("okx")
	resp = get("/api/crypto")
	if err := json.Unmarshal(resp.Body.Bytes(), &meta); err != nil || meta.Primary != "okx" {
		t.Fatalf("primary 热生效 meta=%+v err=%v", meta, err)
	}
}
