package web

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/store"
)

func TestPaletteSearchDistinguishesSameCode(t *testing.T) {
	f := newHoldingsFixture(t)
	ctx, now := t.Context(), time.Now()
	if err := f.st.UpsertStockList(ctx, []ds.Stock{{Code: "600000", Kind: ds.KindStock}}, now); err != nil {
		t.Fatal(err)
	}
	if err := f.st.ReplaceFundInfo(ctx, []ds.FundInfo{{Code: "600000", Name: "同码场外基金"}}, now); err != nil {
		t.Fatal(err)
	}
	if err := f.st.WatchStock(ctx, store.SecOFund, "600000", now); err != nil {
		t.Fatal(err)
	}
	for _, palette := range []string{"", "&palette=1"} {
		w := httptest.NewRecorder()
		f.srv.searchSecurities(w, httptest.NewRequest("GET", "/api/securities/search?q=600000"+palette, nil))
		var resp struct{ Items []paletteHit }
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil || len(resp.Items) != 2 {
			t.Fatalf("search: %v, items: %+v", err, resp.Items)
		}
		for _, hit := range resp.Items {
			if hit.Held != (palette != "" && hit.Kind == ds.KindStock) || hit.Watched != (palette != "" && hit.Kind == store.SecOFund) {
				t.Fatalf("同码不同品种不能共享持仓或自选标记: %+v", hit)
			}
		}
	}
}
