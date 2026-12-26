package web

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/store"
)

func TestOvernightOpenEndpoint(t *testing.T) {
	s, h, st := newTestServerWithStore(t)
	s.now = func() time.Time { return time.Date(2026, 12, 26, 10, 0, 0, 0, ds.Shanghai) }
	ctx := t.Context()
	const path = "/api/home/overnight-open?recent=1&date=2026-12-24&side="
	if do(h, http.MethodGet, path+"down", "", nil, "").Code != http.StatusUnauthorized {
		t.Fatal("未登录应 401")
	}
	cookies := testAdminCookies(t, h)
	get := func(side string) int { return do(h, http.MethodGet, path+side, "", cookies, "").Code }
	if get("down") != http.StatusConflict {
		t.Fatal("无日线不给样本")
	}
	if _, err := st.UpsertIntlBars(ctx, job.USMarketID, "NDX", "test", []store.IntlBar{{Date: "2026-12-23", Close: 100}, {Date: "2026-12-24", Close: 98}}); err != nil {
		t.Fatal(err)
	}
	if get("up") != http.StatusConflict {
		t.Fatal("实际下跌，不能选上涨组")
	}
	if err := st.WatchStock(ctx, store.SecStock, "600123", s.now()); err != nil {
		t.Fatal(err)
	}
	w := do(h, http.MethodGet, path+"down&page=99999", "", cookies, "")
	var v openComparison
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil || w.Code != http.StatusOK || v.Page != 0 || v.Group != "watch" || len(v.Rows) != 1 || v.Rows[0].Status != "few" {
		t.Fatalf("无持仓回落到自选，不足时不显示方向 %d %s", w.Code, w.Body)
	}
}
