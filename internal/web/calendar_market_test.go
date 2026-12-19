package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/store"
)

// v5 W7：资讯页日历“全市场”范围（scope=market）只返回今天起的公司事件，按日期排序，最多 marketCalendarLimit 条。
func TestCalendarMarketScopeFromTodaySortedAndCapped(t *testing.T) {
	h, st := newTestServerStore(t)
	cookies := testAdminCookies(t, h)
	ctx := t.Context()
	now := time.Now()
	day := func(offset int) string { return now.In(ds.Shanghai).AddDate(0, 0, offset).Format(time.DateOnly) }
	events := []store.CorporateEvent{
		{Kind: store.SecStock, Code: "600000", Type: "earnings", Date: day(-2), Title: "已过去", Source: "csv"},
		{Kind: store.SecStock, Code: "000001", Type: "earnings", Date: day(5), Title: "较远", Source: "csv"},
		{Kind: store.SecStock, Code: "600519", Type: "lockup", Date: day(0), Title: "今天", Source: "csv"},
	}
	if err := st.ImportCorporateEvents(ctx, events, now); err != nil {
		t.Fatal(err)
	}
	var out struct {
		Scope     string           `json:"scope"`
		From      string           `json:"from"`
		Truncated bool             `json:"truncated"`
		Items     []map[string]any `json:"items"`
	}
	get := func() {
		t.Helper()
		w := do(h, http.MethodGet, "/api/calendar/events?scope=market", "", cookies, "")
		if w.Code != http.StatusOK {
			t.Fatalf("status %d %s", w.Code, w.Body)
		}
		out.Items = nil
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
	}
	get()
	if out.Scope != "market" || out.From != day(0) || out.Truncated {
		t.Fatalf("market calendar header = %+v", out)
	}
	if len(out.Items) != 2 || out.Items[0]["title"] != "今天" || out.Items[1]["title"] != "较远" {
		t.Fatalf("market calendar items = %+v", out.Items)
	}
	for _, item := range out.Items {
		if item["series"] != nil || item["code"] == nil {
			t.Fatalf("market scope must only return corporate events: %+v", item)
		}
	}

	more := make([]store.CorporateEvent, 0, marketCalendarLimit)
	for i := range marketCalendarLimit {
		more = append(more, store.CorporateEvent{Kind: store.SecStock, Code: "600000", Type: "survey", Date: day(10), Title: fmt.Sprintf("调研 %d", i), Source: "csv"})
	}
	if err := st.ImportCorporateEvents(ctx, more, now); err != nil {
		t.Fatal(err)
	}
	get()
	if !out.Truncated || len(out.Items) != marketCalendarLimit || out.Items[0]["title"] != "今天" {
		t.Fatalf("market calendar must keep the nearest %d events: truncated=%v len=%d first=%v", marketCalendarLimit, out.Truncated, len(out.Items), out.Items[0])
	}
}
