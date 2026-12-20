package store

import (
	"fmt"
	"strings"
	"testing"
	"time"

	ds "market-thermometer/internal/datasource"
)

// offDayFixture 写入 2020-01-02 ~ 2021-06-30 的参考日线（上证、深成），跳过周末与几个节假日。
func offDayFixture(t *testing.T, s *Store) []string {
	t.Helper()
	holidays := map[string]bool{"2020-01-01": true, "2020-10-01": true, "2020-10-02": true, "2021-01-01": true}
	var days []string
	var bars []ds.IndexDailyBar
	for d := time.Date(2020, 1, 2, 0, 0, 0, 0, time.UTC); d.Before(time.Date(2021, 7, 1, 0, 0, 0, 0, time.UTC)); d = d.AddDate(0, 0, 1) {
		date := d.Format(time.DateOnly)
		if wd := d.Weekday(); wd == time.Saturday || wd == time.Sunday || holidays[date] {
			continue
		}
		days = append(days, date)
		bars = append(bars, ds.IndexDailyBar{Date: date, Close: 3000 + float64(len(bars))})
	}
	now := time.Now()
	for _, code := range []string{"000001", "399001", "000300"} {
		if err := s.UpsertIndexBars(t.Context(), code, "tencent", bars, now); err != nil {
			t.Fatal(err)
		}
	}
	return days
}

