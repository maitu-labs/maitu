package web

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
	"market-thermometer/internal/job"
	"market-thermometer/internal/store"
	"market-thermometer/internal/store/storetest"
)

// 境内宽基指数只差几个时，数据状态要写明是哪几个、停在哪天，而不只是“7 / 8 个已更新”。
func TestIndexHealthNamesLaggingIndices(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "t.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	ctx := t.Context()
	now := time.Date(2026, 12, 11, 21, 0, 0, 0, ds.Shanghai)
	var lagName string
	for i, def := range ds.MajorIndices {
		date := "2026-12-11"
		if i == len(ds.MajorIndices)-1 {
			date, lagName = "2026-12-09", def.Name
		}
		if def.Code == "000300" {
			// 沪深300 没有 index_bar，只有核心指标收盘价：不能算成“没有日线”
			if _, err := st.UpsertPoints(ctx, ds.CNHS300Close, "tencent", []ds.Point{{Date: date, Value: 3989}}, now); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := st.UpsertIndexBars(ctx, def.Code, "test", []ds.IndexDailyBar{{Date: date, Close: 1000}}, now); err != nil {
			t.Fatal(err)
		}
	}
	d := (&Server{store: st}).indexHealth(ctx, now, false, "2026-12-11")
	if d.Status != job.HealthPartial || !strings.Contains(d.Detail, lagName+"（停在 2026-12-09）") || strings.Contains(d.Detail, "没有日线") || !strings.HasPrefix(d.Detail, fmt.Sprintf("%d / %d", len(ds.MajorIndices)-1, len(ds.MajorIndices))) {
		t.Fatalf("index health = %s %q", d.Status, d.Detail)
	}
}

func TestLaggingSummary(t *testing.T) {
	if got := laggingSummary([]string{"a", "b"}, 3); got != "a、b" {
		t.Fatalf("short = %q", got)
	}
	if got := laggingSummary([]string{"a", "b", "c", "d", "e"}, 3); got != "a、b、c 等 5 项" {
		t.Fatalf("long = %q", got)
	}
}

// v5 终审 P2-10：index_bar 里的沪深300 停在核心指标落后的那天（合并读已到最新时不再补 index_bar），
// 而核心指标“沪深300 收盘价”已到最新：数据健康要按合并后的日期算，不能报“沪深300（停在 …）”。
func TestIndexHealthHS300UsesCoreCloseWhenIndexBarLags(t *testing.T) {
	st, err := storetest.Open(t, filepath.Join(t.TempDir(), "t.db"), store.Open)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	ctx := t.Context()
	now := time.Date(2026, 12, 18, 21, 0, 0, 0, ds.Shanghai)
	for _, def := range ds.MajorIndices {
		date := "2026-12-18"
		if def.Code == "000300" {
			date = "2026-12-16"
			if _, err := st.UpsertPoints(ctx, ds.CNHS300Close, "csindex", []ds.Point{{Date: "2026-12-18", Value: 3990.7}}, now); err != nil {
				t.Fatal(err)
			}
		}
		if err := st.UpsertIndexBars(ctx, def.Code, "test", []ds.IndexDailyBar{{Date: date, Close: 1000}}, now); err != nil {
			t.Fatal(err)
		}
	}
	d := (&Server{store: st}).indexHealth(ctx, now, false, "2026-12-18")
	if d.Status != job.HealthOK || d.Latest != "2026-12-18" || strings.Contains(d.Detail, "沪深300") {
		t.Fatalf("index health = %s %q latest %s", d.Status, d.Detail, d.Latest)
	}
	if d.Note == "" || len([]rune(d.Note)) > 28 {
		t.Fatalf("note = %q", d.Note)
	}
}

func TestGlobalIndexHealthByMarket(t *testing.T) {
	_, st := newTestServerStore(t)
	s := &Server{store: st, indexWarmup: &job.IndexWarmup{}}
	ctx := t.Context()
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, ds.Shanghai)
	put := func(code, date string) {
		t.Helper()
		if err := st.UpsertIndexBars(ctx, "global:"+code, "fixture", []ds.IndexDailyBar{{Date: date, Close: 100}}, now); err != nil {
			t.Fatal(err)
		}
	}
	check := func(status string, current int, latest, expected string) job.HealthDomain {
		t.Helper()
		d := s.indexHealth(ctx, now, true, "")
		if d.Status != status || d.Latest != latest || d.Expected != expected ||
			d.Coverage == nil || *d.Coverage != *job.Ratio(current, len(ds.GlobalMarkets)) {
			t.Fatalf("health = %+v", d)
		}
		domains, err := s.loadFreshness(ctx, now)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range domains {
			if f.Key == "global-indices" {
				if f.Latest != latest || f.Expected != expected || f.Current != current || len(f.Lagging) != f.Total-current {
					t.Fatalf("freshness = %+v", f)
				}
				return d
			}
		}
		t.Fatal("global-indices missing")
		return d
	}
	for _, def := range ds.GlobalMarkets {
		put(def.Code, "2026-12-24")
	}
	if d := check(job.HealthOK, 7, "2026-12-24", "2026-12-24"); d.Fix != nil {
		t.Fatalf("圣诞节不该催补：%+v", d)
	}
	// 模拟周一美股已收盘，香港仍休市。其他品种有自己的日线，不能借用其中任一个的最新日期。
	now = time.Date(2026, 12, 29, 10, 0, 0, 0, ds.Shanghai)
	for _, code := range []string{"SPX", "VIX", "GOLD", "DXY", "US10Y"} {
		put(code, "2026-12-28")
	}
	d := check(job.HealthPartial, 6, "2026-12-28", "")
	if d.Fix == nil || !strings.Contains(d.Detail, "纳斯达克100") || !strings.Contains(d.Detail, "应有 2026-12-28") ||
		strings.Contains(d.Detail, "恒生科技") || strings.Contains(d.Detail, "标普500") {
		t.Fatalf("只报缺数的指数：%+v", d)
	}
	put("NDX", "2026-12-28")
	if d := check(job.HealthOK, 7, "2026-12-28", ""); d.Fix != nil {
		t.Fatalf("没有专用日历，不能猜应有日期：%+v", d)
	}
	// 港股已有新日线，美股临时休市，以已同步的日历为准。
	now = time.Date(2026, 12, 30, 10, 0, 0, 0, ds.Shanghai)
	if err := st.UpsertMarketCalendar(ctx, job.USMarketID, []ds.MarketDay{{Date: "2026-12-29", Open: false}}, "fixture", now); err != nil {
		t.Fatal(err)
	}
	put("HSTECH", "2026-12-29")
	if d := check(job.HealthOK, 7, "2026-12-29", ""); d.Fix != nil {
		t.Fatalf("港股交易日不能覆盖美股日历：%+v", d)
	}
}
