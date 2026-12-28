package cninfo

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
)

func TestFundNotice(t *testing.T) {
	now := time.Date(2026, 12, 26, 13, 0, 0, 0, ds.Shanghai)
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != "POST" || r.FormValue("seDate") != "2026-12-20~2026-12-26" || r.FormValue("column") != "fund" || r.FormValue("pageNum") != "1" || r.FormValue("sortType") != "desc" || r.FormValue("searchkey") == "" {
			t.Errorf("请求 %v", r.Form)
		}
		item := func(code, title, id, day, path string) map[string]any {
			d, _ := time.ParseInLocation(time.DateOnly, day, ds.Shanghai)
			if path == "" {
				path = "finalpage/" + day + "/" + id + ".PDF"
			}
			return map[string]any{"secCode": code, "announcementId": id, "announcementTitle": title, "announcementTime": d.UnixMilli(), "adjunctUrl": path}
		}
		rows := []map[string]any{
			item("159655", "华夏基金<em>溢价</em>风险提示及停复牌公告", "1", "2026-12-25", ""),
			item("161226", "白银基金溢价风险提示公告", "2", "2026-12-25", ""),
			item("159655", "旧的溢价提示公告", "3", "2026-12-24", ""),
			item("163407", "暂停接受大额&amp;定投申购公告", "4", "2026-12-25", ""),
			item("160416", "招募说明书与申购费用", "5", "2026-12-26", ""),
			item("160416", "停牌公告", "6", "2026-12-19", ""),
			item("160416", "复牌公告", "7", "2026-12-25", "finalpage/2026-12-25/7.PDF?redirect=x"),
			item("160416", "溢价公告", "8", "2026-12-25", "//example.invalid/finalpage/2026-12-25/8.PDF"),
			item("160416", "暂停申购", "9", "2026-12-25", "finalpage/2026-12-25/2.PDF"),
			item("160416", "停复牌", "10", "2026-12-25", "finalpage/2026-12-24/10.PDF"),
			item("160416", "停复牌", "11", "2026-12-27", ""),
			item("513100", "溢价风险", "12", "2026-12-25", ""),
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"announcements": rows, "totalAnnouncement": 200, "hasMore": true})
	}))
	defer srv.Close()
	c := New(srv.Client())
	c.QueryURL, c.Interval = srv.URL, 0
	for code, want := range map[string]string{"159655": "华夏基金溢价风险提示及停复牌公告", "161226": "白银基金溢价风险提示公告", "163407": "暂停接受大额&定投申购公告", "160416": "", "513100": ""} {
		got := c.FundNotice(t.Context(), code, now)
		if got.Title != want || want != "" && (got.Code != code || got.Date != "2026-12-25") {
			t.Fatalf("%s: %+v", code, got)
		}
	}
	if calls.Load() != 4 {
		t.Fatalf("应共用一次四个风险词的查询，实际 %d", calls.Load())
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got := c.FundNotice(ctx, "159655", now.Add(time.Hour)); got.Title != "" {
		t.Fatal("超时沿用旧公告", got)
	}
}
