package web

import (
	"encoding/json"
	"math"
	"net/http"
	"slices"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/store"
)

func TestOvernightWindows(t *testing.T) {
	srv, _, _ := newTestServerWithStore(t)
	for _, tc := range []struct {
		now      string
		recent   bool
		open     string
		base     string
		sessions []string
	}{
		{"2026-06-16 03:59", false, "2026-06-16", "2026-06-12", nil},
		{"2026-06-16 04:00", false, "2026-06-16", "2026-06-12", []string{"2026-06-15"}},
		{"2026-12-25 01:59", false, "2026-12-25", "2026-12-23", nil},
		{"2026-12-25 02:00", false, "2026-12-25", "2026-12-23", []string{"2026-12-24"}},
		{"2026-12-26 08:30", false, "2026-12-28", "2026-12-24", nil},
		{"2026-12-26 08:30", true, "2026-12-25", "2026-12-23", []string{"2026-12-24"}},
		{"2026-10-08 08:00", false, "2026-10-08", "2026-09-29", []string{"2026-09-30", "2026-10-01", "2026-10-02", "2026-10-05", "2026-10-06", "2026-10-07"}},
	} {
		now, err := time.ParseInLocation("2006-01-02 15:04", tc.now, ds.Shanghai)
		if err != nil {
			t.Fatal(err)
		}
		w, err := srv.overnightRange(t.Context(), now, tc.recent)
		if err != nil || w.Open.Format(time.DateOnly) != tc.open || w.Base != tc.base || !slices.Equal(w.Sessions, tc.sessions) {
			t.Errorf("%s recent=%t: %+v %v", tc.now, tc.recent, w, err)
		}
		if tc.recent && !w.Cutoff.Equal(w.Open) || !tc.recent && !w.Cutoff.Equal(now) {
			t.Errorf("错误的截止时刻 %+v", w)
		}
	}
}

func TestOvernightNDX(t *testing.T) {
	dates := []string{"a", "b", "c"}
	plugin := map[string]float64{"a": 100, "c": 98}
	global := map[string]float64{"b": 96, "c": 98}
	if m, _ := overnightNDX(dates, plugin, global); m != nil {
		t.Fatalf("不能跨源拼接 %+v", m)
	}
	global["a"] = 100
	if m, _ := overnightNDX(dates, plugin, global); m == nil || m.Source != "海外指数" || math.Abs(m.Change+2) > 1e-6 || m.Last <= 0 {
		t.Fatalf("应整段回落到海外指数 %+v", m)
	}
	plugin["b"] = 95
	if m, date := overnightNDX(dates, plugin, global); m != nil || date != "b" {
		t.Fatalf("中间日期有出入 %+v %q", m, date)
	}
}

func TestOvernightJustOpened(t *testing.T) {
	srv, _, _ := newTestServerWithStore(t)
	now := time.Date(2026, 12, 25, 9, 31, 0, 0, ds.Shanghai)
	w, err := srv.overnightRange(t.Context(), now, false)
	if err != nil || !w.Cutoff.Equal(now.Add(-time.Minute)) || !w.From.Before(w.Cutoff) {
		t.Fatalf("入口刚过期，应回看本次开盘 %+v %v", w, err)
	}
}

func TestOvernightContext(t *testing.T) {
	srv, h, st := newTestServerWithStore(t)
	now := time.Date(2026, 12, 26, 8, 0, 0, 0, ds.Shanghai)
	srv.now = func() time.Time { return now }
	ctx := t.Context()
	const path = "/api/home/overnight-context?recent=1"
	if do(h, http.MethodGet, path, "", nil, "").Code != http.StatusUnauthorized {
		t.Fatal("未登录应 401")
	}
	const a, b = "2026-12-23", "2026-12-24"
	if _, err := st.UpsertIntlBars(ctx, job.USMarketID, "NDX", "test", []store.IntlBar{{Date: a, Close: 100}, {Date: b, Close: 99}}); err != nil {
		t.Fatal(err)
	}
	for code, rows := range map[string][]ds.IndexDailyBar{
		"VIX":   {{Date: b, Close: 20}},
		"US10Y": {{Date: a, Close: 4.15}, {Date: b, Close: 4.21}},
	} {
		if err := st.UpsertIndexBars(ctx, "global:"+code, "test", rows, now); err != nil {
			t.Fatal(err)
		}
	}
	ts := time.Date(2026, 12, 25, 9, 30, 0, 0, ds.Shanghai).UnixMilli()
	if _, err := st.SaveNews(ctx, []ds.NewsItem{
		{ID: "old", Source: "x", TS: ts - 10000, Importance: 3, Title: "美股收盘", ClusterID: "one"},
		{ID: "dup", Source: "y", TS: ts - 8000, Importance: 2, Title: "美联储讲话", ClusterID: "one"},
		{ID: "copy", Source: "z", TS: ts - 3000, Importance: 2, Title: "财联社12月25日电，美股收盘。", ClusterID: "copy"},
		{ID: "next", Source: "x", TS: ts - 5000, Importance: 2, Title: "美债利率变化", ClusterID: "two"},
		{ID: "late", Source: "x", TS: ts, Importance: 3, Title: "美股盘后消息更新", ClusterID: "one"},
	}); err != nil {
		t.Fatal(err)
	}
	w := do(h, http.MethodGet, path, "", testAdminCookies(t, h), "")
	var out overnightContext
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || w.Code != http.StatusOK {
		t.Fatalf("%d %s %v", w.Code, w.Body, err)
	}
	if out.VIX != nil || out.US10Y == nil || math.Abs(out.US10Y.Change-6) > 1e-6 || out.NDX == nil || math.Abs(out.NDX.Change+1) > 1e-6 {
		t.Fatalf("首尾日和单位 %s", w.Body)
	}
	if len(out.News) != 2 || out.News[0].ID != "old" || out.News[1].ID != "next" {
		t.Fatalf("按重要性、时间排序，开盘时截断并跨类去重 %+v", out.News)
	}
}

func TestOvernightHeadline(t *testing.T) {
	a := "日本11月求才求职比1.2，预期1.19。"
	b := "财联社12月25日电，日本11月求才求职比1.2，预期1.19，前值1.19。"
	if overnightHeadlineKey(a) != overnightHeadlineKey(b) || overnightHeadlineKey(a) == overnightHeadlineKey("日本11月求才求职比1.21，预期1.19。") {
		t.Fatal("只合并不同电头或补充前值的同一快讯，不合并不同公布值")
	}
}
