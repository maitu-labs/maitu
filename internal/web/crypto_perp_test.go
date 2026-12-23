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

// X2：永续只读 REST——资金费率/持仓量小驼峰输出，K 线 market=perp 与默认 spot 隔离，未登录 401。
func TestCryptoPerpREST(t *testing.T) {
	ctx := context.Background()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "perp-web.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	hour := time.Hour.Milliseconds()
	if err := st.SaveFundingRates(ctx, "okx", "BTCUSDT", []ds.FundingRate{{T: now.UnixMilli() - 8*hour, Rate: 0.0001}}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveFundingRates(ctx, "binance", "BTCUSDT", []ds.FundingRate{{T: now.UnixMilli() - 8*hour, Rate: 0.0002}}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveOpenInterest(ctx, "okx", "BTCUSDT", "1H", []ds.OpenInterest{{T: now.UnixMilli() - hour, OIUSD: 2900}}); err != nil {
		t.Fatal(err)
	}
	binanceOI := 120914.773
	if err := st.SaveOpenInterest(ctx, "binance", "BTCUSDT", "1H", []ds.OpenInterest{{T: now.UnixMilli() - hour, OI: &binanceOI, OIUSD: 6384940367.756}}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveKlinesMarket(ctx, "okx", "perp", "BTCUSDT", "1h", []ds.Kline{{T: now.UnixMilli() - 2*hour, Open: 1, High: 2, Low: 0.5, Close: 1.5, Volume: 10, Quote: 100}}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveKlines(ctx, "BTCUSDT", "1h", "okx", []ds.Kline{{T: now.UnixMilli() - 2*hour, Open: 9, High: 10, Low: 8, Close: 9.5, Volume: 20, Quote: 200}}); err != nil {
		t.Fatal(err)
	}
	hub, err := ds.NewHub(ds.Env{}, []string{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	hash, _ := bcrypt.GenerateFromPassword([]byte("correct-horse"), bcrypt.MinCost)
	syncer := job.NewCryptoSyncer(st, []ds.KlineSource{perpTestSpotSource{}}, []string{"BTCUSDT"}, map[string]int{"1h": 7}, 0)
	syncer.ReconfigurePerp(config.CryptoPerp{Enabled: true, Venues: []string{"okx"}, Symbols: []string{"BTCUSDT"},
		History: map[string]int{"1h": 7}, FundingDays: 7, OIPeriod: "1H", OIDays: 7}, nil)
	srv := New(Options{PasswordHash: string(hash), Crypto: syncer}, st, hub, job.NewRunner(st, hub, market.CN, time.Now()))
	srv.now = func() time.Time { return now }
	h := srv.Handler()

	unauth := httptest.NewRecorder()
	h.ServeHTTP(unauth, httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/crypto/perp/BTCUSDT/funding", nil))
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

	resp := get("/api/crypto/perp/BTCUSDT/funding?venue=okx")
	if resp.Code != http.StatusOK {
		t.Fatalf("funding status=%d body=%s", resp.Code, resp.Body.String())
	}
	var funding struct {
		Funding []store.FundingRatePoint `json:"funding"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &funding); err != nil || len(funding.Funding) != 1 || funding.Funding[0].Venue != "okx" || funding.Funding[0].Rate != 0.0001 {
		t.Fatalf("funding=%+v err=%v", funding, err)
	}
	resp = get("/api/crypto/perp/BTCUSDT/funding")
	if err := json.Unmarshal(resp.Body.Bytes(), &funding); err != nil || len(funding.Funding) != 2 {
		t.Fatalf("venue 为空应取全部：%+v err=%v", funding, err)
	}

	resp = get("/api/crypto/perp/BTCUSDT/oi?period=1H")
	if resp.Code != http.StatusOK {
		t.Fatalf("oi status=%d body=%s", resp.Code, resp.Body.String())
	}
	var oi struct {
		OI []struct {
			Venue  string   `json:"venue"`
			Period string   `json:"period"`
			OI     *float64 `json:"oi"`
			OIUSD  float64  `json:"oiUsd"`
		} `json:"oi"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &oi); err != nil || len(oi.OI) != 2 {
		t.Fatalf("oi=%+v err=%v", oi, err)
	}
	// RN2：OKX rubik 无币本位持仓量，oi 必须为 null；币安提供数值。
	for _, p := range oi.OI {
		switch p.Venue {
		case "okx":
			if p.OI != nil || p.OIUSD != 2900 || p.Period != "1H" {
				t.Fatalf("okx oi=%+v, want oi=null", p)
			}
		case "binance":
			if p.OI == nil || *p.OI != 120914.773 || p.OIUSD != 6384940367.756 {
				t.Fatalf("binance oi=%+v", p)
			}
		}
	}

	resp = get("/api/crypto/klines?symbol=BTCUSDT&interval=1h&market=perp")
	if resp.Code != http.StatusOK {
		t.Fatalf("perp klines status=%d body=%s", resp.Code, resp.Body.String())
	}
	var bars struct {
		Klines []ds.Kline `json:"klines"`
		Source string     `json:"source"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &bars); err != nil || len(bars.Klines) != 1 || bars.Klines[0].Close != 1.5 || bars.Source != "okx" {
		t.Fatalf("perp klines=%+v err=%v", bars, err)
	}
	resp = get("/api/crypto/klines?symbol=BTCUSDT&interval=1h")
	if resp.Code != http.StatusOK {
		t.Fatalf("默认 spot status=%d body=%s", resp.Code, resp.Body.String())
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &bars); err != nil || len(bars.Klines) != 1 || bars.Klines[0].Close != 9.5 {
		t.Fatalf("默认 spot klines=%+v err=%v", bars, err)
	}
	if resp = get("/api/crypto/klines?symbol=BTCUSDT&interval=1h&market=swap"); resp.Code != http.StatusBadRequest {
		t.Fatalf("非法 market status=%d", resp.Code)
	}
}

// perpTestSpotSource 是不发请求的现货桩源：只让同步器 Configured() 成立，K 线返回空。
type perpTestSpotSource struct{}

func (perpTestSpotSource) Name() string { return "okx" }
func (perpTestSpotSource) Klines(context.Context, string, string, int64, int64) ([]ds.Kline, error) {
	return nil, nil
}
func (perpTestSpotSource) Price(context.Context, string) (float64, error) { return 0, nil }