func TestFindAndDeleteIndexOffDays(t *testing.T) {
	s := openTestStore(t)
	ctx := t.Context()
	days := offDayFixture(t, s)
	now := time.Now()
	// 中证官网回显行：两年一段回填时的元旦，以及增量同步从国庆第一天开始的那一行。
	closes := make([]ds.Point, 0, len(days)+2)
	for i, d := range days {
		closes = append(closes, ds.Point{Date: d, Value: 4000 + float64(i)})
	}
	closes = append(closes, ds.Point{Date: "2021-01-01", Value: 5267.72}, ds.Point{Date: "2020-10-01", Value: 4500})
	if _, err := s.UpsertPoints(ctx, ds.CNHS300Close, "csindex", closes, now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpsertPoints(ctx, ds.CNHS300TRClose, ds.HS300TREstimatedSource, []ds.Point{{Date: "2021-01-01", Value: 1}, {Date: "2021-01-04", Value: 1}}, now); err != nil {
		t.Fatal(err)
	}
	// 不该查的：国债收益率的调休周末、海外指数在 A 股假期的日线。
	if _, err := s.UpsertPoints(ctx, ds.CNBondY10, "eastmoney", []ds.Point{{Date: "2020-09-27", Value: 3.1}}, now); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertIndexBars(ctx, "global:HSTECH", "tencent", []ds.IndexDailyBar{{Date: "2020-10-01", Close: 7000}}, now); err != nil {
		t.Fatal(err)
	}
	// 指数日线混进一个周六，以及参考区间之后、交易日历标了休市的一天（2027 年春节）。
	if err := s.UpsertIndexBars(ctx, "000905", "tdx", []ds.IndexDailyBar{{Date: "2021-01-04", Close: 6000}, {Date: "2021-01-09", Close: 6001}, {Date: "2027-02-08", Close: 6002}}, now); err != nil {
		t.Fatal(err)
	}
	if open, err := s.IsTradingDay(ctx, "2027-02-08"); err != nil || open {
		t.Fatalf("2027-02-08 should be closed: %v %v", open, err)
	}

	rep, err := s.FindIndexOffDays(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Reference || rep.RefFirst != "2020-01-02" || rep.RefLast != "2021-06-30" {
		t.Fatalf("reference %+v", rep)
	}
	var got []string
	for _, g := range rep.Groups {
		got = append(got, fmt.Sprintf("%s/%s/%s=%s", g.Table, g.Key, g.Source, strings.Join(g.Dates, ",")))
	}
	want := []string{
		"index_bar/000905/tdx=2021-01-09,2027-02-08",
		"raw_metric/cn.hs300.close/csindex=2020-10-01,2021-01-01",
		"raw_metric/cn.hs300.tr_close/estimated=2021-01-01",
	}
	if strings.Join(got, ";") != strings.Join(want, ";") {
		t.Fatalf("groups\n got %v\nwant %v", got, want)
	}

	// 原值和判定依据随行带出（写进审计，误删后可补回）。
	for _, r := range rep.Rows {
		switch {
		case r.Table == "raw_metric" && r.Key == string(ds.CNHS300Close) && r.Date == "2021-01-01":
			if r.Value != 5267.72 || r.Reason != OffDayReference {
				t.Fatalf("2021-01-01 row %+v", r)
			}
		case r.Table == "index_bar" && r.Date == "2021-01-09":
			if r.Value != 6001 || r.Reason != OffDayWeekend {
				t.Fatalf("weekend row %+v", r)
			}
		case r.Table == "index_bar" && r.Date == "2027-02-08":
			if r.Reason != OffDayCalendar {
				t.Fatalf("calendar row %+v", r)
			}
		}
	}

	n, err := s.DeleteIndexOffDays(ctx, rep.Rows)
	if err != nil || n != 5 {
		t.Fatalf("deleted %d, %v", n, err)
	}
	if rep, err = s.FindIndexOffDays(ctx); err != nil || len(rep.Rows) != 0 {
		t.Fatalf("after delete %+v %v", rep.Groups, err)
	}
	// 真实交易日与不在检查范围里的行都还在。
	pts, err := s.Series(ctx, ds.CNHS300Close, "csindex", "", "")
	if err != nil || len(pts) != len(days) {
		t.Fatalf("hs300 close rows %d, %v", len(pts), err)
	}
	if pts, _ := s.Series(ctx, ds.CNBondY10, "eastmoney", "", ""); len(pts) != 1 {
		t.Fatalf("bond rows %v", pts)
	}
	if bars, _, _ := s.IndexBars(ctx, "global:HSTECH", "2020-01-01", "2021-12-31"); len(bars) != 1 {
		t.Fatalf("global rows %v", bars)
	}
	if bars, _, _ := s.IndexBars(ctx, "000905", "2020-01-01", "2027-12-31"); len(bars) != 1 || bars[0].Date != "2021-01-04" {
		t.Fatalf("000905 rows %v", bars)
	}
}

// 没有足够的参考日线时只按周末与交易日历判断，不把没拉到的历史当成休市。
func TestFindIndexOffDaysWithoutReference(t *testing.T) {
	s := openTestStore(t)
	ctx := t.Context()
	now := time.Now()
	if err := s.UpsertIndexBars(ctx, "000300", "tencent", []ds.IndexDailyBar{{Date: "2021-01-01", Close: 1}, {Date: "2021-01-02", Close: 1}, {Date: "2021-01-04", Close: 1}}, now); err != nil {
		t.Fatal(err)
	}
	rep, err := s.FindIndexOffDays(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Reference || len(rep.Rows) != 1 || rep.Rows[0].Date != "2021-01-02" {
		t.Fatalf("report %+v", rep)
	}
}

// 参考指数日线两边都缺一天、但全市场个股日线当天有数据：不是休市日，不删，改报“参考指数日线缺这一天”。
func TestIndexOffDaysReferenceGapNeedsStockEvidence(t *testing.T) {
	s := openTestStore(t)
	ctx := t.Context()
	days := offDayFixture(t, s)
	now := time.Now()
	// 2020-06-15（周一，真实交易日）从参考日线里抹掉，模拟实例停机后两条参考日线同时缺这一天。
	for _, code := range []string{"000001", "399001"} {
		if _, err := s.duck.ExecContext(ctx, `DELETE FROM index_bar WHERE code=? AND date='2020-06-15'`, code); err != nil {
			t.Fatal(err)
		}
	}
	pts := []ds.Point{{Date: "2020-06-15", Value: 4100}, {Date: "2020-10-01", Value: 4500}}
	if _, err := s.UpsertPoints(ctx, ds.CNHS300Close, "csindex", pts, now); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveStockBars(ctx, "tdx", map[string][]ds.StockBar{"600519": {{Date: "2020-06-15", Close: 1400, Mult: 1}, {Date: days[0], Close: 1100, Mult: 1}}}); err != nil {
		t.Fatal(err)
	}
	rep, err := s.FindIndexOffDays(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// 000300 日线与沪深300 收盘价在 2020-06-15 各有一行：都不删。国庆那一行个股日线也没有，照删。
	if len(rep.RefGaps) != 1 || rep.RefGaps[0] != "2020-06-15" || rep.RefGapRows != 2 {
		t.Fatalf("ref gaps %v rows %d", rep.RefGaps, rep.RefGapRows)
	}
	if len(rep.Rows) != 1 || rep.Rows[0].Date != "2020-10-01" || rep.Rows[0].Value != 4500 {
		t.Fatalf("rows %+v", rep.Rows)
	}
}
