package web

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
)

// v7-W5：因子研究进页先给上次的结果。新日线入库后，接口立刻返回上一次算好的结果（stale=true、asOf 是旧的数据日期），
// 同时在后台算最新一期；算完再请求拿到的是新的（stale=false、asOf 前进）。
func TestFactorResearchServesLastResultWhileUpdating(t *testing.T) {
	_, h, st := newTestServerWithStore(t)
	ctx := context.Background()
	ck := testAdminCookies(t, h)
	put := func(date string) {
		t.Helper()
		if err := st.SaveStockBars(ctx, "test", map[string][]ds.StockBar{"600000": {{Date: date, Close: 10, Mult: 1}}}); err != nil {
			t.Fatal(err)
		}
	}
	type resp struct {
		AsOf     string `json:"asOf"`
		Stale    bool   `json:"stale"`
		Updating bool   `json:"updating"`
	}
	get := func() resp {
		t.Helper()
		w := do(h, http.MethodGet, "/api/screener/factor-research", "", ck, "http://mt.local")
		var v resp
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &v) != nil {
			t.Fatalf("factor research: %d %s", w.Code, w.Body)
		}
		return v
	}
	put("2026-12-17")
	first := get()
	if first.Stale || first.AsOf != "2026-12-17" {
		t.Fatalf("第一次没有上次结果，应等算完并给出当前数据日期：%+v", first)
	}
	put("2026-12-18")
	second := get()
	if !second.Stale || second.AsOf != "2026-12-17" {
		t.Fatalf("新日线入库后应先给上次的结果：%+v", second)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		v := get()
		if !v.Stale {
			if v.AsOf != "2026-12-18" || v.Updating {
				t.Fatalf("后台算完后应换成新的一期：%+v", v)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("后台没有算完：%+v", v)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
