package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/datasource/tdx"
	"market-thermometer/internal/job"
	"market-thermometer/internal/market"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

// newCloudTestServer 起一个带假全市场扫描（fakeCloudScan）、不联网的服务，供 v4 P6 的云图测试用。
func newCloudTestServer(t *testing.T) (*Server, *store.Store, http.Handler, []*http.Cookie) {
	t.Helper()
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "cloud-p6.db"), store.Open)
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
	srv.home.market.SetNewClient(func() tdx.MarketScanClient { return fakeCloudScan{} })
	srv.home.market.Start(func(func(context.Context)) bool { return true })
	fetchErr := func(context.Context, string) ([]string, error) { return nil, errors.New("测试不联网") }
	srv.cloudState().syncer.SetFetchers(fetchErr, fetchErr)
	h := srv.Handler()
	return srv, st, h, testAdminCookies(t, h)
}

func TestMarketCloudKlineReturnsOnlyTheTail(t *testing.T) {
	srv, st, h, cookies := newCloudTestServer(t)
	_ = srv
	ctx := t.Context()
	day := time.Date(2025, 1, 2, 0, 0, 0, 0, time.UTC)
	bars := make([]ds.StockBar, 0, 300)
	for i := 0; i < 300; i++ {
		bars = append(bars, ds.StockBar{Date: day.AddDate(0, 0, i).Format(time.DateOnly), Close: 10 + float64(i)/100, Mult: 1})
	}
	if err := st.SaveStockBars(ctx, "test", map[string][]ds.StockBar{"600519": bars}); err != nil {
		t.Fatal(err)
	}
	resp := getJSON(t, h, cookies, "/api/market/cloud/kline?code=600519").(map[string]any)
	dates := resp["dates"].([]any)
	closes := resp["close"].([]any)
	if len(dates) != cloudKlineDefault || len(closes) != cloudKlineDefault {
		t.Fatalf("默认最近 %d 根：%d / %d", cloudKlineDefault, len(dates), len(closes))
	}
	if dates[len(dates)-1] != bars[len(bars)-1].Date || dates[0] != bars[300-cloudKlineDefault].Date {
		t.Fatalf("取的是最后一段：%v … %v", dates[0], dates[len(dates)-1])
	}
	if _, ok := resp["open"]; ok {
		t.Fatalf("没有扩展数据时不给开高低（前端画收盘线）：%v", resp["open"])
	}
	if resp["source"] == "" {
		t.Fatal("要写数据来源")
	}
	for path, want := range map[string]int{
		"/api/market/cloud/kline?code=600519&n=10":   cloudKlineMin,
		"/api/market/cloud/kline?code=600519&n=9999": cloudKlineMax,
	} {
		got := getJSON(t, h, cookies, path).(map[string]any)
		if n := len(got["dates"].([]any)); n != want {
			t.Fatalf("%s：%d 根，想要 %d", path, n, want)
		}
	}
	empty := getJSON(t, h, cookies, "/api/market/cloud/kline?code=000001").(map[string]any)
	if n := len(empty["dates"].([]any)); n != 0 {
		t.Fatalf("本地没有日线：空序列，不报错（%d）", n)
	}
	for _, bad := range []string{"/api/market/cloud/kline?code=abc", "/api/market/cloud/kline?code=600519&n=x"} {
		if w := do(h, "GET", bad, "", cookies, ""); w.Code != http.StatusBadRequest {
			t.Fatalf("%s：HTTP %d", bad, w.Code)
		}
	}
	if w := do(h, "GET", "/api/market/cloud/kline?code=600519", "", nil, ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("未登录：HTTP %d", w.Code)
	}
}

func TestTailOf(t *testing.T) {
	a, b := 1.0, 2.0
	if got := tailOf([]*float64{&a, &b}, 2, 1); len(got) != 1 || *got[0] != 2 {
		t.Fatalf("tail：%v", got)
	}
	if got := tailOf([]*float64{&a}, 2, 1); got != nil {
		t.Fatalf("长度不齐返回 nil：%v", got)
	}
	if fmt.Sprint(tailOf([]string{}, 0, 0)) != "[]" {
		t.Fatal("空切片")
	}
}
