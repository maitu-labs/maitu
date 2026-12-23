package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"market-thermometer/internal/config"
	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
)

// 保存模块开关后要马上通知后台采集；模块关着时数据健康不出现“加密行情缺失”，数据新鲜度写“没有打开”。
func TestModuleSwitchDrivesCollection(t *testing.T) {
	srv, _, st := newTestServerWithStore(t)
	cfg := config.Default()
	srv.opt.Crypto = job.NewCryptoSyncer(st, []ds.KlineSource{perpTestSpotSource{}}, []string{"BTCUSDT"}, map[string]int{"1h": 7}, 0)
	srv.opt.Modules = job.NewModuleGate(st, func() *config.Config { return cfg })
	woken := 0
	srv.opt.OnModules = func() { woken++ }
	ctx := t.Context()
	if _, shown := srv.cryptoHealth(ctx, srv.now()); shown {
		t.Fatal("加密模块没打开：数据健康不列加密行情")
	}
	if f, err := srv.cryptoFreshness(ctx, srv.now()); err != nil || f.Status != "disabled" {
		t.Fatalf("数据新鲜度：%+v %v", f, err)
	}
	w := httptest.NewRecorder()
	if srv.uiModulesSave(w, httptest.NewRequest(http.MethodPut, "/api/modules", strings.NewReader(`{"crypto":true}`))); w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body)
	}
	if woken != 1 {
		t.Fatalf("保存开关后要通知采集：%d", woken)
	}
	if _, shown := srv.cryptoHealth(ctx, srv.now()); !shown {
		t.Fatal("打开后照常检查加密行情")
	}
}
