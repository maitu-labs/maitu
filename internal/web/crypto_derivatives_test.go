package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"market-thermometer/internal/config"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

func derivativesServer(t *testing.T, st *store.Store, perp config.CryptoPerp, now time.Time) http.Handler {
	t.Helper()
	hub, err := ds.NewHub(ds.Env{}, []string{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	hash, _ := bcrypt.GenerateFromPassword([]byte("correct-horse"), bcrypt.MinCost)
	syncer := job.NewCryptoSyncer(st, []ds.KlineSource{perpTestSpotSource{}}, []string{"BTCUSDT"}, map[string]int{"1h": 7}, 0)
	syncer.ReconfigurePerp(perp, nil)
	srv := New(Options{PasswordHash: string(hash), Crypto: syncer}, st, hub, job.NewRunner(st, hub, market.CN, time.Now()))
	srv.now = func() time.Time { return now }
	return srv.Handler()
}

func enabledPerpCfg() config.CryptoPerp {
	return config.CryptoPerp{Enabled: true, Venues: []string{"okx"}, Symbols: []string{"BTCUSDT"},
		History: map[string]int{"1h": 7}, FundingDays: 7, OIPeriod: "1H", OIDays: 7}
}

// X4：derivatives REST 鉴权、400 校验（永续未启用/品种或 venue 未配置/days 越界）、200 小驼峰字段与空数组。
func TestCryptoPerpDerivativesREST(t *testing.T) {
	ctx := context.Background()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "deriv-web.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	hour := time.Hour.Milliseconds()
	day := 24 * hour
	n := now.UnixMilli()
	if err := st.SaveFundingRates(ctx, "okx", "BTCUSDT", []ds.FundingRate{{T: n - 8*hour, Rate: 0.0004}, {T: n, Rate: 0.0004}}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveOpenInterest(ctx, "okx", "BTCUSDT", "1H", []ds.OpenInterest{{T: n - day, OIUSD: 100}, {T: n, OIUSD: 120}}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveKlinesMarket(ctx, "okx", "perp", "BTCUSDT", "1h", []ds.Kline{{T: n - day, Close: 100.05}, {T: n, Close: 101}}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveKlinesMarket(ctx, "okx", "spot", "BTCUSDT", "1h", []ds.Kline{{T: n - day, Close: 100}, {T: n, Close: 100}}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveLongShort(ctx, "okx", "BTCUSDT", "1H", []ds.LongShort{{T: n, Ratio: 3.9}}); err != nil {
		t.Fatal(err)
	}
	h := derivativesServer(t, st, enabledPerpCfg(), now)
	unauth := httptest.NewRecorder()
	h.ServeHTTP(unauth, httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/crypto/perp/BTCUSDT/derivatives?venue=okx", nil))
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
	// X4：元数据暴露 perpVenues（合约指标面板交易所切换只列 perp.venues）。
	var meta struct {
		PerpVenues []string `json:"perpVenues"`
	}
	if resp := get("/api/crypto"); json.Unmarshal(resp.Body.Bytes(), &meta) != nil || len(meta.PerpVenues) != 1 || meta.PerpVenues[0] != "okx" {
		t.Fatalf("perpVenues=%+v", meta)
	}
	for _, path := range []string{
		"/api/crypto/perp/BTCUSDT/derivatives",                    // 缺 venue
		"/api/crypto/perp/BTCUSDT/derivatives?venue=binance",      // venue 未配置
		"/api/crypto/perp/BTCUSDT/derivatives?venue=bybit",        // 非法 venue
		"/api/crypto/perp/ETHUSDT/derivatives?venue=okx",          // 品种未配置
		"/api/crypto/perp/BTCUSDT/derivatives?venue=okx&days=0",   // days 越界
		"/api/crypto/perp/BTCUSDT/derivatives?venue=okx&days=31",  // days 越界
		"/api/crypto/perp/BTCUSDT/derivatives?venue=okx&days=abc", // days 非法
	} {
		if resp := get(path); resp.Code != http.StatusBadRequest {
			t.Fatalf("%s status=%d body=%s", path, resp.Code, resp.Body.String())
		}
	}
	resp := get("/api/crypto/perp/BTCUSDT/derivatives?venue=okx&days=7")
	if resp.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", resp.Code, resp.Body.String())
	}
	var d struct {
		Symbol  string `json:"symbol"`
		Venue   string `json:"venue"`
		Days    int    `json:"days"`
		Funding []struct {
			T          int64    `json:"t"`
			Rate       float64  `json:"rate"`
			Annualized *float64 `json:"annualized"`
		} `json:"funding"`
		OI []struct {
			T     int64    `json:"t"`
			OI    *float64 `json:"oi"`
			OIUSD float64  `json:"oiUsd"`
			Price *float64 `json:"price"`
		} `json:"oi"`
		Basis []struct {
			T        int64   `json:"t"`
			Perp     float64 `json:"perp"`
			Spot     float64 `json:"spot"`
			Basis    float64 `json:"basis"`
			BasisPct float64 `json:"basisPct"`
		} `json:"basis"`
		LSR []struct {
			T     int64   `json:"t"`
			Ratio float64 `json:"ratio"`
		} `json:"lsr"`
		Signals []struct {
			Kind    string   `json:"kind"`
			Status  string   `json:"status"`
			Venue   string   `json:"venue"`
			Reasons []string `json:"reasons"`
			AsOf    int64    `json:"asOf"`
		} `json:"signals"`
		AsOf struct {
			Funding int64 `json:"funding"`
			OI      int64 `json:"oi"`
			Basis   int64 `json:"basis"`
			LSR     int64 `json:"lsr"`
		} `json:"asOf"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &d); err != nil {
		t.Fatal(err)
	}
	if d.Symbol != "BTCUSDT" || d.Venue != "okx" || d.Days != 7 || len(d.Funding) != 2 || len(d.OI) != 2 || len(d.Basis) != 2 || len(d.LSR) != 1 {
		t.Fatalf("derivatives=%+v", d)
	}
	if d.Funding[1].Annualized == nil || d.OI[1].Price == nil || *d.OI[1].Price != 101 || d.OI[1].OI != nil {
		t.Fatalf("年化/叠加价/oi null funding=%+v oi=%+v", d.Funding, d.OI)
	}
	if d.Basis[1].BasisPct != 0.01 || d.AsOf.Funding != n || d.AsOf.LSR != n {
		t.Fatalf("basis/asOf=%+v %+v", d.Basis, d.AsOf)
	}
	if len(d.Signals) != 1 || d.Signals[0].Kind != "overheat" || d.Signals[0].Status != "triggered" || d.Signals[0].Venue != "okx" || len(d.Signals[0].Reasons) != 3 {
		t.Fatalf("signals=%+v", d.Signals)
	}
	// 永续未启用 → 400。
	hDisabled := derivativesServer(t, st, config.CryptoPerp{}, now)
	cookies2 := testAdminCookies(t, hDisabled)
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/crypto/perp/BTCUSDT/derivatives?venue=okx", nil)
	req.AddCookie(cookies2[0])
	resp2 := httptest.NewRecorder()
	hDisabled.ServeHTTP(resp2, req)
	if resp2.Code != http.StatusBadRequest {
		t.Fatalf("永续未启用 status=%d", resp2.Code)
	}
}

// X4：resonance 新增 derivatives 字段——永续未启用为 null 且旧字段不变；启用后非 null 且旧字段仍不变。
func TestCryptoResonanceDerivatives(t *testing.T) {
	ctx := context.Background()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "resonance-web.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	hour := time.Hour.Milliseconds()
	var hourly []ds.Kline
	for i := range 60 {
		price := 100 + float64(i)
		hourly = append(hourly, ds.Kline{T: now.UnixMilli() - int64(60-i)*hour, Open: price - 1, High: price + 1, Low: price - 2, Close: price, Volume: 1, Quote: 1})
	}
	if err := st.SaveKlines(ctx, "BTCUSDT", "1h", "okx", hourly); err != nil {
		t.Fatal(err)
	}
	type resonanceBody struct {
		Periods     []json.RawMessage `json:"periods"`
		Up          int               `json:"up"`
		Down        int               `json:"down"`
		Ready       int               `json:"ready"`
		Derivatives *struct {
			Signals []struct {
				Kind   string `json:"kind"`
				Status string `json:"status"`
			} `json:"signals"`
		} `json:"derivatives"`
	}
	getResonance := func(h http.Handler) resonanceBody {
		cookies := testAdminCookies(t, h)
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/crypto/resonance?symbol=BTCUSDT", nil)
		req.AddCookie(cookies[0])
		resp := httptest.NewRecorder()
		h.ServeHTTP(resp, req)
		if resp.Code != http.StatusOK {
			t.Fatalf("resonance status=%d body=%s", resp.Code, resp.Body.String())
		}
		var body resonanceBody
		if err := json.Unmarshal(resp.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		return body
	}
	// 永续未启用：derivatives null。
	disabled := getResonance(derivativesServer(t, st, config.CryptoPerp{}, now))
	if disabled.Derivatives != nil {
		t.Fatalf("永续未启用 derivatives 应为 null：%+v", disabled.Derivatives)
	}
	// 启用永续：derivatives 非 null，旧字段不变。
	enabled := getResonance(derivativesServer(t, st, enabledPerpCfg(), now))
	if enabled.Derivatives == nil {
		t.Fatal("永续启用 derivatives 应非 null")
	}
	// RQ4：resonance 的 signals 同样带 status；本例无资金费率/持仓量数据，应均为 insufficient。
	for _, sig := range enabled.Derivatives.Signals {
		if sig.Status != "insufficient" && sig.Status != "triggered" {
			t.Fatalf("resonance signal 缺少合法 status：%+v", sig)
		}
	}
	if enabled.Up != disabled.Up || enabled.Down != disabled.Down || enabled.Ready != disabled.Ready || len(enabled.Periods) != len(disabled.Periods) {
		t.Fatalf("旧字段被改变 disabled=%+v enabled=%+v", disabled, enabled)
	}
}
